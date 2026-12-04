package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// OpenFolder shows an existing absolute directory in the system file manager.
// Unlike OpenPath it accepts directories, while still refusing executable files.
func OpenFolder(path string) error {
	if !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return fmt.Errorf("app: folder must be an absolute local path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("app: %q is not a directory", path)
	}
	if err, handled := driverOpenPath(path); handled {
		return err
	}
	return nativeOpenURL(openPathTarget(runtime.GOOS, path))
}
