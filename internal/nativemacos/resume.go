package nativemacos

import (
	"archive/zip"
	"bufio"
	"compress/flate"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/vm"
)

type extraction struct {
	image                  Image
	target, part, expected string
	compressed             bool
}

func (r *IPSW) extraction(kind Component, target, expected string) (extraction, error) {
	img, err := r.validate(kind, expected)
	if err != nil {
		return extraction{}, err
	}
	if target == "" {
		return extraction{}, errors.New("缺少提取目标")
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return extraction{}, err
	}
	// No remote URL, credentials or firmware paths in staging filenames.
	key := sha256.New()
	if r.source != nil {
		fmt.Fprintf(key, "range%q:%q:%d", r.source.URL(), r.source.ETag(), r.source.Size())
	} else {
		fmt.Fprintf(key, "file%q:%d:%d", r.local.Name(), r.stat.Size(), r.stat.ModTime().UnixNano())
	}
	fmt.Fprintf(key, ":%q:%q:%#v", filepath.Base(target), strings.ToLower(expected), img)
	part := filepath.Join(filepath.Dir(target), fmt.Sprintf(".sinapis-%x.part", key.Sum(nil)[:16]))
	return extraction{img, target, part, expected, r.source != nil && img.Method == zip.Deflate}, nil
}

func (x extraction) size() int64 {
	if x.compressed {
		return x.image.CompressedBytes
	}
	return x.image.Bytes
}

func (x extraction) prefix() (int64, error) {
	st, err := os.Lstat(x.part)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() || st.Size() > x.size() {
		return 0, errors.New("恢复组件的断点文件无效")
	}
	return st.Size(), vm.CheckPrivateDisk(x.part)
}

// RequiredBytes includes only missing bytes and (for remote Deflate)
// temporary compressed storage. Completed destinations must verify first.
func (r *IPSW) RequiredBytes(ctx context.Context, kind Component, target, expected string) (uint64, error) {
	x, err := r.extraction(kind, target, expected)
	if err != nil {
		return 0, err
	}
	if _, ok, err := r.existing(ctx, x); ok || err != nil {
		return 0, err
	}
	return x.remaining()
}

func (x extraction) remaining() (uint64, error) {
	prefix, err := x.prefix()
	if err != nil {
		return 0, err
	}
	n := uint64(x.size() - prefix)
	if x.compressed {
		n += uint64(x.image.Bytes)
	}
	return n, nil
}

func (r *IPSW) existing(ctx context.Context, x extraction) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	f, st, err := openRegular(x.target)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if st.Size() != x.image.Bytes {
		return "", true, os.ErrExist
	}
	hash, err := r.verifyStream(ctx, x.image, f, io.Discard, x.expected)
	if err != nil {
		return "", true, err
	}
	return hash, true, nil
}

// ExtractResumable serializes retries across processes. Store entries append
// directly to the final data. Remote Deflate resumes compressed bytes because
// the decompressor needs the entire prefix. Local Deflate replays from disk.
func (r *IPSW) ExtractResumable(ctx context.Context, kind Component, target, expected string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	x, err := r.extraction(kind, target, expected)
	if err != nil {
		return "", err
	}
	lock, err := filelock.Acquire(x.part + ".lock")
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if x.compressed {
		stale := x.part + ".out"
		if st, e := os.Lstat(stale); e == nil {
			if !st.Mode().IsRegular() || vm.CheckPrivateDisk(stale) != nil {
				return "", errors.New("解压暂存文件无效")
			}
			if err := os.Remove(stale); err != nil {
				return "", err
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
	}
	if hash, ok, err := r.existing(ctx, x); ok || err != nil {
		if ok && err == nil && x.compressed {
			// Recovery after publication but before removing compressed staging.
			if _, e := x.prefix(); e == nil {
				os.Remove(x.part)
			}
		}
		return hash, err
	}
	need, err := x.remaining()
	if err != nil {
		return "", err
	}
	if err = host.RequireDiskBytes(filepath.Dir(x.target), need); err != nil {
		return "", err
	}
	file, err := os.OpenFile(x.part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	remove := false
	defer func() {
		if file != nil {
			file.Close()
		}
		if remove {
			os.Remove(x.part)
		}
	}()
	before, err := file.Stat()
	if err != nil {
		return "", err
	}
	prefix, err := x.prefix()
	if err != nil {
		return "", err
	}
	if st, err := os.Lstat(x.part); err != nil || !os.SameFile(st, before) || prefix != before.Size() {
		return "", errors.New("断点文件已被替换")
	}
	if _, err = file.Seek(prefix, io.SeekStart); err != nil {
		return "", err
	}
	// A completed transfer can be verified after a crash without contacting
	// the CDN for the local ZIP header again.
	if n := x.size() - prefix; n > 0 {
		f, off, entryErr := r.entry(ctx, x.image)
		if entryErr != nil {
			return "", entryErr
		}
		if r.source != nil {
			err = r.source.FetchToWriter(ctx, off+prefix, n, file, nil)
		} else if f.Method == zip.Store {
			err = copyContext(ctx, file, io.NewSectionReader(r.local, off+prefix, n), n)
		} else {
			err = appendLocal(ctx, f, file, prefix, n)
		}
		if err != nil {
			return "", err
		}
	}
	if err = file.Sync(); err != nil {
		return "", err
	}
	// Reopen read-only after flushing. Windows may update the last-write
	// time only when the final writable handle closes.
	if err = file.Close(); err != nil {
		return "", err
	}
	file, verified, err := openRegular(x.part)
	if err != nil {
		return "", err
	}
	if !os.SameFile(before, verified) || verified.Size() != x.size() {
		return "", errors.New("断点文件已变化")
	}
	var hash string
	output := file
	if x.compressed {
		output, err = os.OpenFile(x.part+".out", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		defer os.Remove(output.Name())
		defer output.Close()
		raw := bufio.NewReaderSize(file, 64<<10)
		inflater := flate.NewReader(raw)
		hash, err = r.verifyStream(ctx, x.image, inflater, output, x.expected)
		inflater.Close()
		if err == nil {
			if _, extra := raw.ReadByte(); extra != io.EOF {
				err = zip.ErrFormat
			}
		}
	} else {
		hash, err = r.verifyStream(ctx, x.image, file, io.Discard, x.expected)
	}
	if err != nil {
		// Keep complete compressed bytes on host I/O failures, including
		// running out of disk space during inflation.
		var pathErr *os.PathError
		remove = ctx.Err() == nil && !errors.As(err, &pathErr)
		return "", err
	}
	st, err := output.Stat()
	if err != nil {
		return "", err
	}
	if x.compressed {
		if err := output.Sync(); err != nil {
			return "", err
		}
	}
	if err = errors.Join(output.Close(), ctx.Err()); err != nil {
		return "", err
	}
	if now, err := os.Lstat(output.Name()); err != nil || !os.SameFile(st, now) || now.Size() != x.image.Bytes || !x.compressed && !now.ModTime().Equal(st.ModTime()) {
		return "", errors.New("发布时恢复组件已变化")
	}
	if err = vm.CheckPrivateDisk(output.Name()); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = publishBundle(output.Name(), x.target); err != nil {
		return "", err
	}
	remove = x.compressed
	return hash, nil
}

func appendLocal(ctx context.Context, f *zip.File, out *os.File, prefix, n int64) error {
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	if err := copyContext(ctx, io.Discard, src, prefix); err != nil {
		return err
	}
	return copyContext(ctx, out, src, n)
}

func copyContext(ctx context.Context, dst io.Writer, src io.Reader, n int64) error {
	buf := make([]byte, 128<<10)
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := buf[:min(n, int64(len(buf)))]
		if _, err := io.ReadFull(src, b); err != nil {
			return err
		}
		if k, err := dst.Write(b); err != nil {
			return err
		} else if k != len(b) {
			return io.ErrShortWrite
		}
		n -= int64(len(b))
	}
	return nil
}
