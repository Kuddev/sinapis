//go:build windows

package daemon

import (
	"os"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const winProcessStillActive uint32 = 259 // STILL_ACTIVE (STATUS_PENDING)

var procSetProcessInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessInformation")

type enginePolicyEntry struct {
	pid          uint32
	creationTime uint64
	child        atomic.Pointer[os.Process]
	guestCPUs    atomic.Int32
	controller   *EnginePolicyController
	lease        *LocalityLease
}

var (
	enginePoliciesMu sync.Mutex
	enginePolicies   = map[uint32]*enginePolicyEntry{}
)

func queryWinProcessCreationAndActive(h windows.Handle) (uint64, bool) {
	if h == 0 {
		return 0, false
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != winProcessStillActive {
		return 0, false
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	ct := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	if ct == 0 {
		return 0, false
	}
	return ct, true
}

func getOrCreateEnginePolicyEntry(child *os.Process) (*enginePolicyEntry, bool) {
	if child == nil || child.Pid <= 0 || child.Pid == os.Getpid() {
		return nil, false
	}
	// Serialize identity lookup and insertion with job release. A detached
	// caller must not repopulate a controller after its process has exited.
	enginePoliciesMu.Lock()
	defer enginePoliciesMu.Unlock()
	var (
		creationTime uint64
		alive        bool
	)
	if err := child.WithHandle(func(handle uintptr) {
		creationTime, alive = queryWinProcessCreationAndActive(windows.Handle(handle))
	}); err != nil || !alive {
		return nil, false
	}

	pid := uint32(child.Pid)
	existing := enginePolicies[pid]
	if existing != nil && existing.creationTime == creationTime {
		return existing, true
	}
	if existing != nil {
		// Stale entry from an earlier process whose PID was recycled: retire
		// and close the old handle without ever modifying the new process's affinity.
		retirePolicyLocked(existing)
	}

	entry := &enginePolicyEntry{
		pid:          pid,
		creationTime: creationTime,
	}
	entry.child.Store(child)
	entry.controller = NewEnginePolicyController(
		EnginePolicyOptions{
			PriorityOverride: os.Getenv("SINAPIS_ENGINE_PRIORITY"),
		},
		EnginePolicyOps{
			SetPowerThrottling: func(active bool) bool {
				proc := entry.child.Load()
				if proc == nil {
					return false
				}
				applied := false
				_ = proc.WithHandle(func(handle uintptr) {
					h := windows.Handle(handle)
					if ct, ok := queryWinProcessCreationAndActive(h); !ok || ct != entry.creationTime {
						return
					}
					applied = applyWindowsPowerPolicy(h, active)
				})
				return applied
			},
			SetPriorityClass: func(class uint32) bool {
				proc := entry.child.Load()
				if proc == nil {
					return false
				}
				applied := false
				_ = proc.WithHandle(func(handle uintptr) {
					h := windows.Handle(handle)
					if ct, ok := queryWinProcessCreationAndActive(h); !ok || ct != entry.creationTime {
						return
					}
					applied = windows.SetPriorityClass(h, class) == nil
				})
				return applied
			},
			PinAffinity: func() (bool, error) {
				proc := entry.child.Load()
				if proc == nil {
					return false, nil
				}
				lease, err := applyIOSLocalityForCPUs(proc, int(entry.guestCPUs.Load()))
				if lease != nil {
					if entry.lease != nil && entry.lease != lease {
						_ = entry.lease.Close()
					}
					entry.lease = lease
					storeIOSLocalityLease(lease)
				}
				if err != nil {
					return false, err
				}
				return lease != nil && lease.State().Applied, nil
			},
			RevertAffinity: func() error {
				if entry.lease == nil {
					return nil
				}
				if err := entry.lease.Revert(); err != nil {
					return err
				}
				entry.lease = nil
				return nil
			},
		},
	)
	enginePolicies[pid] = entry
	return entry, true
}

func applyEngineLifecyclePolicy(child *os.Process, key EngineTransitionKey) EnginePolicyDecision {
	entry, ok := getOrCreateEnginePolicyEntry(child)
	if !ok {
		return EnginePolicyDecision{
			Key:    key,
			Reason: "target engine process unavailable or exited",
		}
	}
	return entry.controller.ApplyTransition(key)
}

func notifyEngineFirstDisplay(child *os.Process) bool {
	return notifyEngineFirstDisplayForCPUs(child, 0)
}

func notifyEngineFirstDisplayForCPUs(child *os.Process, guestCPUs int) bool {
	entry, ok := getOrCreateEnginePolicyEntry(child)
	if !ok {
		return false
	}
	if guestCPUs > 0 {
		entry.guestCPUs.Store(int32(guestCPUs))
	}
	entry.controller.SetLocalityEnabled(true)
	entry.controller.ApplyTransition(EngineTransitionKey{State: EngineStateFirstDisplay})
	return true
}

// Caller holds enginePoliciesMu. Wait out any in-flight transition before
// detaching the child. Later callbacks on the retired controller see nil.
func retirePolicyLocked(entry *enginePolicyEntry) {
	entry.controller.mu.Lock()
	defer entry.controller.mu.Unlock()
	entry.child.Store(nil)
	delete(enginePolicies, entry.pid)
	if entry.lease != nil {
		_ = entry.lease.Close()
		entry.lease = nil
	}
	releaseIOSLocality(int(entry.pid))
}

func releaseOwnedEnginePolicy(child *os.Process) {
	if child == nil || child.Pid <= 0 {
		return
	}
	enginePoliciesMu.Lock()
	defer enginePoliciesMu.Unlock()
	if entry := enginePolicies[uint32(child.Pid)]; entry != nil && entry.child.Load() == child {
		retirePolicyLocked(entry)
	}
}

func releaseEnginePolicyController(pid int) {
	if pid <= 0 {
		return
	}
	enginePoliciesMu.Lock()
	defer enginePoliciesMu.Unlock()
	if entry := enginePolicies[uint32(pid)]; entry != nil {
		retirePolicyLocked(entry)
	}
}

func setEngineBackgroundPolicy(child *os.Process, background bool) EnginePolicyDecision {
	state := EngineStateResumed
	if background {
		state = EngineStateBackground
	}
	return applyEngineLifecyclePolicy(child, EngineTransitionKey{State: state})
}

func setEngineHighLoadPolicy(child *os.Process, highLoad bool) EnginePolicyDecision {
	state := EngineStateRunning
	if highLoad {
		state = EngineStateHighLoad
	}
	return applyEngineLifecyclePolicy(child, EngineTransitionKey{State: state})
}

func setEnginePowerPolicy(child *os.Process, active bool) {
	entry, ok := getOrCreateEnginePolicyEntry(child)
	if !ok {
		return
	}
	var state EngineLifecycleState
	if !active {
		state = EngineStatePaused
	} else {
		last, hasLast := entry.controller.LastState()
		switch {
		case !hasLast:
			state = EngineStateStarting
		case last == EngineStatePaused || last == EngineStateBackground:
			state = EngineStateResumed
		default:
			state = last
		}
	}
	entry.controller.ApplyTransition(EngineTransitionKey{State: state})
}

func setDaemonPowerPolicy(active bool) {
	applyWindowsPowerPolicy(windows.CurrentProcess(), active)
}

func applyWindowsPowerPolicy(handle windows.Handle, active bool) bool {
	if handle == 0 || procSetProcessInformation.Find() != nil {
		return false
	}
	return applyPowerThrottling(active, func(state winProcessPowerThrottlingState) bool {
		r1, _, _ := procSetProcessInformation.Call(
			uintptr(handle),
			uintptr(winProcessPowerThrottlingInfoClass),
			uintptr(unsafe.Pointer(&state)),
			unsafe.Sizeof(state),
		)
		return r1 != 0
	})
}
