//go:build linux

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestEngineRetainsLockWhenSupervisorDescriptorCloses(t *testing.T) {
	t.Setenv("SINAPIS_TEST_ENGINE", "1")
	root := shortRoot(t)
	path := filepath.Join(root, "owner.lock")
	lock, err := filelock.Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	qmp := filepath.Join(root, "qmp.sock")
	cmd := exec.Command(executable, "-test.run=^TestEngineHelper$", "--", "-qmp", "unix:"+qmp+",server=on,wait=off")
	inheritOwnership(cmd, lock)
	if err := cmd.Start(); err != nil {
		lock.Close()
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	lock.Close()
	if second, err := filelock.Acquire(path); err == nil {
		second.Close()
		t.Fatal("ownership released while inherited engine descriptor remains open")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(qmp); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := engine.PowerDown(ctx, qmp); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if last, err := filelock.Acquire(path); err != nil {
		t.Fatal(err)
	} else {
		last.Close()
	}
}

// TestEngineHelper is a synthetic external process that speaks the two QMP
// commands used here. It is not a real QEMU or iOS guest.
func TestEngineHelper(t *testing.T) {
	if os.Getenv("SINAPIS_TEST_ENGINE") != "1" {
		return
	}
	path := ""
	for i, arg := range os.Args {
		if arg == "-qmp" && i+1 < len(os.Args) {
			path = strings.TrimSuffix(strings.TrimPrefix(os.Args[i+1], "unix:"), ",server=on,wait=off")
		}
	}
	if path == "" {
		os.Exit(20)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		os.Exit(21)
	}
	defer l.Close()
	c, err := l.Accept()
	if err != nil {
		os.Exit(22)
	}
	defer c.Close()
	encoder, decoder := json.NewEncoder(c), json.NewDecoder(c)
	encoder.Encode(map[string]any{"QMP": map[string]any{}})
	for {
		var request struct {
			Execute string          `json:"execute"`
			ID      json.RawMessage `json:"id"`
		}
		if err := decoder.Decode(&request); err != nil {
			os.Exit(23)
		}
		result := any(map[string]any{})
		if request.Execute == "query-status" {
			result = map[string]any{"status": "running", "running": true}
		}
		if err := encoder.Encode(map[string]any{"id": json.RawMessage(request.ID), "return": result}); err != nil {
			os.Exit(24)
		}
		if request.Execute == "system_powerdown" || request.Execute == "quit" {
			return
		}
	}
}

func TestManagedEngineExclusiveAndGracefulStop(t *testing.T) {
	t.Run("cold", func(t *testing.T) { managedEngineLifecycle(t, false) })
	t.Run("warm", func(t *testing.T) { managedEngineLifecycle(t, true) })
}

func managedEngineLifecycle(t *testing.T, warm bool) {
	t.Setenv("SINAPIS_TEST_ENGINE", "1")
	root := shortRoot(t)
	bundle, runtimeDir := filepath.Join(root, "bundle"), filepath.Join(root, "runtime")
	for _, dir := range []string{bundle, filepath.Join(runtimeDir, "qemu", "build")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Disk.img", "nvram.bin", "ecid"} {
		if err := os.WriteFile(filepath.Join(bundle, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(runtimeDir, "qemu", "build", "qemu-system-aarch64"), []byte("synthetic"), 0700)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/bash\nexec '%s' -test.run=^TestEngineHelper$ -- \"$@\"\n", strings.ReplaceAll(executable, "'", "'\\''"))
	if err := os.WriteFile(filepath.Join(runtimeDir, "run-vphone.sh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root)
	spec, err := m.Create(vm.Spec{Name: "Test", Engine: "vphone-linux", Directory: bundle, Runtime: runtimeDir, CID: 32100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartWarm(t.Context(), spec.ID, "1,other"); err == nil {
		t.Fatal("invalid slot accepted")
	}
	var record vm.Record
	if warm {
		record, err = m.StartWarm(t.Context(), spec.ID, "2")
	} else {
		record, err = m.Start(spec.ID)
	}
	if err != nil || record.State != "starting" {
		t.Fatalf("start: %+v %v", record, err)
	}
	t.Cleanup(func() {
		m.mu.Lock()
		p := m.active[spec.ID]
		m.mu.Unlock()
		select {
		case <-p.done:
		default:
			p.command.Process.Kill()
			<-p.done
		}
	})
	m.mu.Lock()
	args := m.active[spec.ID].command.Args
	m.mu.Unlock()
	if (args[len(args)-2] == "-loadvm" && args[len(args)-1] == "sinapis-warm-2") != warm {
		t.Fatal(args)
	}
	if _, err := m.Start(spec.ID); err == nil {
		t.Fatal("duplicate start accepted")
	}
	if _, err := NewManager(root).Start(spec.ID); err == nil {
		t.Fatal("second manager accepted locked disk")
	}
	dir, _ := m.library.Directory(spec.ID)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "qmp.sock")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("synthetic QMP did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	record, err = m.Stop(ctx, spec.ID)
	if err != nil || record.State != "stopped" {
		t.Fatalf("stop: %+v %v", record, err)
	}
	lock, err := filelock.Acquire(filepath.Join(bundle, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal("ownership retained after exit", err)
	}
	lock.Close()
	log, err := m.Log(spec.ID)
	if err != nil || !strings.Contains(string(log), "start Test") {
		t.Fatal("engine log unavailable", err)
	}
}
