//go:build windows

package framebus

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"unsafe"
)

func Open(path string) (*Buffer, error) {
	stat, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() < HeaderBytes || stat.Size() > HeaderBytes+3*8192*8192*4 {
		return nil, errors.New("invalid shared frame file")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(stat, current) {
		return nil, errors.New("shared frame file changed")
	}
	mapping, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READWRITE, 0, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(mapping)
	view, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ|windows.FILE_MAP_WRITE, 0, 0, uintptr(current.Size()))
	if err != nil {
		return nil, err
	}
	data := unsafe.Slice((*byte)(unsafe.Pointer(view)), int(current.Size()))
	b, err := attach(data, func() error { return windows.UnmapViewOfFile(view) })
	if err != nil {
		windows.UnmapViewOfFile(view)
	}
	return b, err
}
