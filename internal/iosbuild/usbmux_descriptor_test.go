package iosbuild

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestConfigureMuxUsesGuestDescriptorEndpoints(t *testing.T) {
	usb, peer := pipeClient(t)
	config := []byte{9, 2, 32, 0, 1, 3, 0, 0x80, 50, 9, 4, 2, 0, 2, 255, 254, 2, 0, 7, 5, 4, 2, 0, 2, 0, 7, 5, 0x85, 2, 0, 2, 0}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 5; i++ {
			_, _, payload := readRequest(t, peer)
			request := payload[1]
			value := binary.LittleEndian.Uint16(payload[2:])
			length := int(binary.LittleEndian.Uint16(payload[6:]))
			var data []byte
			switch {
			case request == 6 && value == 0x100:
				data = []byte{18, 1, 0, 2, 0, 0, 0, 64, 0xac, 5, 0xab, 0x12, 0, 1, 1, 2, 3, 1}
			case request == 6 && value == 0x303:
				data = []byte{10, 3, 'T', 0, 'E', 0, 'S', 0, 'T', 0}
			case request == 6 && value == 0x200:
				data = config[:length]
			case request == 9:
				if value != 3 {
					t.Error("wrong USB configuration")
				}
			default:
				t.Errorf("unexpected setup: %x", payload)
			}
			reply(t, peer, codeData, 0, data)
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
	if err != nil {
		t.Fatal(err)
	}
	if identity.Input != 0x85 || identity.Output != 4 || identity.Configuration != 3 || identity.Interface != 2 || identity.Serial != "TEST" || identity.ProductID != 0x12ab {
		t.Fatalf("identity=%+v", identity)
	}
	<-done
}
