// Package nativevsock connects guest streams over Sinapis' userspace virtio-vsock
// device. It needs only a local socket, with no kernel vhost or AF_VSOCK driver.
package nativevsock

import (
	"encoding/binary"
	"errors"
	"io"
)

const (
	headerSize    = 44
	maxPayload    = 65536
	windowSize    = 256 << 10
	maxStreams    = 64
	request       = 1
	response      = 2
	reset         = 3
	shutdown      = 4
	data          = 5
	creditUpdate  = 6
	creditRequest = 7
)

type packet struct {
	src, dst                uint64
	sport, dport            uint32
	op                      uint16
	flags, alloc, forwarded uint32
	payload                 []byte
}

func readPacket(r io.Reader) (packet, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return packet{}, err
	}
	le := binary.LittleEndian
	n := le.Uint32(h[24:28])
	op := le.Uint16(h[30:32])
	if n > maxPayload || le.Uint16(h[28:30]) != 1 || op < request || op > creditRequest || (op != data && n != 0) {
		return packet{}, errors.New("invalid virtio-vsock frame")
	}
	p := packet{src: le.Uint64(h[:8]), dst: le.Uint64(h[8:16]), sport: le.Uint32(h[16:20]), dport: le.Uint32(h[20:24]), op: op, flags: le.Uint32(h[32:36]), alloc: le.Uint32(h[36:40]), forwarded: le.Uint32(h[40:44])}
	if n > 0 {
		p.payload = make([]byte, n)
		if _, err := io.ReadFull(r, p.payload); err != nil {
			return packet{}, err
		}
	}
	return p, nil
}

func writePacket(w io.Writer, p packet) error {
	if len(p.payload) > maxPayload {
		return errors.New("vsock payload too large")
	}
	var h [headerSize]byte
	le := binary.LittleEndian
	le.PutUint64(h[:8], p.src)
	le.PutUint64(h[8:16], p.dst)
	le.PutUint32(h[16:20], p.sport)
	le.PutUint32(h[20:24], p.dport)
	le.PutUint32(h[24:28], uint32(len(p.payload)))
	le.PutUint16(h[28:30], 1)
	le.PutUint16(h[30:32], p.op)
	le.PutUint32(h[32:36], p.flags)
	le.PutUint32(h[36:40], p.alloc)
	le.PutUint32(h[40:44], p.forwarded)
	if err := writeAll(w, h[:]); err != nil {
		return err
	}
	return writeAll(w, p.payload)
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n < 0 || n > len(b) {
			return io.ErrShortWrite
		}
		b = b[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
