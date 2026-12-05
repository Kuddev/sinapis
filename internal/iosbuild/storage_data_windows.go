//go:build windows

package iosbuild

import (
	"encoding/binary"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"os"
)

func nextStorageData(f *os.File, offset, size int64) (int64, error) {
	var query, result [16]byte
	binary.LittleEndian.PutUint64(query[:8], uint64(offset))
	binary.LittleEndian.PutUint64(query[8:], uint64(size-offset))
	var returned uint32
	err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_QUERY_ALLOCATED_RANGES, &query[0], 16, &result[0], 16, &returned, nil)
	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		return offset, nil
	}
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return 0, err
	}
	if returned == 0 {
		return 0, io.EOF
	}
	if returned != 16 {
		return 0, errors.New("invalid allocated storage range")
	}
	next := int64(binary.LittleEndian.Uint64(result[:8]))
	length := int64(binary.LittleEndian.Uint64(result[8:]))
	if next < 0 || length <= 0 || next >= size || length > size-next || next+length <= offset {
		return 0, errors.New("allocated storage range outside disk")
	}
	return max(next, offset), nil
}
