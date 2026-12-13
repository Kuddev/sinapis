package store

import (
	"errors"
	"io/fs"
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
	root, err := os.OpenRoot(c.Root)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat("sha256")
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("缓存目录不是普通目录：sha256")
	}
	dirs, err := fs.ReadDir(root.FS(), "sha256")
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if !dir.IsDir() || len(dir.Name()) != 2 {
			continue
		}
		files, err := fs.ReadDir(root.FS(), "sha256/"+dir.Name())
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			name := file.Name()
			partial := strings.HasSuffix(name, ".part")
			hash := strings.TrimSuffix(name, ".part")
			if len(hash) == 62 {
				hash = dir.Name() + hash
			}
			if !strings.HasPrefix(hash, dir.Name()) {
				continue
			}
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
	refs, err := c.refsLock()
	if err != nil {
		return err
	}
	defer refs.Close()
	referenced, err := c.referenced(hash)
	if err != nil {
		return err
	}
	if referenced {
		return ErrReferenced
	}
	path, err := c.Path(hash)
	if err != nil {
		return err
	}
	disk, err := openCacheShard(c.Root, strings.ToLower(hash), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer disk.Close()
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = disk.migrateLegacy(filepath.Dir(path)); err != nil {
		return err
	}
	for _, suffix := range []string{"", ".part", ".json"} {
		if err := disk.regular(suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, suffix := range []string{"", ".part", ".json"} {
		if err := disk.Remove(disk.name + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return disk.RemoveAll(disk.name + ".chunks")
}
