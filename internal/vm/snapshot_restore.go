package vm

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const pendingRestore = ".sinapis-restore-pending"

func checkPendingRestore(dir string) error {
	_, err := os.Lstat(filepath.Join(dir, pendingRestore))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("冷快照恢复中断，请先重新恢复同一份快照")
}

func restoreColdFiles(ctx context.Context, dir string, rec SnapshotRecord, meta []byte) error {
	efi, err := snapshotUEFI(dir, false)
	if err != nil {
		return err
	}
	if efi != (rec.EFIVarsSHA256 != "") {
		return errors.New("冷快照与设备的 UEFI 变量存储不匹配")
	}
	var files []string
	if efi {
		if rec.HasNVRAM || rec.HasSEPStorage || rec.HasGfxRes || len(rec.EFIVarsSHA256) != sha256.Size*2 {
			return errors.New("UEFI 冷快照元数据无效")
		}
		if _, err := checkFlash(filepath.Join(rec.Directory, ARM64EFIVars), os.O_RDONLY); err != nil {
			return err
		}
		files = append(files, ARM64EFIVars)
	}
	if rec.HasNVRAM {
		files = append(files, "nvram.bin")
	}
	if rec.HasSEPStorage {
		files = append(files, "SEPStorage")
	}
	if rec.HasGfxRes {
		files = append(files, "gfx-res")
	}
	files = append(files, "Disk.qcow2")
	for _, name := range files {
		info, err := os.Lstat(filepath.Join(rec.Directory, name))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("冷快照文件缺失或无效：%s", name)
		}
		// A saved disk may back linked clones. Firmware is always private.
		if name != overlayName {
			if err := CheckPrivateDisk(filepath.Join(rec.Directory, name)); err != nil {
				return err
			}
		}
		if name == "Disk.qcow2" && info.Size() != rec.OverlayBytes {
			return fmt.Errorf("快照 %q 磁盘大小异常", rec.Name)
		}
		dst, err := os.Lstat(filepath.Join(dir, name))
		if !errors.Is(err, os.ErrNotExist) && (err != nil || !dst.Mode().IsRegular()) {
			return fmt.Errorf("无法替换设备文件：%s", name)
		}
	}

	pending := filepath.Join(dir, pendingRestore)
	identity := fmt.Appendf(nil, "%s\n%x", rec.Name, sha256.Sum256(meta))
	if err := plainDirectory(pending, false); err == nil {
		saved, err := regularRead(filepath.Join(pending, "source"), 256)
		if err != nil || !bytes.Equal(saved, identity) {
			return errors.New("请使用上次中断的原始快照重试恢复")
		}
		files, err = verifyInterruptedRestore(ctx, dir, pending, rec, files)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if err := stageColdFiles(ctx, dir, rec, files, identity); err != nil {
		return err
	}
	if err := publishColdFiles(dir, pending, files); err != nil {
		return err
	}
	if !efi {
		// Drop any derived live-snapshot companion qcow2 images so the next
		// start regenerates them from the restored raw nvram.bin / SEPStorage.
		if err := RemoveIOSLiveStorage(dir); err != nil {
			return err
		}
	}
	// Keep the restore guard until stale companions and the interrupted run
	// have both been retired. A retry can verify the already published files.
	if err := FinishNativeRun(dir); err != nil {
		return err
	}
	return retireColdRestore(dir, pending)
}

func stageColdFiles(ctx context.Context, dir string, rec SnapshotRecord, files []string, identity []byte) error {
	stage, err := os.MkdirTemp(dir, ".sinapis-restore-stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	buf := new(snapshotBuffer)
	for _, name := range files {
		n, digest, err := buf.copyFileHashed(ctx, filepath.Join(rec.Directory, name), filepath.Join(stage, name))
		if err != nil {
			return fmt.Errorf("准备快照文件 %s 失败：%w", name, err)
		}
		if want := rec.bootDigest(name); want != "" && digest != want {
			return fmt.Errorf("快照启动文件 %s 校验失败", name)
		}
		if name == ARM64EFIVars {
			st, err := checkFlash(filepath.Join(stage, name), os.O_RDONLY)
			if err != nil || n != st.Size() || !strings.EqualFold(digest, rec.EFIVarsSHA256) {
				return errors.New("UEFI VARS 快照校验失败，已中止恢复")
			}
		}
		if name == "Disk.qcow2" && (n != rec.OverlayBytes || !strings.EqualFold(digest, rec.OverlaySHA256)) {
			return fmt.Errorf("快照 %q 磁盘校验失败，已中止恢复", rec.Name)
		}
	}
	if err := atomicWrite(filepath.Join(stage, "source"), identity); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Publish the complete set before the first replacement. Once visible,
	// finish the short rename sequence even if the caller cancels.
	if err := replaceFile(stage, filepath.Join(dir, pendingRestore)); err != nil {
		return err
	}
	return syncDirectory(dir)
}

// A missing staged file can mean the prior process already renamed it.
// Verify the bytes at their actual location before continuing the switch.
func verifyInterruptedRestore(ctx context.Context, dir, pending string, rec SnapshotRecord, files []string) ([]string, error) {
	var remaining []string
	buf := new(snapshotBuffer)
	for _, name := range files {
		path := filepath.Join(pending, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			path = filepath.Join(dir, name)
			info, err = os.Lstat(path)
		} else {
			remaining = append(remaining, name)
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("恢复中断后文件缺失或无效：%s", name)
		}
		if err := CheckPrivateDisk(path); err != nil {
			return nil, err
		}
		want := rec.OverlaySHA256
		if name == ARM64EFIVars {
			if _, err := checkFlash(path, os.O_RDONLY); err != nil {
				return nil, err
			}
			want = rec.EFIVarsSHA256
		} else if d := rec.bootDigest(name); d != "" {
			want = d
		} else if name != "Disk.qcow2" {
			_, digest, err := buf.hashFile(ctx, filepath.Join(rec.Directory, name))
			if err != nil {
				return nil, err
			}
			want = digest
		}
		_, got, err := buf.hashFile(ctx, path)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(got, want) {
			return nil, fmt.Errorf("恢复中断后文件校验失败：%s", name)
		}
	}
	return remaining, ctx.Err()
}

func publishColdFiles(dir, pending string, files []string) error {
	for _, name := range files {
		src := filepath.Join(pending, name)
		if err := replaceFile(src, filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("恢复 %s 失败，请重试同一快照：%w", name, err)
		}
	}
	return syncDirectory(dir)
}

func retireColdRestore(dir, pending string) error {
	if err := syncDirectory(dir); err != nil {
		return err
	}
	// Retire the marker with one rename, never leaving an empty pending
	// directory that a retry could not identify.
	retired := filepath.Join(dir, ".sinapis-restored-"+rand.Text())
	if err := replaceFile(pending, retired); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(retired, "source")); err != nil {
		return err
	}
	if err := os.Remove(retired); err != nil {
		return err
	}
	return syncDirectory(dir)
}
