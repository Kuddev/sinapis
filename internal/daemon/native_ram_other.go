//go:build !linux

package daemon

import "os"

func nativeRAM(_ int, path string) (*os.File, string, error) {
	return nil, path, nil
}
