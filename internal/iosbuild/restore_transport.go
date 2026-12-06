package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
)

// RestoreTransport owns one QEMU VUSB channel. Recovery clients lease it for
// their complete connection; RestoreOS probing only runs between those leases.
// The proxy preserves the existing C helper protocol on its VUSB listener.
type RestoreTransport struct {
	VUSB, USBMux  string
	ctx           context.Context
	cancel        context.CancelFunc
	raw, mux      net.Listener
	server        USBMuxServer
	dial          func(context.Context) (net.Conn, error)
	gate          chan struct{}
	usb           *VUSB // guarded by gate
	recoveryReset bool  // guarded by gate; retained until the next recovery lease
	wg            sync.WaitGroup
	once          sync.Once
	muxActive     atomic.Bool
}

func NewRestoreTransport(ctx context.Context, engineEndpoint string) (*RestoreTransport, error) {
	if !localRestoreEndpoint(engineEndpoint) {
		return nil, errors.New("restore engine endpoint must be loopback")
	}
	return newRestoreTransport(ctx, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", engineEndpoint)
	})
}

func newRestoreTransport(ctx context.Context, dial func(context.Context) (net.Conn, error)) (*RestoreTransport, error) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	mux, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		raw.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	t := &RestoreTransport{ctx: ctx, cancel: cancel, raw: raw, mux: mux, dial: dial, gate: make(chan struct{}, 1), VUSB: raw.Addr().String(), USBMux: mux.Addr().String()}
	t.gate <- struct{}{}
	t.wg.Add(3)
	go func() { defer t.wg.Done(); _ = t.server.Serve(ctx, mux) }()
	go func() { defer t.wg.Done(); t.acceptRecovery() }()
	go func() { defer t.wg.Done(); t.probeRestoreOS() }()
	return t, nil
}

func (t *RestoreTransport) Close() {
	t.once.Do(func() {
		t.cancel()
		t.raw.Close()
		t.mux.Close()
		t.wg.Wait()
		t.server.Detach()
		<-t.gate
		if t.usb != nil {
			t.usb.Close()
		}
		t.gate <- struct{}{}
	})
}

// WaitRecovery waits for the selected boot ROM to expose its recovery identity.
// QMP readiness precedes USB readiness; starting the restore helper earlier can
// exhaust its initial device-discovery timeout while AVPBooter is still booting.
func (t *RestoreTransport) WaitRecovery(ctx context.Context, ecid uint64) error {
	if ecid == 0 {
		return errors.New("recovery requires an explicit ECID")
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.ctx.Done():
			return t.ctx.Err()
		case <-t.gate:
		}
		actual, err := t.recoveryIdentity(ctx)
		t.gate <- struct{}{}
		if err == nil && actual != 0 {
			if actual != ecid {
				return fmt.Errorf("recovery ECID mismatch: got %x, expected %x", actual, ecid)
			}
			return nil
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-t.ctx.Done():
			timer.Stop()
			return t.ctx.Err()
		case <-timer.C:
		}
	}
}

// DialGuest opens a port only on the attached device from this VM's VUSB
// channel. A known serial ECID must match; the stock ramdisk's generic serial
// remains bound by the owned engine channel and the pinned SSH host key.
func (t *RestoreTransport) DialGuest(ctx context.Context, ecid uint64, port uint16) (net.Conn, error) {
	if ecid == 0 || port == 0 {
		return nil, errors.New("guest port requires ECID and port")
	}
	updates, unsubscribe := t.server.subscribe()
	defer unsubscribe()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-t.ctx.Done():
			return nil, t.ctx.Err()
		case attachment, ok := <-updates:
			if !ok {
				return nil, errors.New("guest USB mode changed too quickly")
			}
			if attachment.mux == nil {
				continue
			}
			serial := strings.ToLower(strings.TrimSpace(attachment.device.Serial))
			if len(serial) == 25 && serial[8] == '-' {
				serial = serial[9:]
			} else if len(serial) == 24 {
				serial = serial[8:]
			}
			if strings.HasPrefix(serial, "0x") {
				serial = serial[2:]
			}
			if len(serial) == 16 {
				if actual, err := strconv.ParseUint(serial, 16, 64); err == nil && actual != ecid {
					return nil, errors.New("ramdisk USB identity does not match the selected ECID")
				}
			}
			return attachment.mux.DialContext(ctx, port)
		}
	}
}

func (t *RestoreTransport) recoveryIdentity(ctx context.Context) (uint64, error) {
	usb, err := t.connection()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	device, err := usb.Control(ctx, usbSetup(0x80, 6, 0x100, 0, 18), nil)
	if err != nil {
		return 0, err
	}
	if len(device) != 18 || device[0] != 18 || device[1] != 1 || binary.LittleEndian.Uint16(device[8:]) != 0x5ac || !recoveryProduct(binary.LittleEndian.Uint16(device[10:])) || device[16] == 0 {
		return 0, errors.New("boot ROM has not exposed a recovery device")
	}
	serial, err := usb.Control(ctx, usbSetup(0x80, 6, 0x300|uint16(device[16]), 0x409, 254), nil)
	if err != nil {
		return 0, err
	}
	if len(serial) < 2 || serial[1] != 3 || int(serial[0]) != len(serial) || len(serial)%2 != 0 {
		return 0, ErrUSBProtocol
	}
	units := make([]uint16, (len(serial)-2)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(serial[2+i*2:])
	}
	for _, field := range strings.Fields(string(utf16.Decode(units))) {
		if value, ok := strings.CutPrefix(field, "ECID:"); ok {
			return strconv.ParseUint(value, 16, 64)
		}
	}
	return 0, errors.New("recovery device has no ECID")
}

func (t *RestoreTransport) connection() (*VUSB, error) {
	if t.usb != nil {
		select {
		case <-t.usb.Done():
			if errors.Is(t.usb.failure(), ErrUSBReset) {
				t.recoveryReset = true
			}
			t.usb = nil
		default:
			return t.usb, nil
		}
	}
	conn, err := t.dial(t.ctx)
	if err != nil {
		return nil, err
	}
	t.usb = NewVUSB(conn)
	return t.usb, nil
}

func (t *RestoreTransport) acceptRecovery() {
	stop := context.AfterFunc(t.ctx, func() { t.raw.Close() })
	defer stop()
	for {
		conn, err := t.raw.Accept()
		if err != nil {
			return
		}
		// A brief descriptor probe must not look like device removal to the C
		// event worker. Wait for that probe, but reject the raw endpoint once
		// RestoreOS owns it for the duration of the restore.
		if t.muxActive.Load() {
			conn.Close()
			continue
		}
		wait := time.NewTimer(3 * time.Second)
		select {
		case <-t.gate:
			wait.Stop()
		case <-wait.C:
			conn.Close()
			continue
		case <-t.ctx.Done():
			wait.Stop()
			conn.Close()
			return
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			defer func() { t.gate <- struct{}{} }()
			defer conn.Close()
			stop := context.AfterFunc(t.ctx, func() { conn.Close() })
			defer stop()
			usb, err := t.connection()
			if err == nil {
				finished := make(chan struct{})
				defer close(finished)
				go func() {
					select {
					case <-usb.Done():
						conn.Close()
					case <-finished:
					}
				}()
				_ = t.serveRecovery(conn, usb)
			}
		}()
	}
}

func (t *RestoreTransport) serveRecovery(conn net.Conn, usb *VUSB) error {
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		var header [6]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(header[:])
		ep, kind := header[4], header[5]
		if n > maxPayload {
			return ErrUSBProtocol
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return err
		}
		if t.recoveryReset {
			// Drain this request before replying: closing with unread bytes
			// can turn the reset notification into a TCP RST on Windows.
			// A disconnected client must leave removal for the next probe.
			if err := writeRecoveryReply(conn, codeDriverReset, 0, nil); err != nil {
				return err
			}
			t.recoveryReset = false
			return ErrUSBReset
		}
		// Bound every operation independently; a missing reply invalidates VUSB
		// so it cannot be consumed by a subsequent recovery client.
		ctx, cancel := context.WithTimeout(t.ctx, 30*time.Second)
		var data []byte
		var err error
		code := byte(codeData)
		switch {
		case ep == 0 && kind == msgReset && n == 0:
			err = usb.Reset(ctx)
			code = codeReset
		case ep == 0 && kind == msgData && n >= 8:
			var setup [8]byte
			copy(setup[:], payload)
			data, err = usb.Control(ctx, setup, payload[8:])
		case ep&15 != 0 && kind == msgData:
			maximum := 0
			if ep&0x80 != 0 {
				maximum = maxPayload
			}
			data, err = usb.Bulk(ctx, ep, payload, maximum)
		default:
			err = ErrUSBProtocol
		}
		cancel()
		if errors.Is(err, ErrUSBStall) {
			code, data = codeStall, nil
		} else if errors.Is(err, ErrUSBReset) {
			_ = writeRecoveryReply(conn, codeDriverReset, 0, nil)
			return err
		} else if err != nil {
			return err
		}
		if err := writeRecoveryReply(conn, code, ep, data); err != nil {
			return err
		}
	}
}

func writeRecoveryReply(conn net.Conn, code, ep byte, data []byte) error {
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	var header [6]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(data)+2))
	header[4], header[5] = code, ep
	for _, part := range [][]byte{header[:], data} {
		for len(part) > 0 {
			n, err := conn.Write(part)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrNoProgress
			}
			part = part[n:]
		}
	}
	return nil
}

func recoveryProduct(id uint16) bool {
	return id == 0x1227 || id == 0xf014 || id >= 0x1280 && id <= 0x1283
}

func (t *RestoreTransport) probeRestoreOS() {
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-timer.C:
		}
		select {
		case <-t.gate:
		default:
			continue
		}
		t.tryRestoreOS()
		t.gate <- struct{}{}
	}
}

func (t *RestoreTransport) tryRestoreOS() {
	usb, err := t.connection()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(t.ctx, 2*time.Second)
	defer cancel()
	device, err := usb.Control(ctx, usbSetup(0x80, 6, 0x100, 0, 18), nil)
	if err != nil || len(device) != 18 || device[0] != 18 || device[1] != 1 || binary.LittleEndian.Uint16(device[8:]) != 0x5ac || recoveryProduct(binary.LittleEndian.Uint16(device[10:])) {
		return
	}
	identity, err := ConfigureMux(ctx, usb)
	if err != nil {
		return
	}
	mux, err := NewUSBMux(t.ctx, usb, identity.Input, identity.Output, identity.OutputPacketSize)
	if err != nil {
		return
	}
	defer mux.Close()
	if err := t.server.Attach(mux, identity); err != nil {
		return
	}
	t.muxActive.Store(true)
	defer t.muxActive.Store(false)
	defer t.server.Detach()
	select {
	case <-t.ctx.Done():
	case <-mux.Done():
	}
}
