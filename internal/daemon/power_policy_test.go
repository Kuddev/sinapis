package daemon

import (
	"os/exec"
	"slices"
	"testing"
	"unsafe"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestEnginePowerThrottlingPolicy(t *testing.T) {
	if got := unsafe.Sizeof(winProcessPowerThrottlingState{}); got != 12 {
		t.Fatalf("PROCESS_POWER_THROTTLING_STATE size = %d, want 12", got)
	}

	active := enginePowerThrottlingStates(true)
	if len(active) != 2 {
		t.Fatalf("active states = %+v, want 2 (combined + Win10 fallback)", active)
	}
	if active[0].Version != 1 || active[0].ControlMask != (winPowerThrottlingExecutionSpeed|winPowerThrottlingIgnoreTimerResolution) || active[0].StateMask != 0 {
		t.Fatalf("unexpected primary active state: %+v", active[0])
	}
	if active[1].Version != 1 || active[1].ControlMask != winPowerThrottlingExecutionSpeed || active[1].StateMask != 0 {
		t.Fatalf("unexpected fallback active state: %+v", active[1])
	}

	paused := enginePowerThrottlingStates(false)
	if len(paused) != 1 || paused[0].Version != 1 || paused[0].ControlMask != 0 || paused[0].StateMask != 0 {
		t.Fatalf("unexpected paused state: %+v", paused)
	}

	// Simulate Windows 10 rejecting IGNORE_TIMER_RESOLUTION on the first call
	// and succeeding on the EXECUTION_SPEED-only fallback.
	var seen []uint32
	ok := applyPowerThrottling(true, func(s winProcessPowerThrottlingState) bool {
		seen = append(seen, s.ControlMask)
		return s.ControlMask == winPowerThrottlingExecutionSpeed
	})
	if !ok || len(seen) != 2 {
		t.Fatalf("fallback failed: ok=%v seen=%x", ok, seen)
	}

	// Simulate Windows 11 accepting the combined mask on the first call.
	seen = nil
	ok = applyPowerThrottling(true, func(s winProcessPowerThrottlingState) bool {
		seen = append(seen, s.ControlMask)
		return true
	})
	if !ok || len(seen) != 1 || seen[0] != (winPowerThrottlingExecutionSpeed|winPowerThrottlingIgnoreTimerResolution) {
		t.Fatalf("primary mask did not short-circuit: ok=%v seen=%x", ok, seen)
	}

	if got := enginePriorityClass(true, ""); got != winAboveNormalPriorityClass {
		t.Fatalf("active default priority = 0x%x, want ABOVE_NORMAL (0x%x)", got, winAboveNormalPriorityClass)
	}
	if got := enginePriorityClass(true, "normal"); got != winNormalPriorityClass {
		t.Fatalf("active normal override = 0x%x, want NORMAL (0x%x)", got, winNormalPriorityClass)
	}
	if got := enginePriorityClass(false, ""); got != winNormalPriorityClass {
		t.Fatalf("paused priority = 0x%x, want NORMAL (0x%x)", got, winNormalPriorityClass)
	}
}

func TestManagerDaemonPowerPolicyTransitions(t *testing.T) {
	m := NewManager(t.TempDir())
	var transitions []bool
	m.applyDaemonPower = func(active bool) {
		transitions = append(transitions, active)
	}

	// Preparing placeholder without a spawned command does not opt out of EcoQoS.
	m.active["prep"] = &process{record: vm.Record{State: "starting"}}
	m.syncDaemonPowerPolicyLocked()
	if len(transitions) != 0 {
		t.Fatalf("unexpected transition for unspawned process: %v", transitions)
	}

	// First running engine opts the detached daemon out of EcoQoS.
	p1 := &process{command: &exec.Cmd{}, record: vm.Record{State: "starting"}}
	m.active["vm1"] = p1
	m.syncDaemonPowerPolicyLocked()

	// Second running engine keeps the override without duplicate syscalls.
	p2 := &process{command: &exec.Cmd{}, record: vm.Record{State: "running"}}
	m.active["vm2"] = p2
	m.syncDaemonPowerPolicyLocked()

	// Pausing one engine while another runs preserves active policy.
	p1.record.State = "paused"
	m.syncDaemonPowerPolicyLocked()

	// Pausing the last active engine restores default Windows power throttling.
	p2.record.State = "paused"
	m.syncDaemonPowerPolicyLocked()

	// Resuming an engine re-applies the active override.
	p1.record.State = "running"
	m.syncDaemonPowerPolicyLocked()

	// Stopping/failing the remaining engine restores power savings again.
	p1.record.State = "stopped"
	p2.record.State = "failed"
	m.syncDaemonPowerPolicyLocked()

	want := []bool{true, false, true, false}
	if !slices.Equal(transitions, want) {
		t.Fatalf("daemon power transitions = %v, want %v", transitions, want)
	}
}
