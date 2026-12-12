package runtimeui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"github.com/Kuddev/sinapis/recipes"
)

type fakeController struct {
	records []vm.Record
	calls   []string
	err     error
	created vm.Spec
	log     string
}

type liveController struct {
	fakeController
	snapshots []vm.SnapshotRecord
}

func (c *liveController) Snapshot(ctx context.Context, request uiapi.Request) (any, error) {
	if request.ID != "phone" || !request.SnapshotLive || request.SnapshotCold {
		return nil, errors.New("wrong live target")
	}
	c.calls = append(c.calls, request.Action)
	switch request.Action {
	case "snapshot.list":
		return c.snapshots, ctx.Err()
	case "snapshot.create":
		c.snapshots = []vm.SnapshotRecord{{Name: request.Name, Live: true, CreatedAt: time.Unix(1, 2), VMStateBytes: 123}}
	case "snapshot.restore":
	case "snapshot.delete":
		c.snapshots = nil
	default:
		return nil, ErrUnsupported
	}
	return request.Name, ctx.Err()
}

func TestLiveSnapshotInventoryFollowsVerifiedRuntime(t *testing.T) {
	b := testBackend(t)
	c := &liveController{}
	b.Controller = c
	dir := t.TempDir()
	b.setRecords([]vm.Record{{State: "paused", Spec: vm.Spec{ID: "phone", Engine: uiapi.NativeIOSEngine, Runtime: dir}}})
	initial, err := b.Load(t.Context())
	if err != nil || len(c.calls) != 0 || initial.Devices[0].Capabilities["snapshot"].Available {
		t.Fatal("unverified runtime probed", c.calls, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"capabilities":{"memory_snapshot":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"snapshot.create", "snapshot.restore", "snapshot.delete"} {
		event, err := b.Run(t.Context(), uiapi.Request{ID: "phone", Action: action, Name: "warm", SnapshotLive: true}, nil)
		if err != nil || event.Snapshot == nil || len(event.Snapshot.Devices) != 1 {
			t.Fatal(action, event, err)
		}
		device := event.Snapshot.Devices[0]
		if !device.Capabilities["snapshot"].Available || c.calls[len(c.calls)-1] != "snapshot.list" {
			t.Fatal(action, device, c.calls)
		}
		if action == "snapshot.delete" {
			if len(device.Snapshots) != 0 {
				t.Fatal("stale inventory", device.Snapshots)
			}
		} else if len(device.Snapshots) != 1 || !device.Snapshots[0].Live || device.Snapshots[0].SizeBytes != 123 || device.Snapshots[0].Name != "warm" {
			t.Fatal(action, device.Snapshots)
		}
	}
}

type snapshotProbe func(context.Context, uiapi.Request) (any, error)

func (probe snapshotProbe) Snapshot(ctx context.Context, r uiapi.Request) (any, error) {
	return probe(ctx, r)
}

func TestSnapshotInventoryContention(t *testing.T) {
	for _, tc := range []struct {
		name            string
		err             error
		cancel, recover bool
		calls           int
		available       bool
	}{
		{"concurrent refresh", fmt.Errorf("probe: %w", engine.ErrSnapshotBusy), false, true, 2, true},
		{"busy owner", filelock.ErrBusy, false, false, 4, true},
		{"cancelled while busy", engine.ErrSnapshotBusy, true, false, 1, true},
		{"unsupported", engine.ErrLiveSnapshotUnsupported, false, false, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := uiapi.Device{ID: "phone", State: "running", Engine: uiapi.NativeIOSEngine,
				Capabilities: map[string]uiapi.Capability{"snapshot.full": {Available: true}}}
			calls := 0
			probe := snapshotProbe(func(ctx context.Context, r uiapi.Request) (any, error) {
				calls++
				if r.ID != d.ID || r.Action != "snapshot.list" || !r.SnapshotLive || r.SnapshotCold {
					t.Fatal("unexpected inventory request", r)
				}
				if tc.cancel {
					cancel()
				}
				if tc.recover && calls > 1 {
					return []vm.SnapshotRecord{{Name: "warm", Live: true}}, nil
				}
				return nil, tc.err
			})
			loadSnapshotInfo(ctx, probe, &d)
			if calls != tc.calls || d.Capabilities["snapshot"].Available != tc.available ||
				d.Capabilities["snapshot.full"].Available != tc.available || (len(d.Snapshots) == 1) != tc.recover {
				t.Fatal(calls, d.Capabilities, d.Snapshots)
			}
		})
	}
}

func TestWHPXLabelRequiresConfirmedSelection(t *testing.T) {
	record := vm.Record{Spec: vm.Spec{Engine: uiapi.NativeIOSEngine}, State: "running", Accelerator: "whpx"}
	if !strings.Contains(device(record, true).Accelerator, "WHPX") || strings.Contains(device(record, false).Accelerator, "WHPX") {
		t.Fatal("WHPX label did not follow the confirmed engine")
	}
	record.Accelerator = ""
	if strings.Contains(device(record, true).Accelerator, "WHPX") {
		t.Fatal("unselected WHPX advertised")
	}
}

func TestGuestTreeUsesSelectedRunningDevice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     uint64
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Method != "ui.tree" {
			t.Error(request, err)
		}
		fmt.Fprintf(w, `{"id":%d,"result":{"tree":{"type":"XCUIElementTypeButton","label":"Open"}}}`, request.ID)
	}))
	defer server.Close()
	backend := testBackend(t)
	backend.Controller = &fakeController{records: []vm.Record{{State: "running", Spec: vm.Spec{ID: "phone", Endpoint: server.URL}}}}
	request := uiapi.Request{ID: "phone", Action: "ai.ui_snapshot", Endpoint: "http://127.0.0.1:1"}
	event, err := backend.Run(t.Context(), request, nil)
	if err != nil || !strings.Contains(event.Detail, "Open") || !json.Valid(event.ResultJSON) {
		t.Fatal(event, err)
	}
	request.ID = "other"
	if _, err := backend.Run(t.Context(), request, nil); err == nil {
		t.Fatal("missing device accepted")
	}
	// A stale vphoned endpoint must not opt another guest into the iOS protocol.
	backend.Controller = &fakeController{records: []vm.Record{{State: "running", Spec: vm.Spec{
		ID: "other", Engine: uiapi.NativeIOSEngine, System: "macos", Endpoint: server.URL,
	}}}}
	if _, err := backend.Run(t.Context(), request, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatal("non-iOS guest accepted a vphoned tree request", err)
	}
}

func TestWizardCatalogIsOfflineAndMetadataRefreshUsesConfiguredProxy(t *testing.T) {
	if (runtime.GOOS != "windows" && runtime.GOOS != "linux") || runtime.GOARCH != "amd64" {
		t.Skip("native catalog host")
	}
	b := New(control.Options{}, t.TempDir(), "invalid-proxy")
	first, err := b.Run(context.Background(), uiapi.Request{Action: "catalog", System: "ios"}, nil)
	if err != nil || len(first.Versions) != 2 {
		t.Fatal("offline catalog used the network", first, err)
	}
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodConnect || r.Host != "updates.cdn-apple.com:443" {
			t.Errorf("unexpected proxy request: %s %s", r.Method, r.Host)
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	b.Proxy = proxy.URL
	refreshed, err := b.Run(context.Background(), uiapi.Request{Action: "catalog", ID: "refresh", System: "ios"}, nil)
	if err != nil || len(refreshed.Versions) != 2 || requests.Load() != 3 || refreshed.Detail == "" {
		t.Fatal(refreshed, err, requests.Load())
	}
}

func (f *fakeController) List(context.Context) ([]vm.Record, error) {
	f.calls = append(f.calls, "list")
	return f.records, f.err
}
func (f *fakeController) Create(_ context.Context, s vm.Spec) (vm.Spec, error) {
	f.calls = append(f.calls, "create")
	s.ID = strings.Repeat("a", 32)
	f.created = s
	return s, f.err
}
func (f *fakeController) Action(_ context.Context, action, id string) (vm.Record, error) {
	f.calls = append(f.calls, action)
	state := "starting"
	if action == "stop" {
		state = "stopped"
	}
	return vm.Record{Spec: vm.Spec{ID: id, Name: "iPhone", Engine: "vphone-linux", CID: 3}, State: state}, f.err
}
func (f *fakeController) Log(context.Context, string) (string, error) {
	f.calls = append(f.calls, "log")
	return f.log, f.err
}

func testBackend(t *testing.T) *Backend {
	t.Helper()
	return New(control.Options{DataDir: filepath.Join(t.TempDir(), "library")}, filepath.Join(t.TempDir(), "cache"), "")
}

func TestLoadDoesNotStartDaemonOrInventProcessState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows library is in WSL")
	}
	b := testBackend(t)
	root := b.Options.DataDir
	directory, runtimeDir := t.TempDir(), t.TempDir()
	spec, err := (vm.Library{Root: root}).Create(vm.Spec{Name: "Existing iOS", Engine: "vphone-linux", Directory: directory, Runtime: runtimeDir, CID: 3})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeController{records: []vm.Record{{Spec: spec, State: "stopped"}}}
	b.Controller = fake
	snapshot, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 || len(snapshot.Devices) != 1 || snapshot.Devices[0].State != "unknown" || snapshot.Devices[0].Capabilities["start"].Available {
		t.Fatalf("initial=%+v calls=%v", snapshot.Devices, fake.calls)
	}
	event, err := b.Run(context.Background(), uiapi.Request{Action: "refresh"}, nil)
	if err != nil || len(fake.calls) != 1 || event.Snapshot.Devices[0].State != "stopped" || !event.Snapshot.Devices[0].Capabilities["start"].Available {
		t.Fatalf("refresh=%+v %v", event, err)
	}
	snapshot, err = b.Load(context.Background())
	if err != nil || len(fake.calls) != 1 || snapshot.Devices[0].State != "stopped" {
		t.Fatalf("load=%+v %v", snapshot, err)
	}
}

func TestRefreshFailureKeepsUsableLocalSnapshot(t *testing.T) {
	b := testBackend(t)
	fake := &fakeController{err: errors.New("daemon unavailable")}
	b.Controller = fake
	initial, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	event, err := b.Run(context.Background(), uiapi.Request{Action: "refresh"}, nil)
	if err == nil || event.Stage != "资料库刷新失败" || event.Err == nil || !event.Finished {
		t.Fatalf("event=%+v error=%v", event, err)
	}
	after, err := b.Load(context.Background())
	if err != nil || len(initial.Systems) != len(after.Systems) {
		t.Fatalf("load after failure: %+v %v", after, err)
	}
}

func TestLifecycleAndRegistrationUseController(t *testing.T) {
	b := testBackend(t)
	fake := &fakeController{}
	b.Controller = fake
	id := strings.Repeat("a", 32)
	event, err := b.Run(context.Background(), uiapi.Request{Action: "register", Name: "iPhone", Directory: "/vm", Runtime: "/runtime", Endpoint: "vsock://7:1339"}, nil)
	if err != nil || event.Stage != "设备已加入资料库" || fake.created.CID != 7 {
		t.Fatalf("registration=%+v spec=%+v %v", event, fake.created, err)
	}
	event, err = b.Run(context.Background(), uiapi.Request{Action: "start", ID: id}, nil)
	if err != nil || event.Snapshot.Devices[0].State != "starting" || event.Snapshot.Devices[0].Capabilities["console"].Available {
		t.Fatalf("start=%+v %v", event, err)
	}
	event, err = b.Run(context.Background(), uiapi.Request{Action: "stop", ID: id}, nil)
	if err != nil || event.Snapshot.Devices[0].State != "stopped" {
		t.Fatalf("stop=%+v %v", event, err)
	}
	if strings.Join(fake.calls, ",") != "create,list,start,stop" {
		t.Fatalf("calls=%v", fake.calls)
	}
	count := len(fake.calls)
	if _, err := b.Run(context.Background(), uiapi.Request{Action: "register", Endpoint: "http://192.168.1.1:1339"}, nil); err == nil || len(fake.calls) != count {
		t.Fatal("invalid CID reached controller")
	}
}

func TestNativeRegistrationPreservesSelectedCIDAndResources(t *testing.T) {
	b := testBackend(t)
	fake := &fakeController{}
	b.Controller = fake
	_, err := b.Run(context.Background(), uiapi.Request{Action: "register", Engine: uiapi.NativeIOSEngine, Name: "prepared iOS", Directory: "/vm", Runtime: "/runtime", GuestCID: 19, System: "ios", Resources: uiapi.Resources{CPUs: 6, MemoryGiB: 4, DiskGiB: 64}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fake.created.CID != 19 || fake.created.Endpoint != "" || fake.created.CPUs != 6 || fake.created.MemoryGiB != 4 || fake.created.DiskGiB != 64 {
		t.Fatal("native registration changed caller-selected identity or resources", fake.created)
	}
}

func fixtureRecipe(data []byte, url string) recipes.Recipe {
	hash := sha256.Sum256(data)
	return recipes.Recipe{ID: "test-runtime", Name: "Test runtime", Kind: "ios", Host: runtime.GOOS, Arch: runtime.GOARCH, Artifacts: []store.Artifact{{ID: "archive", Name: "runtime.bin", Version: "1", URLs: []string{url}, SHA256: hex.EncodeToString(hash[:]), Size: int64(len(data))}}}
}

func TestDownloadTaskTracksRealTransferAndDoesNotClaimInstallation(t *testing.T) {
	data := bytes.Repeat([]byte("runtime-test"), 8192)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Write(data)
	}))
	defer srv.Close()
	recipe := fixtureRecipe(data, srv.URL)
	b := testBackend(t)
	b.Catalog = func() ([]recipes.Recipe, error) { return []recipes.Recipe{recipe}, nil }
	var updates []uiapi.Event
	event, err := b.Run(context.Background(), uiapi.Request{Action: "runtime", ID: recipe.ID}, func(e uiapi.Event) { updates = append(updates, e) })
	if err != nil || event.Stage != "运行时文件已下载并校验" || event.Task.State != "completed" {
		t.Fatalf("download=%+v %v", event, err)
	}
	if event.Snapshot.Runtimes[0].CanInstall || !event.Snapshot.Runtimes[0].CanDownload || event.Snapshot.Runtimes[0].State != "downloaded" {
		t.Fatalf("runtime=%+v", event.Snapshot.Runtimes[0])
	}
	for _, step := range event.Task.Steps {
		if step.State != "completed" || step.Bytes != int64(len(data)) || step.Total != int64(len(data)) {
			t.Fatalf("step=%+v", step)
		}
	}
	if len(updates) < 3 || updates[0].Task.State != "running" || updates[0].Task.Steps[0].State != "waiting" {
		t.Fatalf("event snapshots mutated: %+v", updates)
	}
	if _, err := b.Run(context.Background(), uiapi.Request{Action: "runtime", ID: recipe.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("verified cache not reused, calls=%d", calls.Load())
	}
}

func TestCancelledDownloadRetainsPartialAndReportsCancelled(t *testing.T) {
	data := bytes.Repeat([]byte("download-test"), 8192)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Write(data[:1024])
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer srv.Close()
	recipe := fixtureRecipe(data, srv.URL)
	b := testBackend(t)
	b.Catalog = func() ([]recipes.Recipe, error) { return []recipes.Recipe{recipe}, nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	event, err := b.Run(ctx, uiapi.Request{Action: "runtime", ID: recipe.ID}, func(e uiapi.Event) {
		if e.Stage == "下载运行时" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || event.Task.State != "cancelled" || event.Task.CanCancel {
		t.Fatalf("cancel=%+v %v", event, err)
	}
	cache, err := store.New(b.CacheDir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	entries, err := cache.List()
	if err != nil || len(entries) != 1 || !entries[0].Partial {
		t.Fatalf("partial=%v %v", entries, err)
	}
}

func TestHashFailureNeverCompletesRuntimeTask(t *testing.T) {
	data := []byte("expected runtime bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("x"), len(data)))
	}))
	defer srv.Close()
	recipe := fixtureRecipe(data, srv.URL)
	b := testBackend(t)
	b.Catalog = func() ([]recipes.Recipe, error) { return []recipes.Recipe{recipe}, nil }
	event, err := b.Run(context.Background(), uiapi.Request{Action: "runtime", ID: recipe.ID}, nil)
	if err == nil || event.Task.State != "failed" || event.Task.Steps[1].State != "failed" {
		t.Fatalf("hash failure=%+v %v", event, err)
	}
	snapshot, err := b.Load(context.Background())
	if err != nil || snapshot.Runtimes[0].State == "downloaded" || snapshot.Runtimes[0].CanInstall {
		t.Fatalf("runtime=%+v %v", snapshot.Runtimes, err)
	}
}

func TestCacheCleanupKeepsActiveDownloads(t *testing.T) {
	b := testBackend(t)
	cache, err := store.New(b.CacheDir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	hash := strings.Repeat("a", 64)
	path, err := cache.Path(hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".part", []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	event, err := b.Run(context.Background(), uiapi.Request{Action: "cache.clean"}, nil)
	if err != nil || !strings.Contains(event.Detail, "1 个正在使用") {
		t.Fatalf("clean=%+v %v", event, err)
	}
	lock.Close()
	if _, err := os.Stat(path + ".part"); err != nil {
		t.Fatal("active partial was removed")
	}
	event, err = b.Run(context.Background(), uiapi.Request{Action: "cache.clean", ID: hash}, nil)
	if err != nil || event.Snapshot.CacheBytes != 0 {
		t.Fatalf("clean=%+v %v", event, err)
	}
}

func TestLogsAreBoundedAndMissingCapabilitiesAreExplicit(t *testing.T) {
	b := testBackend(t)
	b.Controller = &fakeController{log: strings.Repeat("example log entry\n", 700)}
	event, err := b.Run(context.Background(), uiapi.Request{Action: "logs", ID: "device"}, nil)
	if err != nil || len(event.Task.Logs) != 500 {
		t.Fatalf("logs=%+v %v", event, err)
	}
	var task uiapi.Task
	for i := 0; i < 700; i++ {
		appendLog(&task, strings.Repeat("字", 1000))
	}
	if len(task.Logs) != 500 || task.Logs[0].Sequence != 201 || len(task.Logs[0].Text) > 2048 {
		t.Fatal("task log bound failed")
	}
	for _, action := range []string{"console", "update.check"} {
		if _, err := b.Run(context.Background(), uiapi.Request{Action: action, System: "ios"}, nil); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s error=%v", action, err)
		}
	}
	event, err = b.Run(context.Background(), uiapi.Request{Action: "notices"}, nil)
	if err != nil || !strings.Contains(event.Detail, "Apache-2.0") {
		t.Fatalf("notice=%+v %v", event, err)
	}
	for _, system := range systemRoutes() {
		if system.Available {
			t.Fatal("unimplemented provisioning available")
		}
	}
}

func TestLogTimestampsUseSourceTimeOrCollectionTime(t *testing.T) {
	collected := time.Date(2026, 12, 11, 12, 30, 0, 0, time.FixedZone("CST", 8*60*60))
	logs := boundedLogsAt("[2026-12-10T01:02:03Z] boot\n01:02:04 resumed\nplain line\n", collected)
	if len(logs) != 3 {
		t.Fatal(logs)
	}
	if got := logs[0].At.UTC().Format(time.RFC3339); got != "2026-12-10T01:02:03Z" {
		t.Fatalf("RFC3339 timestamp = %s", got)
	}
	if got := logs[1].At.In(collected.Location()).Format("2006-01-02 15:04:05"); got != "2026-12-11 01:02:04" {
		t.Fatalf("time-only timestamp = %s", got)
	}
	if !logs[2].At.Equal(collected.UTC()) {
		t.Fatalf("collection timestamp = %s, want %s", logs[2].At, collected.UTC())
	}
}

func TestLibraryColdLoadReportsPhysicalMemory(t *testing.T) {
	snapshot, err := testBackend(t).Load(context.Background())
	if err != nil || snapshot.Environment.MemoryGiB == 0 {
		t.Fatalf("cold environment memory = %d, err=%v", snapshot.Environment.MemoryGiB, err)
	}
}

type crashController struct{ fakeController }

func (*crashController) GuestControl(ctx context.Context, req uiapi.Request) (uiapi.Event, error) {
	if req.ID != "device" || req.Name != "/failure.ips" || req.Action != "vm.guest.crash" {
		return uiapi.Event{}, errors.New("invalid diagnostic route")
	}
	return uiapi.Event{ResultJSON: []byte(`{"cause":"watchdog"}`)}, ctx.Err()
}

func TestGuestCrashRoute(t *testing.T) {
	b := testBackend(t)
	b.Controller = &crashController{}
	event, err := b.Run(t.Context(), uiapi.Request{ID: "device", Action: "vm.guest.crash", Name: "/failure.ips"}, nil)
	if err != nil || string(event.ResultJSON) != `{"cause":"watchdog"}` {
		t.Fatal(err, event)
	}
}
