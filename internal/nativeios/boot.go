package nativeios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// BootController is supplied by the owning daemon, retaining the same manager
// for provisioning and ordinary UI/CLI lifecycle operations.
type BootController interface {
	List(context.Context) ([]vm.Record, error)
	Create(context.Context, vm.Spec) (vm.Spec, error)
	Action(context.Context, string, string) (vm.Record, error)
	WaitReady(context.Context, string) (vm.Record, error)
}

type bootReceipt struct {
	TaskID        string
	VMID          string
	ECID          uint64
	GuestReady    bool
	MigrationDone bool
	AutoLockNever bool
	Unlocked      bool
}

func (d Driver) boot(ctx context.Context, r provision.Record, work string, inputs Inputs, progress func(string, int64, int64)) error {
	if d.Controller == nil {
		return waiting("正常启动需要当前 daemon 的原生 VM 管理器")
	}
	var installed installReceipt
	if err := readJSON(filepath.Join(work, "install.json"), &installed); err != nil {
		return err
	}
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		return err
	}
	if installed.TaskID != r.Task.ID || installed.ECID != bundle.ECID || !installed.GuestFilesVerified || !installed.BootPrepared {
		return errors.New("normal boot requires verified guest installation and completed disk preparation")
	}
	records, err := d.Controller.List(ctx)
	if err != nil {
		return err
	}
	directory, err := filepath.EvalSymlinks(bundle.Directory)
	if err != nil {
		return err
	}
	runtimeDirectory, err := filepath.EvalSymlinks(inputs.Runtime)
	if err != nil {
		return err
	}
	var selected vm.Record
	for _, record := range records {
		if record.Directory == directory {
			if record.Engine != uiapi.NativeIOSEngine || record.CID != bundle.CID || record.Runtime != runtimeDirectory {
				return errors.New("existing VM registration differs from this prepared bundle")
			}
			selected = record
			break
		}
	}
	if selected.ID == "" {
		spec, err := d.Controller.Create(ctx, vm.Spec{Name: r.Request.Name, Engine: uiapi.NativeIOSEngine, System: "ios", Model: inputs.Model, Version: inputs.Version, Directory: directory, Runtime: runtimeDirectory, CID: bundle.CID, CPUs: bundle.CPUs, MemoryGiB: bundle.MemoryGiB, DiskGiB: bundle.DiskGiB, DisplayHz: bundle.DisplayHz})
		if err != nil {
			return err
		}
		selected = vm.Record{Spec: spec, State: "stopped"}
	}
	if selected.State == "stopped" || selected.State == "failed" {
		selected, err = d.Controller.Action(ctx, "start", selected.ID)
		if err != nil {
			return err
		}
	}
	if selected.State != "starting" && selected.State != "running" {
		return fmt.Errorf("VM cannot complete first boot in state %s", selected.State)
	}
	progress("正常启动已开始，等待 vphoned 明确确认就绪；VM "+selected.ID, 0, 0)
	bounded, stop := context.WithTimeout(ctx, 45*time.Minute)
	defer stop()
	ready, err := d.Controller.WaitReady(bounded, selected.ID)
	if err != nil {
		return err
	}
	if !ready.GuestReady || ready.State != "running" {
		return errors.New("daemon did not confirm guest readiness")
	}
	return writeJSON(filepath.Join(work, "boot.json"), bootReceipt{TaskID: r.Task.ID, VMID: ready.ID, ECID: bundle.ECID, GuestReady: true})
}

func (d Driver) setup(ctx context.Context, r provision.Record, work string, inputs Inputs, progress func(string, int64, int64)) error {
	if d.Controller == nil {
		return waiting("完成设置需要当前 daemon 的原生 VM 管理器")
	}
	// A daemon restart can stop a VM after the saved boot step completed.
	// Reconcile that VM through the same idempotent lifecycle before setup.
	if err := d.boot(ctx, r, work, inputs, progress); err != nil {
		return err
	}
	var boot bootReceipt
	if err := readJSON(filepath.Join(work, "boot.json"), &boot); err != nil {
		return err
	}
	if boot.TaskID != r.Task.ID || !boot.GuestReady {
		return errors.New("first boot has no verified guest response")
	}
	ctx, stop := context.WithTimeout(ctx, 45*time.Minute)
	defer stop()
	record, err := d.Controller.WaitReady(ctx, boot.VMID)
	if err != nil {
		return err
	}
	client, err := guest.New(record.Endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	progress("客体代理已就绪，等待 iOS 数据迁移", 0, 0)
	setupDone := false
	for {
		response, err := client.RPC(ctx, "setup.status", map[string]any{})
		if err == nil {
			var status struct {
				Done      bool `json:"data_migration_done"`
				SetupDone bool `json:"setup_done"`
			}
			if err = json.Unmarshal(response, &status); err != nil {
				return err
			}
			if status.Done {
				setupDone = status.SetupDone
				break
			}
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	boot.MigrationDone = true
	if err := writeJSON(filepath.Join(work, "boot.json"), boot); err != nil {
		return err
	}
	if !setupDone {
		response, err := client.RPC(ctx, "setup.skip", map[string]bool{"force": true})
		if err != nil {
			return err
		}
		var status struct {
			Done bool `json:"setup_done"`
		}
		if err := json.Unmarshal(response, &status); err != nil {
			return err
		}
		if !status.Done {
			return errors.New("guest did not confirm Setup Assistant completion")
		}
	}
	if err := keepScreenAwake(ctx, client); err != nil {
		return fmt.Errorf("configure guest Auto-Lock: %w", err)
	}
	boot.AutoLockNever = true
	unlockCtx, stopUnlock := context.WithTimeout(ctx, 5*time.Minute)
	defer stopUnlock()
	for {
		response, err := client.RPC(unlockCtx, "screen.unlock", map[string]any{})
		var unlock struct {
			Locked *bool `json:"locked"`
		}
		if err == nil && json.Unmarshal(response, &unlock) == nil && unlock.Locked != nil && !*unlock.Locked {
			break
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-unlockCtx.Done():
			timer.Stop()
			return fmt.Errorf("guest did not confirm screen unlock: %w", unlockCtx.Err())
		case <-timer.C:
		}
	}
	boot.Unlocked = true
	if err := writeJSON(filepath.Join(work, "boot.json"), boot); err != nil {
		return err
	}
	progress("iOS 数据迁移完成，客体已确认解锁；VM "+boot.VMID, 0, 0)
	return nil
}

// The pinned guest's display.auto_lock.set can acknowledge a requested value
// while profiled keeps the old effective setting. Use the same managed setter
// as Settings and vphone-linux's auto-lock-never.py, then verify the readback.
func keepScreenAwake(ctx context.Context, client *guest.Client) error {
	read := func() (bool, error) {
		response, err := client.RPC(ctx, "display.auto_lock", map[string]any{})
		if err != nil {
			return false, err
		}
		var status struct {
			Seconds *int64 `json:"auto_lock_seconds"`
			Minimum *int64 `json:"lock_screen_minimum_seconds"`
			Never   bool   `json:"never"`
		}
		if err := json.Unmarshal(response, &status); err != nil {
			return false, err
		}
		return status.Never && status.Seconds != nil && *status.Seconds == 2147483647 &&
			status.Minimum != nil && *status.Minimum == 2147483647, nil
	}
	if never, err := read(); err != nil || never {
		return err
	}
	const script = `ObjC.use("NSBundle").bundleWithPath_("/System/Library/PrivateFrameworks/ManagedConfiguration.framework").load();
var c = ObjC.use("MCProfileConnection").sharedConnection();
c.setValue_forSetting_(ObjC.use("NSNumber").numberWithInt_(2147483647), "maxInactivity");
sleep(2);`
	response, err := client.RPC(ctx, "script.eval", map[string]any{"source": script, "timeout_ms": 25000})
	if err != nil {
		return err
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return err
	}
	if !result.OK {
		return errors.New("guest managed Auto-Lock script failed")
	}
	never, err := read()
	if err != nil {
		return err
	}
	if !never {
		return errors.New("guest did not confirm effective Auto-Lock Never")
	}
	return nil
}
