//go:build linux && !mujicagtk

package app

import (
	"github.com/Kuddev/mujica-ui/internal/platform"
	linuxplatform "github.com/Kuddev/mujica-ui/internal/platform/linux"
)

func runNative(config platform.Config) error { return linuxplatform.Run(config) }
func runNativeApplication(start platform.ApplicationStart) error {
	return linuxplatform.RunApplication(start)
}
