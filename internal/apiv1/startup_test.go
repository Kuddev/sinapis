package apiv1

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

func TestConcurrentClientsWaitForStartingDaemon(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-start-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	owner, err := filelock.Acquire(filepath.Join(root, "startup.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if follower, err := startDaemon(root); follower != nil || err != nil {
		t.Fatalf("contending client took startup ownership: %v, %v", follower, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const clients = 4
	results := make(chan error, clients)
	for range clients {
		go func() {
			client := NewClient(root)
			_, err := client.Load(ctx)
			client.Close()
			results <- err
		}()
	}
	// The process holding startup.lock has not created the endpoint yet.
	select {
	case err := <-results:
		t.Fatalf("client returned before the daemon started: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	server := &Server{Backend: &backendFixture{}, Tokens: &Tokens{}}
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, server) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for range clients {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "daemon.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("another daemon was launched: %v", err)
	}
}

func TestMissingDaemonDoesNotStartOnCancellationOrNoStart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	for _, noStart := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if !noStart {
			cancel()
		}
		client := NewClient(root)
		client.NoStart = noStart
		_, err := client.Load(ctx)
		cancel()
		client.Close()
		if err == nil {
			t.Fatal("unexpected session")
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created a daemon root with NoStart=%t: %v", noStart, err)
		}
	}
}
