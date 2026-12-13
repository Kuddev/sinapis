package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestInstallTimingsAcrossDaemon(t *testing.T) {
	startCLIDaemon(t)
	data := testfixture.IPA(t, plist.BinaryFormat)
	path := testfixture.File(t, data)
	for _, fail := range []bool{false, true} {
		var installs atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/health" {
				io.WriteString(w, `{"name":"vphoned","api_version":1,"instance":"test","status":"ok","ios":"26.6.2","binary_hash":"`+guest.Vphoned2171SHA256+`"}`)
				return
			}
			if r.Method == http.MethodPut {
				n, err := io.Copy(io.Discard, r.Body)
				if err != nil || n != int64(len(data)) {
					t.Error(n, err)
				}
				time.Sleep(10 * time.Millisecond)
				json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"size": n, "path": r.URL.Query().Get("path")}})
				return
			}
			var call struct {
				ID     uint64
				Method string
			}
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Error(err)
				return
			}
			var result any
			switch call.Method {
			case "apps.install":
				installs.Add(1)
				result = guest.InstallResult{BundleID: "dev.sinapis.example", BundlePath: "/App.app", Registration: "User", Method: "install", Plugins: []json.RawMessage{}, UnregisteredPlugins: []json.RawMessage{}}
			case "apps.launch":
				if fail {
					http.Error(w, "launch failed", 503)
					return
				}
				result = guest.LaunchResult{PID: 42, FrontmostVerified: true}
			default:
				t.Error(call.Method)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": result})
		}))
		args := []string{"ios", "install", "--endpoint", srv.URL, "--timings", "--launch", path}
		if fail {
			args = append([]string{"--json"}, args...)
		}
		var out, logs bytes.Buffer
		err := Run(t.Context(), args, &out, &logs)
		srv.Close()
		if (err != nil) != fail || installs.Load() != 1 || !json.Valid(out.Bytes()) || strings.Contains(logs.String(), path) {
			t.Fatal(out.String(), logs.String(), err)
		}
		var prev int64
		lines := bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n"))
		want := []string{"连接守护进程", "检查 IPA", "核对客体版本和设备能力", "上传 IPA", "等待客体确认 IPA 写入", "在 iOS 客体中安装", "启动应用"}
		if len(lines) != len(want) {
			t.Fatal(logs.String())
		}
		for i, line := range lines {
			var step installInterval
			if err := json.Unmarshal(line, &step); err != nil || step.Stage != want[i] || step.ElapsedMS < prev || step.DurationMS != step.ElapsedMS-prev {
				t.Fatal(string(line), err)
			}
			prev = step.ElapsedMS
			if i == 3 && (step.Bytes != int64(len(data)) || step.Total != step.Bytes) {
				t.Fatal(step)
			}
			if (step.Launch != nil) != step.Finished || step.Finished && step.Launch.Verified == fail {
				t.Fatal("missing or misplaced launch details", step)
			}
			if step.Finished && step.ElapsedMS < 10 {
				t.Fatal("write confirmation not included in elapsed time", step)
			}
			if step.Finished != (i == len(want)-1) || (step.Success != nil) != step.Finished || step.Finished && *step.Success == fail {
				t.Fatal(step)
			}
		}
	}
}

func TestLaunchTimingsAcrossDaemon(t *testing.T) {
	startCLIDaemon(t)
	for _, tc := range []struct {
		name                        string
		timed, jsonMode, late, fail bool
	}{
		{"default", false, false, false, false},
		{"direct", true, false, false, false},
		{"legacy", true, true, true, false},
		{"rejected", true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var launches, checks atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var call struct {
					Method string
					ID     uint64
				}
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					return
				}
				var reply any
				switch call.Method {
				case "apps.launch":
					launches.Add(1)
					if tc.fail {
						http.Error(w, "rejected", 409)
						return
					}
					if tc.late {
						reply = guest.LaunchResult{}
					} else {
						reply = json.RawMessage(`{"pid":1,"frontmost_verified":true,"sinapis_timing":{"preflight_us":3,"launch_app_us":10,"foreground_us":6,"unsafe":"do not forward"}}`)
					}
				case "apps.foreground":
					checks.Add(1)
					reply = json.RawMessage(`{"pid":2,"verified":true,"source":"frontboard","bundle_id":"dev.test.app"}`)
				default:
					t.Error(call.Method)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": reply})
			}))
			defer srv.Close()
			args := []string{"ios", "launch", "--endpoint", srv.URL}
			if tc.timed {
				args = append(args, "--timings")
			}
			if tc.jsonMode {
				args = append([]string{"--json"}, args...)
			}
			var out, logs bytes.Buffer
			err := Run(t.Context(), append(args, "dev.test.app"), &out, &logs)
			if (err != nil) != tc.fail || launches.Load() != 1 || checks.Load() > 1 || (checks.Load() == 1) != tc.late ||
				!json.Valid(out.Bytes()) || strings.Contains(out.String(), "rpc_us") || strings.Contains(logs.String(), "dev.test.app") ||
				strings.Contains(logs.String(), "unsafe") {
				t.Fatal(out.String(), logs.String(), err)
			}
			if !tc.timed {
				if logs.Len() != 0 {
					t.Fatal(logs.String())
				}
				return
			}
			var line installInterval
			if err := json.Unmarshal(logs.Bytes(), &line); err != nil || !line.Finished || line.Success == nil || *line.Success == tc.fail || line.Launch == nil {
				t.Fatal(logs.String(), err)
			}
			g := line.Launch
			if g.Verified == tc.fail || (g.ForegroundUS != nil) != tc.late || g.SendUS == nil || g.WaitUS == nil || g.ReceiveUS == nil ||
				*g.SendUS+*g.WaitUS+*g.ReceiveUS != g.RPCUS || (g.Guest != nil) != (!tc.late && !tc.fail) || g.Guest != nil && g.Guest.LaunchAppUS != 10 {
				t.Fatal(logs.String())
			}
		})
	}
}
