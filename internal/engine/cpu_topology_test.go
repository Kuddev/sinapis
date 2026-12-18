package engine

import (
	"encoding/binary"
	"runtime"
	"testing"
)

func makeSymmetricCoreEntries(physCores, threadsPerCore int) []ProcessorCoreEntry {
	entries := make([]ProcessorCoreEntry, 0, physCores)
	bit := 0
	for c := 0; c < physCores; c++ {
		var mask uint64
		for t := 0; t < threadsPerCore; t++ {
			mask |= 1 << bit
			bit++
		}
		var flags byte
		if threadsPerCore > 1 {
			flags = 1
		}
		entries = append(entries, ProcessorCoreEntry{
			Flags:           flags,
			EfficiencyClass: 0,
			Groups:          []ProcessorGroupMask{{Group: 0, Mask: mask}},
		})
	}
	return entries
}

func makeHybridCoreEntries(tiers ...struct {
	cores          int
	threadsPerCore int
	eff            byte
}) []ProcessorCoreEntry {
	var entries []ProcessorCoreEntry
	bit := 0
	for _, tier := range tiers {
		for c := 0; c < tier.cores; c++ {
			var mask uint64
			for t := 0; t < tier.threadsPerCore; t++ {
				mask |= 1 << bit
				bit++
			}
			var flags byte
			if tier.threadsPerCore > 1 {
				flags = 1
			}
			entries = append(entries, ProcessorCoreEntry{
				Flags:           flags,
				EfficiencyClass: tier.eff,
				Groups:          []ProcessorGroupMask{{Group: 0, Mask: mask}},
			})
		}
	}
	return entries
}

func TestParseWindowsProcessorCoreInfoEx(t *testing.T) {
	type tierSpec = struct {
		cores          int
		threadsPerCore int
		eff            byte
	}

	t.Run("intel-8P-16E", func(t *testing.T) {
		raw := EncodeWindowsProcessorCoreInfoEx(makeHybridCoreEntries(
			tierSpec{cores: 8, threadsPerCore: 2, eff: 1},
			tierSpec{cores: 16, threadsPerCore: 1, eff: 0},
		))
		topo, err := ParseWindowsProcessorCoreInfoEx(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !topo.Valid || !topo.IsHybrid || topo.MultiGroup || topo.GroupCount != 1 {
			t.Fatalf("unexpected topology flags: %+v", topo)
		}
		if topo.PhysicalCores != 24 || topo.LogicalCPUs != 32 || topo.PCores != 8 || topo.PLogicalCPUs != 16 || topo.ECores != 16 || topo.ELogicalCPUs != 16 {
			t.Fatalf("unexpected counts: %+v", topo)
		}
		if topo.Group0PCoreMask != 0x0000ffff || topo.Group0AllMask != 0xffffffff {
			t.Fatalf("unexpected masks: pcore=0x%x all=0x%x", topo.Group0PCoreMask, topo.Group0AllMask)
		}
	})

	t.Run("intel-6P-8E", func(t *testing.T) {
		raw := EncodeWindowsProcessorCoreInfoEx(makeHybridCoreEntries(
			tierSpec{cores: 6, threadsPerCore: 2, eff: 1},
			tierSpec{cores: 8, threadsPerCore: 1, eff: 0},
		))
		topo, err := ParseWindowsProcessorCoreInfoEx(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !topo.IsHybrid || topo.PhysicalCores != 14 || topo.LogicalCPUs != 20 || topo.PCores != 6 || topo.PLogicalCPUs != 12 {
			t.Fatalf("unexpected 6P+8E topology: %+v", topo)
		}
		if topo.Group0PCoreMask != 0x00000fff || topo.Group0AllMask != 0x000fffff {
			t.Fatalf("unexpected masks: pcore=0x%x all=0x%x", topo.Group0PCoreMask, topo.Group0AllMask)
		}
	})

	t.Run("intel-4P-8E-4LPE-three-tier", func(t *testing.T) {
		raw := EncodeWindowsProcessorCoreInfoEx(makeHybridCoreEntries(
			tierSpec{cores: 4, threadsPerCore: 2, eff: 2},
			tierSpec{cores: 8, threadsPerCore: 1, eff: 1},
			tierSpec{cores: 4, threadsPerCore: 1, eff: 0},
		))
		topo, err := ParseWindowsProcessorCoreInfoEx(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !topo.IsHybrid || topo.MinEfficiency != 0 || topo.MaxEfficiency != 2 {
			t.Fatalf("unexpected efficiency classes: %+v", topo)
		}
		if topo.PhysicalCores != 16 || topo.LogicalCPUs != 20 || topo.PCores != 4 || topo.PLogicalCPUs != 8 || topo.ECores != 12 {
			t.Fatalf("unexpected 4P+8E+4LPE counts: %+v", topo)
		}
		if topo.Group0PCoreMask != 0x000000ff {
			t.Fatalf("Group0PCoreMask = 0x%x, want 0xff", topo.Group0PCoreMask)
		}
	})

	t.Run("amd-dual-ccd-symmetric-16C-32T", func(t *testing.T) {
		raw := EncodeWindowsProcessorCoreInfoEx(makeSymmetricCoreEntries(16, 2))
		topo, err := ParseWindowsProcessorCoreInfoEx(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !topo.Valid || topo.IsHybrid || topo.PhysicalCores != 16 || topo.LogicalCPUs != 32 || topo.PCores != 16 || topo.ECores != 0 {
			t.Fatalf("unexpected symmetric topology: %+v", topo)
		}
	})

	t.Run("multi-group-server", func(t *testing.T) {
		var entries []ProcessorCoreEntry
		for g := uint16(0); g < 2; g++ {
			for c := 0; c < 32; c++ {
				entries = append(entries, ProcessorCoreEntry{
					Flags:           1,
					EfficiencyClass: 0,
					Groups:          []ProcessorGroupMask{{Group: g, Mask: 3 << (2 * c)}},
				})
			}
		}
		topo, err := ParseWindowsProcessorCoreInfoEx(EncodeWindowsProcessorCoreInfoEx(entries))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !topo.Valid || !topo.MultiGroup || topo.GroupCount != 2 || topo.PhysicalCores != 64 || topo.LogicalCPUs != 128 {
			t.Fatalf("unexpected multi-group topology: %+v", topo)
		}
	})

	t.Run("skips-non-core-records", func(t *testing.T) {
		// Prepend a dummy RelationCache (2) record of size 48 before 2 cores.
		cacheRec := make([]byte, 48)
		binary.LittleEndian.PutUint32(cacheRec[0:4], 2)
		binary.LittleEndian.PutUint32(cacheRec[4:8], 48)
		raw := append(cacheRec, EncodeWindowsProcessorCoreInfoEx(makeSymmetricCoreEntries(2, 2))...)
		topo, err := ParseWindowsProcessorCoreInfoEx(raw)
		if err != nil || topo.PhysicalCores != 2 || topo.LogicalCPUs != 4 {
			t.Fatalf("mixed record parse failed: topo=%+v err=%v", topo, err)
		}
	})

	t.Run("malformed-buffers-fail-safely", func(t *testing.T) {
		overlap := EncodeWindowsProcessorCoreInfoEx([]ProcessorCoreEntry{
			{Groups: []ProcessorGroupMask{{Group: 0, Mask: 0x3}}},
			{Groups: []ProcessorGroupMask{{Group: 0, Mask: 0x2}}},
		})
		for name, buf := range map[string][]byte{
			"empty":     nil,
			"short-hdr": {0, 0, 0},
			"zero-size": make([]byte, 16),
			"truncated": func() []byte {
				b := EncodeWindowsProcessorCoreInfoEx(makeSymmetricCoreEntries(1, 2))
				return b[:len(b)-4]
			}(),
			"overlap": overlap,
		} {
			if _, err := ParseWindowsProcessorCoreInfoEx(buf); err == nil {
				t.Errorf("%s: expected error for malformed buffer", name)
			}
		}
	})
}

func TestRecommendedTranslationThreadsPhysicalAndHybridClamp(t *testing.T) {
	cases := []struct {
		name        string
		hostLogical int
		topo        HostCPUTopology
		env         map[string]string
		want        int
	}{
		{
			name:        "hybrid-8P-16E",
			hostLogical: 32,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 24, LogicalCPUs: 32, PCores: 8, PLogicalCPUs: 16},
			want:        8,
		},
		{
			name:        "hybrid-6P-8E",
			hostLogical: 20,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 14, LogicalCPUs: 20, PCores: 6, PLogicalCPUs: 12},
			want:        6,
		},
		{
			name:        "hybrid-4P-8E-4LPE",
			hostLogical: 20,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 16, LogicalCPUs: 20, PCores: 4, PLogicalCPUs: 8},
			want:        4,
		},
		{
			name:        "hybrid-2P-8E",
			hostLogical: 12,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 10, LogicalCPUs: 12, PCores: 2, PLogicalCPUs: 4},
			want:        2,
		},
		{
			name:        "hybrid-1P-4E-floor-2",
			hostLogical: 6,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 5, LogicalCPUs: 6, PCores: 1, PLogicalCPUs: 2},
			want:        2,
		},
		{
			name:        "hybrid-12P-16E-ceiling-8",
			hostLogical: 40,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 28, LogicalCPUs: 40, PCores: 12, PLogicalCPUs: 24},
			want:        8,
		},
		{
			name:        "symmetric-4C-8T",
			hostLogical: 8,
			topo:        HostCPUTopology{Valid: true, IsHybrid: false, PhysicalCores: 4, LogicalCPUs: 8, PCores: 4, PLogicalCPUs: 8},
			want:        4,
		},
		{
			name:        "symmetric-6C-12T",
			hostLogical: 12,
			topo:        HostCPUTopology{Valid: true, IsHybrid: false, PhysicalCores: 6, LogicalCPUs: 12, PCores: 6, PLogicalCPUs: 12},
			want:        6,
		},
		{
			name:        "symmetric-2C-4T",
			hostLogical: 4,
			topo:        HostCPUTopology{Valid: true, IsHybrid: false, PhysicalCores: 2, LogicalCPUs: 4, PCores: 2, PLogicalCPUs: 4},
			want:        2,
		},
		{
			name:        "symmetric-1C-2T-does-not-exceed-base",
			hostLogical: 2,
			topo:        HostCPUTopology{Valid: true, IsHybrid: false, PhysicalCores: 1, LogicalCPUs: 2, PCores: 1, PLogicalCPUs: 2},
			want:        1,
		},
		{
			name:        "non-windows-fallback",
			hostLogical: 12,
			topo:        HostCPUTopology{},
			want:        8,
		},
		{
			name:        "override-VPHONE_SMP_CORES-zero-disables-clamp",
			hostLogical: 20,
			topo:        HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 16, LogicalCPUs: 20, PCores: 4, PLogicalCPUs: 8},
			env:         map[string]string{"VPHONE_SMP_CORES": "0"},
			want:        8,
		},
		{
			name:        "override-SINAPIS_SMP_ALLOW_SMT-one-disables-clamp",
			hostLogical: 8,
			topo:        HostCPUTopology{Valid: true, IsHybrid: false, PhysicalCores: 4, LogicalCPUs: 8, PCores: 4, PLogicalCPUs: 8},
			env:         map[string]string{"SINAPIS_SMP_ALLOW_SMT": "1"},
			want:        6,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			if got := recommendedTranslationThreadsForTopology(tc.hostLogical, tc.topo, getenv); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}

	// Verify TCG honors explicit CPUs/TranslationThreads without clamping,
	// while clamping automatic CPUs to P-cores on hybrid hosts.
	hybrid4P := HostCPUTopology{Valid: true, IsHybrid: true, PhysicalCores: 16, LogicalCPUs: 20, PCores: 4, PLogicalCPUs: 8}
	noEnv := func(string) string { return "" }
	autoCfg, err := ARM64AppleGXF.TCG(ARM64TCGOptions{
		hostCPUs:     20,
		hostTopology: &hybrid4P,
		getenv:       noEnv,
		TBSizeMB:     512,
	})
	if err != nil || autoCfg.CPUs != 4 {
		t.Fatalf("auto 4P+8E+4LPE TCG CPUs = %d err=%v, want 4", autoCfg.CPUs, err)
	}
	explicitCPUCfg, err := ARM64AppleGXF.TCG(ARM64TCGOptions{
		CPUs:         6,
		hostCPUs:     20,
		hostTopology: &hybrid4P,
		getenv:       noEnv,
		TBSizeMB:     512,
	})
	if err != nil || explicitCPUCfg.CPUs != 6 {
		t.Fatalf("explicit CPUs=6 was clamped: got %d err=%v", explicitCPUCfg.CPUs, err)
	}
	allowSMTCfg, err := ARM64AppleGXF.TCG(ARM64TCGOptions{
		hostCPUs:     20,
		hostTopology: &hybrid4P,
		getenv: func(k string) string {
			if k == "SINAPIS_SMP_ALLOW_SMT" {
				return "1"
			}
			return ""
		},
		TBSizeMB: 512,
	})
	if err != nil || allowSMTCfg.CPUs != 8 {
		t.Fatalf("SINAPIS_SMP_ALLOW_SMT=1 TCG CPUs = %d err=%v, want 8", allowSMTCfg.CPUs, err)
	}

	// Verify iosThreadsForTopology applies the same clamp when cpus==0 && override==0.
	if cpu, _ := iosThreadsForTopology("windows", 20, hybrid4P, 0, 0, false, "", "", noEnv); cpu != 4 {
		t.Fatalf("iosThreadsForTopology auto 4P+8E+4LPE = %d, want 4", cpu)
	}
	if cpu, _ := iosThreadsForTopology("windows", 20, hybrid4P, 6, 0, false, "", "", noEnv); cpu != 6 {
		t.Fatalf("iosThreadsForTopology explicit cpus=6 = %d, want 6", cpu)
	}
	if cpu, _ := iosThreadsForTopology("windows", 20, hybrid4P, 0, 0, false, "", "", func(k string) string {
		if k == "VPHONE_SMP_CORES" {
			return "0"
		}
		return ""
	}); cpu != 8 {
		t.Fatalf("iosThreadsForTopology VPHONE_SMP_CORES=0 = %d, want 8", cpu)
	}
}

func TestQueryWindowsProcessorCoreInfoExLiveHost(t *testing.T) {
	if runtime.GOOS != "windows" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("64-bit Windows live topology probe only")
	}
	raw, err := QueryWindowsProcessorCoreInfoEx()
	if err != nil {
		t.Fatalf("QueryWindowsProcessorCoreInfoEx failed: %v", err)
	}
	topo, err := ParseWindowsProcessorCoreInfoEx(raw)
	if err != nil {
		t.Fatalf("ParseWindowsProcessorCoreInfoEx failed: %v", err)
	}
	if !topo.Valid || topo.PhysicalCores <= 0 || topo.LogicalCPUs < topo.PhysicalCores || topo.PCores <= 0 {
		t.Fatalf("unexpected live host topology: %+v", topo)
	}
	t.Logf("live host topology: phys=%d logical=%d hybrid=%t pcores=%d plogical=%d groups=%d",
		topo.PhysicalCores, topo.LogicalCPUs, topo.IsHybrid, topo.PCores, topo.PLogicalCPUs, topo.GroupCount)
}
