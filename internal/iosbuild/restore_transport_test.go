package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

func readMuxEvent(t *testing.T, conn net.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var header [16]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		t.Fatal(err)
	}
	n := binary.LittleEndian.Uint32(header[:])
	if n < 16 || n > 1<<20 {
		t.Fatal("invalid event length")
	}
	body := make([]byte, n-16)
	if _, err := io.ReadFull(conn, body); err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if _, err := plist.Unmarshal(body, &event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestUSBMuxServerPublishesModesAndRejectsStaleDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &USBMuxServer{}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, l) }()
	defer func() { cancel(); <-done }()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if response := muxClientRequest(t, conn, 1, map[string]any{"MessageType": "ListDevices"}); len(response["DeviceList"].([]any)) != 0 {
		t.Fatal("unattached VM was advertised", response)
	}
	if response := muxClientRequest(t, conn, 2, map[string]any{"MessageType": "Listen"}); response["Number"] != uint64(0) {
		t.Fatal(response)
	}
	attach := func() {
		mux, err := NewUSBMux(ctx, newSimulatedMuxUSB(), 0x81, 2, 512)
		if err != nil {
			t.Fatal(err)
		}
		if err := server.Attach(mux, MuxUSBIdentity{Serial: "selected-guest", ProductID: 0x12ab}); err != nil {
			t.Fatal(err)
		}
	}
	attach()
	first := readMuxEvent(t, conn)
	if first["MessageType"] != "Attached" {
		t.Fatal(first)
	}
	server.Detach()
	if event := readMuxEvent(t, conn); event["MessageType"] != "Detached" || event["DeviceID"] != first["DeviceID"] {
		t.Fatal(event)
	}
	attach()
	second := readMuxEvent(t, conn)
	if second["MessageType"] != "Attached" || second["DeviceID"] == first["DeviceID"] {
		t.Fatal(second)
	}
	other, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	response := muxClientRequest(t, other, 3, map[string]any{"MessageType": "Connect", "DeviceID": first["DeviceID"], "PortNumber": uint64(22 << 8)})
	if response["Number"] != uint64(2) {
		t.Fatal("stale connection reached later boot stage", response)
	}
	server.Detach()
}

type restoreUSBFixture struct {
	serial  string
	mode    atomic.Uint32
	dials   atomic.Int32
	mu      sync.Mutex
	peer    net.Conn
	writes  sync.Mutex
	request atomic.Int32
}

func (f *restoreUSBFixture) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.peer != nil {
		f.writes.Lock()
		_ = writeRecoveryReply(f.peer, codeDriverReset, 0, nil)
		f.writes.Unlock()
	}
}

func (f *restoreUSBFixture) dial(ctx context.Context) (net.Conn, error) {
	client, peer := net.Pipe()
	f.dials.Add(1)
	f.mu.Lock()
	f.peer = peer
	f.mu.Unlock()
	go f.serve(ctx, peer)
	return client, nil
}

func (f *restoreUSBFixture) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	usb := newSimulatedMuxUSB()
	defer usb.Close()
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		var header [6]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			usb.Close()
			return
		}
		n := binary.LittleEndian.Uint32(header[:])
		if n > maxPayload {
			return
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return
		}
		ep, kind := header[4], header[5]
		f.request.Add(1)
		workers.Add(1)
		go func() {
			defer workers.Done()
			var data []byte
			code := byte(codeData)
			if kind == msgReset {
				code = codeReset
			} else if ep != 0 {
				var err error
				data, err = usb.Bulk(ctx, ep, payload, maxPayload)
				if err != nil {
					return
				}
			} else if len(payload) >= 8 {
				value := binary.LittleEndian.Uint16(payload[2:])
				switch {
				case payload[1] == 6 && value == 0x100:
					pid := uint16(0x1227)
					if f.mode.Load() == 1 {
						pid = 0x12ab
					}
					data = []byte{18, 1, 0, 2, 0, 0, 0, 64, 0xac, 5, byte(pid), byte(pid >> 8), 0, 1, 1, 2, 3, 1}
				case payload[1] == 6 && value == 0x303:
					serial := f.serial
					if serial == "" {
						serial = "TEST"
					}
					data = []byte{byte(2 + len(serial)*2), 3}
					for _, c := range []byte(serial) {
						data = append(data, c, 0)
					}
				case payload[1] == 6 && value == 0x200:
					config := []byte{9, 2, 32, 0, 1, 3, 0, 0x80, 50, 9, 4, 2, 0, 2, 255, 254, 2, 0, 7, 5, 2, 2, 0, 2, 0, 7, 5, 0x81, 2, 0, 2, 0}
					data = config[:int(binary.LittleEndian.Uint16(payload[6:]))]
				case payload[1] == 8:
					data = []byte{0}
				case payload[1] == 9 || payload[1] == 11:
				default:
					code = codeStall
				}
			}
			f.writes.Lock()
			defer f.writes.Unlock()
			_ = writeRecoveryReply(conn, code, ep, data)
		}()
	}
}

func TestRestoreWaitRequiresSelectedRecoveryECID(t *testing.T) {
	for _, serial := range []string{"CPID:6020 ECID:1234", "CPID:6020 ECID:5678", "no-ecid"} {
		t.Run(serial, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			fixture := &restoreUSBFixture{serial: serial}
			transport, err := newRestoreTransport(ctx, fixture.dial)
			if err != nil {
				t.Fatal(err)
			}
			defer transport.Close()
			err = transport.WaitRecovery(ctx, 0x1234)
			switch serial {
			case "CPID:6020 ECID:1234":
				if err != nil {
					t.Fatal(err)
				}
			case "CPID:6020 ECID:5678":
				if err == nil || !strings.Contains(err.Error(), "mismatch") {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRestoreTransportArbitratesRecoveryAndRestoreOS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	serial := "0000FE01-0000000000001234"
	fixture := &restoreUSBFixture{serial: serial + strings.Repeat("\x00", 15)}
	transport, err := newRestoreTransport(ctx, fixture.dial)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	raw, err := net.Dial("tcp", transport.VUSB)
	if err != nil {
		t.Fatal(err)
	}
	client := NewVUSB(raw)
	defer client.Close()
	if _, err := client.Control(ctx, usbSetup(0x80, 6, 0x100, 0, 18), nil); err != nil {
		t.Fatal(err)
	}
	requests := fixture.request.Load()
	time.Sleep(600 * time.Millisecond)
	if fixture.request.Load() != requests {
		t.Fatal("mode probe ran while libirecovery held its lease")
	}
	muxClient, err := net.Dial("tcp", transport.USBMux)
	if err != nil {
		t.Fatal(err)
	}
	defer muxClient.Close()
	if response := muxClientRequest(t, muxClient, 1, map[string]any{"MessageType": "Listen"}); response["Number"] != uint64(0) {
		t.Fatal(response)
	}
	fixture.mode.Store(1)
	fixture.reset()
	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("driver reset did not release recovery client")
	}
	attached := readMuxEvent(t, muxClient)
	if attached["MessageType"] != "Attached" {
		t.Fatal(attached)
	}
	if properties := attached["Properties"].(map[string]any); properties["SerialNumber"] != serial {
		t.Fatal("RestoreOS serial padding was advertised", properties)
	}
	stream, err := net.Dial("tcp", transport.USBMux)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if response := muxClientRequest(t, stream, 2, map[string]any{"MessageType": "Connect", "DeviceID": attached["DeviceID"], "PortNumber": uint64(22 << 8)}); response["Number"] != uint64(0) {
		t.Fatal(response)
	}
	_ = stream.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := stream.Write([]byte("guest restore bytes")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len("guest restore bytes"))
	if _, err := io.ReadFull(stream, reply); err != nil || string(reply) != "guest restore bytes" {
		t.Fatal(string(reply), err)
	}
	direct, err := transport.DialGuest(ctx, 0x1234, 22)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = direct.Write([]byte("SSH bytes")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 9)
	if _, err = io.ReadFull(direct, got); err != nil || string(got) != "SSH bytes" {
		t.Fatal(string(got), err)
	}
	direct.Close()
	fixture.mode.Store(0)
	fixture.reset()
	if detached := readMuxEvent(t, muxClient); detached["MessageType"] != "Detached" {
		t.Fatal(detached)
	}
	cancel()
	done := make(chan struct{})
	go func() { transport.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel left a transport lease or listener alive")
	}
}

func TestRestoreTransportReportsResetBetweenSameModeLeases(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	fixture := &restoreUSBFixture{}
	transport, err := newRestoreTransport(ctx, fixture.dial)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	open := func() *VUSB {
		conn, err := net.Dial("tcp", transport.VUSB)
		if err != nil {
			t.Fatal(err)
		}
		return NewVUSB(conn)
	}
	first := open()
	defer first.Close()
	setup := usbSetup(0x80, 6, 0x100, 0, 18)
	if _, err := first.Control(ctx, setup, nil); err != nil {
		t.Fatal(err)
	}
	// The transfer owner can close before the event subscriber polls again.
	// iBSS and iBEC keep the same product ID, so descriptors alone lose this
	// controller reset and leave the restore worker waiting for removal.
	fixture.reset()
	select {
	case <-first.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := open()
	_, err = second.Control(ctx, setup, nil)
	second.Close()
	if !errors.Is(err, ErrUSBReset) {
		t.Fatalf("next recovery lease did not observe reset: %v", err)
	}
	third := open()
	defer third.Close()
	if _, err := third.Control(ctx, setup, nil); err != nil {
		t.Fatalf("reset was not consumed before reconnect: %v", err)
	}
}

func TestRestoreTransportDeliversPendingResetAfterReadingRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	fixture := &restoreUSBFixture{}
	upstream, err := fixture.dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	usb := NewVUSB(upstream)
	defer usb.Close()
	transport := &RestoreTransport{ctx: ctx, recoveryReset: true}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- transport.serveRecovery(server, usb) }()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	setup := usbSetup(0x80, 6, 0x100, 0, 18)
	var header [6]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(setup)))
	header[5] = msgData
	// Native clients send the header and setup separately. Read the entire
	// request before closing, so Windows cannot discard the reply with a RST.
	for _, part := range [][]byte{header[:], setup[:]} {
		if _, err := client.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.ReadFull(client, header[:]); err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(header[:]) != 2 || header[4] != codeDriverReset {
		t.Fatalf("pending reset was not returned: %x", header)
	}
	if err := <-done; !errors.Is(err, ErrUSBReset) {
		t.Fatal(err)
	}
	if transport.recoveryReset || fixture.request.Load() != 0 {
		t.Fatal("reset was retained or stale request reached the next USB controller")
	}
}

func TestRestoreTransportKeepsPendingResetWhenClientDisconnects(t *testing.T) {
	transport := &RestoreTransport{ctx: context.Background(), recoveryReset: true}
	client, server := net.Pipe()
	defer server.Close()
	client.Close()
	if err := transport.serveRecovery(server, nil); err == nil || !transport.recoveryReset {
		t.Fatal("disconnected client consumed the pending reset", err)
	}
}
