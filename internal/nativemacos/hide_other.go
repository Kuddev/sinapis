//go:build !windows

package nativemacos

import "os/exec"

func hideProcessWindow(*exec.Cmd) {}
