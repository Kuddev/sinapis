//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// The GUI subsystem avoids a console on double-click. CLI invocations attach
// to their parent's console while preserving redirected stdout/stderr handles.
func prepareConsole() {
	types := []uint32{windows.STD_INPUT_HANDLE, windows.STD_OUTPUT_HANDLE, windows.STD_ERROR_HANDLE}
	var original [3]windows.Handle
	for i, kind := range types {
		h, err := windows.GetStdHandle(kind)
		if err == nil && h != 0 && h != windows.InvalidHandle {
			if _, err := windows.GetFileType(h); err == nil {
				original[i] = h
			}
		}
	}
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	if ok, _, _ := attach.Call(uintptr(^uint32(0))); ok == 0 {
		return
	}
	files := []**os.File{&os.Stdin, &os.Stdout, &os.Stderr}
	for i, kind := range types {
		if h := original[i]; h != 0 {
			// 继承的句柄已由 os 标准流持有，重复包装会让旧对象在 GC 时关闭同一句柄。
			windows.SetStdHandle(kind, h)
			continue
		}
		h, _ := windows.GetStdHandle(kind)
		if h != 0 && h != windows.InvalidHandle {
			*files[i] = os.NewFile(uintptr(h), []string{"stdin", "stdout", "stderr"}[i])
		}
	}
}
