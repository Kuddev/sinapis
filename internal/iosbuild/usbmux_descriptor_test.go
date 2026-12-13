package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"
)

func TestConfigureMuxUsesGuestDescriptorEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name       string
		current    []byte
		stall      bool
		wantSet    bool
		wantError  bool
		packetSize uint16
		badPacket  bool
	}{
		{name: "unconfigured", current: []byte{0}, wantSet: true},
		{name: "already configured", current: []byte{3}},
		{name: "different configuration", current: []byte{1}, wantSet: true},
		{name: "truncated configuration", wantError: true},
		{name: "configuration query rejected", stall: true, wantError: true},
		{name: "full speed", current: []byte{3}, packetSize: 64},
		{name: "super speed", current: []byte{3}, packetSize: 1024},
		{name: "zero packet size", badPacket: true, wantError: true},
		{name: "invalid packet size", packetSize: 513, badPacket: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usb, peer := pipeClient(t)
			config := []byte{9, 2, 32, 0, 1, 3, 0, 0x80, 50, 9, 4, 2, 0, 2, 255, 254, 2, 0, 7, 5, 4, 2, 0, 2, 0, 7, 5, 0x85, 2, 0, 2, 0}
			packetSize := tc.packetSize
			if packetSize == 0 && !tc.badPacket {
				packetSize = 512
			}
			binary.LittleEndian.PutUint16(config[22:], packetSize)
			done := make(chan struct{})
			go func() {
				defer close(done)
				requests := 5
				if tc.badPacket {
					requests--
				}
				if tc.wantSet {
					requests++
				}
				for i := 0; i < requests; i++ {
					_, _, payload := readRequest(t, peer)
					request := payload[1]
					value := binary.LittleEndian.Uint16(payload[2:])
					length := int(binary.LittleEndian.Uint16(payload[6:]))
					var data []byte
					code := byte(codeData)
					switch {
					case request == 6 && value == 0x100:
						data = []byte{18, 1, 0, 2, 0, 0, 0, 64, 0xac, 5, 0xab, 0x12, 0, 1, 1, 2, 3, 1}
					case request == 6 && value == 0x303:
						data = []byte{10, 3, 'T', 0, 'E', 0, 'S', 0, 'T', 0}
					case request == 6 && value == 0x200:
						data = config[:length]
					case request == 9:
						if !tc.wantSet || value != 3 {
							t.Error("wrong USB configuration")
						}
					case request == 8:
						if payload[0] != 0x80 || length != 1 {
							t.Errorf("invalid GET_CONFIGURATION: %x", payload)
						}
						data = tc.current
						if tc.stall {
							code = codeStall
						}
					default:
						t.Errorf("unexpected setup: %x", payload)
					}
					reply(t, peer, code, 0, data)
				}
				// SET_CONFIGURATION already selects alternate 0. RestoreOS panics on
				// SET_INTERFACE for that default alternate, so no further request is valid.
				_ = peer.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
				var extra [6]byte
				if _, err := peer.Read(extra[:]); err == nil {
					t.Error("unexpected USB request after default configuration")
					peer.Close()
				} else if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
					t.Error(err)
				}
			}()
			identity, err := ConfigureMux(context.Background(), usb)
			if tc.wantError {
				if err == nil || tc.stall && !errors.Is(err, ErrUSBStall) {
					t.Errorf("configuration query error=%v", err)
				}
				<-done
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if identity.Input != 0x85 || identity.Output != 4 || identity.OutputPacketSize != packetSize || identity.Configuration != 3 || identity.Interface != 2 || identity.Serial != "TEST" || identity.ProductID != 0x12ab {
				t.Fatalf("identity=%+v", identity)
			}
			<-done
		})
	}
}
