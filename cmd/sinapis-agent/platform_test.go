package main

import (
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPlatformAgent(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("guest platforms only")
	}
	s, err := platform(false)
	if err != nil || s.Hooks.Shutdown != nil {
		t.Fatal(err)
	}
	if v, err := s.Hooks.Version(t.Context()); err != nil || v.Version == "" {
		t.Fatal(v, err)
	}
	file := filepath.Join(t.TempDir(), "capture.jpg")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, image.NewGray(image.Rect(0, 0, 8, 4)), nil); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := readCapture(file, 7); err == nil {
		t.Fatal("oversized capture")
	}
	if shot, err := readCapture(file, 8); err != nil || shot.Width != 8 {
		t.Fatal(err)
	}
}

func TestAgentLaunchBinding(t *testing.T) {
	if b, err := boundAgent(42, 6201, ""); err != nil || b.CID != 42 {
		t.Fatal(b, err)
	}
	for _, v := range []struct {
		cid, port uint64
		web       string
	}{{0, 6201, ""}, {2, 6201, ""}, {1<<32 + 3, 6201, ""}, {42, 0, ""}, {42, 6202, ""}, {42, 6201, "127.0.0.1:80"}} {
		if _, err := boundAgent(v.cid, v.port, v.web); err == nil {
			t.Fatal(v)
		}
	}
	if _, err := launch(t.Context(), "/Applications/App.app"); err == nil {
		t.Fatal("accepted path")
	}
	if _, err := command(t.Context(), "uname"); err == nil {
		t.Fatal("accepted PATH resolution")
	}
	var out commandOutput
	if _, err := out.Write(make([]byte, 65537)); err == nil || out.Len() != 0 {
		t.Fatal("overrun")
	}
	if _, err := capture(t.Context(), 4097); err == nil {
		t.Fatal("accepted oversized request")
	}
}
