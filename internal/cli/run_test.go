package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/hostapp"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func startCLIDaemon(t *testing.T) {
	t.Helper()
	root, err := os.MkdirTemp("", "sp-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("SINAPIS_DATA_DIR", filepath.Join(root, "data"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- hostapp.Serve(ctx, filepath.Join(root, "data")) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client := apiv1.NewClient(filepath.Join(root, "data"))
	client.NoStart = true
	defer client.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := client.Load(ctx); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestInspectAndInvalidArguments(t *testing.T) {
	startCLIDaemon(t)
	var out, stderr bytes.Buffer
	path := testfixture.File(t, testfixture.IPA(t, plist.XMLFormat))
	if err := Run(context.Background(), []string{"ipa", "inspect", path}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info["bundle_id"] != "dev.sinapis.example" {
		t.Fatalf("wrong metadata: %s", out.String())
	}
	for _, args := range [][]string{{"ios", "install"}, {"ios", "health", "unexpected"}, {"ios", "launch", "bad/id"}, {"ios", "health", "--timeout", "0"}} {
		if err := Run(context.Background(), args, &out, &stderr); err == nil {
			t.Fatalf("accepted invalid arguments: %v", args)
		}
	}
	vmDir := filepath.Join(t.TempDir(), "VM")
	for _, scale := range []string{"-1", "4"} {
		args := []string{"vm", "provision", "--directory", vmDir, "--version", "26.6.2", "--scale", scale}
		if err := Run(context.Background(), args, &out, &stderr); err == nil {
			t.Fatalf("accepted invalid display scale %s", scale)
		}
	}
}
