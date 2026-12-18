//go:build windows && (amd64 || arm64)

package engine

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const winErrInsufficientBuffer uintptr = 122 // ERROR_INSUFFICIENT_BUFFER

var (
	cpuTopoKernel32                        = windows.NewLazySystemDLL("kernel32.dll")
	procGetLogicalProcessorInformationEx   = cpuTopoKernel32.NewProc("GetLogicalProcessorInformationEx")
)

func isWin32InsufficientBuffer(err error) bool {
	if errno, ok := err.(windows.Errno); ok {
		return uintptr(errno) == winErrInsufficientBuffer
	}
	if errno, ok := err.(syscall.Errno); ok {
		return uintptr(errno) == winErrInsufficientBuffer
	}
	return false
}

// QueryWindowsProcessorCoreInfoEx queries raw Win64
// SYSTEM_LOGICAL_PROCESSOR_INFORMATION_EX records for RelationProcessorCore.
func QueryWindowsProcessorCoreInfoEx() ([]byte, error) {
	if err := procGetLogicalProcessorInformationEx.Find(); err != nil {
		return nil, err
	}
	var size uint32
	r1, _, callErr := procGetLogicalProcessorInformationEx.Call(
		uintptr(winRelationProcessorCore),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 != 0 {
		return nil, nil
	}
	const maxWin32ProcessorInfoBytes uint32 = 16 << 20
	if !isWin32InsufficientBuffer(callErr) || size == 0 || size > maxWin32ProcessorInfoBytes {
		return nil, fmt.Errorf("GetLogicalProcessorInformationEx(size=%d): %w", size, callErr)
	}
	buf := make([]byte, size)
	for attempts := 0; attempts < 3; attempts++ {
		r1, _, callErr = procGetLogicalProcessorInformationEx.Call(
			uintptr(winRelationProcessorCore),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
		)
		if r1 != 0 {
			if int(size) > len(buf) {
				return nil, fmt.Errorf("GetLogicalProcessorInformationEx returned size %d > buffer %d", size, len(buf))
			}
			return buf[:size], nil
		}
		if !isWin32InsufficientBuffer(callErr) || size == 0 || size > maxWin32ProcessorInfoBytes {
			return nil, fmt.Errorf("GetLogicalProcessorInformationEx(read size=%d): %w", size, callErr)
		}
		buf = make([]byte, size)
	}
	return nil, fmt.Errorf("GetLogicalProcessorInformationEx(retry): %w", callErr)
}

func probeHostCPUTopology() HostCPUTopology {
	raw, err := QueryWindowsProcessorCoreInfoEx()
	if err != nil || len(raw) == 0 {
		return HostCPUTopology{}
	}
	topo, err := ParseWindowsProcessorCoreInfoEx(raw)
	if err != nil {
		return HostCPUTopology{}
	}
	return topo
}
