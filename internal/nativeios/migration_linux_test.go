package nativeios

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

type managedBoot struct {
	bootControllerFixture
	manager *daemon.Manager
}

func (c *managedBoot) FirstBoot(ctx context.Context, id string, start bool) (daemon.BootWatch, error) {
	return c.manager.FirstBoot(ctx, id, start)
}

// Let a real daemon child exit immediately after writing the panic. This
// races the readiness probe and log reader against the same Wait callback.
func TestMigrationChildExit(t *testing.T) {
	t.Setenv("SINAPIS_ACCELERATOR", "tcg")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "")
	t.Setenv("MESA_SHADER_CACHE_DIR", "")
	t.Setenv("MESA_SHADER_CACHE_DISABLE", "false")
	t.Setenv("LP_NUM_THREADS", "32")
	root, dir, work := t.TempDir(), t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"OpenAVB.bin": "", "OpenSEP.bin": "", "Disk.img": "", "nvram.bin": "", "ecid": "0x42", "gfx-res": "393x852",
		"manifest.json": `{"schema":1,"capabilities":{"graphics":true}}`,
		"fastqvm": `#!/bin/sh
set -eu
for cache in "$MESA_SHADER_CACHE_DIR" "$SINAPIS_PIPELINE_CACHE_DIR"; do
 test -d "$cache"
 echo "attempt" >> "$cache/attempts"
done
while test "$#" -gt 0; do
 if test "$1" = -smp; then echo "SMP=$2 LP=$LP_NUM_THREADS"; fi
 shift
done
echo 'backboardd MTLCompilerService iconservicesagent'
echo 'userspace panic: datamigrator plugin SpringBoard.migrator hang' >&2
exit 2
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, size := range map[string]int64{"Disk.img": 64 << 20, "nvram.bin": vm.IOSNVRAMHeaderBytes + (32 << 20)} {
		if err := os.Truncate(filepath.Join(dir, name), size); err != nil {
			t.Fatal(err)
		}
	}
	m := daemon.NewManager(root)
	m.SetTranslationThreads(8)
	s, err := m.Create(vm.Spec{Name: "migration", Engine: "sinapis-ios", System: "ios", Directory: dir, Runtime: dir, CID: 42, CPUs: 6, MemoryGiB: 2})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d := Driver{Controller: &managedBoot{manager: m}}
	err = d.watchFirstBoot(ctx, vm.Record{Spec: s, State: "stopped"}, work, func(string, int64, int64) {}, func(context.Context, vm.Record, *migrationTrace) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "2 次自动重试") {
		t.Fatal(err)
	}
	records, err := m.List()
	if err != nil || len(records) != 1 || records[0].State != "failed" || !strings.Contains(records[0].Detail, "SpringBoard.migrator") || records[0].MemoryBudget != (vm.MemoryBudget{}) {
		t.Fatal("stale daemon state after panic", records, err)
	}
	if pending, err := vm.CheckInterruptedRun(ctx, s); err != nil || !pending {
		t.Fatal("migration panic lost the disk marker", pending, err)
	}
	log, err := m.Log(s.ID)
	if err != nil || strings.Count(string(log), panicLine) != 3 {
		t.Fatal(err, string(log))
	}
	pipelines, err := filepath.Glob(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "sinapis", "pipeline-v1", "*", "attempts"))
	if err != nil || len(pipelines) != 1 {
		t.Fatal(pipelines, err)
	}
	for _, path := range []string{pipelines[0], filepath.Join(dir, "cache", "shaders", "attempts")} {
		if data, err := os.ReadFile(path); err != nil || string(data) != strings.Repeat("attempt\n", 3) {
			t.Fatal("cache lost across migration retries", err)
		}
	}
	host := engine.EffectiveHostCPUs()
	ap := min(4, max(1, host-2))
	want := fmt.Sprintf("SMP=%d,maxcpus=%d LP=%d", ap, ap+1, min(2, max(1, host-ap-1)))
	for n := 1; n <= 3; n++ {
		var r migrationReport
		if err := readJSON(migrationPath(work, n), &r); err != nil || r.Outcome != "watchdog_panic" || r.Attempt != n || r.VMID != s.ID ||
			r.Caches.Shader == "" || r.Caches.Pipeline == "" || r.ShaderDirReused != (n > 1) || r.PipelineDirReused != (n > 1) {
			t.Fatal(r, err)
		}
		for _, name := range []string{"backboardd", "MTLCompilerService", "iconservicesagent", "datamigrator", "SpringBoard.migrator"} {
			if r.LogMentions[name] != 1 {
				t.Fatal(r.LogMentions)
			}
		}
		data, err := os.ReadFile(filepath.Join(work, fmt.Sprintf("migration-panic-%d.log", n)))
		if err != nil || strings.Count(string(data), panicLine) != 1 || !strings.Contains(string(data), want) {
			t.Fatal(err, string(data))
		}
	}
	t.Logf("effective host CPUs=%d, %s, 3 exits and 3 isolated archives", host, want)
}
