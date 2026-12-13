package runtimeui

import (
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestMemoryBudgetRequiresConfirmedLiveEngine(t *testing.T) {
	r := vm.Record{Spec: vm.Spec{Engine: "sinapis-ios", System: "macos", Runtime: t.TempDir()}, MemoryBudget: vm.MemoryBudget{GuestGiB: 3, TCGTBSizeMiB: 384}}
	for _, state := range []string{"starting", "running", "paused", "stopping", "stopped", "failed", "unknown", "needs_attention"} {
		r.State = state
		want := vm.MemoryBudget{}
		switch state {
		case "starting", "running", "paused", "stopping":
			want = r.MemoryBudget
		}
		if d := device(r, true); d.MemoryBudget != want {
			t.Fatal(state, d.MemoryBudget)
		}
		if d := device(r, false); d.MemoryBudget != (vm.MemoryBudget{}) {
			t.Fatal("unconfirmed", state, d.MemoryBudget)
		}
	}
}
