// Package iosbuild implements native host helpers for preparing an iOS guest.
package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// The wire format is documented by vphone-linux's tools/vusb-usbip.py at
// 5c4e0ec33c0189ee10d484d965848b3b9d37e39f. This client speaks to QEMU's
// vresearch-vusb chardev directly; it does not create an OS USB device.
const (
	maxVUSBFrame         = 0x10000
	maxPayload           = maxVUSBFrame - 6
	msgData         byte = 1
	msgReset        byte = 2
	codeData        byte = 1
	codeStall       byte = 2
	codeNAK         byte = 3
	codeReset       byte = 4
	codeDriverReset byte = 6
)

var (
	ErrUSBStall    = errors.New("虚拟 USB 端点拒绝请求")
	ErrUSBReset    = errors.New("客体 USB 控制器已重启，需要重新连接")
	ErrUSBProtocol = errors.New("虚拟 USB 协议无效")
)

type usbFrame struct {
	code byte
	data []byte
}

type usbEndpoint struct {
	lock      chan struct{}
	queue     chan usbFrame
	remainder []byte
}

// VUSB permits one request per USB endpoint and concurrent traffic on different
// endpoints. Cancellation closes the channel because frames carry no request ID:
// a late response must never be mistaken for the next operation's response.
type VUSB struct {
	conn      net.Conn
	write     sync.Mutex
	endpoints [32]usbEndpoint
	done      chan struct{}
	once      sync.Once
	mu        sync.Mutex
	err       error
}

func NewVUSB(conn net.Conn) *VUSB {
	v := &VUSB{conn: conn, done: make(chan struct{})}
	for i := range v.endpoints {
		v.endpoints[i].lock = make(chan struct{}, 1)
		v.endpoints[i].lock <- struct{}{}
		v.endpoints[i].queue = make(chan usbFrame, 4)
	}
	go v.readLoop()
	return v
}

func (v *VUSB) Close() error { v.fail(net.ErrClosed); return nil }

// Done closes when the selected controller disconnects or changes USB driver.
func (v *VUSB) Done() <-chan struct{} { return v.done }

func (v *VUSB) fail(err error) {
	v.once.Do(func() {
		v.mu.Lock()
		v.err = err
		v.mu.Unlock()
		close(v.done)
		_ = v.conn.Close()
	})
}

func (v *VUSB) failure() error { v.mu.Lock(); defer v.mu.Unlock(); return v.err }

func endpointIndex(ep byte) (int, error) {
	if ep&0x70 != 0 {
		return 0, fmt.Errorf("%w：端点 %02x", ErrUSBProtocol, ep)
	}
	return int(ep&15) + int(ep>>7)*16, nil
}

func (v *VUSB) readLoop() {
	var header [4]byte
	for {
		if _, err := io.ReadFull(v.conn, header[:]); err != nil {
			v.fail(err)
			return
		}
		length := binary.LittleEndian.Uint32(header[:])
		if length == 0 {
			continue
		}
		if length < 2 || length > maxVUSBFrame {
			v.fail(fmt.Errorf("%w：响应长度 %d", ErrUSBProtocol, length))
			return
		}
		frame := make([]byte, length)
		if _, err := io.ReadFull(v.conn, frame); err != nil {
			v.fail(err)
			return
		}
		if frame[0] == codeDriverReset {
			v.fail(ErrUSBReset)
			return
		}
		index, err := endpointIndex(frame[1])
		if err != nil {
			v.fail(err)
			return
		}
		select {
		case v.endpoints[index].queue <- usbFrame{code: frame[0], data: frame[2:]}:
		case <-v.done:
			return
		default:
			v.fail(fmt.Errorf("%w：端点响应队列已满", ErrUSBProtocol))
			return
		}
	}
}

func (v *VUSB) acquire(ctx context.Context, ep byte) (*usbEndpoint, error) {
	index, err := endpointIndex(ep)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	endpoint := &v.endpoints[index]
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-v.done:
		return nil, v.failure()
	case <-endpoint.lock:
	}
	select {
	case <-v.done:
		endpoint.lock <- struct{}{}
		return nil, v.failure()
	default:
	}
	return endpoint, nil
}

func (v *VUSB) send(ctx context.Context, ep, kind byte, payload []byte) error {
	if len(payload) > maxPayload {
		return fmt.Errorf("%w：传输超过 %d 字节", ErrUSBProtocol, maxPayload)
	}
	v.write.Lock()
	defer v.write.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var header [6]byte
	binary.LittleEndian.PutUint32(header[:4], uint32(len(payload)))
	header[4], header[5] = ep, kind
	if deadline, ok := ctx.Deadline(); ok {
		_ = v.conn.SetWriteDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { v.fail(ctx.Err()) })
	defer stop()
	for _, part := range [][]byte{header[:], payload} {
		for len(part) > 0 {
			n, err := v.conn.Write(part)
			if err != nil {
				v.fail(err)
				return err
			}
			if n == 0 {
				v.fail(io.ErrNoProgress)
				return io.ErrNoProgress
			}
			part = part[n:]
		}
	}
	return nil
}

func (v *VUSB) request(ctx context.Context, endpoint *usbEndpoint, ep, kind byte, payload []byte, expected byte) ([]byte, error) {
	if err := v.send(ctx, ep, kind, payload); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			v.fail(ctx.Err())
			return nil, ctx.Err()
		case <-v.done:
			return nil, v.failure()
		case frame := <-endpoint.queue:
			switch frame.code {
			case expected:
				return frame.data, nil
			case codeStall:
				return nil, ErrUSBStall
			case codeNAK:
				timer := time.NewTimer(time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					v.fail(ctx.Err())
					return nil, ctx.Err()
				case <-timer.C:
				}
				if err := v.send(ctx, ep, kind, payload); err != nil {
					return nil, err
				}
			default:
				err := fmt.Errorf("%w：响应码 %d", ErrUSBProtocol, frame.code)
				v.fail(err)
				return nil, err
			}
		}
	}
}

// Reset waits for the controller's reset acknowledgement. A driver reset during
// enumeration returns ErrUSBReset; the owner can reconnect to the same chardev.
func (v *VUSB) Reset(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ep, err := v.acquire(ctx, 0)
	if err != nil {
		return err
	}
	defer func() { ep.lock <- struct{}{} }()
	_, err = v.request(ctx, ep, 0, msgReset, nil, codeReset)
	return err
}

// Control sends an eight-byte USB setup packet and, for an OUT request, its data.
func (v *VUSB) Control(ctx context.Context, setup [8]byte, out []byte) ([]byte, error) {
	length := int(binary.LittleEndian.Uint16(setup[6:]))
	incoming := setup[0]&0x80 != 0
	if incoming && len(out) != 0 || !incoming && len(out) != length || len(out)+8 > maxPayload {
		return nil, fmt.Errorf("%w：SETUP 数据长度不符", ErrUSBProtocol)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ep, err := v.acquire(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer func() { ep.lock <- struct{}{} }()
	payload := make([]byte, 8+len(out))
	copy(payload, setup[:])
	copy(payload[8:], out)
	data, err := v.request(ctx, ep, 0, msgData, payload, codeData)
	if err == nil && incoming && len(data) > length {
		err = fmt.Errorf("%w：控制响应超过请求长度", ErrUSBProtocol)
		v.fail(err)
	}
	return data, err
}

// Bulk reads from an IN endpoint (bit 7 set) or writes one complete OUT transfer.
// RestoreOS mux packets must remain whole and no larger than 32 KiB. The caller
// supplies a deadline for long IN operations; otherwise a 30-second limit applies.
func (v *VUSB) Bulk(ctx context.Context, address byte, out []byte, maximum int) ([]byte, error) {
	incoming := address&0x80 != 0
	if address&15 == 0 || len(out) > 32<<10 || incoming && (len(out) != 0 || maximum <= 0 || maximum > maxPayload) || !incoming && maximum != 0 {
		return nil, fmt.Errorf("%w：bulk 参数无效", ErrUSBProtocol)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	ep, err := v.acquire(ctx, address)
	if err != nil {
		return nil, err
	}
	defer func() { ep.lock <- struct{}{} }()
	data := ep.remainder
	if len(data) == 0 {
		data, err = v.request(ctx, ep, address, msgData, out, codeData)
		if err != nil {
			return nil, err
		}
	}
	if !incoming {
		return nil, nil
	}
	if len(data) > maximum {
		ep.remainder = data[maximum:]
		return data[:maximum], nil
	}
	ep.remainder = nil
	return data, nil
}
