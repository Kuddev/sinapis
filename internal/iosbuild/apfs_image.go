package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// APFSImage owns a native helper process for one disposable filesystem image.
// The filesystem runs inside the helper and is never mounted on the host.
type APFSImage struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      io.ReadCloser
	cancel   context.CancelFunc
	log      *imageLog
	writable bool
	closed   bool
	failure  error
	closeErr error
}

func OpenAPFSImage(ctx context.Context, helper, image string, writable bool) (*APFSImage, error) {
	return openAPFSImage(ctx, helper, image, writable, 0, 0, 0, 0)
}

func OpenAPFSImageWithVolume(ctx context.Context, helper, image string, writable bool, part, vol uint32) (*APFSImage, error) {
	return openAPFSImage(ctx, helper, image, writable, part, vol, 0, 0)
}

// OpenAPFSImageSlice mounts a byte-sliced APFS partition (offset/size from
// ParseGPT, supporting both 512-byte and 4096-byte logical sectors) at volume vol.
func OpenAPFSImageSlice(ctx context.Context, helper, image string, writable bool, offset, size uint64, vol uint32) (*APFSImage, error) {
	if size == 0 || offset%512 != 0 || size%512 != 0 {
		return nil, errors.New("APFS partition slice offset and size must be 512-byte aligned and non-zero")
	}
	return openAPFSImage(ctx, helper, image, writable, 0, vol, offset, size)
}

func openAPFSImage(ctx context.Context, helper, image string, writable bool, part, vol uint32, offset, size uint64) (*APFSImage, error) {
	for _, file := range []string{helper, image} {
		if !filepath.IsAbs(file) || strings.ContainsAny(file, "\x00\r\n") {
			return nil, errors.New("APFS helper and image paths must be absolute")
		}
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("APFS input is not a regular file: %s", file)
		}
	}
	child, cancel := context.WithCancel(ctx)
	mode := "read"
	if writable {
		mode = "write"
	}
	args := []string{"session", image, mode}
	if size > 0 {
		args = append(args, fmt.Sprintf("offset=%d", offset), fmt.Sprintf("size=%d", size), fmt.Sprintf("vol=%d", vol))
	} else if part > 0 || vol > 0 {
		args = append(args, fmt.Sprintf("part=%d", part), fmt.Sprintf("vol=%d", vol))
	}
	cmd := exec.CommandContext(child, helper, args...)
	hideProcessWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	s := &APFSImage{cmd: cmd, cancel: cancel, log: &imageLog{}, writable: writable}
	cmd.Stderr = s.log
	var err error
	if s.in, err = cmd.StdinPipe(); err != nil {
		cancel()
		return nil, err
	}
	if s.out, err = cmd.StdoutPipe(); err != nil {
		cancel()
		s.in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		s.in.Close()
		s.out.Close()
		return nil, err
	}
	if _, err = s.Stat(ctx, "/"); err != nil {
		s.Abort()
		return nil, fmt.Errorf("open APFS image: %w", err)
	}
	return s, nil
}

func (s *APFSImage) request(ctx context.Context, op uint32, name string, mode uint32, source io.Reader, size uint64, out io.Writer, limit uint64) (uint64, error) {
	var consume func(io.Reader) error
	if out != nil {
		consume = func(r io.Reader) error {
			_, err := io.Copy(out, r)
			return err
		}
	}
	return s.exchange(ctx, op, name, mode, source, size, consume, limit, false)
}

// streamFile lends a single bounded response to a synchronous consumer. It
// must finish reading before returning and cannot call back into this image.
func (s *APFSImage) streamFile(ctx context.Context, name string, size int64, consume func(io.Reader) error) error {
	if size < 0 || size > 8<<30 || consume == nil {
		return errors.New("invalid APFS stream request")
	}
	_, err := s.exchange(ctx, 2, name, 0, nil, 0, consume, uint64(size), true)
	return err
}

func (s *APFSImage) exchange(ctx context.Context, op uint32, name string, mode uint32, source io.Reader, size uint64, consume func(io.Reader) error, limit uint64, exact bool) (result uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, os.ErrClosed
	}
	if s.failure != nil {
		return 0, s.failure
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !strings.HasPrefix(name, "/") || path.Clean(name) != name || len(name) > 4096 || strings.ContainsAny(name, "\x00\r\n\\") || size > 8<<30 || mode & ^uint32(07777) != 0 {
		return 0, errors.New("invalid APFS operation")
	}
	if size > 0 && source == nil {
		return 0, errors.New("missing APFS file content")
	}
	operation, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	stop := context.AfterFunc(operation, s.cancel)
	terminal := true
	defer func() {
		if !stop() {
			err = operation.Err()
			terminal = true
		}
		if err != nil && terminal {
			s.failure = err
			s.cancel()
		}
	}()
	header := make([]byte, 20)
	binary.LittleEndian.PutUint32(header, op)
	binary.LittleEndian.PutUint32(header[4:], uint32(len(name)))
	binary.LittleEndian.PutUint32(header[8:], mode)
	binary.LittleEndian.PutUint64(header[12:], size)
	if _, err := s.in.Write(append(header, name...)); err != nil {
		return 0, err
	}
	if size > 0 {
		if _, err := io.CopyN(s.in, source, int64(size)); err != nil {
			return 0, err
		}
	}
	var response [12]byte
	if _, err := io.ReadFull(s.out, response[:]); err != nil {
		return 0, fmt.Errorf("APFS helper stopped: %w (%s)", err, s.log.String())
	}
	status := int32(binary.LittleEndian.Uint32(response[:]))
	n := binary.LittleEndian.Uint64(response[4:])
	if status != 0 {
		if n != 0 || status > 0 {
			return 0, errors.New("invalid APFS error response")
		}
		// Lookup and writable rename failures leave the worker stream aligned for cleanup/next ops.
		terminal = op != 1 && op != 2 && op != 8 && op != 10 && !(op == 9 && s.writable)
		if op == 10 && status == -38 {
			terminal = true
			return 0, errors.New("APFS helper does not support directory listings; update sinapis-apfs")
		}
		if status == -2 {
			return 0, os.ErrNotExist
		}
		return 0, fmt.Errorf("APFS operation %d on %s: status %d", op, name, status)
	}
	if op == 1 && n != 24 {
		return 0, errors.New("invalid APFS stat response")
	}
	if n > limit || (n > 0 && consume == nil) {
		return 0, errors.New("APFS response exceeds the requested limit")
	}
	if exact && n != limit {
		return 0, errors.New("APFS file size differs from manifest")
	}
	if consume != nil && (n > 0 || exact) {
		body := &io.LimitedReader{R: s.out, N: int64(n)}
		if err := consume(body); err != nil {
			return 0, err
		}
		if body.N != 0 {
			return 0, io.ErrUnexpectedEOF
		}
	}
	return n, nil
}

func (s *APFSImage) Stat(ctx context.Context, name string) (RemoteFile, error) {
	var b bytes.Buffer
	_, err := s.request(ctx, 1, name, 0, nil, 0, &b, 24)
	if err != nil {
		return RemoteFile{}, err
	}
	data := b.Bytes()
	return RemoteFile{Name: path.Base(name), Mode: binary.LittleEndian.Uint32(data), Size: binary.LittleEndian.Uint64(data[16:])}, nil
}

// ReadDir returns immediate children in name order, without dereferencing links.
func (s *APFSImage) ReadDir(ctx context.Context, name string) ([]RemoteFile, error) {
	var b bytes.Buffer
	if _, err := s.request(ctx, 10, name, 0, nil, 0, &b, 256<<10); err != nil {
		return nil, err
	}
	names, err := apfsDirNames(b.String())
	if err != nil {
		return nil, err
	}
	entries := make([]RemoteFile, len(names))
	for i, child := range names {
		entries[i], err = s.Stat(ctx, path.Join(name, child))
		if err != nil {
			return nil, fmt.Errorf("APFS directory %s entry %s: %w", name, child, err)
		}
	}
	return entries, nil
}

func apfsDirNames(data string) ([]string, error) {
	var names []string
	for data != "" {
		name, rest, ok := strings.Cut(data, "\x00")
		if !ok || name == "" || name == "." || name == ".." || len(name) > 4095 ||
			!utf8.ValidString(name) || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, errors.New("invalid APFS directory entry")
		}
		if len(names) >= 16384 {
			return nil, errors.New("too many APFS directory entries")
		}
		names = append(names, name)
		data = rest
	}
	slices.Sort(names)
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			return nil, errors.New("duplicate APFS directory entry")
		}
	}
	return names, nil
}

func (s *APFSImage) ReadFile(ctx context.Context, name string, out io.Writer, limit int64) (int64, error) {
	if limit < 0 || limit > 8<<30 {
		return 0, errors.New("invalid APFS read limit")
	}
	n, err := s.request(ctx, 2, name, 0, nil, 0, out, uint64(limit))
	return int64(n), err
}

func (s *APFSImage) WriteFile(ctx context.Context, name string, in io.Reader, size int64, mode uint32) error {
	if size < 0 {
		return errors.New("invalid APFS file size")
	}
	_, err := s.request(ctx, 3, name, mode, in, uint64(size), nil, 0)
	return err
}

func (s *APFSImage) Mkdir(ctx context.Context, name string, mode uint32) error {
	_, err := s.request(ctx, 4, name, mode, nil, 0, nil, 0)
	return err
}

func (s *APFSImage) Symlink(ctx context.Context, name, target string) error {
	if target == "" || len(target) > 4096 || strings.ContainsAny(target, "\x00\r\n") {
		return errors.New("invalid APFS symbolic link")
	}
	_, err := s.request(ctx, 5, name, 0, strings.NewReader(target), uint64(len(target)), nil, 0)
	return err
}

func (s *APFSImage) Remove(ctx context.Context, name string) error {
	_, err := s.request(ctx, 6, name, 0, nil, 0, nil, 0)
	return err
}

func (s *APFSImage) Sync(ctx context.Context) error {
	_, err := s.request(ctx, 7, "/", 0, nil, 0, nil, 0)
	return err
}

func (s *APFSImage) Readlink(ctx context.Context, name string) (string, error) {
	var b bytes.Buffer
	_, err := s.request(ctx, 8, name, 0, nil, 0, &b, 4096)
	if err != nil {
		return "", err
	}
	return b.String(), nil
}

func (s *APFSImage) Rename(ctx context.Context, oldName, newName string) error {
	if !strings.HasPrefix(newName, "/") || path.Clean(newName) != newName || len(newName) > 4096 || strings.ContainsAny(newName, "\x00\r\n\\") {
		return errors.New("invalid APFS rename target")
	}
	_, err := s.request(ctx, 9, oldName, 0, strings.NewReader(newName), uint64(len(newName)), nil, 0)
	return err
}

func (s *APFSImage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	s.in.Close()
	// EOF asks the worker to sync, unmount and stop. Bound a stuck teardown.
	timer := time.AfterFunc(10*time.Second, s.cancel)
	err := s.cmd.Wait()
	timer.Stop()
	s.cancel()
	s.out.Close()
	if err != nil {
		err = fmt.Errorf("close APFS image: %w (%s)", err, s.log.String())
	}
	s.closeErr = errors.Join(s.failure, err)
	return s.closeErr
}

func (s *APFSImage) Abort() { s.cancel(); _ = s.Close() }

type imageLog struct {
	mu   sync.Mutex
	text []byte
}

func (l *imageLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = append(l.text, p...)
	if len(l.text) > 64<<10 {
		l.text = append([]byte(nil), l.text[len(l.text)-(64<<10):]...)
	}
	return len(p), nil
}
func (l *imageLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return string(l.text) }
