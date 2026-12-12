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

func (profile ARM64AccelProfile) TCG(opts ARM64TCGOptions) (ARM64TCGConfig, error) {
	var cfg ARM64TCGConfig
	switch profile {
	case ARM64AppleGXF:
		for _, setting := range []string{
			"VPHONE_TARGET_PAGE_BITS=14",
			"VPHONE_TLB_RANGE_PAGES=1",
			"VPHONE_XPAGE_LINKS=1",
			"VPHONE_FAST_CNT=1",
			"VPHONE_RET_PREFETCH=" + appleReturnPrefetch(runtime.GOARCH, os.Getenv("VPHONE_RAS"), os.Getenv("VPHONE_INLINE_LOOKUP")),
			"QEMU_TLB_UNSYNCED=2",
		} {
			name, _, _ := strings.Cut(setting, "=")
			if os.Getenv(name) == "" {
				cfg.Env = append(cfg.Env, setting)
			}
		}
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
	cfg.Accel = fmt.Sprintf("tcg,thread=multi,tb-size=%d", resolveTBSizeMB(opts, scheduler.AvailableMemory))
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
	case goos == "windows" && hostMemoryGiB >= 32:
		return 1536
	case goos == "windows" && hostMemoryGiB >= 24:
		return 1280
	case goos == "windows" && (hostMemoryGiB <= 0 || hostMemoryGiB >= 16):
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

func resolveTBSizeMB(opts ARM64TCGOptions, available func() (uint64, error)) int {
	option := opts.TBSizeMB
	if option <= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("SINAPIS_TCG_TB_SIZE"))); err == nil {
			option = n
		}
	}
	budget, low := lowMemoryBudget(opts.MemoryGiB)
	if option > 0 {
		limit := 4096
		if low {
			return min(budget.tbMiB, max(256, option))
		}
		if runtime.GOARCH == "amd64" || runtime.GOOS == "windows" {
			limit = 2048
		}
		return min(limit, max(256, option))
	}

	// Leave space for guest RAM and the scheduler before rounding down
	// to 128 MiB increments. Keep the platform fallback if probing fails.
	limit := RecommendedTBSizeMB(0)
	if free, err := available(); err == nil {
		reserved := uint64(max(0, opts.MemoryGiB))<<30 + scheduler.HeadroomBytes
		if free <= reserved {
			return 256
		}
		spareMB := (free - reserved) >> 20
		limit = min(RecommendedTBSizeMB(int(free>>30)), max(256, int(spareMB/128)*128))
	}
	if low {
		limit = min(limit, budget.tbMiB)
	}
	return limit
}
