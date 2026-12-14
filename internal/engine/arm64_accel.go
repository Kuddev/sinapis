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

func (profile ARM64AccelProfile) TCG(opts ARM64TCGOptions) (ARM64TCGConfig, error) {
	var cfg ARM64TCGConfig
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
			"VPHONE_RET_PREFETCH=" + appleReturnPrefetch(runtime.GOARCH, os.Getenv("VPHONE_RAS"), os.Getenv("VPHONE_INLINE_LOOKUP")),
			"QEMU_TLB_UNSYNCED=2",
			"SINAPIS_TCG_NEON=" + neon,
		} {
			name, _, _ := strings.Cut(setting, "=")
			if os.Getenv(name) == "" {
				cfg.Env = append(cfg.Env, setting)
			}
		}
		cfg.Env = append(cfg.Env, windowsShadowDefaults(runtime.GOOS, runtime.GOARCH, os.Getenv)...)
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
		cfg.CPUs = RecommendedTranslationThreads(runtime.NumCPU())
	}
	available := opts.available
	if available == nil {
		available = scheduler.AvailableMemory
	}
	cfg.Accel = fmt.Sprintf("tcg,thread=multi,tb-size=%d", profile.resolveTBSizeMB(opts, available))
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
	option := opts.TBSizeMB
	if option <= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("SINAPIS_TCG_TB_SIZE"))); err == nil {
			option = n
		}
	}
	free, freeErr := available()
	budget, low := lowMemoryBudget(opts.MemoryGiB)
	winBalanced4GiB := goos == "windows" && opts.MemoryGiB == 4 && freeErr == nil && free >= 4<<30 && free < 6<<30
	strictLow := low && (opts.MemoryGiB < 4 || freeErr != nil || free < ampleFreeMemoryFor4GiB(goos))
	if option > 0 {
		limit := 4096
		if winBalanced4GiB {
			return min(768, max(256, option))
		}
		if strictLow {
			return min(budget.tbMiB, max(256, option))
		}
		if arch == "amd64" || goos == "windows" {
			limit = 2048
		}
		return min(limit, max(256, option))
	}

	reserved := uint64(max(0, opts.MemoryGiB))<<30 + scheduler.HeadroomBytes
	// 3 GiB iOS 来宾在 256 MiB 缓存下反复整表清空。只给自动档使用实际余量，
	// 不挤占调度器预留，也不放宽手动指定值、图形缓存或其他来宾的限制。
	if profile == ARM64AppleGXF && opts.MemoryGiB == 3 && goos == "windows" &&
		arch == "amd64" && freeErr == nil && free >= reserved+512<<20 {
		spareMiB := (free - reserved) >> 20
		return min(1536, int(spareMiB/128)*128)
	}
	// A 4 GiB iOS guest on x86-64 translates ~1.39 GiB of code at boot.
	// Grow the cache only if the whole tier fits beyond guest RAM and
	// scheduler headroom. Smaller hosts keep their existing pressure tiers.
	if profile == ARM64AppleGXF && opts.MemoryGiB == 4 && arch == "amd64" &&
		(goos == "linux" || goos == "windows") && freeErr == nil {
		switch {
		case free >= reserved+2048<<20:
			return 2048
		case free >= reserved+1536<<20:
			return 1536
		}
	}

	// Windows keeps a balanced tier when only 4–6 GiB is available.
	if goos == "windows" && opts.MemoryGiB == 4 && freeErr == nil {
		switch {
		case free >= 24<<30:
			return 2048
		case free >= 12<<30:
			return 1536
		case free >= 8<<30:
			return 1280
		case free >= 6<<30:
			return 1024
		case free >= 4<<30:
			return 768
		case free >= 2<<30:
			return 512
		default:
			return 256
		}
	}

	// Leave space for guest RAM and the scheduler before rounding down
	// to 128 MiB increments. Keep the platform fallback if probing fails.
	limit := recommendedTBSizeMB(0, goos, arch)
	if freeErr == nil {
		if free <= reserved {
			return 256
		}
		spareMB := (free - reserved) >> 20
		limit = min(recommendedTBSizeMB(int(free>>30), goos, arch), max(256, int(spareMB/128)*128))
	}
	if strictLow {
		limit = min(limit, budget.tbMiB)
	}
	return limit
}
