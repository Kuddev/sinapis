package iosbuild

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

func openResumeDir(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(dir); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, errors.New("固件续传目录无效")
	}
	return os.OpenRoot(dir)
}

type storedPrefix struct {
	offset int64
	name   string
	info   os.FileInfo
}

func (rz *RemoteZIP) storedPrefix(root *os.Root, entry *zip.File) (*storedPrefix, error) {
	offset, err := entry.DataOffset()
	if err != nil {
		return nil, err
	}
	src := rz.source
	size := int64(entry.UncompressedSize64)
	if offset < 0 || offset > src.Size()-size {
		return nil, zip.ErrFormat
	}
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d\x00%08x\x00%s", src.URL(), src.ETag(), src.Size(), offset, size, entry.CRC32, entry.Name)
	name := fmt.Sprintf("%x.part", sha256.Sum256([]byte(key)))
	st, err := root.Lstat(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if st != nil && (!st.Mode().IsRegular() || st.Size() > size) {
		return nil, errors.New("固件续传文件无效")
	}
	return &storedPrefix{offset: offset, name: name, info: st}, nil
}

// A Store entry is byte-identical to its range. Replay its entire prefix
// into both digests before appending, even when it counted toward free space.
func (rz *RemoteZIP) resumeStored(ctx context.Context, root *os.Root, entry *zip.File, prefix *storedPrefix, buf []byte, progress func(string, int64)) (RemoteExtractedFile, error) {
	var result RemoteExtractedFile
	if prefix == nil {
		var err error
		prefix, err = rz.storedPrefix(root, entry)
		if err != nil {
			return result, err
		}
	}
	name, st := prefix.name, prefix.info
	size := int64(entry.UncompressedSize64)
	flags := os.O_RDWR
	if st == nil {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := root.OpenFile(name, flags, 0600)
	if err != nil {
		return result, err
	}
	defer f.Close()
	h, crc := sha256.New(), crc32.NewIEEE()
	hash := io.MultiWriter(h, crc)
	var done int64
	if st != nil {
		current, err := f.Stat()
		if err != nil || !os.SameFile(st, current) || st.Size() != current.Size() {
			return result, errors.New("固件续传文件已变化")
		}
		done, err = copyFirmware(ctx, hash, io.LimitReader(f, st.Size()), buf)
		if err != nil {
			return result, err
		}
		if done != st.Size() {
			return result, io.ErrUnexpectedEOF
		}
		if progress != nil && done > 0 {
			progress(entry.Name, done)
		}
	}
	if done < size {
		err := rz.source.FetchToWriter(ctx, prefix.offset+done, size-done, io.MultiWriter(f, hash), func(n int64) {
			if progress != nil {
				progress(entry.Name, n)
			}
		})
		if err != nil {
			return result, err
		}
	}
	if crc.Sum32() != entry.CRC32 {
		_ = f.Close()
		_ = root.Remove(name)
		return result, zip.ErrChecksum
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return result, err
	}
	return RemoteExtractedFile{Name: entry.Name, Path: filepath.Join(root.Name(), name), Bytes: size, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
