package app

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

const (
	projectHomepageURL = "https://github.com/Kuddev/sinapis"
	projectReleasesURL = "https://github.com/Kuddev/sinapis/releases"
)

// openExternalURL launches the host browser for vetted HTTPS project URLs.
func openExternalURL(raw string) error {
	if !strings.HasPrefix(raw, "https://") {
		return errors.New("仅允许打开 HTTPS 链接")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	case "darwin":
		cmd = exec.Command("open", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	return cmd.Start()
}
