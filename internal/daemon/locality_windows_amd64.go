//go:build windows && amd64

package daemon

import (
	"errors"
	"fmt"
	"math/bits"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Kuddev/sinapis/internal/engine"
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
// iOS TCG engine, deciding between process-level LocalityLease pinning (mode A
// / multi-L3) and engine-side tiered thread pinning (mode B via
// SINAPIS_TCG_TIERED_CPUS=1).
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
	envCfg                localityEnvConfig
	hasEnvCfg             bool
}

type localityEnvConfig struct {
	EngineLocality string
	CPUAffinity    string
	VPhoneCPUs     string
	TieredCPUs     string
}

func currentLocalityEnvConfig() localityEnvConfig {
	return localityEnvConfig{
		EngineLocality: os.Getenv("SINAPIS_ENGINE_LOCALITY"),
		CPUAffinity:    os.Getenv("SINAPIS_CPU_AFFINITY"),
		VPhoneCPUs:     os.Getenv("VPHONE_CPUS"),
		TieredCPUs:     os.Getenv("SINAPIS_TCG_TIERED_CPUS"),
	}
}

// LocalityCriteria captures the explicit platform and topology applicability
// conditions required before narrowing an engine process to a single L3 cache
// domain (D07) or hybrid P-core subset.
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
// identity, and decision rationale for an L3/hybrid affinity policy evaluation (D07/D08).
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

func parseHybridAffinityOverride(cpuAffinity, vphoneCPUs string) (string, string) {
	source := "SINAPIS_CPU_AFFINITY"
	raw := strings.TrimSpace(cpuAffinity)
	if raw == "" {
		source = "VPHONE_CPUS"
		raw = strings.TrimSpace(vphoneCPUs)
	}
	if raw == "" {
		return "auto", ""
	}
	switch strings.ToLower(raw) {
	case "all":
		return "all", source
	case "tiered":
		return "tiered", source
	case "auto":
		return "auto", ""
	default:
		return "invalid", source
	}
}

func isTieredEnvExplicitEnabled(raw string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return false
	}
	switch trimmed {
	case "0", "off", "false", "no", "disable", "disabled":
		return false
	default:
		return true
	}
}

// selectHybridLocality implements the two-tier hybrid CPU affinity policy:
//   - Mode A (abundant P-cores: P_logical_threads >= vCPUs + 2): process-level
//     P-core affinity mask applied through LocalityLease.
//   - Mode B (scarce P-cores: P_logical_threads < vCPUs + 2): keep process
//     affinity unrestricted and signal SINAPIS_TCG_TIERED_CPUS=1 so FastQVM
//     pins only the main and vCPU threads to P-cores while graphics/disk I/O
//     threads run freely on E-cores.
func selectHybridLocality(topo engine.HostCPUTopology, allowed, system uintptr, criteria LocalityCriteria) LocalityState {
	state := LocalityState{
		Mode:               LocalityModeNone,
		GuestCPUs:          criteria.GuestCPUs,
		HybridTopology:     true,
		Criteria:           criteria,
		TotalPhysicalCores: topo.PhysicalCores,
		TotalLogicalCPUs:   topo.LogicalCPUs,
		PCores:             topo.PCores,
		PLogicalCPUs:       topo.PLogicalCPUs,
		SystemMask:         system,
		AllowedMask:        allowed,
		OriginalMask:       allowed,
	}

	effectiveAllowed := allowed & system
	if system == 0 || effectiveAllowed == 0 {
		state.PolicyReason = "empty system or allowed affinity mask; keeping system scheduler"
		return state
	}
	state.AllowedMask = effectiveAllowed

	if topo.MultiGroup {
		state.PolicyReason = "hybrid topology spans multiple processor groups; keeping system scheduler"
		return state
	}

	targetCPUs := criteria.GuestCPUs
	if targetCPUs > 0 && (targetCPUs < 2 || targetCPUs > 8) {
		state.PolicyReason = fmt.Sprintf("hybrid affinity disabled for %d vCPUs (supported range 2-8); keeping system scheduler", targetCPUs)
		return state
	}
	if targetCPUs <= 0 {
		targetCPUs = 4
	}

	fullPMask := uintptr(topo.Group0PCoreMask)
	pMask := fullPMask & effectiveAllowed
	if pMask == 0 {
		state.PCores = 0
		state.PLogicalCPUs = 0
		state.PolicyReason = "no hybrid P-cores in allowed process affinity; keeping system scheduler"
		return state
	}

	pLogicalAllowed := bits.OnesCount64(uint64(pMask))
	pCoresAllowed := 0
	for _, coreMask := range topo.Group0PCoreMasks {
		if uintptr(coreMask)&pMask != 0 {
			pCoresAllowed++
		}
	}
	state.PCores = pCoresAllowed
	state.PLogicalCPUs = pLogicalAllowed

	if pCoresAllowed < targetCPUs || pLogicalAllowed < targetCPUs+2 {
		state.Mode = LocalityModeHybridTiered
		state.TieredRequested = true
		state.PolicyReason = fmt.Sprintf("hybrid P-core capacity (%d cores / %d logical threads) insufficient for %d vCPUs; using tiered engine thread affinity", pCoresAllowed, pLogicalAllowed, targetCPUs)
		return state
	}

	if pMask == effectiveAllowed {
		state.PolicyReason = "allowed affinity mask already confined to hybrid P-cores; keeping system scheduler"
		return state
	}

	state.Mode = LocalityModeHybridPCore
	state.CandidateMask = pMask
	state.CandidateCoreCount = pCoresAllowed
	if pMask != fullPMask {
		state.PolicyReason = "selected hybrid P-core candidate clipped to allowed process affinity"
	} else {
		state.PolicyReason = "selected hybrid P-core candidate within allowed process affinity"
	}
	return state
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
		Mode:         LocalityModeNone,
		GuestCPUs:    criteria.GuestCPUs,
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
	requiredCores := criteria.MinPhysicalCores
	requiredLPs := 0
	if criteria.GuestCPUs > 0 {
		if criteria.GuestCPUs < 2 || criteria.GuestCPUs > 8 {
			state.PolicyReason = fmt.Sprintf("multi-L3 locality disabled for %d vCPUs (supported range 2-8); keeping system scheduler", criteria.GuestCPUs)
			return state
		}
		requiredCores = max(requiredCores, criteria.GuestCPUs)
		requiredLPs = criteria.GuestCPUs + 2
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
		if cand.activeCores < requiredCores || (requiredLPs > 0 && cand.activeLPs < requiredLPs) || cand.clipped == effectiveAllowed {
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
		state.PolicyReason = fmt.Sprintf("insufficient physical cores in allowed L3 intersection (need >= %d); keeping system scheduler", requiredCores)
		return state
	}

	state.Mode = LocalityModeMultiL3
	state.CandidateMask = best.clipped
	state.CandidateCoreCount = best.activeCores
	if best.clipped != best.fullMask {
		state.PolicyReason = "selected multi-L3 candidate clipped to allowed process affinity"
	} else {
		state.PolicyReason = "selected multi-L3 candidate within allowed process affinity"
	}
	return state
}

// evaluateIOSLocality evaluates explicit overrides, hybrid P-core topology
// (GetLogicalProcessorInformationEx), and multi-L3 AMD CCD topology
// (GetLogicalProcessorInformation) from a single deterministic policy engine.
func evaluateIOSLocality(coreInfoEx []byte, l3Info []processorInfo, allowed, system uintptr, groupCount uint32, envCfg localityEnvConfig, criteria LocalityCriteria) LocalityState {
	state := LocalityState{
		Mode:                LocalityModeNone,
		GuestCPUs:           criteria.GuestCPUs,
		EnvSetting:          envCfg.EngineLocality,
		Criteria:            criteria,
		ProcessorGroupCount: groupCount,
		SystemMask:          system,
		AllowedMask:         allowed,
		OriginalMask:        allowed,
	}

	mode, explicitMask, envReason := parseLocalityEnv(envCfg.EngineLocality)
	if mode == localityEnvDisabled || mode == localityEnvInvalid {
		state.PolicyReason = envReason
		return state
	}

	hybridMode, hybridSource := parseHybridAffinityOverride(envCfg.CPUAffinity, envCfg.VPhoneCPUs)
	switch hybridMode {
	case "all":
		state.PolicyReason = fmt.Sprintf("disabled by %s=all; keeping system scheduler", hybridSource)
		return state
	case "invalid":
		state.PolicyReason = fmt.Sprintf("unrecognized %s value; keeping system scheduler", hybridSource)
		return state
	case "tiered":
		if criteria.RequireSingleGroup && groupCount != 1 {
			state.PolicyReason = fmt.Sprintf("multiple processor groups (%d); keeping system scheduler", groupCount)
			return state
		}
		state.Mode = LocalityModeHybridTiered
		state.TieredRequested = true
		state.PolicyReason = fmt.Sprintf("tiered CPU affinity requested by %s=tiered; delegating P-core thread pinning to engine", hybridSource)
		return state
	}

	if mode == localityEnvExplicit {
		state.RequestedMask = explicitMask
		clipped := explicitMask & allowed & system
		if clipped == 0 {
			state.PolicyReason = fmt.Sprintf("explicit mask 0x%x has empty intersection with allowed mask 0x%x; keeping system scheduler", explicitMask, allowed)
			return state
		}
		state.CandidateMask = clipped
		if clipped == allowed {
			state.PolicyReason = "explicit mask matches original allowed affinity; no change needed"
			return state
		}
		state.Mode = LocalityModeExplicit
		if explicitMask&^(allowed&system) != 0 {
			state.PolicyReason = "explicit mask clipped to allowed process affinity"
		} else {
			state.PolicyReason = envReason
		}
		return state
	}

	if isTieredEnvExplicitEnabled(envCfg.TieredCPUs) {
		if criteria.RequireSingleGroup && groupCount != 1 {
			state.PolicyReason = fmt.Sprintf("multiple processor groups (%d); keeping system scheduler", groupCount)
			return state
		}
		state.Mode = LocalityModeHybridTiered
		state.TieredRequested = true
		state.PolicyReason = "SINAPIS_TCG_TIERED_CPUS already enabled; skipping process-wide affinity"
		return state
	}

	if criteria.RequireSingleGroup && groupCount != 1 {
		state.PolicyReason = fmt.Sprintf("multiple processor groups (%d); keeping system scheduler", groupCount)
		return state
	}

	if len(coreInfoEx) > 0 {
		if topo, err := engine.ParseWindowsProcessorCoreInfoEx(coreInfoEx); err == nil && topo.Valid && topo.IsHybrid {
			selected := selectHybridLocality(topo, allowed, system, criteria)
			// Guard against hybrid multi-L3 topologies (e.g. heterogeneous multi-CCX):
			// if P-cores span multiple L3 domains, fall back to single-L3 selection.
			if selected.Mode == LocalityModeHybridPCore && pMaskSpansMultipleL3(l3Info, selected.CandidateMask) {
				fallback := selectIOSLocality(l3Info, allowed, system, criteria)
				fallback.EnvSetting = envCfg.EngineLocality
				fallback.ProcessorGroupCount = groupCount
				fallback.OriginalMask = allowed
				return fallback
			}
			selected.EnvSetting = envCfg.EngineLocality
			selected.ProcessorGroupCount = groupCount
			selected.OriginalMask = allowed
			return selected
		}
	}

	selected := selectIOSLocality(l3Info, allowed, system, criteria)
	selected.EnvSetting = envCfg.EngineLocality
	selected.ProcessorGroupCount = groupCount
	selected.OriginalMask = allowed
	return selected
}

func pMaskSpansMultipleL3(info []processorInfo, mask uintptr) bool {
	if mask == 0 || len(info) == 0 {
		return false
	}
	hits := 0
	for _, entry := range info {
		if entry.relation != 2 || entry.level != 3 {
			continue
		}
		if entry.cacheType != 0 && entry.cacheType != 2 {
			continue
		}
		if entry.mask&mask != 0 {
			hits++
			if hits > 1 {
				return true
			}
		}
	}
	return false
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
	ProcessorCoreInfoEx() ([]byte, error)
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

func (winAffinityProcessOps) ProcessorCoreInfoEx() ([]byte, error) {
	return engine.QueryWindowsProcessorCoreInfoEx()
}

func (winAffinityProcessOps) LogicalProcessorInfo() ([]processorInfo, error) {
	if err := procGetLogicalProcessorInformation.Find(); err != nil {
		return nil, err
	}
	const maxWin32LPIBytes uint32 = 16 << 20
	entrySize := unsafe.Sizeof(processorInfo{})
	buf := make([]processorInfo, 256)
	size := uint32(uintptr(len(buf)) * entrySize)
	r1, _, callErr := procGetLogicalProcessorInformation.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r1 == 0 {
		if !isWin32Errno(callErr, winErrInsufficientBuffer) || size == 0 || size > maxWin32LPIBytes {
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
	if uintptr(size) > uintptr(len(buf))*entrySize {
		return nil, fmt.Errorf("GetLogicalProcessorInformation returned size %d > buffer %d", size, uintptr(len(buf))*entrySize)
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
	return applyIOSLocalityPolicyWithOps(pid, sourceHandle, localityEnvConfig{EngineLocality: envSetting}, criteria, ops)
}

func applyIOSLocalityPolicyWithOps(pid uint32, sourceHandle uintptr, envCfg localityEnvConfig, criteria LocalityCriteria, ops affinityProcessOps) (*LocalityLease, error) {
	lease := &LocalityLease{
		ops: ops,
		state: LocalityState{
			PID:        pid,
			EnvSetting: envCfg.EngineLocality,
			Mode:       LocalityModeNone,
			GuestCPUs:  criteria.GuestCPUs,
			Criteria:   criteria,
		},
	}
	if pid == 0 {
		lease.state.PolicyReason = "invalid target pid"
		return lease, nil
	}

	hybridMode, hybridSource := parseHybridAffinityOverride(envCfg.CPUAffinity, envCfg.VPhoneCPUs)
	switch hybridMode {
	case "all":
		lease.state.PolicyReason = fmt.Sprintf("disabled by %s=all; keeping system scheduler", hybridSource)
		return lease, nil
	case "tiered":
		lease.state.Mode = LocalityModeHybridTiered
		lease.state.TieredRequested = true
		lease.state.PolicyReason = fmt.Sprintf("tiered CPU affinity requested by %s=tiered; delegating P-core thread pinning to engine", hybridSource)
		return lease, nil
	}

	mode, _, envReason := parseLocalityEnv(envCfg.EngineLocality)
	if mode == localityEnvDisabled || mode == localityEnvInvalid {
		lease.state.PolicyReason = envReason
		return lease, nil
	}
	if mode != localityEnvExplicit && isTieredEnvExplicitEnabled(envCfg.TieredCPUs) {
		lease.state.Mode = LocalityModeHybridTiered
		lease.state.TieredRequested = true
		lease.state.PolicyReason = "SINAPIS_TCG_TIERED_CPUS already enabled; skipping process-wide affinity"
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

	var (
		groupCount uint32 = 1
		coreInfoEx []byte
		l3Info     []processorInfo
	)
	if mode != localityEnvExplicit {
		groupCount, err = ops.ProcessorGroupCount()
		if err != nil {
			lease.state.PolicyReason = "query processor group count failed; keeping system scheduler"
			return lease, err
		}
		lease.state.ProcessorGroupCount = groupCount
		if criteria.RequireSingleGroup && groupCount != 1 {
			lease.state.PolicyReason = fmt.Sprintf("multiple processor groups (%d); keeping system scheduler", groupCount)
			return lease, nil
		}
		if rawCore, coreErr := ops.ProcessorCoreInfoEx(); coreErr == nil && len(rawCore) > 0 {
			coreInfoEx = rawCore
		}
		isHybrid := false
		if len(coreInfoEx) > 0 {
			if topo, parseErr := engine.ParseWindowsProcessorCoreInfoEx(coreInfoEx); parseErr == nil && topo.Valid && topo.IsHybrid {
				isHybrid = true
			}
		}
		l3Info, err = ops.LogicalProcessorInfo()
		if err != nil && !isHybrid {
			lease.state.PolicyReason = "query logical processor topology failed; keeping system scheduler"
			return lease, err
		}
	}

	selected := evaluateIOSLocality(coreInfoEx, l3Info, allowed, system, groupCount, envCfg, criteria)
	selected.PID = pid
	selected.CreationTime = creationTime
	selected.OriginalMask = allowed
	lease.state = selected
	if lease.state.CandidateMask == 0 {
		return lease, nil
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

func localityEnvFromCmd(cmd *exec.Cmd) localityEnvConfig {
	if cmd == nil || len(cmd.Env) == 0 {
		return currentLocalityEnvConfig()
	}
	var cfg localityEnvConfig
	for _, entry := range cmd.Env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch {
		case strings.EqualFold(key, "SINAPIS_ENGINE_LOCALITY"):
			cfg.EngineLocality = val
		case strings.EqualFold(key, "SINAPIS_CPU_AFFINITY"):
			cfg.CPUAffinity = val
		case strings.EqualFold(key, "VPHONE_CPUS"):
			cfg.VPhoneCPUs = val
		case strings.EqualFold(key, "SINAPIS_TCG_TIERED_CPUS"):
			cfg.TieredCPUs = val
		}
	}
	return cfg
}

func planIOSLaunchAffinityWithOps(guestCPUs int, envCfg localityEnvConfig, criteria LocalityCriteria, ops affinityProcessOps, currentHandle uintptr) IOSAffinityPlan {
	criteria.GuestCPUs = guestCPUs
	plan := IOSAffinityPlan{
		Mode:      LocalityModeNone,
		GuestCPUs: guestCPUs,
		envCfg:    envCfg,
		hasEnvCfg: true,
	}

	envMode, _, envReason := parseLocalityEnv(envCfg.EngineLocality)
	if envMode == localityEnvDisabled || envMode == localityEnvInvalid {
		plan.ClearTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) != ""
		plan.PolicyReason = envReason
		return plan
	}

	hybridMode, hybridSource := parseHybridAffinityOverride(envCfg.CPUAffinity, envCfg.VPhoneCPUs)
	switch hybridMode {
	case "all":
		plan.ClearTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) != ""
		plan.PolicyReason = fmt.Sprintf("disabled by %s=all; keeping system scheduler", hybridSource)
		return plan
	case "invalid":
		plan.ClearTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) != ""
		plan.PolicyReason = fmt.Sprintf("unrecognized %s value; keeping system scheduler", hybridSource)
		return plan
	case "tiered":
		if criteria.RequireSingleGroup {
			if groupCount, gerr := ops.ProcessorGroupCount(); gerr != nil || groupCount != 1 {
				plan.ClearTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) != ""
				plan.PolicyReason = fmt.Sprintf("multiple processor groups (%d) or group query failed; keeping system scheduler", groupCount)
				return plan
			}
		}
		plan.Mode = LocalityModeHybridTiered
		plan.InjectTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) == ""
		plan.PolicyReason = fmt.Sprintf("tiered CPU affinity requested by %s=tiered; delegating P-core thread pinning to engine", hybridSource)
		return plan
	}

	if envMode != localityEnvExplicit && isTieredEnvExplicitEnabled(envCfg.TieredCPUs) {
		if criteria.RequireSingleGroup {
			if groupCount, gerr := ops.ProcessorGroupCount(); gerr != nil || groupCount != 1 {
				plan.ClearTieredEnv = true
				plan.PolicyReason = fmt.Sprintf("multiple processor groups (%d) or group query failed; keeping system scheduler", groupCount)
				return plan
			}
		}
		plan.Mode = LocalityModeHybridTiered
		plan.PolicyReason = "SINAPIS_TCG_TIERED_CPUS already enabled; skipping process-wide affinity"
		return plan
	}

	allowed, system, err := ops.GetAffinityMask(currentHandle)
	if err != nil {
		plan.PolicyReason = "query current process affinity mask failed; keeping system scheduler"
		return plan
	}

	var (
		groupCount uint32 = 1
		coreInfoEx []byte
		l3Info     []processorInfo
	)
	if envMode != localityEnvExplicit {
		groupCount, err = ops.ProcessorGroupCount()
		if err != nil {
			plan.PolicyReason = "query processor group count failed; keeping system scheduler"
			return plan
		}
		if criteria.RequireSingleGroup && groupCount != 1 {
			plan.PolicyReason = fmt.Sprintf("multiple processor groups (%d); keeping system scheduler", groupCount)
			return plan
		}
		if rawCore, coreErr := ops.ProcessorCoreInfoEx(); coreErr == nil && len(rawCore) > 0 {
			coreInfoEx = rawCore
		}
		isHybrid := false
		if len(coreInfoEx) > 0 {
			if topo, parseErr := engine.ParseWindowsProcessorCoreInfoEx(coreInfoEx); parseErr == nil && topo.Valid && topo.IsHybrid {
				isHybrid = true
			}
		}
		l3Info, err = ops.LogicalProcessorInfo()
		if err != nil && !isHybrid {
			plan.PolicyReason = "query logical processor topology failed; keeping system scheduler"
			return plan
		}
	}

	state := evaluateIOSLocality(coreInfoEx, l3Info, allowed, system, groupCount, envCfg, criteria)
	plan.Mode = state.Mode
	plan.CandidateMask = state.CandidateMask
	plan.PCores = state.PCores
	plan.PLogicalCPUs = state.PLogicalCPUs
	plan.PolicyReason = state.PolicyReason
	switch state.Mode {
	case LocalityModeHybridTiered:
		plan.InjectTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) == ""
	case LocalityModeExplicit, LocalityModeMultiL3, LocalityModeHybridPCore:
		plan.EnableProcessLocality = state.CandidateMask != 0
		plan.ClearTieredEnv = strings.TrimSpace(envCfg.TieredCPUs) != ""
	}
	return plan
}

// planIOSLaunchAffinity decides before process launch whether to inject
// SINAPIS_TCG_TIERED_CPUS=1 (hybrid scarce P-core / explicit tiered mode) or
// arm process-level LocalityLease pinning on first display (hybrid abundant
// P-core / AMD multi-L3 / explicit mask).
func planIOSLaunchAffinity(cmd *exec.Cmd, specCPUs int) IOSAffinityPlan {
	var args []string
	if cmd != nil {
		args = cmd.Args
	}
	guestCPUs := effectiveCommandCPUs(specCPUs, args)
	return planIOSLaunchAffinityWithOps(
		guestCPUs,
		localityEnvFromCmd(cmd),
		defaultIOSLocalityCriteria(),
		winAffinityProcessOps{},
		uintptr(windows.CurrentProcess()),
	)
}

// applyIOSLocality evaluates and applies L3 or hybrid P-core affinity to child
// and returns an explicit LocalityLease with recorded masks, identity, policy
// reason, and a Revert() method (D07/D08).
func applyIOSLocality(child *os.Process) (*LocalityLease, error) {
	return applyIOSLocalityForCPUs(child, 0)
}

func applyIOSLocalityForCPUs(child *os.Process, guestCPUs int) (*LocalityLease, error) {
	criteria := defaultIOSLocalityCriteria()
	criteria.GuestCPUs = guestCPUs
	if child == nil || child.Pid <= 0 || child.Pid == os.Getpid() {
		return &LocalityLease{
			state: LocalityState{
				Mode:         LocalityModeNone,
				GuestCPUs:    guestCPUs,
				Criteria:     criteria,
				PolicyReason: "invalid or self target process",
			},
		}, nil
	}
	var (
		lease *LocalityLease
		err   error
	)
	envCfg := lookupIOSLocalityPlanEnv(child.Pid)
	ops := winAffinityProcessOps{}
	withErr := child.WithHandle(func(h uintptr) {
		lease, err = applyIOSLocalityPolicyWithOps(uint32(child.Pid), h, envCfg, criteria, ops)
	})
	if lease == nil {
		if withErr != nil {
			return &LocalityLease{
				state: LocalityState{
					PID:          uint32(child.Pid),
					EnvSetting:   envCfg.EngineLocality,
					Mode:         LocalityModeNone,
					GuestCPUs:    guestCPUs,
					Criteria:     criteria,
					PolicyReason: fmt.Sprintf("process handle unavailable: %v", withErr),
				},
			}, withErr
		}
		return &LocalityLease{
			state: LocalityState{
				PID:          uint32(child.Pid),
				EnvSetting:   envCfg.EngineLocality,
				Mode:         LocalityModeNone,
				GuestCPUs:    guestCPUs,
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
	localityPlanEnvReg = map[uint32]localityEnvConfig{}
)

func recordIOSLocalityPlanEnv(pid int, plan IOSAffinityPlan) {
	if pid <= 0 || !plan.hasEnvCfg {
		return
	}
	cfg := plan.envCfg
	if plan.ClearTieredEnv {
		cfg.TieredCPUs = ""
	}
	localityRegistryMu.Lock()
	localityPlanEnvReg[uint32(pid)] = cfg
	localityRegistryMu.Unlock()
}

func lookupIOSLocalityPlanEnv(pid int) localityEnvConfig {
	if pid > 0 {
		localityRegistryMu.Lock()
		cfg, ok := localityPlanEnvReg[uint32(pid)]
		localityRegistryMu.Unlock()
		if ok {
			return cfg
		}
	}
	return currentLocalityEnvConfig()
}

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
	delete(localityPlanEnvReg, uint32(pid))
	localityRegistryMu.Unlock()
	if lease != nil {
		_ = lease.Close()
	}
}

// setIOSLocality preserves the existing daemon entry point used on first
// interactive display, applying verified L3/hybrid locality and registering its
// explicit Revert() lease while notifying the engine lifecycle controller.
func setIOSLocality(child *os.Process) {
	setIOSLocalityForCPUs(child, 0)
}

func setIOSLocalityForCPUs(child *os.Process, guestCPUs int) {
	if child == nil || child.Pid <= 0 || child.Pid == os.Getpid() {
		return
	}
	// A dead or unavailable process must not recreate a detached lease.
	notifyEngineFirstDisplayForCPUs(child, guestCPUs)
}
