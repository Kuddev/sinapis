//go:build !windows

package iosbuild

import "os/exec"

func hideProcessWindow(*exec.Cmd) {}
