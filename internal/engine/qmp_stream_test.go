package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func streamFixture(t *testing.T, serve func(net.Conn, *json.Decoder)) *qmpStream {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"QMP":{"version":{}}}`)
		decoder := json.NewDecoder(conn)
		var req map[string]any
		if decoder.Decode(&req) != nil {
			return
		}
		json.NewEncoder(conn).Encode(map[string]any{"return": map[string]any{}, "id": req["id"]})
		serve(conn, decoder)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	s, err := openQMPStream(ctx, "tcp://"+l.Addr().String())
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); s.close(); <-done })
	return s
}

func TestQMPDisplayStreamCoalescesWithoutLosingRepliesOrMode(t *testing.T) {
	s := streamFixture(t, func(conn net.Conn, decoder *json.Decoder) {
		var req map[string]any
		if decoder.Decode(&req) != nil {
			return
		}
		writer := bufio.NewWriter(conn)
		fmt.Fprintln(writer, `{"event":"SINAPIS_DISPLAY_MODE","data":{"display":0,"width":1170,"height":2532}}`)
		// More than the short-lived monitor's old lifetime read budget.
		for i := 1; i <= 35000; i++ {
			fmt.Fprintf(writer, "{\"event\":\"SINAPIS_FRAME\",\"data\":{\"display\":0,\"seq\":%d,\"timestamp-ns\":123456789}}\n", i)
		}
		json.NewEncoder(writer).Encode(map[string]any{"return": map[string]any{"status": "running"}, "id": req["id"]})
		writer.Flush()
		decoder.Decode(&req)
	})
	result, err := s.call(context.Background(), "query-status", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result), "running") {
		t.Fatal(string(result))
	}
	v := s.signal(0)
	if v.Mode != 1 || v.Width != 1170 || v.Height != 2532 || v.Sequence != 35000 {
		t.Fatal(v)
	}
	if len(s.wake) != 1 {
		t.Fatal("notifications not coalesced", len(s.wake))
	}
}

func TestQMPDisplayStreamCancellationAllowsLateReply(t *testing.T) {
	got := make(chan struct{})
	s := streamFixture(t, func(conn net.Conn, decoder *json.Decoder) {
		var first, second map[string]any
		if decoder.Decode(&first) != nil {
			return
		}
		close(got)
		if decoder.Decode(&second) != nil {
			return
		}
		encoder := json.NewEncoder(conn)
		encoder.Encode(map[string]any{"return": map[string]any{}, "id": first["id"]})
		encoder.Encode(map[string]any{"return": map[string]any{}, "id": second["id"]})
		decoder.Decode(&second)
	})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := s.call(ctx, "slow", nil); result <- err }()
	<-got
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := s.call(context.Background(), "next", nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) != 0 {
		t.Fatal("cancelled call retained")
	}
}

func TestQMPDisplayStreamRejectsOversizedMessage(t *testing.T) {
	s := streamFixture(t, func(conn net.Conn, decoder *json.Decoder) {
		var req map[string]any
		if decoder.Decode(&req) != nil {
			return
		}
		fmt.Fprintln(conn, strings.Repeat("x", (1<<20)+1))
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.call(ctx, "query-status", nil); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
