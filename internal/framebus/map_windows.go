//go:build windows

package framebus

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SharedTexture names a D3D11 NT resource, not a process-local HANDLE.
// The zero value means that the consumer must use the BGRA lease.
type SharedTexture struct {
	Name string
	Slot int
}

// SharedTexture identifies the optional companion of the pinned F7 slot.
// A busy slot can be skipped, so the sequence alone cannot identify it.
func (f *Frame) SharedTexture() SharedTexture {
	if f == nil || !f.hasTexture || f.buffer == nil || f.released.Load() {
		return SharedTexture{}
	}
	return f.buffer.textures[f.slot]
}

func Open(path string) (*Buffer, error) {
	stat, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() < HeaderBytes || stat.Size() > HeaderBytes+3*8192*8192*4 {
		return nil, errors.New("invalid shared frame file")
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// SameFile on an Lstat result reopens the path with no sharing. Validate
	// the mapping handle itself, without following a substituted reparse point.
	file, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(file)
	kind, err := windows.GetFileType(file)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return nil, errors.New("invalid shared frame handle")
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(file, &info); err != nil {
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 ||
		info.FileSizeHigh != 0 || int64(info.FileSizeLow) != stat.Size() {
		return nil, errors.New("shared frame file changed")
	}
	return mapFrameFile(path, uintptr(file), int(info.FileSizeLow))
}

func mapFrameFile(path string, fd uintptr, size int) (*Buffer, error) {
	mapping, err := windows.CreateFileMapping(windows.Handle(fd), nil, windows.PAGE_READWRITE, 0, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(mapping)
	view, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ|windows.FILE_MAP_WRITE, 0, 0, uintptr(size))
	if err != nil {
		return nil, err
	}
	data := unsafe.Slice(*(**byte)(unsafe.Pointer(&view)), size)
	b, err := attach(data, func() error { return windows.UnmapViewOfFile(view) })
	if err != nil {
		windows.UnmapViewOfFile(view)
	} else if WantsD3D11Texture(runtime.GOARCH, os.Getenv(D3D11SharedEnv)) {
		// The sender hashes the exact UTF-8 path passed to display-bind.
		// Each new binding gets a private, randomly named mapping directory.
		digest := sha256.Sum256([]byte(path))
		for i := range b.textures {
			b.textures[i] = SharedTexture{Name: fmt.Sprintf(`Local\Sinapis.F7.%x.%d`, digest, i), Slot: i}
		}
	}
	return b, err
}
