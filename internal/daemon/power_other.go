//go:build !windows

package daemon

import "os"

func setEnginePowerPolicy(*os.Process, bool) {}

func setDaemonPowerPolicy(bool) {}
