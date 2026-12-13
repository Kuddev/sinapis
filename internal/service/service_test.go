package service

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"howett.net/plist"
)

func TestLoadCreatesNothingAndSaveRestoresSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "preferences")
	s := New(root)
	snapshot, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load created root: %v", err)
	}
	if snapshot.Settings.Appearance != "system" || snapshot.Settings.Language != "zh-CN" {
		t.Fatalf("defaults: %+v", snapshot.Settings)
	}
	settings := snapshot.Settings
	settings.DataDir = filepath.Join(t.TempDir(), "chosen-data")
	settings.Appearance, settings.Language, settings.ReduceMotion, settings.Onboarded = "dark", "en", true, true
	settings.CheckUpdates, settings.AutoUpdateEngines, settings.Trim = true, true, true
	settings.DownloadConcurrency, settings.TranslationThreads = 4, 8
	settings.WindowBounds = [4]int{20, 30, 1280, 820}
	event, err := s.Run(context.Background(), uiapi.Request{Action: "settings", Settings: &settings}, nil)
	if err != nil || !event.Finished || event.Snapshot.Settings != settings {
		t.Fatalf("save: %+v %v", event, err)
	}
	loaded, err := New(root).Load(context.Background())
	if err != nil || loaded.Settings != settings {
		t.Fatalf("restore: %+v %v", loaded, err)
	}
	if _, err := os.Stat(settings.DataDir); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(filepath.Join(root, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && stat.Mode().Perm() != 0600 {
		t.Fatalf("permission=%o", stat.Mode().Perm())
	}
	settings.Appearance = "light"
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &settings}, nil); err != nil {
		t.Fatal(err)
	}
	loaded, err = New(root).Load(context.Background())
	if err != nil || loaded.Settings.Appearance != "light" {
		t.Fatalf("replacement: %+v %v", loaded, err)
	}
}

func TestSettingsRejectInvalidContent(t *testing.T) {
	for _, content := range []string{
		`null`, `{}`, `{"version":2,"settings":{}}`, `{"version":1,"settings":{},"unknown":true}`,
		`{"version":1,"settings":{"unknown":true}}`, `{"version":1,"settings":{}} {}`,
		strings.Repeat(" ", maxSettingsBytes+1),
	} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(root).Load(context.Background()); err == nil {
			t.Fatalf("accepted invalid settings (%d bytes)", len(content))
		}
	}
}

func TestCancelledOrInvalidSaveCreatesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "preferences")
	s := New(root)
	snapshot, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings := snapshot.Settings
	settings.Proxy = "file:///credentials"
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &settings}, nil); err == nil {
		t.Fatal("invalid proxy accepted")
	}
	settings.Proxy = ""
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Run(ctx, uiapi.Request{Action: "settings.save", Settings: &settings}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("save created root: %v", err)
	}
}

type fakeRuntime struct {
	snapshot uiapi.Snapshot
	requests []uiapi.Request
}

func (r *fakeRuntime) Load(context.Context) (uiapi.Snapshot, error) { return r.snapshot, nil }
func (r *fakeRuntime) Run(_ context.Context, req uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	r.requests = append(r.requests, req)
	if emit != nil {
		emit(uiapi.Event{Stage: "运行时处理中", Snapshot: &r.snapshot})
	}
	return uiapi.Event{Stage: "运行时完成"}, nil
}

func TestRuntimeDelegationAndSnapshotOwnership(t *testing.T) {
	r := &fakeRuntime{snapshot: uiapi.Snapshot{Devices: []uiapi.Device{{ID: "ios-1", Capabilities: map[string]uiapi.Capability{"start": {Available: true}}}}}}
	s := New(t.TempDir())
	s.Runtime = r
	snapshot, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Devices[0].Capabilities["start"] = uiapi.Capability{}
	if !s.last.Devices[0].Capabilities["start"].Available {
		t.Fatal("published value mutated saved snapshot")
	}
	var emitted []uiapi.Event
	event, err := s.Run(context.Background(), uiapi.Request{Action: "start", ID: "ios-1"}, func(e uiapi.Event) { emitted = append(emitted, e) })
	if err != nil || !event.Finished || len(r.requests) != 1 || len(emitted) != 1 {
		t.Fatalf("delegation=%+v %v", event, err)
	}
	if emitted[0].Snapshot.Settings.Language != "zh-CN" || emitted[0].Snapshot.Revision == 0 {
		t.Fatal("runtime event lost launcher settings or revision")
	}
	if _, err := New(t.TempDir()).Run(context.Background(), uiapi.Request{Action: "start"}, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported=%v", err)
	}
}

func TestGuestInspectionInstallationAndForegroundWarning(t *testing.T) {
	data := testfixture.IPA(t, plist.BinaryFormat)
	file := testfixture.File(t, data)
	var uploaded []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			io.WriteString(w, `{"ok":true}`)
		case "/v1/files/content":
			uploaded, _ = io.ReadAll(r.Body)
			io.WriteString(w, `{"ok":true}`)
		case "/v1/rpc":
			var req struct {
				ID     uint64 `json:"id"`
				Method string `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			var result any = guest.LaunchResult{PID: 42, Warning: "foreground unconfirmed"}
			if req.Method == "device.info" {
				result = map[string]string{"ios_version": "27.0.1"}
			}
			if req.Method == "apps.install" {
				result = guest.InstallResult{BundleID: "dev.sinapis.example", BundlePath: "/Applications/Example.app", Method: "install", Registration: "User", Plugins: []json.RawMessage{}, UnregisteredPlugins: []json.RawMessage{}}
			}
			json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": result})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := New(t.TempDir())
	event, err := s.Run(context.Background(), uiapi.Request{Action: "inspect", Path: file}, nil)
	var inspection map[string]json.RawMessage
	if err != nil || event.BundleID != "dev.sinapis.example" || event.Total != int64(len(data)) || json.Unmarshal(event.ResultJSON, &inspection) != nil || inspection["compatibility_plan"] == nil {
		t.Fatalf("inspect=%+v %v", event, err)
	}
	event, err = s.Run(context.Background(), uiapi.Request{Action: "connect", Endpoint: srv.URL}, nil)
	if err != nil || event.Stage != "客体代理已连接" {
		t.Fatalf("connect=%+v %v", event, err)
	}
	var updates []uiapi.Event
	event, err = s.Run(context.Background(), uiapi.Request{Action: "install", Endpoint: srv.URL, Path: file, Launch: true}, func(e uiapi.Event) { updates = append(updates, e) })
	if err != nil || !event.Installed || !event.Launched || event.Frontmost || event.Stage != "应用进程已启动" || event.Detail != "foreground unconfirmed" {
		t.Fatalf("install=%+v %v", event, err)
	}
	if !reflect.DeepEqual(uploaded, data) {
		t.Fatal("uploaded data changed")
	}
	complete := false
	for _, u := range updates {
		if u.Total == int64(len(data)) && u.Bytes == u.Total {
			complete = true
		}
		if u.Finished {
			t.Fatal("intermediate event finished")
		}
	}
	if !complete {
		t.Fatal("missing actual upload completion")
	}
	event, err = s.Run(context.Background(), uiapi.Request{Action: "launch", Endpoint: srv.URL, ID: "dev.sinapis.example"}, nil)
	if err != nil || !event.Launched || event.Frontmost {
		t.Fatalf("launch=%+v %v", event, err)
	}
	// The daemon must preserve a successful installation and both diagnostics.
	const root = "Payload/Example.app/"
	weak := testfixture.File(t, testfixture.Archive(t,
		testfixture.Entry{Name: root + "Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
		testfixture.Entry{Name: root + "Example", Data: testfixture.WithLoads(testfixture.MachO(false), "weak @loader_path/Optional.dylib")}))
	event, err = s.Run(t.Context(), uiapi.Request{Action: "ipa.install", Endpoint: srv.URL, Path: weak, Launch: true}, nil)
	if err != nil || !event.Installed || !event.Launched || event.Frontmost || !strings.Contains(event.Detail, "Optional.dylib") || !strings.Contains(event.Detail, "foreground unconfirmed") {
		t.Fatal(event, err)
	}

}

func TestGuestEndpointByDeviceID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"ok":true}`) }))
	defer srv.Close()
	s := New(t.TempDir())
	s.Runtime = &fakeRuntime{snapshot: uiapi.Snapshot{Devices: []uiapi.Device{{ID: "device", Endpoint: srv.URL}}}}
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "guest.health", ID: "device"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "guest.health", ID: "missing"}, nil); err == nil {
		t.Fatal("missing device accepted")
	}
}

func TestDiagnosticExportRedactsPrivateValues(t *testing.T) {
	s := New(t.TempDir())
	s.Secrets = &memorySecrets{values: map[string]string{}}
	snapshot, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings := snapshot.Settings
	settings.Proxy = "http://secret-user:secret-password@127.0.0.1:8080/private?token=secret-token"
	settings.Mirror = "https://mirror.example/private-token?token=hidden"
	settings.WSLDistro = "private-distribution"
	settings.WSLHelper = "/home/private-person/sinapis"
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &settings}, nil); err != nil {
		t.Fatal(err)
	}
	snapshot.Devices = []uiapi.Device{{Name: "private-device", Directory: "/home/private-person/device", Endpoint: "http://private-address:1339", System: "ios", State: "running"}}
	snapshot.Tasks = []uiapi.Task{{State: "failed", Error: "private-error", Logs: []uiapi.Log{{Text: "private-log"}}}}
	s.remember(snapshot)
	destination := filepath.Join(t.TempDir(), "diagnostics.zip")
	event, err := s.Run(context.Background(), uiapi.Request{Action: "diagnostics", Path: destination}, nil)
	if err != nil || !event.Finished {
		t.Fatalf("export=%+v %v", event, err)
	}
	z, err := zip.OpenReader(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) != 4 {
		t.Fatalf("files=%d", len(z.File))
	}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"secret-user", "secret-password", "secret-token", "private-", "hidden", settings.DataDir} {
			if strings.Contains(string(data), secret) {
				t.Fatalf("%s contains private value %q", f.Name, secret)
			}
		}
	}
	if _, err := s.Run(context.Background(), uiapi.Request{Action: "diagnostics.export", Path: destination}, nil); err == nil {
		t.Fatal("existing archive overwritten")
	}
}

func TestPlatformRoutesAreNotReportedReady(t *testing.T) {
	for _, tc := range []struct{ os, arch, engine, method string }{{"windows", "amd64", "reims", "WHP"}, {"linux", "amd64", "reims", "KVM"}, {"darwin", "arm64", "vz", "Apple Virtualization.framework"}} {
		list := systems(tc.os, tc.arch)
		if list[1].Engine != tc.engine || list[1].Method != tc.method {
			t.Fatalf("routes=%+v", list)
		}
		for _, item := range list {
			if item.Available {
				t.Fatalf("unprobed runtime reported ready: %+v", item)
			}
		}
	}
}
