package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestIOSColdLaunchBudget(t *testing.T) {
	var out, stderr bytes.Buffer
	if err := Run(t.Context(), []string{"ios", "launch", "--help"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("5m0s")) {
		t.Fatalf("unexpected cold launch timeout: %s", stderr.String())
	}
}

func TestDebugCLIRecordsGuestEvidenceAndPreservesFiles(t *testing.T) {
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 3)), nil); err != nil {
		t.Fatal(err)
	}
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     uint64         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		methods = append(methods, q.Method)
		result := map[string]any{"bundle_id": "dev.sinapis.hello", "pid": 42, "verified": true, "source": "frontboard"}
		if q.Method == "screen.screenshot" {
			result = map[string]any{"mime_type": "image/jpeg", "width": 2, "height": 3, "bytes": picture.Len(), "data": picture.Bytes()}
		}
		if q.Method == "screen.unlock" {
			result = map[string]any{"locked": false}
		}
		if q.Method == "logs.syslog" {
			if q.Params["process"] != "SinapisHello" || q.Params["message_contains"] != "dev.sinapis.hello" {
				t.Error(q.Params)
			}
			result = map[string]any{"entries": []any{}, "count": 0, "truncated": false}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": q.ID, "result": result})
	}))
	defer srv.Close()
	var out, stderr bytes.Buffer
	for _, args := range [][]string{
		{"ios", "foreground", "--endpoint", srv.URL},
		{"ios", "unlock", "--endpoint", srv.URL},
		{"ios", "logs", "--endpoint", srv.URL, "--process", "SinapisHello", "--contains", "dev.sinapis.hello", "--seconds", "0.1"},
	} {
		if err := Run(context.Background(), args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(t.TempDir(), "screen.jpg")
	args := []string{"ios", "screenshot", "--endpoint", srv.URL, "--output", name}
	if err := Run(context.Background(), args, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, picture.Bytes()) {
		t.Fatal(err)
	}
	if err := Run(context.Background(), args, &out, &stderr); err == nil {
		t.Fatal("overwrote existing screenshot")
	}
	if got, _ := os.ReadFile(name); !bytes.Equal(got, picture.Bytes()) {
		t.Fatal("existing screenshot changed")
	}
	if len(methods) != 5 {
		t.Fatal(methods)
	}
}

func TestDebugCLIRejectsUnboundedAndAmbiguousRequests(t *testing.T) {
	for _, args := range [][]string{
		{"ios", "logs", "--seconds", "61"},
		{"ios", "logs", "--seconds", "NaN"},
		{"ios", "logs", "--max-lines", "0"},
		{"ios", "logs", "--seconds", "10", "--timeout", "5s"},
		{"ios", "foreground", "unexpected"},
		{"ios", "terminate"},
		{"ios", "crash"},
		{"ios", "screenshot"},
		{"ios", "foreground", "--timeout", "0"},
		{"ios", "unlock", "--timeout", "0"},
		{"ios", "unlock", "unexpected"},
	} {
		var out, errOut bytes.Buffer
		if err := Run(context.Background(), args, &out, &errOut); err == nil || out.Len() != 0 {
			t.Fatalf("accepted %v: %v %s", args, err, out.String())
		}
	}
}
