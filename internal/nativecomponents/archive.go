package nativecomponents

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type installedFile struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type unpacker struct {
	root  *os.Root
	files map[string]installedFile
	names map[string]string
	total int64
}

func (u *unpacker) add(ctx context.Context, name string, r io.Reader, size int64, mode os.FileMode) error {
	if !safeName(name) || size < 0 || size > maxFileBytes || u.total > maxPackageBytes-size || len(u.files) >= maxFiles {
		return fmt.Errorf("invalid or oversized component file %q", name)
	}
	// Detect collisions in intermediate directories too (Bin/a and bin/b).
	for current := name; current != "."; current = path.Dir(current) {
		key := strings.ToLower(current)
		if previous, ok := u.names[key]; ok && previous != current {
			return fmt.Errorf("component paths differ only by case: %s / %s", previous, current)
		}
		u.names[key] = current
	}
	if err := u.root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0700); err != nil {
		return err
	}
	f, err := u.root.OpenFile(filepath.FromSlash(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|mode.Perm()&0111)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), &contextReader{ctx, io.LimitReader(r, size+1)})
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("component file size mismatch: %s", name)
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	u.files[name] = installedFile{SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: n}
	u.total += n
	return nil
}

func (u *unpacker) source(ctx context.Context, s Source, cached, scratch string) error {
	if s.File != "" {
		f, err := os.Open(cached)
		if err != nil {
			return err
		}
		defer f.Close()
		return u.add(ctx, s.File, f, s.Artifact.Size, 0600)
	}
	if s.ZIPEntry != "" {
		outer, err := zip.OpenReader(cached)
		if err != nil {
			return err
		}
		defer outer.Close()
		var selected *zip.File
		for _, f := range outer.File {
			if f.Name != s.ZIPEntry {
				continue
			}
			if selected != nil {
				return errors.New("duplicate component runtime ZIP")
			}
			selected = f
		}
		if selected == nil || !selected.Mode().IsRegular() || selected.UncompressedSize64 > uint64(maxFileBytes) {
			return fmt.Errorf("component runtime ZIP missing or invalid: %s", s.ZIPEntry)
		}
		r, err := selected.Open()
		if err != nil {
			return err
		}
		defer r.Close()
		f, err := os.CreateTemp(scratch, "runtime-*.zip")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		n, copyErr := io.Copy(f, &contextReader{ctx, io.LimitReader(r, int64(selected.UncompressedSize64)+1)})
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		if n != int64(selected.UncompressedSize64) {
			return errors.New("component runtime ZIP size mismatch")
		}
		cached = f.Name()
	}
	z, err := zip.OpenReader(cached)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) > maxFiles {
		return errors.New("component ZIP has too many entries")
	}
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if !safeName(strings.TrimSuffix(f.Name, "/")) {
				return fmt.Errorf("invalid component directory %q", f.Name)
			}
			continue
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(maxFileBytes) {
			return fmt.Errorf("invalid component ZIP entry %q", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		err = u.add(ctx, f.Name, r, int64(f.UncompressedSize64), f.Mode())
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
