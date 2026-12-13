package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

type orderedMuxUSB struct {
	*simulatedMuxUSB
	next    map[uint16]uint32
	orderMu sync.Mutex
}

func (u *orderedMuxUSB) Bulk(ctx context.Context, ep byte, data []byte, maximum int) ([]byte, error) {
	if ep&0x80 == 0 && len(data) >= 36 && binary.BigEndian.Uint32(data) == 6 {
		tcp := data[16:]
		local := binary.BigEndian.Uint16(tcp)
		u.orderMu.Lock()
		seq := binary.BigEndian.Uint32(tcp[4:])
		if expected := u.next[local]; seq != expected {
			u.orderMu.Unlock()
			return nil, fmt.Errorf("guest expected sequence %d, received %d", expected, seq)
		}
		u.next[local] += uint32(len(tcp) - 20)
		if tcp[13]&2 != 0 {
			u.next[local]++
		}
		u.orderMu.Unlock()
	}
	return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
}

func TestUSBMuxConcurrentReadAcknowledgementsKeepWireSequence(t *testing.T) {
	previous := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(previous)
	usb := &orderedMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB(), next: make(map[uint16]uint32)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	const count = 20000
	inflight := make(chan struct{}, 8)
	done := make(chan error, 1)
	go func() {
		data := bytes.Repeat([]byte{0x5a}, 64)
		for range count {
			select {
			case inflight <- struct{}{}:
			case <-ctx.Done():
				done <- ctx.Err()
				return
			}
			if _, err := conn.Write(data); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	var readErr error
	n := 0
	for range count {
		var data [64]byte
		var received int
		received, readErr = io.ReadFull(conn, data[:])
		n += received
		if readErr != nil {
			cancel()
			break
		}
		<-inflight
	}
	writeErr := <-done
	if readErr != nil || writeErr != nil {
		t.Fatalf("read %d bytes: read=%v write=%v", n, readErr, writeErr)
	}
}

type simulatedMuxUSB struct {
	input         chan []byte
	done          chan struct{}
	once          sync.Once
	mu            sync.Mutex
	sequence      map[uint16]uint32
	received      map[uint16]uint32
	echoPending   map[uint16][]byte
	maxPacket     int
	clearReserved bool
}

func newSimulatedMuxUSB() *simulatedMuxUSB {
	return &simulatedMuxUSB{input: make(chan []byte, 128), done: make(chan struct{}), sequence: map[uint16]uint32{}, received: map[uint16]uint32{}, echoPending: map[uint16][]byte{}}
}
func (u *simulatedMuxUSB) Close() error { u.once.Do(func() { close(u.done) }); return nil }
func (u *simulatedMuxUSB) Bulk(ctx context.Context, ep byte, data []byte, max int) ([]byte, error) {
	if ep&0x80 != 0 {
		select {
		case p := <-u.input:
			if u.clearReserved && len(p) >= 16 && binary.BigEndian.Uint32(p) != 0 {
				clear(p[8:12])
			}
			return p, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-u.done:
			return nil, net.ErrClosed
		}
	}
	if len(data) == 0 {
		return nil, nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.maxPacket = maxInt(u.maxPacket, len(data))
	protocol := binary.BigEndian.Uint32(data)
	if protocol == 0 {
		reply := make([]byte, 20)
		binary.BigEndian.PutUint32(reply[4:], 20)
		binary.BigEndian.PutUint32(reply[8:], 2)
		u.input <- reply
		return nil, nil
	}
	if protocol != 6 {
		return nil, nil
	}
	tcp := data[16:]
	local, remote := binary.BigEndian.Uint16(tcp), binary.BigEndian.Uint16(tcp[2:])
	seq := binary.BigEndian.Uint32(tcp[4:])
	flags := tcp[13]
	payload := tcp[20:]
	if flags == 2 {
		u.sequence[local] = 1
		u.received[local] = 1
		u.input <- muxTCP(remote, local, 0, 1, 0x12, nil)
	} else if flags == 0x10 {
		if len(payload) > 0 {
			u.received[local] = seq + uint32(len(payload))
			u.echoPending[local] = append(u.echoPending[local], payload...)
		}
		// The echo peer must obey the host's receive window even while it
		// acknowledges writes. Otherwise a slow reader makes this fixture
		// overflow a valid bounded connection before the reader is scheduled.
		ack := binary.BigEndian.Uint32(tcp[8:])
		window := uint32(binary.BigEndian.Uint16(tcp[14:])) << 8
		sent := false
		for len(u.echoPending[local]) > 0 {
			available := int32(ack + window - u.sequence[local])
			if available <= 0 {
				break
			}
			n := min(int(available), len(u.echoPending[local]), muxPayload)
			packet := muxTCP(remote, local, u.sequence[local], u.received[local], 0x10, u.echoPending[local][:n])
			u.sequence[local] += uint32(n)
			u.echoPending[local] = u.echoPending[local][n:]
			u.input <- packet
			sent = true
		}
		if len(payload) > 0 && !sent {
			u.input <- muxTCP(remote, local, u.sequence[local], u.received[local], 0x10, nil)
		}
	}
	return nil, nil
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func muxTCP(remote, local uint16, seq, ack uint32, flags byte, data []byte) []byte {
	packet := make([]byte, 36+len(data))
	binary.BigEndian.PutUint32(packet, 6)
	binary.BigEndian.PutUint32(packet[4:], uint32(len(packet)))
	binary.BigEndian.PutUint32(packet[8:], 0xfeedface)
	tcp := packet[16:]
	binary.BigEndian.PutUint16(tcp, remote)
	binary.BigEndian.PutUint16(tcp[2:], local)
	binary.BigEndian.PutUint32(tcp[4:], seq)
	binary.BigEndian.PutUint32(tcp[8:], ack)
	tcp[12], tcp[13] = 5<<4, flags
	binary.BigEndian.PutUint16(tcp[14:], 1024)
	copy(tcp[20:], data)
	return packet
}

type duplexHandshakeUSB struct {
	*simulatedMuxUSB
	reads       atomic.Uint32
	versionRead chan struct{}
	setupRead   chan struct{}
}

func (u *duplexHandshakeUSB) Bulk(ctx context.Context, ep byte, data []byte, maximum int) ([]byte, error) {
	if ep&0x80 != 0 {
		switch u.reads.Add(1) {
		case 1:
			close(u.versionRead)
		case 2:
			close(u.setupRead)
		}
		return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
	}
	result, err := u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
	if err != nil {
		return result, err
	}
	var read <-chan struct{}
	switch binary.BigEndian.Uint32(data) {
	case 0:
		read = u.versionRead
	case 2:
		read = u.setupRead
	default:
		return result, nil
	}
	// USB directions progress independently. The guest can prepare its reply
	// before acknowledging OUT and require an outstanding IN to finish it.
	select {
	case <-read:
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-u.done:
		return nil, net.ErrClosed
	}
}

func TestUSBMuxNegotiatesWhileBothDirectionsArePending(t *testing.T) {
	usb := &duplexHandshakeUSB{simulatedMuxUSB: newSimulatedMuxUSB(), versionRead: make(chan struct{}), setupRead: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 62078)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestUSBMuxAcceptsRestoreOSReservedHeaderWord(t *testing.T) {
	usb := newSimulatedMuxUSB()
	usb.clearReserved = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 62078)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	want := []byte("restore service request")
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("restored stream = %q, want %q", got, want)
	}
}

func TestUSBMuxDrainsGuestDataBeforeEOF(t *testing.T) {
	for _, combined := range []bool{false, true} {
		t.Run(fmt.Sprint(combined), func(t *testing.T) {
			usb := newSimulatedMuxUSB()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
			if err != nil {
				t.Fatal(err)
			}
			defer mux.Close()
			conn, err := mux.DialContext(ctx, 22)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(time.Second))
			c := conn.(*muxConn)
			prefix, tail := []byte("archive data"), []byte("last archive bytes")
			usb.input <- muxTCP(22, c.local, 1, 1, 0x18, prefix)
			seq := uint32(1 + len(prefix))
			if combined {
				usb.input <- muxTCP(22, c.local, seq, 1, 0x19, tail)
			} else {
				usb.input <- muxTCP(22, c.local, seq, 1, 0x18, tail)
				usb.input <- muxTCP(22, c.local, seq+uint32(len(tail)), 1, 0x11, nil)
			}
			got, err := io.ReadAll(conn)
			if err != nil || string(got) != string(prefix)+string(tail) {
				t.Fatalf("guest close lost data or returned a protocol error: %q, %v", got, err)
			}
			if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("read after guest FIN: %d, %v", n, err)
			}
			// A guest's FIN closes only its sending direction.
			if _, err := conn.Write([]byte("final client acknowledgement")); err != nil {
				t.Fatal("guest FIN prevented a final client write", err)
			}
		})
	}
}

type delayedAckMuxUSB struct {
	*simulatedMuxUSB
	request []byte
}

// USB ends a transfer on a short packet. RestoreOS rejects mux packets that
// merge with the next transfer when a full-size packet is missing its ZLP.
type shortPacketMuxUSB struct {
	*simulatedMuxUSB
	packetSize int
	pending    []byte
	zlpError   error
}

func (u *shortPacketMuxUSB) Bulk(ctx context.Context, ep byte, data []byte, maximum int) ([]byte, error) {
	if ep&0x80 != 0 {
		return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
	}
	if len(data) == 0 && len(u.pending) == 0 {
		return nil, errors.New("unexpected zero-length transfer")
	}
	if len(data) == 0 && u.zlpError != nil {
		return nil, u.zlpError
	}
	u.pending = append(u.pending, data...)
	if len(data) > 0 && len(data)%u.packetSize == 0 {
		return nil, nil
	}
	packet := u.pending
	u.pending = nil
	if len(packet) < 8 || int(binary.BigEndian.Uint32(packet[4:])) != len(packet) {
		return nil, errors.New("RestoreOS received merged mux packets")
	}
	return u.simulatedMuxUSB.Bulk(ctx, ep, packet, maximum)
}

func TestUSBMuxTerminatesFullUSBPackets(t *testing.T) {
	for _, packetSize := range []int{64, 512, 1024} {
		t.Run(fmt.Sprint(packetSize), func(t *testing.T) {
			usb := &shortPacketMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB(), packetSize: packetSize}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			mux, err := NewUSBMux(ctx, usb, 0x81, 2, uint16(packetSize))
			if err != nil {
				t.Fatal(err)
			}
			defer mux.Close()
			conn, err := mux.DialContext(ctx, 62078)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(time.Second))
			for _, size := range []int{packetSize - 36, packetSize - 35, 2*muxWindow + 41} {
				want := bytes.Repeat([]byte{0xa5}, size)
				done := make(chan error, 1)
				go func() { _, err := conn.Write(want); done <- err }()
				got := make([]byte, len(want))
				_, readErr := io.ReadFull(conn, got)
				writeErr := <-done
				if readErr != nil || writeErr != nil || !bytes.Equal(got, want) {
					t.Fatalf("%d-byte stream: read=%v write=%v equal=%v", size, readErr, writeErr, bytes.Equal(got, want))
				}
			}
		})
	}
}

func TestUSBMuxClosesAfterFailedTerminatingPacket(t *testing.T) {
	failure := errors.New("zero-length transfer failed")
	usb := &shortPacketMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB(), packetSize: 512, zlpError: failure}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 62078)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if n, err := conn.Write(make([]byte, 512-36)); n != 0 || !errors.Is(err, failure) {
		t.Fatalf("failed termination: wrote %d, error %v", n, err)
	}
	select {
	case <-mux.Done():
	default:
		t.Fatal("failed USB transfer left mux open")
	}
}

func (u *delayedAckMuxUSB) Bulk(ctx context.Context, ep byte, data []byte, maximum int) ([]byte, error) {
	if ep&0x80 == 0 && len(data) >= 36 && binary.BigEndian.Uint32(data) == 6 {
		tcp := data[16:]
		if tcp[13] == 0x10 && len(tcp) > 20 {
			u.request = append(u.request, tcp[20:]...)
			// RestoreOS can acknowledge only when a complete length-prefixed
			// request is available to its service. The header is a separate write.
			if len(u.request) >= 4 && len(u.request) == 4+int(binary.BigEndian.Uint32(u.request)) {
				local, remote := binary.BigEndian.Uint16(tcp), binary.BigEndian.Uint16(tcp[2:])
				seq := binary.BigEndian.Uint32(tcp[4:])
				u.input <- muxTCP(remote, local, 1, seq+uint32(len(tcp)-20), 0x10, u.request)
			}
			return nil, nil
		}
	}
	return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
}

func TestUSBMuxWritesRequestBodyBeforeGuestAcknowledgesHeader(t *testing.T) {
	usb := &delayedAckMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB()}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 62078)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(250 * time.Millisecond))
	body := []byte("QueryType")
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, uint32(len(body)))
	if n, err := conn.Write(header); err != nil || n != len(header) {
		t.Fatalf("header write stalled before body: n=%d error=%v", n, err)
	}
	if n, err := conn.Write(body); err != nil || n != len(body) {
		t.Fatalf("body write: n=%d error=%v", n, err)
	}
	want := append(header, body...)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("service response: %q error=%v", got, err)
	}
}

type windowedMuxUSB struct {
	*simulatedMuxUSB
	sent chan int
}

func (u *windowedMuxUSB) Bulk(ctx context.Context, ep byte, data []byte, maximum int) ([]byte, error) {
	if ep&0x80 == 0 && len(data) > 36 && binary.BigEndian.Uint32(data) == 6 && data[29] == 0x10 {
		u.sent <- len(data) - 36
		return nil, nil
	}
	return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
}

func TestUSBMuxAcknowledgementsAcrossSequenceWrap(t *testing.T) {
	usb := &windowedMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB(), sent: make(chan int, 32)}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	c := conn.(*muxConn)
	start := ^uint32(0) - 50
	c.mu.Lock()
	c.tx, c.acked = start, start
	c.mu.Unlock()
	if n, err := conn.Write(make([]byte, 100)); err != nil || n != 100 {
		t.Fatal(n, err)
	}
	// The sender has wrapped before the ACK for an earlier segment arrives.
	end := start + 100
	usb.input <- muxTCP(22, c.local, 1, start+40, 0x10, []byte("old"))
	usb.input <- muxTCP(22, c.local, 4, end, 0x10, []byte("new"))
	usb.input <- muxTCP(22, c.local, 7, start+40, 0x10, []byte("dup"))
	got := make([]byte, 9)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "oldnewdup" {
		t.Fatalf("valid ACK around 4 GiB interrupted the stream: %q, %v", got, err)
	}
	c.mu.Lock()
	acknowledged := c.acked
	c.mu.Unlock()
	if acknowledged != end {
		t.Fatalf("stale ACK rewound the send window: %d, want %d", acknowledged, end)
	}
	usb.input <- muxTCP(22, c.local, 10, end+1, 0x10, nil)
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("accepted acknowledgement for bytes never sent", err)
	}
}

func TestUSBMuxWaitsForAcknowledgementAtWindowLimit(t *testing.T) {
	usb := &windowedMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB(), sent: make(chan int, 32)}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 62078)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() {
		n, err := conn.Write(make([]byte, 2*muxWindow))
		if err == nil && n != 2*muxWindow {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	for sent := 0; sent < muxWindow; {
		select {
		case n := <-usb.sent:
			sent += n
			if sent > muxWindow {
				t.Fatal("sender exceeded the advertised receive window")
			}
		case err := <-done:
			t.Fatalf("sender stopped before filling the window: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-usb.sent:
		t.Fatal("sender ignored the full receive window")
	case err := <-done:
		t.Fatalf("write finished with untransmitted bytes: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	usb.input <- muxTCP(62078, conn.(*muxConn).local, 1, muxWindow+1, 0x10, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("window update did not resume the writer")
	}
}

type pendingReadMuxUSB struct {
	*simulatedMuxUSB
	reading atomic.Int32
}

func (u *pendingReadMuxUSB) Bulk(ctx context.Context, ep byte, data []byte, maximum int) ([]byte, error) {
	if ep&0x80 != 0 {
		u.reading.Add(1)
		defer u.reading.Add(-1)
		return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
	}
	if len(data) >= 36 && binary.BigEndian.Uint32(data) == 6 && data[29] == 0x10 {
		// The virtual controller may finish an OUT only while an IN is
		// posted. In particular an ACK must not stop the sole IN reader.
		for u.reading.Load() == 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-u.done:
				return nil, net.ErrClosed
			case <-time.After(time.Millisecond):
			}
		}
	}
	return u.simulatedMuxUSB.Bulk(ctx, ep, data, maximum)
}

func TestUSBMuxKeepsInputPendingWhileSendingAcknowledgements(t *testing.T) {
	usb := &pendingReadMuxUSB{simulatedMuxUSB: newSimulatedMuxUSB()}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(ctx, 62078)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	want := bytes.Repeat([]byte("restore"), 16<<10)
	done := make(chan error, 1)
	go func() { _, err := conn.Write(want); done <- err }()
	got := make([]byte, len(want))
	_, readErr := io.ReadFull(conn, got)
	writeErr := <-done
	if readErr != nil || writeErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("duplex stream: read=%v write=%v equal=%v", readErr, writeErr, bytes.Equal(got, want))
	}
}

type failedHandshakeUSB struct {
	done     chan struct{}
	once     sync.Once
	failedEP byte
	err      error
	finished atomic.Int32
}

func (u *failedHandshakeUSB) Close() error {
	u.once.Do(func() { close(u.done) })
	return nil
}

func (u *failedHandshakeUSB) Bulk(ctx context.Context, ep byte, _ []byte, _ int) ([]byte, error) {
	defer u.finished.Add(1)
	if ep == u.failedEP {
		return nil, u.err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-u.done:
		return nil, net.ErrClosed
	}
}

func TestUSBMuxHandshakeFailureCancelsOtherDirection(t *testing.T) {
	for _, ep := range []byte{0x81, 2} {
		failure := errors.New("handshake transfer failed")
		usb := &failedHandshakeUSB{done: make(chan struct{}), failedEP: ep, err: failure}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		mux, err := NewUSBMux(ctx, usb, 0x81, 2, 512)
		if mux != nil || !errors.Is(err, failure) || ctx.Err() != nil || usb.finished.Load() != 2 {
			t.Errorf("endpoint %x: mux=%v error=%v context=%v finished=%d", ep, mux, err, ctx.Err(), usb.finished.Load())
		}
		cancel()
	}
}

func TestUSBMuxStreamsMultipleGuestPorts(t *testing.T) {
	usb := newSimulatedMuxUSB()
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	var wait sync.WaitGroup
	for _, port := range []uint16{22, 62078} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, err := mux.DialContext(ctx, port)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			content := bytes.Repeat([]byte{byte(port), 1, 2, 3}, 25000)
			if _, err := conn.Write(content); err != nil {
				t.Error(err)
				return
			}
			reply := make([]byte, len(content))
			if _, err := io.ReadFull(conn, reply); err != nil {
				t.Error(err)
				return
			}
			if !bytes.Equal(content, reply) {
				t.Error("guest stream changed bytes")
			}
		}()
	}
	wait.Wait()
	usb.mu.Lock()
	defer usb.mu.Unlock()
	if usb.maxPacket > 32<<10 {
		t.Fatalf("RestoreOS mux packet split limit exceeded: %d", usb.maxPacket)
	}
}

func TestUSBMuxReadDeadlineAndClose(t *testing.T) {
	usb := newSimulatedMuxUSB()
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(context.Background(), 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("read deadline ignored")
	}
	conn.SetReadDeadline(time.Time{})
	mux.Close()
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("closed mux kept TCP stream open")
	}
}

func muxClientRequest(t *testing.T, conn net.Conn, tag uint32, value any) map[string]any {
	t.Helper()
	if err := writeMuxReply(conn, tag, value); err != nil {
		t.Fatal(err)
	}
	var header [16]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		t.Fatal(err)
	}
	n := binary.LittleEndian.Uint32(header[:])
	if n < 16 || n > 1<<20 {
		t.Fatal("bad server reply")
	}
	data := make([]byte, n-16)
	if _, err := io.ReadFull(conn, data); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if _, err := plist.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestUSBMuxdPlistConnectCarriesRestoreStream(t *testing.T) {
	usb := newSimulatedMuxUSB()
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ServeUSBMux(ctx, listener, mux, MuxDevice{ID: 1, ProductID: 0x12ab, Serial: "TEST-ECID"})
	}()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	devices := muxClientRequest(t, conn, 1, map[string]any{"MessageType": "ListDevices"})
	if _, ok := devices["DeviceList"]; !ok {
		t.Fatal("device list missing")
	}
	port := uint16(62078)
	response := muxClientRequest(t, conn, 2, map[string]any{"MessageType": "Connect", "DeviceID": uint64(1), "PortNumber": uint64(port>>8 | port<<8)})
	if response["Number"] != uint64(0) {
		t.Fatalf("connect=%v", response)
	}
	content := []byte("restored protocol payload")
	if _, err := conn.Write(content); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len(content))
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, reply) {
		t.Fatal("restore stream changed")
	}
	conn.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestUSBMuxRejectsMalformedGuestFrame(t *testing.T) {
	usb := newSimulatedMuxUSB()
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	conn, err := mux.DialContext(context.Background(), 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	bad := make([]byte, 16)
	binary.BigEndian.PutUint32(bad, 6)
	binary.BigEndian.PutUint32(bad[4:], 16)
	binary.BigEndian.PutUint32(bad[8:], 0x12345678)
	usb.input <- bad
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("bad mux magic accepted")
	}
}
