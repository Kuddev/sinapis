package engine

import (
	"fmt"
	"os"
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
