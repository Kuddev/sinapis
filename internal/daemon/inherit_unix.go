//go:build linux || darwin

package daemon

import (
	"os/exec"
	"syscall"

	"github.com/Kuddev/sinapis/internal/filelock"
)

// The engine inherits the ownership descriptor, so a daemon crash cannot release
// it while the external engine is still alive.
func startOwned(cmd *exec.Cmd, locks ...*filelock.Lock) error {
	for _, lock := range locks {
		cmd.ExtraFiles = append(cmd.ExtraFiles, lock.File())
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
