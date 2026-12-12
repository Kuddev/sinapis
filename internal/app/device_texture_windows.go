//go:build windows && (amd64 || arm64)

package app

import (
	"syscall"
	"unsafe"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"golang.org/x/sys/windows"
)

type deviceTextures struct{ texturePool }

func (p *deviceTextures) bind(bitmap *gfx.Bitmap, frame *uiapi.DisplayFrame) {
	d := frame.Descriptor
	if !bitmap.Stream || d == nil || d.Path != p.path || d.Generation != p.generation {
		p.close()
	}
	if !bitmap.Stream || frame.Texture.Name == "" {
		return
	}
	p.attach(bitmap, frame, frame.Texture.Slot, frame.Texture.Name, openD3D11Texture)
}

var (
	iidD3D11Device1   = windows.GUID{Data1: 0xa04bfb29, Data2: 0x08ef, Data3: 0x43d6, Data4: [8]byte{0xa4, 0x9c, 0xa9, 0xbd, 0xbd, 0xcb, 0xe6, 0x86}}
	iidD3D11Texture2D = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	iidDXGIKeyedMutex = windows.GUID{Data1: 0x9d8e1289, Data2: 0xd7b3, Data3: 0x465f, Data4: [8]byte{0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d}}
)

type d3d11Texture struct{ srv, mutex uintptr }

type d3d11TextureDesc struct {
	width, height, mips, array, format uint32
	samples, quality, usage, bind      uint32
	cpuAccess, misc                    uint32
}

func (d d3d11TextureDesc) compatible(width, height uint32) bool {
	const (
		bgra8UNorm     = 87
		shaderResource = 8
		sharedNTKeyed  = 0x800 | 0x100
	)
	return d.width == width && d.height == height && d.mips == 1 && d.array == 1 &&
		d.format == bgra8UNorm && d.samples == 1 && d.quality == 0 && d.usage == 0 &&
		d.bind&shaderResource != 0 && d.cpuAccess == 0 && d.misc&sharedNTKeyed == sharedNTKeyed
}

// D3D11 and DXGI methods use the native COM vtable on Win64.
func d3dMethod(object uintptr, index int) uintptr {
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&object))
	table := *(*unsafe.Pointer)(ptr)
	return *(*uintptr)(unsafe.Add(table, uintptr(index)*unsafe.Sizeof(object)))
}

func d3dQuery(object uintptr, iid *windows.GUID) uintptr {
	var out uintptr
	hr, _, _ := syscall.SyscallN(d3dMethod(object, 0), object, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if uint32(hr) != 0 {
		return 0
	}
	return out
}

func d3dRelease(object uintptr) {
	if object != 0 {
		syscall.SyscallN(d3dMethod(object, 2), object)
	}
}

func openD3D11Texture(device uintptr, name string, width, height uint32) importedTexture {
	wide, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil
	}
	device1 := d3dQuery(device, &iidD3D11Device1)
	if device1 == 0 {
		return nil
	}
	defer d3dRelease(device1)
	// ID3D11Device1::OpenSharedResourceByName with DXGI_SHARED_RESOURCE_READ.
	var texture uintptr
	hr, _, _ := syscall.SyscallN(d3dMethod(device1, 49), device1, uintptr(unsafe.Pointer(wide)), 0x80000000,
		uintptr(unsafe.Pointer(&iidD3D11Texture2D)), uintptr(unsafe.Pointer(&texture)))
	if uint32(hr) != 0 || texture == 0 {
		return nil
	}
	defer d3dRelease(texture)
	var desc d3d11TextureDesc
	syscall.SyscallN(d3dMethod(texture, 10), texture, uintptr(unsafe.Pointer(&desc))) // GetDesc
	if !desc.compatible(width, height) {
		return nil
	}
	mutex := d3dQuery(texture, &iidDXGIKeyedMutex)
	if mutex == 0 {
		return nil
	}
	var srv uintptr
	hr, _, _ = syscall.SyscallN(d3dMethod(device, 7), device, texture, 0, uintptr(unsafe.Pointer(&srv))) // CreateShaderResourceView
	if uint32(hr) != 0 || srv == 0 {
		d3dRelease(mutex)
		return nil
	}
	return &d3d11Texture{srv: srv, mutex: mutex}
}

func (t *d3d11Texture) tryAcquire(sequence uint64) (uintptr, bool) {
	// AcquireSync can return positive WAIT_TIMEOUT or WAIT_ABANDONED.
	// Only S_OK grants sampling rights. Never wait on the window thread.
	hr, _, _ := syscall.SyscallN(d3dMethod(t.mutex, 8), t.mutex, uintptr(sequence), 0)
	if uint32(hr) != 0 {
		return 0, uint32(hr) == uint32(windows.WAIT_TIMEOUT)
	}
	return t.srv, true
}

func (t *d3d11Texture) release(sequence uint64) bool {
	hr, _, _ := syscall.SyscallN(d3dMethod(t.mutex, 9), t.mutex, uintptr(sequence)) // ReleaseSync
	return uint32(hr) == 0
}

func (t *d3d11Texture) close() {
	d3dRelease(t.srv)
	d3dRelease(t.mutex)
}
