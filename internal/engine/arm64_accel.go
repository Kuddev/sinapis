package engine

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/Kuddev/sinapis/internal/scheduler"
)

// ARM64AccelProfile describes CPU and MMU assumptions, not a board or OS.
type ARM64AccelProfile string

const (
	ARM64AppleGXF ARM64AccelProfile = "apple-gxf"
	ARM64Generic  ARM64AccelProfile = "generic-arm64"

	DefaultTCG_TBSize = 2048
)

type ARM64TCGOptions struct {
	CPUs, TranslationThreads int
	MemoryGiB                int // Configured guest RAM, independent of board topology.
	TBSizeMB                 int // Explicit override; zero selects the automatic budget.
	available                func() (uint64, error)
	getenv                   func(string) string
	hostCPUs                 int
	hostTopology             *HostCPUTopology
}

type ARM64TCGConfig struct {
	CPUs  int
	Accel string   // Value of -accel, without any machine-specific topology.
	Env   []string // Defaults to append to the inherited environment.
}

// A return-stack hit jumps directly to its translation block. Prefetching
// the jump cache on every BL/BLR only helps a later lookup on a miss.
func appleReturnPrefetch(arch, ras, lookup string) string {
	if arch == "amd64" && ras != "0" && lookup != "0" {
		return "0"
	}
	return "2"
}

// Windows probes the shared RAM section for 16 KiB views and falls back
// to indexed mappings. Window placement is a separate per-CPU decision.
func windowsShadowDefaults(goos, arch string, getenv func(string) string) []string {
	if goos != "windows" || arch != "amd64" {
		return nil
	}
	switch getenv("SINAPIS_TCG_SHADOW") {
	case "fastread", "fastverify", "fastrw", "fastrwverify":
	default:
		return nil
	}
	var defaults []string
	for _, key := range []string{"SINAPIS_TCG_SHADOW_LAYOUT", "SINAPIS_TCG_SHADOW_BASE"} {
		if getenv(key) == "" {
			defaults = append(defaults, key+"=auto")
		}
	}
	return defaults
}

// appleTCGFeatureDefaults enables long translation blocks and the compact
// external TB arena by default for Apple GXF guests unless the caller already
// configured either the Sinapis or legacy vphone environment variable.
func appleTCGFeatureDefaults(getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}
	var defaults []string
	if strings.TrimSpace(getenv("SINAPIS_TCG_LONG_TB")) == "" && strings.TrimSpace(getenv("VPHONE_LONG_TB")) == "" {
		defaults = append(defaults, "SINAPIS_TCG_LONG_TB=3")
	}
	if strings.TrimSpace(getenv("SINAPIS_TCG_TB_ARENA")) == "" && strings.TrimSpace(getenv("VPHONE_TB_ARENA")) == "" {
		defaults = append(defaults, "SINAPIS_TCG_TB_ARENA=1")
	}
	return defaults
}

func isDisabledEnvValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "off", "false", "no", "disable", "disabled":
		return true
	default:
		return false
	}
}

func isTruthyEnvValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "on", "true", "yes", "enable", "enabled":
		return true
	default:
		return false
	}
}

// tbArenaEnabled reports whether the external 192-byte compact TB arena is
// active for profile under getenv. ARM64AppleGXF enables it by default unless
// disabled via SINAPIS_TCG_TB_ARENA or VPHONE_TB_ARENA.
func tbArenaEnabled(profile ARM64AccelProfile, getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := strings.TrimSpace(getenv("SINAPIS_TCG_TB_ARENA")); v != "" {
		if isDisabledEnvValue(v) {
			return false
		}
		if isTruthyEnvValue(v) {
			return true
		}
		return profile == ARM64AppleGXF
	}
	if v := strings.TrimSpace(getenv("VPHONE_TB_ARENA")); v != "" {
		if isDisabledEnvValue(v) {
			return false
		}
		if isTruthyEnvValue(v) {
			return true
		}
		return profile == ARM64AppleGXF
	}
	return profile == ARM64AppleGXF
}

// tbArenaOverheadMiB estimates the peak external TB metadata commit overhead
// (~35% / tb_size*3/8 at full code-cache occupancy) when tb_arena is enabled.
func tbArenaOverheadMiB(tbMiB int) int {
	if tbMiB <= 0 {
		return 0
	}
	return (tbMiB*3 + 7) / 8
}

// fitTBSizeFromBudgetMiB returns the largest 128 MiB-aligned code cache size
// whose total commit (tb_size + arena overhead when enabled) stays within
// budgetMiB.
func fitTBSizeFromBudgetMiB(budgetMiB uint64, arenaEnabled bool) int {
	const maxFitMiB uint64 = 16384
	if budgetMiB > maxFitMiB {
		budgetMiB = maxFitMiB
	}
	if !arenaEnabled {
		return int(budgetMiB/128) * 128
	}
	// Since tb + tb*3/8 = tb*11/8 for 128 MiB multiples, floor(budget*8/11)
	// rounded down to 128 MiB guarantees tb + tbArenaOverheadMiB(tb) <= budget.
	return int(((budgetMiB*8)/11)/128) * 128
}

func (profile ARM64AccelProfile) TCG(opts ARM64TCGOptions) (ARM64TCGConfig, error) {
	var cfg ARM64TCGConfig
	getenv := opts.getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	switch profile {
	case ARM64AppleGXF:
		neon := "1"
		if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
			// 四通道像素读写只在引擎确认 AVX2 和单页普通内存命中后批量执行。
			neon = "pixels"
		}
		for _, setting := range []string{
			"VPHONE_TARGET_PAGE_BITS=14",
			"VPHONE_TLB_RANGE_PAGES=1",
			"VPHONE_XPAGE_LINKS=1",
			"VPHONE_FAST_CNT=1",
			"VPHONE_RET_PREFETCH=" + appleReturnPrefetch(runtime.GOARCH, getenv("VPHONE_RAS"), getenv("VPHONE_INLINE_LOOKUP")),
			"QEMU_TLB_UNSYNCED=2",
			"SINAPIS_TCG_NEON=" + neon,
		} {
			name, _, _ := strings.Cut(setting, "=")
			if getenv(name) == "" {
				cfg.Env = append(cfg.Env, setting)
			}
		}
		cfg.Env = append(cfg.Env, appleTCGFeatureDefaults(getenv)...)
		cfg.Env = append(cfg.Env, windowsShadowDefaults(runtime.GOOS, runtime.GOARCH, getenv)...)
	case ARM64Generic:
		// Use QEMU's native page size and TLB synchronization defaults.
	default:
		return cfg, fmt.Errorf("未知 ARM64 转译配置 %q", profile)
	}
	cfg.CPUs = opts.CPUs
	if opts.TranslationThreads > 0 {
		cfg.CPUs = opts.TranslationThreads
	}
	if cfg.CPUs <= 0 {
		hostCPUs := opts.hostCPUs
		if hostCPUs <= 0 {
			hostCPUs = runtime.NumCPU()
		}
		var topo HostCPUTopology
		if opts.hostTopology != nil {
			topo = *opts.hostTopology
		} else {
			topo = probeHostCPUTopology()
		}
		cfg.CPUs = recommendedTranslationThreadsForTopology(hostCPUs, topo, getenv)
	}
	available := opts.available
	if available == nil {
		available = scheduler.AvailableMemory
	}
	cfg.Accel = fmt.Sprintf("tcg,thread=multi,tb-size=%d", profile.resolveTBSizeMBWithEnv(opts, runtime.GOOS, runtime.GOARCH, available, getenv))
	return cfg, nil
}

// RecommendedTranslationThreads reserves two logical CPUs on larger hosts,
// one on hosts with at most four. The SEP gets a separate QEMU slot.
func RecommendedTranslationThreads(hostCPUs int) int {
	if hostCPUs <= 4 {
		return max(1, hostCPUs-1)
	}
	return min(8, hostCPUs-2)
}

// RecommendedTBSizeMB sizes the shared TCG code cache, not guest RAM.
func RecommendedTBSizeMB(hostMemoryGiB int) int {
	return recommendedTBSizeMB(hostMemoryGiB, runtime.GOOS, runtime.GOARCH)
}

func recommendedTBSizeMB(hostMemoryGiB int, goos, arch string) int {
	switch {
	// Live iOS 26.6.2 boot generates ~1.39 GiB of translated code before the
	// first third-party app launches. Size 16–24+ GiB Windows hosts to keep
	// the boot and foreground app working set resident without TB flushes
	// (x86-64 TCG rel32 direct jumps cap the buffer at 2048 MiB).
	case goos == "windows" && hostMemoryGiB >= 24:
		return 2048
	case goos == "windows" && hostMemoryGiB >= 16:
		return 1536
	case goos == "windows" && hostMemoryGiB <= 0:
		return 1024
	case hostMemoryGiB <= 0:
		return DefaultTCG_TBSize
	case hostMemoryGiB < 12:
		return 512
	case hostMemoryGiB < 16:
		return 1024
	// The x86-64 TCG backend patches direct jumps with a signed rel32.
	case goos == "linux" && arch == "arm64" && hostMemoryGiB >= 32:
		return 3072
	case goos == "linux" && arch == "arm64" && hostMemoryGiB >= 24:
		return 2560
	default:
		return DefaultTCG_TBSize
	}
}

// ampleFreeMemoryFor4GiB returns the minimum available host RAM required before
// a standard 4 GiB guest lifts low-memory ceilings.
// On Windows, 6 GiB matches the 4 GiB guest + 2 GiB scheduler headroom admission
// threshold; the 4–6 GiB band uses a balanced 768 MiB TB / 256 MiB pipeline tier.
func ampleFreeMemoryFor4GiB(goos string) uint64 {
	if goos == "windows" {
		return 6 << 30
	}
	return 12 << 30
}

func (profile ARM64AccelProfile) resolveTBSizeMB(opts ARM64TCGOptions, available func() (uint64, error)) int {
	return profile.resolveTBSizeMBFor(opts, runtime.GOOS, runtime.GOARCH, available)
}

func (profile ARM64AccelProfile) resolveTBSizeMBFor(opts ARM64TCGOptions, goos, arch string, available func() (uint64, error)) int {
	return profile.resolveTBSizeMBWithEnv(opts, goos, arch, available, os.Getenv)
}

func (profile ARM64AccelProfile) resolveTBSizeMBWithEnv(opts ARM64TCGOptions, goos, arch string, available func() (uint64, error), getenv func(string) string) int {
	if getenv == nil {
		getenv = os.Getenv
	}
	option := opts.TBSizeMB
	if option <= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(getenv("SINAPIS_TCG_TB_SIZE"))); err == nil {
			option = n
		}
	}
	free, freeErr := available()
	budget, low := lowMemoryBudget(opts.MemoryGiB)
	winBalanced4GiB := goos == "windows" && opts.MemoryGiB == 4 && freeErr == nil && free >= 4<<30 && free < 6<<30
	strictLow := low && (opts.MemoryGiB < 4 || freeErr != nil || free < ampleFreeMemoryFor4GiB(goos))

	arenaEnabled := tbArenaEnabled(profile, getenv)
	tbCommitBytes := func(tbMiB int) uint64 {
		totalMiB := tbMiB
		if arenaEnabled {
			totalMiB += tbArenaOverheadMiB(tbMiB)
		}
		return uint64(totalMiB) << 20
	}
	reserved := uint64(max(0, opts.MemoryGiB))<<30 + scheduler.HeadroomBytes

	// Single source of truth for Apple GXF dynamic headroom cap so explicit
	// SINAPIS_TCG_TB_SIZE never degrades below the automatic budget on hosts
	// with ample free RAM, while failed probes and low-RAM hosts keep strict caps.
	appleDynamicCap := 0
	if profile == ARM64AppleGXF && freeErr == nil && arch == "amd64" && free > reserved {
		spareMiB := (free - reserved) >> 20
		switch {
		case opts.MemoryGiB == 3 && goos == "windows" && free >= reserved+tbCommitBytes(512):
			appleDynamicCap = min(1536, fitTBSizeFromBudgetMiB(spareMiB, arenaEnabled))
		case opts.MemoryGiB >= 4 && (goos == "linux" || goos == "windows") && free >= reserved+tbCommitBytes(512):
			appleDynamicCap = min(2048, fitTBSizeFromBudgetMiB(spareMiB, arenaEnabled))
		}
	}

	if option > 0 {
		limit := 4096
		if winBalanced4GiB {
			return min(768, max(256, option))
		}
		if strictLow {
			capMiB := max(budget.tbMiB, appleDynamicCap)
			return min(capMiB, max(256, option))
		}
		if arch == "amd64" || goos == "windows" {
			limit = 2048
		}
		return min(limit, max(256, option))
	}

	// 3 GiB iOS 来宾在 256/384 MiB 缓存下反复整表清空。使用实际空闲余量
	// （启用 tb_arena 时同时计入外部 TB 元数据峰值），不挤占调度器预留。
	if profile == ARM64AppleGXF && opts.MemoryGiB == 3 && appleDynamicCap >= 512 {
		return appleDynamicCap
	}
	// Default 6+ GiB iOS guests: use actual free headroom above guest RAM +
	// scheduler headroom instead of passing free GiB into total-RAM tiers.
	if profile == ARM64AppleGXF && opts.MemoryGiB >= 5 && appleDynamicCap >= 512 {
		return appleDynamicCap
	}
	// A 4 GiB iOS guest on x86-64 translates ~1.39 GiB of code at boot.
	// Grow the cache only if the whole tier (plus TB arena metadata peak when
	// enabled) fits beyond guest RAM and scheduler headroom. Smaller hosts keep
	// their existing pressure tiers.
	if profile == ARM64AppleGXF && opts.MemoryGiB == 4 && arch == "amd64" &&
		(goos == "linux" || goos == "windows") && freeErr == nil {
		switch {
		case free >= reserved+tbCommitBytes(2048):
			return 2048
		case free >= reserved+tbCommitBytes(1536):
			return 1536
		}
	}

	// Windows keeps a balanced tier when only 4–6 GiB is available. When
	// tb_arena is enabled and net spare RAM cannot cover tier + arena overhead,
	// scale the code-cache tier down so tb_size + arena_est stays within budget.
	if goos == "windows" && opts.MemoryGiB == 4 && freeErr == nil {
		tier := 256
		switch {
		case free >= 24<<30:
			tier = 2048
		case free >= 12<<30:
			tier = 1536
		case free >= 8<<30:
			tier = 1280
		case free >= 6<<30:
			tier = 1024
		case free >= 4<<30:
			tier = 768
		case free >= 2<<30:
			tier = 512
		}
		if arenaEnabled && free < reserved+tbCommitBytes(tier) {
			budgetMiB := uint64(tier)
			if free > reserved {
				if spareMiB := (free - reserved) >> 20; spareMiB > budgetMiB {
					budgetMiB = spareMiB
				}
			}
			return max(256, min(tier, fitTBSizeFromBudgetMiB(budgetMiB, true)))
		}
		return tier
	}

	// Leave space for guest RAM and the scheduler before rounding down
	// to 128 MiB increments. Keep the platform fallback if probing fails.
	limit := recommendedTBSizeMB(0, goos, arch)
	if freeErr == nil {
		if free <= reserved {
			return 256
		}
		spareMB := (free - reserved) >> 20
		limit = min(recommendedTBSizeMB(int(free>>30), goos, arch), max(256, fitTBSizeFromBudgetMiB(spareMB, arenaEnabled)))
	}
	if strictLow {
		limit = min(limit, budget.tbMiB)
	}
	return limit
}
