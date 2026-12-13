package engine

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Ceilings apply to the whole VM, not each translation thread. Pipeline
// memory bounds the runtime memo, not active GPU resources or driver heaps.
type nativeBudget struct {
	tbMiB, l2MiB, textures                int
	pipelineMiB, pipelineDiskMiB, mesaMiB int
}

func lowMemoryBudget(guestGiB int) (nativeBudget, bool) {
	switch guestGiB {
	case 1, 2:
		return nativeBudget{256, 8, 2, 32, 256, 64}, true
	case 3:
		return nativeBudget{384, 16, 2, 64, 512, 128}, true
	case 4:
		return nativeBudget{512, 32, 3, 96, 768, 192}, true
	}
	return nativeBudget{}, false
}

// constrainedMemoryBudget applies low-memory ceilings strictly for 1–3 GiB
// guests, and for 4 GiB guests according to available host RAM. On Windows
// with 4–6 GiB AvailPhys, the balanced tier keeps metal2vulkan's 256 MiB
// default pipeline memo capacity instead of dropping to 96 MiB, while capping
// the Mesa disk shader cache at 256 MiB.
func constrainedMemoryBudget(guestGiB int, available func() (uint64, error)) (nativeBudget, bool) {
	return constrainedMemoryBudgetFor(guestGiB, runtime.GOOS, available)
}

func constrainedMemoryBudgetFor(guestGiB int, goos string, available func() (uint64, error)) (nativeBudget, bool) {
	budget, low := lowMemoryBudget(guestGiB)
	if !low {
		return nativeBudget{}, false
	}
	if guestGiB < 4 || available == nil {
		return budget, true
	}
	free, err := available()
	if err != nil {
		return budget, true
	}
	if goos == "windows" {
		if free >= 6<<30 {
			return nativeBudget{}, false
		}
		if free >= 4<<30 {
			return nativeBudget{768, 32, 3, 256, 768, 256}, true
		}
		return budget, true
	}
	if free >= ampleFreeMemoryFor4GiB(goos) {
		return nativeBudget{}, false
	}
	return budget, true
}

// Respect existing smaller caps. Unrecognized or oversized values cannot
// override a low-memory tier inherited by a device from the launcher.
func cappedMiB(key string, ceiling int, suffix string) string {
	setting := strings.TrimSpace(os.Getenv(key))
	if strings.HasSuffix(setting, suffix) {
		n, err := strconv.Atoi(strings.TrimSuffix(setting, suffix))
		if err == nil && n > 0 {
			ceiling = min(ceiling, n)
		}
	}
	return fmt.Sprintf("%s=%d%s", key, ceiling, suffix)
}

func (b nativeBudget) displayEnv() []string {
	return []string{
		cappedMiB("SINAPIS_PIPELINE_MEMORY_MIB", b.pipelineMiB, ""),
		cappedMiB("SINAPIS_PIPELINE_DISK_MIB", b.pipelineDiskMiB, ""),
		cappedMiB("MESA_SHADER_CACHE_MAX_SIZE", b.mesaMiB, "M"),
		fmt.Sprintf("SINAPIS_FRAME_TEXTURES=%d", b.textures),
	}
}
