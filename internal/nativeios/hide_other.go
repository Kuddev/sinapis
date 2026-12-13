//go:build !windows

package nativeios

import "os/exec"

func hideProcessWindow(*exec.Cmd) {}
