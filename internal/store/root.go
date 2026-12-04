package store

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/filelock"
)

// DataRoot upgrades the daemon-owned preview cache directory before operations
// begin. The caller holds the daemon lock for this data tree.
func DataRoot(dataDir string) (string, error) {
	target := filepath.Join(dataDir, "store")
	legacy := filepath.Join(dataDir, "downloads")
	if !filepath.IsAbs(dataDir) {
		return "", errors.New("data root must be absolute")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return "", err
	}
	lock, err := filelock.Acquire(filepath.Join(dataDir, "store-migration.lock"))
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if _, err := os.Lstat(target); err == nil {
		return target, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	info, err := os.Lstat(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return target, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("legacy cache must be an ordinary directory")
	}
	old, err := New(legacy, "")
	if err != nil {
		return "", err
	}
	defer old.Close()
	entries, err := old.List()
	if err != nil {
		return "", err
	}
	locks := []*filelock.Lock{}
	defer func() {
		for _, lock := range locks {
			lock.Close()
		}
	}()
	seen := map[string]bool{}
	for _, entry := range entries {
		if seen[entry.SHA256] {
			continue
		}
		seen[entry.SHA256] = true
		path, _ := old.Path(entry.SHA256)
		for _, name := range []string{path, filepath.Join(filepath.Dir(path), entry.SHA256[2:])} {
			lock, err := filelock.Acquire(name + ".lock")
			if err != nil {
				return "", err
			}
			locks = append(locks, lock)
		}
	}
	if err = os.Rename(legacy, target); err != nil {
		return "", err
	}
	return target, nil
}
