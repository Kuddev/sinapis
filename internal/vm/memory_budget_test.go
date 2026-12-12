package vm

import (
	"os/exec"
	"testing"
)

func TestCaptureMemoryBudget(t *testing.T) {
	r := Record{Spec: Spec{Engine: "sinapis-ios", MemoryGiB: 4}}
	cmd := &exec.Cmd{
		Args: []string{"engine", "-accel", "tcg,thread=multi,tb-size=256", "-m", "3G",
			"-M", "vresearch101,memory-backend=ram0,gfx-modes=393x852@60",
			"-drive", "file=Disk.qcow2,if=none,id=root-pci,format=qcow2,l2-cache-size=16M,cache-clean-interval=60",
			"-drive", "file=base,if=pflash,format=qcow2,l2-cache-size=64M"},
		Env: []string{"SINAPIS_FRAME_TEXTURES=3", "SINAPIS_FRAME_TEXTURES=2"},
	}
	r.CaptureMemoryBudget(cmd)
	if got, want := r.MemoryBudget, (MemoryBudget{GuestGiB: 3, TCGTBSizeMiB: 256, QCOW2L2CacheMiB: 16, F7TextureSlots: 2}); got != want {
		t.Fatalf("launch parameters %+v, want %+v", got, want)
	}
	cmd.Args[2], cmd.Args[8] = "whpx", "id=root-pci,format=raw,l2-cache-size=16M"
	cmd.Env = append(cmd.Env, "SINAPIS_FRAME_TEXTURES=8192")
	r.CaptureMemoryBudget(cmd)
	if r.MemoryBudget != (MemoryBudget{GuestGiB: 3, F7TextureSlots: 3}) {
		t.Fatal("WHPX/raw", r.MemoryBudget)
	}
	cmd.Args = []string{"engine", "-accel", "tcg,tb-size=4294967296", "-m", "xG",
		"-drive", "id=root-pci,format=qcow2,l2-cache-size=16K", "-M"}
	r.CaptureMemoryBudget(cmd)
	if r.MemoryBudget != (MemoryBudget{}) {
		t.Fatal("unrecognized or absent budget", r.MemoryBudget)
	}
	r.Engine = "vphone-linux"
	cmd.Args[2] = "tcg,tb-size=256"
	r.CaptureMemoryBudget(cmd)
	if r.MemoryBudget != (MemoryBudget{}) {
		t.Fatal("legacy engine", r.MemoryBudget)
	}
}
