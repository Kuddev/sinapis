package engine

import (
	"os/exec"
	"runtime"
	"strings"

	"github.com/Kuddev/sinapis/internal/framebus"
)

// ConfigureFrameTextures requests optional F7 companions on the daemon's
// graphical command. Older producers continue to publish complete BGRA slots.
func ConfigureFrameTextures(cmd *exec.Cmd) {
	if runtime.GOOS == "windows" {
		configureWindowsFrameTextures(cmd, runtime.GOARCH)
	}
}

func configureWindowsFrameTextures(cmd *exec.Cmd, arch string) {
	env := cmd.Env
	if env == nil {
		env = cmd.Environ()
	}
	// Windows keys are case-insensitive. Keep the last command override and
	// pass one literal 0 or 1 to the native producer.
	out := make([]string, 0, len(env)+1)
	var setting string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, framebus.D3D11SharedEnv) {
			setting = value
		} else {
			out = append(out, entry)
		}
	}
	value := "0"
	if framebus.WantsD3D11Texture(arch, setting) {
		value = "1"
	}
	cmd.Env = append(out, framebus.D3D11SharedEnv+"="+value)
}
