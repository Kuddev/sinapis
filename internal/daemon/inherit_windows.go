//go:build windows

package daemon

import (
	"github.com/Kuddev/sinapis/internal/filelock"
	"os/exec"
)

// Windows keeps locks in the daemon and binds engines to a kill-on-close job.
// WSL uses its own Linux daemon and descriptor inheritance.
func inheritOwnership(*exec.Cmd, *filelock.Lock) {}
