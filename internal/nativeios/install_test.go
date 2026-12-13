package nativeios

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"golang.org/x/crypto/ssh"
	"howett.net/plist"
)

func installFixture(t *testing.T) (string, Inputs, InstallPayload) {
	t.Helper()
	d, _, r, inputs := preparedFixture(t)
	root := filepath.Join(d.Root, "install-payload")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	payload := InstallPayload{Schema: 1, Model: inputs.Model, Version: inputs.Version, Build: "23G90"}
	const gpu = "/mnt1" + graphicsRoot
	for i, target := range []string{
		"/mnt1/sbin/launchd", "/mnt1/usr/bin/vphoned", "/mnt1/System/Library/LaunchDaemons/vphoned.plist",
		"/mnt1/System/Library/xpc/launchd.plist", "/mnt6/restored-volume/usr/standalone/firmware/devicetree.img4",
		gpu + graphicsDriver, "/mnt1/usr/libexec/seputil", "/mnt1/usr/libexec/launchd_cache_loader", "/mnt1/usr/libexec/mobileactivationd",
		gpu + "Info.plist", gpu + "_CodeSignature/CodeResources", gpu + graphicsPlugin,
		systemOSRoot + "/System/Library/Caches/com.apple.dyld/cache",
		systemOSRoot + "/System/DriverKit/System/Library/dyld/cache",
	} {
		source := string(rune('a' + i))
		data := []byte("synthetic prepared CFW " + source)
		if err := os.WriteFile(filepath.Join(root, source), data, 0600); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		payload.Files = append(payload.Files, iosbuild.GuestFile{Source: source, Target: target, Bytes: int64(len(data)), Mode: 0755, SHA256: hex.EncodeToString(hash[:])})
	}
	payload.Aliases = append(payload.Aliases, systemDyldAliases[:]...)
	manifest := filepath.Join(root, "payload.json")
	if err := writeJSON(manifest, payload); err != nil {
		t.Fatal(err)
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	publicPath, passwordPath := filepath.Join(d.Root, "host.pub"), filepath.Join(d.Root, "ramdisk-password")
	os.WriteFile(publicPath, ssh.MarshalAuthorizedKey(key.PublicKey()), 0600)
	os.WriteFile(passwordPath, []byte("test-password-only\n"), 0600)
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	system := filepath.Join(work, "firmware", "iPhone_Restore")
	if err := os.CopyFS(system, os.DirFS(inputs.PreparedRestore)); err != nil {
		t.Fatal(err)
	}
	sshTree := filepath.Join(d.Root, "SSH_Restore")
	if err := os.Rename(inputs.PreparedRestore, sshTree); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sshTree, fixtureRamdisk), []byte("test SSH ramdisk"))
	inputs.GuestInstall = &InstallInputs{RestoreDirectory: sshTree, HostKeyFile: publicPath, PasswordFile: passwordPath, PayloadManifest: manifest}
	return work, inputs, payload
}

const fixtureRamdisk = "Firmware/all_flash/vresearch101ap-production-RestoreRamDisk.im4p"

func TestInstallRecoveryMustMatchTaskBeforeCheckpoint(t *testing.T) {
	work, inputs, payload := installFixture(t)
	dir := inputs.GuestInstall.RestoreDirectory
	name := filepath.Join(dir, "BuildManifest.plist")
	original := readBindingFile(t, name)
	for _, scenario := range []string{"wrong build", "missing", "outside", "ambiguous"} {
		t.Run(scenario, func(t *testing.T) {
			var manifest treeManifest
			if _, err := plist.Unmarshal(original, &manifest); err != nil {
				t.Fatal(err)
			}
			entry := &manifest.BuildIdentities[0].Manifest.RestoreRamDisk.Info
			switch scenario {
			case "wrong build":
				manifest.ProductBuildVersion = payload.Build
			case "missing":
				entry.Path = "missing.dmg"
			case "outside":
				entry.Path = "../other.dmg"
			case "ambiguous":
				wrong := manifest.BuildIdentities[0]
				wrong.Manifest.RestoreRamDisk.Info.Path = "other.dmg"
				manifest.BuildIdentities = append(manifest.BuildIdentities, wrong)
			}
			data, err := plist.Marshal(manifest, plist.BinaryFormat)
			if err != nil {
				t.Fatal(err)
			}
			write(t, name, data)
			if _, _, _, _, err := loadInstall(t.Context(), work, inputs); err == nil {
				t.Fatal("unmatched recovery accepted")
			}
			if _, err := os.Stat(filepath.Join(work, "install-inputs.json")); !os.IsNotExist(err) {
				t.Fatalf("unexpected install checkpoint: %v", err)
			}
		})
	}
	write(t, name, original)
	system := readBindingFile(t, filepath.Join(work, "firmware", "iPhone_Restore", fixtureRamdisk))
	system[len(system)-1] ^= 1
	write(t, filepath.Join(dir, fixtureRamdisk), system)
	if _, _, _, _, err := loadInstall(t.Context(), work, inputs); err != nil {
		t.Fatalf("distinct same-length ramdisk refused: %v", err)
	}
	// The same path can be replaced between binding and a resume.
	system[len(system)-1] ^= 1
	write(t, filepath.Join(dir, fixtureRamdisk), system)
	if _, _, _, _, err := loadInstall(t.Context(), work, inputs); err == nil || !strings.Contains(err.Error(), "恢复盘相同") {
		t.Fatalf("system ramdisk accepted on retry: %v", err)
	}
}

func TestInstallInputsPinRamdiskPayloadAndHostKeyWithoutSavingPassword(t *testing.T) {
	work, inputs, payload := installFixture(t)
	got, pin, host, secret, err := loadInstall(context.Background(), work, inputs)
	if err != nil || len(got.Files) != len(payload.Files) || secret != "test-password-only" || host == nil || pin.RestoreSHA256 == "" {
		t.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join(work, "install-inputs.json"))
	if err != nil || strings.Contains(string(record), secret) {
		t.Fatal("password persisted", err)
	}
	payload.Files[0].Mode = 0750
	if err := writeJSON(inputs.GuestInstall.PayloadManifest, payload); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := loadInstall(context.Background(), work, inputs); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal("changed payload accepted", err)
	}
}

func TestInstallRejectsIncompleteOrConflictingPayloadBeforePinning(t *testing.T) {
	for _, scenario := range []struct {
		name string
		edit func(*InstallPayload)
	}{
		{"missing seputil", func(p *InstallPayload) { p.Files = append(p.Files[:6], p.Files[7:]...) }},
		{"missing cache loader", func(p *InstallPayload) { p.Files = append(p.Files[:7], p.Files[8:]...) }},
		{"missing activation service", func(p *InstallPayload) { p.Files = append(p.Files[:8], p.Files[9:]...) }},
		{"missing driver metadata", func(p *InstallPayload) { p.Files = append(p.Files[:9], p.Files[10:]...) }},
		{"missing resource table", func(p *InstallPayload) { p.Files = append(p.Files[:10], p.Files[11:]...) }},
		{"missing compiler plugin", func(p *InstallPayload) { p.Files = p.Files[:11] }},
		{"nonexecutable plugin", func(p *InstallPayload) { p.Files[11].Mode = 0644 }},
		{"missing dyld cache alias", func(p *InstallPayload) { p.Aliases = p.Aliases[1:] }},
		{"missing DriverKit alias", func(p *InstallPayload) { p.Aliases = p.Aliases[:1] }},
		{"misdirected dyld alias", func(p *InstallPayload) { p.Aliases[0].Target = "/usr/bin/vphoned" }},
		{"dangling DriverKit alias", func(p *InstallPayload) { p.Files = p.Files[:13] }},
		{"directory overlaps file", func(p *InstallPayload) { p.Directories = []GuestDirectory{{Path: p.Files[0].Target}} }},
		{"alias overlaps file", func(p *InstallPayload) {
			p.Aliases = []GuestAlias{{Path: p.Files[0].Target, Target: "/usr/bin/vphoned"}}
		}},
		{"alias is file parent", func(p *InstallPayload) { p.Aliases = []GuestAlias{{Path: "/mnt1/usr", Target: "/sbin"}} }},
		{"cyclic aliases", func(p *InstallPayload) {
			p.Aliases = []GuestAlias{{Path: "/mnt1/a", Target: "b"}, {Path: "/mnt1/b", Target: "a"}}
		}},
		{"dangling chain", func(p *InstallPayload) {
			p.Aliases = []GuestAlias{{Path: "/mnt1/a", Target: "b"}, {Path: "/mnt1/b", Target: "missing"}}
		}},
		{"chain leaves system", func(p *InstallPayload) {
			p.Aliases = []GuestAlias{{Path: "/mnt1/a", Target: "b"}, {Path: "/mnt1/b", Target: "../mnt6/file"}}
		}},
		{"directory child before parent", func(p *InstallPayload) {
			p.Directories = []GuestDirectory{{Path: "/mnt1/System/Cryptexes/OS/usr"}, {Path: "/mnt1/System/Cryptexes/OS", ReplaceSymlinkTarget: "../Library/Cryptexes/OS"}}
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			work, inputs, payload := installFixture(t)
			scenario.edit(&payload)
			if err := writeJSON(inputs.GuestInstall.PayloadManifest, payload); err != nil {
				t.Fatal(err)
			}
			if _, _, _, _, err := loadInstall(context.Background(), work, inputs); err == nil {
				t.Fatal("invalid payload accepted")
			}
			if _, err := os.Stat(filepath.Join(work, "install-inputs.json")); !os.IsNotExist(err) {
				t.Fatalf("invalid payload created an installation checkpoint: %v", err)
			}
		})
	}
}

func TestInstallAcceptsOrderedDirectoriesAndProvidedAliases(t *testing.T) {
	work, inputs, payload := installFixture(t)
	payload.Directories = []GuestDirectory{
		{Path: "/mnt1/System/Cryptexes/OS", ReplaceSymlinkTarget: "../Library/Cryptexes/OS"},
		{Path: "/mnt1/System/Cryptexes/OS/usr"},
	}
	payload.Aliases = append(payload.Aliases,
		GuestAlias{Path: "/mnt1/test-agent-current", Target: "test-agent"},
		GuestAlias{Path: "/mnt1/test-agent", Target: "/usr/bin/vphoned"},
		GuestAlias{Path: "/mnt1/test-services", Target: "usr/libexec"},
	)
	if err := writeJSON(inputs.GuestInstall.PayloadManifest, payload); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := loadInstall(context.Background(), work, inputs); err != nil {
		t.Fatal(err)
	}
}
