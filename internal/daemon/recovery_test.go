package daemon

import (
	"context"
	"encoding/json"
	"errors"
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

func TestRecoveryOwnsDiskUntilEngineExit(t *testing.T) {
	for _, mode := range []string{"success", "failure", "cancel", "exit", "quit-fails"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range []string{"Disk.img", "nvram.bin", "OpenAVB.bin", "OpenSEP.bin", "ecid"} {
				data := []byte("test component")
				if name == "ecid" {
					data = []byte("0x1234")
				}
				if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(engine.NativeExecutable(root), []byte("test executable placeholder"), 0600); err != nil {
				t.Fatal(err)
			}
			o := RecoveryOptions{Spec: vm.Spec{Name: "Recovery fixture", Engine: "sinapis-ios", Directory: root, Runtime: root, CID: 3}, LogPath: filepath.Join(root, "engine.log")}
			assertLocked := func() {
				t.Helper()
				lock, err := filelock.Acquire(filepath.Join(root, ".sinapis-owner.lock"))
				if err == nil {
					lock.Close()
					t.Fatal("disk was not exclusively owned")
				}
			}
			prepared := false
			o.Prepare = func(context.Context) error { assertLocked(); prepared = true; return nil }
			finished := false
			o.Finish = func(context.Context) error {
				assertLocked()
				if _, err := os.Stat(filepath.Join(root, "flushed")); err != nil {
					return err
				}
				finished = true
				return nil
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			command := func(s vm.Spec, options engine.NativeOptions) (*exec.Cmd, error) {
				if !options.Headless || options.GuestTransport != "" || options.USBTransport == "" {
					t.Fatal(options)
				}
				cmd := exec.Command(exe, "-test.run=^TestRecoveryEngineProcess$", "--", options.QMP)
				cmd.Env = append(os.Environ(), "SINAPIS_RECOVERY_TEST="+mode)
				cmd.Dir = s.Directory
				return cmd, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = runRecovery(ctx, o, func(ctx context.Context, endpoint string) error {
				assertLocked()
				if !prepared || !strings.HasPrefix(endpoint, "127.0.0.1:") {
					t.Fatal("operation was not tied to its prepared engine")
				}
				if mode == "failure" {
					return errors.New("restore failed")
				}
				if mode == "cancel" {
					cancel()
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}, command)
			if (mode == "success") != (err == nil) {
				t.Fatalf("mode %s: %v", mode, err)
			}
			if finished != (mode == "success") {
				t.Fatal("post-exit disk finalization ran in the wrong state")
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if mode == "success" {
				if _, err := os.Stat(filepath.Join(root, "flushed")); err != nil {
					t.Fatal("recovery returned before QMP quit flushed", err)
				}
			}
			lock, err := filelock.Acquire(filepath.Join(root, ".sinapis-owner.lock"))
			if err != nil {
				t.Fatal("engine retained the disk after recovery", err)
			}
			defer lock.Close()
			prepared = false
			if err := runRecovery(context.Background(), o, func(context.Context, string) error { return nil }, command); !errors.Is(err, filelock.ErrBusy) || prepared {
				t.Fatal("busy bundle was prepared", err)
			}
		})
	}
}

// This subprocess only speaks QMP; it exercises process ownership and cleanup.
func TestRecoveryEngineProcess(t *testing.T) {
	mode := os.Getenv("SINAPIS_RECOVERY_TEST")
	if mode == "" {
		return
	}
	endpoint := ""
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "tcp://") {
			endpoint = strings.TrimPrefix(arg, "tcp://")
		}
	}
	l, err := net.Listen("tcp", endpoint)
	if err != nil {
		os.Exit(10)
	}
	defer l.Close()
	for {
		conn, err := l.Accept()
		if err != nil {
			os.Exit(11)
		}
		dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
		_ = enc.Encode(map[string]any{"QMP": map[string]any{}})
		for {
			var request struct {
				Execute string `json:"execute"`
				ID      uint64 `json:"id"`
			}
			if err := dec.Decode(&request); err != nil {
				break
			}
			response := map[string]any{}
			if request.Execute == "query-status" {
				if mode == "exit" {
					os.Exit(12)
				}
				response = map[string]any{"status": "running", "running": true}
			}
			if request.Execute == "quit" {
				if err := os.WriteFile("flushed", []byte("QMP quit acknowledged"), 0600); err != nil {
					os.Exit(13)
				}
			}
			_ = enc.Encode(map[string]any{"return": response, "id": request.ID})
			if request.Execute == "quit" {
				conn.Close()
				if mode == "quit-fails" {
					os.Exit(14)
				}
				return
			}
		}
		conn.Close()
	}
}
