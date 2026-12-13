//go:build windows && (amd64 || arm64)

package app

import (
	"crypto/rand"
	"image/color"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	native "github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/headless"
	"github.com/Kuddev/sinapis/internal/framebus"
	"golang.org/x/sys/windows"
)

func TestDeviceTextureDescription(t *testing.T) {
	desc := d3d11TextureDesc{width: 7, height: 2, mips: 1, array: 1, format: 87, samples: 1, bind: 8, misc: 0x900}
	if !desc.compatible(7, 2) || desc.compatible(2, 7) {
		t.Fatal("invalid texture dimensions")
	}
	for _, field := range []*uint32{&desc.mips, &desc.array, &desc.samples, &desc.quality, &desc.format, &desc.usage, &desc.bind, &desc.cpuAccess, &desc.misc} {
		old := *field
		*field = 2
		if desc.compatible(7, 2) {
			t.Errorf("accepted incompatible texture: %+v", desc)
		}
		*field = old
	}
}

// Opt in on a Windows GPU host with SINAPIS_D3D11_TEST=1. Use different
// sentinel colors to distinguish a sampled SRV from an uploaded CPU bitmap.
func TestDeviceTextureWindowsPixels(t *testing.T) {
	if os.Getenv("SINAPIS_D3D11_TEST") != "1" {
		t.Skip("requires a Windows D3D11 adapter and renderer hook")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const side = 32
	var producer, context uintptr
	create := windows.NewLazySystemDLL("d3d11.dll").NewProc("D3D11CreateDevice")
	hr, _, _ := create.Call(0, 1, 0, 0x20, 0, 0, 7, uintptr(unsafe.Pointer(&producer)), 0, uintptr(unsafe.Pointer(&context)))
	if uint32(hr) != 0 {
		t.Fatalf("D3D11CreateDevice: %#x", hr)
	}
	defer d3dRelease(producer)
	defer d3dRelease(context)
	desc := d3d11TextureDesc{width: side, height: side, mips: 1, array: 1, format: 87, samples: 1, bind: 8, misc: 0x900}
	var texture uintptr
	hr, _, _ = syscall.SyscallN(d3dMethod(producer, 5), producer, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&texture)))
	if uint32(hr) != 0 {
		t.Fatalf("CreateTexture2D: %#x", hr)
	}
	defer d3dRelease(texture)
	resource := d3dQuery(texture, &windows.GUID{Data1: 0x30961379, Data2: 0x4609, Data3: 0x4a41, Data4: [8]byte{0x99, 0x8e, 0x54, 0xfe, 0x56, 0x7e, 0xe0, 0xc1}})
	defer d3dRelease(resource)
	mutex := d3dQuery(texture, &iidDXGIKeyedMutex)
	defer d3dRelease(mutex)
	if resource == 0 || mutex == 0 {
		t.Fatal("missing IDXGIResource1 or IDXGIKeyedMutex")
	}
	name := `Local\Sinapis.F7.Test.` + rand.Text()
	wide, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	var handle windows.Handle
	hr, _, _ = syscall.SyscallN(d3dMethod(resource, 13), resource, 0, 0x80000000, uintptr(unsafe.Pointer(wide)), uintptr(unsafe.Pointer(&handle)))
	if uint32(hr) != 0 {
		t.Fatalf("CreateSharedHandle: %#x", hr)
	}
	defer windows.CloseHandle(handle)
	gpu, cpu := make([]byte, side*side*4), make([]byte, side*side*4)
	for i := 0; i < len(gpu); i += 4 {
		gpu[i+1], gpu[i+3] = 255, 255
		cpu[i+2], cpu[i+3] = 255, 255
	}
	hr, _, _ = syscall.SyscallN(d3dMethod(mutex, 8), mutex, 0, 0)
	if uint32(hr) != 0 {
		t.Fatalf("producer AcquireSync: %#x", hr)
	}
	syscall.SyscallN(d3dMethod(context, 48), context, texture, 0, 0, uintptr(unsafe.Pointer(&gpu[0])), side*4, 0)
	syscall.SyscallN(d3dMethod(context, 111), context) // Flush
	hr, _, _ = syscall.SyscallN(d3dMethod(mutex, 9), mutex, 1)
	if uint32(hr) != 0 {
		t.Fatalf("producer ReleaseSync: %#x", hr)
	}
	f := textureTestFrame()
	f.Frame.Width, f.Frame.Height, f.Frame.Stride, f.Frame.BGRA = side, side, side*4, cpu
	f.Descriptor.Width, f.Descriptor.Height, f.Descriptor.Stride = side, side, side*4
	f.Texture = framebus.SharedTexture{Name: name}
	var pool deviceTextures
	defer pool.close()
	session, err := headless.Open(native.Config{Width: 128, Height: 128, Paint: func(c *gfx.Canvas, _ gfx.Size) {
		b := gfx.Bitmap{Pix: cpu, Width: side, Height: side, Stride: side * 4, ID: 1, Version: uint32(f.Descriptor.Sequence), Stream: true}
		pool.bind(&b, f)
		c.DrawBitmap(b, gfx.Rect{X: 48, Y: 48, Width: side, Height: side})
	}}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	check := func(want color.RGBA) {
		t.Helper()
		image, err := session.Image()
		if err != nil {
			t.Fatal(err)
		}
		if got := image.RGBAAt(64, 64); got != want {
			t.Fatalf("sequence %d: got %v, want %v", f.Descriptor.Sequence, got, want)
		}
	}
	check(color.RGBA{G: 255, A: 255})
	check(color.RGBA{G: 255, A: 255})
	f.Descriptor.Sequence++ // The shared texture is still ready only at key 1.
	if err := session.Driver().Paint(); err != nil {
		t.Fatal(err)
	}
	check(color.RGBA{R: 255, A: 255})
}
