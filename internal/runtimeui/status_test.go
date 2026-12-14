package runtimeui

import (
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestNativeBridgeBelongsToConfirmedEngine(t *testing.T) {
	r := vm.Record{Spec: vm.Spec{Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir(), Endpoint: "http://127.0.0.1:42123"}}
	for _, state := range []string{"starting", "running", "paused", "stopping", "stopped", "failed", "unknown", "needs_attention"} {
		r.State = state
		want := ""
		switch state {
		case "starting", "running", "paused":
			want = r.Endpoint
		}
		if d := device(r, true); d.Endpoint != want {
			t.Errorf("%s endpoint %q, want %q", state, d.Endpoint, want)
		}
		if d := device(r, false); d.Endpoint != "" {
			t.Errorf("unconfirmed %s exposed %q", state, d.Endpoint)
		}
	}
	r.State, r.Endpoint = "starting", ""
	if d := device(r, true); d.Endpoint != "" {
		t.Errorf("invented a bridge before binding: %q", d.Endpoint)
	}
}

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
