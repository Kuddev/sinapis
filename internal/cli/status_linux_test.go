package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/protobuf/encoding/protojson"
)

// The daemon builds and starts the real native command. A short-lived shell
// process stands in for QEMU, without mapping guest memory or booting iOS.
func TestNativeBudgetThroughDaemonAndCLI(t *testing.T) {
	t.Setenv("SINAPIS_ACCELERATOR", "tcg")
	t.Setenv("SINAPIS_AUTO_COMPACT", "1")
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	t.Setenv("SINAPIS_FRAME_TEXTURES", "8192")
	t.Setenv("SINAPIS_TCG_TB_SIZE", "300")
	for _, tc := range []struct{ ram, tb, cache, slots uint32 }{{2, 256, 8, 2}, {3, 300, 16, 2}, {4, 300, 32, 3}} {
		t.Run(fmt.Sprint(tc.ram), func(t *testing.T) {
			dir, engine := t.TempDir(), t.TempDir()
			write := func(base, name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(base, name), []byte(value), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"OpenAVB.bin", "OpenSEP.bin", "nvram.bin", "Disk.img", "Disk.qcow2", "ecid"} {
				write(dir, name, "1")
			}
			write(dir, "gfx-res", "393x852")
			write(engine, "manifest.json", `{"capabilities":{"graphics":true}}`)
			write(engine, "qemu-system-aarch64", `#!/bin/sh
i=0
while test -f ecid && test ! -f exit && test "$i" -lt 200; do
  sleep 0.05
  i=$((i+1))
done
`)
			root, id := startDiskDaemon(t, dir, engine)
			client := apiv1.NewClient(root)
			client.NoStart = true
			defer client.Close()
			ctx := t.Context()
			settings := uiapi.Request{Action: "vm.configure", ID: id, Resources: uiapi.Resources{MemoryGiB: int(tc.ram)}}
			if _, err := client.Run(ctx, settings, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Run(ctx, uiapi.Request{Action: "start", ID: id, Force: true}, nil); err != nil {
				t.Fatal(err)
			}
			status := func(flags ...string) []byte {
				t.Helper()
				var out bytes.Buffer
				args := append(flags, "vm", "status", "--data-dir", root, "--no-start", id)
				if err := Run(ctx, args, &out, io.Discard); err != nil {
					t.Fatal(err)
				}
				return out.Bytes()
			}
			var wire pb.VM
			if err := protojson.Unmarshal(status("--json"), &wire); err != nil {
				t.Fatal(err)
			}
			b := wire.MemoryBudget
			if !wire.AutoCompact || b == nil || b.GuestGib != tc.ram || b.TcgTbSizeMib != tc.tb || b.Qcow2L2CacheMib != tc.cache || b.F7TextureSlots != tc.slots {
				t.Fatal(&wire)
			}
			var plain vmStatus
			want := vm.MemoryBudget{GuestGiB: tc.ram, TCGTBSizeMiB: tc.tb, QCOW2L2CacheMiB: tc.cache, F7TextureSlots: tc.slots}
			if err := json.Unmarshal(status(), &plain); err != nil || !plain.AutoCompact || plain.MemoryBudget != want {
				t.Fatal(plain, err)
			}
			t.Setenv("SINAPIS_AUTO_COMPACT", "0")
			write(dir, "exit", "1")
			deadline := time.Now().Add(5 * time.Second)
			for {
				s, err := client.Load(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if d := s.Devices[0]; d.State == "stopped" {
					if s.AutoCompact || d.AutoCompact || d.MemoryBudget != (vm.MemoryBudget{}) {
						t.Fatal("stale live policy or budget", d)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("synthetic engine did not exit")
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
