package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// EffectiveHostCPUs accounts for affinity and Linux cgroup v2 CPU time.
// GOMAXPROCS limits the Go launcher, not the child engine.
func EffectiveHostCPUs() int {
	n := runtime.NumCPU()
	if runtime.GOOS != "linux" {
		return n
	}
	raw, _ := os.ReadFile("/proc/self/cgroup")
	rel := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if suffix, ok := strings.CutPrefix(line, "0::/"); ok && filepath.IsLocal(suffix) {
			rel = suffix
			break
		}
	}
	for dir := filepath.Join("/sys/fs/cgroup", rel); ; dir = filepath.Dir(dir) {
		if data, err := os.ReadFile(filepath.Join(dir, "cpu.max")); err == nil {
			n = quotaCPUs(n, string(data))
		}
		if dir == "/sys/fs/cgroup" {
			return n
		}
	}
}

func quotaCPUs(n int, value string) int {
	fields := strings.Fields(value)
	if len(fields) != 2 {
		return n
	}
	q, err := strconv.ParseUint(fields[0], 10, 63)
	period, e := strconv.ParseUint(fields[1], 10, 63)
	if err != nil || e != nil || q == 0 || period == 0 {
		return n
	}
	return int(min(uint64(n), max(1, q/period)))
}

// Reserve one SEP execution slot and at least one software renderer worker on
// hosts that may fall back to llvmpipe. On Windows normal boots with hardware
// GPU rendering, a 4-core host keeps 3 translation threads instead of reserving
// an extra core for llvmpipe. The provisioning cap lasts only until this engine
// exits. A normal start honors an explicit translation override.
func iosThreads(host, cpus, override int, first bool, lp string) (int, int) {
	return iosThreadsForOS("linux", host, cpus, override, first, lp, "")
}

func iosThreadsForOS(goos string, host, cpus, override int, first bool, lp, swRenderer string) (int, int) {
	return iosThreadsForTopology(goos, host, HostCPUTopology{}, cpus, override, first, lp, swRenderer, nil)
}

func iosThreadsForTopology(goos string, host int, topo HostCPUTopology, cpus, override int, first bool, lp, swRenderer string, getenv func(string) string) (int, int) {
	if override > 0 {
		cpus = override
	}
	if cpus <= 0 {
		cpus = recommendedTranslationThreadsForTopology(host, topo, getenv)
	}
	if cpus > 31 {
		return cpus, 0
	} // Let board validation reject a missing SEP slot.
	reserveSoftwareCore := goos != "windows" || strings.TrimSpace(swRenderer) == "1"
	if first || (host <= 4 && override <= 0 && (reserveSoftwareCore || host <= 3)) {
		cpus = min(cpus, max(1, host-2))
		if first {
			cpus = min(cpus, 4)
		}
	} else if host == 4 && override <= 0 {
		cpus = min(cpus, 3)
	}
	workers := max(1, min(4, host-cpus-1))
	if first {
		workers = min(workers, 2)
	}
	if explicit, err := strconv.Atoi(lp); err == nil && explicit > 0 {
		if !first && host > 4 {
			return cpus, explicit
		}
		workers = min(workers, explicit)
	}
	return cpus, workers
}
