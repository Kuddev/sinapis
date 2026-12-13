package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestColdLaunchUsesCallerDeadlineBeyondThirtySeconds(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Method != "apps.launch" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		// A cold guest can acknowledge launch after the former service cap,
		// while still within the timeout selected by the CLI caller.
		timer := time.NewTimer(31 * time.Second)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
		json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": map[string]any{"pid": 42, "frontmost_verified": true}})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	event, err := New(t.TempDir()).Run(ctx, uiapi.Request{Action: "app.launch", Endpoint: server.URL, ID: "dev.sinapis.hello"}, nil)
	if err != nil || !event.Launched || !event.Frontmost {
		t.Fatalf("cold launch: event=%+v error=%v", event, err)
	}
}

func TestLaunchKeepsShortCallerDeadline(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return
		}
		close(entered)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := New(t.TempDir()).Run(ctx, uiapi.Request{Action: "app.launch", Endpoint: server.URL, ID: "dev.sinapis.hello"}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("short launch deadline: %v", err)
	}
	select {
	case <-entered:
	default:
		t.Fatal("launch did not reach the guest")
	}
}
