package iosbuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
)

type CopiedFile struct {
	Path           string `json:"path"`
	Bytes          int64  `json:"bytes"`
	ObservedSHA256 string `json:"observed_sha256"`
}

type CopyResult struct {
	Directory string       `json:"directory"`
	Bytes     int64        `json:"bytes"`
	Files     []CopiedFile `json:"files"`
}

// CopyTree reads a driver bundle or another bounded subtree from the guest's
// mounted volume. It refuses symlinks and special files, uses an anchored local
// directory and publishes no completion marker until every file was copied.
func (s *SFTP) CopyTree(ctx context.Context, guestDirectory, localDirectory string, maxBytes int64, progress func(int64)) (CopyResult, error) {
	var result CopyResult
	if err := remotePath(guestDirectory); err != nil {
		return result, err
	}
	if !filepath.IsAbs(localDirectory) || maxBytes <= 0 || maxBytes > 8<<30 {
		return result, errors.New("本地目录或客体复制大小限制无效")
	}
	info, err := s.Stat(ctx, guestDirectory)
	if err != nil {
		return result, err
	}
	if info.Mode&0170000 != 0040000 {
		return result, errors.New("客体复制来源不是普通目录")
	}
	if err := os.MkdirAll(filepath.Dir(localDirectory), 0700); err != nil {
		return result, err
	}
	if err := os.Mkdir(localDirectory, 0700); err != nil {
		return result, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(localDirectory)
		}
	}()
	root, err := os.OpenRoot(localDirectory)
	if err != nil {
		return result, err
	}
	defer root.Close()
	result.Directory = localDirectory
	count := 0
	var copyDirectory func(string, string, int) error
	copyDirectory = func(remote, relative string, depth int) error {
		if depth > 32 {
			return errors.New("客体目录深度超过限制")
		}
		entries, err := s.ReadDir(ctx, remote)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			count++
			if count > 16384 {
				return errors.New("客体目录文件数超过限制")
			}
			next := path.Join(relative, entry.Name)
			if err := safeArchiveName(next); err != nil {
				return err
			}
			switch entry.Mode & 0170000 {
			case 0040000:
				if err := root.Mkdir(next, 0700); err != nil {
					return err
				}
				if err := copyDirectory(path.Join(remote, entry.Name), next, depth+1); err != nil {
					return err
				}
			case 0100000:
				if entry.Size > uint64(maxBytes-result.Bytes) {
					return errors.New("客体目录超过复制大小限制")
				}
				out, err := root.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return err
				}
				hash := sha256.New()
				n, readErr := s.ReadFile(ctx, path.Join(remote, entry.Name), io.MultiWriter(out, hash), int64(entry.Size))
				syncErr := out.Sync()
				closeErr := out.Close()
				if readErr != nil {
					return readErr
				}
				if syncErr != nil {
					return syncErr
				}
				if closeErr != nil {
					return closeErr
				}
				if n != int64(entry.Size) {
					return fmt.Errorf("客体文件 %s 在复制时改变了大小", entry.Name)
				}
				if err := root.Chmod(next, os.FileMode(entry.Mode&0777)); err != nil {
					return err
				}
				result.Bytes += n
				result.Files = append(result.Files, CopiedFile{Path: next, Bytes: n, ObservedSHA256: hex.EncodeToString(hash.Sum(nil))})
				if progress != nil {
					progress(result.Bytes)
				}
			default:
				return fmt.Errorf("客体目录包含非普通条目：%s", entry.Name)
			}
		}
		return nil
	}
	if err := copyDirectory(guestDirectory, "", 0); err != nil {
		return CopyResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return CopyResult{}, err
	}
	complete = true
	return result, nil
}
