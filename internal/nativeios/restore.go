package nativeios

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

type restoreReceipt struct {
	TaskID         string    `json:"task_id"`
	Directory      string    `json:"directory"`
	ECID           uint64    `json:"ecid"`
	FirmwareSHA256 string    `json:"firmware_sha256"`
	Completed      time.Time `json:"completed"`
}

func (d Driver) restore(ctx context.Context, r provision.Record, work string, p Inputs, progress func(string, int64, int64)) error {
	if err := verifyBuild(ctx, work); err != nil {
		return err
	}
	if p.RestoreHelper == "" {
		return waiting("固件补丁已生成；输入清单需要 restore_helper 指定原生恢复工具")
	}
	if err := d.createBundle(ctx, r, p); err != nil {
		return err
	}
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		return err
	}
	_, hash, err := digestFile(ctx, filepath.Join(work, "firmware", "completion.json"))
	if err != nil {
		return err
	}
	want := restoreReceipt{TaskID: r.Task.ID, Directory: bundle.Directory, ECID: bundle.ECID, FirmwareSHA256: hash}
	receiptPath := filepath.Join(work, "restore.json")
	var saved restoreReceipt
	if err := readJSON(receiptPath, &saved); err == nil {
		if err := matchRestoreReceipt(saved, want); err != nil {
			return err
		}
		progress("此设备的恢复工具已完成，沿用已保存的恢复结果", 0, 0)
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	options := iosbuild.RestoreOptions{Helper: p.RestoreHelper, RestoreDir: filepath.Join(work, "firmware", "iPhone_Restore"), CacheDir: filepath.Join(work, "restore-cache"), ECID: bundle.ECID}
	// Validate the helper and prepared manifest before any storage is reset.
	probe := options
	probe.VUSB, probe.USBMux = "127.0.0.1:1", "127.0.0.1:2"
	if _, err := iosbuild.RestoreCommand(ctx, probe); err != nil {
		return err
	}
	timeout := 2 * time.Hour
	if p.RestoreTimeoutSeconds > 0 {
		timeout = time.Duration(p.RestoreTimeoutSeconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	recovery := d.Recovery
	if recovery == nil {
		recovery = daemon.RunRecovery
	}
	restore := d.Restore
	if restore == nil {
		restore = iosbuild.RunRestore
	}
	spec := vm.Spec{Name: r.Request.Name, Engine: uiapi.NativeIOSEngine, System: "ios", Model: p.Model, Version: p.Version, Directory: bundle.Directory, Runtime: p.Runtime, CID: bundle.CID, CPUs: bundle.CPUs, MemoryGiB: bundle.MemoryGiB, DiskGiB: bundle.DiskGiB, DisplayHz: bundle.DisplayHz}
	logPath := filepath.Join(work, "recovery-engine.log")
	err = recovery(ctx, daemon.RecoveryOptions{Spec: spec, LogPath: logPath, Prepare: func(ctx context.Context) error {
		if err := d.createBundle(ctx, r, p); err != nil {
			return err
		}
		if _, err := os.Lstat(receiptPath); !errors.Is(err, os.ErrNotExist) {
			return errors.New("restore checkpoint appeared before storage preparation")
		}
		progress("初始化本任务的恢复磁盘；引擎日志："+logPath, 0, 0)
		return resetRestoreStorage(ctx, bundle)
	}}, func(ctx context.Context, endpoint string) error {
		transport, err := iosbuild.NewRestoreTransport(ctx, endpoint)
		if err != nil {
			return err
		}
		defer transport.Close()
		options.VUSB, options.USBMux = transport.VUSB, transport.USBMux
		progress("原生恢复引擎已启动，正在等待所选 ECID 的恢复设备", 0, 0)
		if d.Restore == nil {
			ready, stop := context.WithTimeout(ctx, 3*time.Minute)
			err := transport.WaitRecovery(ready, bundle.ECID)
			stop()
			if err != nil {
				return fmt.Errorf("wait for recovery device: %w", err)
			}
		}
		return restore(ctx, options, func(p iosbuild.RestoreProgress) {
			if p.Log != "" {
				progress(p.Log, 0, 0)
			} else {
				progress(fmt.Sprintf("恢复工具阶段 %d：%.1f%%", p.Step, p.Fraction*100), 0, 0)
			}
		})
	})
	if err != nil {
		return fmt.Errorf("native iOS restore (engine log %s): %w", logPath, err)
	}
	// RunRecovery returns only after QMP quit and engine exit have flushed disks.
	want.Completed = time.Now().UTC()
	if err := writeJSON(receiptPath, want); err != nil {
		return err
	}
	progress("系统恢复工具已完成并保存；下一步通过 SSH ramdisk 安装客体组件", 0, 0)
	return nil
}

func matchRestoreReceipt(saved, want restoreReceipt) error {
	if saved.TaskID != want.TaskID || saved.Directory != want.Directory || saved.ECID != want.ECID || saved.FirmwareSHA256 != want.FirmwareSHA256 || saved.Completed.IsZero() {
		return errors.New("restore checkpoint does not match this VM and firmware")
	}
	return nil
}

// completedRestore validates an existing bundle before any installation input
// is pinned. A missing bundle cannot cause installation to create new disks.
func (d Driver) completedRestore(ctx context.Context, r provision.Record, work string, p Inputs) (iosbuild.Bundle, error) {
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		return bundle, err
	}
	if err := d.createBundle(ctx, r, p); err != nil {
		return bundle, err
	}
	if err := verifyBuild(ctx, work); err != nil {
		return bundle, err
	}
	_, hash, err := digestFile(ctx, filepath.Join(work, "firmware", "completion.json"))
	if err != nil {
		return bundle, err
	}
	var saved restoreReceipt
	if err := readJSON(filepath.Join(work, "restore.json"), &saved); err != nil {
		return bundle, err
	}
	want := restoreReceipt{TaskID: r.Task.ID, Directory: bundle.Directory, ECID: bundle.ECID, FirmwareSHA256: hash}
	if err := matchRestoreReceipt(saved, want); err != nil {
		return bundle, err
	}
	return bundle, engine.CheckRawInstallStorage(bundle.Directory, int64(bundle.DiskGiB)<<30)
}

// The caller holds .sinapis-owner.lock and has verified task ownership. An
// interrupted erase restore must restart on blank storage; see the pinned
// upstream setup/create-vm.sh do_restore procedure.
func resetRestoreStorage(ctx context.Context, bundle iosbuild.Bundle) error {
	if _, err := os.Lstat(filepath.Join(bundle.Directory, "Disk.qcow2")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("restore refuses a bundle with an existing disk overlay")
	}
	files := []struct {
		name string
		size int64
	}{{"Disk.img", int64(bundle.DiskGiB) << 30}, {"nvram.bin", 33570816}, {"SEPStorage", 512 << 10}}
	// Validate every path before changing any of them.
	for _, file := range files {
		info, err := os.Lstat(filepath.Join(bundle.Directory, file.name))
		if err != nil || !info.Mode().IsRegular() || info.Size() != file.size {
			return fmt.Errorf("restore storage is missing or changed: %s", file.name)
		}
	}
	stage, err := os.MkdirTemp(bundle.Directory, ".restore-storage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, file := range files {
		if err := iosbuild.CreateSparseStorage(ctx, filepath.Join(stage, file.name), file.size); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := replace(filepath.Join(stage, file.name), filepath.Join(bundle.Directory, file.name)); err != nil {
			return err
		}
	}
	return nil
}
