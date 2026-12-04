package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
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
		state := initial
		for {
			var req struct {
				Execute string `json:"execute"`
				ID      uint64 `json:"id"`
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
			}
			if encoder.Encode(map[string]any{"id": req.ID, "return": result}) != nil {
				return
			}
		}
	}()
	return "tcp://" + listener.Addr().String(), &commands, &mu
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

func TestRejectRemoteQMP(t *testing.T) {
	for _, value := range []string{"tcp://0.0.0.0:4444", "tcp://192.168.1.1:4444", "tcp://localhost:4444", "tcp://127.0.0.1:0", "tcp://127.0.0.1:4444/path", "tcp://user:pass@127.0.0.1:4444", "tcp://127.0.0.1:4444?x=1"} {
		if _, _, err := monitorAddress(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}
