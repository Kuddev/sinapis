// Package nativevsock connects guest streams over Sinapis' userspace virtio-vsock
// device. It needs only a local socket, with no kernel vhost or AF_VSOCK driver.
package nativevsock

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

const (
	headerSize      = 44
	maxPayload      = 65536
	windowSize      = 1 << 20
	transportBuffer = 256 << 10
	maxStreams      = 64
	request         = 1
	response        = 2
	reset           = 3
	shutdown        = 4
	data            = 5
	creditUpdate    = 6
	creditRequest   = 7
)

type packet struct {
	src, dst                uint64
	sport, dport            uint32
	op                      uint16
	flags, alloc, forwarded uint32
	payload                 []byte
	owned                   *wireFrame
}

type wireFrame [headerSize + maxPayload]byte

var outputPool = sync.Pool{New: func() any { return new(wireFrame) }}

func (p *packet) releaseOutput() {
	if p.owned != nil {
		outputPool.Put(p.owned)
	}
}

func decodeHeader(h []byte) (packet, int, error) {
	le := binary.LittleEndian
	n := le.Uint32(h[24:28])
	op := le.Uint16(h[30:32])
	if n > maxPayload || le.Uint16(h[28:30]) != 1 || op < request || op > creditRequest || (op != data && n != 0) {
		return packet{}, 0, errors.New("invalid virtio-vsock frame")
	}
	p := packet{src: le.Uint64(h[:8]), dst: le.Uint64(h[8:16]), sport: le.Uint32(h[16:20]), dport: le.Uint32(h[20:24]), op: op, flags: le.Uint32(h[32:36]), alloc: le.Uint32(h[36:40]), forwarded: le.Uint32(h[40:44])}
	return p, int(n), nil
}

// The payload aliases the reader until receive returns and the frame is discarded.
func peekPacket(r *bufio.Reader) (packet, error) {
	h, err := r.Peek(headerSize)
	if err != nil {
		return packet{}, err
	}
	p, n, err := decodeHeader(h)
	if err != nil {
		return packet{}, err
	}
	wire, err := r.Peek(headerSize + n)
	if err != nil {
		return packet{}, err
	}
	p.payload = wire[headerSize:]
	return p, nil
}

func (p packet) encodeHeader(h []byte) {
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
}

// Every outbound data packet owns a frame with room for the header.
// Control packets need only a header. Keep frames until WriteTo returns,
// since it consumes and clears the buffer descriptors even on short writes.
type wireBatch struct {
	headers [32][headerSize]byte
	frames  [32]*wireFrame
	parts   [32][]byte
	vec     net.Buffers
}

func (b *wireBatch) wire(i int, p packet) []byte {
	wire := b.headers[i][:]
	if p.owned != nil {
		wire = p.owned[:headerSize+len(p.payload)]
	}
	p.encodeHeader(wire)
	return wire
}

func (b *wireBatch) write(w io.Writer, first packet, queued <-chan packet) error {
	count := min(1+len(queued), len(b.parts))
	if count == 1 {
		err := writeAll(w, b.wire(0, first))
		first.releaseOutput()
		return err
	}
	for i := range count {
		p := first
		if i != 0 {
			p = <-queued
		}
		b.parts[i], b.frames[i] = b.wire(i, p), p.owned
	}
	// TCP uses writev on Unix and WSASend on Windows. A partial socket
	// write leaves the unconsumed suffix in vec.
	var err error
	b.vec = b.parts[:count]
	for len(b.vec) != 0 {
		var n int64
		n, err = b.vec.WriteTo(w)
		if err != nil {
			break
		}
		if n == 0 {
			err = io.ErrShortWrite
			break
		}
	}
	b.vec = nil
	for i, frame := range b.frames[:count] {
		if frame != nil {
			outputPool.Put(frame)
			b.frames[i] = nil
		}
		b.parts[i] = nil
	}
	return err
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
