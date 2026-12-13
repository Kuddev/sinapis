package apiv1

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestConcurrentLocalRequestsShareOneSession(t *testing.T) {
	c, server, _ := startAPI(t)
	results := make(chan error, 4)
	for range cap(results) {
		go func() {
			_, err := c.Load(t.Context())
			results <- err
		}()
	}
	for range cap(results) {
		if err := receive(t, results); err != nil {
			t.Fatal(err)
		}
	}
	server.Tokens.mu.RLock()
	defer server.Tokens.mu.RUnlock()
	if n := len(server.Tokens.entries); n != 1 {
		t.Fatalf("issued %d local sessions", n)
	}
}

func TestDisplayWaiterCanCancelDuringLocalHandshake(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-hs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c := NewClient(root)
	c.NoStart = true
	defer c.Close()
	// Hold the local transport open without replying to the HTTP/2 preface.
	first := make(chan error, 1)
	go func() {
		_, _, err := c.connect(t.Context())
		l.Close()
		first <- err
	}()
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	_, err = c.OpenDisplay(ctx, uiapi.DisplayRequest{ID: displayVM, Scale: 1})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case err := <-first:
		t.Fatal("display waited for the first handshake", err)
	default:
	}
	c.Close()
	if err := receive(t, first); err == nil {
		t.Fatal("completed a session after close")
	}
}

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

func TestSessionDialRetriesOnlyDuringStartup(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-dial-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	path, err := address(root)
	if err != nil {
		t.Fatal(err)
	}
	var starting atomic.Bool
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := dialSession(ctx, path, &starting); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("initial probe should fail fast: %v", err)
	}
	starting.Store(true)
	wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	if _, err := dialSession(wait, path, &starting); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup probe lost its deadline: %v", err)
	}
	starting.Store(false)
	if _, err := dialSession(ctx, path, &starting); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("normal reconnect retained startup policy: %v", err)
	}
}

// Measure the wait left after a cold daemon binds its local endpoint.
// Vary the simulated process startup to sample different retry phases.
func BenchmarkColdLocalSession(b *testing.B) {
	root, err := os.MkdirTemp("", "sp-cold-")
	if err != nil {
		b.Fatal(err)
	}
	defer os.RemoveAll(root)
	owner, err := filelock.Acquire(filepath.Join(root, "startup.lock"))
	if err != nil {
		b.Fatal(err)
	}
	defer owner.Close()
	var lag time.Duration
	for i := 0; i < b.N; i++ {
		ctx, cancel := context.WithTimeout(b.Context(), 3*time.Second)
		c := NewClient(root)
		result := make(chan error, 1)
		go func() {
			_, err := c.Load(ctx)
			result <- err
		}()
		time.Sleep(time.Duration(20+(i*53)%300) * time.Millisecond)
		l, err := Listen(root)
		if err != nil {
			cancel()
			c.Close()
			b.Fatal(err)
		}
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, l, &Server{Backend: &backendFixture{}, Tokens: &Tokens{}}) }()
		err = <-result
		lag += time.Since(start)
		c.Close()
		cancel()
		if serveErr := <-done; serveErr != nil || err != nil {
			b.Fatal(serveErr, err)
		}
	}
	b.ReportMetric(float64(lag.Microseconds())/float64(b.N), "us/listen-to-load")
}
