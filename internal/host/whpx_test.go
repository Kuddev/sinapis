package host

import (
	"debug/pe"
	"runtime"
	"slices"
	"testing"
)

func TestARM64WHPXProbe(t *testing.T) {
	type result struct {
		value uint64
		bytes uint32
		hr    uint32
	}
	present := result{1, 4, 0}
	features := result{1<<11 | 1, 8, 0}
	const arm64 = pe.IMAGE_FILE_MACHINE_ARM64
	for _, tc := range []struct {
		name              string
		process, native   uint16
		present, features result
		calls             int
		want              bool
	}{
		{"native", 0, arm64, present, features, 2, true},
		{"x64 process on ARM64", pe.IMAGE_FILE_MACHINE_AMD64, arm64, present, features, 0, false},
		{"x64 host", 0, pe.IMAGE_FILE_MACHINE_AMD64, present, features, 0, false},
		{"unknown host", 0, 0, present, features, 0, false},
		{"hypervisor off", 0, arm64, result{0, 4, 0}, features, 1, false},
		{"capability failed", 0, arm64, result{1, 4, 0x80370300}, features, 1, false},
		{"short BOOL", 0, arm64, result{1, 1, 0}, features, 1, false},
		{"features failed", 0, arm64, present, result{1 << 11, 8, 1}, 2, false},
		{"short features", 0, arm64, present, result{1 << 11, 4, 0}, 2, false},
		{"no ARM64 bit", 0, arm64, present, result{0x17ff, 8, 0}, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var codes []uint32
			check := checkARM64WHPX(tc.process, tc.native, func(code uint32) (uint64, uint32, uint32) {
				codes = append(codes, code)
				r := [2]result{tc.present, tc.features}[code]
				return r.value, r.bytes, r.hr
			})
			if !slices.Equal(codes, []uint32{0, 1}[:tc.calls]) {
				t.Fatalf("capability queries %v", codes)
			}
			if check.Available != tc.want || check.Blocking || check.Resource != "whpx" ||
				check.Detail == "" || (check.State == "available") != tc.want {
				t.Fatal(check)
			}
		})
	}
}

func TestARM64WHPXReport(t *testing.T) {
	native := runtime.GOOS == "windows" && runtime.GOARCH == "arm64"
	if check := ARM64WHPX(); check.Blocking || check.Detail == "" || !native && check.Available {
		t.Fatal(check)
	}
	count := 0
	for _, check := range InspectDirectory(t.TempDir()).Checks {
		if check.Resource == "whpx" {
			count++
			if check.Blocking {
				t.Fatal(check)
			}
		}
	}
	if (native && count != 1) || (!native && count != 0) {
		t.Fatalf("unexpected WHPX report count %d", count)
	}
}
