package engine

import (
	"errors"
	"runtime"
	"slices"
	"testing"
)

func TestARM64MemoryBudgets(t *testing.T) {
	t.Setenv("SINAPIS_TCG_TB_SIZE", "bad")
	for _, tt := range []struct {
		guest, freeMB, want int
	}{
		{2, 32 << 10, 256}, {3, 32 << 10, 384}, {4, 32 << 10, 512},
		{6, 32 << 10, RecommendedTBSizeMB(32)}, {6, 12 << 10, 1024}, {6, 9 << 10, 512},
		{4, 6<<10 + 400, 384}, {4, 6 << 10, 256}, {4, 0, 256},
	} {
		free := func() (uint64, error) { return uint64(tt.freeMB) << 20, nil }
		if n := resolveTBSizeMB(ARM64TCGOptions{MemoryGiB: tt.guest}, free); n != tt.want {
			t.Errorf("guest=%d GiB free=%d MiB: tb-size=%d, want %d", tt.guest, tt.freeMB, n, tt.want)
		}
	}
	noProbe := func() (uint64, error) { return 0, errors.New("unavailable") }
	opts := ARM64TCGOptions{MemoryGiB: 3}
	if n := resolveTBSizeMB(opts, noProbe); n != 384 {
		t.Errorf("no host reading: tb-size=%d", n)
	}
	t.Setenv("SINAPIS_TCG_TB_SIZE", "8192")
	if n := resolveTBSizeMB(opts, noProbe); n != 384 {
		t.Fatalf("low-memory tier bypassed by environment: %d", n)
	}
	opts.MemoryGiB = 6
	want := 4096
	if runtime.GOARCH == "amd64" || runtime.GOOS == "windows" {
		want = 2048
	}
	if n := resolveTBSizeMB(opts, noProbe); n != want {
		t.Errorf("environment upper bound: tb-size=%d", n)
	}
	opts.TBSizeMB = 1
	if n := resolveTBSizeMB(opts, noProbe); n != 256 {
		t.Errorf("option lower bound: tb-size=%d", n)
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
	apple, err := ARM64AppleGXF.TCG(ARM64TCGOptions{CPUs: 2})
	if err != nil || apple.CPUs != 2 || apple.Accel != "tcg,thread=multi,tb-size=1024" ||
		!slices.Contains(apple.Env, "VPHONE_TARGET_PAGE_BITS=14") || slices.Contains(apple.Env, "QEMU_TLB_UNSYNCED=2") {
		t.Fatalf("Apple profile: %+v, %v", apple, err)
	}
	generic, err := ARM64Generic.TCG(ARM64TCGOptions{CPUs: 2, TranslationThreads: 3, TBSizeMB: 768})
	if err != nil || generic.CPUs != 3 || generic.Accel != "tcg,thread=multi,tb-size=768" || len(generic.Env) != 0 {
		t.Fatalf("generic profile: %+v, %v", generic, err)
	}
	auto, err := ARM64Generic.TCG(ARM64TCGOptions{})
	if err != nil || auto.CPUs != RecommendedTranslationThreads(runtime.NumCPU()) {
		t.Fatalf("auto CPUs: %+v, %v", auto, err)
	}
	if _, err := ARM64AccelProfile("unknown").TCG(ARM64TCGOptions{}); err == nil {
		t.Fatal("accepted an unknown CPU profile")
	}
}
