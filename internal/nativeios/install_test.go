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
)

func installFixture(t *testing.T) (string, Inputs, InstallPayload) {
	t.Helper()
	d, _, r, inputs := preparedFixture(t)
	root := filepath.Join(d.Root, "install-payload")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	payload := InstallPayload{Schema: 1, Model: inputs.Model, Version: inputs.Version, Build: "23G90"}
	for i, target := range []string{"/mnt1/sbin/launchd", "/mnt1/usr/bin/vphoned", "/mnt1/System/Library/LaunchDaemons/vphoned.plist", "/mnt1/System/Library/xpc/launchd.plist", "/mnt6/restored-volume/usr/standalone/firmware/devicetree.img4", "/mnt1/System/Library/Extensions/AppleParavirtGPUMetalIOGPUFamily.bundle/AppleParavirtGPUMetalIOGPUFamily", "/mnt1/usr/libexec/seputil", "/mnt1/usr/libexec/launchd_cache_loader", "/mnt1/usr/libexec/mobileactivationd"} {
		source := string(rune('a' + i))
		data := []byte("synthetic prepared CFW " + source)
		if err := os.WriteFile(filepath.Join(root, source), data, 0600); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		payload.Files = append(payload.Files, iosbuild.GuestFile{Source: source, Target: target, Bytes: int64(len(data)), Mode: 0755, SHA256: hex.EncodeToString(hash[:])})
	}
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
	inputs.GuestInstall = &InstallInputs{RestoreDirectory: inputs.PreparedRestore, HostKeyFile: publicPath, PasswordFile: passwordPath, PayloadManifest: manifest}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	os.MkdirAll(work, 0700)
	return work, inputs, payload
}

func TestInstallInputsPinRamdiskPayloadAndHostKeyWithoutSavingPassword(t *testing.T) {
	work, inputs, payload := installFixture(t)
	got, pin, host, secret, err := loadInstall(context.Background(), work, inputs)
	if err != nil || len(got.Files) != 9 || secret != "test-password-only" || host == nil || pin.RestoreSHA256 == "" {
		t.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join(work, "install-inputs.json"))
	if err != nil || strings.Contains(string(record), secret) {
		t.Fatal("password persisted", err)
	}
	payload.Build = "other-build"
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
		{"missing activation service", func(p *InstallPayload) { p.Files = p.Files[:8] }},
		{"directory overlaps file", func(p *InstallPayload) { p.Directories = []GuestDirectory{{Path: p.Files[0].Target}} }},
		{"alias overlaps file", func(p *InstallPayload) {
			p.Aliases = []GuestAlias{{Path: p.Files[0].Target, Target: "/usr/bin/vphoned"}}
		}},
		{"alias is file parent", func(p *InstallPayload) { p.Aliases = []GuestAlias{{Path: "/mnt1/usr", Target: "/sbin"}} }},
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
	payload.Aliases = []GuestAlias{{Path: "/mnt1/test-agent", Target: "/usr/bin/vphoned"}, {Path: "/mnt1/test-services", Target: "usr/libexec"}}
	if err := writeJSON(inputs.GuestInstall.PayloadManifest, payload); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := loadInstall(context.Background(), work, inputs); err != nil {
		t.Fatal(err)
	}
}
