package nativeios

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const guestResourcePrefix = "VPhone.bundle/Contents/Resources/guest-resources/"

func vphoneArchive() guestMember {
	return guestMember{"VPhone-2.17.1.zip", 43422675, 0, "3aa6b4e97278b2fa4d0cede80569f135316310d69daf75ecd5a4ccfdd0b317e9"}
}

type guestMember struct {
	name string
	size int64
	mode os.FileMode
	sum  string
}

func (f guestMember) verify(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != f.size {
		return fmt.Errorf("expected %s: %d bytes", f.name, f.size)
	}
	n, hash, err := digestFile(ctx, path)
	if err != nil {
		return err
	}
	if n != f.size || hash != f.sum {
		return fmt.Errorf("guest input SHA-256 mismatch: %s", f.name)
	}
	return nil
}

func (m guestMember) readResource(name string) ([]byte, error) {
	z, err := zip.OpenReader(name)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	var found *zip.File
	for _, f := range z.File {
		if f.Name != guestResourcePrefix+m.name {
			continue
		}
		if found != nil || !f.Mode().IsRegular() || f.UncompressedSize64 != uint64(m.size) {
			return nil, errors.New("invalid or duplicate guest resource")
		}
		found = f
	}
	if found == nil {
		return nil, errors.New("guest resource missing")
	}
	in, err := found.Open()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(in, m.size+1))
	return data, errors.Join(err, in.Close())
}

func (f guestMember) write(ctx context.Context, dir string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != f.size || hex.EncodeToString(sum[:]) != f.sum {
		return fmt.Errorf("guest member mismatch: %s", f.name)
	}
	dest := filepath.Join(dir, filepath.FromSlash(f.name))
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, f.mode)
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	return f.verify(ctx, dest)
}
