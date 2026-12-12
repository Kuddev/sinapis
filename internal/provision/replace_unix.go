//go:build !windows

package provision

import (
	"context"
	"os"
)

func openCheckpoint(path string) (*os.File, error) { return os.Open(path) }

func replace(_ context.Context, source, destination string) error {
	return os.Rename(source, destination)
}
