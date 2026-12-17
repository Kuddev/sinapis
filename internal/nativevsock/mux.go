package nativevsock

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// ErrGuestReset indicates that the peer returned a reset for this stream.
var ErrGuestReset = errors.New("guest reset vsock connection")

// Mux owns one private engine chardev. Queues and receive windows are bounded.
// Guest-initiated connections are refused: the guest cannot dial host services.
type Mux struct {
	transport net.Conn
	cid       uint64
	mu        sync.Mutex
	streams   map[uint32]*Conn
	next      uint32
	received  bool // 包括已释放流的迟到回包
	err       error
	done      chan struct{}
	out       chan packet
	wg        sync.WaitGroup
}

func New(transport net.Conn, cid uint32) (*Mux, error) {
	if transport == nil || cid < 3 || cid == ^uint32(0) {
		return nil, errors.New("invalid vsock transport or CID")
	}
	m := &Mux{transport: transport, cid: uint64(cid), streams: make(map[uint32]*Conn), next: 1024, done: make(chan struct{}), out: make(chan packet, 256)}
	m.wg.Add(2)
	go m.readLoop()
	go m.writeLoop()
	return m, nil
}

func (m *Mux) Close() error { m.fail(net.ErrClosed); m.wg.Wait(); return nil }

func (m *Mux) Done() <-chan struct{} { return m.done }

// SilentIdle 用于跳过无须查询引擎的情况。回收时必须在锁内重新确认。
func (m *Mux) SilentIdle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.silentIdleLocked()
}

func (m *Mux) silentIdleLocked() bool {
	return m.err == nil && !m.received && len(m.streams) == 0
}

// RetireIfSilent 仅回收从未收到客体包且当前没有任何流的连接。
// 检查和禁止后续拨号共用同一把锁，调用方另行确认冷启动恢复条件。
func (m *Mux) RetireIfSilent() bool {
	m.mu.Lock()
	if !m.silentIdleLocked() {
		m.mu.Unlock()
		return false
	}
	m.failAndUnlock(net.ErrClosed)
	return true
}

func (m *Mux) fail(err error) {
	m.mu.Lock()
	if m.err != nil {
		m.mu.Unlock()
		return
	}
	m.failAndUnlock(err)
}

func (m *Mux) failAndUnlock(err error) {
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
	return m.sendAndUnlock(p)
}

// Enqueue under the lock used to reserve stream credit. A racing Close
// cannot queue a reset between the reservation and its data packet.
func (m *Mux) sendAndUnlock(p packet) error {
	if m.err != nil {
		err := m.err
		m.mu.Unlock()
		p.releaseOutput()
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
		p.releaseOutput()
		err := errors.New("vsock transport output queue is full")
		m.fail(err)
		return err
	}
}

func (m *Mux) writeLoop() {
	defer m.wg.Done()
	defer func() {
		// fail has closed admission under mu before the writer returns.
		for len(m.out) > 0 {
			p := <-m.out
			p.releaseOutput()
		}
	}()
	var batch wireBatch
	var refresh time.Time
	for {
		var p packet
		select {
		case <-m.done:
			return
		case p = <-m.out:
		}
		now := time.Now()
		if !now.Before(refresh) {
			if err := m.transport.SetWriteDeadline(now.Add(10 * time.Second)); err != nil {
				p.releaseOutput()
				m.fail(err)
				return
			}
			refresh = now.Add(time.Second)
		}
		if err := batch.write(m.transport, p, m.out); err != nil {
			m.fail(err)
			return
		}
	}
}

func (m *Mux) readLoop() {
	defer m.wg.Done()
	r := bufio.NewReaderSize(m.transport, transportBuffer)
	for {
		p, err := peekPacket(r)
		if err == nil {
			err = m.receive(p)
		}
		if err != nil {
			m.fail(err)
			return
		}
		r.Discard(headerSize + len(p.payload)) // peekPacket already buffered the whole frame.
	}
}

func (m *Mux) receive(p packet) error {
	if p.src != m.cid || p.dst != 2 {
		return errors.New("vsock peer CID mismatch")
	}
	m.mu.Lock()
	m.received = true
	s := m.streams[p.dport]
	if s == nil || s.remote != p.sport {
		m.mu.Unlock()
		if p.op != reset {
			_ = m.send(packet{src: 2, dst: m.cid, sport: p.dport, dport: p.sport, op: reset})
		}
		return nil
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
			s.err = ErrGuestReset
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
			s.enqueue(p.payload)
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
	return nil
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
	s := &Conn{mux: m, local: m.next, remote: port,
		readWait: streamWait{changed: make(chan struct{}, 1)}, writeWait: streamWait{changed: make(chan struct{}, 1)}}
	m.streams[s.local] = s
	p := s.packet(request)
	m.mu.Unlock()
	if err := m.send(p); err != nil {
		s.Close()
		return nil, err
	}
	for {
		m.mu.Lock()
		connected, err := s.connected, s.err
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
		case <-s.readWait.changed:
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
	readWait, writeWait                                    streamWait
	readDeadline, writeDeadline                            time.Time
	readMu, writeMu                                        sync.Mutex
}

// Each direction has at most one waiter under readMu or writeMu. Dial uses
// the read wake before the stream is exposed. A pending wake can coalesce
// because callers always check credit, buffered bytes and errors under mux.mu.
type streamWait struct {
	changed chan struct{}
	timer   *time.Timer
}

func (w *streamWait) signal() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (s *Conn) signal() {
	s.readWait.signal()
	s.writeWait.signal()
}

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

// The advertised window is a credit limit. Allocate only the bytes needed
// for queued replies, growing the ring under mux.mu up to that limit.
func (s *Conn) enqueue(payload []byte) {
	if len(payload) == 0 {
		return
	}
	needed := s.used + len(payload)
	if needed > len(s.buffer) {
		size := max(4096, len(s.buffer))
		for size < needed {
			size *= 2
		}
		buf := make([]byte, size)
		n := copy(buf[:s.used], s.buffer[s.head:])
		copy(buf[n:s.used], s.buffer)
		s.buffer, s.head = buf, 0
	}
	at := (s.head + s.used) % len(s.buffer)
	n := copy(s.buffer[at:], payload)
	copy(s.buffer, payload[n:])
	s.used = needed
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
			first := copy(b[:n], s.buffer[s.head:])
			copy(b[first:n], s.buffer[:n-first])
			s.head = (s.head + n) % len(s.buffer)
			s.used -= n
			s.forwarded += uint32(n)
			p := s.packet(creditUpdate)
			if err := m.sendAndUnlock(p); err != nil {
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
		deadline := s.readDeadline
		m.mu.Unlock()
		if err := s.readWait.wait(deadline); err != nil {
			return 0, err
		}
	}
}

func (s *Conn) Write(b []byte) (int, error) {
	return s.write(b, nil)
}

// ReadFrom lets net/http stream a fixed-length PUT straight into owned
// frames. Preserve short reads so an interactive peer never waits for a
// full frame. Small and unbounded streams retain the usual io.Copy path.
func (s *Conn) ReadFrom(r io.Reader) (int64, error) {
	src, ok := r.(*io.LimitedReader)
	if !ok || src.N < maxPayload {
		return io.Copy(struct{ io.Writer }{s}, r)
	}
	var written int64
	for empty := 0; src.N > 0; {
		frame := outputPool.Get().(*wireFrame)
		// HTTP headers and short reads can leave only part of a window
		// free. Align the next read to avoid splitting every subsequent
		// packet. This is just a hint: write rechecks live credits.
		s.mux.mu.Lock()
		hint := s.writeCredit()
		if hint == 0 {
			hint = s.peerAllocation
		}
		s.mux.mu.Unlock()
		size := int(min(src.N, maxPayload))
		if hint != 0 {
			size = min(size, int(min(hint, maxPayload)))
		}
		n, err := src.Read(frame[headerSize : headerSize+size])
		if n < 0 || n > size {
			outputPool.Put(frame)
			return written, errors.New("invalid vsock upload read count")
		}
		if n > 0 {
			empty = 0
			nw, writeErr := s.write(frame[headerSize:headerSize+n], frame)
			written += int64(nw)
			if writeErr != nil {
				return written, writeErr
			}
		} else {
			outputPool.Put(frame)
			empty++
			if empty >= 100 && err == nil {
				return written, io.ErrNoProgress
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

// Called under mux.mu. Counters may wrap, or the peer may shrink its window.
func (s *Conn) writeCredit() uint32 {
	outstanding := s.sent - s.peerForwarded
	if outstanding >= s.peerAllocation {
		return 0
	}
	return s.peerAllocation - outstanding
}

// A supplied frame belongs to this call until the entire read can be
// queued as-is. Narrow peer credits still split it into independent frames.
func (s *Conn) write(b []byte, owned *wireFrame) (int, error) {
	if owned != nil {
		defer func() {
			if owned != nil {
				outputPool.Put(owned)
			}
		}()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	m := s.mux
	written := 0
	var nextRequest time.Time
	var backoff time.Duration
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
		available := s.writeCredit()
		if available > 0 {
			n := min(len(b), int(min(available, maxPayload)))
			p := s.packet(data)
			if owned != nil && written == 0 && n == len(b) {
				p.owned, p.payload = owned, b
				owned = nil
			} else {
				p.owned = outputPool.Get().(*wireFrame)
				p.payload = p.owned[headerSize : headerSize+n]
				copy(p.payload, b[:n])
			}
			s.sent += uint32(n)
			if err := m.sendAndUnlock(p); err != nil {
				return written, err
			}
			b = b[n:]
			written += n
			nextRequest, backoff = time.Time{}, 0
			continue
		}
		deadline := s.writeDeadline
		ask := !s.creditAsked
		// An immediate zero-credit reply must not provoke a tight request
		// loop. Unsolicited credit still wakes the writer without delay.
		var retry bool
		if ask {
			now := time.Now()
			if now.Before(nextRequest) {
				ask = false
				if deadline.IsZero() || nextRequest.Before(deadline) {
					deadline, retry = nextRequest, true
				}
			} else {
				s.creditAsked = true
				backoff = min(4*time.Millisecond, max(time.Millisecond, 2*backoff))
				nextRequest = now.Add(backoff)
			}
		}
		p := s.packet(creditRequest)
		m.mu.Unlock()
		if ask {
			if err := m.send(p); err != nil {
				return written, err
			}
		}
		if err := s.writeWait.wait(deadline); err != nil && !retry {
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
	s.readWait.signal()
	return nil
}
func (s *Conn) SetWriteDeadline(t time.Time) error {
	s.mux.mu.Lock()
	defer s.mux.mu.Unlock()
	s.writeDeadline = t
	s.writeWait.signal()
	return nil
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "vsock I/O deadline exceeded" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func (w *streamWait) wait(deadline time.Time) error {
	if deadline.IsZero() {
		<-w.changed
		return nil
	}
	duration := time.Until(deadline)
	if duration <= 0 {
		return timeoutError{}
	}
	if w.timer == nil {
		w.timer = time.NewTimer(duration)
	} else {
		w.timer.Reset(duration)
	}
	defer w.timer.Stop()
	select {
	case <-w.changed:
		return nil
	case <-w.timer.C:
		return timeoutError{}
	}
}
