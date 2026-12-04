//go:build linux || darwin

package daemon

import (
	"github.com/Kuddev/sinapis/internal/filelock"
	"os/exec"
	"syscall"
)

// The engine inherits the ownership descriptor, so a daemon crash cannot release
// it while the external engine is still alive.
func inheritOwnership(cmd *exec.Cmd, lock *filelock.Lock) {
	cmd.ExtraFiles = append(cmd.ExtraFiles, lock.File())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
