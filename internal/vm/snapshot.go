package vm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

// SnapshotRecord describes a bundle baseline or a QEMU internal snapshot.
type SnapshotRecord struct {
	Live          bool      `json:"live,omitempty"`
	VMStateBytes  int64     `json:"vm_state_bytes,omitempty"`
	Name          string    `json:"name"`
	CreatedAt     time.Time `json:"created_at"`
	BaseDiskBytes int64     `json:"base_disk_bytes"`
	OverlayBytes  int64     `json:"overlay_bytes"`
	OverlaySHA256 string    `json:"overlay_sha256"`
	HasNVRAM      bool      `json:"has_nvram"`
	HasSEPStorage bool      `json:"has_sep_storage"`
	HasGfxRes     bool      `json:"has_gfx_res"`
	Directory     string    `json:"directory"`
}

type SnapshotOptions struct {
	RuntimeDir string
	QEMUImg    string
}

const (
	snapshotsDirName = "snapshots"
	snapshotMetaFile = "meta.json"
)

func ValidateSnapshotName(name string) error {
	if name == "" || len(name) > 64 {
		return errors.New("快照名称长度必须在 1 到 64 个字符之间")
	}
	if name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return errors.New("快照名称不能以点号开头")
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return fmt.Errorf("快照名称包含不支持的字符：%q", r)
	}
	return nil
}

// FindQEMUImg locates qemu-img (or qemu-img.exe on Windows), checking an explicit
// override first, then the VM runtime directory, then PATH.
func FindQEMUImg(runtimeDir, explicit, goos string) (string, error) {
	if explicit != "" {
		info, err := os.Stat(explicit)
		if err != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("指定的 qemu-img 不可用：%s", explicit)
		}
		return explicit, nil
	}
	bin := "qemu-img"
	if goos == "windows" {
		bin += ".exe"
	}
	if runtimeDir != "" {
		candidate := filepath.Join(runtimeDir, bin)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	found, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("未找到 %s，请确保引擎运行时目录或 PATH 包含该工具", bin)
	}
	return found, nil
}

// CreateSnapshot captures a named clean-baseline snapshot of a stopped VM's
// Disk.qcow2 overlay together with nvram.bin, SEPStorage, and gfx-res.
// If Disk.qcow2 does not yet exist, it initializes a thin qcow2 overlay backed
// by Disk.img via qemu-img so Disk.img stays read-only and shared.
func CreateSnapshot(ctx context.Context, vmDir, name string, opts SnapshotOptions) (SnapshotRecord, error) {
	var rec SnapshotRecord
	if err := ValidateSnapshotName(name); err != nil {
		return rec, err
	}
	absDir, err := filepath.Abs(vmDir)
	if err != nil {
		return rec, err
	}
	lock, err := acquireSnapshotLock(absDir)
	if err != nil {
		return rec, fmt.Errorf("获取 VM 快照锁失败：%w", err)
	}
	defer lock()

	baseDisk := filepath.Join(absDir, "Disk.img")
	baseInfo, err := os.Stat(baseDisk)
	if err != nil || !baseInfo.Mode().IsRegular() {
		return rec, errors.New("VM 目录缺少有效的 Disk.img 基线磁盘")
	}

	snapRoot := filepath.Join(absDir, snapshotsDirName)
	targetDir := filepath.Join(snapRoot, name)
	if _, err := os.Stat(targetDir); err == nil {
		return rec, fmt.Errorf("快照 %q 已存在", name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return rec, err
	}
	if err := os.MkdirAll(snapRoot, 0700); err != nil {
		return rec, err
	}

	overlayPath := filepath.Join(absDir, "Disk.qcow2")
	if _, err := os.Stat(overlayPath); errors.Is(err, os.ErrNotExist) {
		qemuImg, err := FindQEMUImg(opts.RuntimeDir, opts.QEMUImg, runtime.GOOS)
		if err != nil {
			return rec, err
		}
		// Use relative backing path "Disk.img" with cmd.Dir = absDir so the VM
		// bundle remains movable on both Windows and Linux.
		cmd := exec.CommandContext(ctx, qemuImg, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
		cmd.Dir = absDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			return rec, fmt.Errorf("初始化 Disk.qcow2 叠层失败：%w (%s)", err, strings.TrimSpace(string(out)))
		}
	} else if err != nil {
		return rec, err
	}

	tmpDir := filepath.Join(snapRoot, ".tmp-"+name+"-"+rand.Text())
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return rec, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	overlayBytes, overlayHash, err := copyFileHashed(ctx, overlayPath, filepath.Join(tmpDir, "Disk.qcow2"))
	if err != nil {
		return rec, fmt.Errorf("复制 Disk.qcow2 快照失败：%w", err)
	}
	hasNVRAM, err := copyOptionalFile(ctx, filepath.Join(absDir, "nvram.bin"), filepath.Join(tmpDir, "nvram.bin"))
	if err != nil {
		return rec, fmt.Errorf("复制 nvram.bin 失败：%w", err)
	}
	hasSEP, err := copyOptionalFile(ctx, filepath.Join(absDir, "SEPStorage"), filepath.Join(tmpDir, "SEPStorage"))
	if err != nil {
		return rec, fmt.Errorf("复制 SEPStorage 失败：%w", err)
	}
	hasGfx, err := copyOptionalFile(ctx, filepath.Join(absDir, "gfx-res"), filepath.Join(tmpDir, "gfx-res"))
	if err != nil {
		return rec, fmt.Errorf("复制 gfx-res 失败：%w", err)
	}

	rec = SnapshotRecord{
		Name:          name,
		CreatedAt:     time.Now().UTC(),
		BaseDiskBytes: baseInfo.Size(),
		OverlayBytes:  overlayBytes,
		OverlaySHA256: overlayHash,
		HasNVRAM:      hasNVRAM,
		HasSEPStorage: hasSEP,
		HasGfxRes:     hasGfx,
		Directory:     targetDir,
	}
	metaBytes, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return rec, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, snapshotMetaFile), metaBytes, 0600); err != nil {
		return rec, err
	}
	if err := os.Rename(tmpDir, targetDir); err != nil {
		return rec, err
	}
	cleanup = false
	return rec, nil
}

// ListSnapshots returns all valid named snapshots in vmDir sorted newest-first.
func ListSnapshots(vmDir string) ([]SnapshotRecord, error) {
	absDir, err := filepath.Abs(vmDir)
	if err != nil {
		return nil, err
	}
	snapRoot := filepath.Join(absDir, snapshotsDirName)
	entries, err := os.ReadDir(snapRoot)
	if errors.Is(err, os.ErrNotExist) {
		return []SnapshotRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]SnapshotRecord, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		metaPath := filepath.Join(snapRoot, entry.Name(), snapshotMetaFile)
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var rec SnapshotRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		rec.Directory = filepath.Join(snapRoot, entry.Name())
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// RestoreSnapshot verifies the named snapshot's integrity and atomically
// restores Disk.qcow2 (plus accompanying nvram.bin, SEPStorage, gfx-res) into
// the stopped VM bundle.
func RestoreSnapshot(ctx context.Context, vmDir, name string) (SnapshotRecord, error) {
	var rec SnapshotRecord
	if err := ValidateSnapshotName(name); err != nil {
		return rec, err
	}
	absDir, err := filepath.Abs(vmDir)
	if err != nil {
		return rec, err
	}
	lock, err := acquireSnapshotLock(absDir)
	if err != nil {
		return rec, fmt.Errorf("获取 VM 快照锁失败：%w", err)
	}
	defer lock()

	snapDir := filepath.Join(absDir, snapshotsDirName, name)
	metaBytes, err := os.ReadFile(filepath.Join(snapDir, snapshotMetaFile))
	if errors.Is(err, os.ErrNotExist) {
		return rec, fmt.Errorf("找不到名为 %q 的快照", name)
	}
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(metaBytes, &rec); err != nil {
		return rec, fmt.Errorf("快照元数据损坏：%w", err)
	}
	rec.Directory = snapDir

	snapOverlay := filepath.Join(snapDir, "Disk.qcow2")
	gotBytes, gotHash, err := hashFile(ctx, snapOverlay)
	if err != nil {
		return rec, fmt.Errorf("读取快照磁盘失败：%w", err)
	}
	if rec.OverlaySHA256 != "" && !strings.EqualFold(gotHash, rec.OverlaySHA256) {
		return rec, fmt.Errorf("快照 %q 校验失败（期望 %s，实际 %s），已中止恢复以保护当前磁盘", name, rec.OverlaySHA256, gotHash)
	}
	if rec.OverlayBytes > 0 && gotBytes != rec.OverlayBytes {
		return rec, fmt.Errorf("快照 %q 大小异常（期望 %d，实际 %d）", name, rec.OverlayBytes, gotBytes)
	}

	if err := atomicCopyReplace(ctx, snapOverlay, filepath.Join(absDir, "Disk.qcow2")); err != nil {
		return rec, fmt.Errorf("恢复 Disk.qcow2 失败：%w", err)
	}
	if rec.HasNVRAM {
		if err := atomicCopyReplace(ctx, filepath.Join(snapDir, "nvram.bin"), filepath.Join(absDir, "nvram.bin")); err != nil {
			return rec, fmt.Errorf("恢复 nvram.bin 失败：%w", err)
		}
	}
	if rec.HasSEPStorage {
		if err := atomicCopyReplace(ctx, filepath.Join(snapDir, "SEPStorage"), filepath.Join(absDir, "SEPStorage")); err != nil {
			return rec, fmt.Errorf("恢复 SEPStorage 失败：%w", err)
		}
	}
	if rec.HasGfxRes {
		if err := atomicCopyReplace(ctx, filepath.Join(snapDir, "gfx-res"), filepath.Join(absDir, "gfx-res")); err != nil {
			return rec, fmt.Errorf("恢复 gfx-res 失败：%w", err)
		}
	}
	return rec, nil
}

// DeleteSnapshot removes a named snapshot from a stopped VM bundle.
func DeleteSnapshot(vmDir, name string) error {
	if err := ValidateSnapshotName(name); err != nil {
		return err
	}
	absDir, err := filepath.Abs(vmDir)
	if err != nil {
		return err
	}
	lock, err := acquireSnapshotLock(absDir)
	if err != nil {
		return fmt.Errorf("获取 VM 快照锁失败：%w", err)
	}
	defer lock()

	snapDir := filepath.Join(absDir, snapshotsDirName, name)
	if _, err := os.Stat(snapDir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("找不到名为 %q 的快照", name)
	} else if err != nil {
		return err
	}
	return os.RemoveAll(snapDir)
}

// Acquire the same ownership lock as Start, including for direct CLI access to
// bundles managed by another daemon. Keep the snapshot lock for older clients.
func acquireSnapshotLock(dir string) (func(), error) {
	owner, err := filelock.Acquire(filepath.Join(dir, ".sinapis-owner.lock"))
	if err != nil {
		return nil, err
	}
	snapshot, err := filelock.Acquire(filepath.Join(dir, ".snapshot.lock"))
	if err != nil {
		owner.Close()
		return nil, err
	}
	return func() { snapshot.Close(); owner.Close() }, nil
}

func copyOptionalFile(ctx context.Context, src, dst string) (bool, error) {
	info, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s 不是普通文件", src)
	}
	_, _, err = copyFileHashed(ctx, src, dst)
	return err == nil, err
}

func atomicCopyReplace(ctx context.Context, src, dst string) error {
	tmp := dst + ".sinapis-snap-" + rand.Text()
	defer os.Remove(tmp)
	if _, _, err := copyFileHashed(ctx, src, tmp); err != nil {
		return err
	}
	return replaceFile(tmp, dst)
}

func copyFileHashed(ctx context.Context, src, dst string) (int64, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	buf := make([]byte, 256<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			out.Close()
			return 0, "", err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return 0, "", werr
			}
			_, _ = hasher.Write(buf[:n])
			total += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			out.Close()
			return 0, "", rerr
		}
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return 0, "", err
	}
	if err := out.Close(); err != nil {
		return 0, "", err
	}
	return total, hex.EncodeToString(hasher.Sum(nil)), nil
}

func hashFile(ctx context.Context, path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	hasher := sha256.New()
	buf := make([]byte, 256<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = hasher.Write(buf[:n])
			total += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return 0, "", rerr
		}
	}
	return total, hex.EncodeToString(hasher.Sum(nil)), nil
}

// ColdSnapshot runs an operation on an offline bundle. Mutations acquire disk ownership.
func ColdSnapshot(ctx context.Context, dir, op, name string, opts SnapshotOptions) (any, error) {
	switch op {
	case "snapshot.list":
		return ListSnapshots(dir)
	case "snapshot.create":
		return CreateSnapshot(ctx, dir, name, opts)
	case "snapshot.restore":
		return RestoreSnapshot(ctx, dir, name)
	case "snapshot.delete":
		if err := DeleteSnapshot(dir, name); err != nil {
			return nil, err
		}
		return map[string]string{"directory": dir, "deleted": name}, nil
	default:
		return nil, fmt.Errorf("未知快照操作 %q", op)
	}
}
