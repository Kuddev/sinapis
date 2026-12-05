package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDebugProtocolAndGuestFailures(t *testing.T) {
	methods := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     uint64         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		methods = append(methods, request.Method)
		var result any
		switch request.Method {
		case "logs.syslog":
			if request.Params["process"] != "SinapisHello" || request.Params["max_lines"] != float64(20) {
				t.Error(request.Params)
			}
			result = map[string]any{"error": "log service unavailable"}
		case "logs.crashes":
			if request.Params["bundle_id"] != "dev.sinapis.hello" || request.Params["cursor"] != "100" {
				t.Error(request.Params)
			}
			result = map[string]any{"crashes": []any{}, "count": 0, "truncated": false}
		case "logs.crash":
			result = map[string]any{"path": request.Params["path"], "content": "crash details", "bytes": 13, "encoding": "utf-8", "truncated": false}
		case "apps.terminate":
			result = map[string]any{"killed": "dev.sinapis.wrong", "pids": []int{42}, "already_stopped": false}
		case "apps.foreground":
			result = map[string]any{"bundle_id": "dev.sinapis.hello", "pid": 42, "verified": false, "source": "process"}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": result})
	}))
	defer server.Close()
	c, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if _, err := c.Logs(ctx, LogOptions{Seconds: .1, MaxLines: 20, Level: "all", Process: "SinapisHello"}); err == nil || !strings.Contains(err.Error(), "log service unavailable") {
		t.Fatal(err)
	}
	if _, err := c.CrashReports(ctx, "dev.sinapis.hello", "100", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CrashReport(ctx, "/var/mobile/Library/Logs/CrashReporter/SinapisHello.ips"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Terminate(ctx, "dev.sinapis.hello"); err == nil {
		t.Fatal("accepted termination of another app")
	}
	front, err := c.Foreground(ctx)
	if err != nil || !bytes.Contains(front, []byte(`"verified":false`)) {
		t.Fatal(string(front), err)
	}
	if len(methods) != 5 {
		t.Fatal(methods)
	}
	invalid := []func() error{
		func() error { _, e := c.Logs(ctx, LogOptions{Seconds: 61, MaxLines: 1, Level: "all"}); return e },
		func() error { _, e := c.CrashReports(ctx, "bad/id", "", 1); return e },
		func() error { _, e := c.CrashReport(ctx, "relative.ips"); return e },
		func() error { _, e := c.Terminate(ctx, "bad/id"); return e },
	}
	for _, call := range invalid {
		if call() == nil {
			t.Fatal("invalid debug input accepted")
		}
	}
	if len(methods) != 5 {
		t.Fatal("invalid input reached guest")
	}
}

func TestLogCaptureOwnsHeaderTimeoutAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(20 * time.Millisecond):
			w.Write([]byte(`{"id":1,"result":{"entries":[],"count":0,"truncated":false}}`))
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	c, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.transport.ResponseHeaderTimeout = time.Millisecond
	options := LogOptions{Seconds: .1, MaxLines: 1, Level: "all"}
	if _, err := c.Logs(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	if c.transport.ResponseHeaderTimeout != time.Millisecond {
		t.Fatal("changed shared transport timeout")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Logs(ctx, options); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestScreenshotRejectsInvalidImages(t *testing.T) {
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"valid", "wrong dimensions", "truncated", "bad format", "wrong length"} {
		t.Run(kind, func(t *testing.T) {
			shot := Screenshot{MIMEType: "image/jpeg", Width: 3, Height: 2, Data: append([]byte(nil), encoded.Bytes()...), Bytes: encoded.Len()}
			switch kind {
			case "wrong dimensions":
				shot.Width = 4
			case "truncated":
				shot.Data = shot.Data[:len(shot.Data)/2]
				shot.Bytes = len(shot.Data)
			case "bad format":
				shot.MIMEType = "text/html"
			case "wrong length":
				shot.Bytes++
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": shot})
			}))
			defer srv.Close()
			c, err := New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			got, err := c.Screenshot(context.Background(), 10)
			if kind == "valid" {
				if err != nil || !bytes.Equal(got.Data, encoded.Bytes()) {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("invalid image accepted")
			}
		})
	}
}
