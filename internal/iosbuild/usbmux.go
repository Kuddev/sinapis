package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const muxPayload = 32<<10 - 36
const muxWindow = 256 << 10

// BulkUSB is the virtual USB transfer boundary. Its implementation can be VUSB;
// the mux layer contains no host USB or USB/IP dependency.
type BulkUSB interface {
	Bulk(context.Context, byte, []byte, int) ([]byte, error)
	Close() error
}

// USBMux carries guest TCP streams over Apple's USB mux protocol v2. Endpoint
// addresses come from the selected RestoreOS USB configuration descriptor.
type USBMux struct {
	usb              BulkUSB
	input, output    byte
	outputPacketSize uint16
	ctx              context.Context
	cancel           context.CancelFunc
	write            sync.Mutex
	mu               sync.Mutex
	tx, rx           uint16
	next             uint16
	connections      map[uint16]*muxConn
	pending          []byte
	err              error
}

func NewUSBMux(ctx context.Context, usb BulkUSB, input, output byte, outputPacketSize uint16) (*USBMux, error) {
	if input&0x80 == 0 || output&0x80 != 0 || input&15 == 0 || output&15 == 0 {
		return nil, errors.New("USB mux bulk 端点无效")
	}
	if !validBulkPacketSize(outputPacketSize) {
		return nil, errors.New("USB mux bulk 包大小无效")
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &USBMux{usb: usb, input: input, output: output, outputPacketSize: outputPacketSize, ctx: ctx, cancel: cancel, next: 1, connections: make(map[uint16]*muxConn), rx: 0xffff}
	// The version packet uses the eight-byte v1 header before v2 is negotiated.
	version := make([]byte, 20)
	binary.BigEndian.PutUint32(version[4:], 20)
	binary.BigEndian.PutUint32(version[8:], 2)
	handshake, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	// Keep IN pending while OUT completes, as usbmuxd does with asynchronous
	// transfers. A guest may deliver its reply before acknowledging the write.
	sent := make(chan error, 1)
	go func() {
		_, err := usb.Bulk(handshake, output, version, 0)
		if err != nil {
			m.fail(err)
		}
		sent <- err
	}()
	response, readErr := usb.Bulk(handshake, input, nil, maxPayload)
	if readErr != nil {
		m.fail(readErr)
	}
	if err := errors.Join(<-sent, readErr); err != nil {
		return nil, fmt.Errorf("USB mux version exchange: %w", err)
	}
	if len(response) != 20 || binary.BigEndian.Uint32(response) != 0 || binary.BigEndian.Uint32(response[4:]) != 20 || binary.BigEndian.Uint32(response[8:]) != 2 {
		m.Close()
		return nil, errors.New("客体不支持 USB mux v2")
	}
	go m.readLoop()
	if err := m.send(2, []byte{7}); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

func (m *USBMux) Close() error { m.fail(net.ErrClosed); return nil }

// Done closes when this RestoreOS connection ends, including a driver reset.
func (m *USBMux) Done() <-chan struct{} { return m.ctx.Done() }
func (m *USBMux) fail(err error) {
	m.mu.Lock()
	if m.err != nil {
		m.mu.Unlock()
		return
	}
	m.err = err
	connections := make([]*muxConn, 0, len(m.connections))
	for _, c := range m.connections {
		connections = append(connections, c)
	}
	m.mu.Unlock()
	m.cancel()
	_ = m.usb.Close()
	for _, c := range connections {
		c.fail(err)
	}
}
func (m *USBMux) send(protocol uint32, payload []byte) error {
	if len(payload)+16 > 32<<10 {
		return errors.New("USB mux packet 超过 32 KiB")
	}
	m.write.Lock()
	defer m.write.Unlock()
	m.mu.Lock()
	if m.err != nil {
		err := m.err
		m.mu.Unlock()
		return err
	}
	packet := make([]byte, 16+len(payload))
	binary.BigEndian.PutUint32(packet, protocol)
	binary.BigEndian.PutUint32(packet[4:], uint32(len(packet)))
	binary.BigEndian.PutUint32(packet[8:], 0xfeedface)
	binary.BigEndian.PutUint16(packet[12:], m.tx)
	binary.BigEndian.PutUint16(packet[14:], m.rx)
	m.tx++
	m.mu.Unlock()
	copy(packet[16:], payload)
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
	defer cancel()
	_, err := m.usb.Bulk(ctx, m.output, packet, 0)
	if err == nil && len(packet)%int(m.outputPacketSize) == 0 {
		// RestoreOS completes its receive on a short USB packet. Keep the ZLP
		// under the write lock so the next mux packet cannot join this transfer.
		_, err = m.usb.Bulk(ctx, m.output, nil, 0)
	}
	if err != nil {
		m.fail(err)
	}
	return err
}
func (m *USBMux) packet() ([]byte, error) {
	for {
		if len(m.pending) >= 8 {
			n := int(binary.BigEndian.Uint32(m.pending[4:]))
			if n < 16 || n > maxVUSBFrame {
				return nil, errors.New("USB mux 帧长度无效")
			}
			if len(m.pending) >= n {
				packet := m.pending[:n]
				m.pending = m.pending[n:]
				return packet, nil
			}
		}
		// Quiet RestoreOS phases can last minutes. The caller owns the overall restore
		// deadline; closing this mux cancels the outstanding bulk-IN immediately.
		ctx, cancel := context.WithTimeout(m.ctx, 24*time.Hour)
		data, err := m.usb.Bulk(ctx, m.input, nil, maxPayload)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, io.ErrNoProgress
		}
		if len(m.pending)+len(data) > 2*maxVUSBFrame {
			return nil, errors.New("USB mux 接收缓冲超限")
		}
		m.pending = append(m.pending, data...)
	}
}
func (m *USBMux) readLoop() {
	// Keep bulk-IN posted independently of TCP processing. Sending an ACK
	// may wait for bulk-OUT while the guest is completing an IN transfer.
	// Queue overflow closes the transport instead of stopping IN indefinitely.
	packets := make(chan []byte, 32)
	go func() {
		defer close(packets)
		for {
			packet, err := m.packet()
			if err != nil {
				m.fail(err)
				return
			}
			select {
			case packets <- packet:
			case <-m.ctx.Done():
				return
			default:
				m.fail(errors.New("USB mux 输入处理队列已满"))
				return
			}
		}
	}()
	for packet := range packets {
		// The v2 sender fills this reserved word with 0xfeedface. RestoreOS
		// does not echo it reliably; usbmuxd also ignores it on receive.
		m.mu.Lock()
		m.rx = binary.BigEndian.Uint16(packet[14:])
		m.mu.Unlock()
		protocol := binary.BigEndian.Uint32(packet)
		if protocol == 1 {
			continue
		}
		if protocol != 6 || len(packet) < 36 {
			m.fail(errors.New("USB mux 协议类型无效"))
			return
		}
		tcp := packet[16:]
		header := int(tcp[12]>>4) * 4
		if header < 20 || header > len(tcp) {
			m.fail(errors.New("USB mux TCP 头无效"))
			return
		}
		guest, local := binary.BigEndian.Uint16(tcp), binary.BigEndian.Uint16(tcp[2:])
		m.mu.Lock()
		connection := m.connections[local]
		m.mu.Unlock()
		if connection == nil || connection.remote != guest {
			continue
		}
		if err := connection.receive(binary.BigEndian.Uint32(tcp[4:]), binary.BigEndian.Uint32(tcp[8:]), tcp[13], uint32(binary.BigEndian.Uint16(tcp[14:]))<<8, tcp[header:]); err != nil {
			connection.fail(err)
		}
	}
}

func (m *USBMux) DialContext(ctx context.Context, port uint16) (net.Conn, error) {
	if port == 0 {
		return nil, errors.New("客体端口不能为零")
	}
	m.mu.Lock()
	if m.err != nil {
		err := m.err
		m.mu.Unlock()
		return nil, err
	}
	if len(m.connections) >= 64 {
		m.mu.Unlock()
		return nil, errors.New("客体连接数超过 64")
	}
	for m.next == 0 || m.connections[m.next] != nil {
		m.next++
	}
	c := &muxConn{mux: m, local: m.next, remote: port, wake: make(chan struct{}, 1), readWake: make(chan struct{}, 1)}
	m.next++
	m.connections[c.local] = c
	m.mu.Unlock()
	if err := c.sendTCP(2, nil); err != nil {
		c.Close()
		return nil, err
	}
	for {
		c.mu.Lock()
		connected, err := c.connected, c.err
		c.mu.Unlock()
		if err != nil {
			c.Close()
			return nil, err
		}
		if connected {
			return c, nil
		}
		select {
		case <-ctx.Done():
			c.Close()
			return nil, ctx.Err()
		case <-c.wake:
		}
	}
}

type muxConn struct {
	mux                         *USBMux
	local, remote               uint16
	mu                          sync.Mutex
	writer                      sync.Mutex
	sender                      sync.Mutex
	connected                   bool
	readEOF                     bool
	tx, ack, acked, window      uint32
	pending                     [][]byte
	buffered                    int
	wake, readWake              chan struct{}
	readDeadline, writeDeadline time.Time
	err                         error
}

func (c *muxConn) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
	select {
	case c.readWake <- struct{}{}:
	default:
	}
}
func (c *muxConn) fail(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
	c.signal()
}
func (c *muxConn) sendTCP(flags byte, data []byte) error {
	// Keep sequence assignment and wire submission in the same order. Reads
	// publish window updates while a writer can be sending SSH channel data.
	c.sender.Lock()
	defer c.sender.Unlock()
	c.mu.Lock()
	packet := make([]byte, 20+len(data))
	binary.BigEndian.PutUint16(packet, c.local)
	binary.BigEndian.PutUint16(packet[2:], c.remote)
	binary.BigEndian.PutUint32(packet[4:], c.tx)
	binary.BigEndian.PutUint32(packet[8:], c.ack)
	packet[12], packet[13] = 5<<4, flags
	binary.BigEndian.PutUint16(packet[14:], uint16((muxWindow-c.buffered)>>8))
	copy(packet[20:], data)
	c.tx += uint32(len(data))
	c.mu.Unlock()
	return c.mux.send(6, packet)
}
func (c *muxConn) receive(seq, ack uint32, flags byte, window uint32, data []byte) error {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil
	}
	if flags&4 != 0 {
		c.mu.Unlock()
		return errors.New("客体拒绝或重置了 TCP 连接")
	}
	if !c.connected {
		if flags != 0x12 || ack != 1 {
			c.mu.Unlock()
			return errors.New("USB mux TCP 握手无效")
		}
		c.connected = true
		c.tx = 1
		c.acked = ack
		c.ack = seq + 1
		c.window = window
		c.mu.Unlock()
		err := c.sendTCP(0x10, nil)
		c.signal()
		return err
	}
	// Sequence numbers wrap at 4 GiB. The bounded TCP window is smaller than
	// half the sequence space, so signed differences preserve their ordering.
	if flags&^byte(0x19) != 0 || seq != c.ack || int32(ack-c.tx) > 0 || (c.readEOF && (len(data) > 0 || flags&1 != 0)) {
		c.mu.Unlock()
		return errors.New("USB mux TCP 序号或标志无效")
	}
	if int32(ack-c.acked) >= 0 {
		c.acked = ack
	}
	c.window = window
	if len(data) > 0 {
		if c.buffered+len(data) > muxWindow {
			c.mu.Unlock()
			return errors.New("USB mux TCP 接收窗口超限")
		}
		copyData := append([]byte(nil), data...)
		c.pending = append(c.pending, copyData)
		c.buffered += len(data)
		c.ack += uint32(len(data))
	}
	if flags&1 != 0 {
		// FIN can accompany the last SSH bytes. Drain those bytes before EOF;
		// the peer can still receive our final channel/connection response.
		c.ack++
		c.readEOF = true
	}
	c.mu.Unlock()
	c.signal()
	if len(data) > 0 || flags&1 != 0 {
		return c.sendTCP(0x10, nil)
	}
	return nil
}
func waitMux(ch <-chan struct{}, deadline time.Time) error {
	if deadline.IsZero() {
		<-ch
		return nil
	}
	duration := time.Until(deadline)
	if duration <= 0 {
		return os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ch:
		return nil
	case <-timer.C:
		return os.ErrDeadlineExceeded
	}
}
func (c *muxConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		c.mu.Lock()
		if len(c.pending) > 0 {
			n := copy(p, c.pending[0])
			c.pending[0] = c.pending[0][n:]
			if len(c.pending[0]) == 0 {
				c.pending[0] = nil
				c.pending = c.pending[1:]
			}
			c.buffered -= n
			c.mu.Unlock()
			if err := c.sendTCP(0x10, nil); err != nil {
				return n, err
			}
			return n, nil
		}
		err, deadline, eof := c.err, c.readDeadline, c.readEOF
		c.mu.Unlock()
		if err != nil {
			return 0, err
		}
		if eof {
			return 0, io.EOF
		}
		if err := waitMux(c.readWake, deadline); err != nil {
			return 0, err
		}
	}
}
func (c *muxConn) Write(p []byte) (int, error) {
	c.writer.Lock()
	defer c.writer.Unlock()
	written := 0
	for len(p) > 0 {
		c.mu.Lock()
		err, deadline := c.err, c.writeDeadline
		available := int64(c.window) - int64(uint32(c.tx-c.acked))
		c.mu.Unlock()
		if err != nil {
			return written, err
		}
		if available <= 0 {
			if err := waitMux(c.wake, deadline); err != nil {
				return written, err
			}
			continue
		}
		n := min(len(p), muxPayload, int(available))
		if err := c.sendTCP(0x10, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
		// USB already confirms delivery. Wait for TCP acknowledgements only
		// when the advertised window fills: RestoreOS may withhold its ACK
		// until the caller writes the body following a four-byte plist header.
	}
	return written, nil
}
func (c *muxConn) Close() error {
	_ = c.sendTCP(4, nil)
	c.fail(net.ErrClosed)
	c.mux.mu.Lock()
	delete(c.mux.connections, c.local)
	c.mux.mu.Unlock()
	return nil
}
func (c *muxConn) LocalAddr() net.Addr  { return muxAddress(c.local) }
func (c *muxConn) RemoteAddr() net.Addr { return muxAddress(c.remote) }
func (c *muxConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline, c.writeDeadline = t, t
	c.mu.Unlock()
	c.signal()
	return nil
}
func (c *muxConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	c.signal()
	return nil
}
func (c *muxConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	c.signal()
	return nil
}

type muxAddress uint16

func (muxAddress) Network() string  { return "usbmux" }
func (a muxAddress) String() string { return fmt.Sprintf("guest:%d", a) }
