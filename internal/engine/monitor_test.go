package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func qmpFixture(t *testing.T, initial string, ignore bool) (string, *[]string, *sync.Mutex) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var commands []string
	var mu sync.Mutex
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		decoder, encoder := json.NewDecoder(conn), json.NewEncoder(conn)
		encoder.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{}, "capabilities": []string{}}})
		state := strings.TrimPrefix(initial, "rx:")
		for {
			var req struct {
				Execute   string            `json:"execute"`
				ID        uint64            `json:"id"`
				Arguments map[string]string `json:"arguments"`
			}
			if decoder.Decode(&req) != nil {
				return
			}
			mu.Lock()
			commands = append(commands, req.Execute)
			mu.Unlock()
			result := any(map[string]any{})
			switch req.Execute {
			case "stop":
				if !ignore {
					state = "paused"
				}
				encoder.Encode(map[string]any{"event": "STOP"})
			case "cont":
				if !ignore {
					state = "running"
				}
				encoder.Encode(map[string]any{"event": "RESUME"})
			case "query-status":
				result = MonitorState{Status: state, Running: state == "running"}
			case "x-query-virtio":
				devices := []map[string]string{{"name": "vhost-vsock", "path": "/machine/vsock"}}
				if state == "ambiguous" {
					devices = append(devices, devices[0])
				}
				result = devices
			case "qom-get":
				want := "can-reset-transport"
				if strings.HasPrefix(initial, "rx:") {
					want = "can-receive-packet"
				}
				if req.Arguments["path"] != "/machine/vsock" || req.Arguments["property"] != want {
					t.Error(req.Arguments)
				}
				if state != "unsupported" {
					result = state != "paused"
				}
			}
			if encoder.Encode(map[string]any{"id": req.ID, "return": result}) != nil {
				return
			}
		}
	}()
	return "tcp://" + listener.Addr().String(), &commands, &mu
}

func TestVSockCanReceiveDistinguishesUnknown(t *testing.T) {
	for _, state := range []string{"running", "paused", "unsupported", "ambiguous"} {
		endpoint, _, _ := qmpFixture(t, "rx:"+state, false)
		ready, known := VSockCanReceive(t.Context(), endpoint)
		if ready != (state == "running") || known != (state == "running" || state == "paused") {
			t.Fatal(state, ready, known)
		}
	}
}

func TestCanResetVSockRequiresExplicitPermission(t *testing.T) {
	for _, state := range []string{"running", "paused", "unsupported", "ambiguous"} {
		endpoint, _, _ := qmpFixture(t, state, false)
		if CanResetVSock(t.Context(), endpoint) != (state == "running") {
			t.Fatal(state)
		}
	}
}

func TestPauseResumeRequireVerifiedState(t *testing.T) {
	for _, tc := range []struct {
		initial string
		resume  bool
		want    string
	}{{"running", false, "paused"}, {"paused", true, "running"}, {"paused", false, "paused"}, {"running", true, "running"}} {
		t.Run(tc.initial+tc.want, func(t *testing.T) {
			endpoint, calls, mu := qmpFixture(t, tc.initial, false)
			var state MonitorState
			var err error
			if tc.resume {
				state, err = Resume(context.Background(), endpoint)
			} else {
				state, err = Pause(context.Background(), endpoint)
			}
			if err != nil || state.Status != tc.want {
				t.Fatalf("state=%+v err=%v", state, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.initial == tc.want && len(*calls) != 2 {
				t.Fatalf("idempotent operation sent %v", *calls)
			}
		})
	}
}

func TestPauseFailureAndCancellation(t *testing.T) {
	endpoint, _, _ := qmpFixture(t, "shutdown", false)
	if _, err := Pause(context.Background(), endpoint); err == nil {
		t.Fatal("paused shutdown guest")
	}
	endpoint, _, _ = qmpFixture(t, "running", true)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Pause(ctx, endpoint); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

// Model the interval after a socket deadline but before the context timer runs.
type pendingMonitorDeadline struct {
	context.Context
	at time.Time
}

func (c pendingMonitorDeadline) Deadline() (time.Time, bool) { return c.at, true }

func TestMonitorSocketDeadlineBeforeContextTimer(t *testing.T) {
	ctx := pendingMonitorDeadline{context.Background(), time.Now().Add(-time.Second)}
	timeout := &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
	if err := monitorError(ctx, timeout); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost deadline: %v", err)
	}
	if err := monitorError(ctx, net.ErrClosed); err != net.ErrClosed {
		t.Fatalf("masked connection failure: %v", err)
	}
	ctx.at = time.Now().Add(time.Hour)
	if err := monitorError(ctx, timeout); err != timeout {
		t.Fatalf("classified an earlier transport timeout as context expiry: %v", err)
	}
}

func TestQMPCommandIDsRoundTrip(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
		_ = enc.Encode(map[string]any{"QMP": map[string]any{}})
		for {
			var request struct {
				Execute string          `json:"execute"`
				ID      json.RawMessage `json:"id"`
			}
			if err := dec.Decode(&request); err != nil {
				return
			}
			result := any(map[string]any{})
			switch request.Execute {
			case "query-status":
				result = map[string]any{"status": "running", "running": true}
			case "system_powerdown", "quit":
				result = map[string]any{"accepted": true}
			}
			if err := enc.Encode(map[string]any{"id": json.RawMessage(request.ID), "return": result}); err != nil {
				return
			}
		}
	}()

	m, err := openMonitor(context.Background(), "tcp://"+listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	state, err := m.state()
	if err != nil || state.Status != "running" {
		t.Fatalf("query-status: %+v %v", state, err)
	}
	if _, err := m.call("system_powerdown"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.call("quit"); err != nil {
		t.Fatal(err)
	}
	m.close()
	select {
	case <-serverDone:
	case <-time.After(time.Second):
		t.Fatal("QMP mock did not finish")
	}
}

func TestRejectRemoteQMP(t *testing.T) {
	for _, value := range []string{"tcp://0.0.0.0:4444", "tcp://192.168.1.1:4444", "tcp://localhost:4444", "tcp://127.0.0.1:0", "tcp://127.0.0.1:4444/path", "tcp://user:pass@127.0.0.1:4444", "tcp://127.0.0.1:4444?x=1"} {
		if _, _, err := monitorAddress(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}
