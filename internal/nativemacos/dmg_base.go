package nativemacos

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/vm"
)

// DMGBase describes the expanded device image, including its partition map.
// VirtualBytes may reserve additional sparse capacity beyond those sectors.
type DMGBase struct {
	Expanded     ImagePin
	VirtualBytes int64
}

// ImportExpanded installs a pre-expanded local disk as a shared template.
// Keep the source unchanged and publish the entire directory exclusively.
func (b DMGBase) ImportExpanded(ctx context.Context, path, dest string) error {
	f, st, err := openRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if st.Size() != b.Expanded.Bytes {
		return errors.New("unpacked DMG length mismatch")
	}
	return b.publish(ctx, dest, func(dst io.Writer) error {
		if err := copyContext(ctx, dst, f, st.Size()); err != nil {
			return err
		}
		now, err := f.Stat()
		if err != nil || st.Size() != now.Size() || !st.ModTime().Equal(now.ModTime()) {
			return errors.New("unpacked DMG changed during import")
		}
		return nil
	})
}

// DMGExpander consumes the complete decrypted container and emits the
// unwrapped sectors. A nil expander is only valid for a flat device image.
type DMGExpander func(context.Context, io.Reader, io.Writer) error

// ImportAEA streams the encrypted OS entry to a local helper, optionally
// unpacks the DMG, then publishes the pinned raw disk. No intermediate
// plaintext DMG is written. A failed final authentication discards the disk.
func (b DMGBase) ImportAEA(ctx context.Context, r *IPSW, dest string, cipher, plain ImagePin, decrypt AEADecryptor, expand DMGExpander) error {
	if r == nil {
		return errors.New("missing IPSW")
	}
	return b.publish(ctx, dest, func(dst io.Writer) error {
		if expand == nil {
			return r.DecryptAEA(ctx, SystemImage, cipher, plain, decrypt, dst)
		}
		pipe, out := io.Pipe()
		child, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			err := r.DecryptAEA(child, SystemImage, cipher, plain, decrypt, out)
			out.CloseWithError(err)
			done <- err
		}()
		err := expand(child, pipe, dst)
		pipe.CloseWithError(err)
		if err != nil {
			cancel()
		}
		return errors.Join(err, <-done)
	})
}

func (b DMGBase) publish(ctx context.Context, dest string, produce func(io.Writer) error) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || !b.Expanded.valid() {
		return errors.New("invalid shared base path or expanded disk pin")
	}
	if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return os.ErrExist
		}
		return err
	}
	parent := filepath.Dir(dest)
	if st, e := os.Lstat(parent); e != nil || !st.IsDir() {
		return errors.New("shared base requires a regular parent directory")
	}
	stage, err := os.MkdirTemp(parent, ".sinapis-base-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(stage))
		}
	}()
	disk := vm.BaseImport{Bytes: b.Expanded.Bytes, VirtualBytes: b.VirtualBytes, SHA256: b.Expanded.SHA256}
	if err = disk.WriteBase(ctx, stage, produce); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return publishBundle(stage, dest)
}
