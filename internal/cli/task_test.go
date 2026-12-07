package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/hostapp"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestTaskCLIResumesPersistedNativePreparation(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-task-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- hostapp.Serve(ctx, root) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := apiv1.NewClient(root)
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
	store := provision.Store{Root: filepath.Join(root, "tasks")}
	input := filepath.Join(root, "inputs.json")
	r, err := store.Create(ctx, uiapi.Request{Action: "provision", System: "ios", Engine: uiapi.NativeIOSEngine,
		Name: "CLI preparation", Model: "iPhone17,3", Version: "26.6.2", Directory: filepath.Join(root, "VM"),
		Path: input, Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 16}})
	if err != nil {
		t.Fatal(err)
	}
	var out, logs bytes.Buffer
	for _, action := range []string{"resume", "retry"} {
		out.Reset()
		if err := Run(ctx, []string{"task", action, "--data-dir", root, "--no-start", r.Task.ID}, &out, &logs); err != nil {
			t.Fatal(action, err)
		}
		actual, err := store.Read(r.Task.ID)
		if err != nil || actual.Task.State != "waiting" || !strings.Contains(actual.Task.Error, input) || !strings.Contains(out.String(), r.Task.ID) {
			t.Fatalf("wrong persisted result: %+v, %v, %s", actual.Task, err, out.String())
		}
	}
	out.Reset()
	logs.Reset()
	if err := Run(ctx, []string{"--json", "task", "resume", "--data-dir", root, "--no-start", r.Task.ID}, &out, &logs); err != nil {
		t.Fatal(err)
	}
	var update pb.Update
	if err := protojson.Unmarshal(out.Bytes(), &update); err != nil || update.GetTask().GetId() != r.Task.ID {
		t.Fatalf("JSON stdout lost the task result: %s, %v", out.String(), err)
	}
	if !strings.Contains(logs.String(), "准备引擎") {
		t.Fatal("JSON mode suppressed task progress on stderr", logs.String())
	}
	if err := Run(ctx, []string{"task", "cancel", "--data-dir", root, "--no-start", r.Task.ID}, &out, &logs); err != nil {
		t.Fatal(err)
	}
	actual, err := store.Read(r.Task.ID)
	if err != nil || actual.Task.State != "cancelled" {
		t.Fatalf("cancel did not reach the saved task: %+v, %v", actual.Task, err)
	}
	if err := os.WriteFile(input, []byte("invalid native input document"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	logs.Reset()
	if err := Run(ctx, []string{"task", "retry", "--data-dir", root, "--no-start", r.Task.ID}, &out, &logs); err == nil {
		t.Fatal("malformed native inputs unexpectedly succeeded")
	}
	var failure struct{ Task *uiapi.Task }
	if err := json.Unmarshal(out.Bytes(), &failure); err != nil || failure.Task == nil || failure.Task.ID != r.Task.ID || failure.Task.State != "failed" {
		t.Fatalf("CLI lost the failed task result: %s, %v", out.String(), err)
	}
	if !strings.Contains(logs.String(), "准备引擎") {
		t.Fatal("CLI omitted the active preparation step", logs.String())
	}
	for _, args := range [][]string{{"task"}, {"task", "start"}, {"task", "retry"}, {"task", "resume", "../outside"}, {"task", "cancel", r.Task.ID, "extra"}, {"task", "attach-install", r.Task.ID}, {"task", "resume", "--inputs", "unexpected.json", r.Task.ID}} {
		if err := Run(ctx, args, &out, &logs); err == nil {
			t.Fatalf("invalid task request accepted: %v", args)
		}
	}
}
