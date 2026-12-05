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

func TestInstallInputsPinRamdiskPayloadAndHostKeyWithoutSavingPassword(t *testing.T) {
	d, _, r, inputs := preparedFixture(t)
	root := filepath.Join(d.Root, "install-payload")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	payload := InstallPayload{Schema: 1, Model: inputs.Model, Version: inputs.Version, Build: "23G90"}
	for i, target := range []string{"/mnt1/sbin/launchd", "/mnt1/usr/bin/vphoned", "/mnt1/System/Library/LaunchDaemons/vphoned.plist", "/mnt1/System/Library/xpc/launchd.plist", "/mnt6/uuid/boot/DeviceTree.img4", "/mnt1/System/Library/Extensions/AppleParavirtGPUMetalIOGPUFamily.bundle/AppleParavirtGPUMetalIOGPUFamily"} {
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
	got, pin, host, secret, err := loadInstall(context.Background(), work, inputs)
	if err != nil || len(got.Files) != 6 || secret != "test-password-only" || host == nil || pin.RestoreSHA256 == "" {
		t.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join(work, "install-inputs.json"))
	if err != nil || strings.Contains(string(record), secret) {
		t.Fatal("password persisted", err)
	}
	payload.Build = "other-build"
	if err := writeJSON(manifest, payload); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := loadInstall(context.Background(), work, inputs); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal("changed payload accepted", err)
	}
}
