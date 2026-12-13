package nativemacos

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ImagePin comes from the caller's trusted catalog, never from AEA metadata.
type ImagePin struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func (p ImagePin) valid() bool {
	b, err := hex.DecodeString(p.SHA256)
	return p.Bytes > 0 && err == nil && len(b) == sha256.Size
}

// AEADecryptor must authenticate the complete input and finish all writes
// before returning. Key management belongs to the local operator's helper.
type AEADecryptor interface {
	Decrypt(context.Context, io.Reader, io.Writer) error
}

// CommandDecryptor uses a trusted, host-configured stdin/stdout filter.
// No shell, plaintext file, archive-supplied arguments or stderr in errors.
type CommandDecryptor struct {
	Path string
	Args []string
}

func (d CommandDecryptor) Decrypt(ctx context.Context, in io.Reader, out io.Writer) error {
	if !filepath.IsAbs(d.Path) || filepath.Clean(d.Path) != d.Path {
		return errors.New("AEA helper requires an absolute executable path")
	}
	cmd := exec.CommandContext(ctx, d.Path, d.Args...)
	hideProcessWindow(cmd)
	cmd.Stdin, cmd.Stdout = in, out
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}

type checkedWriter struct {
	dst    io.Writer
	left   int64
	err    error
	cancel context.CancelFunc
}

func (w *checkedWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n := 0
	if int64(len(p)) > w.left {
		w.err = errors.New("decrypted image longer than expected")
	} else {
		n, w.err = w.dst.Write(p)
		w.left -= int64(n)
		if n != len(p) && w.err == nil {
			w.err = io.ErrShortWrite
		}
	}
	if w.err != nil {
		w.cancel()
	}
	return n, w.err
}

// DecryptAEA never spools a plaintext DMG. The receiver must defer
// publication until this returns nil. Both encrypted and decoded pins are
// mandatory, even for entries carrying a BuildManifest digest.
func (r *IPSW) DecryptAEA(ctx context.Context, kind Component, cipher, plain ImagePin, d AEADecryptor, dst io.Writer) error {
	image, ok := r.Image(kind)
	if !ok || d == nil || dst == nil || !cipher.valid() || cipher.Bytes != image.Bytes || !plain.valid() {
		return errors.New("AEA requires decryptor and explicit input/output lengths and SHA-256")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h, err := r.InspectAEA(ctx, kind)
	if err != nil {
		return err
	}
	if h.Profile == 0 {
		return errors.New("signed-only AEA is not encrypted")
	}
	// A file descriptor makes child exit unblock the producer even when a
	// filter rejects the header without reading a multi-gigabyte body.
	input, output, err := os.Pipe()
	if err != nil {
		return err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		_, err := r.Stream(child, kind, output, cipher.SHA256)
		if err != nil {
			cancel()
		}
		sent <- errors.Join(err, output.Close())
	}()
	hash := sha256.New()
	w := &checkedWriter{dst: io.MultiWriter(dst, hash), left: plain.Bytes, cancel: cancel}
	decErr := d.Decrypt(child, input, w)
	input.Close()
	if decErr != nil {
		cancel()
	}
	sourceErr := <-sent
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = errors.Join(w.err, sourceErr, decErr); err != nil {
		return fmt.Errorf("AEA stream failed: %w", err)
	}
	if w.left != 0 {
		return fmt.Errorf("decrypted image missing %d bytes", w.left)
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), plain.SHA256) {
		return errors.New("decrypted image SHA-256 mismatch")
	}
	return nil
}
