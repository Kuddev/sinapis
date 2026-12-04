package nativevsock

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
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

func TestStreamCreditsAndGuestEOF(t *testing.T) {
	_, peer, c, p := testPair(t, 4)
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
		for i := 0; i < 5; i++ {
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
		changed := s.changed
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if got == 2 {
			break
		}
		if err := wait(changed, deadline); err != nil {
			t.Fatal(err)
		}
	}
}
