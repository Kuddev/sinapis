package daemon

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestMacOSLifecycleNegotiation(t *testing.T) {
	for _, tc := range []struct {
		os, method, reply string
		ok                bool
	}{
		{"macos", "health", "ok", true},
		{"macos", "health", "booting", false},
		{"macos", "system.shutdown", "", true},
		{"ios", "health", "ok", false},
		{"macos", "apps.install", "ok", false},
	} {
		t.Run(tc.os+"-"+tc.method+"-"+tc.reply, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			spec := vm.Spec{System: "macos", Engine: "sinapis-ios", Endpoint: "vsock://3:1339"}
			s := &nativeChannels{}
			bound, err := guestProbes[spec.NativeGuestID()](s, &spec)
			if err != nil || spec.Endpoint != "" || s.http != nil || s.client != nil {
				t.Fatal(spec, err)
			}
			probe := bound.(agentProbe)
			host, remote := net.Pipe()
			defer remote.Close()
			probe.dial = func(_ context.Context, port uint32) (net.Conn, error) {
				if port != 6201 {
					t.Fatal("unexpected port", port)
				}
				return host, nil
			}
			done := make(chan error, 1)
			go func() {
				defer remote.Close()
				h := &pb.Handshake{AgentVersion: "1.0", Os: tc.os, Capabilities: []string{tc.method}}
				if err := agentproto.Write(remote, &pb.Envelope{Message: &pb.Envelope_Handshake{Handshake: h}}); err != nil {
					done <- err
					return
				}
				call, err := agentproto.Read(remote)
				if tc.os != "macos" || tc.method == "apps.install" {
					if err == nil {
						done <- errors.New("RPC before OS or capability check")
						return
					}
					done <- nil
					return
				}
				if err != nil || call.GetRequest().GetMethod() != tc.method {
					done <- errors.New("missing expected RPC")
					return
				}
				done <- agentproto.Write(remote, &pb.Envelope{Message: &pb.Envelope_Response{Response: &pb.Response{Id: call.GetRequest().Id, Payload: []byte(tc.reply)}}})
			}()
			if tc.method == "system.shutdown" {
				err = probe.Shutdown(ctx)
			} else {
				err = probe.Health(ctx)
			}
			if (err == nil) != tc.ok {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
