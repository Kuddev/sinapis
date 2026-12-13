package vm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/sparse"
)

// BaseImport describes an expanded sector stream. Extra virtual capacity
// is a sparse zero tail. SHA256 covers exactly the supplied sectors.
type BaseImport struct {
	Bytes, VirtualBytes int64
	SHA256              string
}

// WriteBase writes into a private, unpublished stage. It never opens an
// existing disk for writing. An upstream verification error also aborts
// the import when the provider has already delivered the expected bytes.
func (b BaseImport) WriteBase(ctx context.Context, stage string, produce func(io.Writer) error) (err error) {
	want, e := hex.DecodeString(b.SHA256)
	if e != nil || len(want) != sha256.Size || b.Bytes < 512 || b.Bytes%512 != 0 || b.VirtualBytes < b.Bytes || b.VirtualBytes > 2048<<30 || b.VirtualBytes%512 != 0 || produce == nil {
		return errors.New("invalid raw base size or SHA-256")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = plainDirectory(stage, false); err != nil {
		return err
	}
	if err = CheckRawLayout(stage); err != nil {
		return err
	}
	path := filepath.Join(stage, "Disk.img")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			err = errors.Join(err, removeBackingLink(path))
		}
	}()
	if err = sparse.Enable(f); err != nil {
		return err
	}
	disk := &sectorWriter{ctx: ctx, file: f}
	buf := bufio.NewWriterSize(disk, 128<<10)
	digest := sha256.New()
	sink := &baseSink{ctx: ctx, dst: io.MultiWriter(digest, buf), remaining: b.Bytes}
	if err = produce(sink); err != nil {
		return err
	}
	if sink.failed != nil {
		return sink.failed
	}
	if sink.remaining != 0 {
		return io.ErrUnexpectedEOF
	}
	if !bytes.Equal(digest.Sum(nil), want) {
		return errors.New("expanded disk SHA-256 mismatch")
	}
	if err = buf.Flush(); err != nil {
		return err
	}
	// Extend to VirtualBytes only after streaming sparse writes so writes
	// past skipped zero runs advance EOF and preserve holes on APFS as well
	// as ext4 and NTFS.
	if err = f.Truncate(b.VirtualBytes); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	var first, last [4]byte
	if _, err = f.ReadAt(first[:], 0); err != nil {
		return err
	}
	if _, err = f.ReadAt(last[:], b.Bytes-512); err != nil {
		return err
	}
	if string(first[:]) == "QFI\xfb" || string(first[:]) == "AEA1" || string(last[:]) == "koly" {
		return errors.New("expected unpacked raw sectors, found a container")
	}
	if err = f.Chmod(0400); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return ctx.Err()
}

type baseSink struct {
	ctx       context.Context
	dst       io.Writer
	remaining int64
	failed    error
}

func (s *baseSink) Write(p []byte) (int, error) {
	if s.failed != nil {
		return 0, s.failed
	}
	if err := s.ctx.Err(); err != nil {
		s.failed = err
		return 0, err
	}
	if int64(len(p)) > s.remaining {
		s.failed = errors.New("expanded disk exceeds declared bytes")
		return 0, s.failed
	}
	n, err := s.dst.Write(p)
	s.failed = err
	s.remaining -= int64(n)
	return n, err
}

type sectorWriter struct {
	ctx    context.Context
	file   *os.File
	offset int64
}

// Coalesce adjacent nonzero pages into one write, leaving zero runs
// unallocated even when a decompressor emits a single large buffer.
func (w *sectorWriter) Write(p []byte) (int, error) {
	var zero [4096]byte
	done := 0
	for done < len(p) {
		if err := w.ctx.Err(); err != nil {
			return done, err
		}
		start := done
		for done < len(p) {
			n := min(len(zero), len(p)-done)
			if bytes.Equal(p[done:done+n], zero[:n]) {
				break
			}
			done += n
		}
		if start < done {
			n, err := w.file.WriteAt(p[start:done], w.offset+int64(start))
			if err != nil {
				return start + n, err
			}
		}
		done += min(len(zero), len(p)-done)
	}
	w.offset += int64(done)
	return done, nil
}
