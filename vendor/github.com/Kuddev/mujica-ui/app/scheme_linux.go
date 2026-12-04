//go:build linux

package app

import linuxplatform "github.com/Kuddev/mujica-ui/internal/platform/linux"

func nativeSchemeHandlerAvailable(scheme string) (bool, error) {
	available, err := linuxplatform.SchemeHandlerAvailable(scheme)
	return available, linuxSystemError(err)
}
