//go:build !windows || !amd64

package daemon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

var (
	// ErrAffinityProcessExited indicates that the target process has exited.
	ErrAffinityProcessExited = errors.New("affinity target process has exited")
	// ErrAffinityPIDReused indicates that the PID/handle no longer matches the
	// originally recorded process instance.
	ErrAffinityPIDReused = errors.New("affinity target PID reused or creation time mismatch")
)

// LocalityMode identifies the selected host CPU affinity strategy for an iOS
// TCG engine process.
type LocalityMode string

const (
	LocalityModeNone         LocalityMode = "none"
	LocalityModeExplicit     LocalityMode = "explicit"
	LocalityModeMultiL3      LocalityMode = "multi_l3"
	LocalityModeHybridPCore  LocalityMode = "hybrid_pcore"
	LocalityModeHybridTiered LocalityMode = "hybrid_tiered"
)

// IOSAffinityPlan captures the pre-launch CPU affinity decision for a native
// iOS TCG engine.
type IOSAffinityPlan struct {
	Mode                  LocalityMode
	GuestCPUs             int
	InjectTieredEnv       bool
	ClearTieredEnv        bool
	EnableProcessLocality bool
	CandidateMask         uintptr
	PCores                int
	PLogicalCPUs          int
	PolicyReason          string
}

// LocalityCriteria captures the platform and topology applicability conditions
// for single-L3 or hybrid P-core affinity pinning (D07).
type LocalityCriteria struct {
	MinL3Domains         int
	MinPhysicalCores     int
	ExpectedL3CacheBytes uint32
	RequireSymmetricL3   bool
	RequireSingleGroup   bool
	RequireUniformSMT    bool
	AvoidCPU0            bool
	GuestCPUs            int
}

func defaultIOSLocalityCriteria() LocalityCriteria {
	return LocalityCriteria{
		MinL3Domains:         2,
		MinPhysicalCores:     4,
		ExpectedL3CacheBytes: 32 << 20,
		RequireSymmetricL3:   true,
		RequireSingleGroup:   true,
		RequireUniformSMT:    true,
		AvoidCPU0:            true,
	}
}

// LocalityState exposes the explicit applicability conditions, masks, process
// identity, and decision rationale for an L3/hybrid affinity policy evaluation.
type LocalityState struct {
	PID                 uint32
	CreationTime        uint64
	EnvSetting          string
	Mode                LocalityMode
	GuestCPUs           int
	HybridTopology      bool
	PCores              int
	PLogicalCPUs        int
	TieredRequested     bool
	Criteria            LocalityCriteria
	ProcessorGroupCount uint32
	TotalPhysicalCores  int
	TotalLogicalCPUs    int
	L3DomainCount       int
	ReachableL3Domains  int
	CandidateCoreCount  int
	SystemMask          uintptr
	AllowedMask         uintptr
	OriginalMask        uintptr
	RequestedMask       uintptr
	CandidateMask       uintptr
	AppliedMask         uintptr
	Applied             bool
	Reverted            bool
	PolicyReason        string
}

// AffinityIdentityError reports a refused affinity operation due to process exit
// or PID reuse.
type AffinityIdentityError struct {
	Operation            string
	ExpectedPID          uint32
	ActualPID            uint32
	ExpectedCreationTime uint64
	ActualCreationTime   uint64
	ExitCode             uint32
	Cause                error
}

func (e *AffinityIdentityError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("affinity %s blocked for pid %d (actual pid %d, expected creation %d, actual creation %d, exit code %d): %v",
		e.Operation, e.ExpectedPID, e.ActualPID, e.ExpectedCreationTime, e.ActualCreationTime, e.ExitCode, e.Cause)
}

func (e *AffinityIdentityError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// AffinityRestoreError reports an explicit failure when reverting process
// affinity back to OriginalMask.
type AffinityRestoreError struct {
	PID          uint32
	CreationTime uint64
	OriginalMask uintptr
	AppliedMask  uintptr
	Stage        string
	Cause        error
}

func (e *AffinityRestoreError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("restore affinity mask 0x%x (from 0x%x) for pid %d (creation %d) failed at %s: %v",
		e.OriginalMask, e.AppliedMask, e.PID, e.CreationTime, e.Stage, e.Cause)
}

func (e *AffinityRestoreError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// LocalityLease holds the non-Windows/non-amd64 no-op locality state.
type LocalityLease struct {
	state LocalityState
}

func (l *LocalityLease) State() LocalityState {
	if l == nil {
		return LocalityState{}
	}
	return l.state
}

func (l *LocalityLease) Revert() error { return nil }

func (l *LocalityLease) Close() error { return nil }

func planIOSLaunchAffinity(cmd *exec.Cmd, specCPUs int) IOSAffinityPlan {
	var args []string
	if cmd != nil {
		args = cmd.Args
	}
	return IOSAffinityPlan{
		Mode:         LocalityModeNone,
		GuestCPUs:    effectiveCommandCPUs(specCPUs, args),
		PolicyReason: "L3/hybrid locality affinity unsupported on this platform; keeping system scheduler",
	}
}

func applyIOSLocality(child *os.Process) (*LocalityLease, error) {
	return applyIOSLocalityForCPUs(child, 0)
}

func applyIOSLocalityForCPUs(child *os.Process, guestCPUs int) (*LocalityLease, error) {
	var pid uint32
	if child != nil && child.Pid > 0 {
		pid = uint32(child.Pid)
	}
	criteria := defaultIOSLocalityCriteria()
	criteria.GuestCPUs = guestCPUs
	return &LocalityLease{
		state: LocalityState{
			PID:          pid,
			EnvSetting:   os.Getenv("SINAPIS_ENGINE_LOCALITY"),
			Mode:         LocalityModeNone,
			GuestCPUs:    guestCPUs,
			Criteria:     criteria,
			PolicyReason: "L3/hybrid locality affinity unsupported on this platform; keeping system scheduler",
		},
	}, nil
}

func storeIOSLocalityLease(*LocalityLease) {}

func lookupIOSLocality(int) *LocalityLease { return nil }

func revertIOSLocality(int) error { return nil }

func recordIOSLocalityPlanEnv(int, IOSAffinityPlan) {}

func releaseIOSLocality(int) {}

func setIOSLocality(*os.Process) {}

func setIOSLocalityForCPUs(*os.Process, int) {}
