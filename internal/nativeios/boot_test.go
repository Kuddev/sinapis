package nativeios

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/vm"
)

type bootControllerFixture struct {
	record vm.Record
	starts int
	ready  bool
}

func (c *bootControllerFixture) List(context.Context) ([]vm.Record, error) {
	if c.record.ID == "" {
		return nil, nil
	}
	return []vm.Record{c.record}, nil
}
func (c *bootControllerFixture) Create(_ context.Context, s vm.Spec) (vm.Spec, error) {
	id, err := vm.NewID()
	s.ID = id
	c.record.Spec = s
	c.record.State = "stopped"
	return s, err
}
func (c *bootControllerFixture) Action(_ context.Context, action, id string) (vm.Record, error) {
	if action != "start" || c.record.ID != id {
		return vm.Record{}, errors.New("wrong lifecycle request")
	}
	c.starts++
	c.record.State = "starting"
	return c.record, nil
}
func (c *bootControllerFixture) WaitReady(context.Context, string) (vm.Record, error) {
	if !c.ready {
		return vm.Record{}, errors.New("guest has not responded")
	}
	c.record.GuestReady = true
	c.record.State = "running"
	return c.record, nil
}

func TestFirstBootWaitsForGuestAndCompletesSetupFromResponses(t *testing.T) {
	d, _, r, inputs := fixture(t)
	// Exercise normalization even on hosts whose temporary directory has no
	// symlink or alternate spelling. Retries must identify the same runtime.
	inputs.Runtime += string(os.PathSeparator) + "."
	if err := writeJSON(r.Request.Path, inputs); err != nil {
		t.Fatal(err)
	}
	if err := d.RunStep(context.Background(), r, "engine", nil); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(work, "install.json"), installReceipt{TaskID: r.Task.ID, ECID: bundle.ECID, GuestFilesVerified: true, BootPrepared: true}); err != nil {
		t.Fatal(err)
	}
	controller := &bootControllerFixture{}
	d.Controller = controller
	bootErr := d.RunStep(context.Background(), r, "boot", nil)
	if bootErr == nil {
		t.Fatal("accepted start counted as ready")
	}
	if controller.starts != 1 {
		t.Fatalf("start calls=%d, boot error=%v", controller.starts, bootErr)
	}
	controller.ready = true
	if err := d.RunStep(context.Background(), r, "boot", nil); err != nil {
		t.Fatal(err)
	}
	if controller.starts != 1 {
		t.Fatal("retry restarted an active VM")
	}
	var methods []string
	var wallpaperUploaded bool
	autoLockNever := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPut && request.URL.Path == "/v1/files/content" {
			_, _ = io.Copy(io.Discard, request.Body)
			wallpaperUploaded = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		var call struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		json.NewDecoder(request.Body).Decode(&call)
		methods = append(methods, call.Method)
		result := map[string]any{}
		switch call.Method {
		case "setup.status":
			result["data_migration_done"] = true
		case "setup.skip":
			result["setup_done"] = true
		case "display.auto_lock":
			seconds := 60
			if autoLockNever {
				seconds = 2147483647
			}
			result["auto_lock_seconds"] = seconds
			result["lock_screen_minimum_seconds"] = seconds
			result["never"] = autoLockNever
		case "script.eval":
			autoLockNever = true
			result["ok"] = true
			result["result"] = true
		case "screen.unlock":
			result["locked"] = false
		default:
			t.Error(call.Method)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": result})
	}))
	defer server.Close()
	controller.record.Endpoint = server.URL
	if err := d.RunStep(context.Background(), r, "setup", nil); err != nil {
		t.Fatal(err)
	}
	var report migrationReport
	if err := readJSON(migrationPath(work, 1), &report); err != nil || report.Outcome != "completed" || report.ReadyMS == nil ||
		report.WaitStartedMS == nil || report.CompletedMS == nil || *report.CompletedMS < *report.WaitStartedMS ||
		*report.WaitStartedMS < *report.ReadyMS || report.StatusChecks != 1 || report.StatusErrors != 0 {
		t.Fatal(report, err)
	}
	var boot bootReceipt
	if err := readJSON(filepath.Join(work, "boot.json"), &boot); err != nil || !boot.GuestReady || !boot.MigrationDone || !boot.AutoLockNever || !boot.WallpaperApplied || !boot.Unlocked || !wallpaperUploaded || boot.VMID != controller.record.ID {
		t.Fatal(boot, wallpaperUploaded, err)
	}
	if !slices.Equal(methods, []string{"setup.status", "setup.skip", "display.auto_lock", "script.eval", "display.auto_lock", "script.eval", "screen.unlock"}) {
		t.Fatal(methods)
	}
}

func TestKeepScreenAwakeRequiresEffectiveSetting(t *testing.T) {
	for _, tc := range []struct {
		name       string
		initial    any
		readback   any
		scriptOK   bool
		wantError  string
		wantScript bool
	}{
		{"already never", autoLockState(2147483647), nil, false, "", false},
		{"verified update", autoLockState(60), autoLockState(2147483647), true, "", true},
		{"ignored setter", autoLockState(60), autoLockState(60), true, "effective Auto-Lock", true},
		{"missing readback", autoLockState(60), map[string]any{"never": true}, true, "effective Auto-Lock", true},
		{"malformed readback", autoLockState(60), map[string]any{"never": true, "auto_lock_seconds": "never"}, true, "cannot unmarshal", true},
		{"script refused", autoLockState(60), nil, false, "script failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, scripts := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var call struct {
					ID     uint64         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					return
				}
				var result any
				switch call.Method {
				case "display.auto_lock":
					reads++
					result = tc.initial
					if reads > 1 {
						result = tc.readback
					}
				case "script.eval":
					scripts++
					source, _ := call.Params["source"].(string)
					if !strings.Contains(source, "MCProfileConnection") || !strings.Contains(source, "maxInactivity") {
						t.Error("missing managed settings call")
					}
					result = map[string]any{"ok": tc.scriptOK}
				default:
					t.Error(call.Method)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": result})
			}))
			defer server.Close()
			client, err := guest.New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			err = keepScreenAwake(context.Background(), client)
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("error = %v, want %q", err, tc.wantError)
			}
			if (scripts == 1) != tc.wantScript || scripts > 1 {
				t.Fatalf("scripts = %d, want script = %v", scripts, tc.wantScript)
			}
		})
	}
}

func autoLockState(seconds int) map[string]any {
	return map[string]any{"auto_lock_seconds": seconds, "lock_screen_minimum_seconds": seconds, "never": seconds == 2147483647}
}

func TestSetupReconcilesLostReply(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		wantOK         bool
	}{
		{"completed", `{"data_migration_done":true,"setup_done":true,"pending":false}`, true},
		{"stillPending", `{"data_migration_done":true,"setup_done":true,"pending":true}`, false},
		{"missingMigration", `{"setup_done":true}`, false},
		{"incomplete", `{"data_migration_done":false,"setup_done":true}`, false},
		{"rejected", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     uint64
					Method string
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				calls = append(calls, req.Method)
				if tc.name == "rejected" {
					json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "error": map[string]string{"code": "denied"}})
					return
				}
				if req.Method == "setup.skip" {
					http.Error(w, "restarting", http.StatusBadGateway)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": json.RawMessage(tc.response)})
			}))
			defer srv.Close()
			client, err := guest.New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			err = completeSetup(t.Context(), client)
			srv.Close()
			want := []string{"setup.skip", "setup.status"}
			if tc.name == "rejected" {
				want = want[:1]
			}
			if (err == nil) != tc.wantOK || !slices.Equal(calls, want) {
				t.Fatal(calls, err)
			}
		})
	}
}

func TestMigrationRequiresExplicitDataStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"result":{"setup_done":true}}`)
	}))
	defer srv.Close()
	client, err := guest.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	trace := &migrationTrace{}
	done, err := waitMigration(t.Context(), client, trace)
	if done || err == nil || !strings.Contains(err.Error(), "data_migration_done") || trace.report.CompletedMS != nil || trace.report.StatusErrors != 1 {
		t.Fatal(done, err, trace.report)
	}
}
