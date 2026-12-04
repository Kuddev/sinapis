//go:build darwin

package app

import darwinplatform "github.com/Kuddev/mujica-ui/internal/platform/darwin"

func nativeSetClipboardHTML(html, alt string) error {
	return darwinplatform.SetClipboardHTML(html, alt)
}
