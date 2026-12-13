//go:build !linux && !windows

package vm

import "os"

func publishEFIVars(tmp, path string) error {
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	return os.Remove(tmp)
}
