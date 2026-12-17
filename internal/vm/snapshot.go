package vm

import (
	"bytes"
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
	"github.com/Kuddev/sinapis/internal/sparse"
)

// SnapshotRecord describes a bundle baseline or a QEMU internal snapshot.
type SnapshotRecord struct {
	Profile       GuestProfileID `json:"guest_profile,omitempty"`
	WarmSlot      int            `json:"warm_slot,omitempty"`
	NVRAMSHA256   string         `json:"nvram_sha256,omitempty"`
	SEPSHA256     string         `json:"sep_sha256,omitempty"`
	GfxSHA256     string         `json:"gfx_sha256,omitempty"`
	CloneTaskID   string         `json:"clone_task_id,omitempty"`
	Live          bool           `json:"live,omitempty"`
	VMStateBytes  int64          `json:"vm_state_bytes,omitempty"`
	Name          string         `json:"name"`
	CreatedAt     time.Time      `json:"created_at"`
	BaseDiskBytes int64          `json:"base_disk_bytes"`
	OverlayBytes  int64          `json:"overlay_bytes"`
	OverlaySHA256 string         `json:"overlay_sha256"`
	BootSHA256    string         `json:"boot_manifest_sha256,omitempty"`
	EFIVarsSHA256 string         `json:"efi_vars_sha256,omitempty"`
	HasNVRAM      bool           `json:"has_nvram"`
	HasSEPStorage bool           `json:"has_sep_storage"`
	HasGfxRes     bool           `json:"has_gfx_res"`
	Directory     string         `json:"-"`
}

type SnapshotOptions struct {
	Profile    GuestProfileID
	TargetCID  uint32 // Optional new agent identity for a clone or packed template.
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
// Disk.qcow2 overlay together with its private firmware state.
// If Disk.qcow2 does not yet exist, it initializes a thin qcow2 overlay backed
// by Disk.img via qemu-img so Disk.img stays read-only and shared.
func CreateSnapshot(ctx context.Context, vmDir, name string, opts SnapshotOptions) (SnapshotRecord, error) {
	return createSnapshot(ctx, vmDir, name, opts, "", nil)
}

func createSnapshot(ctx context.Context, vmDir, name string, opts SnapshotOptions, taskID string, buf *snapshotBuffer) (SnapshotRecord, error) {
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

	if err := requireCleanExit(absDir); err != nil {
		return rec, err
	}
	base, err := FindDiskBase(absDir)
	if err != nil {
		return rec, err
	}

	efi, err := snapshotUEFI(absDir, true)
	if err != nil {
		return rec, err
	}
	profile := snapshotProfile(efi)
	if opts.Profile != "" && opts.Profile != profile {
		return rec, errors.New("客体类型与快照固件布局不符")
	}
	snapRoot := filepath.Join(absDir, snapshotsDirName)
	if err := plainDirectory(snapRoot, true); err != nil {
		return rec, err
	}
	targetDir := filepath.Join(snapRoot, name)
	if _, err := os.Stat(targetDir); err == nil {
		return rec, fmt.Errorf("快照 %q 已存在", name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return rec, err
	}

	overlayPath := filepath.Join(absDir, "Disk.qcow2")
	if info, err := os.Lstat(overlayPath); errors.Is(err, os.ErrNotExist) {
		if base.Format != "raw" || CheckRawLayout(absDir) != nil {
			return rec, errors.New("克隆设备缺少写层，请从已保存快照恢复")
		}
		qemuImg, err := FindQEMUImg(opts.RuntimeDir, opts.QEMUImg, runtime.GOOS)
		if err != nil {
			return rec, err
		}
		// Use relative backing path "Disk.img" with cmd.Dir = absDir so the VM
		// bundle remains movable on both Windows and Linux.
		cmd := exec.CommandContext(ctx, qemuImg, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
		hideProcessWindow(cmd)
		cmd.Dir = absDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			return rec, fmt.Errorf("初始化 Disk.qcow2 叠层失败：%w (%s)", err, strings.TrimSpace(string(out)))
		}
	} else if err != nil {
		return rec, err
	} else if !info.Mode().IsRegular() {
		return rec, errors.New("磁盘写层不是普通文件")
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

	if err := CheckPrivateDisk(overlayPath); err != nil {
		return rec, err
	}
	if buf == nil {
		buf = new(snapshotBuffer)
	}
	overlayBytes, overlayHash, err := buf.copyFileHashed(ctx, overlayPath, filepath.Join(tmpDir, "Disk.qcow2"))
	if err != nil {
		return rec, fmt.Errorf("复制 Disk.qcow2 快照失败：%w", err)
	}
	boot := make(map[string]string)
	var varsHash, bootHash string
	if efi {
		_, bootHash, err = readBootAttachments(absDir, base)
		if err != nil {
			return rec, err
		}
		n, digest, err := buf.copyFileHashed(ctx, filepath.Join(absDir, ARM64EFIVars), filepath.Join(tmpDir, ARM64EFIVars))
		if err != nil {
			return rec, err
		}
		if st, e := checkFlash(filepath.Join(tmpDir, ARM64EFIVars), os.O_RDONLY); e != nil || n != st.Size() {
			return rec, errors.New("UEFI VARS 大小在快照期间发生变化")
		}
		varsHash = digest
	} else {
		for _, file := range []string{"nvram.bin", "SEPStorage", "gfx-res"} {
			path := filepath.Join(absDir, file)
			if err := regularCloneFile(path); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return rec, err
			}
			if err := CheckPrivateDisk(path); err != nil {
				return rec, err
			}
			_, digest, err := buf.copyFileHashed(ctx, path, filepath.Join(tmpDir, file))
			if err != nil {
				return rec, err
			}
			boot[file] = digest
		}
	}

	rec = SnapshotRecord{
		CloneTaskID:   taskID,
		Profile:       profile,
		NVRAMSHA256:   boot["nvram.bin"],
		SEPSHA256:     boot["SEPStorage"],
		GfxSHA256:     boot["gfx-res"],
		Name:          name,
		CreatedAt:     time.Now().UTC(),
		BaseDiskBytes: base.VirtualBytes,
		OverlayBytes:  overlayBytes,
		OverlaySHA256: overlayHash,
		EFIVarsSHA256: varsHash, BootSHA256: bootHash,
		HasNVRAM:      boot["nvram.bin"] != "",
		HasSEPStorage: boot["SEPStorage"] != "",
		HasGfxRes:     boot["gfx-res"] != "",
		Directory:     targetDir,
	}
	metaBytes, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return rec, err
	}
	if err := atomicWrite(filepath.Join(tmpDir, snapshotMetaFile), metaBytes); err != nil {
		return rec, err
	}
	if err := ctx.Err(); err != nil {
		return rec, err
	}
	if err := os.Rename(tmpDir, targetDir); err != nil {
		return rec, err
	}
	cleanup = false
	return rec, syncDirectory(snapRoot)
}

// ListSnapshots returns all valid named snapshots in vmDir sorted newest-first.
func ListSnapshots(vmDir string) ([]SnapshotRecord, error) {
	absDir, err := filepath.Abs(vmDir)
	if err != nil {
		return nil, err
	}
	snapRoot := filepath.Join(absDir, snapshotsDirName)
	if err := plainDirectory(snapRoot, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SnapshotRecord{}, nil
		}
		return nil, err
	}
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
		raw, err := regularRead(metaPath, 1<<20)
		if err != nil {
			continue
		}
		var rec SnapshotRecord
		if err := json.Unmarshal(raw, &rec); err != nil || !rec.validCold(entry.Name()) {
			continue
		}
		rec.Profile = snapshotProfile(rec.EFIVarsSHA256 != "")
		rec.Directory = filepath.Join(snapRoot, entry.Name())
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// RestoreSnapshot stages the entire cold snapshot under the VM owner lock.
// An interrupted switch must finish before the VM can boot again.
func RestoreSnapshot(ctx context.Context, vmDir, name string) (SnapshotRecord, error) {
	return restoreSnapshot(ctx, vmDir, name, "")
}

func restoreSnapshot(ctx context.Context, vmDir, name string, expected GuestProfileID) (SnapshotRecord, error) {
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

	root := filepath.Join(absDir, snapshotsDirName)
	snapDir := filepath.Join(root, name)
	for _, dir := range []string{root, snapDir} {
		if err := plainDirectory(dir, false); err != nil {
			return rec, err
		}
	}
	metaBytes, err := regularRead(filepath.Join(snapDir, snapshotMetaFile), 1<<20)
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
	if !rec.validCold(name) || expected != "" && expected != snapshotProfile(rec.EFIVarsSHA256 != "") {
		return rec, errors.New("冷快照名称或磁盘校验信息无效")
	}
	base, err := findDiskBase(absDir)
	if err != nil {
		return rec, err
	}
	if base.VirtualBytes <= 0 || base.VirtualBytes != rec.BaseDiskBytes {
		return rec, errors.New("快照原始基线磁盘大小不符")
	}
	if rec.BootSHA256 != "" {
		if _, hash, err := readBootAttachments(absDir, base); err != nil || hash != rec.BootSHA256 {
			return rec, errors.New("冷快照引导清单不匹配")
		}
	}
	err = restoreColdFiles(ctx, absDir, rec, metaBytes)
	rec.Profile = snapshotProfile(rec.EFIVarsSHA256 != "")
	return rec, err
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

	if err := checkPendingRestore(absDir); err != nil {
		return err
	}
	snapDir := filepath.Join(absDir, snapshotsDirName, name)
	if _, err := os.Stat(snapDir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("找不到名为 %q 的快照", name)
	} else if err != nil {
		return err
	}
	if err := plainDirectory(filepath.Dir(snapDir), false); err != nil {
		return err
	}
	return removeDiskTree(snapDir, overlayName)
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

// Direct CLI operations have no registered VM ID. Detect the firmware
// layout under the same owner lock as the daemon and reject orphan VARS.
func snapshotUEFI(dir string, requireVars bool) (bool, error) {
	_, codeErr := os.Lstat(filepath.Join(dir, ARM64EFIFirmware))
	_, varsErr := os.Lstat(filepath.Join(dir, ARM64EFIVars))
	if errors.Is(codeErr, os.ErrNotExist) && errors.Is(varsErr, os.ErrNotExist) {
		return false, nil
	}
	if requireVars && varsErr != nil {
		return false, varsErr
	}
	for _, name := range []string{"nvram.bin", "SEPStorage", "gfx-res"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("UEFI 设备引导文件冲突 %s", name)
		}
	}
	return true, ValidateARM64UEFI(dir)
}

func snapshotProfile(efi bool) GuestProfileID {
	if efi {
		return MacOSARM64
	}
	return IOSARM64
}

func (r SnapshotRecord) validCold(name string) bool {
	if ValidateSnapshotName(name) != nil || r.Name != name || r.Live || r.VMStateBytes != 0 || r.WarmSlot != 0 || r.OverlayBytes <= 0 || len(r.OverlaySHA256) != sha256.Size*2 {
		return false
	}
	if _, err := hex.DecodeString(r.OverlaySHA256); err != nil {
		return false
	}
	efi := r.EFIVarsSHA256 != ""
	if r.BootSHA256 != "" {
		if _, err := hex.DecodeString(r.BootSHA256); err != nil || !efi || len(r.BootSHA256) != 64 {
			return false
		}
	}
	if _, err := hex.DecodeString(r.EFIVarsSHA256); err != nil {
		return false
	}
	if efi && (r.HasNVRAM || r.HasSEPStorage || r.HasGfxRes || len(r.EFIVarsSHA256) != sha256.Size*2) {
		return false
	}
	// Earlier records did not carry a profile or per-file digests.
	if r.Profile == "" && r.NVRAMSHA256 == "" && r.SEPSHA256 == "" && r.GfxSHA256 == "" {
		return true
	}
	if r.Profile != snapshotProfile(efi) {
		return false
	}
	for file, present := range map[string]bool{"nvram.bin": r.HasNVRAM, "gfx-res": r.HasGfxRes, "SEPStorage": r.HasSEPStorage} {
		digest := r.bootDigest(file)
		if present != (digest != "") || present && len(digest) != sha256.Size*2 {
			return false
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return false
		}
	}
	return true
}

// Keep snapshot records comparable across repeated QMP inventory reads.
func (r SnapshotRecord) bootDigest(file string) string {
	switch file {
	case ARM64EFIVars:
		return strings.ToLower(r.EFIVarsSHA256)
	case "nvram.bin":
		return r.NVRAMSHA256
	case "SEPStorage":
		return r.SEPSHA256
	case "gfx-res":
		return r.GfxSHA256
	}
	return ""
}

// Each operation owns one scratch buffer across the disk and boot files.
type snapshotBuffer [256 << 10]byte

var zeroChunk snapshotBuffer

func (buf *snapshotBuffer) copyFileHashed(ctx context.Context, src, dst string) (int64, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	var total, writtenEnd int64
	var triedSparse, canSkip bool
	for {
		if err := ctx.Err(); err != nil {
			out.Close()
			return 0, "", err
		}
		n, rerr := in.Read(buf[:])
		if n > 0 {
			zero := bytes.Equal(buf[:n], zeroChunk[:n])
			if zero && !triedSparse {
				triedSparse = true
				canSkip = sparse.Enable(out) == nil
			}
			if !zero || !canSkip {
				// A blocking Windows WriteAt saves and restores the file
				// pointer. Only seek when the preceding run was sparse.
				if writtenEnd != total {
					if _, err := out.Seek(total, io.SeekStart); err != nil {
						out.Close()
						return 0, "", err
					}
				}
				if _, werr := out.Write(buf[:n]); werr != nil {
					out.Close()
					return 0, "", werr
				}
				writtenEnd = total + int64(n)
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
	// A trailing hole must still contribute to the logical file length.
	if writtenEnd < total {
		if err := out.Truncate(total); err != nil {
			out.Close()
			return 0, "", err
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
	return new(snapshotBuffer).hashFile(ctx, path)
}

func (buf *snapshotBuffer) hashFile(ctx context.Context, path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	hasher := sha256.New()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		n, rerr := f.Read(buf[:])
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
		records, err := ListSnapshots(dir)
		if err != nil || opts.Profile == "" {
			return records, err
		}
		out := records[:0]
		for _, rec := range records {
			if rec.Profile == opts.Profile {
				out = append(out, rec)
			}
		}
		return out, nil
	case "snapshot.create":
		return CreateSnapshot(ctx, dir, name, opts)
	case "snapshot.restore":
		return restoreSnapshot(ctx, dir, name, opts.Profile)
	case "snapshot.delete":
		if err := DeleteSnapshot(dir, name); err != nil {
			return nil, err
		}
		return map[string]string{"deleted": name}, nil
	default:
		return nil, fmt.Errorf("未知快照操作 %q", op)
	}
}
