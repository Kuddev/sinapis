package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyInstallArtifactsWithoutCredentials(t *testing.T) {
	work, inputs, payload := installFixture(t)
	p := inputs.GuestInstall
	a := InstallArtifacts{TaskDirectory: work, RestoreDirectory: p.RestoreDirectory, PayloadManifest: p.PayloadManifest}
	for _, name := range []string{p.HostKeyFile, p.PasswordFile} {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	before := readBindingFile(t, a.PayloadManifest)
	want := sha256.Sum256(before)
	var size int64
	for _, file := range payload.Files {
		size += file.Bytes
	}
	report, err := VerifyInstallArtifacts(t.Context(), a)
	if err != nil || report.Files != len(payload.Files) || report.Bytes != size || report.Build != payload.Build ||
		report.ManifestSHA256 != hex.EncodeToString(want[:]) || len(report.RestoreSHA256) != 64 {
		t.Fatal(report, err)
	}
	if names, err := os.ReadDir(work); err != nil || len(names) != 1 || names[0].Name() != "firmware" {
		t.Fatal("offline check created task state", names, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := VerifyInstallArtifacts(ctx, a); !errors.Is(err, context.Canceled) || got != (ArtifactReport{}) {
		t.Fatal(got, err)
	}
	source := filepath.Join(filepath.Dir(a.PayloadManifest), payload.Files[0].Source)
	data := readBindingFile(t, source)
	data[0] ^= 1
	write(t, source, data)
	if got, err := VerifyInstallArtifacts(t.Context(), a); err == nil || got != (ArtifactReport{}) {
		t.Fatal("corrupt source produced a report", got, err)
	}
}

func TestVerifyInstallArtifactsMatchesBoundDigests(t *testing.T) {
	work, inputs, _ := installFixture(t)
	p := inputs.GuestInstall
	a := InstallArtifacts{TaskDirectory: work, RestoreDirectory: p.RestoreDirectory, PayloadManifest: p.PayloadManifest}
	report, err := VerifyInstallArtifacts(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	_, pin, _, _, err := loadInstall(t.Context(), work, inputs)
	if err != nil || pin.RestoreSHA256 != report.RestoreSHA256 || pin.ManifestSHA256 != report.ManifestSHA256 {
		t.Fatal(err, report)
	}
	inputs.Version = "other"
	if _, _, _, _, err := loadInstall(t.Context(), work, inputs); err == nil {
		t.Fatal("ignored version from task")
	}
}
