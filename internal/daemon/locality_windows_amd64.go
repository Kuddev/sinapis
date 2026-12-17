//go:build windows && amd64

package daemon

import (
	"errors"
	"fmt"
	"math/bits"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winStillActive           uint32  = 259 // STILL_ACTIVE (STATUS_PENDING)
	winErrInsufficientBuffer uintptr = 122 // ERROR_INSUFFICIENT_BUFFER
)

var (
	// ErrAffinityProcessExited indicates that the target process is no longer
	// running (exit code != STILL_ACTIVE) when checking before switch/restore.
	ErrAffinityProcessExited = errors.New("affinity target process has exited")
	// ErrAffinityPIDReused indicates that the PID/handle no longer refers to the
	// originally recorded process instance (PID or CreationTime mismatch).
	ErrAffinityPIDReused = errors.New("affinity target PID reused or creation time mismatch")
)

var (
	localityKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procGetActiveProcessorGroupCount   = localityKernel32.NewProc("GetActiveProcessorGroupCount")
	procGetLogicalProcessorInformation = localityKernel32.NewProc("GetLogicalProcessorInformation")
	procGetProcessAffinityMask         = localityKernel32.NewProc("GetProcessAffinityMask")
	procSetProcessAffinityMask         = localityKernel32.NewProc("SetProcessAffinityMask")
	procGetProcessId                   = localityKernel32.NewProc("GetProcessId")
)

// SYSTEM_LOGICAL_PROCESSOR_INFORMATION on Win64. The union is 16 bytes,
// starting with CACHE_DESCRIPTOR for RelationCache.
type processorInfo struct {
	mask      uintptr
	relation  uint32
	_         uint32
	level     byte
	_         [3]byte
	cacheSize uint32
	cacheType uint32
	_         uint32
}

// LocalityCriteria captures the explicit platform and topology applicability
// conditions required before narrowing an engine process to a single L3 cache
// domain (D07).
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
// identity, and decision rationale for an L3 affinity policy evaluation (D07/D08).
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

// AffinityIdentityError reports that pre-switch or pre-restore identity
// verification refused to write a process affinity mask because the process
// exited or its PID was reused by another process (D08).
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

// AffinityRestoreError is returned by LocalityLease.Revert when restoring the
// original process affinity mask fails, allowing callers to report restoration
// failures independently without swallowing errors (D08).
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

type localityEnvMode int

const (
	localityEnvAuto localityEnvMode = iota
	localityEnvDisabled
	localityEnvExplicit
	localityEnvInvalid
)

func parseLocalityEnv(raw string) (localityEnvMode, uintptr, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return localityEnvAuto, 0, "auto"
	}
	switch strings.ToLower(trimmed) {
	case "off", "disable", "disabled", "none", "false", "0", "default":
		return localityEnvDisabled, 0, "disabled by SINAPIS_ENGINE_LOCALITY=" + trimmed
	}
	mask, err := strconv.ParseUint(trimmed, 0, 64)
	if err == nil && mask != 0 {
		return localityEnvExplicit, uintptr(mask), "explicit mask from SINAPIS_ENGINE_LOCALITY"
	}
	return localityEnvInvalid, 0, "unrecognized SINAPIS_ENGINE_LOCALITY=" + trimmed + "; keeping system scheduler"
}

type l3DomainInfo struct {
	mask      uintptr
	cacheSize uint32
}

// selectIOSLocality evaluates the processor topology and allowed process
// affinity mask against explicit LocalityCriteria. It only selects a candidate
// mask strictly contained within (allowed & system); if the platform topology
// does not match, has a single L3 domain, or has insufficient cores in the
// allowed intersection, CandidateMask is 0 and PolicyReason explains why.
func selectIOSLocality(info []processorInfo, allowed, system uintptr, criteria LocalityCriteria) LocalityState {
	state := LocalityState{
		Criteria:     criteria,
		SystemMask:   system,
		AllowedMask:  allowed,
		OriginalMask: allowed,
	}
	if criteria.MinL3Domains <= 0 {
		criteria.MinL3Domains = 2
		state.Criteria.MinL3Domains = 2
	}
	if criteria.MinPhysicalCores <= 0 {
		criteria.MinPhysicalCores = 1
		state.Criteria.MinPhysicalCores = 1
	}

	effectiveAllowed := allowed & system
	if system == 0 || effectiveAllowed == 0 {
		state.PolicyReason = "empty system or allowed affinity mask; keeping system scheduler"
		return state
	}
	state.AllowedMask = effectiveAllowed
	state.TotalLogicalCPUs = bits.OnesCount64(uint64(system))

	var (
		cores          uintptr
		caches         uintptr
		coreMasks      []uintptr
		l3Domains      []l3DomainInfo
		threadsPerCore int
	)
	for _, p := range info {
		switch p.relation {
		case 0: // RelationProcessorCore
			if p.mask == 0 || p.mask&cores != 0 {
				state.PolicyReason = "overlapping or empty processor core mask; keeping system scheduler"
				return state
			}
			lpCount := bits.OnesCount64(uint64(p.mask))
			if lpCount == 0 {
				state.PolicyReason = "invalid processor core mask; keeping system scheduler"
				return state
			}
			if threadsPerCore == 0 {
				threadsPerCore = lpCount
			} else if criteria.RequireUniformSMT && lpCount != threadsPerCore {
				state.PolicyReason = "non-uniform SMT core topology; keeping system scheduler"
				return state
			}
			cores |= p.mask
			coreMasks = append(coreMasks, p.mask)
		case 2: // RelationCache
			if p.level != 3 {
				continue
			}
			if p.cacheType != 0 {
				state.PolicyReason = "non-unified L3 cache topology; keeping system scheduler"
				return state
			}
			if p.mask == 0 || p.mask&caches != 0 {
				state.PolicyReason = "overlapping or empty L3 cache mask; keeping system scheduler"
				return state
			}
			caches |= p.mask
			l3Domains = append(l3Domains, l3DomainInfo{mask: p.mask, cacheSize: p.cacheSize})
		}
	}

	state.TotalPhysicalCores = len(coreMasks)
	state.L3DomainCount = len(l3Domains)

	if len(coreMasks) == 0 || cores != system {
		state.PolicyReason = "incomplete processor core topology; keeping system scheduler"
		return state
	}
	if len(l3Domains) == 0 {
		state.PolicyReason = "no L3 cache domains reported; keeping system scheduler"
		return state
	}
	if len(l3Domains) < criteria.MinL3Domains {
		if len(l3Domains) == 1 {
			state.PolicyReason = "single L3 cache domain; keeping system scheduler"
		} else {
			state.PolicyReason = fmt.Sprintf("L3 domain count %d below minimum %d; keeping system scheduler", len(l3Domains), criteria.MinL3Domains)
		}
		return state
	}
	if caches != system {
		state.PolicyReason = "L3 cache domains do not cover system mask; keeping system scheduler"
		return state
	}

	firstSize := l3Domains[0].cacheSize
	firstLPs := bits.OnesCount64(uint64(l3Domains[0].mask))
	for _, d := range l3Domains {
		if d.cacheSize == 0 {
			state.PolicyReason = "unknown L3 cache size; keeping system scheduler"
			return state
		}
		if criteria.ExpectedL3CacheBytes != 0 && d.cacheSize != criteria.ExpectedL3CacheBytes {
			state.PolicyReason = fmt.Sprintf("unexpected L3 cache size %d bytes (expected %d); keeping system scheduler", d.cacheSize, criteria.ExpectedL3CacheBytes)
			return state
		}
		if criteria.RequireSymmetricL3 && (d.cacheSize != firstSize || bits.OnesCount64(uint64(d.mask)) != firstLPs) {
			state.PolicyReason = "asymmetric L3 cache domains; keeping system scheduler"
			return state
		}
	}

	// Map each physical core to its owning L3 domain and verify no core spans two domains.
	coreOwner := make([]int, len(coreMasks))
	for ci, cm := range coreMasks {
		owner := -1
		for di, d := range l3Domains {
			if cm&d.mask == 0 {
				continue
			}
			if cm&^d.mask != 0 || owner != -1 {
				state.PolicyReason = "physical core spans multiple L3 domains; keeping system scheduler"
				return state
			}
			owner = di
		}
		if owner == -1 {
			state.PolicyReason = "physical core missing L3 cache association; keeping system scheduler"
			return state
		}
		coreOwner[ci] = owner
	}

	type domainCandidate struct {
		fullMask    uintptr
		clipped     uintptr
		activeCores int
		activeLPs   int
		avoidsCPU0  bool
	}

	var (
		reachable int
		best      domainCandidate
		haveBest  bool
	)
	for di, d := range l3Domains {
		clipped := d.mask & effectiveAllowed
		if clipped == 0 {
			continue
		}
		reachable++
		activeCores := 0
		for ci, cm := range coreMasks {
			if coreOwner[ci] == di && cm&clipped != 0 {
				activeCores++
			}
		}
		cand := domainCandidate{
			fullMask:    d.mask,
			clipped:     clipped,
			activeCores: activeCores,
			activeLPs:   bits.OnesCount64(uint64(clipped)),
			avoidsCPU0:  clipped&1 == 0,
		}
		if cand.activeCores < criteria.MinPhysicalCores || cand.clipped == effectiveAllowed {
			continue
		}
		if !haveBest {
			best = cand
			haveBest = true
			continue
		}
		better := false
		if criteria.AvoidCPU0 && cand.avoidsCPU0 != best.avoidsCPU0 {
			better = cand.avoidsCPU0
		} else if cand.activeCores != best.activeCores {
			better = cand.activeCores > best.activeCores
		} else if cand.activeLPs != best.activeLPs {
			better = cand.activeLPs > best.activeLPs
		} else {
			better = cand.clipped > best.clipped
		}
		if better {
			best = cand
		}
	}

	state.ReachableL3Domains = reachable
	if reachable < criteria.MinL3Domains {
		state.PolicyReason = "allowed affinity mask already confined to single L3 domain; keeping system scheduler"
		return state
	}
	if !haveBest {
		state.PolicyReason = fmt.Sprintf("insufficient physical cores in allowed L3 intersection (need >= %d); keeping system scheduler", criteria.MinPhysicalCores)
		return state
	}

	state.CandidateMask = best.clipped
	state.CandidateCoreCount = best.activeCores
	if best.clipped != best.fullMask {
		state.PolicyReason = "selected multi-L3 candidate clipped to allowed process affinity"
	} else {
		state.PolicyReason = "selected multi-L3 candidate within allowed process affinity"
	}
	return state
}

// Keep the translator and renderer within one shared L3 only on verified
// multi-L3 topologies, strictly inside the allowed process affinity mask.
func iosLocalMask(info []processorInfo, allowed, system uintptr) uintptr {
	return selectIOSLocality(info, allowed, system, defaultIOSLocalityCriteria()).CandidateMask
}

type affinityProcessOps interface {
	DuplicateRestricted(source uintptr) (uintptr, error)
	OpenRestricted(pid uint32) (uintptr, error)
	CloseHandle(handle uintptr) error
	QueryProcessID(handle uintptr) (uint32, error)
	QueryCreationTime(handle uintptr) (uint64, error)
	QueryExitCode(handle uintptr) (uint32, error)
	GetAffinityMask(handle uintptr) (processMask, systemMask uintptr, err error)
	SetAffinityMask(handle uintptr, mask uintptr) error
	ProcessorGroupCount() (uint32, error)
	LogicalProcessorInfo() ([]processorInfo, error)
}

type winAffinityProcessOps struct{}

func isWin32Errno(err error, code uintptr) bool {
	if errno, ok := err.(windows.Errno); ok {
		return uintptr(errno) == code
	}
	if errno, ok := err.(syscall.Errno); ok {
		return uintptr(errno) == code
	}
	return false
}

func win32CallError(op string, callErr error) error {
	if callErr == nil || isWin32Errno(callErr, 0) {
		return fmt.Errorf("%s failed", op)
	}
	return fmt.Errorf("%s: %w", op, callErr)
}

func (winAffinityProcessOps) DuplicateRestricted(source uintptr) (uintptr, error) {
	if source == 0 {
		return 0, errors.New("empty process handle")
	}
	self := windows.CurrentProcess()
	var dup windows.Handle
	const access = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_SET_INFORMATION
	if err := windows.DuplicateHandle(self, windows.Handle(source), self, &dup, access, false, 0); err != nil {
		return 0, fmt.Errorf("DuplicateHandle(restricted): %w", err)
	}
	return uintptr(dup), nil
}

func (winAffinityProcessOps) OpenRestricted(pid uint32) (uintptr, error) {
	const access = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_SET_INFORMATION
	h, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		return 0, fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	return uintptr(h), nil
}

func (winAffinityProcessOps) CloseHandle(handle uintptr) error {
	if handle == 0 {
		return nil
	}
	return windows.CloseHandle(windows.Handle(handle))
}

func (winAffinityProcessOps) QueryProcessID(handle uintptr) (uint32, error) {
	if err := procGetProcessId.Find(); err != nil {
		return 0, err
	}
	r1, _, callErr := procGetProcessId.Call(handle)
	if r1 == 0 {
		return 0, win32CallError("GetProcessId", callErr)
	}
	return uint32(r1), nil
}

func (winAffinityProcessOps) QueryCreationTime(handle uintptr) (uint64, error) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.Handle(handle), &creation, &exit, &kernel, &user); err != nil {
		return 0, fmt.Errorf("GetProcessTimes: %w", err)
	}
	return uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime), nil
}

func (winAffinityProcessOps) QueryExitCode(handle uintptr) (uint32, error) {
	var code uint32
	if err := windows.GetExitCodeProcess(windows.Handle(handle), &code); err != nil {
		return 0, fmt.Errorf("GetExitCodeProcess: %w", err)
	}
	return code, nil
}

func (winAffinityProcessOps) GetAffinityMask(handle uintptr) (uintptr, uintptr, error) {
	if err := procGetProcessAffinityMask.Find(); err != nil {
		return 0, 0, err
	}
	var allowed, system uintptr
	r1, _, callErr := procGetProcessAffinityMask.Call(handle, uintptr(unsafe.Pointer(&allowed)), uintptr(unsafe.Pointer(&system)))
	if r1 == 0 {
		return 0, 0, win32CallError("GetProcessAffinityMask", callErr)
	}
	return allowed, system, nil
}

func (winAffinityProcessOps) SetAffinityMask(handle uintptr, mask uintptr) error {
	if err := procSetProcessAffinityMask.Find(); err != nil {
		return err
	}
	r1, _, callErr := procSetProcessAffinityMask.Call(handle, mask)
	if r1 == 0 {
		return win32CallError("SetProcessAffinityMask", callErr)
	}
	return nil
}

func (winAffinityProcessOps) ProcessorGroupCount() (uint32, error) {
	if err := procGetActiveProcessorGroupCount.Find(); err != nil {
		return 0, err
	}
	n, _, callErr := procGetActiveProcessorGroupCount.Call()
	if n == 0 {
		return 0, win32CallError("GetActiveProcessorGroupCount", callErr)
	}
	return uint32(n), nil
}

func (winAffinityProcessOps) LogicalProcessorInfo() ([]processorInfo, error) {
	if err := procGetLogicalProcessorInformation.Find(); err != nil {
		return nil, err
	}
	entrySize := unsafe.Sizeof(processorInfo{})
	buf := make([]processorInfo, 256)
	size := uint32(uintptr(len(buf)) * entrySize)
	r1, _, callErr := procGetLogicalProcessorInformation.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r1 == 0 {
		if !isWin32Errno(callErr, winErrInsufficientBuffer) || size == 0 {
			return nil, win32CallError("GetLogicalProcessorInformation", callErr)
		}
		needed := (uintptr(size) + entrySize - 1) / entrySize
		buf = make([]processorInfo, needed)
		size = uint32(uintptr(len(buf)) * entrySize)
		r1, _, callErr = procGetLogicalProcessorInformation.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
		if r1 == 0 {
			return nil, win32CallError("GetLogicalProcessorInformation", callErr)
		}
	}
	return buf[:uintptr(size)/entrySize], nil
}

// LocalityLease holds the explicit L3 affinity decision state and a restricted
// process handle pinned to the target process's PID and exact Win32 CreationTime,
// providing an explicit Revert() entry point protected against PID reuse (D07/D08).
type LocalityLease struct {
	mu     sync.Mutex
	ops    affinityProcessOps
	handle uintptr
	state  LocalityState
}

// State returns an immutable snapshot of the locality evaluation and application state.
func (l *LocalityLease) State() LocalityState {
	if l == nil {
		return LocalityState{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// Close releases the retained restricted process handle without changing affinity.
func (l *LocalityLease) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handle == 0 || l.ops == nil {
		l.handle = 0
		return nil
	}
	err := l.ops.CloseHandle(l.handle)
	l.handle = 0
	return err
}

func verifyProcessIdentity(ops affinityProcessOps, handle uintptr, op string, expectedPID uint32, expectedCreation uint64) error {
	exitCode, err := ops.QueryExitCode(handle)
	if err != nil {
		return &AffinityIdentityError{
			Operation:            op,
			ExpectedPID:          expectedPID,
			ExpectedCreationTime: expectedCreation,
			Cause:                err,
		}
	}
	if exitCode != winStillActive {
		return &AffinityIdentityError{
			Operation:            op,
			ExpectedPID:          expectedPID,
			ExpectedCreationTime: expectedCreation,
			ExitCode:             exitCode,
			Cause:                ErrAffinityProcessExited,
		}
	}
	actualPID, err := ops.QueryProcessID(handle)
	if err != nil {
		return &AffinityIdentityError{
			Operation:            op,
			ExpectedPID:          expectedPID,
			ExpectedCreationTime: expectedCreation,
			ExitCode:             exitCode,
			Cause:                err,
		}
	}
	actualCreation, err := ops.QueryCreationTime(handle)
	if err != nil {
		return &AffinityIdentityError{
			Operation:            op,
			ExpectedPID:          expectedPID,
			ActualPID:            actualPID,
			ExpectedCreationTime: expectedCreation,
			ExitCode:             exitCode,
			Cause:                err,
		}
	}
	if actualPID != expectedPID || actualCreation == 0 || actualCreation != expectedCreation {
		return &AffinityIdentityError{
			Operation:            op,
			ExpectedPID:          expectedPID,
			ActualPID:            actualPID,
			ExpectedCreationTime: expectedCreation,
			ActualCreationTime:   actualCreation,
			ExitCode:             exitCode,
			Cause:                ErrAffinityPIDReused,
		}
	}
	return nil
}

// Revert restores OriginalMask after re-verifying that the target process is
// still active and matches the recorded PID and Win32 CreationTime. Any failure
// is returned as an *AffinityRestoreError and is never swallowed (D08).
func (l *LocalityLease) Revert() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.state.Applied || l.state.Reverted {
		return nil
	}
	if l.ops == nil {
		return &AffinityRestoreError{
			PID:          l.state.PID,
			CreationTime: l.state.CreationTime,
			OriginalMask: l.state.OriginalMask,
			AppliedMask:  l.state.AppliedMask,
			Stage:        "ops_unavailable",
			Cause:        errors.New("affinity process ops unavailable"),
		}
	}
	if l.state.OriginalMask == 0 {
		return &AffinityRestoreError{
			PID:          l.state.PID,
			CreationTime: l.state.CreationTime,
			OriginalMask: l.state.OriginalMask,
			AppliedMask:  l.state.AppliedMask,
			Stage:        "invalid_original_mask",
			Cause:        errors.New("original affinity mask was not recorded"),
		}
	}

	handle := l.handle
	tempHandle := false
	if handle == 0 {
		h, err := l.ops.OpenRestricted(l.state.PID)
		if err != nil {
			return &AffinityRestoreError{
				PID:          l.state.PID,
				CreationTime: l.state.CreationTime,
				OriginalMask: l.state.OriginalMask,
				AppliedMask:  l.state.AppliedMask,
				Stage:        "open_process",
				Cause:        err,
			}
		}
		handle = h
		tempHandle = true
		defer l.ops.CloseHandle(handle)
	}

	if err := verifyProcessIdentity(l.ops, handle, "revert", l.state.PID, l.state.CreationTime); err != nil {
		if !tempHandle && errors.Is(err, ErrAffinityProcessExited) {
			_ = l.ops.CloseHandle(l.handle)
			l.handle = 0
		}
		return &AffinityRestoreError{
			PID:          l.state.PID,
			CreationTime: l.state.CreationTime,
			OriginalMask: l.state.OriginalMask,
			AppliedMask:  l.state.AppliedMask,
			Stage:        "identity_verify",
			Cause:        err,
		}
	}

	if err := l.ops.SetAffinityMask(handle, l.state.OriginalMask); err != nil {
		return &AffinityRestoreError{
			PID:          l.state.PID,
			CreationTime: l.state.CreationTime,
			OriginalMask: l.state.OriginalMask,
			AppliedMask:  l.state.AppliedMask,
			Stage:        "set_affinity_mask",
			Cause:        err,
		}
	}

	l.state.Applied = false
	l.state.Reverted = true
	l.state.AppliedMask = 0
	l.state.PolicyReason = "reverted to original affinity mask"
	if !tempHandle && l.handle != 0 {
		_ = l.ops.CloseHandle(l.handle)
		l.handle = 0
	}
	return nil
}

func applyIOSLocalityWithOps(pid uint32, sourceHandle uintptr, envSetting string, criteria LocalityCriteria, ops affinityProcessOps) (*LocalityLease, error) {
	lease := &LocalityLease{
		ops: ops,
		state: LocalityState{
			PID:        pid,
			EnvSetting: envSetting,
			Criteria:   criteria,
		},
	}
	if pid == 0 {
		lease.state.PolicyReason = "invalid target pid"
		return lease, nil
	}

	mode, explicitMask, envReason := parseLocalityEnv(envSetting)
	if mode == localityEnvDisabled || mode == localityEnvInvalid {
		lease.state.PolicyReason = envReason
		return lease, nil
	}

	var (
		handle uintptr
		err    error
	)
	if sourceHandle != 0 {
		handle, err = ops.DuplicateRestricted(sourceHandle)
	}
	if handle == 0 {
		handle, err = ops.OpenRestricted(pid)
		if err != nil {
			lease.state.PolicyReason = "unable to open restricted process handle"
			return lease, err
		}
	}

	keepHandle := false
	defer func() {
		if !keepHandle && handle != 0 {
			_ = ops.CloseHandle(handle)
		}
	}()

	// Initial identity capture: PID, STILL_ACTIVE, CreationTime, and OriginalMask.
	exitCode, err := ops.QueryExitCode(handle)
	if err != nil {
		lease.state.PolicyReason = "query process exit code failed"
		return lease, err
	}
	if exitCode != winStillActive {
		idErr := &AffinityIdentityError{
			Operation:   "apply",
			ExpectedPID: pid,
			ExitCode:    exitCode,
			Cause:       ErrAffinityProcessExited,
		}
		lease.state.PolicyReason = idErr.Error()
		return lease, idErr
	}
	actualPID, err := ops.QueryProcessID(handle)
	if err != nil {
		lease.state.PolicyReason = "query process id failed"
		return lease, err
	}
	creationTime, err := ops.QueryCreationTime(handle)
	if err != nil {
		lease.state.PolicyReason = "query process creation time failed"
		return lease, err
	}
	if actualPID != pid || creationTime == 0 {
		idErr := &AffinityIdentityError{
			Operation:          "apply",
			ExpectedPID:        pid,
			ActualPID:          actualPID,
			ActualCreationTime: creationTime,
			ExitCode:           exitCode,
			Cause:              ErrAffinityPIDReused,
		}
		lease.state.PolicyReason = idErr.Error()
		return lease, idErr
	}

	allowed, system, err := ops.GetAffinityMask(handle)
	if err != nil {
		lease.state.PolicyReason = "query process affinity mask failed"
		return lease, err
	}

	lease.state.CreationTime = creationTime
	lease.state.AllowedMask = allowed
	lease.state.OriginalMask = allowed
	lease.state.SystemMask = system

	if mode == localityEnvExplicit {
		lease.state.RequestedMask = explicitMask
		clipped := explicitMask & allowed & system
		if clipped == 0 {
			lease.state.PolicyReason = fmt.Sprintf("explicit mask 0x%x has empty intersection with allowed mask 0x%x; keeping system scheduler", explicitMask, allowed)
			return lease, nil
		}
		lease.state.CandidateMask = clipped
		if clipped == allowed {
			lease.state.PolicyReason = "explicit mask matches original allowed affinity; no change needed"
			return lease, nil
		}
		if explicitMask&^(allowed&system) != 0 {
			lease.state.PolicyReason = "explicit mask clipped to allowed process affinity"
		} else {
			lease.state.PolicyReason = envReason
		}
	} else {
		groupCount, err := ops.ProcessorGroupCount()
		if err != nil {
			lease.state.PolicyReason = "query processor group count failed; keeping system scheduler"
			return lease, err
		}
		lease.state.ProcessorGroupCount = groupCount
		if criteria.RequireSingleGroup && groupCount != 1 {
			lease.state.PolicyReason = fmt.Sprintf("multiple processor groups (%d); keeping system scheduler", groupCount)
			return lease, nil
		}
		info, err := ops.LogicalProcessorInfo()
		if err != nil {
			lease.state.PolicyReason = "query logical processor topology failed; keeping system scheduler"
			return lease, err
		}
		selected := selectIOSLocality(info, allowed, system, criteria)
		selected.PID = pid
		selected.CreationTime = creationTime
		selected.EnvSetting = envSetting
		selected.ProcessorGroupCount = groupCount
		selected.OriginalMask = allowed
		lease.state = selected
		if lease.state.CandidateMask == 0 {
			return lease, nil
		}
	}

	// Defensive guarantee: never write bits outside the process allowed mask.
	if lease.state.CandidateMask&^lease.state.AllowedMask != 0 {
		lease.state.PolicyReason = "candidate mask exceeds allowed process affinity; keeping system scheduler"
		lease.state.CandidateMask = 0
		return lease, nil
	}

	// Pre-switch identity re-verification (D08): confirm same live process before writing.
	if err := verifyProcessIdentity(ops, handle, "apply", pid, creationTime); err != nil {
		lease.state.PolicyReason = err.Error()
		return lease, err
	}

	if err := ops.SetAffinityMask(handle, lease.state.CandidateMask); err != nil {
		lease.state.PolicyReason = fmt.Sprintf("SetProcessAffinityMask(0x%x) failed: %v", lease.state.CandidateMask, err)
		return lease, err
	}

	lease.handle = handle
	lease.state.Applied = true
	lease.state.AppliedMask = lease.state.CandidateMask
	keepHandle = true
	return lease, nil
}

// applyIOSLocality evaluates and applies L3 affinity to child and returns an
// explicit LocalityLease with recorded masks, identity, policy reason, and a
// Revert() method (D07/D08).
func applyIOSLocality(child *os.Process) (*LocalityLease, error) {
	if child == nil || child.Pid <= 0 || child.Pid == os.Getpid() {
		return &LocalityLease{
			state: LocalityState{
				Criteria:     defaultIOSLocalityCriteria(),
				PolicyReason: "invalid or self target process",
			},
		}, nil
	}
	var (
		lease *LocalityLease
		err   error
	)
	envSetting := os.Getenv("SINAPIS_ENGINE_LOCALITY")
	criteria := defaultIOSLocalityCriteria()
	ops := winAffinityProcessOps{}
	withErr := child.WithHandle(func(h uintptr) {
		lease, err = applyIOSLocalityWithOps(uint32(child.Pid), h, envSetting, criteria, ops)
	})
	if lease == nil {
		if withErr != nil {
			return &LocalityLease{
				state: LocalityState{
					PID:          uint32(child.Pid),
					EnvSetting:   envSetting,
					Criteria:     criteria,
					PolicyReason: fmt.Sprintf("process handle unavailable: %v", withErr),
				},
			}, withErr
		}
		return &LocalityLease{
			state: LocalityState{
				PID:          uint32(child.Pid),
				EnvSetting:   envSetting,
				Criteria:     criteria,
				PolicyReason: "process handle unavailable",
			},
		}, errors.New("process handle unavailable")
	}
	return lease, err
}

var (
	localityRegistryMu sync.Mutex
	localityRegistry   = map[uint32]*LocalityLease{}
)

func storeIOSLocalityLease(lease *LocalityLease) {
	if lease == nil {
		return
	}
	state := lease.State()
	if state.PID == 0 {
		return
	}
	localityRegistryMu.Lock()
	prev := localityRegistry[state.PID]
	localityRegistry[state.PID] = lease
	localityRegistryMu.Unlock()
	if prev != nil && prev != lease {
		_ = prev.Close()
	}
}

func lookupIOSLocality(pid int) *LocalityLease {
	if pid <= 0 {
		return nil
	}
	localityRegistryMu.Lock()
	defer localityRegistryMu.Unlock()
	return localityRegistry[uint32(pid)]
}

func revertIOSLocality(pid int) error {
	if pid <= 0 {
		return nil
	}
	localityRegistryMu.Lock()
	lease := localityRegistry[uint32(pid)]
	localityRegistryMu.Unlock()
	if lease == nil {
		return nil
	}
	err := lease.Revert()
	if err == nil {
		localityRegistryMu.Lock()
		if localityRegistry[uint32(pid)] == lease {
			delete(localityRegistry, uint32(pid))
		}
		localityRegistryMu.Unlock()
	}
	return err
}

func releaseIOSLocality(pid int) {
	if pid <= 0 {
		return
	}
	localityRegistryMu.Lock()
	lease := localityRegistry[uint32(pid)]
	delete(localityRegistry, uint32(pid))
	localityRegistryMu.Unlock()
	if lease != nil {
		_ = lease.Close()
	}
}

// setIOSLocality preserves the existing daemon entry point used on first
// interactive display, applying verified L3 locality and registering its
// explicit Revert() lease while notifying the engine lifecycle controller.
func setIOSLocality(child *os.Process) {
	if child == nil || child.Pid <= 0 || child.Pid == os.Getpid() {
		return
	}
	// A dead or unavailable process must not recreate a detached lease.
	notifyEngineFirstDisplay(child)
}
