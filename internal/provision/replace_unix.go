//go:build !windows

package provision

import "os"

func replace(source, destination string) error { return os.Rename(source, destination) }
