//go:build !windows

package ipa

import "os/exec"

func hideProcessWindow(*exec.Cmd) {}
