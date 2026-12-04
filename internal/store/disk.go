package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Kuddev/sinapis/internal/filelock"
	"io"
	"os"
	"path/filepath"
)

// Each shard stays anchored to an open directory. All data and metadata access
// uses os.Root so a renamed parent or symlink cannot redirect it outside the cache.
type cacheFiles struct {
	*os.Root
	name string
}

func openCacheFiles(path, hash string) (*cacheFiles, error) {
	return openCacheShard(path, hash, true)
}

func openCacheShard(path, hash string, create bool) (*cacheFiles, error) {
	if create {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	relative := ""
	for _, component := range []string{"sha256", hash[:2]} {
		relative = filepath.Join(relative, component)
		info, err := root.Lstat(relative)
		if errors.Is(err, os.ErrNotExist) && create {
			err = root.Mkdir(relative, 0700)
			if err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
			info, err = root.Lstat(relative)
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("缓存目录不是普通目录：%s", relative)
		}
	}
	shard, err := root.OpenRoot(relative)
	if err != nil {
		return nil, err
	}
	return &cacheFiles{Root: shard, name: hash}, nil
}

// Legacy objects omitted the first two hash characters from their filename.
// The canonical object lock is held by the caller; also lock the old writer
// before renaming any completed or partial object in place.
func (d *cacheFiles) migrateLegacy(directory string) error {
	old := d.name[2:]
	found := false
	for _, suffix := range []string{"", ".part", ".json"} {
		if _, err := d.Lstat(old + suffix); err == nil {
			found = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !found {
		return nil
	}
	lock, err := filelock.Acquire(filepath.Join(directory, old+".lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	for _, suffix := range []string{".json", ".part", ""} {
		info, err := d.Lstat(old + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("legacy cache object is not a regular file")
		}
		if _, err = d.Lstat(d.name + suffix); err == nil {
			return errors.New("both legacy and canonical cache objects exist")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err = d.Rename(old+suffix, d.name+suffix); err != nil {
			return err
		}
	}
	return nil
}

func (d *cacheFiles) regular(suffix string) error {
	info, err := d.Lstat(d.name + suffix)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("缓存条目不是普通文件：%s", d.name+suffix)
	}
	return nil
}

func (d *cacheFiles) readMetadata() (partial, error) {
	var m partial
	if err := d.regular(".json"); err != nil {
		return m, err
	}
	f, err := d.Open(d.name + ".json")
	if err != nil {
		return m, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil {
		return m, err
	}
	if len(data) > 64<<10 {
		return m, errors.New("下载元信息超过 64 KiB")
	}
	return m, json.Unmarshal(data, &m)
}

func (d *cacheFiles) writeMetadata(m partial) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	name := ".sinapis-meta-" + hex.EncodeToString(nonce[:])
	f, err := d.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer d.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return d.Rename(name, d.name+".json")
}
