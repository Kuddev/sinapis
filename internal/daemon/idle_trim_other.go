//go:build !linux && !windows

package daemon

func trimProcess(uintptr, int) {}
