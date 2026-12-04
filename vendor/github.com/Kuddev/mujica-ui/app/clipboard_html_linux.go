//go:build linux

package app

import linuxplatform "github.com/Kuddev/mujica-ui/internal/platform/linux"

func nativeSetClipboardHTML(html, alt string) error {
	return linuxSystemError(linuxplatform.SetClipboardHTML(html, alt))
}
