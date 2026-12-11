package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

// OfflineAPFSVolume abstracts the subset of *iosbuild.APFSImage needed by the
// offline CFW installer so unit tests and benchmarks can verify throughput and
// error semantics without requiring a live LKL kernel binary.
type OfflineAPFSVolume interface {
	Stat(ctx context.Context, name string) (iosbuild.RemoteFile, error)
	ReadFile(ctx context.Context, name string, out io.Writer, limit int64) (int64, error)
	WriteFile(ctx context.Context, name string, in io.Reader, size int64, mode uint32) error
	Mkdir(ctx context.Context, name string, mode uint32) error
	Symlink(ctx context.Context, name, target string) error
	Remove(ctx context.Context, name string) error
	Sync(ctx context.Context) error
	Close() error
}

// OfflineAPFSOpener opens one APFS volume inside a GPT disk image.
type OfflineAPFSOpener func(ctx context.Context, diskPath string, writable bool, part, vol uint32) (OfflineAPFSVolume, error)

// OfflineVolumeMap maps mount prefixes ("/mnt1", "/mnt2", "/mnt6") to their
// discovered APFS volume indices inside the GPT Apple APFS partition.
type OfflineVolumeMap struct {
	Partition uint32
	Volumes   map[string]uint32
}

var errOfflineAPFSUnavailable = errors.New("offline APFS direct install unavailable for this disk")

func splitMountPrefix(guestPath string) (mount string, rel string, ok bool) {
	cleaned := path.Clean(guestPath)
	for _, prefix := range []string{"/mnt1", "/mnt2", "/mnt6", "/mnt7"} {
		if cleaned == prefix {
			return prefix, "/", true
		}
		if strings.HasPrefix(cleaned, prefix+"/") {
			return prefix, strings.TrimPrefix(cleaned, prefix), true
		}
	}
	return "", "", false
}

func defaultAPFSOpener(helper string) OfflineAPFSOpener {
	return func(ctx context.Context, diskPath string, writable bool, part, vol uint32) (OfflineAPFSVolume, error) {
		return iosbuild.OpenAPFSImageWithVolume(ctx, helper, diskPath, writable, part, vol)
	}
}

// DiscoverOfflineVolumes scans the GPT APFS partition and probes up to maxVols
// APFS volumes read-only to identify System (/mnt1), Data (/mnt2), and Preboot
// (/mnt6) without booting QEMU.
func DiscoverOfflineVolumes(
	ctx context.Context,
	diskPath string,
	payload InstallPayload,
	opener OfflineAPFSOpener,
	maxVols uint32,
) (OfflineVolumeMap, error) {
	part, err := iosbuild.FindAPFSPartition(diskPath)
	if err != nil {
		return OfflineVolumeMap{}, fmt.Errorf("%w: %v", errOfflineAPFSUnavailable, err)
	}
	if maxVols == 0 {
		maxVols = 8
	}
	found := OfflineVolumeMap{
		Partition: part.Index,
		Volumes:   map[string]uint32{},
	}
	for vol := uint32(0); vol < maxVols; vol++ {
		img, err := opener(ctx, diskPath, false, part.Index, vol)
		if err != nil {
			continue
		}
		// Identify /mnt1 (System) by SystemVersion.plist matching payload.
		var buf bytes.Buffer
		if _, err := img.ReadFile(ctx, "/System/Library/CoreServices/SystemVersion.plist", &buf, 1<<20); err == nil {
			var version struct{ ProductVersion, ProductBuildVersion string }
			if _, err := plist.Unmarshal(buf.Bytes(), &version); err == nil &&
				version.ProductVersion == payload.Version && version.ProductBuildVersion == payload.Build {
				found.Volumes["/mnt1"] = vol
			}
		} else if _, err := img.Stat(ctx, "/Cryptexes"); err == nil {
			if _, taken := found.Volumes["/mnt6"]; !taken {
				found.Volumes["/mnt6"] = vol
			}
		} else if _, err := img.Stat(ctx, "/mobile"); err == nil {
			if _, taken := found.Volumes["/mnt2"]; !taken {
				found.Volumes["/mnt2"] = vol
			}
		}
		_ = img.Close()
	}
	// Every mount prefix referenced by payload must be discovered.
	needed := requiredMounts(payload)
	for mount := range needed {
		if _, ok := found.Volumes[mount]; !ok {
			return OfflineVolumeMap{}, fmt.Errorf("%w: missing APFS volume for %s", errOfflineAPFSUnavailable, mount)
		}
	}
	return found, nil
}

func requiredMounts(payload InstallPayload) map[string]struct{} {
	needed := map[string]struct{}{"/mnt1": {}}
	for _, d := range payload.Directories {
		if m, _, ok := splitMountPrefix(d.Path); ok {
			needed[m] = struct{}{}
		}
	}
	for _, f := range payload.Files {
		if m, _, ok := splitMountPrefix(f.Target); ok {
			needed[m] = struct{}{}
		}
	}
	for _, a := range payload.Aliases {
		if m, _, ok := splitMountPrefix(a.Path); ok {
			needed[m] = struct{}{}
		}
	}
	return needed
}

func ensureOfflineDir(ctx context.Context, vol OfflineAPFSVolume, dir string) error {
	dir = path.Clean(dir)
	if dir == "/" || dir == "." {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	cur := ""
	for _, p := range parts {
		cur += "/" + p
		if err := vol.Mkdir(ctx, cur, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// InstallPayloadOffline writes directories, files (with SHA-256 readback check),
// and symlinks directly to the target APFS volumes without launching QEMU.
func InstallPayloadOffline(
	ctx context.Context,
	diskPath string,
	payloadDir string,
	payload InstallPayload,
	volumes OfflineVolumeMap,
	opener OfflineAPFSOpener,
	progress func(string, int64, int64),
) (int64, error) {
	opened := map[string]OfflineAPFSVolume{}
	defer func() {
		for _, v := range opened {
			_ = v.Close()
		}
	}()
	getVol := func(mount string) (OfflineAPFSVolume, error) {
		if v, ok := opened[mount]; ok {
			return v, nil
		}
		idx, ok := volumes.Volumes[mount]
		if !ok {
			return nil, fmt.Errorf("offline APFS volume not mapped for %s", mount)
		}
		v, err := opener(ctx, diskPath, true, volumes.Partition, idx)
		if err != nil {
			return nil, err
		}
		opened[mount] = v
		return v, nil
	}

	for _, d := range payload.Directories {
		mount, rel, ok := splitMountPrefix(d.Path)
		if !ok {
			return 0, fmt.Errorf("unsupported offline mount path: %s", d.Path)
		}
		v, err := getVol(mount)
		if err != nil {
			return 0, err
		}
		if info, err := v.Stat(ctx, rel); err == nil && info.Mode&0o170000 == 0o120000 {
			if d.ReplaceSymlinkTarget == "" {
				return 0, fmt.Errorf("unexpected symlink at %s", d.Path)
			}
			if err := v.Remove(ctx, rel); err != nil {
				return 0, err
			}
		}
		if err := ensureOfflineDir(ctx, v, rel); err != nil {
			return 0, err
		}
	}

	var totalBytes int64
	for _, f := range payload.Files {
		totalBytes += f.Bytes
	}
	var writtenBytes int64
	for _, f := range payload.Files {
		mount, rel, ok := splitMountPrefix(f.Target)
		if !ok {
			return writtenBytes, fmt.Errorf("unsupported offline file target: %s", f.Target)
		}
		v, err := getVol(mount)
		if err != nil {
			return writtenBytes, err
		}
		if f.PreviousSHA256 != "" {
			prevHasher := sha256.New()
			if _, err := v.ReadFile(ctx, rel, prevHasher, 512<<20); err != nil {
				return writtenBytes, fmt.Errorf("offline APFS read previous %s: %w", f.Target, err)
			}
			gotPrev := hex.EncodeToString(prevHasher.Sum(nil))
			if !strings.EqualFold(gotPrev, f.PreviousSHA256) && !strings.EqualFold(gotPrev, f.SHA256) {
				return writtenBytes, fmt.Errorf("offline APFS previous digest mismatch for %s", f.Target)
			}
		}
		if err := ensureOfflineDir(ctx, v, path.Dir(rel)); err != nil {
			return writtenBytes, err
		}
		srcPath := filepath.Join(payloadDir, filepath.FromSlash(f.Source))
		src, err := os.Open(srcPath)
		if err != nil {
			return writtenBytes, err
		}
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		writeErr := v.WriteFile(ctx, rel, src, f.Bytes, mode)
		_ = src.Close()
		if writeErr != nil {
			return writtenBytes, fmt.Errorf("offline APFS write %s: %w", f.Target, writeErr)
		}
		// Verify SHA-256 readback when digest is provided.
		if f.SHA256 != "" {
			hasher := sha256.New()
			n, err := v.ReadFile(ctx, rel, hasher, f.Bytes)
			if err != nil {
				return writtenBytes, fmt.Errorf("offline APFS verify %s: %w", f.Target, err)
			}
			if n != f.Bytes || !strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), f.SHA256) {
				return writtenBytes, fmt.Errorf("offline APFS digest mismatch for %s", f.Target)
			}
		}
		writtenBytes += f.Bytes
		if progress != nil {
			progress("离线 APFS 直写客体文件", writtenBytes, totalBytes)
		}
	}

	for _, alias := range payload.Aliases {
		mount, rel, ok := splitMountPrefix(alias.Path)
		if !ok {
			return writtenBytes, fmt.Errorf("unsupported offline alias path: %s", alias.Path)
		}
		v, err := getVol(mount)
		if err != nil {
			return writtenBytes, err
		}
		if err := ensureOfflineDir(ctx, v, path.Dir(rel)); err != nil {
			return writtenBytes, err
		}
		if err := v.Symlink(ctx, rel, alias.Target); err != nil {
			return writtenBytes, fmt.Errorf("offline APFS symlink %s: %w", alias.Path, err)
		}
	}

	for mount, v := range opened {
		if err := v.Sync(ctx); err != nil {
			return writtenBytes, fmt.Errorf("offline APFS sync %s: %w", mount, err)
		}
		if err := v.Close(); err != nil {
			return writtenBytes, fmt.Errorf("offline APFS close %s: %w", mount, err)
		}
		delete(opened, mount)
	}
	return writtenBytes, nil
}
