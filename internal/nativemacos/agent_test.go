package nativemacos

import (
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestAgentInjection(t *testing.T) {
	store, r, _ := macTask(t)
	mgr := daemon.NewManager(t.TempDir())
	if _, err := store.Run(t.Context(), r.Task.ID, Driver{Registry: &registration{mgr: mgr}}, nil); err != nil {
		t.Fatal(err)
	}
	list, err := mgr.List()
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	s := list[0].Spec
	ctx := t.Context()
	opts := vm.SnapshotOptions{QEMUImg: os.Getenv("SINAPIS_TEST_QEMU_IMG"), Profile: vm.MacOSARM64}
	if _, err := vm.CreateSnapshot(ctx, s.Directory, "first", opts); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	opts.TargetCID = 75
	if _, err := vm.CloneSnapshot(ctx, s.Directory, "first", clone, opts); err != nil {
		t.Fatal(err)
	}
	s.Directory, s.CID = clone, 75
	data, err := os.ReadFile(filepath.Join(clone, bootFile))
	var boot bootManifest
	if err != nil || json.Unmarshal(data, &boot) != nil || boot.Agent != agentproto.VSockBootstrap(75) || len(boot.Files) == 0 {
		t.Fatal(err)
	}
	if err := boot.payloads(ctx, clone, ""); err != nil {
		t.Fatal(err)
	}
	var bin []byte
	for _, v := range []uint32{0xfeedfacf, 0x100000c, 0, 2, 1, 24, 0, 0, 0x32, 24, 1, 0, 0, 0} {
		bin = binary.LittleEndian.AppendUint32(bin, v)
	}
	path := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(path, bin, 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanAgentInjection(ctx, s, path, pinBytes(bin))
	if err != nil {
		t.Fatal(err)
	}
	var plist struct {
		Args []string `xml:"dict>array>string"`
	}
	if xml.Unmarshal([]byte(plan.Plist), &plist) != nil || strings.Join(plist.Args, " ") != agentExecutable+" --vsock-cid 75 --vsock-port 6201 --exchange /private/var/db/sinapis/exchange --allow-shutdown" || plan.LaunchDaemon.ImagePin != pinBytes([]byte(plan.Plist)) || plan.LaunchDaemon.Mode != 0444 || plan.Executable.Mode != 0555 {
		t.Fatal(plan)
	}
	if _, err := LaunchDaemonPlist(42, boot.Agent); err == nil {
		t.Fatal("wrong CID")
	}
	boot.Agent.Port++
	if _, err := LaunchDaemonPlist(75, boot.Agent); err == nil {
		t.Fatal("wrong port")
	}
	bin[40] = 2
	if _, err := PlanAgentInjection(ctx, s, path, pinBytes(bin)); err == nil {
		t.Fatal("bad pin")
	}
	if err := os.WriteFile(path, bin, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanAgentInjection(ctx, s, path, pinBytes(bin)); err == nil {
		t.Fatal("iOS payload")
	}
}
