package daemon

import "strings"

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
)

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
