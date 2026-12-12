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
	if _, err := snapshot("list", "", true); err == nil {
		t.Fatal("concurrent control operation allowed")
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
	if list := result.([]vm.SnapshotRecord); len(list) != 1 || !list[0].Live || list[0].Name != "warm" || list[0].VMStateBytes != 123 {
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
