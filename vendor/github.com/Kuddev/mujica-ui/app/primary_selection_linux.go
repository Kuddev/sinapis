//go:build linux

package app

import linuxplatform "github.com/Kuddev/mujica-ui/internal/platform/linux"

func nativeSetPrimarySelection(text string) error {
	return linuxSystemError(linuxplatform.SetPrimaryText(text))
}

func nativePrimarySelection() (string, error) {
	text, err := linuxplatform.PrimaryText()
	return text, linuxSystemError(err)
}
