package nativemacos

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// AEAHeader is untrusted until the decryptor authenticates the archive.
// Values are binary. Never log them or follow URLs from these records.
type AEAHeader struct {
	Profile        uint32
	ScryptStrength uint8
	AuthBytes      uint32
	Metadata       map[string][]byte `json:"-"`
}

const maxAEAAuth = 1 << 20

// ReadAEAHeader parses Apple's structured AEA1 authentication records.
// size is the whole AEA entry length. Leave the encrypted body unread.
func ReadAEAHeader(r io.Reader, size int64) (AEAHeader, error) {
	var h AEAHeader
	var prefix [12]byte
	if size < int64(len(prefix)) {
		return h, io.ErrUnexpectedEOF
	}
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return h, err
	}
	le := binary.LittleEndian
	h.Profile = le.Uint32(prefix[4:]) & 0xffffff
	h.ScryptStrength = prefix[7]
	h.AuthBytes = le.Uint32(prefix[8:])
	if string(prefix[:4]) != "AEA1" || h.Profile > 5 || h.AuthBytes > maxAEAAuth {
		return AEAHeader{}, errors.New("invalid or oversized AEA1 header")
	}
	remaining := size - int64(len(prefix)) - int64(h.AuthBytes)
	// Profile 1 has a 32-byte salt and a 112-byte protected root header.
	if remaining <= 0 || h.Profile == 1 && remaining < 144 {
		return AEAHeader{}, io.ErrUnexpectedEOF
	}
	data := make([]byte, h.AuthBytes)
	if _, err := io.ReadFull(r, data); err != nil {
		return AEAHeader{}, err
	}
	h.Metadata = make(map[string][]byte)
	for len(data) > 0 {
		if len(data) < 4 || len(h.Metadata) >= 1024 {
			return AEAHeader{}, errors.New("invalid AEA metadata table")
		}
		n := le.Uint32(data)
		if n < 6 || n > uint32(len(data)) {
			return AEAHeader{}, errors.New("invalid AEA metadata record size")
		}
		key, value, ok := bytes.Cut(data[4:n], []byte{0})
		if !ok || len(key) == 0 || len(key) > 1024 || !utf8.Valid(key) || bytes.ContainsAny(key, "\r\n") {
			return AEAHeader{}, errors.New("invalid AEA metadata key")
		}
		if _, dup := h.Metadata[string(key)]; dup {
			return AEAHeader{}, errors.New("duplicate AEA metadata key")
		}
		h.Metadata[string(key)] = value[:len(value):len(value)]
		data = data[n:]
	}
	return h, nil
}

// InspectAEA reads only the prefix of a Store entry, including on ZIP64
// Range sources. Deflate entries use the archive's streaming inflater.
func (r *IPSW) InspectAEA(ctx context.Context, kind Component) (AEAHeader, error) {
	img, err := r.validate(kind, "")
	if err != nil {
		return AEAHeader{}, err
	}
	if !strings.HasSuffix(img.Name, ".aea") {
		return AEAHeader{}, errors.New("selected component is not AEA")
	}
	f, off, err := r.entry(ctx, img)
	if err != nil {
		return AEAHeader{}, err
	}
	var src io.Reader
	if f.Method == zip.Store {
		var at io.ReaderAt = r.local
		if r.source != nil {
			at = r.source.WithContext(ctx)
		}
		src = io.NewSectionReader(at, off, img.Bytes)
	} else {
		stream, err := f.Open()
		if err != nil {
			return AEAHeader{}, err
		}
		defer stream.Close()
		src = stream
	}
	h, err := ReadAEAHeader(src, img.Bytes)
	if err != nil {
		return AEAHeader{}, err
	}
	return h, errors.Join(ctx.Err(), r.unchanged())
}
