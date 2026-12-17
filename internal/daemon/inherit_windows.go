//go:build windows

package daemon

import (
	"os/exec"
	"syscall"

	"github.com/Kuddev/sinapis/internal/filelock"
	"golang.org/x/sys/windows"
)

// The share mode survives duplication even if the supervisor dies between
// CreateProcess and AssignProcessToJobObject. Only pass these handles to the
// selected child, and close the temporary parent copies immediately on return.
func startOwned(cmd *exec.Cmd, locks ...*filelock.Lock) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	attr := cmd.SysProcAttr
	self := windows.CurrentProcess()
	for _, lock := range locks {
		var handle windows.Handle
		if err := windows.DuplicateHandle(self, windows.Handle(lock.File().Fd()), self, &handle, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		attr.AdditionalInheritedHandles = append(attr.AdditionalInheritedHandles, syscall.Handle(handle))
	}
	return cmd.Start()
}
