//go:build windows

package daemon

import (
	"github.com/Kuddev/sinapis/internal/filelock"
	"os/exec"
)

// Engine.Validate currently refuses native Windows engines; WSL uses its own
// Linux daemon and inherits ownership there.
func inheritOwnership(*exec.Cmd, *filelock.Lock) {}
