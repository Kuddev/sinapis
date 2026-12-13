package guest

import (
	"context"
	"encoding/json"
	"errors"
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

func TestCancelledDialDoesNotBlockNextGuestRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int32
		second := errors.New("second dial reached the guest")
		client := NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
			if attempts.Add(1) > 1 {
				return nil, second
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		defer client.Close()
		probe := func() error {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := client.Health(ctx)
			return err
		}
		if err := probe(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if err := probe(); !errors.Is(err, second) {
			t.Fatalf("second request blocked behind an abandoned dial (%d attempts): %v", attempts.Load(), err)
		}
	})
}

func TestNativeGuestDialHasIndependentTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		defer client.Close()
		start := time.Now()
		_, err := client.Health(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 10*time.Second {
			t.Fatalf("unresponsive guest dial took %s: %v", time.Since(start), err)
		}
	})
}

func TestRejectUnsafeEndpoints(t *testing.T) {
	for _, endpoint := range []string{"http://example.com:1339", "http://192.168.1.1:1339", "https://127.0.0.1:1339", "http://user:pass@127.0.0.1:1339", "http://127.0.0.1:1339/base", "http://127.0.0.1:1339?x=1", "http://127.0.0.1:0", "http://127.0.0.1", "vsock://2:1339", "vsock://3:0", "vsock://3:4294967295"} {
		t.Run(endpoint, func(t *testing.T) {
			c, err := New(endpoint)
			if err == nil {
				c.Close()
				t.Fatal("accepted invalid endpoint")
			}
		})
	}
}

func TestRPCValidation(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		status      int
		wantError   bool
	}{
		{"valid", `{"id":1,"result":{"ok":true}}`, 200, false},
		{"null result", `{"id":1,"result":null}`, 200, false},
		{"error", `{"id":1,"error":{"message":"install failed"}}`, 200, true},
		{"missing result", `{"id":1}`, 200, true},
		{"wrong id", `{"id":99,"result":{}}`, 200, true},
		{"invalid json", `garbage`, 200, true},
		{"http error", `{"error":"fail"}`, 500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/rpc" {
					t.Errorf("bad request: %s %s", r.Method, r.URL)
				}
				var request map[string]any
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request["method"] != "apps.launch" {
					t.Errorf("bad method: %v", request)
				}
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.reply))
			}))
			defer srv.Close()
			c, err := New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_, err = c.RPC(context.Background(), "apps.launch", map[string]string{"bundle_id": "dev.sinapis.example"})
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = c.Health(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost context cancellation: %v", err)
	}
}

func TestAppRPCWaitsForResultWithinCallerDeadline(t *testing.T) {
	for _, method := range []string{
		"apps.install", "apps.launch", "setup.status", "setup.skip", "screen.unlock", "apps.foreground", "device.info",
		"screen.screenshot", "apps.list", "apps.terminate", "logs.syslog", "logs.crashes", "logs.crash",
	} {
		t.Run(method, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct{ ID uint64 }
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				select {
				case <-time.After(30 * time.Millisecond):
					json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": map[string]bool{"ok": true}})
				case <-r.Context().Done():
				}
			}))
			defer srv.Close()
			client, err := New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			client.transport.ResponseHeaderTimeout = time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for range 2 {
				if _, err := client.RPC(ctx, method, map[string]string{}); err != nil {
					t.Fatal(err)
				}
			}
			if client.transport.ResponseHeaderTimeout != time.Millisecond {
				t.Fatal("long operation changed unrelated request timeouts")
			}
			short, stop := context.WithTimeout(context.Background(), 5*time.Millisecond)
			defer stop()
			if _, err := client.RPC(short, method, map[string]string{}); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("caller deadline not retained: %v", err)
			}
		})
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	called := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Health(context.Background()); err == nil {
		t.Fatal("accepted redirect")
	}
	if called {
		t.Fatal("followed redirect")
	}
}

func TestHealthRejectsFailurePayload(t *testing.T) {
	for _, reply := range []string{`{"error":{"message":"not ready"}}`, `{"ok":false}`, `{"status":"booting"}`, `{"message":"pending"}`, `[]`, `null`, `{}`} {
		t.Run(reply, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(reply)) }))
			defer srv.Close()
			client, err := New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if _, err := client.Health(context.Background()); err == nil {
				t.Fatal("failure reported healthy")
			}
		})
	}
}

func TestHealthAcceptsExplicitSuccess(t *testing.T) {
	for _, reply := range []string{`{"status":"ok"}`, `{"ok":true}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(reply)) }))
		c, err := New(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Health(context.Background()); err != nil {
			t.Fatal(err)
		}
		c.Close()
		srv.Close()
	}
}

func TestRPCRejectionRequiresMatchingEnvelope(t *testing.T) {
	for _, tc := range []struct {
		body     string
		rejected bool
	}{
		{`{"id":1,"error":{"code":"MIInstallerBusy"}}`, true},
		{`{"id":1,"error":{"code":-1,"message":"MIInstallerBusy"}}`, true},
		{`{"error":{"code":"MIInstallerBusy"}}`, false},
		{`{"id":2,"error":{"code":"MIInstallerBusy"}}`, false},
		{`{"id":1,"error":{"code":"MIInstallerBusy"},"result":{}}`, false},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(tc.body)) }))
		client, err := New(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.RPC(t.Context(), "apps.install", nil)
		client.Close()
		s.Close()
		var rejection *RPCRejection
		if err == nil || errors.As(err, &rejection) != tc.rejected || tc.rejected && (rejection.Code != "MIInstallerBusy" || rejection.Method != "apps.install") {
			t.Fatal(tc.body, err)
		}
	}
}

func TestUploadWaitsForGuestWriteAfterBridgeFlush(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		select {
		case <-time.After(30 * time.Millisecond):
			io.WriteString(w, `{"ok":true}`)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	client, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.transport.ResponseHeaderTimeout = time.Millisecond
	for _, d := range []time.Duration{time.Second, 5 * time.Millisecond} {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		err := client.Upload(ctx, "/tmp/test.ipa", strings.NewReader("ipa"), 3)
		cancel()
		if d == time.Second && err != nil || d < time.Second && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(d, err)
		}
		if client.transport.ResponseHeaderTimeout != time.Millisecond {
			t.Fatal("guest control timeout changed")
		}
	}
}

func TestUploadChecksGuestReceipt(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"ok":true}`, true},
		{`{"result":{"path":"/tmp/a+ b","size":3}}`, true},
		{`{"ok":false}`, false},
		{`{"ok":true,"error":"write failed"}`, false},
		{`{"ok":true,"result":null}`, false},
		{`{"result":{"path":"/tmp/a+ b","size":2}}`, false},
		{`{"result":{"path":"/tmp/a+ b"}}`, false},
		{`{"result":{"path":"/tmp/other","size":3}}`, false},
		{`{}`, false},
		{"", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.RawQuery, "a%2B%20b") {
				t.Error(r.URL.RawQuery)
			}
			if n, err := io.Copy(io.Discard, r.Body); err != nil || n != 3 {
				t.Error(n, err)
			}
			io.WriteString(w, tc.body)
		}))
		c, err := New(srv.URL)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		err = c.Upload(t.Context(), "/tmp/a+ b", strings.NewReader("ipa"), 3)
		c.Close()
		srv.Close()
		if (err == nil) != tc.ok {
			t.Fatal(tc.body, err)
		}
	}
}
