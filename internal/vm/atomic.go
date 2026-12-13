package vm

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func regularRead(path string, limit int64) ([]byte, error) {
	stat, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > limit {
		return nil, fmt.Errorf("metadata must be a regular file no larger than %d bytes: %s", limit, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(stat, opened) {
		return nil, errors.New("metadata changed while opening")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("metadata grew past limit")
	}
	return b, nil
}
func atomicWrite(path string, data []byte) error {
	if stat, err := os.Lstat(path); err == nil && !stat.Mode().IsRegular() {
		return errors.New("atomic destination is not a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sinapis-write-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if err = f.Chmod(0600); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = replaceFile(tmp, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}
func plainDirectory(path string, create bool) error {
	stat, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && create {
		if err = os.MkdirAll(path, 0700); err != nil {
			return err
		}
		stat, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if !stat.IsDir() || stat.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("expected ordinary directory: %s", path)
	}
	return nil
}
