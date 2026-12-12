package vm

import (
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// MemoryBudget reports the native engine's launch parameters. A zero field
// means no explicit budget was observed for that component.
type MemoryBudget struct {
	GuestGiB        uint32 `json:"guest_gib,omitempty"`
	TCGTBSizeMiB    uint32 `json:"tcg_tb_size_mib,omitempty"`
	QCOW2L2CacheMiB uint32 `json:"qcow2_l2_cache_mib,omitempty"`
	F7TextureSlots  uint32 `json:"f7_texture_slots,omitempty"`
}

// CaptureMemoryBudget runs once at launch. Host memory pressure, overrides
// and the active disk may all differ from the defaults for this VM's tier.
func (r *Record) CaptureMemoryBudget(cmd *exec.Cmd) {
	r.MemoryBudget = MemoryBudget{}
	if r.NativeGuestID() == "" || cmd == nil {
		return
	}
	b := &r.MemoryBudget
	for i := 1; i+1 < len(cmd.Args); i++ {
		arg := cmd.Args[i+1]
		switch cmd.Args[i] {
		case "-m":
			b.GuestGiB = budgetNumber(arg, "G")
		case "-accel":
			if strings.HasPrefix(arg, "tcg,") {
				b.TCGTBSizeMiB = budgetNumber(engineOption(arg, "tb-size"), "")
			}
		case "-drive":
			if engineOption(arg, "id") == "root-pci" && engineOption(arg, "format") == "qcow2" {
				b.QCOW2L2CacheMiB = budgetNumber(engineOption(arg, "l2-cache-size"), "M")
			}
		case "-M":
			if engineOption(arg, "memory-backend") == "ram0" {
				b.F7TextureSlots = frameTextureSlots(cmd.Environ())
			}
		}
	}
}

func engineOption(arg, key string) string {
	for item := range strings.SplitSeq(arg, ",") {
		if k, v, ok := strings.Cut(item, "="); ok && k == key {
			return v
		}
	}
	return ""
}

func budgetNumber(value, suffix string) uint32 {
	raw, ok := strings.CutSuffix(value, suffix)
	if !ok {
		return 0
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// F7 v1 uses three slots unless the engine sees exactly "2".
func frameTextureSlots(env []string) uint32 {
	const key = "SINAPIS_FRAME_TEXTURES"
	for _, item := range env {
		k, v, _ := strings.Cut(item, "=")
		if (k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key)) && v == "2" {
			return 2
		}
	}
	return 3
}
