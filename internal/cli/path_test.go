package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/eventbus"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type pathBackend struct {
	directory string
	requests  chan uiapi.Request
}

func (*pathBackend) Load(context.Context) (uiapi.Snapshot, error) {
	return uiapi.Snapshot{}, nil
}

func (b *pathBackend) Run(_ context.Context, r uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.requests <- r
	if r.Action == "ipa.inspect" || r.Action == "ipa.install" || r.Action == "task.attach-install" {
		path := r.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(b.directory, path)
		}
		if _, err := os.Stat(path); err != nil {
			return uiapi.Event{}, fmt.Errorf("daemon opening IPA: %w", err)
		}
	}
	return uiapi.Event{}, nil
}

func TestIPAPathsResolveInCallerDirectory(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-path-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("SINAPIS_DATA_DIR", root)
	caller := t.TempDir()
	t.Chdir(caller)
	path := filepath.Join(caller, "Hello app.ipa")
	if err := os.WriteFile(path, []byte("path routing fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	installPath := filepath.Join(caller, "install inputs.json")
	if err := os.WriteFile(installPath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	bus, err := eventbus.Open(filepath.Join(root, "events"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	writer, err := audit.Open(filepath.Join(root, "audit"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	listener, err := apiv1.Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	backend := &pathBackend{directory: t.TempDir(), requests: make(chan uiapi.Request, 1)}
	server := &apiv1.Server{Backend: backend, Tokens: &apiv1.Tokens{}, Bus: bus, Audit: writer}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- apiv1.Serve(ctx, listener, server) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for _, tc := range []struct {
		name   string
		args   []string
		action string
	}{
		{"inspect relative", []string{"ipa", "inspect", "Hello app.ipa"}, "ipa.inspect"},
		{"install relative", []string{"ios", "install", "--launch", "Hello app.ipa"}, "ipa.install"},
		{"inspect absolute", []string{"ipa", "inspect", path}, "ipa.inspect"},
		{"install absolute", []string{"ios", "install", path}, "ipa.install"},
		{"inspect JSON relative", []string{"--json", "ipa", "inspect", "Hello app.ipa"}, "ipa.inspect"},
		{"launch bundle ID", []string{"ios", "launch", "dev.sinapis.hello"}, "app.launch"},
		{"bind install relative", []string{"task", "attach-install", "--no-start", "--inputs", "install inputs.json", "0123456789abcdef0123456789abcdef"}, "task.attach-install"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Run(ctx, tc.args, io.Discard, io.Discard)
			select {
			case request := <-backend.requests:
				if request.Action != tc.action {
					t.Errorf("action = %q, want %q", request.Action, tc.action)
				}
				if tc.action == "app.launch" {
					if request.ID != "dev.sinapis.hello" {
						t.Errorf("bundle ID changed: %q", request.ID)
					}
				} else if tc.action == "task.attach-install" {
					if request.Path != installPath || request.ID != "0123456789abcdef0123456789abcdef" {
						t.Errorf("wrong installation binding: %+v", request)
					}
				} else if request.Path != path {
					t.Errorf("daemon received path %q, want caller file %q", request.Path, path)
				}
			default:
				t.Error("daemon did not receive request")
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
