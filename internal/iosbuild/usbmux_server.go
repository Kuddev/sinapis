package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"howett.net/plist"
)

type MuxDevice struct {
	ID        uint32
	ProductID uint16
	Serial    string
	BUID      string
}

// ServeUSBMux exposes the usbmuxd plist protocol on an explicit loopback listener.
// Its one device is the selected virtual guest, verified by the engine owner.
// Native libusbmuxd clients use USBMUXD_SOCKET_ADDRESS=127.0.0.1:PORT. Guest TCP
// bytes then flow through USBMux and VUSB directly, without host USB enumeration.
func ServeUSBMux(ctx context.Context, listener net.Listener, mux *USBMux, device MuxDevice) error {
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !address.IP.IsLoopback() {
		return errors.New("USB mux 服务只能绑定本机回环 TCP 地址")
	}
	if device.ID == 0 || device.Serial == "" || len(device.Serial) > 256 || strings.ContainsAny(device.Serial, "\x00\r\n") {
		return errors.New("虚拟 USB 设备身份无效")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	var wait sync.WaitGroup
	defer wait.Wait()
	slots := make(chan struct{}, 64)
	for {
		connection, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			cancel()
			return err
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			connection.Close()
			return ctx.Err()
		default:
			connection.Close()
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			defer func() { <-slots }()
			defer connection.Close()
			stop := context.AfterFunc(ctx, func() { connection.Close() })
			defer stop()
			_ = serveMuxClient(ctx, connection, mux, device)
		}()
	}
}

func muxDevicePlist(device MuxDevice) map[string]any {
	return map[string]any{"MessageType": "Attached", "DeviceID": uint64(device.ID), "Properties": map[string]any{"DeviceID": uint64(device.ID), "ProductID": uint64(device.ProductID), "SerialNumber": device.Serial, "ConnectionType": "USB", "ConnectionSpeed": uint64(480000000), "LocationID": uint64(device.ID)}}
}

func writeMuxReply(conn net.Conn, tag uint32, value any) error {
	payload, err := plist.Marshal(value, plist.XMLFormat)
	if err != nil {
		return err
	}
	header := make([]byte, 16)
	binary.LittleEndian.PutUint32(header, uint32(16+len(payload)))
	binary.LittleEndian.PutUint32(header[4:], 1)
	binary.LittleEndian.PutUint32(header[8:], 8)
	binary.LittleEndian.PutUint32(header[12:], tag)
	for _, data := range [][]byte{header, payload} {
		for len(data) > 0 {
			n, err := conn.Write(data)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrNoProgress
			}
			data = data[n:]
		}
	}
	return nil
}

func serveMuxClient(ctx context.Context, conn net.Conn, mux *USBMux, device MuxDevice) error {
	for {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		var header [16]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		length := binary.LittleEndian.Uint32(header[:])
		version := binary.LittleEndian.Uint32(header[4:])
		kind := binary.LittleEndian.Uint32(header[8:])
		tag := binary.LittleEndian.Uint32(header[12:])
		if length < 16 || length > 1<<20 || version != 1 || kind != 8 {
			return errors.New("usbmuxd 客户端帧无效")
		}
		body := make([]byte, length-16)
		if _, err := io.ReadFull(conn, body); err != nil {
			return err
		}
		var request struct {
			MessageType string
			DeviceID    uint64
			PortNumber  uint64
		}
		if _, err := plist.Unmarshal(body, &request); err != nil {
			return err
		}
		result := func(code uint64) error {
			return writeMuxReply(conn, tag, map[string]any{"MessageType": "Result", "Number": code})
		}
		switch request.MessageType {
		case "ListDevices":
			if err := writeMuxReply(conn, tag, map[string]any{"DeviceList": []any{muxDevicePlist(device)}}); err != nil {
				return err
			}
		case "Listen":
			if err := result(0); err != nil {
				return err
			}
			if err := writeMuxReply(conn, 0, muxDevicePlist(device)); err != nil {
				return err
			}
			_ = conn.SetDeadline(time.Time{})
			var one [1]byte
			_, err := conn.Read(one[:])
			return err
		case "ReadBUID":
			if device.BUID == "" {
				if err := result(1); err != nil {
					return err
				}
			} else if err := writeMuxReply(conn, tag, map[string]any{"BUID": device.BUID}); err != nil {
				return err
			}
		case "Connect":
			if request.DeviceID != uint64(device.ID) || request.PortNumber == 0 || request.PortNumber > 65535 {
				if err := result(2); err != nil {
					return err
				}
				continue
			}
			port := uint16(request.PortNumber)
			port = port>>8 | port<<8
			dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			guest, err := mux.DialContext(dialCtx, port)
			cancel()
			if err != nil {
				if err := result(3); err != nil {
					return err
				}
				continue
			}
			defer guest.Close()
			if err := result(0); err != nil {
				return err
			}
			_ = conn.SetDeadline(time.Time{})
			return pipeMux(ctx, conn, guest)
		default:
			if err := result(1); err != nil {
				return err
			}
		}
	}
}

func pipeMux(ctx context.Context, a, b net.Conn) error {
	done := make(chan error, 2)
	go func() { _, err := io.CopyBuffer(a, b, make([]byte, 32<<10)); done <- err }()
	go func() { _, err := io.CopyBuffer(b, a, make([]byte, 32<<10)); done <- err }()
	var result error
	remaining := 2
	select {
	case result = <-done:
		remaining--
	case <-ctx.Done():
		result = ctx.Err()
	}
	a.Close()
	b.Close()
	for range remaining {
		<-done
	}
	return result
}
