package app

import (
	"github.com/Kuddev/mujica-ui/internal/platform"
	"github.com/Kuddev/mujica-ui/internal/platform/darwin"
)

func runNative(config platform.Config) error { return darwin.Run(config) }
func runNativeApplication(start platform.ApplicationStart) error {
	return darwin.RunApplication(start)
}
