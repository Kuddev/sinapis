//go:build !windows

package daemon

import "os"

func setEnginePowerPolicy(*os.Process, bool) {}

func setDaemonPowerPolicy(bool) {}

func applyEngineLifecyclePolicy(_ *os.Process, key EngineTransitionKey) EnginePolicyDecision {
	return EnginePolicyDecision{
		Key:    key,
		Reason: "engine power policy unsupported on this platform",
	}
}

func notifyEngineFirstDisplay(*os.Process) bool { return false }

func notifyEngineFirstDisplayForCPUs(*os.Process, int) bool { return false }

func releaseOwnedEnginePolicy(*os.Process) {}

func releaseEnginePolicyController(int) {}

func setEngineBackgroundPolicy(_ *os.Process, background bool) EnginePolicyDecision {
	state := EngineStateResumed
	if background {
		state = EngineStateBackground
	}
	return EnginePolicyDecision{
		Key:    EngineTransitionKey{State: state},
		Reason: "engine power policy unsupported on this platform",
	}
}

func setEngineHighLoadPolicy(_ *os.Process, highLoad bool) EnginePolicyDecision {
	state := EngineStateRunning
	if highLoad {
		state = EngineStateHighLoad
	}
	return EnginePolicyDecision{
		Key:    EngineTransitionKey{State: state},
		Reason: "engine power policy unsupported on this platform",
	}
}
