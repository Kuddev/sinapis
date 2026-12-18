//go:build windows && amd64

package daemon

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/Kuddev/sinapis/internal/engine"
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
	allowedMask   uintptr
	systemMask    uintptr
	groups        uint32
	topology      []processorInfo
	coreInfoEx    []byte
	coreInfoExErr error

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

func (f *fakeAffinityOps) ProcessorCoreInfoEx() ([]byte, error) {
	return f.coreInfoEx, f.coreInfoExErr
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

type hybridTierFixture struct {
	cores          int
	threadsPerCore int
	eff            byte
}

func buildCoreInfoExFixture(tiers ...hybridTierFixture) ([]byte, uintptr) {
	var (
		entries []engine.ProcessorCoreEntry
		bit     int
		allMask uint64
	)
	for _, tier := range tiers {
		for c := 0; c < tier.cores; c++ {
			var mask uint64
			for th := 0; th < tier.threadsPerCore; th++ {
				mask |= 1 << bit
				bit++
			}
			var flags byte
			if tier.threadsPerCore > 1 {
				flags = 1
			}
			allMask |= mask
			entries = append(entries, engine.ProcessorCoreEntry{
				Flags:           flags,
				EfficiencyClass: tier.eff,
				Groups:          []engine.ProcessorGroupMask{{Group: 0, Mask: mask}},
			})
		}
	}
	return engine.EncodeWindowsProcessorCoreInfoEx(entries), uintptr(allMask)
}

func TestIOSLocalityHybridTopologiesAndTwoTierPolicy(t *testing.T) {
	raw8P16E, mask8P16E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 8, threadsPerCore: 2, eff: 1},
		hybridTierFixture{cores: 16, threadsPerCore: 1, eff: 0},
	)
	raw6P8E, mask6P8E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 6, threadsPerCore: 2, eff: 1},
		hybridTierFixture{cores: 8, threadsPerCore: 1, eff: 0},
	)
	raw4P8E4LPE, mask4P8E4LPE := buildCoreInfoExFixture(
		hybridTierFixture{cores: 4, threadsPerCore: 2, eff: 2},
		hybridTierFixture{cores: 8, threadsPerCore: 1, eff: 1},
		hybridTierFixture{cores: 4, threadsPerCore: 1, eff: 0},
	)
	raw4PNoSMT8E, mask4PNoSMT8E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 4, threadsPerCore: 1, eff: 1},
		hybridTierFixture{cores: 8, threadsPerCore: 1, eff: 0},
	)
	raw2P8E, mask2P8E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 2, threadsPerCore: 2, eff: 1},
		hybridTierFixture{cores: 8, threadsPerCore: 1, eff: 0},
	)

	cases := []struct {
		name               string
		coreEx             []byte
		allowed            uintptr
		system             uintptr
		guestCPUs          int
		wantMode           LocalityMode
		wantMask           uintptr
		wantInjectTiered   bool
		wantEnableLocality bool
	}{
		{
			name:               "intel-8P16E-2vcpu-mode-A",
			coreEx:             raw8P16E,
			allowed:            mask8P16E,
			system:             mask8P16E,
			guestCPUs:          2,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x0000ffff,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-8P16E-6vcpu-mode-A",
			coreEx:             raw8P16E,
			allowed:            mask8P16E,
			system:             mask8P16E,
			guestCPUs:          6,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x0000ffff,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-8P16E-8vcpu-mode-A",
			coreEx:             raw8P16E,
			allowed:            mask8P16E,
			system:             mask8P16E,
			guestCPUs:          8,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x0000ffff,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-8P16E-out-of-range-9vcpu-keeps-scheduler",
			coreEx:             raw8P16E,
			allowed:            mask8P16E,
			system:             mask8P16E,
			guestCPUs:          9,
			wantMode:           LocalityModeNone,
			wantMask:           0,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
		{
			name:               "intel-8P16E-clipped-allowed-4P8E-4vcpu-mode-A",
			coreEx:             raw8P16E,
			allowed:            0x00ff00ff, // 4 P-cores (8T) + 8 E-cores
			system:             mask8P16E,
			guestCPUs:          4,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x000000ff,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-8P16E-clipped-allowed-4P8E-7vcpu-falls-back-mode-B",
			coreEx:             raw8P16E,
			allowed:            0x00ff00ff, // 8 P logical < 7+2 (9)
			system:             mask8P16E,
			guestCPUs:          7,
			wantMode:           LocalityModeHybridTiered,
			wantMask:           0,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
		{
			name:               "intel-6P8E-6vcpu-mode-A",
			coreEx:             raw6P8E,
			allowed:            mask6P8E,
			system:             mask6P8E,
			guestCPUs:          6,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x00000fff,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-4P8E4LPE-4vcpu-mode-A-excludes-E-and-LPE",
			coreEx:             raw4P8E4LPE,
			allowed:            mask4P8E4LPE,
			system:             mask4P8E4LPE,
			guestCPUs:          4,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x000000ff,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-4P8E4LPE-6vcpu-pcore-shortage-mode-B-tiered",
			coreEx:             raw4P8E4LPE,
			allowed:            mask4P8E4LPE,
			system:             mask4P8E4LPE,
			guestCPUs:          6,
			wantMode:           LocalityModeHybridTiered,
			wantMask:           0,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
		{
			name:               "intel-4P8E4LPE-7vcpu-mode-B-tiered",
			coreEx:             raw4P8E4LPE,
			allowed:            mask4P8E4LPE,
			system:             mask4P8E4LPE,
			guestCPUs:          7,
			wantMode:           LocalityModeHybridTiered,
			wantMask:           0,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
		{
			name:               "intel-4P-noSMT-8E-4vcpu-mode-B-tiered",
			coreEx:             raw4PNoSMT8E,
			allowed:            mask4PNoSMT8E,
			system:             mask4PNoSMT8E,
			guestCPUs:          4,
			wantMode:           LocalityModeHybridTiered,
			wantMask:           0,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
		{
			name:               "intel-2P8E-2vcpu-mode-A",
			coreEx:             raw2P8E,
			allowed:            mask2P8E,
			system:             mask2P8E,
			guestCPUs:          2,
			wantMode:           LocalityModeHybridPCore,
			wantMask:           0x0000000f,
			wantInjectTiered:   false,
			wantEnableLocality: true,
		},
		{
			name:               "intel-2P8E-4vcpu-mode-B-tiered",
			coreEx:             raw2P8E,
			allowed:            mask2P8E,
			system:             mask2P8E,
			guestCPUs:          4,
			wantMode:           LocalityModeHybridTiered,
			wantMask:           0,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := newFakeAffinityOps(7001, 11111, tc.allowed, tc.system, nil)
			ops.coreInfoEx = tc.coreEx
			plan := planIOSLaunchAffinityWithOps(tc.guestCPUs, localityEnvConfig{}, defaultIOSLocalityCriteria(), ops, 0x10)
			if plan.Mode != tc.wantMode || plan.CandidateMask != tc.wantMask ||
				plan.InjectTieredEnv != tc.wantInjectTiered || plan.EnableProcessLocality != tc.wantEnableLocality {
				t.Fatalf("plan mismatch:\n got = %+v\nwant = mode=%s mask=0x%x injectTiered=%t enableLocality=%t",
					plan, tc.wantMode, tc.wantMask, tc.wantInjectTiered, tc.wantEnableLocality)
			}
			if plan.CandidateMask&^tc.allowed != 0 {
				t.Fatalf("candidate mask 0x%x escaped allowed mask 0x%x", plan.CandidateMask, tc.allowed)
			}
		})
	}
}

func TestIOSLocalityHybridEnvOverrides(t *testing.T) {
	raw8P16E, mask8P16E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 8, threadsPerCore: 2, eff: 1},
		hybridTierFixture{cores: 16, threadsPerCore: 1, eff: 0},
	)
	raw4PNoSMT8E, mask4PNoSMT8E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 4, threadsPerCore: 1, eff: 1},
		hybridTierFixture{cores: 8, threadsPerCore: 1, eff: 0},
	)

	cases := []struct {
		name               string
		coreEx             []byte
		mask               uintptr
		guestCPUs          int
		env                localityEnvConfig
		wantMode           LocalityMode
		wantInjectTiered   bool
		wantEnableLocality bool
	}{
		{
			name:               "engine-locality-off-overrides-vphone-tiered",
			coreEx:             raw8P16E,
			mask:               mask8P16E,
			guestCPUs:          4,
			env:                localityEnvConfig{EngineLocality: "off", VPhoneCPUs: "tiered", TieredCPUs: "1"},
			wantMode:           LocalityModeNone,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
		{
			name:               "abundant-P-forced-tiered-via-VPHONE_CPUS",
			coreEx:             raw8P16E,
			mask:               mask8P16E,
			guestCPUs:          4,
			env:                localityEnvConfig{VPhoneCPUs: "tiered"},
			wantMode:           LocalityModeHybridTiered,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
		{
			name:               "abundant-P-forced-tiered-via-SINAPIS_CPU_AFFINITY",
			coreEx:             raw8P16E,
			mask:               mask8P16E,
			guestCPUs:          6,
			env:                localityEnvConfig{CPUAffinity: "tiered"},
			wantMode:           LocalityModeHybridTiered,
			wantInjectTiered:   true,
			wantEnableLocality: false,
		},
		{
			name:               "abundant-P-disabled-via-VPHONE_CPUS-all",
			coreEx:             raw8P16E,
			mask:               mask8P16E,
			guestCPUs:          4,
			env:                localityEnvConfig{VPhoneCPUs: "all"},
			wantMode:           LocalityModeNone,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
		{
			name:               "scarce-P-disabled-via-SINAPIS_CPU_AFFINITY-all",
			coreEx:             raw4PNoSMT8E,
			mask:               mask4PNoSMT8E,
			guestCPUs:          4,
			env:                localityEnvConfig{CPUAffinity: "all"},
			wantMode:           LocalityModeNone,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
		{
			name:               "SINAPIS_CPU_AFFINITY-precedence-over-VPHONE_CPUS",
			coreEx:             raw8P16E,
			mask:               mask8P16E,
			guestCPUs:          4,
			env:                localityEnvConfig{CPUAffinity: "all", VPhoneCPUs: "tiered"},
			wantMode:           LocalityModeNone,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
		{
			name:               "scarce-P-caller-explicit-tiered-0-not-overwritten",
			coreEx:             raw4PNoSMT8E,
			mask:               mask4PNoSMT8E,
			guestCPUs:          4,
			env:                localityEnvConfig{TieredCPUs: "0"},
			wantMode:           LocalityModeHybridTiered,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
		{
			name:               "abundant-P-caller-explicit-tiered-1-skips-process-pin",
			coreEx:             raw8P16E,
			mask:               mask8P16E,
			guestCPUs:          4,
			env:                localityEnvConfig{TieredCPUs: "1"},
			wantMode:           LocalityModeHybridTiered,
			wantInjectTiered:   false,
			wantEnableLocality: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := newFakeAffinityOps(7100, 22222, tc.mask, tc.mask, nil)
			ops.coreInfoEx = tc.coreEx
			plan := planIOSLaunchAffinityWithOps(tc.guestCPUs, tc.env, defaultIOSLocalityCriteria(), ops, 0x10)
			if plan.Mode != tc.wantMode || plan.InjectTieredEnv != tc.wantInjectTiered || plan.EnableProcessLocality != tc.wantEnableLocality {
				t.Fatalf("plan = %+v, want mode=%s inject=%t enable=%t", plan, tc.wantMode, tc.wantInjectTiered, tc.wantEnableLocality)
			}
			criteria := defaultIOSLocalityCriteria()
			criteria.GuestCPUs = tc.guestCPUs
			lease, err := applyIOSLocalityPolicyWithOps(7100, 0x55, tc.env, criteria, ops)
			if err != nil {
				t.Fatalf("applyIOSLocalityPolicyWithOps unexpected err: %v", err)
			}
			if lease.State().Applied || len(ops.setCalls) != 0 {
				t.Fatalf("tiered/all override must never write process affinity: state=%+v calls=%x", lease.State(), ops.setCalls)
			}
		})
	}
}

func TestIOSLocalityHybridProcessPinningAndRevert(t *testing.T) {
	raw8P16E, mask8P16E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 8, threadsPerCore: 2, eff: 1},
		hybridTierFixture{cores: 16, threadsPerCore: 1, eff: 0},
	)
	ops := newFakeAffinityOps(7200, 33333, mask8P16E, mask8P16E, nil)
	ops.coreInfoEx = raw8P16E
	criteria := defaultIOSLocalityCriteria()
	criteria.GuestCPUs = 6

	lease, err := applyIOSLocalityPolicyWithOps(7200, 0x55, localityEnvConfig{}, criteria, ops)
	if err != nil {
		t.Fatalf("hybrid mode A apply failed: %v", err)
	}
	st := lease.State()
	if !st.Applied || st.Mode != LocalityModeHybridPCore || !st.HybridTopology ||
		st.AppliedMask != 0x0000ffff || st.OriginalMask != mask8P16E || st.PCores != 8 || st.PLogicalCPUs != 16 {
		t.Fatalf("unexpected hybrid applied state: %+v", st)
	}
	if err := lease.Revert(); err != nil {
		t.Fatalf("hybrid Revert failed: %v", err)
	}
	if len(ops.setCalls) != 2 || ops.setCalls[0] != 0x0000ffff || ops.setCalls[1] != mask8P16E {
		t.Fatalf("setCalls = %x, want [ffff ffffffff]", ops.setCalls)
	}
	if lease.State().Applied || !lease.State().Reverted {
		t.Fatalf("expected reverted state: %+v", lease.State())
	}

	// Scarce P-cores (mode B) must not mutate process affinity even if called directly.
	raw2P8E, mask2P8E := buildCoreInfoExFixture(
		hybridTierFixture{cores: 2, threadsPerCore: 2, eff: 1},
		hybridTierFixture{cores: 8, threadsPerCore: 1, eff: 0},
	)
	opsTiered := newFakeAffinityOps(7201, 44444, mask2P8E, mask2P8E, nil)
	opsTiered.coreInfoEx = raw2P8E
	criteria.GuestCPUs = 4
	tieredLease, err := applyIOSLocalityPolicyWithOps(7201, 0x55, localityEnvConfig{}, criteria, opsTiered)
	if err != nil {
		t.Fatalf("hybrid mode B apply returned error: %v", err)
	}
	if tieredLease.State().Applied || tieredLease.State().Mode != LocalityModeHybridTiered || len(opsTiered.setCalls) != 0 {
		t.Fatalf("mode B mutated process affinity: state=%+v calls=%x", tieredLease.State(), opsTiered.setCalls)
	}
}

func TestIOSLocalityAMDDualCCDPreservedWithCoreInfoEx(t *testing.T) {
	// Symmetric 16C32T (all EfficiencyClass=0) + AMD dual-CCD L3 domains.
	rawAMD, maskAMD := buildCoreInfoExFixture(hybridTierFixture{cores: 16, threadsPerCore: 2, eff: 0})
	ops := newFakeAffinityOps(7300, 55555, maskAMD, maskAMD, dualCCDFixture())
	ops.coreInfoEx = rawAMD

	for _, cpus := range []int{2, 4, 6, 8} {
		plan := planIOSLaunchAffinityWithOps(cpus, localityEnvConfig{}, defaultIOSLocalityCriteria(), ops, 0x10)
		if plan.Mode != LocalityModeMultiL3 || plan.CandidateMask != 0xffff0000 ||
			!plan.EnableProcessLocality || plan.InjectTieredEnv {
			t.Fatalf("AMD dual CCD %d vCPUs: unexpected plan %+v", cpus, plan)
		}
	}

	// When allowed mask exposes only 4 physical cores (8 LPs) per CCD,
	// 4 vCPUs still fit inside a single CCD while 6 vCPUs fall back to OS scheduler.
	opsClipped := newFakeAffinityOps(7301, 55556, 0x00ff00ff, maskAMD, dualCCDFixture())
	opsClipped.coreInfoEx = rawAMD
	plan4 := planIOSLaunchAffinityWithOps(4, localityEnvConfig{}, defaultIOSLocalityCriteria(), opsClipped, 0x10)
	if plan4.Mode != LocalityModeMultiL3 || plan4.CandidateMask != 0x00ff0000 || !plan4.EnableProcessLocality {
		t.Fatalf("AMD clipped 4-core CCD with 4 vCPUs: unexpected plan %+v", plan4)
	}
	plan6 := planIOSLaunchAffinityWithOps(6, localityEnvConfig{}, defaultIOSLocalityCriteria(), opsClipped, 0x10)
	if plan6.Mode != LocalityModeNone || plan6.CandidateMask != 0 || plan6.EnableProcessLocality || plan6.InjectTieredEnv {
		t.Fatalf("AMD clipped 4-core CCD with 6 vCPUs should not pin single CCD: %+v", plan6)
	}
}

func TestIOSLocalityMultiGroupFallback(t *testing.T) {
	var entries []engine.ProcessorCoreEntry
	for g := uint16(0); g < 2; g++ {
		for c := 0; c < 4; c++ {
			entries = append(entries, engine.ProcessorCoreEntry{
				Flags:           1,
				EfficiencyClass: 1,
				Groups:          []engine.ProcessorGroupMask{{Group: g, Mask: 3 << (2 * c)}},
			})
		}
		for c := 0; c < 4; c++ {
			entries = append(entries, engine.ProcessorCoreEntry{
				Flags:           0,
				EfficiencyClass: 0,
				Groups:          []engine.ProcessorGroupMask{{Group: g, Mask: 1 << (8 + c)}},
			})
		}
	}
	raw := engine.EncodeWindowsProcessorCoreInfoEx(entries)
	ops := newFakeAffinityOps(7400, 66666, 0xfff, 0xfff, nil)
	ops.groups = 2
	ops.coreInfoEx = raw

	plan := planIOSLaunchAffinityWithOps(4, localityEnvConfig{}, defaultIOSLocalityCriteria(), ops, 0x10)
	if plan.Mode != LocalityModeNone || plan.EnableProcessLocality || plan.InjectTieredEnv {
		t.Fatalf("multi-group host must fall back to OS scheduler: %+v", plan)
	}
	if !strings.Contains(plan.PolicyReason, "multiple processor groups") {
		t.Fatalf("unexpected multi-group reason: %q", plan.PolicyReason)
	}
}

func TestEffectiveCommandCPUsAndTieredEnvInjection(t *testing.T) {
	for _, tc := range []struct {
		specCPUs int
		args     []string
		want     int
	}{
		{0, []string{"fastqvm", "-smp", "6,maxcpus=7"}, 6},
		{4, []string{"fastqvm", "-smp", "8,maxcpus=9"}, 8},
		{4, []string{"fastqvm", "-smp", "cpus=2,maxcpus=3"}, 2},
		{4, []string{"fastqvm", "-accel", "tcg"}, 4},
	} {
		if got := effectiveCommandCPUs(tc.specCPUs, tc.args); got != tc.want {
			t.Errorf("effectiveCommandCPUs(%d, %v) = %d, want %d", tc.specCPUs, tc.args, got, tc.want)
		}
	}

	cmd := exec.Command("fastqvm")
	cmd.Env = []string{"FOO=bar"}
	applyIOSLaunchAffinityEnv(cmd, IOSAffinityPlan{Mode: LocalityModeHybridTiered, InjectTieredEnv: true})
	if !slices.Contains(cmd.Env, "SINAPIS_TCG_TIERED_CPUS=1") {
		t.Fatalf("expected SINAPIS_TCG_TIERED_CPUS=1 injected: %v", cmd.Env)
	}

	// Empty existing entry is replaced rather than duplicated.
	cmdEmpty := exec.Command("fastqvm")
	cmdEmpty.Env = []string{"sinapis_tcg_tiered_cpus=", "FOO=bar"}
	applyIOSLaunchAffinityEnv(cmdEmpty, IOSAffinityPlan{Mode: LocalityModeHybridTiered, InjectTieredEnv: true})
	if !slices.Equal(cmdEmpty.Env, []string{"SINAPIS_TCG_TIERED_CPUS=1", "FOO=bar"}) {
		t.Fatalf("unexpected env after replacing empty tiered key: %v", cmdEmpty.Env)
	}

	// Existing explicit non-empty caller value must never be overwritten.
	cmdOverride := exec.Command("fastqvm")
	cmdOverride.Env = []string{"sinapis_tcg_tiered_cpus=0", "FOO=bar"}
	applyIOSLaunchAffinityEnv(cmdOverride, IOSAffinityPlan{Mode: LocalityModeHybridTiered, InjectTieredEnv: true})
	if !slices.Equal(cmdOverride.Env, []string{"sinapis_tcg_tiered_cpus=0", "FOO=bar"}) {
		t.Fatalf("caller explicit tiered env overwritten: %v", cmdOverride.Env)
	}

	// Mode A / none must not inject tiered env.
	cmdNoInject := exec.Command("fastqvm")
	cmdNoInject.Env = []string{"FOO=bar"}
	applyIOSLaunchAffinityEnv(cmdNoInject, IOSAffinityPlan{Mode: LocalityModeHybridPCore, InjectTieredEnv: false})
	if !slices.Equal(cmdNoInject.Env, []string{"FOO=bar"}) {
		t.Fatalf("unexpected env injection when InjectTieredEnv=false: %v", cmdNoInject.Env)
	}
}
