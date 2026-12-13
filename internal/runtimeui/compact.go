package runtimeui

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Inventory checks metadata only. The daemon still takes the owner lock and
// verifies the complete chain for every estimate and conversion.
func compactCapability(record vm.Record) uiapi.Capability {
	if record.State != "stopped" && record.State != "failed" {
		return uiapi.Capability{Reason: "停止设备后可预估瘦身空间"}
	}
	if record.PrivateLayerBytes == nil || record.SharedBaseBytes == nil {
		return uiapi.Capability{Reason: "无法读取私有写层或共享基盘"}
	}
	base, err := vm.FindDiskBase(record.Directory)
	if err != nil || vm.CheckDiskOverlay(record.Directory, base) != nil {
		return uiapi.Capability{Reason: "需要独立的 Disk.qcow2 写层"}
	}
	if _, err := vm.FindQEMUImg(record.Runtime, "", runtime.GOOS); err != nil {
		return uiapi.Capability{Reason: err.Error()}
	}
	return uiapi.Capability{Available: true}
}

func (b *Backend) compactDisk(ctx context.Context, controller Controller, request uiapi.Request) (uiapi.Event, error) {
	snapshots, ok := controller.(snapshotController)
	if !ok {
		return uiapi.Event{}, ErrUnsupported
	}
	policy, err := vm.ParseCompactPolicy(request.Name)
	if err != nil {
		return uiapi.Event{}, err
	}
	raw, err := snapshots.Snapshot(ctx, request)
	if err != nil {
		return uiapi.Event{}, err
	}
	result, ok := raw.(vm.CompactResult)
	if !ok || !result.ValidFor(policy) {
		return uiapi.Event{}, errors.New("磁盘瘦身结果无效")
	}
	data, err := json.Marshal(result)
	if err != nil {
		return uiapi.Event{}, err
	}
	event := uiapi.Event{ResultJSON: data}
	switch {
	case policy.EstimateOnly:
		event.Stage = "磁盘瘦身预估完成"
	case !result.Replaced:
		event.Stage = "已跳过磁盘瘦身"
	default:
		event.Stage = "磁盘瘦身已完成"
		if b.ControllerFor == nil {
			var records []vm.Record
			records, err = controller.List(ctx)
			if err == nil {
				b.setRecords(records)
			}
		}
		if err == nil {
			var updated uiapi.Snapshot
			updated, err = b.Load(ctx)
			if err == nil {
				event.Snapshot = &updated
			}
		}
		if err != nil {
			event.Detail = "写层已替换，刷新资料库失败：" + err.Error()
		}
	}
	return event, nil
}
