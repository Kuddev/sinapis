//go:build darwin

package app

import darwinplatform "github.com/Kuddev/mujica-ui/internal/platform/darwin"

func nativeFileIcon(path string, pixels int) ([]byte, error) {
	return darwinplatform.FileIconBGRA(path, pixels)
}
