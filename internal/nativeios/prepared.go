package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/provision"
)

func containsPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func verifyPrepared(ctx context.Context, work string, p Inputs, directory string) (imageReceipt, error) {
	var source imageReceipt
	if err := readJSON(filepath.Join(work, "prepared.json"), &source); err != nil {
		return source, err
	}
	if !source.Directory || source.Path != p.PreparedRestore || source.ChecksumVerified {
		return source, errors.New("prepared firmware receipt does not match its selected source")
	}
	n, hash, err := treeDigest(ctx, directory)
	if err != nil {
		return source, err
	}
	if n != source.Bytes || hash != source.ObservedSHA256 {
		return source, errors.New("prepared restore tree changed since its checkpoint")
	}
	phone, err := inspectTreeManifest(directory, "iPhone-BuildManifest.plist", p.Model, "d47ap")
	if err != nil {
		return source, err
	}
	if phone.Version != p.Version {
		return source, errors.New("prepared restore iPhone version does not match this task")
	}
	// The hybrid identity uses the cloudOS version and virtual board. The saved
	// iPhone source manifest above identifies the actual userland version.
	if _, err := inspectTree(directory, "iPhone99,11", "vresearch101ap"); err != nil {
		return source, err
	}
	if info, err := os.Lstat(filepath.Join(directory, "Restore.plist")); err != nil || !info.Mode().IsRegular() {
		return source, errors.New("prepared Restore.plist is missing")
	}
	return source, nil
}

func (d Driver) adoptPrepared(ctx context.Context, r provision.Record, work string, p Inputs, progress func(string, int64, int64)) error {
	output := filepath.Join(work, "firmware")
	if _, err := os.Lstat(output); err == nil {
		return verifyBuild(ctx, work)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := d.createBundle(ctx, r, p); err != nil {
		return err
	}
	stage := filepath.Join(work, "firmware.partial")
	if err := os.MkdirAll(stage, 0700); err != nil {
		return err
	}
	destination := filepath.Join(stage, "iPhone_Restore")
	current := p.PreparedRestore
	if _, err := os.Lstat(destination); err == nil {
		current = destination
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	source, err := verifyPrepared(ctx, work, p, current)
	if err != nil {
		return err
	}
	if current != destination {
		if err := os.Rename(current, destination); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(stage, "prepared-source.json"), source); err != nil {
		return err
	}
	receipt := buildReceipt{RestoreDirectory: filepath.Join(output, "iPhone_Restore"), ImportedSHA256: source.ObservedSHA256, Files: map[string]string{}}
	for _, name := range []string{"iPhone_Restore/BuildManifest.plist", "iPhone_Restore/Restore.plist", "prepared-source.json"} {
		_, hash, err := digestFile(ctx, filepath.Join(stage, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		receipt.Files[name] = hash
	}
	if err := writeJSON(filepath.Join(stage, "completion.json"), receipt); err != nil {
		return err
	}
	if err := os.Rename(stage, output); err != nil {
		return err
	}
	progress("已接管预制混合恢复固件并保存全树摘要", source.Bytes, source.Bytes)
	return nil
}
