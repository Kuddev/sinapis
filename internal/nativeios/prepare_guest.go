package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

type GuestPreparationOptions struct {
	BaseManifest, Originals, Helper, Donor, Output string
	APFSHelper                                     string
}

type GuestPreparationResult struct {
	Manifest      string `json:"manifest"`
	Record        string `json:"record"`
	PrebootTarget string `json:"preboot_target"`
	Files         int    `json:"files"`
	Bytes         int64  `json:"bytes"`
}

type guestPreparationRecord struct {
	Schema              int                  `json:"schema"`
	Model               string               `json:"model"`
	Version             string               `json:"version"`
	Build               string               `json:"build"`
	BaseManifestSHA256  string               `json:"base_manifest_sha256"`
	HelperSHA256        string               `json:"helper_sha256"`
	DonorSHA256         string               `json:"donor_sha256"`
	SystemVersionSHA256 string               `json:"system_version_sha256"`
	Files               []iosbuild.GuestFile `json:"files"`
}

// PrepareGuest completes an extracted, signed CFW payload with the restored
// device tree and three boot services. It publishes a new manifest beside the
// base manifest so large Cryptex files keep their existing relative paths.
func PrepareGuest(ctx context.Context, o GuestPreparationOptions, emit func(iosbuild.FirmwareProgress)) (GuestPreparationResult, error) {
	var result GuestPreparationResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	for _, name := range []string{o.BaseManifest, o.Originals, o.Helper, o.Donor, o.Output} {
		if !filepath.IsAbs(name) || strings.ContainsAny(name, "\x00\r\n") {
			return result, errors.New("guest preparation requires absolute input and output paths")
		}
	}
	baseDir, err := filepath.EvalSymlinks(filepath.Dir(o.BaseManifest))
	if err != nil {
		return result, err
	}
	outputDir, err := filepath.EvalSymlinks(filepath.Dir(o.Output))
	if err != nil {
		return result, err
	}
	baseInfo, err := os.Stat(baseDir)
	if err != nil {
		return result, err
	}
	outputInfo, err := os.Stat(outputDir)
	if err != nil || !os.SameFile(baseInfo, outputInfo) {
		return result, errors.New("final CFW manifest must be beside the base manifest")
	}
	if _, err := os.Lstat(o.Output); !errors.Is(err, os.ErrNotExist) {
		return result, errors.New("final CFW manifest must be a new file")
	}
	_, baseHash, err := digestFile(ctx, o.BaseManifest)
	if err != nil {
		return result, err
	}
	var payload InstallPayload
	if err := readJSONLimit(o.BaseManifest, &payload, 32<<20); err != nil {
		return result, err
	}
	if payload.Schema != 1 || payload.Model != "iPhone17,3" || payload.Version != "26.6.2" || payload.Build != "23G90" {
		return result, errors.New("guest preparation supports iPhone17,3 / iOS 26.6.2 / 23G90")
	}
	if err := checkPayloadLayout(payload); err != nil {
		return result, err
	}
	originals, err := os.OpenRoot(o.Originals)
	if err != nil {
		return result, err
	}
	defer originals.Close()
	versionData, err := readGuestOriginal(originals, "mnt1/System/Library/CoreServices/SystemVersion.plist", 1<<20)
	if err != nil {
		return result, err
	}
	var version struct{ ProductVersion, ProductBuildVersion string }
	if _, err := plist.Unmarshal(versionData, &version); err != nil {
		return result, err
	}
	if version.ProductVersion != payload.Version || version.ProductBuildVersion != payload.Build {
		return result, errors.New("restored System version/build differs from the CFW payload")
	}
	preboot, err := fs.Glob(originals.FS(), "mnt6/*/usr/standalone/firmware/devicetree.img4")
	if err != nil || len(preboot) != 1 {
		return result, errors.New("guest originals must contain exactly one restored Preboot devicetree.img4")
	}
	patches := []struct {
		component, original, output string
		mode                        uint32
	}{
		{"preboot", preboot[0], "devicetree.img4", 0644},
		{"seputil", "mnt1/usr/libexec/seputil", "seputil", 0755},
		{"launchd-cache-loader", "mnt1/usr/libexec/launchd_cache_loader", "launchd_cache_loader", 0755},
		{"mobileactivationd", "mnt1/usr/libexec/mobileactivationd", "mobileactivationd", 0755},
	}
	for _, file := range payload.Files {
		for _, patch := range patches {
			if file.Target == "/"+patch.original || strings.HasPrefix(file.Target, "/mnt6/") {
				return result, fmt.Errorf("base payload already contains a guest preparation target: %s", file.Target)
			}
		}
	}
	planned := payload
	planned.Files = append([]iosbuild.GuestFile(nil), payload.Files...)
	for _, patch := range patches {
		planned.Files = append(planned.Files, iosbuild.GuestFile{Target: "/" + patch.original})
	}
	if err := checkInstallComponents(planned); err != nil {
		return result, err
	}
	if err := checkPayloadLayout(planned); err != nil {
		return result, err
	}
	// Reject incomplete plans before decoding gigabytes of Cryptex members.
	if err := checkPayloadSources(ctx, baseDir, payload, o.APFSHelper); err != nil {
		return result, err
	}
	_, helperHash, err := digestFile(ctx, o.Helper)
	if err != nil {
		return result, err
	}
	stage, err := os.MkdirTemp(baseDir, "guest-prepared-")
	if err != nil {
		return result, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	snapshots := filepath.Join(stage, "originals")
	if err := os.Mkdir(snapshots, 0700); err != nil {
		return result, err
	}
	// Helpers receive private snapshots, retaining the captured guest originals.
	donor, err := os.Open(o.Donor)
	if err != nil {
		return result, err
	}
	donorPath := filepath.Join(snapshots, "donor.im4p")
	donorHash, copyErr := snapshotGuestInput(ctx, donor, donorPath)
	if err := errors.Join(copyErr, donor.Close()); err != nil {
		return result, err
	}
	versionHash := sha256.Sum256(versionData)
	record := guestPreparationRecord{
		Schema: 1, Model: payload.Model, Version: payload.Version, Build: payload.Build,
		BaseManifestSHA256: baseHash, HelperSHA256: helperHash, DonorSHA256: donorHash,
		SystemVersionSHA256: hex.EncodeToString(versionHash[:]),
	}
	// Snapshot every required original before invoking the first helper.
	for _, patch := range patches {
		input, err := openGuestOriginal(originals, patch.original)
		if err != nil {
			return result, err
		}
		hash, copyErr := snapshotGuestInput(ctx, input, filepath.Join(snapshots, patch.output))
		if err := errors.Join(copyErr, input.Close()); err != nil {
			return result, err
		}
		record.Files = append(record.Files, iosbuild.GuestFile{
			Source: filepath.ToSlash(filepath.Join(filepath.Base(stage), patch.output)),
			Target: "/" + patch.original, PreviousSHA256: hash, Mode: patch.mode,
		})
	}
	for i, patch := range patches {
		output := filepath.Join(stage, patch.output)
		options := iosbuild.GuestPatchOptions{
			Helper: o.Helper, Component: patch.component, Version: payload.Version,
			Input: filepath.Join(snapshots, patch.output), Output: output,
		}
		if patch.component == "preboot" {
			options.Donor = donorPath
		}
		if err := iosbuild.RunGuestPatch(ctx, options, emit); err != nil {
			return result, fmt.Errorf("prepare %s: %w", patch.component, err)
		}
		if _, hash, err := digestFile(ctx, options.Input); err != nil {
			return result, err
		} else if hash != record.Files[i].PreviousSHA256 {
			return result, fmt.Errorf("guest helper changed its %s input snapshot", patch.component)
		}
		info, err := os.Lstat(output)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 256<<20 {
			return result, fmt.Errorf("guest helper did not produce a bounded regular %s file", patch.component)
		}
		n, hash, err := digestFile(ctx, output)
		if err != nil {
			return result, err
		}
		record.Files[i].Bytes, record.Files[i].SHA256 = n, hash
		payload.Files = append(payload.Files, record.Files[i])
	}
	if err := CheckInstallPayload(ctx, baseDir, payload, payload.Model, payload.Version, o.APFSHelper); err != nil {
		return result, err
	}
	for _, input := range []struct{ name, hash string }{{o.BaseManifest, baseHash}, {o.Helper, helperHash}, {donorPath, donorHash}} {
		_, hash, err := digestFile(ctx, input.name)
		if err != nil {
			return result, err
		}
		if hash != input.hash {
			return result, fmt.Errorf("guest preparation input changed: %s", input.name)
		}
	}
	result.Record = filepath.Join(stage, "preparation.json")
	if err := writeJSON(result.Record, record); err != nil {
		return GuestPreparationResult{}, err
	}
	stagedManifest := filepath.Join(stage, ".payload.json")
	if err := writeJSON(stagedManifest, payload); err != nil {
		return GuestPreparationResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return GuestPreparationResult{}, err
	}
	// A same-filesystem hard link publishes all JSON bytes at once and fails if
	// another invocation already published this output (including on Windows).
	if err := os.Link(stagedManifest, o.Output); err != nil {
		return GuestPreparationResult{}, fmt.Errorf("publish new CFW manifest: %w", err)
	}
	published = true
	_ = os.Remove(stagedManifest)
	result.Manifest, result.PrebootTarget, result.Files = o.Output, "/"+preboot[0], len(payload.Files)
	for _, file := range payload.Files {
		result.Bytes += file.Bytes
	}
	return result, nil
}

func openGuestOriginal(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("guest original is not a regular file: %s", name)
	}
	return root.Open(filepath.FromSlash(name))
}

func readGuestOriginal(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := openGuestOriginal(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("guest original metadata exceeds its limit")
	}
	return data, err
}

func snapshotGuestInput(ctx context.Context, input *os.File, output string) (string, error) {
	info, err := input.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 256<<20 {
		return "", errors.New("guest preparation input must be a regular file of at most 256 MiB")
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	buffer := make([]byte, 64<<10)
	var total int64
	for err == nil {
		if err = ctx.Err(); err != nil {
			break
		}
		var n int
		n, err = input.Read(buffer)
		total += int64(n)
		if total > info.Size() {
			err = errors.New("guest preparation input grew while copying")
			break
		}
		if n > 0 {
			if _, writeErr := io.MultiWriter(out, hash).Write(buffer[:n]); writeErr != nil {
				err = writeErr
				break
			}
		}
		if err == io.EOF {
			err = nil
			break
		}
	}
	if err == nil && total != info.Size() {
		err = errors.New("guest preparation input shrank while copying")
	}
	err = errors.Join(err, out.Sync(), out.Close())
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
