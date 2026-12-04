package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/filelock"
)

type Entry struct {
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Partial bool   `json:"partial"`
}

func (c *Cache) List() ([]Entry, error) {
	result := []Entry{}
	dirs, err := os.ReadDir(filepath.Join(c.Root, "sha256"))
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if !dir.IsDir() || len(dir.Name()) != 2 {
			continue
		}
		files, err := os.ReadDir(filepath.Join(c.Root, "sha256", dir.Name()))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			name := file.Name()
			partial := strings.HasSuffix(name, ".part")
			hash := dir.Name() + strings.TrimSuffix(name, ".part")
			if _, err := c.Path(hash); err != nil {
				continue
			}
			info, err := file.Info()
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			result = append(result, Entry{SHA256: hash, Bytes: info.Size(), Partial: partial})
		}
	}
	return result, nil
}

// Remove deletes one explicitly selected cache entry. It refuses active downloads
// and never follows paths outside the content-addressed cache.
func (c *Cache) Remove(hash string) error {
	path, err := c.Path(hash)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Dir(path)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	for _, target := range []string{path, path + ".part", path + ".json"} {
		if err := regular(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, target := range []string{path, path + ".part", path + ".json"} {
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
