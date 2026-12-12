//go:build !windows

package sparse

import "os"

// Enable is implicit on Unix filesystems that support holes.
func Enable(*os.File) error { return nil }
