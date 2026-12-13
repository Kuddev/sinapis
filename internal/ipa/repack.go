package ipa

import (
	"archive/zip"
	"bufio"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// copyMembers is the last pass over the input. Tee compressed bytes to
// CreateRaw while File.Open validates size, CRC and the data descriptor.
// The signer sees the very same bytes, even if the source changes on disk.
func (a *archive) copyMembers(ctx context.Context, zw *zip.Writer, tree *signedTree, buf []byte) error {
	stream := memberStream{ctx: ctx}
	a.zip.RegisterDecompressor(zip.Store, stream.store)
	a.zip.RegisterDecompressor(zip.Deflate, stream.deflate)
	for _, f := range a.zip.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if a.removed(f.Name) || strings.HasPrefix(f.Name, a.root+"_CodeSignature/") || tree != nil && tree.staleSeal(f.Name) {
			continue
		}
		stage := tree
		if !strings.HasPrefix(f.Name, a.root) {
			stage = nil
		}
		if err := stream.copy(zw, f, stage, buf); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return nil
}

// A private ZIP reader processes one member at a time. Reuse its inflater
// and input buffer across the thousands of small assets in a typical app.
type memberStream struct {
	ctx      context.Context
	dst      io.Writer
	copied   uint64
	raw      *bufio.Reader
	inflater io.ReadCloser
}

func (s *memberStream) Write(p []byte) (int, error) {
	n, err := s.dst.Write(p)
	s.copied += uint64(n)
	return n, err
}

func (s *memberStream) input(r io.Reader) io.Reader {
	var src io.Reader = contextReader{s.ctx, r}
	if s.dst != nil {
		src = io.TeeReader(src, s)
	}
	return src
}

func (s *memberStream) buffer(r io.Reader) *bufio.Reader {
	if s.raw == nil {
		s.raw = bufio.NewReaderSize(r, 128<<10)
	} else {
		s.raw.Reset(r)
	}
	return s.raw
}

func (s *memberStream) store(r io.Reader) io.ReadCloser {
	src := s.input(r)
	if s.dst == nil {
		src = s.buffer(src)
	}
	return io.NopCloser(src)
}

func (s *memberStream) deflate(r io.Reader) io.ReadCloser {
	s.buffer(s.input(r))
	if s.inflater == nil {
		s.inflater = flate.NewReader(s.raw)
	} else {
		// NewReader guarantees Resetter support with a nil dictionary.
		s.inflater.(flate.Resetter).Reset(s.raw, nil)
	}
	return s.inflater
}

func (s *memberStream) copy(zw *zip.Writer, f *zip.File, tree *signedTree, buf []byte) error {
	s.dst, s.copied = io.Discard, 0
	if tree == nil || !tree.replaces(f.Name) {
		// Retain only validated names and modes. Extra fields can contain
		// alternate paths or stale ZIP64 sizes and offsets.
		h := &zip.FileHeader{Name: f.Name, Method: f.Method, ModifiedDate: f.ModifiedDate, ModifiedTime: f.ModifiedTime,
			Flags: f.Flags & 0x800, ReaderVersion: 20, CreatorVersion: 20, CRC32: f.CRC32,
			CompressedSize64: f.CompressedSize64, UncompressedSize64: f.UncompressedSize64}
		h.SetMode(f.Mode())
		if f.Mode().IsDir() {
			if f.UncompressedSize64 != 0 || !strings.HasSuffix(f.Name, "/") {
				return zip.ErrFormat
			}
			h.Method, h.CRC32, h.CompressedSize64 = zip.Store, 0, 0
		}
		w, err := zw.CreateRaw(h)
		if err != nil {
			return err
		}
		s.dst = w
	}
	if tree != nil {
		if err := tree.stage(s.ctx, f, buf); err != nil {
			return err
		}
	} else if !f.Mode().IsDir() {
		r, err := f.Open()
		if err != nil {
			return err
		}
		_, err = io.CopyBuffer(struct{ io.Writer }{io.Discard}, contextReader{s.ctx, r}, buf)
		if err = errors.Join(err, r.Close()); err != nil {
			return err
		}
	}
	if !f.Mode().IsDir() && (s.copied != f.CompressedSize64 || f.Method == zip.Deflate && s.raw.Buffered() != 0) {
		return zip.ErrFormat
	}
	return nil
}
