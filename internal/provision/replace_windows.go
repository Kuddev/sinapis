//go:build windows

package provision

import (
	"context"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// An inventory reader keeps its version while the worker replaces the name.
// os.Open omits FILE_SHARE_DELETE, which can block MoveFileEx in either order.
func openCheckpoint(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

func replace(ctx context.Context, source, destination string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	// Some filesystems cannot replace an open destination even with delete
	// sharing. Keep the flushed temporary file intact until the reader exits.
	for delay := time.Millisecond; ; delay *= 2 {
		if err := ctx.Err(); err != nil {
			return err
		}
		err = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
		if (err != windows.ERROR_SHARING_VIOLATION && err != windows.ERROR_ACCESS_DENIED) || delay > 64*time.Millisecond {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}
