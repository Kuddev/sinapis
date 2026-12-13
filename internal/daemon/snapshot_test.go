package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestCompactRequiresStoppedAndExclusiveDisk(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "test", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	req := uiapi.Request{ID: spec.ID, Action: "vm.compact", Name: "sparse"}
	for _, state := range []string{"stopped", "failed", "starting", "paused", "running", "stopping"} {
		m.active[spec.ID] = &process{record: vm.Record{Spec: spec, State: state}}
		_, err := m.Snapshot(t.Context(), req)
		if err == nil || errors.Is(err, filelock.ErrBusy) != (state == "stopped" || state == "failed") {
			t.Fatalf("compact in %s: %v", state, err)
		}
	}
	delete(m.active, spec.ID)
	for _, name := range []string{"zstd/estimate/0", "zlib/compact/9223372036854775807"} {
		req.Name = name
		if _, err := m.Snapshot(t.Context(), req); !errors.Is(err, filelock.ErrBusy) {
			t.Fatal("compact policy lost ownership check", name, err)
		}
	}
	for _, name := range []string{"zstd/compact/-1", "zstd/estimate/9223372036854775808", "sparse/force/1",
		"zstd/compact/1.5", "zstd/estimate", "zstd/estimate/0/1", "zstd,unsafe/estimate/0", "/compact/1"} {
		req.Name = name
		if _, err := m.Snapshot(t.Context(), req); err == nil || errors.Is(err, filelock.ErrBusy) {
			t.Fatal("invalid policy reached disk", name, err)
		}
	}
	req.Name = "sparse/estimate/0"
	req.Directory = t.TempDir()
	if _, err := m.Snapshot(t.Context(), req); err == nil || errors.Is(err, filelock.ErrBusy) {
		t.Fatal("client-supplied directory accepted", err)
	}
}

func TestSnapshotOwnershipAndQMP(t *testing.T) {
	manager := NewManager(t.TempDir())
	spec, err := manager.library.Create(vm.Spec{Name: "phone", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	snapshot := func(op, name string, live bool) (any, error) {
		return manager.Snapshot(ctx, uiapi.Request{ID: spec.ID, Action: "snapshot." + op, Name: name, SnapshotLive: live})
	}
	if _, err := snapshot("list", "", true); err == nil {
		t.Fatal("--live accepted a stopped VM")
	}
	if result, err := snapshot("list", "", false); err != nil || len(result.([]vm.SnapshotRecord)) != 0 {
		t.Fatal(result, err)
	}
	owner, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if _, err := snapshot("delete", "cold", false); !errors.Is(err, filelock.ErrBusy) {
		t.Fatal("cold mutation without ownership", err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	active := &process{record: vm.Record{Spec: spec, State: "paused"}, qmp: "tcp://" + listener.Addr().String()}
	manager.active[spec.ID] = active
	active.control.Lock()
	if _, err := snapshot("list", "", true); !errors.Is(err, engine.ErrSnapshotBusy) {
		t.Fatal("expected transient control contention", err)
	}
	active.control.Unlock()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			serveSnapshotMonitor(conn)
		}
	}()
	result, err := snapshot("list", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if list := result.([]vm.SnapshotRecord); len(list) != 1 || !list[0].Live || list[0].Profile != vm.IOSARM64 || list[0].Name != "warm" || list[0].VMStateBytes != 123 {
		t.Fatal(list)
	}
	active.record.State = "running"
	if _, err := manager.Snapshot(ctx, uiapi.Request{ID: spec.ID, Action: "snapshot.delete", Name: "warm", SnapshotCold: true}); err == nil {
		t.Fatal("stale cold request deleted a live snapshot")
	}
	if _, err := snapshot("create", "warm", false); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := snapshot("restore", "disk", true); err == nil {
		t.Fatal("disk-only snapshot restored as live")
	}
	if _, err := snapshot("create", "blocked", false); !errors.Is(err, engine.ErrLiveSnapshotUnsupported) {
		t.Fatal("QMP blocker lost", err)
	}
	for _, action := range []string{"restore", "delete"} {
		if _, err := snapshot(action, "warm", true); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	if _, err := snapshot("list", "", false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func serveSnapshotMonitor(conn net.Conn) {
	defer conn.Close()
	input, output := json.NewDecoder(conn), json.NewEncoder(conn)
	output.Encode(map[string]any{"QMP": map[string]any{}})
	for {
		var request struct {
			Execute   string
			ID        uint64
			Arguments map[string]string
		}
		if input.Decode(&request) != nil {
			return
		}
		var result any = map[string]any{}
		switch request.Execute {
		case "qmp_capabilities":
		case "query-block":
			result = json.RawMessage(`[{"inserted":{"image":{"snapshots":[{"name":"warm","vm-state-size":123},{"name":"disk","vm-state-size":0}]}}},{"inserted":{"ro":true,"image":{"snapshots":[{"name":"base","vm-state-size":44}]}}}]`)
		case "human-monitor-command":
			switch request.Arguments["command-line"] {
			case "savevm blocked":
				result = "Error: Migration state blocked by test device"
			case "loadvm warm", "delvm warm":
				result = ""
			default:
				return
			}
		default:
			return
		}
		if output.Encode(map[string]any{"id": request.ID, "return": result}) != nil {
			return
		}
	}
}

func TestRestoreRechecksProfileAgent(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "mac", System: "macos", Engine: uiapi.NativeIOSEngine, Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if c, err := l.Accept(); err == nil {
			serveSnapshotMonitor(c)
		}
	}()
	p := &process{record: vm.Record{Spec: spec, State: "running", GuestReady: true}, channels: &nativeChannels{ready: make(chan struct{})}, done: make(chan struct{}), qmp: "tcp://" + l.Addr().String()}
	defer close(p.done)
	m.active[spec.ID] = p
	req := uiapi.Request{Action: "snapshot.restore", ID: spec.ID, Name: "warm"}
	p.readiness = &readyCheck{}
	if _, err := m.Snapshot(t.Context(), req); !errors.Is(err, engine.ErrSnapshotBusy) {
		t.Fatal(err)
	}
	p.readiness = nil
	rec, err := m.Snapshot(t.Context(), req)
	if err != nil || rec.(vm.SnapshotRecord).Profile != vm.MacOSARM64 {
		t.Fatal(rec, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.record.GuestReady || p.restoring || p.record.State != "starting" {
		t.Fatal(p.record)
	}
}

func TestRestoreWaitsForFreshIOSBinding(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "phone", Engine: uiapi.NativeIOSEngine, Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	listen := func() net.Listener {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	qmp := listen()
	go func() {
		for {
			c, err := qmp.Accept()
			if err != nil {
				return
			}
			go serveSnapshotMonitor(c)
		}
	}()
	s := &nativeChannels{listener: listen(), ready: make(chan struct{}), closed: make(chan struct{})}
	s.wg.Add(1)
	go func() { defer s.wg.Done(); s.acceptLoop(3) }()
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	connect := func() {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", s.listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		select {
		case <-s.bindingReady():
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	connect()
	s.mu.Lock()
	old := s.mux
	s.mu.Unlock()
	health := make(chan struct{}, 2)
	s.probe = warmHealthProbe{health: func(ctx context.Context) error {
		health <- struct{}{}
		return nil
	}}
	p := &process{record: vm.Record{Spec: spec, State: "paused", GuestReady: true}, channels: s, done: make(chan struct{}), qmp: "tcp://" + qmp.Addr().String()}
	defer close(p.done)
	m.active[spec.ID] = p
	req := uiapi.Request{Action: "snapshot.restore", ID: spec.ID, Name: "disk"}
	if _, err := m.Snapshot(ctx, req); err == nil {
		t.Fatal("restored disk-only snapshot")
	}
	select {
	case <-old.Done():
		t.Fatal("rejected restore disconnected live guest")
	default:
	}
	p.record.State = "running"
	req.Name = "warm"
	if _, err := m.Snapshot(ctx, req); err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.Done():
	default:
		t.Fatal("old vsock not retired")
	}
	m.mu.Lock()
	waiting := p.warmStart && !p.record.GuestReady && p.record.State == "starting"
	m.mu.Unlock()
	if !waiting {
		t.Fatal("restore did not enter warm probe")
	}
	select {
	case <-s.bindingReady():
		t.Fatal("stale transport signalled readiness")
	case <-health:
		t.Fatal("probed before reconnect")
	default:
	}
	connect()
	select {
	case <-health:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for {
		m.mu.Lock()
		ready := p.record.GuestReady && p.record.State == "running" && p.readiness == nil
		m.mu.Unlock()
		if ready {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
}
