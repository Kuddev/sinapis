//go:build !windows

package daemon

import "os/exec"

func bindProcessOwner(*exec.Cmd) (func(), error) { return func() {}, nil }
