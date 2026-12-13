package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestGuestInspectionHonorsCallerDeadline(t *testing.T) {
	for _, action := range []string{"apps.list", "device.screenshot"} {
		t.Run(action, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct{ Method string }
				if json.NewDecoder(r.Body).Decode(&request) == nil {
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
					}
				}
			}))
			defer srv.Close()
			s := New(t.TempDir())
			req := uiapi.Request{Action: action, Endpoint: srv.URL, Path: filepath.Join(t.TempDir(), "screen.png")}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if _, err := s.Run(ctx, req, nil); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("short caller deadline lost: %v", err)
			}
			if _, err := os.Stat(req.Path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected partial output: %v", err)
			}
		})
	}
}

func TestGuestTextInputAndPNGScreenCapture(t *testing.T) {
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewRGBA(image.Rect(0, 0, 5, 3)), nil); err != nil {
		t.Fatal(err)
	}
	text := "你好，Sinapis! Shift + $"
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
		var result any
		switch request.Method {
		case "input.type":
			if request.Params["text"] != text {
				t.Errorf("input text = %#v", request.Params["text"])
			}
			result = map[string]bool{"accepted": true}
		case "screen.screenshot":
			result = map[string]any{"mime_type": "image/jpeg", "width": 5, "height": 3, "bytes": jpegBytes.Len(), "data": jpegBytes.Bytes()}
		default:
			t.Errorf("unexpected method %q", request.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": result})
	}))
	defer server.Close()
	s := New(t.TempDir())
	if event, err := s.Run(context.Background(), uiapi.Request{Action: "input.type", Endpoint: server.URL, Text: text}, nil); err != nil || event.Stage != "文本已注入" {
		t.Fatalf("type text: %+v %v", event, err)
	}
	destination := filepath.Join(t.TempDir(), "captures", "screen.png")
	event, err := s.Run(context.Background(), uiapi.Request{Action: "device.screenshot", Endpoint: server.URL, Path: destination}, nil)
	if err != nil || event.Stage != "截图已保存" || event.Detail != destination {
		t.Fatalf("screenshot: %+v %v", event, err)
	}
	data, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 5 || config.Height != 3 {
		t.Fatalf("PNG config=%+v err=%v", config, err)
	}
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "device.screenshot", Endpoint: server.URL, Path: filepath.Join(t.TempDir(), "screen.jpg")}, nil); err == nil {
		t.Fatal("non-PNG screenshot path accepted")
	}
}
