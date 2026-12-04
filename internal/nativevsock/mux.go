package nativevsock

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Mux owns one private engine chardev. Queues and receive windows are bounded.
// Guest-initiated connections are refused: the guest cannot dial host services.
type Mux struct {
	transport net.Conn
	cid       uint64
	mu        sync.Mutex
	streams   map[uint32]*Conn
	next      uint32
	err       error
	done      chan struct{}
	out       chan packet
	wg        sync.WaitGroup
}

func New(transport net.Conn, cid uint32) (*Mux, error) {
	if transport == nil || cid < 3 || cid == ^uint32(0) {
		return nil, errors.New("invalid vsock transport or CID")
	}
	m := &Mux{transport: transport, cid: uint64(cid), streams: make(map[uint32]*Conn), next: 1024, done: make(chan struct{}), out: make(chan packet, 64)}
	m.wg.Add(2)
	go m.readLoop()
	go m.writeLoop()
	return m, nil
}

func (m *Mux) Close() error { m.fail(net.ErrClosed); m.wg.Wait(); return nil }

func (m *Mux) Done() <-chan struct{} { return m.done }

func (m *Mux) fail(err error) {
	m.mu.Lock()
	if m.err != nil {
		m.mu.Unlock()
		return
	}
	m.err = err
	close(m.done)
	for _, s := range m.streams {
		s.err = err
		s.signal()
	}
	m.mu.Unlock()
	m.transport.Close()
}

func (m *Mux) send(p packet) error {
	m.mu.Lock()
	if m.err != nil {
		err := m.err
		m.mu.Unlock()
		return err
	}
	// Credits are sampled at enqueue time so concurrent reads and writes cannot
	// send an older forwarded counter after a newer one.
	if s := m.streams[p.sport]; s != nil && s.remote == p.dport {
		p.forwarded = s.forwarded
	}
	select {
	case m.out <- p:
		m.mu.Unlock()
		return nil
	default:
		m.mu.Unlock()
		err := errors.New("vsock transport output queue is full")
		m.fail(err)
		return err
	}
}

func (m *Mux) writeLoop() {
	defer m.wg.Done()
	for {
		select {
		case <-m.done:
			return
		case p := <-m.out:
			if err := m.transport.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
				m.fail(err)
				return
			}
			if err := writePacket(m.transport, p); err != nil {
				m.fail(err)
				return
			}
		}
	}
}

func (m *Mux) readLoop() {
	defer m.wg.Done()
	for {
		p, err := readPacket(m.transport)
		if err != nil {
			m.fail(err)
			return
		}
		if p.src != m.cid || p.dst != 2 {
			m.fail(errors.New("vsock peer CID mismatch"))
			return
		}
		m.mu.Lock()
		s := m.streams[p.dport]
		if s == nil || s.remote != p.sport {
			m.mu.Unlock()
			if p.op != reset {
				_ = m.send(packet{src: 2, dst: m.cid, sport: p.dport, dport: p.sport, op: reset})
			}
			continue
		}
		var reply *packet
		// Forwarded counters wrap at 2^32; a peer may acknowledge only sent data.
		advance := p.forwarded - s.peerForwarded
		outstanding := s.sent - s.peerForwarded
		if advance > outstanding {
			s.err = errors.New("invalid vsock peer credit")
			r := s.packet(reset)
			reply = &r
		} else {
			s.peerForwarded, s.peerAllocation = p.forwarded, p.alloc
			s.creditAsked = false
			switch p.op {
			case response:
				if s.connected {
					s.err = errors.New("duplicate vsock response")
				} else {
					s.connected = true
				}
			case reset:
				s.err = errors.New("guest reset vsock connection")
			case shutdown:
				if p.flags&^uint32(3) != 0 {
					s.err = errors.New("invalid vsock shutdown flags")
					break
				}
				if p.flags&2 != 0 {
					s.remoteEOF = true
				}
				if p.flags&1 != 0 {
					s.writeClosed = true
				}
			case data:
				if !s.connected || s.remoteEOF || len(p.payload) > windowSize-s.used {
					s.err = errors.New("guest exceeded vsock receive credit")
					r := s.packet(reset)
					reply = &r
					break
				}
				if s.buffer == nil {
					s.buffer = make([]byte, windowSize)
				}
				at := (s.head + s.used) % windowSize
				n := copy(s.buffer[at:], p.payload)
				copy(s.buffer, p.payload[n:])
				s.used += len(p.payload)
			case creditRequest:
				r := s.packet(creditUpdate)
				reply = &r
			case request:
				s.err = errors.New("unexpected guest connection request")
				r := s.packet(reset)
				reply = &r
			}
		}
		s.signal()
		m.mu.Unlock()
		if reply != nil {
			_ = m.send(*reply)
		}
	}
}

func (m *Mux) DialContext(ctx context.Context, port uint32) (net.Conn, error) {
	if port == 0 || port == ^uint32(0) {
		return nil, errors.New("invalid guest port")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.err != nil {
		err := m.err
		m.mu.Unlock()
		return nil, err
	}
	if len(m.streams) >= maxStreams {
		m.mu.Unlock()
		return nil, errors.New("too many guest streams")
	}
	for {
		m.next++
		if m.next < 1024 {
			m.next = 1024
		}
		if _, exists := m.streams[m.next]; !exists {
			break
		}
	}
	s := &Conn{mux: m, local: m.next, remote: port, changed: make(chan struct{})}
	m.streams[s.local] = s
	p := s.packet(request)
	m.mu.Unlock()
	if err := m.send(p); err != nil {
		s.Close()
		return nil, err
	}
	for {
		m.mu.Lock()
		connected, err, changed := s.connected, s.err, s.changed
		m.mu.Unlock()
		if err != nil {
			s.Close()
			return nil, err
		}
		if connected {
			return s, nil
		}
		select {
		case <-ctx.Done():
			s.Close()
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

type addr struct {
	cid  uint64
	port uint32
}

func (a addr) Network() string { return "sinapis-vsock" }
func (a addr) String() string  { return fmt.Sprintf("%d:%d", a.cid, a.port) }

// Conn presents a normal net.Conn to HTTP, SSH and developer-tool clients.
type Conn struct {
	mux                                                    *Mux
	local, remote                                          uint32
	connected, remoteEOF, writeClosed, closed, creditAsked bool
	peerAllocation, peerForwarded, sent, forwarded         uint32
	buffer                                                 []byte
	head, used                                             int
	err                                                    error
	changed                                                chan struct{}
	readDeadline, writeDeadline                            time.Time
	readMu, writeMu                                        sync.Mutex
}

func (s *Conn) signal() { close(s.changed); s.changed = make(chan struct{}) }
func (s *Conn) packet(op uint16) packet {
	return packet{src: 2, dst: s.mux.cid, sport: s.local, dport: s.remote, op: op, alloc: windowSize, forwarded: s.forwarded}
}
func (s *Conn) LocalAddr() net.Addr  { return addr{2, s.local} }
func (s *Conn) RemoteAddr() net.Addr { return addr{s.mux.cid, s.remote} }

func (s *Conn) Close() error {
	m := s.mux
	m.mu.Lock()
	if s.closed {
		m.mu.Unlock()
		return nil
	}
	s.closed = true
	s.err = net.ErrClosed
	s.signal()
	delete(m.streams, s.local)
	p := s.packet(reset)
	s.buffer = nil
	s.used = 0
	m.mu.Unlock()
	return m.send(p)
}

func (s *Conn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	m := s.mux
	for {
		m.mu.Lock()
		if s.used > 0 {
			n := min(len(b), s.used)
			first := copy(b[:n], s.buffer[s.head:min(s.head+n, windowSize)])
			copy(b[first:n], s.buffer[:n-first])
			s.head = (s.head + n) % windowSize
			s.used -= n
			s.forwarded += uint32(n)
			p := s.packet(creditUpdate)
			m.mu.Unlock()
			if err := m.send(p); err != nil {
				return n, err
			}
			return n, nil
		}
		if s.err != nil {
			err := s.err
			m.mu.Unlock()
			return 0, err
		}
		if s.remoteEOF {
			m.mu.Unlock()
			return 0, io.EOF
		}
		changed, deadline := s.changed, s.readDeadline
		m.mu.Unlock()
		if err := wait(changed, deadline); err != nil {
			return 0, err
		}
	}
}

func (s *Conn) Write(b []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	m := s.mux
	written := 0
	for len(b) > 0 {
		m.mu.Lock()
		if s.err != nil {
			err := s.err
			m.mu.Unlock()
			return written, err
		}
		if s.writeClosed {
			m.mu.Unlock()
			return written, io.ErrClosedPipe
		}
		if !s.writeDeadline.IsZero() && !time.Now().Before(s.writeDeadline) {
			m.mu.Unlock()
			return written, timeoutError{}
		}
		outstanding := s.sent - s.peerForwarded
		available := uint32(0)
		if outstanding < s.peerAllocation {
			available = s.peerAllocation - outstanding
		}
		if available > 0 {
			n := min(len(b), maxPayload, int(available))
			p := s.packet(data)
			p.payload = append([]byte(nil), b[:n]...)
			s.sent += uint32(n)
			m.mu.Unlock()
			if err := m.send(p); err != nil {
				return written, err
			}
			b = b[n:]
			written += n
			continue
		}
		changed, deadline := s.changed, s.writeDeadline
		ask := !s.creditAsked
		s.creditAsked = true
		p := s.packet(creditRequest)
		m.mu.Unlock()
		if ask {
			if err := m.send(p); err != nil {
				return written, err
			}
		}
		if err := wait(changed, deadline); err != nil {
			return written, err
		}
	}
	return written, nil
}

func (s *Conn) SetDeadline(t time.Time) error {
	s.mux.mu.Lock()
	defer s.mux.mu.Unlock()
	s.readDeadline = t
	s.writeDeadline = t
	s.signal()
	return nil
}
func (s *Conn) SetReadDeadline(t time.Time) error {
	s.mux.mu.Lock()
	defer s.mux.mu.Unlock()
	s.readDeadline = t
	s.signal()
	return nil
}
func (s *Conn) SetWriteDeadline(t time.Time) error {
	s.mux.mu.Lock()
	defer s.mux.mu.Unlock()
	s.writeDeadline = t
	s.signal()
	return nil
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "vsock I/O deadline exceeded" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func wait(changed <-chan struct{}, deadline time.Time) error {
	if deadline.IsZero() {
		<-changed
		return nil
	}
	duration := time.Until(deadline)
	if duration <= 0 {
		return timeoutError{}
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-changed:
		return nil
	case <-timer.C:
		return timeoutError{}
	}
}
