//go:build !windows || !amd64

package daemon

import (
	"errors"
	"fmt"
	"os"
)

var (
	// ErrAffinityProcessExited indicates that the target process has exited.
	ErrAffinityProcessExited = errors.New("affinity target process has exited")
	// ErrAffinityPIDReused indicates that the PID/handle no longer matches the
	// originally recorded process instance.
	ErrAffinityPIDReused = errors.New("affinity target PID reused or creation time mismatch")
)

// LocalityCriteria captures the platform and topology applicability conditions
// for single-L3 affinity pinning (D07).
type LocalityCriteria struct {
	MinL3Domains         int
	MinPhysicalCores     int
	ExpectedL3CacheBytes uint32
	RequireSymmetricL3   bool
	RequireSingleGroup   bool
	RequireUniformSMT    bool
	AvoidCPU0            bool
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
// identity, and decision rationale for an L3 affinity policy evaluation.
type LocalityState struct {
	PID                 uint32
	CreationTime        uint64
	EnvSetting          string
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

func applyIOSLocality(child *os.Process) (*LocalityLease, error) {
	var pid uint32
	if child != nil && child.Pid > 0 {
		pid = uint32(child.Pid)
	}
	return &LocalityLease{
		state: LocalityState{
			PID:          pid,
			EnvSetting:   os.Getenv("SINAPIS_ENGINE_LOCALITY"),
			Criteria:     defaultIOSLocalityCriteria(),
			PolicyReason: "L3 locality affinity unsupported on this platform; keeping system scheduler",
		},
	}, nil
}

func storeIOSLocalityLease(*LocalityLease) {}

func lookupIOSLocality(int) *LocalityLease { return nil }

func revertIOSLocality(int) error { return nil }

func releaseIOSLocality(int) {}

func setIOSLocality(*os.Process) {}
