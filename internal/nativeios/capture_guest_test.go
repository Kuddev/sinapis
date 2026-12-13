package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

func TestCaptureGuestOriginals(t *testing.T) {
	for _, tc := range []string{"ok", "busy", "wrong build", "invalid active", "missing service", "wrong link", "no preboot",
		"cancel", "in VM", "disk replaced", "multiple systems", "multiple preboots", "cancel discovery"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			vm, parent := t.TempDir(), t.TempDir()
			disk := writeMinimalAPFSGPTDisk(t, vm)
			// 生产入口会展开 Windows 短路径和 macOS 的 /var 链接，预期路径也应使用实际目录。
			disk, err := filepath.EvalSymlinks(disk)
			if err != nil {
				t.Fatal(err)
			}
			system, preboot := newMemAPFSVolume(), newMemAPFSVolume()
			build := "23G90"
			if tc == "wrong build" {
				build = "23G91"
			}
			const version = "/System/Library/CoreServices/SystemVersion.plist"
			data, err := plist.Marshal(map[string]string{"ProductVersion": "26.6.2", "ProductBuildVersion": build}, plist.BinaryFormat)
			if err != nil {
				t.Fatal(err)
			}
			system.files[version] = data
			for _, name := range []string{"/sbin/launchd", "/System/Library/xpc/launchd.plist", "/usr/libexec/seputil", "/usr/libexec/launchd_cache_loader", "/usr/libexec/mobileactivationd"} {
				system.files[name] = []byte(name)
			}
			for _, kind := range []string{"App", "OS"} {
				system.symlinks["/System/Cryptexes/"+kind] = "../../private/preboot/Cryptexes/" + kind
			}
			id := strings.Repeat("aB", 48)
			preboot.files["/active"] = []byte(id + "\n")
			tree := "/" + id + "/usr/standalone/firmware/devicetree.img4"
			preboot.files[tree] = []byte("device")
			switch tc {
			case "busy":
				lock, err := filelock.Acquire(filepath.Join(vm, ".sinapis-owner.lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "invalid active":
				preboot.files["/active"] = []byte("../other")
			case "missing service":
				delete(system.files, "/usr/libexec/mobileactivationd")
			case "wrong link":
				system.symlinks["/System/Cryptexes/App"] = "/unexpected"
			case "no preboot":
				delete(preboot.files, "/active")
			}
			opened, active := 0, false
			open := func(_ context.Context, file string, writable bool, _ iosbuild.GPTPartition, vol uint32) (OfflineAPFSVolume, error) {
				if file != disk || writable || active {
					t.Fatalf("unexpected open %v %v %v", file, writable, active)
				}
				var v *memAPFSVolume
				switch vol {
				case 2:
					v = system
				case 5:
					v = preboot
				case 6:
					switch tc {
					case "multiple systems":
						v = system
					case "multiple preboots":
						v = preboot
					default:
						return nil, os.ErrNotExist
					}
				default:
					return nil, os.ErrNotExist
				}
				active = true
				opened++
				v.onClose = func() {
					active = false
					if tc == "cancel discovery" {
						cancel()
					}
					if opened == 3 {
						if tc == "cancel" {
							cancel()
						}
						if tc == "disk replaced" {
							if err := os.Rename(disk, disk+".old"); err != nil {
								t.Fatal(err)
							}
							writeMinimalAPFSGPTDisk(t, vm)
						}
					}
				}
				return v, nil
			}
			dest := parent
			if tc == "in VM" {
				dest = vm
			}
			result, err := captureGuestOriginals(ctx, vm, dest, open)
			if active {
				t.Fatal("volume still open")
			}
			if tc != "ok" {
				if err == nil || result.Originals != "" {
					t.Fatal(result, err)
				}
				if tc == "busy" && (!errors.Is(err, filelock.ErrBusy) || opened != 0) {
					t.Fatal(err, opened)
				}
				if strings.HasPrefix(tc, "cancel") && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
					t.Fatal(entries, err)
				}
				return
			}
			if err != nil || len(result.Hashes) != 7 || len(result.Links) != 2 || result.Build != build {
				t.Fatal(result, err)
			}
			var record GuestCapture
			if err := readJSON(filepath.Join(result.Originals, "capture.json"), &record); err != nil {
				t.Fatal(err)
			}
			var total int64
			for name, hash := range result.Hashes {
				b, err := os.ReadFile(filepath.Join(result.Originals, filepath.FromSlash(name)))
				sum := sha256.Sum256(b)
				if err != nil || hex.EncodeToString(sum[:]) != hash || record.Hashes[name] != hash {
					t.Fatal(name, err)
				}
				total += int64(len(b))
			}
			if total != result.Bytes || result.Hashes["mnt6"+tree] == "" || result.Hashes["mnt1"+version] == "" {
				t.Fatal(result)
			}
			o, _, _ := guestPreparationFixture(t)
			o.Originals = result.Originals
			prepared, err := PrepareGuest(ctx, o, nil)
			if err != nil || prepared.PrebootTarget != "/mnt6"+tree {
				t.Fatal(prepared, err)
			}
		})
	}
}
