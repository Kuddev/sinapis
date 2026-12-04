package daemon

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func shortRoot(t *testing.T) string {
	t.Helper()
	path, err := os.MkdirTemp("", "sinapis-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(path) })
	return path
}

func TestLocalIPCLifecycle(t *testing.T) {
	root := shortRoot(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	client, err := NewClient(root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		probe, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		err = client.Health(probe)
		stop()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	records, err := client.List(ctx)
	if err != nil || len(records) != 0 {
		t.Fatalf("list: %v %v", records, err)
	}
	if _, err := client.Start(ctx, "../../escape"); err == nil {
		t.Fatal("accepted invalid id")
	}
	if err := Serve(ctx, root); err == nil {
		t.Fatal("duplicate daemon accepted")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop")
	}
}
