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
	"sort"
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
	Readlink(ctx context.Context, name string) (string, error)
	WriteFile(ctx context.Context, name string, in io.Reader, size int64, mode uint32) error
	Rename(ctx context.Context, oldName, newName string) error
	Mkdir(ctx context.Context, name string, mode uint32) error
	Symlink(ctx context.Context, name, target string) error
	Remove(ctx context.Context, name string) error
	Sync(ctx context.Context) error
	Close() error
}

// OfflineAPFSOpener opens one APFS volume inside a GPT disk image partition slice.
type OfflineAPFSOpener func(ctx context.Context, diskPath string, writable bool, part iosbuild.GPTPartition, vol uint32) (OfflineAPFSVolume, error)

// OfflineVolumeMap maps mount prefixes ("/mnt1", "/mnt2", "/mnt6") to their
// discovered APFS volume indices inside the GPT Apple APFS partition.
type OfflineVolumeMap struct {
	Partition iosbuild.GPTPartition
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
	return func(ctx context.Context, diskPath string, writable bool, part iosbuild.GPTPartition, vol uint32) (OfflineAPFSVolume, error) {
		offset, size, ok := part.ByteRange()
		if !ok {
			return nil, fmt.Errorf("invalid GPT partition %d byte range", part.Index)
		}
		return iosbuild.OpenAPFSImageSlice(ctx, helper, diskPath, writable, offset, size, vol)
	}
}

func prebootProbePaths(payload InstallPayload) []string {
	seen := map[string]struct{}{}
	var probes []string
	add := func(p string) {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			probes = append(probes, p)
		}
	}
	for _, f := range payload.Files {
		if m, rel, ok := splitMountPrefix(f.Target); ok && m == "/mnt6" {
			parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
			if len(parts) > 0 && parts[0] != "" {
				add("/" + parts[0])
			}
		}
	}
	add("/active")
	add("/Cryptexes")
	return probes
}

// DiscoverOfflineVolumes scans the GPT APFS partition and probes up to maxVols
// APFS volumes read-only (strictly one volume at a time) to identify System
// (/mnt1), Data (/mnt2), and Preboot (/mnt6) without booting QEMU.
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
		Partition: part,
		Volumes:   map[string]uint32{},
	}
	prebootProbes := prebootProbePaths(payload)
	for vol := uint32(0); vol < maxVols; vol++ {
		if err := ctx.Err(); err != nil {
			return OfflineVolumeMap{}, err
		}
		img, err := opener(ctx, diskPath, false, part, vol)
		if err != nil {
			continue
		}
		// Never guess which installed system or Preboot to use on a multi-boot disk.
		mount := ""
		var buf bytes.Buffer
		if _, err := img.ReadFile(ctx, "/System/Library/CoreServices/SystemVersion.plist", &buf, 1<<20); err == nil {
			var version struct{ ProductVersion, ProductBuildVersion string }
			if _, err := plist.Unmarshal(buf.Bytes(), &version); err == nil &&
				version.ProductVersion == payload.Version && version.ProductBuildVersion == payload.Build {
				mount = "/mnt1"
			}
		} else {
			for _, probe := range prebootProbes {
				if _, err := img.Stat(ctx, probe); err == nil {
					mount = "/mnt6"
					break
				}
			}
			if mount == "" {
				if _, err := img.Stat(ctx, "/mobile"); err == nil {
					mount = "/mnt2"
				}
			}
		}
		closeErr := img.Close()
		if mount != "" {
			if closeErr != nil {
				return OfflineVolumeMap{}, fmt.Errorf("close APFS probe for %s: %w", mount, closeErr)
			}
			if _, taken := found.Volumes[mount]; taken {
				return OfflineVolumeMap{}, fmt.Errorf("%w: ambiguous APFS volume for %s", errOfflineAPFSUnavailable, mount)
			}
			found.Volumes[mount] = vol
		}
	}
	if err := ctx.Err(); err != nil {
		return OfflineVolumeMap{}, err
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

func ensureOfflineDir(ctx context.Context, vol OfflineAPFSVolume, dir string, verified map[string]bool) error {
	dir = path.Clean(dir)
	if dir == "/" || dir == "." || verified[dir] {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	cur := ""
	for _, p := range parts {
		cur += "/" + p
		if verified[cur] {
			continue
		}
		if err := vol.Mkdir(ctx, cur, 0o755); err != nil {
			return err
		}
		if len(verified) < 16384 {
			verified[cur] = true
		}
	}
	return nil
}

type volumeWork struct {
	dirs    []GuestDirectory
	files   []iosbuild.GuestFile
	aliases []GuestAlias
}

// InstallPayloadOffline writes directories, files (atomically via staging file
// + SHA-256 readback + rename), and symlinks directly to the target APFS
// volumes strictly ONE volume at a time so the APFS container is never opened
// concurrently by two LKL workers.
func InstallPayloadOffline(
	ctx context.Context,
	diskPath string,
	payloadDir, apfsHelper string,
	payload InstallPayload,
	volumes OfflineVolumeMap,
	opener OfflineAPFSOpener,
	progress func(string, int64, int64),
) (written int64, resultErr error) {
	groups, err := payloadVolumes(payload, apfsHelper)
	if err != nil {
		return 0, err
	}
	sources, err := iosbuild.OpenGuestSources(payloadDir)
	if err != nil {
		return 0, err
	}
	defer func() { resultErr = errors.Join(resultErr, sources.Close()) }()
	byMount := map[string]*volumeWork{}
	ensureWork := func(mount string) *volumeWork {
		if w, ok := byMount[mount]; ok {
			return w
		}
		w := &volumeWork{}
		byMount[mount] = w
		return w
	}

	for _, d := range payload.Directories {
		mount, _, ok := splitMountPrefix(d.Path)
		if !ok {
			return 0, fmt.Errorf("unsupported offline mount path: %s", d.Path)
		}
		ensureWork(mount).dirs = append(ensureWork(mount).dirs, d)
	}
	var totalBytes int64
	for _, f := range payload.Files {
		mount, _, ok := splitMountPrefix(f.Target)
		if !ok {
			return 0, fmt.Errorf("unsupported offline file target: %s", f.Target)
		}
		ensureWork(mount).files = append(ensureWork(mount).files, f)
		totalBytes += f.Bytes
	}
	for _, a := range payload.Aliases {
		mount, _, ok := splitMountPrefix(a.Path)
		if !ok {
			return 0, fmt.Errorf("unsupported offline alias path: %s", a.Path)
		}
		ensureWork(mount).aliases = append(ensureWork(mount).aliases, a)
	}

	// Deterministic mount order; strictly one writable LKL APFS session at a time.
	mounts := make([]string, 0, len(byMount))
	for mount := range byMount {
		if _, ok := volumes.Volumes[mount]; !ok {
			return 0, fmt.Errorf("offline APFS volume not mapped for %s", mount)
		}
		mounts = append(mounts, mount)
	}
	sort.Strings(mounts)

	var writtenBytes int64
	for i, mount := range mounts {
		v, err := opener(ctx, diskPath, true, volumes.Partition, volumes.Volumes[mount])
		if err != nil {
			return writtenBytes, err
		}
		// A sealed System volume opens read-only during discovery but rejects
		// this mount. Hash the source volumes only after it succeeds, before
		// issuing any directory or file operations.
		if i == 0 {
			if err := attachVolumes(ctx, sources, groups, payloadDir, apfsHelper); err != nil {
				return 0, errors.Join(err, v.Close())
			}
		}
		work := byMount[mount]
		mountBytes, workErr := applyOfflineVolumeWork(ctx, v, sources, work, writtenBytes, totalBytes, progress)
		writtenBytes = mountBytes
		if workErr != nil {
			_ = v.Close()
			return writtenBytes, workErr
		}
		if err := v.Sync(ctx); err != nil {
			_ = v.Close()
			return writtenBytes, fmt.Errorf("offline APFS sync %s: %w", mount, err)
		}
		if err := v.Close(); err != nil {
			return writtenBytes, fmt.Errorf("offline APFS close %s: %w", mount, err)
		}
	}
	return writtenBytes, nil
}

func applyOfflineVolumeWork(
	ctx context.Context,
	v OfflineAPFSVolume,
	sources *iosbuild.GuestSources,
	work *volumeWork,
	writtenBytes, totalBytes int64,
	progress func(string, int64, int64),
) (int64, error) {
	// A single worker holds the volume exclusively. Mkdir also checks that
	// existing paths are directories, never symlinks. Forget them on close.
	verified := make(map[string]bool)
	for _, d := range work.dirs {
		_, rel, _ := splitMountPrefix(d.Path)
		if err := ensureOfflineDir(ctx, v, path.Dir(rel), verified); err != nil {
			return writtenBytes, err
		}
		if info, err := v.Stat(ctx, rel); err == nil && info.Mode&0o170000 == 0o120000 {
			if d.ReplaceSymlinkTarget == "" {
				return writtenBytes, fmt.Errorf("unexpected symlink at %s", d.Path)
			}
			gotTarget, err := v.Readlink(ctx, rel)
			if err != nil {
				return writtenBytes, fmt.Errorf("offline APFS readlink %s: %w", d.Path, err)
			}
			if gotTarget != d.ReplaceSymlinkTarget {
				return writtenBytes, fmt.Errorf("offline APFS symlink target mismatch at %s: got %q, want %q", d.Path, gotTarget, d.ReplaceSymlinkTarget)
			}
			if err := v.Remove(ctx, rel); err != nil {
				return writtenBytes, err
			}
		}
		if err := ensureOfflineDir(ctx, v, rel, verified); err != nil {
			return writtenBytes, err
		}
	}

	for _, f := range work.files {
		_, rel, _ := splitMountPrefix(f.Target)
		if err := ensureOfflineDir(ctx, v, path.Dir(rel), verified); err != nil {
			return writtenBytes, err
		}
		skipWrite, err := checkOfflineExistingFile(ctx, v, rel, f)
		if err != nil {
			return writtenBytes, err
		}
		if skipWrite {
			writtenBytes += f.Bytes
			if progress != nil {
				progress("离线 APFS 直写客体文件", writtenBytes, totalBytes)
			}
			continue
		}
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		// Stage to a sibling temporary path, verify SHA-256 readback, then atomically
		// rename onto rel so a partial failure never corrupts the stock file.
		tag := f.SHA256
		if len(tag) > 12 {
			tag = tag[:12]
		}
		if tag == "" {
			tag = "tmp"
		}
		stage := path.Join(path.Dir(rel), fmt.Sprintf(".sinapis-%s.partial", tag))
		writeErr := sources.Read(ctx, f, func(src io.Reader) error {
			return v.WriteFile(ctx, stage, src, f.Bytes, mode)
		})
		if writeErr != nil {
			_ = v.Remove(ctx, stage)
			return writtenBytes, fmt.Errorf("offline APFS write %s: %w", f.Target, writeErr)
		}
		if f.SHA256 != "" {
			hasher := sha256.New()
			n, err := v.ReadFile(ctx, stage, hasher, f.Bytes)
			if err != nil {
				_ = v.Remove(ctx, stage)
				return writtenBytes, fmt.Errorf("offline APFS verify %s: %w", f.Target, err)
			}
			if n != f.Bytes || !strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), f.SHA256) {
				_ = v.Remove(ctx, stage)
				return writtenBytes, fmt.Errorf("offline APFS digest mismatch for %s", f.Target)
			}
		}
		if err := v.Rename(ctx, stage, rel); err != nil {
			_ = v.Remove(ctx, stage)
			return writtenBytes, fmt.Errorf("offline APFS rename %s: %w", f.Target, err)
		}
		writtenBytes += f.Bytes
		if progress != nil {
			progress("离线 APFS 直写客体文件", writtenBytes, totalBytes)
		}
	}

	for _, alias := range work.aliases {
		_, rel, _ := splitMountPrefix(alias.Path)
		if err := ensureOfflineDir(ctx, v, path.Dir(rel), verified); err != nil {
			return writtenBytes, err
		}
		if info, err := v.Stat(ctx, rel); err == nil {
			if info.Mode&0o170000 != 0o120000 {
				return writtenBytes, fmt.Errorf("offline APFS alias target %s is not a symlink", alias.Path)
			}
			gotTarget, err := v.Readlink(ctx, rel)
			if err != nil {
				return writtenBytes, fmt.Errorf("offline APFS readlink %s: %w", alias.Path, err)
			}
			if gotTarget == alias.Target {
				continue
			}
			if alias.PreviousTarget == "" || gotTarget != alias.PreviousTarget {
				return writtenBytes, fmt.Errorf("offline APFS alias %s has unexpected target %q", alias.Path, gotTarget)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return writtenBytes, fmt.Errorf("offline APFS stat alias %s: %w", alias.Path, err)
		}
		if err := v.Symlink(ctx, rel, alias.Target); err != nil {
			return writtenBytes, fmt.Errorf("offline APFS symlink %s: %w", alias.Path, err)
		}
	}
	return writtenBytes, nil
}

func checkOfflineExistingFile(ctx context.Context, v OfflineAPFSVolume, rel string, f iosbuild.GuestFile) (alreadyInstalled bool, err error) {
	info, statErr := v.Stat(ctx, rel)
	if errors.Is(statErr, os.ErrNotExist) {
		if f.PreviousSHA256 != "" {
			return false, fmt.Errorf("offline APFS expected existing file %s", f.Target)
		}
		return false, nil
	}
	if statErr != nil {
		return false, fmt.Errorf("offline APFS stat %s: %w", f.Target, statErr)
	}
	if info.Mode&0o170000 != 0o100000 {
		return false, fmt.Errorf("offline APFS existing path %s is not a regular file", f.Target)
	}
	limit := int64(info.Size)
	if limit < 0 || limit > 8<<30 {
		return false, fmt.Errorf("offline APFS existing file %s exceeds 8 GiB limit", f.Target)
	}
	hasher := sha256.New()
	if _, err := v.ReadFile(ctx, rel, hasher, limit); err != nil {
		return false, fmt.Errorf("offline APFS read existing %s: %w", f.Target, err)
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	if f.SHA256 != "" && strings.EqualFold(got, f.SHA256) {
		return true, nil
	}
	if f.PreviousSHA256 == "" {
		return false, fmt.Errorf("offline APFS refusing to overwrite unexpected existing file %s", f.Target)
	}
	if !strings.EqualFold(got, f.PreviousSHA256) {
		return false, fmt.Errorf("offline APFS previous digest mismatch for %s", f.Target)
	}
	return false, nil
}
