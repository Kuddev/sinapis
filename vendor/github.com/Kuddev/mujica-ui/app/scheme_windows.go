//go:build windows

package app

import windowsplatform "github.com/Kuddev/mujica-ui/internal/platform/windows"

func nativeSchemeHandlerAvailable(scheme string) (bool, error) {
	return windowsplatform.SchemeHandlerAvailable(scheme)
}
