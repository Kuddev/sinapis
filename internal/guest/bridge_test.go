package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestBridgeReleasesCancelledGuestDials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pending atomic.Int32
		client := NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
			pending.Add(1)
			defer pending.Add(-1)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		defer client.Close()
		bridge := client.BridgeHandler()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "GET", "/v1/health", nil)
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		synctest.Wait()
		if rec.Code != http.StatusBadGateway || pending.Load() != 0 {
			t.Fatalf("cancelled bridge: status %d, outstanding dials %d", rec.Code, pending.Load())
		}
	})
}

func TestBridgePreservesUploadAndRPC(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/files/content" {
			if r.URL.Query().Get("path") != "/var/root/cache/a b.ipa" || !strings.Contains(r.URL.RawQuery, "a%20b.ipa") {
				t.Error("bridge changed encoded path")
			}
			data, _ := io.ReadAll(r.Body)
			if !bytes.Equal(data, []byte("synthetic upload")) {
				t.Error("bridge changed upload")
			}
			io.WriteString(w, `{"result":{"path":"/var/root/cache/a b.ipa","size":16}}`)
			return
		}
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		json.NewEncoder(w).Encode(map[string]any{"id": request["id"], "result": map[string]any{"ok": true}})
	}))
	defer upstream.Close()
	backend, err := New(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	bridge := httptest.NewServer(backend.BridgeHandler())
	defer bridge.Close()
	client, err := New(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Upload(context.Background(), "/var/root/cache/a b.ipa", bytes.NewReader([]byte("synthetic upload")), 16); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RPC(context.Background(), "apps.launch", map[string]string{"bundle_id": "dev.sinapis.example"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, origin string
		status       int
	}{{"/admin", "", 404}, {"/v1/health", "https://example.com", 403}} {
		req, _ := http.NewRequest(http.MethodGet, bridge.URL+tc.path, nil)
		req.Header.Set("Origin", tc.origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Errorf("status %d, want %d", resp.StatusCode, tc.status)
		}
	}
}

func TestBridgeKeepsLogCaptureOpen(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(20 * time.Millisecond):
			io.WriteString(w, `{"id":1,"result":{"entries":[],"count":0,"truncated":false}}`)
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	backend, err := New(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	backend.transport.ResponseHeaderTimeout = time.Millisecond
	bridge := httptest.NewServer(backend.BridgeHandler())
	defer bridge.Close()
	client, err := New(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Logs(context.Background(), LogOptions{Seconds: .1, MaxLines: 1, Level: "all"}); err != nil {
		t.Fatal(err)
	}
	if backend.transport.ResponseHeaderTimeout != time.Millisecond {
		t.Fatal("bridge changed the backend client's timeout")
	}
}

func TestBridgeAllowsControlDuringLogCapture(t *testing.T) {
	capturing := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Method == "logs.syslog" {
			close(capturing)
			<-r.Context().Done()
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": map[string]bool{"ok": true}})
	}))
	defer upstream.Close()
	backend, err := New(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	bridge := httptest.NewServer(backend.BridgeHandler())
	defer bridge.Close()
	client, err := New(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.Logs(ctx, LogOptions{Seconds: 60, MaxLines: 1, Level: "all"})
		done <- err
	}()
	select {
	case <-capturing:
	case <-time.After(time.Second):
		t.Fatal("log capture never reached the guest")
	}
	controlCtx, controlCancel := context.WithTimeout(context.Background(), time.Second)
	defer controlCancel()
	_, controlErr := client.RPC(controlCtx, "apps.launch", map[string]string{"bundle_id": "dev.sinapis.hello"})
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("cancelled log capture succeeded")
		}
	case <-time.After(time.Second):
		t.Error("log capture did not stop after cancellation")
	}
	if controlErr != nil {
		t.Fatalf("control request waited for log capture: %v", controlErr)
	}
}

func TestLaunchTimingThroughGuestBridge(t *testing.T) {
	var count atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(bridgeTimingHeader) != "" {
			t.Error("bridge header forwarded to guest")
		}
		count.Add(1)
		var call struct {
			ID     uint64
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil || call.Method != "apps.launch" {
			t.Error(err, call)
			return
		}
		w.Header().Set(bridgeTimingHeader, "1,2,3")
		time.Sleep(5 * time.Millisecond)
		json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": LaunchResult{PID: 123, FrontmostVerified: true}})
	}))
	defer upstream.Close()
	backend := NewWithDialer(func(ctx context.Context, network, _ string) (net.Conn, error) {
		time.Sleep(5 * time.Millisecond)
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	})
	defer backend.Close()
	bridge := httptest.NewServer(backend.BridgeHandler())
	defer bridge.Close()
	client, err := New(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var sample LaunchTiming
	ctx := WithLaunchTiming(t.Context(), func(v LaunchTiming) { sample = v })
	if _, err := client.Launch(ctx, "dev.test"); err != nil {
		t.Fatal(err)
	}
	b := sample.Bridge
	if b == nil || b.ConnectUS < 4000 || b.WaitUS < 4000 || b.ConnectUS+b.SendUS+b.WaitUS > sample.RPCUS || !sample.Verified {
		t.Fatal("unexpected bridge timing", sample, b)
	}
	t.Logf("RPC %d µs, bridge connect %d, send %d, wait %d µs", sample.RPCUS, b.ConnectUS, b.SendUS, b.WaitUS)
	res, err := http.Post(bridge.URL+"/v1/rpc", "application/json", strings.NewReader(`{"id":2,"method":"apps.launch"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get(bridgeTimingHeader) != "" || count.Load() != 2 {
		t.Fatal(res.StatusCode, res.Header, count.Load())
	}
}

func TestBridgeTimingInvalidMeasurements(t *testing.T) {
	for _, v := range []string{"", "1", "0,-1,0", "3,1,4", "1,4,3", "1,2,3,4", "1,2,600000001", "1,2,untrusted", "0,0,9999999999999999999999999999999999"} {
		if parseBridgeTiming(v) != nil {
			t.Fatal(v)
		}
	}
}

// Capture the exact fixed-length reader that the native vsock connection
// receives from net/http after the daemon proxy has forwarded the request.
type countedUploadConn struct {
	net.Conn
	streamed *atomic.Int64
}

func (c countedUploadConn) ReadFrom(r io.Reader) (int64, error) {
	_, limited := r.(*io.LimitedReader)
	n, err := io.Copy(c.Conn, r)
	if limited {
		c.streamed.Add(n)
	}
	return n, err
}

func TestBridgeAllowsHealthDuringUploads(t *testing.T) {
	const size = 2 << 20
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			io.WriteString(w, `{"ok":true}`)
			return
		}
		if n, err := io.Copy(io.Discard, r.Body); err != nil || n != size || r.ContentLength != size {
			t.Error(n, err, r.ContentLength)
			return
		}
		arrived <- struct{}{}
		select {
		case <-release:
			io.WriteString(w, `{"ok":true}`)
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	var streamed atomic.Int64
	backend := NewWithDialer(func(ctx context.Context, network, _ string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		if err != nil {
			return nil, err
		}
		return countedUploadConn{c, &streamed}, nil
	})
	defer backend.Close()
	bridge := httptest.NewServer(backend.BridgeHandler())
	defer bridge.Close()
	client, err := New(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 2)
	payload := make([]byte, size)
	for _, path := range []string{"/tmp/one.ipa", "/tmp/two.ipa"} {
		go func() { done <- client.Upload(ctx, path, bytes.NewReader(payload), size) }()
	}
	for range 2 {
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	health, cancelHealth := context.WithTimeout(ctx, time.Second)
	_, err = client.Health(health)
	cancelHealth()
	close(release)
	for range 2 {
		if uploadErr := <-done; uploadErr != nil {
			t.Error(uploadErr)
		}
	}
	if streamed.Load() < 2*(size-64<<10) {
		t.Errorf("only %d bytes took the fixed-length path", streamed.Load())
	}
	if err != nil {
		t.Fatal("health blocked behind PUT receipts", err)
	}
}
