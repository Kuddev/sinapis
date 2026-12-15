package nativevsock

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

func testPair(t *testing.T, allocation uint32) (*Mux, net.Conn, net.Conn, packet) {
	t.Helper()
	host, guest := net.Pipe()
	m, err := New(host, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { guest.Close(); m.Close() })
	guest.SetDeadline(time.Now().Add(2 * time.Second))
	dialed := make(chan net.Conn, 1)
	dialErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		c, err := m.DialContext(ctx, 1339)
		if err != nil {
			dialErr <- err
			return
		}
		dialed <- c
	}()
	p, err := readPacket(guest)
	if err != nil {
		t.Fatal(err)
	}
	if p.op != request || p.src != 2 || p.dst != 3 || p.dport != 1339 || p.alloc != windowSize {
		t.Fatalf("bad request: %+v", p)
	}
	reply := packet{src: 3, dst: 2, sport: p.dport, dport: p.sport, op: response, alloc: allocation}
	if err := writePacket(guest, reply); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-dialed:
		return m, guest, c, reply
	case err := <-dialErr:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("dial timeout")
	}
	return nil, nil, nil, packet{}
}

func TestGuestResetReachesDialer(t *testing.T) {
	host, peer := net.Pipe()
	defer peer.Close()
	m, err := New(host, 42)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.DialContext(ctx, 1339)
		done <- err
	}()
	peer.SetDeadline(time.Now().Add(2 * time.Second))
	p, err := readPacket(peer)
	if err != nil || p.op != request {
		t.Fatal(p, err)
	}
	if err := writePacket(peer, packet{src: p.dst, dst: p.src, sport: p.dport, dport: p.sport, op: reset}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrGuestReset) {
		t.Fatal("missing peer reset", err)
	}
	if m.SilentIdle() || m.RetireIfSilent() {
		t.Fatal("retired a mux after a guest reset")
	}
}

func TestSilentHandshakeReleasesOnlyItsStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, peer := net.Pipe()
		defer peer.Close()
		m, err := New(host, 3)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		start := time.Now()
		var prev uint32
		for i := range 6 {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			done := make(chan error, 1)
			go func() { _, err := m.DialContext(ctx, 1339); done <- err }()
			p, err := readPacket(peer)
			if err != nil || p.op != request || p.sport == prev {
				t.Fatal(i, p, err)
			}
			prev = p.sport
			r, err := readPacket(peer)
			cancel()
			if err != nil || r.op != reset || r.sport != p.sport || !errors.Is(<-done, context.DeadlineExceeded) {
				t.Fatal(i, r, err)
			}
			m.mu.Lock()
			live, streams := m.err == nil, len(m.streams)
			m.mu.Unlock()
			if !live || streams != 0 || time.Since(start) != time.Duration(i+1)*10*time.Second {
				t.Fatal(i, live, streams, time.Since(start))
			}
		}
		t.Log("six unanswered requests, six resets, no streams, transport open after", time.Since(start))
		if !m.SilentIdle() {
			t.Fatal("silent transport still busy")
		}
		// 已超时的流也可能收到迟到的 reset，不能再按静默连接处理。
		if err := writePacket(peer, packet{src: 3, dst: 2, sport: 1339, dport: prev, op: reset}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if m.SilentIdle() || m.RetireIfSilent() {
			t.Fatal("ignored late reply")
		}
	})
}

func TestRetireSilentTransportRejectsConcurrentDial(t *testing.T) {
	host, peer := net.Pipe()
	defer peer.Close()
	m, err := New(host, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	peer.SetDeadline(time.Now().Add(2 * time.Second))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := m.DialContext(ctx, 1339); done <- err }()
	if p, err := readPacket(peer); err != nil || p.op != request || m.RetireIfSilent() {
		t.Fatal("unprotected concurrent dial", p, err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !m.RetireIfSilent() || m.RetireIfSilent() {
		t.Fatal("expected exactly one retirement")
	}
	if _, err := m.DialContext(t.Context(), 1339); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}

func TestStreamCreditsAndGuestEOF(t *testing.T) {
	mux, peer, c, p := testPair(t, 4)
	if mux.RetireIfSilent() {
		t.Fatal("retired connected stream")
	}
	writeDone := make(chan error, 1)
	go func() {
		n, err := c.Write([]byte("abcdefgh"))
		if err == nil && n != 8 {
			err = io.ErrShortWrite
		}
		writeDone <- err
	}()
	first, err := readPacket(peer)
	if err != nil || string(first.payload) != "abcd" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	ask, err := readPacket(peer)
	if err != nil || ask.op != creditRequest {
		t.Fatalf("credit request=%+v err=%v", ask, err)
	}
	select {
	case err := <-writeDone:
		t.Fatalf("write completed before credit: %v", err)
	default:
	}
	p.op = creditUpdate
	p.forwarded = 4
	if err := writePacket(peer, p); err != nil {
		t.Fatal(err)
	}
	second, err := readPacket(peer)
	if err != nil || string(second.payload) != "efgh" {
		t.Fatalf("second=%+v err=%v", second, err)
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	p.op = data
	p.payload = []byte("reply")
	p.forwarded = 8
	if err := writePacket(peer, p); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "reply" {
		t.Fatalf("reply %q: %v", buf, err)
	}
	credit, err := readPacket(peer)
	if err != nil || credit.op != creditUpdate || credit.forwarded != 5 {
		t.Fatalf("credit %+v %v", credit, err)
	}
	p.op = shutdown
	p.payload = nil
	p.flags = 2
	if err := writePacket(peer, p); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(buf); err != io.EOF {
		t.Fatalf("read after guest shutdown: %v", err)
	}
}

func TestMalformedFrameAndCreditAreRejected(t *testing.T) {
	t.Run("oversized", func(t *testing.T) {
		var b bytes.Buffer
		writePacket(&b, packet{src: 3, dst: 2, op: data})
		h := b.Bytes()
		h[26] = 2
		if _, err := readPacket(bytes.NewReader(h)); err == nil {
			t.Fatal("oversized frame accepted")
		}
	})
	t.Run("ack unsent", func(t *testing.T) {
		_, peer, c, p := testPair(t, windowSize)
		p.op = creditUpdate
		p.forwarded = 1
		if err := writePacket(peer, p); err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("impossible credit accepted")
		}
	})
	t.Run("receive window", func(t *testing.T) {
		_, peer, c, p := testPair(t, windowSize)
		p.op = data
		p.payload = make([]byte, maxPayload)
		for i := 0; i <= windowSize/maxPayload; i++ {
			if err := writePacket(peer, p); err != nil {
				t.Fatal(err)
			}
		}
		resetPacket, err := readPacket(peer)
		if err != nil || resetPacket.op != reset {
			t.Fatalf("missing reset: %+v %v", resetPacket, err)
		}
		c.Close()
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("read after close: %v", err)
		}
	})
}

func TestDeadlinesCancellationAndTransportClose(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		_, _, c, _ := testPair(t, 1)
		c.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
		_, err := c.Read(make([]byte, 1))
		var n net.Error
		if !errors.As(err, &n) || !n.Timeout() {
			t.Fatalf("read deadline: %v", err)
		}
	})
	t.Run("zero credit", func(t *testing.T) {
		_, _, c, _ := testPair(t, 0)
		c.SetWriteDeadline(time.Now().Add(10 * time.Millisecond))
		n, err := c.Write([]byte("x"))
		var e net.Error
		if n != 0 || !errors.As(err, &e) || !e.Timeout() {
			t.Fatalf("write deadline: %d %v", n, err)
		}
	})
	t.Run("transport", func(t *testing.T) {
		m, _, c, _ := testPair(t, 1)
		m.Close()
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("closed transport read succeeded")
		}
	})
	t.Run("dial cancellation", func(t *testing.T) {
		a, b := net.Pipe()
		m, _ := New(a, 3)
		defer b.Close()
		defer m.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := m.DialContext(ctx, 1339); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestForwardedCreditWrap(t *testing.T) {
	m, peer, c, p := testPair(t, 16)
	s := c.(*Conn)
	m.mu.Lock()
	s.sent = 3
	s.peerForwarded = ^uint32(0) - 4
	m.mu.Unlock()
	p.op = creditUpdate
	p.forwarded = 2
	if err := writePacket(peer, p); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		got, err := s.peerForwarded, s.err
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if got == 2 {
			break
		}
		if err := s.readWait.wait(deadline); err != nil {
			t.Fatal(err)
		}
	}
}

// The test peer owns each decoded packet and can keep it across reads.
func readPacket(r io.Reader) (packet, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return packet{}, err
	}
	p, size, err := decodeHeader(h[:])
	if err != nil {
		return packet{}, err
	}
	p.payload = make([]byte, size)
	_, err = io.ReadFull(r, p.payload)
	return p, err
}

func writePacket(w io.Writer, p packet) error {
	wire := make([]byte, headerSize+len(p.payload))
	p.encodeHeader(wire)
	copy(wire[headerSize:], p.payload)
	return writeAll(w, wire)
}

// The caller owns b again as soon as Write returns, even when the transport
// writer is blocked. Multiple queued frames must keep their own payload.
func TestQueuedWritesRetainCallerBytes(t *testing.T) {
	_, peer, conn, _ := testPair(t, windowSize)
	buf := make([]byte, 1024)
	for seq := byte(1); seq <= 24; seq++ {
		for i := range buf {
			buf[i] = seq
		}
		if n, err := conn.Write(buf); err != nil || n != len(buf) {
			t.Fatalf("write %d: n=%d, err=%v", seq, n, err)
		}
	}
	clear(buf)
	for seq := byte(1); seq <= 24; seq++ {
		p, err := readPacket(peer)
		if err != nil || len(p.payload) != len(buf) {
			t.Fatalf("read %d: n=%d, err=%v", seq, len(p.payload), err)
		}
		for _, v := range p.payload {
			if v != seq {
				t.Fatalf("frame %d contains byte %d", seq, v)
			}
		}
	}
}

func TestReceiveWindowGrowsAcrossWrap(t *testing.T) {
	m, peer, c, p := testPair(t, windowSize)
	s := c.(*Conn)
	p.op = data
	var want []byte
	send := func(n int, fill byte) {
		t.Helper()
		p.payload = bytes.Repeat([]byte{fill}, n)
		want = append(want, p.payload...)
		if err := m.receive(p); err != nil {
			t.Fatal(err)
		}
		clear(p.payload)
		m.mu.Lock()
		size := len(s.buffer)
		m.mu.Unlock()
		if size > windowSize || size < len(want) || len(want) <= 4096 && size > 4096 {
			t.Fatalf("queued=%d, allocated=%d", len(want), size)
		}
	}
	var consumed uint32
	read := func(n int) {
		t.Helper()
		buf := make([]byte, n)
		if _, err := io.ReadFull(c, buf); err != nil || !bytes.Equal(buf, want[:n]) {
			t.Fatalf("wrong payload at offset %d: %v", consumed, err)
		}
		want = want[n:]
		consumed += uint32(n)
		credit, err := readPacket(peer)
		if err != nil || credit.op != creditUpdate || credit.alloc != windowSize || credit.forwarded != consumed {
			t.Fatalf("credit after resize: %+v %v", credit, err)
		}
	}
	send(0, 0)
	send(3500, 1)
	read(3000)
	send(3500, 2)
	send(2048, 3)
	read(4001)
	for i := 0; len(want) < windowSize; i++ {
		send(min(windowSize-len(want), maxPayload), byte(i))
	}
	read(windowSize)
}

func BenchmarkSmallRPCReceive(b *testing.B) {
	m := &Mux{cid: 3, streams: make(map[uint32]*Conn)}
	p := packet{src: 3, dst: 2, sport: 1339, dport: 1025, op: data, payload: make([]byte, 512)}
	b.ReportAllocs()
	for b.Loop() {
		s := &Conn{local: p.dport, remote: p.sport, connected: true}
		m.streams[p.dport] = s
		if err := m.receive(p); err != nil || s.used != len(p.payload) {
			b.Fatal("receive failed", err)
		}
	}
}

func TestUploadQueuesIndependentFrames(t *testing.T) {
	_, peer, c, _ := testPair(t, windowSize)
	buf := make([]byte, 3*maxPayload+11)
	for i := range buf {
		buf[i] = byte(i/maxPayload + 1)
	}
	want := bytes.Clone(buf[:len(buf)-2])
	src := bytes.NewReader(buf)
	n, err := io.Copy(c, io.LimitReader(src, int64(len(want))))
	if err != nil || n != int64(len(want)) || src.Len() != 2 {
		t.Fatal(n, err, src.Len())
	}
	clear(buf)
	for len(want) > 0 {
		p, err := readPacket(peer)
		size := min(len(want), maxPayload)
		if err != nil || p.op != data || !bytes.Equal(p.payload, want[:size]) {
			t.Fatalf("queued size=%d want=%d err=%v", len(p.payload), size, err)
		}
		want = want[size:]
	}
}

func TestUploadCreditSplitAndReadError(t *testing.T) {
	_, peer, c, reply := testPair(t, 7)
	want := []byte("split on seven")
	done := make(chan error, 1)
	go func() {
		r := io.MultiReader(bytes.NewReader(want), iotest.ErrReader(io.ErrUnexpectedEOF))
		n, err := io.Copy(c, io.LimitReader(r, maxPayload))
		if n != int64(len(want)) {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	for i := 0; i < len(want); i += 7 {
		p, err := readPacket(peer)
		if err != nil || p.op != data || !bytes.Equal(p.payload, want[i:i+7]) {
			t.Fatal(i, err, p.op, len(p.payload))
		}
		if i == 0 {
			if ask, err := readPacket(peer); err != nil || ask.op != creditRequest {
				t.Fatal(ask.op, err)
			}
			reply.op, reply.forwarded = creditUpdate, 7
			if err := writePacket(peer, reply); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}

func TestUploadDeadlineAtZeroCredit(t *testing.T) {
	_, _, c, _ := testPair(t, 0)
	c.SetWriteDeadline(time.Now().Add(10 * time.Millisecond))
	n, err := io.Copy(c, io.LimitReader(bytes.NewReader(make([]byte, maxPayload)), maxPayload))
	var e net.Error
	if n != 0 || !errors.As(err, &e) || !e.Timeout() {
		t.Fatal(n, err)
	}
}

// A busy guest can answer every request before its disk writer returns
// any credit. Model a 50 us round trip and a stalled 50 ms write.
func TestCreditRequestsDuringGuestStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, peer, c, p := testPair(t, 0)
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			_, err := c.Write([]byte("ok"))
			done <- err
		}()
		p.op = creditUpdate
		var asks int
		for {
			f, err := readPacket(peer)
			if err != nil {
				t.Fatal(err)
			}
			if f.op == data {
				if string(f.payload) != "ok" || time.Since(start) < 50*time.Millisecond {
					t.Fatal("data before credit")
				}
				break
			}
			if f.op != creditRequest {
				t.Fatal("unexpected op", f.op)
			}
			asks++
			time.Sleep(50 * time.Microsecond)
			if time.Since(start) >= 50*time.Millisecond {
				p.alloc = 2
			}
			if err := writePacket(peer, p); err != nil {
				t.Fatal(err)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		t.Logf("requests=%d stall=%v", asks, time.Since(start))
		if asks > 16 || time.Since(start) > 54*time.Millisecond {
			t.Fatal("unbounded requests or slow recovery")
		}
	})
}

func TestCreditBackoffWakesOnUpdateOrDeadline(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			_, peer, c, reply := testPair(t, 0)
			start := time.Now()
			done := make(chan error, 1)
			go func() {
				_, err := c.Write([]byte("ok"))
				done <- err
			}()
			ask, err := readPacket(peer)
			if err != nil || ask.op != creditRequest {
				t.Fatal(ask.op, err)
			}
			reply.op = creditUpdate
			if err := writePacket(peer, reply); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			const delay = 250 * time.Microsecond
			if timeout {
				if err := c.SetWriteDeadline(start.Add(delay)); err != nil {
					t.Fatal(err)
				}
				var e net.Error
				if err := <-done; !errors.As(err, &e) || !e.Timeout() {
					t.Fatal(err)
				}
			} else {
				time.Sleep(delay)
				reply.alloc = 2
				if err := writePacket(peer, reply); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				f, err := readPacket(peer)
				if err != nil || f.op != data || string(f.payload) != "ok" {
					t.Fatal(f.op, err)
				}
			}
			if elapsed := time.Since(start); elapsed != delay {
				t.Fatal("credit wake delayed", elapsed)
			}
		})
	}
}

func TestUploadAlignsAfterHeader(t *testing.T) {
	_, peer, c, reply := testPair(t, maxPayload)
	header := []byte("headers")
	if _, err := c.Write(header); err != nil {
		t.Fatal(err)
	}
	f, err := readPacket(peer)
	if err != nil || !bytes.Equal(f.payload, header) {
		t.Fatal(f.op, err)
	}
	body := make([]byte, 2*maxPayload)
	for i := range body {
		body[i] = byte(i)
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(c, io.LimitReader(bytes.NewReader(body), int64(len(body))))
		done <- err
	}()
	offset := 0
	for i, size := range []int{maxPayload - len(header), maxPayload, len(header)} {
		if i > 0 {
			p, err := readPacket(peer)
			if err != nil || p.op != creditRequest {
				t.Fatal(i, p.op, err)
			}
			reply.op, reply.forwarded = creditUpdate, uint32(offset+len(header))
			if err := writePacket(peer, reply); err != nil {
				t.Fatal(err)
			}
		}
		frame, err := readPacket(peer)
		if err != nil || frame.op != data || !bytes.Equal(frame.payload, body[offset:offset+size]) {
			t.Fatal(i, err, frame.op, len(frame.payload), size)
		}
		offset += size
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type uploadReadFunc func([]byte) (int, error)

func (f uploadReadFunc) Read(buf []byte) (int, error) { return f(buf) }

func TestUploadRechecksCreditAfterRead(t *testing.T) {
	m, peer, c, p := testPair(t, maxPayload)
	src := uploadReadFunc(func(buf []byte) (int, error) {
		if len(buf) != maxPayload {
			t.Errorf("initial window=%d", len(buf))
		}
		shrunk := p
		shrunk.op, shrunk.alloc = creditUpdate, 3
		if err := m.receive(shrunk); err != nil {
			return 0, err
		}
		return copy(buf, "abcdef"), io.EOF
	})
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(c, io.LimitReader(src, maxPayload))
		done <- err
	}()
	for _, want := range []string{"abc", "def"} {
		f, err := readPacket(peer)
		if err != nil || f.op != data || string(f.payload) != want {
			t.Fatal(err, f.op, len(f.payload))
		}
		if want == "abc" {
			request, err := readPacket(peer)
			if err != nil || request.op != creditRequest {
				t.Fatal(err, request.op)
			}
			p.op, p.alloc, p.forwarded = creditUpdate, 3, 3
			if err := writePacket(peer, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type batchSink func([]byte) (int, error)

func (f batchSink) Write(b []byte) (int, error) { return f(b) }

func TestMixedWireBatch(t *testing.T) {
	var batch wireBatch
	for _, stop := range []int{0, 1, 2, 3} {
		q := make(chan packet, 2)
		makeData := func(value byte) packet {
			owned := outputPool.Get().(*wireFrame)
			owned[headerSize] = value
			return packet{op: data, owned: owned, payload: owned[headerSize : headerSize+1]}
		}
		first, last := makeData(1), makeData(3)
		q <- packet{op: creditRequest}
		q <- last
		calls := 0
		err := batch.write(batchSink(func(wire []byte) (int, error) {
			calls++
			p, n, err := decodeHeader(wire[:headerSize])
			if err != nil || len(wire) != headerSize+n {
				t.Fatal(calls, err, n)
			}
			if calls == 2 {
				if p.op != creditRequest || n != 0 {
					t.Fatal("control packet changed")
				}
			} else {
				want := first.owned
				if calls == 3 {
					want = last.owned
				}
				if p.op != data || n != 1 || &wire[0] != &want[0] || wire[headerSize] != byte(calls) {
					t.Fatal("data copied or reordered", calls)
				}
			}
			if calls == stop {
				return 0, io.ErrClosedPipe
			}
			return len(wire), nil
		}), first, q)
		if stop == 0 && (err != nil || calls != 3) || stop > 0 && (!errors.Is(err, io.ErrClosedPipe) || calls != stop) {
			t.Fatal(stop, calls, err)
		}
		for i := range batch.parts {
			if batch.frames[i] != nil || batch.parts[i] != nil || batch.vec != nil {
				t.Fatal("batch retained a released frame", i)
			}
		}
	}
}
