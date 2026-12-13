package guestagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
)

func serveTest(t *testing.T, h Hooks) (*guest.AgentClient, string, string) {
	t.Helper()
	root := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	addr := "http://" + l.Addr().String()
	s := Server{OS: "macos", Exchange: root, Hooks: h, Token: rand.Text()}
	go func() { done <- s.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	if c, err := guest.DialAgent(ctx, addr, "macos", "wrong"); err == nil {
		c.Close()
		t.Fatal("wrong bearer accepted")
	}
	c, err := guest.DialAgent(ctx, addr, "macos", s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, root, addr
}

func TestGuestAgentRoundTrip(t *testing.T) {
	var stopped atomic.Bool
	im := image.NewRGBA(image.Rect(0, 0, 512, 512))
	rand.Read(im.Pix)
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, im); err != nil {
		t.Fatal(err)
	}
	c, root, _ := serveTest(t, Hooks{
		Version: func(context.Context) (guest.SystemVersion, error) {
			return guest.SystemVersion{Version: "26.6.2", Build: "25G83"}, nil
		},
		Resolution: func(context.Context) (guest.Resolution, error) {
			return guest.Resolution{Width: 1920, Height: 1080, PixelsPerPoint: 2}, nil
		},
		Screenshot: func(context.Context, int) (guest.Screenshot, error) {
			return guest.Screenshot{MIMEType: "image/png", Width: 512, Height: 512, Bytes: pngData.Len(), Data: pngData.Bytes()}, nil
		},
		Launch: func(_ context.Context, id string) (int64, error) {
			if id != "org.example.App" {
				return 0, errors.New("unexpected app")
			}
			return 124, nil
		},
		Shutdown: func(context.Context) error { stopped.Store(true); return nil },
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if err := c.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Version(ctx); err != nil || v.Build != "25G83" {
		t.Fatal(v, err)
	}
	if r, err := c.Resolution(ctx); err != nil || r.Height != 1080 || r.PixelsPerPoint != 2 {
		t.Fatal(r, err)
	}
	if pid, err := c.LaunchApp(ctx, "org.example.App"); err != nil || pid != 124 {
		t.Fatal(pid, err)
	}
	if shot, err := c.Screenshot(ctx, 512); err != nil || !bytes.Equal(shot.Data, pngData.Bytes()) {
		t.Fatal(shot.Bytes, err)
	}
	done := make(chan error, 3)
	for _, name := range []string{"nested/a", "b", "zero"} {
		go func() {
			data := bytes.Repeat([]byte(name), maxBlock+7)
			if name == "zero" {
				data = nil
			}
			err := c.Upload(ctx, name, bytes.NewReader(data), int64(len(data)))
			var out bytes.Buffer
			if err == nil {
				err = c.Download(ctx, name, &out, int64(len(data)))
			}
			if err == nil && !bytes.Equal(data, out.Bytes()) {
				err = errors.New("wrong bytes")
			}
			done <- err
		}()
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Upload(ctx, "b", bytes.NewReader(nil), 0); err == nil {
		t.Fatal("overwrote destination")
	}
	if data, err := os.ReadFile(filepath.Join(root, "b")); err != nil || len(data) != maxBlock+7 {
		t.Fatal(len(data), err)
	}
	if err := c.Shutdown(ctx); err != nil || !stopped.Load() {
		t.Fatal(err)
	}
}

func TestGuestAgentAbort(t *testing.T) {
	c, root, _ := serveTest(t, Hooks{})
	ctx := t.Context()
	call := func(name, id string, off int, payload, digest string) error {
		data, _ := json.Marshal(map[string]any{"transfer": id, "offset": off, "path": name, "data": []byte(payload), "sha256": digest})
		_, err := c.Call(ctx, "files.write", data)
		return err
	}
	for _, name := range []string{"../other", "/absolute", "captures/file", "foo/../other"} {
		if call(name, "a", 0, "hello", "") == nil {
			t.Fatal(name)
		}
	}
	if call("a", "x", 0, "hello", "") != nil || call("b", "x", 5, "abc", "") == nil {
		t.Fatal("path changed")
	}
	if call("a", "y", 0, "hello", "") != nil || call("a", "y", 5, "", "wrong") == nil {
		t.Fatal("wrong digest")
	}
	if call("a", "z", 0, "hello", "") != nil || call("a", "z", 4, "xx", "") == nil {
		t.Fatal("out-of-order offset")
	}
	if call("a", "q", 0, "hello", "") != nil {
		t.Fatal("write")
	}
	c.Close()
	for end := time.Now().Add(time.Second); ; {
		files, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal(files)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGuestAgentNativeStream(t *testing.T) {
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); Server{OS: "linux"}.serve(t.Context(), b, nil, false) }()
	c, err := guest.ConnectAgent(t.Context(), a, "linux", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = c.Shutdown(t.Context()); err == nil {
		t.Fatal("unadvertised shutdown")
	}
	c.Close()
	<-done
}

func TestGuestAgentDesktopDiagnostics(t *testing.T) {
	c, _, _ := serveTest(t, Hooks{
		Resolution: func(ctx context.Context) (guest.Resolution, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 5*time.Second {
				t.Error("missing probe deadline")
			}
			return guest.Resolution{Width: 65537, Height: 720}, nil
		},
		Screenshot: func(context.Context, int) (guest.Screenshot, error) {
			return guest.Screenshot{}, errors.New("private file path")
		},
		Launch: func(context.Context, string) (int64, error) { return 0, context.DeadlineExceeded },
	})
	if err := c.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := c.Call(t.Context(), "health.detail", nil)
	var health struct{ Ready, Desktop, Exchange bool }
	if err != nil || json.Unmarshal(data, &health) != nil || !health.Ready || health.Desktop || !health.Exchange {
		t.Fatal(string(data), err)
	}
	for _, tc := range []struct{ method, body, code string }{
		{"display.info", "", "display_unavailable"},
		{"display.screenshot", `{"max_dimension":128}`, "capture_failed"},
		{"apps.launch", `{"id":"org.example.App"}`, "deadline_exceeded"},
		{"apps.launch", `{"id":"../App"}`, "invalid_request"},
		{"apps.launch", `{"id":"-a"}`, "invalid_request"},
	} {
		if _, err := c.Call(t.Context(), tc.method, []byte(tc.body)); err == nil || err.Error() != tc.code {
			t.Fatal(tc, err)
		}
	}
}
