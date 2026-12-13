package daemon

import "golang.org/x/sys/windows"

var emptyWorkingSet = windows.NewLazySystemDLL("psapi.dll").NewProc("EmptyWorkingSet")

func trimProcess(handle uintptr, _ int) {
	if emptyWorkingSet.Find() == nil {
		emptyWorkingSet.Call(handle)
	}
}
