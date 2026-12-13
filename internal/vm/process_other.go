//go:build !windows

package vm

import "os/exec"

func hideProcessWindow(*exec.Cmd) {}
