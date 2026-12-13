//go:build windows

package sparse

import (
	"os"

	"golang.org/x/sys/windows"
)

// Enable lets writes past EOF create holes on supported volumes.
func Enable(f *os.File) error {
	var returned uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &returned, nil)
}
