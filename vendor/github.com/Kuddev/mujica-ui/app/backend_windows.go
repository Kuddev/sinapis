package app

import (
	"github.com/Kuddev/mujica-ui/internal/platform"
	"github.com/Kuddev/mujica-ui/internal/platform/windows"
)

func runNative(config platform.Config) error { return windows.Run(config) }
func runNativeApplication(start platform.ApplicationStart) error {
	return windows.RunApplication(start)
}
