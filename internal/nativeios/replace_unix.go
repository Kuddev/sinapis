//go:build !windows

package nativeios

import "os"

func replace(source, destination string) error { return os.Rename(source, destination) }
