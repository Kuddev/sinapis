package daemon

import (
	"strings"
	"sync"
	"time"
)

// Windows ProcessPowerThrottling and priority-class ABI constants
// (processthreadsapi.h). Kept OS-independent so mask selection and fallback
// behavior can be unit-tested on any host platform.
const (
	winProcessPowerThrottlingInfoClass = 4
	winProcessPowerThrottlingVersion   = 1

	winPowerThrottlingExecutionSpeed        uint32 = 0x1
	winPowerThrottlingIgnoreTimerResolution uint32 = 0x4

	winNormalPriorityClass      uint32 = 0x00000020
	winAboveNormalPriorityClass uint32 = 0x00008000

	defaultInteractionGuardWindow = 3 * time.Second
)

// EngineLifecycleState models the ordered engine scheduling states (D09):
// Starting -> FirstDisplay -> Interactive/Running -> Paused -> Resumed -> Background -> HighLoad.
type EngineLifecycleState string

const (
	EngineStateStarting     EngineLifecycleState = "starting"
	EngineStateFirstDisplay EngineLifecycleState = "first_display"
	EngineStateInteractive  EngineLifecycleState = "interactive"
	EngineStateRunning      EngineLifecycleState = "running"
	EngineStatePaused       EngineLifecycleState = "paused"
	EngineStateResumed      EngineLifecycleState = "resumed"
	EngineStateBackground   EngineLifecycleState = "background"
	EngineStateHighLoad     EngineLifecycleState = "high_load"
)

// EngineAffinityAction describes what the lifecycle policy wants to do with CPU
// L3 locality affinity on a transition.
type EngineAffinityAction string

const (
	AffinityActionKeep   EngineAffinityAction = "keep"
	AffinityActionPinL3  EngineAffinityAction = "pin_l3"
	AffinityActionRevert EngineAffinityAction = "revert"
)

// PolicyStepKind identifies the ordering of power throttling, priority class,
// and CPU affinity mutations within a single transition.
type PolicyStepKind string

const (
	PolicyStepPowerThrottling PolicyStepKind = "power_throttling"
	PolicyStepPriority        PolicyStepKind = "priority"
	PolicyStepAffinity        PolicyStepKind = "affinity"
)

// EngineTransitionKey deduplicates repeated deliveries of the same lifecycle
// transition. When Generation > 0, identical or stale generations are ignored.
type EngineTransitionKey struct {
	State      EngineLifecycleState
	Generation uint64
}

// EnginePolicyPlan describes the target policy and mutation ordering for a
// lifecycle state.
type EnginePolicyPlan struct {
	State                       EngineLifecycleState
	PowerActive                 bool
	PriorityClass               uint32
	Affinity                    EngineAffinityAction
	Order                       []PolicyStepKind
	OpensGuardWindow            bool
	ClearsGuardWindow           bool
	GuardBlocksAffinity         bool
	GuardBlocksPowerAndPriority bool
}

// EnginePolicyOps abstracts the OS mutations invoked by EnginePolicyController
// so transitions, ordering, deduplication, and guard windows can be tested on
// any platform.
type EnginePolicyOps struct {
	SetPowerThrottling func(active bool) bool
	SetPriorityClass   func(class uint32) bool
	PinAffinity        func() (bool, error)
	RevertAffinity     func() error
}

// EnginePolicyOptions configures an EnginePolicyController instance.
type EnginePolicyOptions struct {
	PriorityOverride string
	GuardWindow      time.Duration
	Now              func() time.Time
	LocalityEnabled  bool
}

// EnginePolicyDecision records the exact outcome of a lifecycle transition.
type EnginePolicyDecision struct {
	Key                EngineTransitionKey
	Deduplicated       bool
	GuardActive        bool
	AffinitySuppressed bool
	PowerSuppressed    bool
	PrioritySuppressed bool
	AppliedPower       bool
	AppliedPriority    bool
	AppliedAffinity    bool
	EffectivePower     bool
	EffectivePriority  uint32
	EffectiveAffinity  EngineAffinityAction
	ExecutedOrder      []PolicyStepKind
	Reason             string
	AffinityErr        error
}

// enginePolicyPlanForState returns the deterministic power, priority, affinity,
// guard-window, and step-order plan for a lifecycle state.
//
// Activating/promoting states opt out of EcoQoS and raise priority BEFORE
// applying affinity so threads are eligible for performance cores first.
// Demoting states release affinity BEFORE lowering priority and clearing the
// EcoQoS override so background engines are not trapped on a narrow CCD.
func enginePolicyPlanForState(state EngineLifecycleState, priorityOverride string) (EnginePolicyPlan, bool) {
	activePriority := enginePriorityClass(true, priorityOverride)
	promoteOrder := []PolicyStepKind{PolicyStepPowerThrottling, PolicyStepPriority, PolicyStepAffinity}
	demoteOrder := []PolicyStepKind{PolicyStepAffinity, PolicyStepPriority, PolicyStepPowerThrottling}

	switch state {
	case EngineStateStarting:
		return EnginePolicyPlan{
			State:         state,
			PowerActive:   true,
			PriorityClass: activePriority,
			Affinity:      AffinityActionKeep,
			Order:         promoteOrder,
		}, true
	case EngineStateFirstDisplay:
		return EnginePolicyPlan{
			State:            state,
			PowerActive:      true,
			PriorityClass:    activePriority,
			Affinity:         AffinityActionPinL3,
			Order:            promoteOrder,
			OpensGuardWindow: true,
		}, true
	case EngineStateInteractive, EngineStateRunning:
		return EnginePolicyPlan{
			State:         state,
			PowerActive:   true,
			PriorityClass: activePriority,
			Affinity:      AffinityActionPinL3,
			Order:         promoteOrder,
		}, true
	case EngineStatePaused:
		return EnginePolicyPlan{
			State:             state,
			PowerActive:       false,
			PriorityClass:     winNormalPriorityClass,
			Affinity:          AffinityActionKeep,
			Order:             demoteOrder,
			ClearsGuardWindow: true,
		}, true
	case EngineStateResumed:
		return EnginePolicyPlan{
			State:            state,
			PowerActive:      true,
			PriorityClass:    activePriority,
			Affinity:         AffinityActionPinL3,
			Order:            promoteOrder,
			OpensGuardWindow: true,
		}, true
	case EngineStateBackground:
		return EnginePolicyPlan{
			State:                       state,
			PowerActive:                 false,
			PriorityClass:               winNormalPriorityClass,
			Affinity:                    AffinityActionRevert,
			Order:                       demoteOrder,
			GuardBlocksAffinity:         true,
			GuardBlocksPowerAndPriority: true,
		}, true
	case EngineStateHighLoad:
		return EnginePolicyPlan{
			State:               state,
			PowerActive:         true,
			PriorityClass:       activePriority,
			Affinity:            AffinityActionRevert,
			Order:               promoteOrder,
			GuardBlocksAffinity: true,
		}, true
	default:
		return EnginePolicyPlan{}, false
	}
}

// EnginePolicyController coordinates per-engine priority, power throttling, and
// L3 affinity across lifecycle transitions with transition deduplication and a
// first-interaction guard window to prevent affinity thrashing (D09).
type EnginePolicyController struct {
	mu                    sync.Mutex
	priorityOverride      string
	guardWindow           time.Duration
	now                   func() time.Time
	localityEnabled       bool
	ops                   EnginePolicyOps
	hasLastKey            bool
	lastKey               EngineTransitionKey
	lastGeneration        uint64
	lastSuppressedByGuard bool
	guardUntil            time.Time
	powerSet              bool
	powerActive           bool
	prioritySet           bool
	priorityClass         uint32
	affinityPinned        bool
}

func NewEnginePolicyController(opts EnginePolicyOptions, ops EnginePolicyOps) *EnginePolicyController {
	guard := opts.GuardWindow
	if guard <= 0 {
		guard = defaultInteractionGuardWindow
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &EnginePolicyController{
		priorityOverride: opts.PriorityOverride,
		guardWindow:      guard,
		now:              nowFn,
		localityEnabled:  opts.LocalityEnabled,
		ops:              ops,
	}
}

func (c *EnginePolicyController) SetLocalityEnabled(enabled bool) {
	c.mu.Lock()
	c.localityEnabled = enabled
	c.mu.Unlock()
}

func (c *EnginePolicyController) LastState() (EngineLifecycleState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasLastKey {
		return "", false
	}
	return c.lastKey.State, true
}

func (c *EnginePolicyController) GuardActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.guardUntil.IsZero() && c.now().Before(c.guardUntil)
}

func (c *EnginePolicyController) AffinityPinned() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.affinityPinned
}

func (c *EnginePolicyController) currentEffectiveAffinityLocked() EngineAffinityAction {
	if c.affinityPinned {
		return AffinityActionPinL3
	}
	return AffinityActionKeep
}

func (c *EnginePolicyController) ApplyTransition(key EngineTransitionKey) EnginePolicyDecision {
	c.mu.Lock()
	defer c.mu.Unlock()

	decision := EnginePolicyDecision{
		Key:               key,
		EffectivePower:    c.powerActive,
		EffectivePriority: c.priorityClass,
		EffectiveAffinity: c.currentEffectiveAffinityLocked(),
	}

	plan, ok := enginePolicyPlanForState(key.State, c.priorityOverride)
	if !ok {
		decision.Reason = "unknown lifecycle state"
		return decision
	}

	now := c.now()
	guardActive := !c.guardUntil.IsZero() && now.Before(c.guardUntil)
	decision.GuardActive = guardActive

	// Deduplicate identical transition keys and reject stale generations.
	if key.Generation > 0 {
		if c.hasLastKey && c.lastKey == key {
			decision.Deduplicated = true
			decision.Reason = "duplicate transition key"
			return decision
		}
		if key.Generation < c.lastGeneration {
			decision.Deduplicated = true
			decision.Reason = "stale transition generation"
			return decision
		}
	} else if c.hasLastKey && c.lastKey.State == key.State && (!c.lastSuppressedByGuard || guardActive) {
		decision.Deduplicated = true
		decision.Reason = "unchanged lifecycle state"
		return decision
	}

	if plan.ClearsGuardWindow {
		c.guardUntil = time.Time{}
		guardActive = false
		decision.GuardActive = false
	} else if plan.OpensGuardWindow {
		c.guardUntil = now.Add(c.guardWindow)
		guardActive = true
		decision.GuardActive = true
	}

	wantPower := plan.PowerActive
	wantPriority := plan.PriorityClass
	wantAffinity := plan.Affinity
	if !c.localityEnabled && wantAffinity == AffinityActionPinL3 {
		wantAffinity = AffinityActionKeep
	}

	if guardActive && plan.GuardBlocksAffinity && wantAffinity == AffinityActionRevert {
		decision.AffinitySuppressed = true
		wantAffinity = AffinityActionKeep
	}
	if guardActive && plan.GuardBlocksPowerAndPriority {
		decision.PowerSuppressed = true
		decision.PrioritySuppressed = true
	}

	needPower := !decision.PowerSuppressed && (!c.powerSet || c.powerActive != wantPower)
	needPriority := !decision.PrioritySuppressed && (!c.prioritySet || c.priorityClass != wantPriority)
	needAffinity := false
	switch wantAffinity {
	case AffinityActionPinL3:
		needAffinity = !c.affinityPinned
	case AffinityActionRevert:
		needAffinity = c.affinityPinned
	}

	for _, step := range plan.Order {
		switch step {
		case PolicyStepPowerThrottling:
			if !needPower {
				continue
			}
			decision.ExecutedOrder = append(decision.ExecutedOrder, step)
			if c.ops.SetPowerThrottling == nil || c.ops.SetPowerThrottling(wantPower) {
				c.powerSet = true
				c.powerActive = wantPower
				decision.AppliedPower = true
			}
		case PolicyStepPriority:
			if !needPriority {
				continue
			}
			decision.ExecutedOrder = append(decision.ExecutedOrder, step)
			if c.ops.SetPriorityClass == nil || c.ops.SetPriorityClass(wantPriority) {
				c.prioritySet = true
				c.priorityClass = wantPriority
				decision.AppliedPriority = true
			}
		case PolicyStepAffinity:
			if !needAffinity {
				continue
			}
			decision.ExecutedOrder = append(decision.ExecutedOrder, step)
			switch wantAffinity {
			case AffinityActionPinL3:
				if c.ops.PinAffinity != nil {
					applied, err := c.ops.PinAffinity()
					if err != nil {
						decision.AffinityErr = err
					}
					if applied {
						c.affinityPinned = true
						decision.AppliedAffinity = true
					}
				} else {
					c.affinityPinned = true
					decision.AppliedAffinity = true
				}
			case AffinityActionRevert:
				if c.ops.RevertAffinity != nil {
					if err := c.ops.RevertAffinity(); err != nil {
						decision.AffinityErr = err
					} else {
						c.affinityPinned = false
						decision.AppliedAffinity = true
					}
				} else {
					c.affinityPinned = false
					decision.AppliedAffinity = true
				}
			}
		}
	}

	c.hasLastKey = true
	c.lastKey = key
	if key.Generation > c.lastGeneration {
		c.lastGeneration = key.Generation
	}
	c.lastSuppressedByGuard = decision.AffinitySuppressed || decision.PowerSuppressed || decision.PrioritySuppressed

	decision.EffectivePower = c.powerActive
	decision.EffectivePriority = c.priorityClass
	decision.EffectiveAffinity = c.currentEffectiveAffinityLocked()

	switch {
	case decision.AffinityErr != nil:
		decision.Reason = "affinity operation failed"
	case decision.AffinitySuppressed || decision.PowerSuppressed || decision.PrioritySuppressed:
		decision.Reason = "interaction guard window active; suppressed low-priority/affinity flip"
	case len(decision.ExecutedOrder) == 0:
		decision.Reason = "policy already matches target state"
	default:
		decision.Reason = "applied lifecycle policy transition"
	}
	return decision
}

type winProcessPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

// enginePowerThrottlingStates returns the ordered Windows ProcessPowerThrottling
// requests to apply for an active or paused native engine.
//
// When active, we opt the background QEMU process out of Windows 11 EcoQoS
// efficiency-core throttling and coarse 15.6 ms timer resolution fallback so TCG
// translation threads stay on performance cores. Older Windows 10 kernels do not
// recognize IGNORE_TIMER_RESOLUTION, so we fall back to disabling only
// EXECUTION_SPEED if the combined mask is rejected.
//
// When paused, we clear our explicit overrides (ControlMask=0, StateMask=0) so
// Windows can schedule the idle process for power savings.
func enginePowerThrottlingStates(active bool) []winProcessPowerThrottlingState {
	if !active {
		return []winProcessPowerThrottlingState{{
			Version:     winProcessPowerThrottlingVersion,
			ControlMask: 0,
			StateMask:   0,
		}}
	}
	return []winProcessPowerThrottlingState{
		{
			Version:     winProcessPowerThrottlingVersion,
			ControlMask: winPowerThrottlingExecutionSpeed | winPowerThrottlingIgnoreTimerResolution,
			StateMask:   0,
		},
		{
			Version:     winProcessPowerThrottlingVersion,
			ControlMask: winPowerThrottlingExecutionSpeed,
			StateMask:   0,
		},
	}
}

func applyPowerThrottling(active bool, apply func(winProcessPowerThrottlingState) bool) bool {
	for _, state := range enginePowerThrottlingStates(active) {
		if apply(state) {
			return true
		}
	}
	return false
}

// enginePriorityClass selects ABOVE_NORMAL_PRIORITY_CLASS for running
// background QEMU engines on Windows so foreground apps do not starve TCG
// translation threads, while restoring NORMAL_PRIORITY_CLASS when paused or
// when SINAPIS_ENGINE_PRIORITY=normal is requested.
func enginePriorityClass(active bool, override string) uint32 {
	if !active || strings.EqualFold(strings.TrimSpace(override), "normal") {
		return winNormalPriorityClass
	}
	return winAboveNormalPriorityClass
}

func hasActiveEngine(active map[string]*process) bool {
	for _, p := range active {
		if p == nil || p.command == nil {
			continue
		}
		switch p.record.State {
		case "starting", "running", "stopping":
			return true
		}
	}
	return false
}

// syncDaemonPowerPolicyLocked toggles the daemon's own Windows 11 EcoQoS /
// timer-resolution throttling override so detached sinapisd frame forwarding,
// touch input, and vsock RPC do not suffer 15.6 ms timer coarsening while any
// engine is running, while restoring default power savings once idle.
func (m *Manager) syncDaemonPowerPolicyLocked() {
	want := hasActiveEngine(m.active)
	if want == m.daemonPowerActive {
		return
	}
	m.daemonPowerActive = want
	apply := m.applyDaemonPower
	if apply == nil {
		apply = setDaemonPowerPolicy
	}
	apply(want)
}
