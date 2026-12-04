//go:build darwin

package app

import darwinplatform "github.com/Kuddev/mujica-ui/internal/platform/darwin"

func nativeSchemeHandlerAvailable(scheme string) (bool, error) {
	return darwinplatform.SchemeHandlerAvailable(scheme)
}
