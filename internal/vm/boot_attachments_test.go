package vm

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/agentproto"
)

func TestBootAttachmentsFollowClones(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	ctx := t.Context()
	src, root := t.TempDir(), t.TempDir()
	syntheticFlash(t, filepath.Join(src, ARM64EFIFirmware), ARM64EFIFlashBytes)
	syntheticFlash(t, filepath.Join(src, "Disk.img"), 64<<30)
	if err := PrepareARM64UEFI(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "Disk.img"), 0400); err != nil {
		t.Fatal(err)
	}
	base, err := FindDiskBase(src)
	if err != nil {
		t.Fatal(err)
	}
	_, code, err := hashFile(ctx, filepath.Join(src, ARM64EFIFirmware))
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(src, base.Name))
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("payload")
	hash := fmt.Sprintf("%x", sha256.Sum256(payload))
	file := hash + ".payload"
	if err := os.WriteFile(filepath.Join(src, file), payload, 0400); err != nil {
		t.Fatal(err)
	}
	item, _ := json.Marshal(map[string]any{"file": file, "sha256": hash, "Bytes": len(payload)})
	b := bootAttachments{Profile: MacOSARM64, Base: base, BaseSize: st.Size(), BaseModified: st.ModTime().UnixNano(), Agent: agentproto.VSockBootstrap(42),
		Code: ARM64EFIFirmware, CodeSHA256: code, Disk: overlayName, Vars: ARM64EFIVars, Files: []json.RawMessage{item}}
	data, _ := json.Marshal(b)
	if err := atomicWrite(filepath.Join(src, BootManifestFile), data); err != nil {
		t.Fatal(err)
	}
	opts := SnapshotOptions{QEMUImg: img, Profile: MacOSARM64}
	rec, err := CreateSnapshot(ctx, src, "base", opts)
	if err != nil || rec.BootSHA256 == "" {
		t.Fatal(rec, err)
	}
	template := filepath.Join(root, "packed")
	if _, err := PackSnapshot(ctx, src, "base", template, "zstd", opts); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "clone")
	opts.TargetCID = 54
	if _, err := CloneSnapshot(ctx, template, "clean", dst, opts); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Directory: dst, System: "macos", Engine: "sinapis-ios", CID: 54}
	if a, err := spec.AgentBootstrap(); err != nil || a.CID != 54 {
		t.Fatal(a, err)
	}
	spec.CID = 42
	if _, err := spec.AgentBootstrap(); err == nil {
		t.Fatal("stale source CID")
	}
	from, _ := os.Stat(filepath.Join(src, file))
	to, err := os.Stat(filepath.Join(dst, file))
	if err != nil || !os.SameFile(from, to) || to.Mode().Perm()&0222 != 0 {
		t.Fatal(err)
	}
	if err := atomicWrite(filepath.Join(dst, BootManifestFile), data); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSnapshot(ctx, dst, "clean"); err == nil {
		t.Fatal("accepted changed manifest")
	}
	if err := os.Remove(filepath.Join(template, file)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(template, file), []byte("altered"), 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := CloneSnapshot(ctx, template, "clean", filepath.Join(root, "bad"), opts); err == nil {
		t.Fatal("accepted corrupt payload")
	}
}
