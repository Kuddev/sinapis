//go:build !windows || (!amd64 && !arm64)

package engine

import "errors"

// QueryWindowsProcessorCoreInfoEx is only supported on 64-bit Windows.
func QueryWindowsProcessorCoreInfoEx() ([]byte, error) {
	return nil, errors.New("GetLogicalProcessorInformationEx unsupported on this platform")
}

func probeHostCPUTopology() HostCPUTopology {
	return HostCPUTopology{}
}
