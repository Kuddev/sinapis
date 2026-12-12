package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func (m *Manager) ConfigureVM(ctx context.Context, request uiapi.Request) (vm.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return vm.Record{}, err
	}
	spec, err := m.library.Read(request.ID)
	if err != nil {
		return vm.Record{}, err
	}
	if spec.NativeGuestID() == "" {
		return vm.Record{}, errors.New("仅支持配置原生设备")
	}
	if request.Action == "vm.display-scale" && spec.NativeGuestID() != vm.IOSARM64 {
		return vm.Record{}, errors.New("显示倍率仅适用于原生 iOS 设备")
	}
	active := m.active[spec.ID]
	if active != nil && active.record.State != "stopped" && active.record.State != "failed" {
		return vm.Record{}, errors.New("请先关闭设备再更改硬件配置")
	}
	owner, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return vm.Record{}, err
	}
	defer owner.Close()
	if hz := request.DisplayHz; hz != 0 {
		if hz != 30 && hz != 60 && hz != 120 {
			return vm.Record{}, errors.New("刷新率仅支持 30、60 或 120 Hz")
		}
		spec.DisplayHz = hz
	}
	switch request.Action {
	case "vm.configure":
		resources := request.Resources
		if resources.DiskGiB != 0 && resources.DiskGiB != spec.DiskGiB {
			return vm.Record{}, errors.New("硬件配置不能调整现有磁盘容量")
		}
		if resources.CPUs != 0 {
			spec.CPUs = resources.CPUs
		}
		if resources.MemoryGiB != 0 {
			spec.MemoryGiB, spec.MemoryMB = resources.MemoryGiB, resources.MemoryGiB*1024
		}
	case "vm.display-scale":
		if request.DisplayScale < 1 || request.DisplayScale > 3 {
			return vm.Record{}, errors.New("显示倍率仅支持 1、2 或 3")
		}
	default:
		return vm.Record{}, errors.New("未知硬件操作")
	}
	if err := spec.Validate(); err != nil {
		return vm.Record{}, err
	}
	if request.Action == "vm.display-scale" {
		if _, err := iosbuild.ConfigureOwnedDisplayScale(spec.Directory, request.DisplayScale); err != nil {
			return vm.Record{}, err
		}
	}
	updated, err := m.library.Update(spec)
	if err != nil {
		if request.Action == "vm.display-scale" {
			return vm.Record{}, fmt.Errorf("倍率已应用，保存设备配置失败：%w", err)
		}
		return vm.Record{}, err
	}
	if active != nil {
		active.record.Spec = updated
		return active.record, nil
	}
	return vm.Record{Spec: updated, State: "stopped"}, nil
}
