//go:build !windows

package daemon

import "os/exec"

func restrictEngine(*exec.Cmd) (func(), error) { return func() {}, nil }
