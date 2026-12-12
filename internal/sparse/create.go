// Package sparse manages sparse host files for virtual disks and snapshots.
package sparse

import "os"

// Create requires sparse support and never replaces an existing file.
func Create(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := Enable(f); err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		return err
	}
	return f.Sync()
}
