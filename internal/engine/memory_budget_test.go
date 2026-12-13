package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestNativeMemoryTiers(t *testing.T) {
	for _, k := range []string{"SINAPIS_TCG_TB_SIZE", "SINAPIS_PIPELINE_MEMORY_MIB", "SINAPIS_PIPELINE_DISK_MIB", "MESA_SHADER_CACHE_MAX_SIZE", "SINAPIS_FRAME_TEXTURES"} {
		t.Setenv(k, "8192")
	}
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	phone := nativeFixture(t)
	if err := os.WriteFile(filepath.Join(phone.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []vm.Spec{phone, macOSFixture(t)} {
		for _, tc := range []struct{ ram, tb, tex, memo, disk, mesa int }{{2, 256, 2, 32, 256, 64}, {3, 384, 2, 64, 512, 128}} {
			spec.MemoryGiB = tc.ram
			cmd, err := NativeCommand(spec, NativeOptions{SharedMemory: "/proc/self/fd/3", TBSizeMB: 2048})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(cmd.Args, fmt.Sprintf("tcg,thread=multi,tb-size=%d", tc.tb)) {
				t.Fatal(cmd.Args)
			}
			env := cmd.Environ()
			for key, value := range map[string]int{"SINAPIS_PIPELINE_MEMORY_MIB": tc.memo, "SINAPIS_PIPELINE_DISK_MIB": tc.disk, "MESA_SHADER_CACHE_MAX_SIZE": tc.mesa, "SINAPIS_FRAME_TEXTURES": tc.tex} {
				want := fmt.Sprintf("%s=%d", key, value)
				if strings.HasPrefix(key, "MESA_") {
					want += "M"
				}
				if !slices.Contains(env, want) {
					t.Errorf("%s %d GiB missing %s", spec.System, tc.ram, want)
				}
			}
		}
	}
	// Verify 4 GiB low-memory budget stays active when host free RAM is tight
	// or unavailable, and lifts when host free RAM is ample (>= 12 GiB).
	noProbe := func() (uint64, error) { return 0, errors.New("unavailable") }
	tightHost := func() (uint64, error) { return 8 << 30, nil }
	ampleHost := func() (uint64, error) { return 16 << 30, nil }
	if b, ok := constrainedMemoryBudget(4, noProbe); !ok || b.pipelineMiB != 96 || b.mesaMiB != 192 {
		t.Fatalf("4 GiB noProbe: got (%+v, %v), want low-memory tier", b, ok)
	}
	if b, ok := constrainedMemoryBudget(4, tightHost); !ok || b.pipelineMiB != 96 || b.mesaMiB != 192 {
		t.Fatalf("4 GiB tightHost: got (%+v, %v), want low-memory tier", b, ok)
	}
	if _, ok := constrainedMemoryBudget(4, ampleHost); ok {
		t.Fatal("4 GiB ampleHost unexpectedly forced low-memory display budget")
	}
	if b, ok := constrainedMemoryBudget(3, ampleHost); !ok || b.pipelineMiB != 64 {
		t.Fatalf("3 GiB ampleHost: got (%+v, %v), want strict low-memory tier", b, ok)
	}
	t.Setenv("MESA_SHADER_CACHE_MAX_SIZE", "8M")
	t.Setenv("SINAPIS_PIPELINE_DISK_MIB", "128")
	b, _ := lowMemoryBudget(2)
	if env := b.displayEnv(); !slices.Contains(env, "MESA_SHADER_CACHE_MAX_SIZE=8M") || !slices.Contains(env, "SINAPIS_PIPELINE_DISK_MIB=128") {
		t.Fatal(env)
	}
}
