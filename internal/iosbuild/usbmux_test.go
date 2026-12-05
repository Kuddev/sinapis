package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

type simulatedMuxUSB struct {
	input         chan []byte
	done          chan struct{}
	once          sync.Once
	mu            sync.Mutex
	sequence      map[uint16]uint32
	maxPacket     int
	clearReserved bool
}

func newSimulatedMuxUSB() *simulatedMuxUSB {
	return &simulatedMuxUSB{input: make(chan []byte, 128), done: make(chan struct{}), sequence: map[uint16]uint32{}}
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
		u.input <- muxTCP(remote, local, 0, 1, 0x12, nil)
	} else if flags == 0x10 && len(payload) > 0 {
		guestSeq := u.sequence[local]
		u.sequence[local] += uint32(len(payload))
		u.input <- muxTCP(remote, local, guestSeq, seq+uint32(len(payload)), 0x10, payload)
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
	mux, err := NewUSBMux(ctx, usb, 0x81, 2)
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
	mux, err := NewUSBMux(ctx, usb, 0x81, 2)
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
		mux, err := NewUSBMux(ctx, usb, 0x81, 2)
		if mux != nil || !errors.Is(err, failure) || ctx.Err() != nil || usb.finished.Load() != 2 {
			t.Errorf("endpoint %x: mux=%v error=%v context=%v finished=%d", ep, mux, err, ctx.Err(), usb.finished.Load())
		}
		cancel()
	}
}

func TestUSBMuxStreamsMultipleGuestPorts(t *testing.T) {
	usb := newSimulatedMuxUSB()
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2)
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
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2)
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
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2)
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
	mux, err := NewUSBMux(context.Background(), usb, 0x81, 2)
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
