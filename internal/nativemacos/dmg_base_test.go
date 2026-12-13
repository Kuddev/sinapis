package nativemacos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestDMGToRegisteredBundle(t *testing.T) {
	store, r, in := macTask(t)
	root := t.TempDir()
	in.SharedBaseDir = filepath.Join(root, "shared")
	raw := make([]byte, 1<<20)
	copy(raw[512:], "EFI PART")
	copy(raw[65536:], bytes.Repeat([]byte{0x3d}, 4096))
	path := filepath.Join(root, "unpacked.dmg")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	b := DMGBase{Expanded: pinBytes(raw), VirtualBytes: 64 << 30}
	if err := b.ImportExpanded(t.Context(), path, in.SharedBaseDir); err != nil {
		t.Fatal(err)
	}
	if err := b.ImportExpanded(t.Context(), path, in.SharedBaseDir); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote base", err)
	}
	data, _ := json.Marshal(in)
	if err := os.WriteFile(r.Request.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	reg := &registration{mgr: daemon.NewManager(t.TempDir())}
	done, err := store.Run(t.Context(), r.Task.ID, Driver{Registry: reg}, nil)
	if err != nil || done.Task.State != "completed" {
		t.Fatal(done.Task, err)
	}
	list, err := reg.mgr.List()
	if err != nil || len(list) != 1 || list[0].ID != done.Task.DeviceID {
		t.Fatal(list, err)
	}
	if list[0].SharedBaseBytes == nil || list[0].PrivateLayerBytes == nil {
		t.Fatal("missing physical usage for shared base or private layer")
	}
	spec := list[0].Spec
	source, err := os.Stat(filepath.Join(in.SharedBaseDir, "Disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.Stat(filepath.Join(spec.Directory, "Disk.img"))
	if err != nil || !os.SameFile(source, base) || base.Mode().Perm()&0222 != 0 {
		t.Fatal("base isolation", err)
	}
	vars := filepath.Join(spec.Directory, vm.ARM64EFIVars)
	st, err := os.Stat(vars)
	if err != nil || st.Size() != 64<<20 || vm.CheckPrivateDisk(vars) != nil {
		t.Fatal(st, err)
	}
	cmd, err := engine.NativeCommand(spec, engine.NativeOptions{Headless: true, GuestTransport: "127.0.0.1:6234"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, part := range []string{"-fw_cfg name=opt/org.sinapis/agent,string=", `"protocol":"sinapis.agent.v1"`, `"port":6201`, `"cid":42`, "Disk.qcow2", "bootindex=1"} {
		if !strings.Contains(args, part) {
			t.Fatal("missing", part)
		}
	}
	layer := filepath.Join(spec.Directory, "Disk.qcow2")
	if err := vm.CheckPrivateDisk(layer); err != nil {
		t.Fatal(err)
	}
	if qio := os.Getenv("SINAPIS_TEST_QEMU_IO"); qio != "" {
		if out, err := exec.CommandContext(t.Context(), qio, "-f", "qcow2",
			"-c", "read -P 0x3d 65536 4096", "-c", "write -P 0xa5 65536 4096", layer).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		// Reopen the leaf to check persistence independently of the write.
		if out, err := exec.CommandContext(t.Context(), qio, "-r", "-f", "qcow2", "-c", "read -P 0xa5 65536 4096", layer).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if out, err := exec.CommandContext(t.Context(), os.Getenv("SINAPIS_TEST_QEMU_IMG"), "check", "-q", "-f", "qcow2", layer).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	f, err := os.Open(filepath.Join(in.SharedBaseDir, "Disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := make([]byte, len(raw))
	if _, err := io.ReadFull(f, got); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("modified template", err)
	}
	t.Logf("64 GiB sparse template=%d initial leaf=%d VARS=%d", *list[0].SharedBaseBytes, *list[0].PrivateLayerBytes, st.Size())
}

func TestDMGFromAEA(t *testing.T) {
	raw := bytes.Repeat([]byte{0x45}, 512<<10)
	dmg := append([]byte("wrapped!"), raw...)
	data := append(testAEA("name\x00test"), dmg...)
	archive := restoreZIP(t, restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), false, data)
	srv := serveRestore(t, archive, nil)
	img, err := OpenRemoteIPSW(t.Context(), srv.Client(), srv.URL, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	defer img.Close()
	t.Setenv("SINAPIS_TEST_AEA_CHILD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := CommandDecryptor{Path: exe, Args: []string{"-test.run=^TestAEAFilter$"}}
	b := DMGBase{Expanded: pinBytes(raw), VirtualBytes: 2 << 30}
	expand := func(ctx context.Context, r io.Reader, w io.Writer) error {
		if _, err := io.CopyN(io.Discard, r, 8); err != nil {
			return err
		}
		_, err := io.Copy(w, r)
		return err
	}
	root := t.TempDir()
	dest := filepath.Join(root, "shared")
	for _, fail := range []string{"cipher", "plain", "expanded", "unpack", "cancel", "ok"} {
		candidate := b
		ctx, cancel := context.WithCancel(t.Context())
		c, p := pinBytes(data), pinBytes(dmg)
		unpack := expand
		switch fail {
		case "cipher":
			c.SHA256 = b.Expanded.SHA256
		case "plain":
			p.SHA256 = b.Expanded.SHA256
		case "expanded":
			candidate.Expanded.SHA256 = p.SHA256
		case "cancel":
			unpack = func(_ context.Context, r io.Reader, w io.Writer) error {
				if _, err := io.CopyN(io.Discard, r, 8); err != nil {
					return err
				}
				if _, err := io.CopyN(w, r, 192<<10); err != nil {
					return err
				}
				cancel()
				_, err := io.Copy(w, r)
				return err
			}
		case "unpack":
			unpack = func(context.Context, io.Reader, io.Writer) error { return errors.New("bad DMG") }
		}
		err := candidate.ImportAEA(ctx, img, dest, c, p, helper, unpack)
		cancel()
		if fail == "cancel" && !errors.Is(err, context.Canceled) {
			t.Fatal("lost cancellation", err)
		}
		if (err == nil) != (fail == "ok") {
			t.Fatal(fail, err)
		}
		if fail != "ok" {
			if entries, e := os.ReadDir(root); e != nil || len(entries) != 0 {
				t.Fatal("plaintext residue", entries, e)
			}
		}
	}
	files, err := os.ReadDir(dest)
	if err != nil || len(files) != 1 || files[0].Name() != "Disk.img" {
		t.Fatal(files, err)
	}
}
