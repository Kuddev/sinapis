package engine

import (
	"errors"
	"runtime"
	"slices"
	"testing"
)

func TestARM64MemoryBudgets(t *testing.T) {
	t.Setenv("SINAPIS_TCG_TB_SIZE", "bad")
	linuxCases := []struct {
		guest, freeMB, want int
	}{
		{2, 32 << 10, 256}, {3, 32 << 10, 384},
		{4, 32 << 10, recommendedTBSizeMB(32, "linux", "amd64")}, {4, 16 << 10, recommendedTBSizeMB(16, "linux", "amd64")}, {4, 10 << 10, 512},
		{6, 32 << 10, recommendedTBSizeMB(32, "linux", "amd64")}, {6, 12 << 10, 1024}, {6, 9 << 10, 512},
		{4, 6<<10 + 400, 384}, {4, 6 << 10, 256}, {4, 0, 256},
	}
	for _, tt := range linuxCases {
		free := func() (uint64, error) { return uint64(tt.freeMB) << 20, nil }
		if n := ARM64Generic.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: tt.guest}, "linux", "amd64", free); n != tt.want {
			t.Errorf("linux guest=%d GiB free=%d MiB: tb-size=%d, want %d", tt.guest, tt.freeMB, n, tt.want)
		}
	}
	noProbe := func() (uint64, error) { return 0, errors.New("unavailable") }
	opts := ARM64TCGOptions{MemoryGiB: 3}
	if n := ARM64AppleGXF.resolveTBSizeMB(opts, noProbe); n != 384 {
		t.Errorf("no host reading: tb-size=%d", n)
	}
	t.Setenv("SINAPIS_TCG_TB_SIZE", "8192")
	if n := ARM64AppleGXF.resolveTBSizeMB(opts, noProbe); n != 384 {
		t.Fatalf("low-memory tier bypassed by environment: %d", n)
	}
	opts.MemoryGiB = 6
	want := 4096
	if runtime.GOARCH == "amd64" || runtime.GOOS == "windows" {
		want = 2048
	}
	if n := ARM64AppleGXF.resolveTBSizeMB(opts, noProbe); n != want {
		t.Errorf("environment upper bound: tb-size=%d", n)
	}
	opts.TBSizeMB = 1
	if n := ARM64AppleGXF.resolveTBSizeMB(opts, noProbe); n != 256 {
		t.Errorf("option lower bound: tb-size=%d", n)
	}
	// 3 GiB Windows iOS explicit override must honor dynamic headroom cap
	// rather than regressing below automatic budget (e.g. 1024 -> 384 MiB),
	// while still clamping oversized requests and keeping noProbe at 384 MiB.
	free7GiB := func() (uint64, error) { return 7300 << 20, nil }
	t.Setenv("SINAPIS_TCG_TB_ARENA", "")
	t.Setenv("VPHONE_TB_ARENA", "")
	t.Setenv("SINAPIS_TCG_TB_SIZE", "1024")
	if n := ARM64AppleGXF.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 3}, "windows", "amd64", free7GiB); n != 1024 {
		t.Errorf("3 GiB windows 7.1 GiB free explicit 1024: got %d, want 1024", n)
	}
	t.Setenv("SINAPIS_TCG_TB_SIZE", "8192")
	if n := ARM64AppleGXF.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 3}, "windows", "amd64", free7GiB); n != 1536 {
		t.Errorf("3 GiB windows 7.1 GiB free explicit 8192: got %d, want 1536 cap", n)
	}
	// Default 6 GiB iOS guest with 11 GiB free must use dynamic headroom rather
	// than dropping to 512 MiB via total-RAM tier lookup.
	t.Setenv("SINAPIS_TCG_TB_SIZE", "")
	free11GiB := func() (uint64, error) { return 11 << 30, nil }
	if n := ARM64AppleGXF.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 6}, "windows", "amd64", free11GiB); n < 1536 {
		t.Errorf("6 GiB windows 11 GiB free automatic: got %d, want >= 1536", n)
	}
	// SINAPIS_SMP_ALLOW_SMT=0 must take precedence over legacy VPHONE_SMP_CORES=0.
	if defaultCPUsAllowSMT(func(k string) string {
		switch k {
		case "SINAPIS_SMP_ALLOW_SMT":
			return "0"
		case "VPHONE_SMP_CORES":
			return "0"
		}
		return ""
	}) {
		t.Errorf("SINAPIS_SMP_ALLOW_SMT=0 should override VPHONE_SMP_CORES=0")
	}
	// A failed host probe keeps the 512 MiB ceiling for a 4 GiB guest.
	if n := ARM64AppleGXF.resolveTBSizeMB(ARM64TCGOptions{MemoryGiB: 4}, noProbe); n != 512 {
		t.Errorf("4 GiB no host reading: tb-size=%d, want 512", n)
	}
}

func TestWindowsGeneric4GiBTBSize(t *testing.T) {
	t.Setenv("SINAPIS_TCG_TB_SIZE", "")
	for _, tt := range []struct {
		freeGiB, want int
	}{
		{1, 256},
		{2, 512},
		{3, 512},
		{4, 768},
		{5, 768},
		{6, 1024},
		{8, 1280},
		{10, 1280},
		{12, 1536},
		{16, 1536},
		{24, 2048},
		{32, 2048},
	} {
		free := func() (uint64, error) { return uint64(tt.freeGiB) << 30, nil }
		if got := ARM64Generic.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 4}, "windows", "amd64", free); got != tt.want {
			t.Errorf("windows 4 GiB guest free=%d GiB: tb-size=%d, want %d", tt.freeGiB, got, tt.want)
		}
	}
	// Explicit override on 4–6 GiB balanced band stays capped at 768 MiB;
	// >= 6 GiB (normal admission) honors explicit overrides up to the 2048 MiB x64 cap.
	free6 := func() (uint64, error) { return 6 << 30, nil }
	if got := ARM64Generic.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 4, TBSizeMB: 4096}, "windows", "amd64", free6); got != 2048 {
		t.Errorf("windows 4 GiB explicit override on 6 GiB free: got %d, want 2048", got)
	}
	free5 := func() (uint64, error) { return 5 << 30, nil }
	if got := ARM64Generic.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 4, TBSizeMB: 2048}, "windows", "amd64", free5); got != 768 {
		t.Errorf("windows 4 GiB explicit override on 5 GiB free: got %d, want 768", got)
	}
	free3 := func() (uint64, error) { return 3 << 30, nil }
	if got := ARM64Generic.resolveTBSizeMBFor(ARM64TCGOptions{MemoryGiB: 4, TBSizeMB: 2048}, "windows", "amd64", free3); got != 512 {
		t.Errorf("windows 4 GiB explicit override on 3 GiB free: got %d, want 512", got)
	}
}

func TestAppleAutomaticTBSize(t *testing.T) {
	t.Setenv("SINAPIS_TCG_TB_SIZE", "")
	t.Setenv("SINAPIS_TCG_TB_ARENA", "")
	t.Setenv("VPHONE_TB_ARENA", "")
	opts := ARM64TCGOptions{MemoryGiB: 4}

	// Default ARM64AppleGXF enables tb_arena, so automatic tiers reserve
	// tb_size + tbArenaOverheadMiB(tb_size) (~35% / tb*3/8) within net spare RAM.
	t.Run("default-tb-arena-enabled", func(t *testing.T) {
		const reserved = uint64(4+2) << 30 // 4 GiB guest + 2 GiB headroom
		for _, tt := range []struct {
			free           uint64
			linux, windows int
		}{
			{3 << 30, 256, 256},
			{5 << 30, 256, 512},
			{6 << 30, 256, 640},
			{7 << 30, 512, 640},
			{7552 << 20, 512, 1024}, // spare 1408 MiB == 1024 + 384
			{7680 << 20, 512, 1024},
			{8 << 30, 512, 1280},    // spare 2048 MiB >= 1280 + 480 (1760)
			{8256<<20 - 1, 512, 1280},
			{8256 << 20, 1536, 1536}, // spare 2112 MiB == 1536 + 576
			{8960<<20 - 1, 1536, 1536},
			{8960 << 20, 2048, 2048}, // spare 2816 MiB == 2048 + 768
			{12 << 30, 2048, 2048},
			{32 << 30, 2048, 2048},
		} {
			for goos, want := range map[string]int{"linux": tt.linux, "windows": tt.windows} {
				calls := 0
				free := func() (uint64, error) {
					calls++
					return tt.free, nil
				}
				got := ARM64AppleGXF.resolveTBSizeMBFor(opts, goos, "amd64", free)
				if got != want || calls != 1 {
					t.Errorf("%s free=%d: tb-size=%d, probes=%d, want %d and one probe", goos, tt.free, got, calls, want)
				}
				if tt.free >= reserved+uint64(256+tbArenaOverheadMiB(256))<<20 {
					spareMiB := int((tt.free - reserved) >> 20)
					if total := got + tbArenaOverheadMiB(got); total > spareMiB {
						t.Errorf("%s free=%d: tb(%d)+arena(%d)=%d exceeds spare %d MiB", goos, tt.free, got, tbArenaOverheadMiB(got), total, spareMiB)
					}
				}
			}
		}
	})

	// Disabling tb_arena via SINAPIS_TCG_TB_ARENA=0 or VPHONE_TB_ARENA=0 restores
	// the exact code-cache-only budget tiers.
	for _, disableKey := range []string{"SINAPIS_TCG_TB_ARENA", "VPHONE_TB_ARENA"} {
		t.Run("disabled-via-"+disableKey, func(t *testing.T) {
			t.Setenv("SINAPIS_TCG_TB_ARENA", "")
			t.Setenv("VPHONE_TB_ARENA", "")
			t.Setenv(disableKey, "0")
			for _, tt := range []struct {
				free           uint64
				linux, windows int
			}{
				{3 << 30, 256, 512},
				{5 << 30, 256, 768},
				{6 << 30, 256, 1024},
				{7 << 30, 512, 1024},
				{7600 << 20, 512, 1024},
				{7680<<20 - 1, 512, 1024},
				{7680 << 20, 1536, 1536},
				{8<<30 - 1, 1536, 1536},
				{8 << 30, 2048, 2048},
				{12 << 30, 2048, 2048},
				{32 << 30, 2048, 2048},
			} {
				for goos, want := range map[string]int{"linux": tt.linux, "windows": tt.windows} {
					calls := 0
					free := func() (uint64, error) {
						calls++
						return tt.free, nil
					}
					got := ARM64AppleGXF.resolveTBSizeMBFor(opts, goos, "amd64", free)
					if got != want || calls != 1 {
						t.Errorf("%s free=%d: tb-size=%d, probes=%d, want %d and one probe", goos, tt.free, got, calls, want)
					}
				}
			}
		})
	}
}

func TestWindowsThreeGiBAppleAutomaticCache(t *testing.T) {
	t.Setenv("SINAPIS_TCG_TB_SIZE", "")
	t.Setenv("SINAPIS_TCG_TB_ARENA", "")
	t.Setenv("VPHONE_TB_ARENA", "")
	opts := ARM64TCGOptions{MemoryGiB: 3}

	t.Run("default-tb-arena-enabled", func(t *testing.T) {
		const reservedMiB = (3 + 2) * 1024 // 5120 MiB
		for _, tc := range []struct{ freeMiB, want int }{
			{5120, 256},
			{5458, 256},
			{5631, 256},
			{5648, 384}, // spare 528 == 384 + 144
			{5823, 384},
			{5824, 512}, // spare 704 == 512 + 192
			{6144, 640}, // spare 1024 >= 640 + 240 (880), < 768 + 288 (1056)
			{6656, 1024}, // spare 1536 >= 1024 + 384 (1408)
			{7232, 1536}, // spare 2112 == 1536 + 576
			{8192, 1536},
		} {
			free := func() (uint64, error) { return uint64(tc.freeMiB) << 20, nil }
			got := ARM64AppleGXF.resolveTBSizeMBFor(opts, "windows", "amd64", free)
			if got != tc.want {
				t.Errorf("available=%d MiB: got %d MiB, want %d", tc.freeMiB, got, tc.want)
			}
			if spare := tc.freeMiB - reservedMiB; spare >= 256+tbArenaOverheadMiB(256) {
				if total := got + tbArenaOverheadMiB(got); total > spare {
					t.Errorf("available=%d MiB: tb(%d)+arena(%d)=%d exceeds spare %d MiB", tc.freeMiB, got, tbArenaOverheadMiB(got), total, spare)
				}
			}
		}
	})

	t.Run("tb-arena-disabled", func(t *testing.T) {
		t.Setenv("SINAPIS_TCG_TB_ARENA", "0")
		for _, tc := range []struct{ freeMiB, want int }{
			{5120, 256}, {5458, 256}, {5631, 384}, {5632, 512},
			{5759, 512}, {5760, 640}, {6144, 1024}, {6656, 1536}, {8192, 1536},
		} {
			free := func() (uint64, error) { return uint64(tc.freeMiB) << 20, nil }
			if got := ARM64AppleGXF.resolveTBSizeMBFor(opts, "windows", "amd64", free); got != tc.want {
				t.Errorf("available=%d MiB: got %d MiB, want %d", tc.freeMiB, got, tc.want)
			}
		}
	})
}

func TestAppleTBSizeScope(t *testing.T) {
	t.Setenv("SINAPIS_TCG_TB_SIZE", "")
	free := func() (uint64, error) { return 8 << 30, nil }
	for _, tt := range []struct {
		goos, arch  string
		guest, want int
	}{
		{"linux", "arm64", 4, 512},
		{"windows", "arm64", 4, 1280},
		{"darwin", "amd64", 4, 512},
		{"linux", "amd64", 3, 384},
		{"windows", "arm64", 3, 384},
		{"linux", "amd64", 6, 256},
		{"windows", "amd64", 6, 256},
	} {
		opts := ARM64TCGOptions{MemoryGiB: tt.guest}
		if got := ARM64AppleGXF.resolveTBSizeMBFor(opts, tt.goos, tt.arch, free); got != tt.want {
			t.Errorf("%s/%s guest=%d GiB: tb-size=%d, want %d", tt.goos, tt.arch, tt.guest, got, tt.want)
		}
	}
	noProbe := func() (uint64, error) { return 8 << 30, errors.New("unavailable") }
	for _, goos := range []string{"linux", "windows"} {
		t.Setenv("SINAPIS_TCG_TB_SIZE", "")
		opts := ARM64TCGOptions{MemoryGiB: 4}
		if got := ARM64AppleGXF.resolveTBSizeMBFor(opts, goos, "amd64", noProbe); got != 512 {
			t.Errorf("%s failed probe: tb-size=%d, want 512", goos, got)
		}
		t.Setenv("SINAPIS_TCG_TB_SIZE", " 512 ")
		if got := ARM64AppleGXF.resolveTBSizeMBFor(opts, goos, "amd64", free); got != 512 {
			t.Errorf("%s ignored environment: tb-size=%d, want 512", goos, got)
		}
		opts.TBSizeMB = 384
		if got := ARM64AppleGXF.resolveTBSizeMBFor(opts, goos, "amd64", free); got != 384 {
			t.Errorf("%s ignored explicit option: tb-size=%d, want 384", goos, got)
		}
	}
}

func TestAppleReturnPrefetch(t *testing.T) {
	for _, tt := range []struct{ arch, ras, lookup, want string }{
		{"amd64", "", "", "0"},
		{"amd64", "1", "2", "0"},
		{"amd64", "0", "", "2"},
		{"amd64", "", "0", "2"},
		{"arm64", "1", "2", "2"},
	} {
		if got := appleReturnPrefetch(tt.arch, tt.ras, tt.lookup); got != tt.want {
			t.Errorf("prefetch(%q, %q, %q) = %s, want %s", tt.arch, tt.ras, tt.lookup, got, tt.want)
		}
	}
}

func TestARM64AccelProfiles(t *testing.T) {
	t.Setenv("VPHONE_TARGET_PAGE_BITS", "")
	t.Setenv("QEMU_TLB_UNSYNCED", "0")
	t.Setenv("SINAPIS_TCG_TB_SIZE", " 1024 ")
	t.Setenv("SINAPIS_TCG_LONG_TB", "")
	t.Setenv("VPHONE_LONG_TB", "")
	t.Setenv("SINAPIS_TCG_TB_ARENA", "")
	t.Setenv("VPHONE_TB_ARENA", "")
	t.Setenv("VPHONE_SMP_CORES", "")
	t.Setenv("SINAPIS_SMP_ALLOW_SMT", "")
	apple, err := ARM64AppleGXF.TCG(ARM64TCGOptions{CPUs: 2})
	if err != nil || apple.CPUs != 2 || apple.Accel != "tcg,thread=multi,tb-size=1024" ||
		!slices.Contains(apple.Env, "VPHONE_TARGET_PAGE_BITS=14") ||
		!slices.Contains(apple.Env, "SINAPIS_TCG_LONG_TB=3") ||
		!slices.Contains(apple.Env, "SINAPIS_TCG_TB_ARENA=1") ||
		slices.Contains(apple.Env, "QEMU_TLB_UNSYNCED=2") {
		t.Fatalf("Apple profile: %+v, %v", apple, err)
	}
	generic, err := ARM64Generic.TCG(ARM64TCGOptions{CPUs: 2, TranslationThreads: 3, TBSizeMB: 768})
	if err != nil || generic.CPUs != 3 || generic.Accel != "tcg,thread=multi,tb-size=768" || len(generic.Env) != 0 {
		t.Fatalf("generic profile: %+v, %v", generic, err)
	}
	auto, err := ARM64Generic.TCG(ARM64TCGOptions{})
	if err != nil || auto.CPUs != RecommendedHostTranslationThreads() {
		t.Fatalf("auto CPUs: %+v, %v (want %d)", auto, err, RecommendedHostTranslationThreads())
	}
	t.Setenv("SINAPIS_SMP_ALLOW_SMT", "1")
	autoSMT, err := ARM64Generic.TCG(ARM64TCGOptions{})
	if err != nil || autoSMT.CPUs != RecommendedTranslationThreads(runtime.NumCPU()) {
		t.Fatalf("auto CPUs with SINAPIS_SMP_ALLOW_SMT=1: %+v, %v", autoSMT, err)
	}
	if _, err := ARM64AccelProfile("unknown").TCG(ARM64TCGOptions{}); err == nil {
		t.Fatal("accepted an unknown CPU profile")
	}
}

func TestAppleTCGFeatureDefaultsAndOverrides(t *testing.T) {
	cases := []struct {
		name           string
		env            map[string]string
		wantEnv        []string
		wantArenaState bool
	}{
		{
			name:           "defaults-when-unset",
			env:            nil,
			wantEnv:        []string{"SINAPIS_TCG_LONG_TB=3", "SINAPIS_TCG_TB_ARENA=1"},
			wantArenaState: true,
		},
		{
			name:           "sinapis-long-tb-override-preserved",
			env:            map[string]string{"SINAPIS_TCG_LONG_TB": "0"},
			wantEnv:        []string{"SINAPIS_TCG_TB_ARENA=1"},
			wantArenaState: true,
		},
		{
			name:           "legacy-vphone-long-tb-override-preserved",
			env:            map[string]string{"VPHONE_LONG_TB": "2"},
			wantEnv:        []string{"SINAPIS_TCG_TB_ARENA=1"},
			wantArenaState: true,
		},
		{
			name:           "sinapis-tb-arena-off-preserved",
			env:            map[string]string{"SINAPIS_TCG_TB_ARENA": "0"},
			wantEnv:        []string{"SINAPIS_TCG_LONG_TB=3"},
			wantArenaState: false,
		},
		{
			name:           "legacy-vphone-tb-arena-off-preserved",
			env:            map[string]string{"VPHONE_TB_ARENA": "0"},
			wantEnv:        []string{"SINAPIS_TCG_LONG_TB=3"},
			wantArenaState: false,
		},
		{
			name:           "sinapis-tb-arena-takes-precedence-over-vphone",
			env:            map[string]string{"SINAPIS_TCG_TB_ARENA": "1", "VPHONE_TB_ARENA": "0"},
			wantEnv:        []string{"SINAPIS_TCG_LONG_TB=3"},
			wantArenaState: true,
		},
		{
			name:           "both-overridden",
			env:            map[string]string{"VPHONE_LONG_TB": "0", "VPHONE_TB_ARENA": "0"},
			wantEnv:        nil,
			wantArenaState: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			if got := appleTCGFeatureDefaults(getenv); !slices.Equal(got, tc.wantEnv) {
				t.Fatalf("appleTCGFeatureDefaults() = %v, want %v", got, tc.wantEnv)
			}
			if got := tbArenaEnabled(ARM64AppleGXF, getenv); got != tc.wantArenaState {
				t.Fatalf("tbArenaEnabled(ARM64AppleGXF) = %t, want %t", got, tc.wantArenaState)
			}
		})
	}
	if tbArenaEnabled(ARM64Generic, func(string) string { return "" }) {
		t.Fatal("ARM64Generic must not enable tb_arena by default")
	}
}

func TestWindowsShadowDefaults(t *testing.T) {
	const layout = "SINAPIS_TCG_SHADOW_LAYOUT"
	const base = "SINAPIS_TCG_SHADOW_BASE"
	env := map[string]string{}
	get := func(key string) string { return env[key] }
	for _, mode := range []string{"", "off", "observe", "read", "verify", "unknown", "FASTRW"} {
		env["SINAPIS_TCG_SHADOW"] = mode
		if got := windowsShadowDefaults("windows", "amd64", get); len(got) != 0 {
			t.Errorf("mode %q: unexpected defaults %v", mode, got)
		}
	}
	for _, mode := range []string{"fastread", "fastverify", "fastrw", "fastrwverify"} {
		env["SINAPIS_TCG_SHADOW"] = mode
		for _, tc := range []struct {
			layout, base string
			want         []string
		}{
			{"", "", []string{layout + "=auto", base + "=auto"}},
			{"indexed", "", []string{base + "=auto"}},
			{"", "0x400000", []string{layout + "=auto"}},
			{"adaptive", "0x800000", nil},
		} {
			env[layout], env[base] = tc.layout, tc.base
			if got := windowsShadowDefaults("windows", "amd64", get); !slices.Equal(got, tc.want) {
				t.Errorf("%v: got %v want %v", env, got, tc.want)
			}
		}
	}
	delete(env, layout)
	delete(env, base)
	if len(windowsShadowDefaults("linux", "amd64", get)) != 0 || len(windowsShadowDefaults("windows", "arm64", get)) != 0 {
		t.Fatal("unexpected shadow defaults on other hosts")
	}
	t.Setenv("SINAPIS_TCG_SHADOW", "fastread")
	cfg, err := ARM64Generic.TCG(ARM64TCGOptions{})
	if err != nil || len(cfg.Env) != 0 {
		t.Fatal(cfg, err)
	}
}
