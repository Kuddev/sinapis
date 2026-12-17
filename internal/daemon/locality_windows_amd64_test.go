//go:build windows && amd64

package daemon

import (
	"errors"
	"strings"
	"testing"
	"unsafe"
)

func dualCCDFixture() []processorInfo {
	info := []processorInfo{
		{mask: 0xffff0000, relation: 2, level: 3, cacheSize: 32 << 20},
		{mask: 0x0000ffff, relation: 2, level: 3, cacheSize: 32 << 20},
	}
	for i := 0; i < 32; i += 2 {
		info = append(info, processorInfo{mask: 3 << i})
	}
	return info
}

func singleL3Fixture() []processorInfo {
	info := []processorInfo{
		{mask: 0x0000ffff, relation: 2, level: 3, cacheSize: 32 << 20},
	}
	for i := 0; i < 16; i += 2 {
		info = append(info, processorInfo{mask: 3 << i})
	}
	return info
}

type fakeAffinityOps struct {
	pid          uint32
	creationTime uint64
	exitCode     uint32
	allowedMask  uintptr
	systemMask   uintptr
	groups       uint32
	topology     []processorInfo

	nextHandle    uintptr
	closedHandles []uintptr
	setCalls      []uintptr
	setErr        error
	openErr       error
	dupErr        error
	onBeforeSet   func(callIndex int)
	onBeforeQuery func(queryIndex int)
	queryCount    int
}

func newFakeAffinityOps(pid uint32, creation uint64, allowed, system uintptr, topology []processorInfo) *fakeAffinityOps {
	return &fakeAffinityOps{
		pid:          pid,
		creationTime: creation,
		exitCode:     winStillActive,
		allowedMask:  allowed,
		systemMask:   system,
		groups:       1,
		topology:     topology,
		nextHandle:   0x100,
	}
}

func (f *fakeAffinityOps) DuplicateRestricted(source uintptr) (uintptr, error) {
	if f.dupErr != nil {
		return 0, f.dupErr
	}
	if source == 0 {
		return 0, errors.New("zero source handle")
	}
	f.nextHandle++
	return f.nextHandle, nil
}

func (f *fakeAffinityOps) OpenRestricted(pid uint32) (uintptr, error) {
	if f.openErr != nil {
		return 0, f.openErr
	}
	f.nextHandle++
	return f.nextHandle, nil
}

func (f *fakeAffinityOps) CloseHandle(handle uintptr) error {
	f.closedHandles = append(f.closedHandles, handle)
	return nil
}

func (f *fakeAffinityOps) QueryProcessID(uintptr) (uint32, error) {
	return f.pid, nil
}

func (f *fakeAffinityOps) QueryCreationTime(uintptr) (uint64, error) {
	f.queryCount++
	if f.onBeforeQuery != nil {
		f.onBeforeQuery(f.queryCount)
	}
	return f.creationTime, nil
}

func (f *fakeAffinityOps) QueryExitCode(uintptr) (uint32, error) {
	return f.exitCode, nil
}

func (f *fakeAffinityOps) GetAffinityMask(uintptr) (uintptr, uintptr, error) {
	return f.allowedMask, f.systemMask, nil
}

func (f *fakeAffinityOps) SetAffinityMask(_ uintptr, mask uintptr) error {
	if f.onBeforeSet != nil {
		f.onBeforeSet(len(f.setCalls))
	}
	if f.setErr != nil {
		return f.setErr
	}
	f.setCalls = append(f.setCalls, mask)
	return nil
}

func (f *fakeAffinityOps) ProcessorGroupCount() (uint32, error) {
	return f.groups, nil
}

func (f *fakeAffinityOps) LogicalProcessorInfo() ([]processorInfo, error) {
	return f.topology, nil
}

func TestIOSLocalityTopology(t *testing.T) {
	if unsafe.Sizeof(processorInfo{}) != 32 {
		t.Fatal("unexpected Win64 layout")
	}
	info := dualCCDFixture()
	const all = 0xffffffff
	if got := iosLocalMask(info, all, all); got != 0xffff0000 {
		t.Fatalf("got %x, want 0xffff0000", got)
	}
	if iosLocalMask(info, 0xffff, all) != 0 || iosLocalMask(info[:len(info)-1], all, all) != 0 {
		t.Fatal("restricted process or incomplete topology should not narrow")
	}
	for _, bad := range []processorInfo{
		{mask: 0xfffe0001, relation: 2, level: 3, cacheSize: 32 << 20},
		{mask: 0xffff0000, relation: 2, level: 3, cacheSize: 64 << 20},
		{mask: all, relation: 2, level: 3, cacheSize: 32 << 20},
	} {
		copyInfo := append([]processorInfo(nil), info...)
		copyInfo[0] = bad
		if iosLocalMask(copyInfo, all, all) != 0 {
			t.Fatalf("unexpected layout selected: %+v", bad)
		}
	}
}

func TestIOSLocalitySingleL3Fallback(t *testing.T) {
	const all = 0x0000ffff
	state := selectIOSLocality(singleL3Fixture(), all, all, defaultIOSLocalityCriteria())
	if state.CandidateMask != 0 {
		t.Fatalf("single L3 domain selected mask 0x%x, want 0", state.CandidateMask)
	}
	if state.L3DomainCount != 1 {
		t.Fatalf("L3DomainCount = %d, want 1", state.L3DomainCount)
	}
	if state.OriginalMask != all || state.AllowedMask != all {
		t.Fatalf("unexpected masks: original=0x%x allowed=0x%x", state.OriginalMask, state.AllowedMask)
	}
	if !strings.Contains(state.PolicyReason, "single L3") {
		t.Fatalf("expected explicit single L3 reason, got %q", state.PolicyReason)
	}
}

func TestIOSLocalityAllowedMaskClipping(t *testing.T) {
	const all = 0xffffffff
	info := dualCCDFixture()

	// Process is allowed 4 cores on CCD0 (0x000000ff) and 6 cores on CCD1 (0x0fff0000).
	// Candidate must be clipped strictly inside the allowed intersection and prefer CCD1 (avoids CPU 0).
	const allowed = 0x0fff00ff
	state := selectIOSLocality(info, allowed, all, defaultIOSLocalityCriteria())
	if state.CandidateMask != 0x0fff0000 {
		t.Fatalf("CandidateMask = 0x%x, want 0x0fff0000", state.CandidateMask)
	}
	if state.CandidateMask&^allowed != 0 {
		t.Fatalf("CandidateMask 0x%x escaped allowed mask 0x%x", state.CandidateMask, allowed)
	}
	if state.CandidateCoreCount != 6 {
		t.Fatalf("CandidateCoreCount = %d, want 6", state.CandidateCoreCount)
	}
	if !strings.Contains(state.PolicyReason, "clipped") {
		t.Fatalf("expected clipped reason, got %q", state.PolicyReason)
	}

	// If intersection leaves fewer than MinPhysicalCores (4) on every reachable L3, keep system scheduler.
	const tinyAllowed = 0x000f000f // 2 physical cores per CCD
	tinyState := selectIOSLocality(info, tinyAllowed, all, defaultIOSLocalityCriteria())
	if tinyState.CandidateMask != 0 {
		t.Fatalf("insufficient intersection selected mask 0x%x, want 0", tinyState.CandidateMask)
	}
	if !strings.Contains(tinyState.PolicyReason, "insufficient physical cores") {
		t.Fatalf("expected insufficient physical cores reason, got %q", tinyState.PolicyReason)
	}
}

func TestIOSLocalityEnvControlAndRevert(t *testing.T) {
	const all = 0xffffffff
	ops := newFakeAffinityOps(4242, 99887766, all, all, dualCCDFixture())

	// Disabled via env var: no affinity write, explicit reason recorded.
	disabledLease, err := applyIOSLocalityWithOps(4242, 0x55, "off", defaultIOSLocalityCriteria(), ops)
	if err != nil {
		t.Fatalf("disabled apply returned error: %v", err)
	}
	if disabledLease.State().Applied || len(ops.setCalls) != 0 {
		t.Fatalf("disabled mode mutated affinity: state=%+v calls=%x", disabledLease.State(), ops.setCalls)
	}
	if !strings.Contains(disabledLease.State().PolicyReason, "disabled") {
		t.Fatalf("unexpected disabled reason: %q", disabledLease.State().PolicyReason)
	}

	// Auto apply followed by explicit Revert() restores exact OriginalMask.
	lease, err := applyIOSLocalityWithOps(4242, 0x55, "auto", defaultIOSLocalityCriteria(), ops)
	if err != nil {
		t.Fatalf("auto apply failed: %v", err)
	}
	st := lease.State()
	if !st.Applied || st.OriginalMask != all || st.CandidateMask != 0xffff0000 || st.AppliedMask != 0xffff0000 {
		t.Fatalf("unexpected applied state: %+v", st)
	}
	if err := lease.Revert(); err != nil {
		t.Fatalf("Revert failed: %v", err)
	}
	if len(ops.setCalls) != 2 || ops.setCalls[0] != 0xffff0000 || ops.setCalls[1] != all {
		t.Fatalf("setCalls = %x, want [ffff0000 ffffffff]", ops.setCalls)
	}
	reverted := lease.State()
	if reverted.Applied || !reverted.Reverted || reverted.AppliedMask != 0 {
		t.Fatalf("unexpected reverted state: %+v", reverted)
	}

	// Explicit mask is also clipped to the allowed set.
	ops2 := newFakeAffinityOps(4242, 99887766, 0x00ff00ff, all, dualCCDFixture())
	explicitLease, err := applyIOSLocalityWithOps(4242, 0x55, "0xffff0000", defaultIOSLocalityCriteria(), ops2)
	if err != nil {
		t.Fatalf("explicit apply failed: %v", err)
	}
	if explicitLease.State().AppliedMask != 0x00ff0000 {
		t.Fatalf("explicit AppliedMask = 0x%x, want 0x00ff0000", explicitLease.State().AppliedMask)
	}
	_ = explicitLease.Close()
}

func TestIOSLocalityPIDReuseBlockedBeforeSwitchAndRestore(t *testing.T) {
	const all = 0xffffffff

	// Case 1: CreationTime changes between initial capture and pre-switch re-verification.
	opsBeforeSwitch := newFakeAffinityOps(5150, 10001, all, all, dualCCDFixture())
	opsBeforeSwitch.onBeforeQuery = func(queryIndex int) {
		if queryIndex == 2 {
			opsBeforeSwitch.creationTime = 20002 // simulated PID reuse
		}
	}
	lease, err := applyIOSLocalityWithOps(5150, 0x55, "auto", defaultIOSLocalityCriteria(), opsBeforeSwitch)
	if !errors.Is(err, ErrAffinityPIDReused) {
		t.Fatalf("pre-switch PID reuse err = %v, want ErrAffinityPIDReused", err)
	}
	var idErr *AffinityIdentityError
	if !errors.As(err, &idErr) || idErr.Operation != "apply" {
		t.Fatalf("expected AffinityIdentityError(apply), got %T %v", err, err)
	}
	if len(opsBeforeSwitch.setCalls) != 0 || lease.State().Applied {
		t.Fatalf("PID reuse must never write affinity: calls=%x state=%+v", opsBeforeSwitch.setCalls, lease.State())
	}

	// Case 2: Process exits or PID is reused before Revert(); Revert must refuse and return AffinityRestoreError.
	opsBeforeRevert := newFakeAffinityOps(5151, 30003, all, all, dualCCDFixture())
	appliedLease, err := applyIOSLocalityWithOps(5151, 0x55, "auto", defaultIOSLocalityCriteria(), opsBeforeRevert)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
	// Simulate another process reusing the PID with a different CreationTime.
	opsBeforeRevert.creationTime = 40004
	revertErr := appliedLease.Revert()
	if revertErr == nil {
		t.Fatal("expected Revert to fail on PID reuse")
	}
	var restoreErr *AffinityRestoreError
	if !errors.As(revertErr, &restoreErr) {
		t.Fatalf("expected *AffinityRestoreError, got %T %v", revertErr, revertErr)
	}
	if !errors.Is(revertErr, ErrAffinityPIDReused) {
		t.Fatalf("expected ErrAffinityPIDReused cause, got %v", revertErr)
	}
	if restoreErr.Stage != "identity_verify" || restoreErr.OriginalMask != all || restoreErr.AppliedMask != 0xffff0000 {
		t.Fatalf("unexpected AffinityRestoreError fields: %+v", restoreErr)
	}
	if len(opsBeforeRevert.setCalls) != 1 {
		t.Fatalf("Revert must not write affinity on PID reuse: setCalls=%x", opsBeforeRevert.setCalls)
	}
	_ = appliedLease.Close()

	// Case 3: Process already exited before Revert().
	opsExited := newFakeAffinityOps(5152, 50005, all, all, dualCCDFixture())
	exitedLease, err := applyIOSLocalityWithOps(5152, 0x55, "auto", defaultIOSLocalityCriteria(), opsExited)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
	opsExited.exitCode = 0 // exited cleanly, no longer STILL_ACTIVE
	exitRevertErr := exitedLease.Revert()
	if !errors.Is(exitRevertErr, ErrAffinityProcessExited) {
		t.Fatalf("exited process Revert err = %v, want ErrAffinityProcessExited", exitRevertErr)
	}
	if len(opsExited.setCalls) != 1 {
		t.Fatalf("Revert must not write affinity to exited process: setCalls=%x", opsExited.setCalls)
	}
}

func TestIOSLocalityRestoreFailureReportedIndependently(t *testing.T) {
	const all = 0xffffffff
	ops := newFakeAffinityOps(6000, 77777, all, all, dualCCDFixture())
	lease, err := applyIOSLocalityWithOps(6000, 0x55, "auto", defaultIOSLocalityCriteria(), ops)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	injected := errors.New("access denied during restore")
	ops.setErr = injected
	revertErr := lease.Revert()
	if revertErr == nil {
		t.Fatal("expected independent restore error, got nil")
	}
	var restoreErr *AffinityRestoreError
	if !errors.As(revertErr, &restoreErr) {
		t.Fatalf("expected *AffinityRestoreError, got %T %v", revertErr, revertErr)
	}
	if !errors.Is(revertErr, injected) {
		t.Fatalf("expected wrapped cause %v, got %v", injected, revertErr)
	}
	if restoreErr.Stage != "set_affinity_mask" || restoreErr.PID != 6000 || restoreErr.CreationTime != 77777 || restoreErr.OriginalMask != all {
		t.Fatalf("unexpected AffinityRestoreError payload: %+v", restoreErr)
	}
	// Lease remains marked applied so callers can retry or inspect failure accurately.
	if !lease.State().Applied || lease.State().Reverted {
		t.Fatalf("failed restore should not mark lease reverted: %+v", lease.State())
	}
	_ = lease.Close()
}
