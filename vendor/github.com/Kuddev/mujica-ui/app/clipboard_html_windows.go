//go:build windows

package app

import windowsplatform "github.com/Kuddev/mujica-ui/internal/platform/windows"

func nativeSetClipboardHTML(html, alt string) error {
	return windowsplatform.SetClipboardHTML(html, alt)
}
