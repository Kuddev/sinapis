//go:build windows

package iosbuild

import (
	"errors"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func nextStorageData(f *os.File, offset, size int64) (int64, error) {
	// FILE_ALLOCATED_RANGE_BUFFER consists of two LARGE_INTEGER fields;
	// use int64 arrays to guarantee 8-byte alignment on Win64.
	query := [2]int64{offset, size - offset}
	var result [2]int64
	var returned uint32
	err := windows.DeviceIoControl(
		windows.Handle(f.Fd()),
		windows.FSCTL_QUERY_ALLOCATED_RANGES,
		(*byte)(unsafe.Pointer(&query)), uint32(unsafe.Sizeof(query)),
		(*byte)(unsafe.Pointer(&result)), uint32(unsafe.Sizeof(result)),
		&returned, nil,
	)
	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		return offset, nil
	}
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return 0, err
	}
	if returned == 0 {
		return 0, io.EOF
	}
	if returned != uint32(unsafe.Sizeof(result)) {
		return 0, errors.New("invalid allocated storage range")
	}
	next, length := result[0], result[1]
	if next < 0 || length <= 0 || next >= size || length > size-next || next+length <= offset {
		return 0, errors.New("allocated storage range outside disk")
	}
	return max(next, offset), nil
}
