package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func startMockSnapshotQMP(t *testing.T, handler func(cmdLine string) (string, string)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				enc := json.NewEncoder(c)
				_ = enc.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{"qemu": map[string]int{"major": 9, "minor": 2, "micro": 0}}}})
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req struct {
						Execute   string         `json:"execute"`
						ID        uint64         `json:"id"`
						Arguments map[string]any `json:"arguments"`
					}
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						return
					}
					if req.Execute == "qmp_capabilities" {
						_ = enc.Encode(map[string]any{"id": req.ID, "return": map[string]any{}})
						continue
					}
					if req.Execute == "human-monitor-command" {
						line, _ := req.Arguments["command-line"].(string)
						out, errMsg := handler(line)
						if errMsg != "" {
							_ = enc.Encode(map[string]any{"id": req.ID, "error": map[string]string{"class": "GenericError", "desc": errMsg}})
						} else {
							_ = enc.Encode(map[string]any{"id": req.ID, "return": out})
						}
					}
				}
			}(conn)
		}
	}()
	return "tcp://" + ln.Addr().String()
}

func TestLiveSnapshotSaveLoadDeleteAndBlockerFallback(t *testing.T) {
	ep := startMockSnapshotQMP(t, func(cmdLine string) (string, string) {
		if strings.Contains(cmdLine, "blocked") {
			return "Error: State blocked by non-migratable device 'apple-sep'", ""
		}
		if strings.Contains(cmdLine, "rawdisk") {
			return "No block device can accept snapshots", ""
		}
		if strings.Contains(cmdLine, "missing") {
			return "Snapshot 'missing' does not exist", ""
		}
		if strings.Contains(cmdLine, "warnonly") {
			return "Warning: clock drift adjusted", ""
		}
		return "", ""
	})

	ctx := context.Background()
	if err := SaveLiveSnapshot(ctx, ep, "warm-boot-1"); err != nil {
		t.Fatalf("SaveLiveSnapshot: %v", err)
	}
	if err := LoadLiveSnapshot(ctx, ep, "warm-boot-1"); err != nil {
		t.Fatalf("LoadLiveSnapshot: %v", err)
	}
	if err := DeleteLiveSnapshot(ctx, ep, "warm-boot-1"); err != nil {
		t.Fatalf("DeleteLiveSnapshot: %v", err)
	}
	if err := SaveLiveSnapshot(ctx, ep, "warnonly"); err != nil {
		t.Fatalf("SaveLiveSnapshot warn-only should succeed: %v", err)
	}
	if err := SaveLiveSnapshot(ctx, ep, "blocked"); !errors.Is(err, ErrLiveSnapshotUnsupported) {
		t.Fatalf("expected ErrLiveSnapshotUnsupported for non-migratable device, got %v", err)
	}
	if err := SaveLiveSnapshot(ctx, ep, "rawdisk"); !errors.Is(err, ErrLiveSnapshotUnsupported) {
		t.Fatalf("expected ErrLiveSnapshotUnsupported for raw disk, got %v", err)
	}
	if err := LoadLiveSnapshot(ctx, ep, "missing"); err == nil || errors.Is(err, ErrLiveSnapshotUnsupported) {
		t.Fatalf("expected regular error for missing snapshot without Error prefix, got %v", err)
	}
	if err := SaveLiveSnapshot(ctx, ep, "bad name; rm -rf"); err == nil {
		t.Fatal("accepted unsafe snapshot name")
	}
}

func TestGuestWarmInventory(t *testing.T) {
	const state = `{"inserted":{"image":{"snapshots":[{"name":"sinapis-warm-2","vm-state-size":99,"date-sec":42}]}}}`
	const disk = `{"inserted":{"image":{"snapshots":[{"name":"sinapis-warm-2","date-sec":42}]}}}`
	for _, profile := range []vm.GuestProfileID{vm.MacOSARM64, vm.IOSARM64} {
		for _, tc := range []struct {
			second string
			want   int64
		}{
			{disk, 99}, {`{"inserted":{"ro":true}}`, 99}, {`{"inserted":{}}`, 0}, {state, 0}, {strings.Replace(disk, "42", "43", 1), 0},
		} {
			list, err := snapshotInventory([]byte("["+state+","+tc.second+"]"), profile)
			if err != nil || len(list) != 1 || list[0].VMStateBytes != tc.want || list[0].Profile != profile || list[0].WarmSlot != 2 || !list[0].Live {
				t.Fatal(list, err)
			}
		}
	}
}
