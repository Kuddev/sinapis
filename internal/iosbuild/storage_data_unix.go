//go:build linux || darwin

package iosbuild

import (
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
)

func nextStorageData(f *os.File, offset, size int64) (int64, error) {
	next, err := unix.Seek(int(f.Fd()), offset, unix.SEEK_DATA)
	if errors.Is(err, unix.ENXIO) {
		return 0, io.EOF
	}
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		return offset, nil
	}
	return next, err
}
