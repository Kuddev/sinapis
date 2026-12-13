//go:build linux || darwin

package framebus

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

type SharedTexture struct{}

func (*Frame) SharedTexture() SharedTexture { return SharedTexture{} }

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
	return mapFrameFile(path, f.Fd(), int(current.Size()))
}

func mapFrameFile(_ string, fd uintptr, size int) (*Buffer, error) {
	data, err := unix.Mmap(int(fd), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	b, err := attach(data, func() error { return unix.Munmap(data) })
	if err != nil {
		unix.Munmap(data)
	}
	return b, err
}
