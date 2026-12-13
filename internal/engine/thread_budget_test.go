package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIOSHostThreads(t *testing.T) {
	for _, tc := range []struct {
		host, requested, override int
		first                     bool
		cpu, lp                   int
	}{
		{1, 6, 0, true, 1, 1}, {2, 6, 0, true, 1, 1}, {3, 6, 0, false, 1, 1}, {4, 6, 0, false, 2, 1},
		{4, 6, 6, true, 2, 1}, {4, 6, 4, false, 4, 1}, {4, 0, 0, true, 2, 1}, {8, 8, 0, true, 4, 2}, {12, 8, 0, false, 8, 3},
	} {
		cpu, lp := iosThreads(tc.host, tc.requested, tc.override, tc.first, "")
		if cpu != tc.cpu || lp != tc.lp {
			t.Fatal(tc, cpu, lp)
		}
	}
	for raw, want := range map[string]int{"max 100000": 8, "420000 100000": 4, "50000 100000": 1, "2 0": 8, "bad": 8} {
		if n := quotaCPUs(8, raw); n != want {
			t.Fatal(raw, n)
		}
	}
	t.Setenv("LP_NUM_THREADS", "32")
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	spec := nativeFixture(t)
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, host := range []int{2, 3, 4, 8} {
		opts := NativeOptions{SharedMemory: "/proc/self/fd/3", HostCPUs: host, FirstBoot: true}
		cmd, err := NativeCommand(spec, opts)
		if err != nil {
			t.Fatal(err)
		}
		cpu, lp := iosThreads(host, spec.CPUs, 0, true, "32")
		if !slices.Contains(cmd.Args, fmt.Sprintf("%d,maxcpus=%d", cpu, cpu+1)) || !slices.Contains(cmd.Environ(), fmt.Sprintf("LP_NUM_THREADS=%d", lp)) {
			t.Fatal(host, cmd.Args)
		}
	}
}

func TestWindowsIOSHostThreadsHardwareGPU(t *testing.T) {
	// On a 4-core Windows host with hardware GPU rendering (normal boot), keep
	// 3 translation threads instead of reserving an extra core for llvmpipe.
	if cpu, _ := iosThreadsForOS("windows", 4, 6, 0, false, "", ""); cpu != 3 {
		t.Fatalf("windows 4-core hardware GPU normal boot: cpu=%d, want 3", cpu)
	}
	// Software renderer opt-in or first-boot provisioning stays conservative.
	if cpu, _ := iosThreadsForOS("windows", 4, 6, 0, false, "", "1"); cpu != 2 {
		t.Fatalf("windows 4-core software renderer: cpu=%d, want 2", cpu)
	}
	if cpu, _ := iosThreadsForOS("windows", 4, 6, 0, true, "", ""); cpu != 2 {
		t.Fatalf("windows 4-core first boot: cpu=%d, want 2", cpu)
	}
}
