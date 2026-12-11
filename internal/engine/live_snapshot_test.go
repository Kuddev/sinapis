package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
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
	var seen []string
	ep := startMockSnapshotQMP(t, func(cmdLine string) (string, string) {
		seen = append(seen, cmdLine)
		if strings.Contains(cmdLine, "blocked") {
			return "Error: State blocked by non-migratable device 'apple-gfx'", ""
		}
		if strings.Contains(cmdLine, "missing") {
			return "Error: Could not find snapshot 'missing'", ""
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
	if err := SaveLiveSnapshot(ctx, ep, "blocked"); !errors.Is(err, ErrLiveSnapshotUnsupported) {
		t.Fatalf("expected ErrLiveSnapshotUnsupported, got %v", err)
	}
	if err := LoadLiveSnapshot(ctx, ep, "missing"); err == nil || errors.Is(err, ErrLiveSnapshotUnsupported) {
		t.Fatalf("expected regular error for missing snapshot, got %v", err)
	}
	if err := SaveLiveSnapshot(ctx, ep, "bad name; rm -rf"); err == nil {
		t.Fatal("accepted unsafe snapshot name")
	}
}
