package daemon

import (
	"errors"
	"os/exec"
	"slices"
	"testing"
	"time"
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

func TestEnginePolicyLifecycleOrderAndDeduplication(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	var events []string
	var powerCalls, prioCalls, pinCalls, revertCalls int

	ctrl := NewEnginePolicyController(
		EnginePolicyOptions{
			GuardWindow:     5 * time.Second,
			Now:             func() time.Time { return now },
			LocalityEnabled: true,
		},
		EnginePolicyOps{
			SetPowerThrottling: func(active bool) bool {
				powerCalls++
				if active {
					events = append(events, "power:active")
				} else {
					events = append(events, "power:idle")
				}
				return true
			},
			SetPriorityClass: func(class uint32) bool {
				prioCalls++
				if class == winAboveNormalPriorityClass {
					events = append(events, "prio:above_normal")
				} else {
					events = append(events, "prio:normal")
				}
				return true
			},
			PinAffinity: func() (bool, error) {
				pinCalls++
				events = append(events, "affinity:pin")
				return true, nil
			},
			RevertAffinity: func() error {
				revertCalls++
				events = append(events, "affinity:revert")
				return nil
			},
		},
	)

	// 1. Starting: opts out of EcoQoS then raises priority; does not pin L3 yet.
	d1 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateStarting, Generation: 1})
	if d1.Deduplicated || !d1.AppliedPower || !d1.AppliedPriority || d1.AppliedAffinity {
		t.Fatalf("unexpected Starting decision: %+v", d1)
	}
	wantOrder1 := []PolicyStepKind{PolicyStepPowerThrottling, PolicyStepPriority}
	if !slices.Equal(d1.ExecutedOrder, wantOrder1) {
		t.Fatalf("Starting order = %v, want %v", d1.ExecutedOrder, wantOrder1)
	}

	// Duplicate same-generation transition must be deduplicated with zero OS calls.
	d1Dup := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateStarting, Generation: 1})
	if !d1Dup.Deduplicated || powerCalls != 1 || prioCalls != 1 || pinCalls != 0 {
		t.Fatalf("duplicate Starting was not deduplicated: %+v calls=(%d,%d,%d)", d1Dup, powerCalls, prioCalls, pinCalls)
	}

	// 2. FirstDisplay: power & priority already active, so only pins L3 once and opens guard window.
	d2 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateFirstDisplay, Generation: 2})
	if d2.Deduplicated || d2.AppliedPower || d2.AppliedPriority || !d2.AppliedAffinity || !d2.GuardActive {
		t.Fatalf("unexpected FirstDisplay decision: %+v", d2)
	}
	if pinCalls != 1 {
		t.Fatalf("pinCalls = %d, want 1", pinCalls)
	}

	// Repeated Interactive/Running delivery does not re-apply power, priority, or affinity.
	d3 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateRunning, Generation: 3})
	if d3.AppliedPower || d3.AppliedPriority || d3.AppliedAffinity || len(d3.ExecutedOrder) != 0 {
		t.Fatalf("Running should be a no-op when already pinned and active: %+v", d3)
	}

	// Stale generation is ignored.
	dStale := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStatePaused, Generation: 2})
	if !dStale.Deduplicated {
		t.Fatalf("stale generation was not rejected: %+v", dStale)
	}

	// 3. Paused: clears guard window and lowers priority BEFORE clearing power throttling; keeps affinity untouched.
	d4 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStatePaused, Generation: 4})
	if d4.Deduplicated || d4.GuardActive || !d4.AppliedPriority || !d4.AppliedPower || d4.AppliedAffinity {
		t.Fatalf("unexpected Paused decision: %+v", d4)
	}
	wantPauseOrder := []PolicyStepKind{PolicyStepPriority, PolicyStepPowerThrottling}
	if !slices.Equal(d4.ExecutedOrder, wantPauseOrder) {
		t.Fatalf("Paused order = %v, want %v", d4.ExecutedOrder, wantPauseOrder)
	}

	// 4. Resumed: restores power then priority, opens guard window, does not re-pin already pinned affinity.
	d5 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateResumed, Generation: 5})
	if !d5.GuardActive || !d5.AppliedPower || !d5.AppliedPriority || d5.AppliedAffinity || pinCalls != 1 {
		t.Fatalf("unexpected Resumed decision: %+v pinCalls=%d", d5, pinCalls)
	}

	// 5. After guard window expires, Background demotes in strict order:
	// revert affinity -> lower priority -> release power throttling.
	now = now.Add(6 * time.Second)
	d6 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateBackground, Generation: 6})
	if d6.GuardActive || !d6.AppliedAffinity || !d6.AppliedPriority || !d6.AppliedPower {
		t.Fatalf("unexpected Background decision after guard expiry: %+v", d6)
	}
	wantBgOrder := []PolicyStepKind{PolicyStepAffinity, PolicyStepPriority, PolicyStepPowerThrottling}
	if !slices.Equal(d6.ExecutedOrder, wantBgOrder) {
		t.Fatalf("Background order = %v, want %v", d6.ExecutedOrder, wantBgOrder)
	}
	if revertCalls != 1 || ctrl.AffinityPinned() {
		t.Fatalf("expected single affinity revert, revertCalls=%d pinned=%v", revertCalls, ctrl.AffinityPinned())
	}

	// 6. Resumed again re-applies in strict promotion order: power -> priority -> affinity.
	d7 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateResumed, Generation: 7})
	wantResumeOrder := []PolicyStepKind{PolicyStepPowerThrottling, PolicyStepPriority, PolicyStepAffinity}
	if !slices.Equal(d7.ExecutedOrder, wantResumeOrder) {
		t.Fatalf("Resumed promote order = %v, want %v", d7.ExecutedOrder, wantResumeOrder)
	}

	// 7. HighLoad after guard window keeps power/priority high and reverts L3 affinity to widen cores.
	now = now.Add(6 * time.Second)
	d8 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateHighLoad, Generation: 8})
	if d8.AppliedPower || d8.AppliedPriority || !d8.AppliedAffinity || ctrl.AffinityPinned() {
		t.Fatalf("unexpected HighLoad decision: %+v pinned=%v", d8, ctrl.AffinityPinned())
	}
	if revertCalls != 2 {
		t.Fatalf("revertCalls = %d, want 2", revertCalls)
	}
	wantEvents := []string{
		"power:active", "prio:above_normal",
		"affinity:pin",
		"prio:normal", "power:idle",
		"power:active", "prio:above_normal",
		"affinity:revert", "prio:normal", "power:idle",
		"power:active", "prio:above_normal", "affinity:pin",
		"affinity:revert",
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}
}

func TestEnginePolicyFirstInteractionGuardPreventsThrashing(t *testing.T) {
	now := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	var pinCalls, revertCalls, powerCalls, prioCalls int

	ctrl := NewEnginePolicyController(
		EnginePolicyOptions{
			GuardWindow:     4 * time.Second,
			Now:             func() time.Time { return now },
			LocalityEnabled: true,
		},
		EnginePolicyOps{
			SetPowerThrottling: func(bool) bool { powerCalls++; return true },
			SetPriorityClass:   func(uint32) bool { prioCalls++; return true },
			PinAffinity:        func() (bool, error) { pinCalls++; return true, nil },
			RevertAffinity:     func() error { revertCalls++; return nil },
		},
	)

	// Enter FirstDisplay -> pins L3 and arms 4s guard window.
	d0 := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateFirstDisplay, Generation: 1})
	if !d0.GuardActive || !d0.AppliedAffinity || pinCalls != 1 {
		t.Fatalf("FirstDisplay failed: %+v", d0)
	}

	// 500ms later: Background signal arrives during first-interaction guard window.
	// Must be suppressed so priority/power/affinity do not thrash.
	now = now.Add(500 * time.Millisecond)
	dBg := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateBackground, Generation: 2})
	if !dBg.GuardActive || !dBg.AffinitySuppressed || !dBg.PowerSuppressed || !dBg.PrioritySuppressed {
		t.Fatalf("Background should be suppressed during guard window: %+v", dBg)
	}
	if revertCalls != 0 || powerCalls != 1 || prioCalls != 1 || !ctrl.AffinityPinned() {
		t.Fatalf("guard window failed to block Background mutation: pin=%d revert=%d power=%d prio=%d", pinCalls, revertCalls, powerCalls, prioCalls)
	}

	// 1s later: HighLoad also arrives inside the guard window -> affinity revert suppressed.
	now = now.Add(1 * time.Second)
	dHL := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateHighLoad, Generation: 3})
	if !dHL.GuardActive || !dHL.AffinitySuppressed || revertCalls != 0 || !ctrl.AffinityPinned() {
		t.Fatalf("HighLoad affinity flip should be suppressed during guard window: %+v", dHL)
	}

	// Without explicit generation, repeated Background while guard is active deduplicates cleanly,
	// then once the guard expires the same Background state is allowed to execute.
	dBgNoGen := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateBackground})
	if !dBgNoGen.AffinitySuppressed || revertCalls != 0 {
		t.Fatalf("ungenerated Background during guard should stay suppressed: %+v", dBgNoGen)
	}
	dBgNoGenDup := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateBackground})
	if !dBgNoGenDup.Deduplicated {
		t.Fatalf("repeated Background during guard should deduplicate: %+v", dBgNoGenDup)
	}

	// Advance past guard window: Background now applies and reverts affinity once.
	now = now.Add(3 * time.Second)
	dBgAfter := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateBackground})
	if dBgAfter.Deduplicated || dBgAfter.GuardActive || !dBgAfter.AppliedAffinity || revertCalls != 1 || ctrl.AffinityPinned() {
		t.Fatalf("Background after guard expiry should revert affinity: %+v revertCalls=%d", dBgAfter, revertCalls)
	}
}

func TestEnginePolicyPropagatesAffinityRestoreError(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	restoreFail := &AffinityRestoreError{
		PID:          9001,
		CreationTime: 123456,
		OriginalMask: 0xffffffff,
		AppliedMask:  0xffff0000,
		Stage:        "set_affinity_mask",
		Cause:        errors.New("injected restore error"),
	}

	ctrl := NewEnginePolicyController(
		EnginePolicyOptions{
			GuardWindow:     time.Second,
			Now:             func() time.Time { return now },
			LocalityEnabled: true,
		},
		EnginePolicyOps{
			PinAffinity:    func() (bool, error) { return true, nil },
			RevertAffinity: func() error { return restoreFail },
		},
	)

	ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateFirstDisplay, Generation: 1})
	now = now.Add(2 * time.Second)
	d := ctrl.ApplyTransition(EngineTransitionKey{State: EngineStateBackground, Generation: 2})
	if !errors.Is(d.AffinityErr, restoreFail) {
		t.Fatalf("expected restore error propagated, got %v", d.AffinityErr)
	}
	if !ctrl.AffinityPinned() {
		t.Fatal("failed affinity revert must keep affinityPinned=true so state stays truthful")
	}
}
