package iosbuild

import (
	"bytes"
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
	"time"
)

// GuestFile describes a prepared, signed CFW file. PreviousSHA256 binds a
// replacement to the expected restored file; an empty value requires a new path.
type GuestFile struct {
	Source         string `json:"source"`
	Target         string `json:"target"`
	SHA256         string `json:"sha256"`
	PreviousSHA256 string `json:"previous_sha256,omitempty"`
	Bytes          int64  `json:"bytes"`
	Mode           uint32 `json:"mode"`
}

type GuestFilesystem interface {
	Stat(context.Context, string) (RemoteFile, error)
	ReadFile(context.Context, string, io.Writer, int64) (int64, error)
	WriteFile(context.Context, string, io.Reader, int64, uint32) error
	Mkdir(context.Context, string, uint32) error
	Rename(context.Context, string, string, bool) error
	Remove(context.Context, string) error
	SetAttributes(context.Context, string, uint32, uint32, uint32) error
}

type GuestCommandRunner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

func ValidGuestTarget(name string) bool {
	if remotePath(name) != nil {
		return false
	}
	for _, root := range []string{"/mnt1/", "/mnt2/", "/mnt6/", "/mnt7/"} {
		if strings.HasPrefix(name, root) && name != strings.TrimSuffix(root, "/") {
			return true
		}
	}
	return false
}

func validHash(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(value) == value
}

// CheckGuestFiles validates all local files before a guest is modified.
func CheckGuestFiles(ctx context.Context, directory string, files []GuestFile) error {
	if !filepath.IsAbs(directory) || len(files) == 0 || len(files) > 65536 {
		return errors.New("invalid CFW payload directory or file count")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	targets := map[string]bool{}
	for _, file := range files {
		if !ValidGuestTarget(file.Target) || safeArchiveName(file.Source) != nil || file.Bytes < 0 || file.Bytes > 8<<30 || file.Mode&^uint32(07777) != 0 || file.Mode == 0 || !validHash(file.SHA256) || (file.PreviousSHA256 != "" && !validHash(file.PreviousSHA256)) || targets[file.Target] {
			return fmt.Errorf("invalid CFW payload file: %s", file.Target)
		}
		targets[file.Target] = true
		info, err := root.Lstat(filepath.FromSlash(file.Source))
		if err != nil || !info.Mode().IsRegular() || info.Size() != file.Bytes {
			return fmt.Errorf("CFW source missing or changed: %s", file.Source)
		}
		f, err := root.Open(filepath.FromSlash(file.Source))
		if err != nil {
			return err
		}
		h := sha256.New()
		n, copyErr := io.CopyBuffer(h, &contextReader{ctx: ctx, r: f}, make([]byte, 64<<10))
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		if n != file.Bytes || hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
			return fmt.Errorf("CFW source hash mismatch: %s", file.Source)
		}
	}
	return nil
}

// InstallGuestFiles stages and reads back each file before atomic replacement.
// It keeps existing guest files until their replacement is complete, and skips
// already verified replacements when an interrupted installation is retried.
func InstallGuestFiles(ctx context.Context, directory string, files []GuestFile, fs GuestFilesystem, guest GuestCommandRunner, emit func(string)) error {
	if err := CheckGuestFiles(ctx, directory, files); err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	for index, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		progress := func(phase string, size int64) *guestTransferProgress {
			return newGuestTransferProgress(emit, fmt.Sprintf("%s %d/%d %s", phase, index+1, len(files), file.Target), size)
		}
		if err := guestParents(ctx, fs, path.Dir(file.Target)); err != nil {
			return err
		}
		current, exists, err := guestFileHash(ctx, fs, file.Target, progress("核对已有文件", file.Bytes))
		if err != nil {
			return err
		}
		if current == file.SHA256 {
			if err := fs.SetAttributes(ctx, file.Target, 0, 0, file.Mode); err != nil {
				return err
			}
			if emit != nil {
				emit("已核对并保留 " + file.Target)
			}
			continue
		}
		if exists && (file.PreviousSHA256 == "" || current != file.PreviousSHA256) {
			return fmt.Errorf("guest file differs from the expected restored file: %s", file.Target)
		}
		if !exists && file.PreviousSHA256 != "" {
			return fmt.Errorf("expected restored guest file is missing: %s", file.Target)
		}
		temp := file.Target + ".sinapis-" + file.SHA256[:16] + ".partial"
		staged := false
		if info, err := fs.Stat(ctx, temp); err == nil {
			if info.Mode&0170000 != 0100000 {
				return fmt.Errorf("nonregular guest staging path: %s", temp)
			}
			if info.Size == uint64(file.Bytes) {
				hash, _, err := guestFileHash(ctx, fs, temp, progress("核对上次上传", file.Bytes))
				if err != nil {
					return err
				}
				staged = hash == file.SHA256
			}
			if !staged {
				if err = fs.Remove(ctx, temp); err != nil {
					return err
				}
			}
		} else if !missingGuest(err) {
			return err
		}
		if !staged {
			in, err := root.Open(filepath.FromSlash(file.Source))
			if err != nil {
				return err
			}
			h := sha256.New()
			err = fs.WriteFile(ctx, temp, io.TeeReader(in, io.MultiWriter(h, progress("上传文件", file.Bytes))), file.Bytes, file.Mode)
			err = errors.Join(err, in.Close())
			if err != nil {
				return err
			}
			if hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
				return fmt.Errorf("CFW source changed during upload: %s", file.Source)
			}
			hash, _, err := guestFileHash(ctx, fs, temp, progress("读回校验", file.Bytes))
			if err != nil {
				return err
			}
			if hash != file.SHA256 {
				return fmt.Errorf("guest CFW readback mismatch: %s", file.Target)
			}
		}
		if err = fs.SetAttributes(ctx, temp, 0, 0, file.Mode); err != nil {
			return err
		}
		if err = fs.Rename(ctx, temp, file.Target, exists); err != nil {
			return err
		}
		if emit != nil {
			emit("已验证并安装 " + file.Target)
		}
	}
	_, err = guest.Run(ctx, "/bin/sync")
	return err
}

func missingGuest(err error) bool {
	var status *SFTPError
	return errors.As(err, &status) && status.Code == 2
}

func guestFileHash(ctx context.Context, fs GuestFilesystem, name string, progress *guestTransferProgress) (string, bool, error) {
	info, err := fs.Stat(ctx, name)
	if missingGuest(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Mode&0170000 != 0100000 || info.Size > 8<<30 {
		return "", true, fmt.Errorf("invalid guest file: %s", name)
	}
	h := sha256.New()
	progress.total = int64(info.Size)
	n, err := fs.ReadFile(ctx, name, io.MultiWriter(h, progress), int64(info.Size))
	if err != nil {
		return "", true, err
	}
	if uint64(n) != info.Size {
		return "", true, errors.New("guest file changed during hashing")
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}

type guestTransferProgress struct {
	emit         func(string)
	phase        string
	bytes, total int64
	last         time.Time
}

func newGuestTransferProgress(emit func(string), phase string, total int64) *guestTransferProgress {
	p := &guestTransferProgress{emit: emit, phase: phase, total: total, last: time.Now()}
	if emit != nil {
		emit(phase)
	}
	return p
}

func (p *guestTransferProgress) Write(data []byte) (int, error) {
	p.bytes += int64(len(data))
	if p.emit != nil && (p.bytes == p.total || time.Since(p.last) >= 500*time.Millisecond) {
		p.emit(fmt.Sprintf("%s · %d/%d bytes", p.phase, p.bytes, p.total))
		p.last = time.Now()
	}
	return len(data), nil
}

func guestParents(ctx context.Context, fs GuestFilesystem, directory string) error {
	parts := strings.Split(strings.TrimPrefix(directory, "/"), "/")
	current := ""
	for i, part := range parts {
		current += "/" + part
		info, err := fs.Stat(ctx, current)
		if missingGuest(err) && i > 0 {
			if err = fs.Mkdir(ctx, current, 0755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode&0170000 != 0040000 {
			return fmt.Errorf("guest parent is not a directory: %s", current)
		}
	}
	return nil
}

func EnsureGuestDirectory(ctx context.Context, fs GuestFilesystem, directory string) error {
	if !ValidGuestTarget(directory) {
		return errors.New("guest directory is outside mounted volumes")
	}
	return guestParents(ctx, fs, directory)
}

// ReadGuestBytes reads small metadata through the same authenticated session.
func ReadGuestBytes(ctx context.Context, fs GuestFilesystem, name string, limit int64) ([]byte, error) {
	var out bytes.Buffer
	_, err := fs.ReadFile(ctx, name, &out, limit)
	return out.Bytes(), err
}
