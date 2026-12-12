package daemon

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestPostStopReclaim(t *testing.T) {
	for _, mode := range []string{"off", "failed", "paused", "running", "stopping", "quick-start", "interrupt", "complete", "macos"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SINAPIS_AUTO_COMPACT", "1")
			if mode == "off" {
				t.Setenv("SINAPIS_AUTO_COMPACT", "")
			}
			m := NewManager(t.TempDir())
			system := "ios"
			if mode == "macos" {
				system = "macos"
			}
			spec, err := m.library.Create(vm.Spec{System: system, Name: "test", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			p := &process{record: vm.Record{Spec: spec, State: "stopped"}}
			m.active[spec.ID] = p
			switch mode {
			case "failed", "paused", "running", "stopping":
				p.record.State = mode
			}
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				compact := func(ctx context.Context, dir string, opts vm.SnapshotOptions) (vm.CompactResult, error) {
					calls++
					if _, ok := ctx.Deadline(); !ok || dir != spec.Directory || opts.RuntimeDir != spec.Runtime || opts.Profile != spec.NativeGuestID() {
						t.Error("wrong target or no deadline")
					}
					if mode == "interrupt" {
						<-ctx.Done()
						return vm.CompactResult{}, ctx.Err()
					}
					return vm.CompactResult{BeforeBytes: 500, AfterBytes: 300, Replaced: true}, nil
				}
				m.mu.Lock()
				m.scheduleReclaim(p, compact)
				m.scheduleReclaim(p, compact)
				m.mu.Unlock()
				if mode == "off" || p.record.State != "stopped" {
					if p.reclaim != nil {
						t.Fatal("unexpected reclaim")
					}
					return
				}
				if _, err := m.Snapshot(t.Context(), uiapi.Request{Action: "snapshot.list", ID: spec.ID}); err != nil {
					t.Fatal(err)
				}
				if mode != "quick-start" {
					time.Sleep(reclaimDelay + time.Second)
					synctest.Wait()
				}
				m.mu.Lock()
				err := m.interruptReclaim(t.Context(), p)
				m.mu.Unlock()
				if err != nil || p.reclaim != nil || calls != map[string]int{"interrupt": 1, "complete": 1, "macos": 1}[mode] || strings.Contains(p.record.Detail, "200") != (mode == "complete" || mode == "macos") {
					t.Fatal(err, calls, p.record.Detail)
				}
			})
		})
	}
}
