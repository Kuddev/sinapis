package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

// ErrLiveSnapshotUnsupported is returned when the running QEMU engine reports
// an unmigratable device or lacks live VM state snapshot support; callers can
// fall back to cold qcow2 baseline snapshots (`sinapis vm snapshot`).
var ErrLiveSnapshotUnsupported = errors.New("当前 QEMU 引擎不支持运行中热快照，请停机后使用冷基线快照（sinapis vm snapshot）")

func runHMCSnapshot(ctx context.Context, endpoint, op, name string) error {
	if err := vm.ValidateSnapshotName(name); err != nil {
		return err
	}
	snapCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	m, err := openMonitor(snapCtx, endpoint)
	if err != nil {
		return monitorError(snapCtx, err)
	}
	defer m.close()
	// Extend socket deadline for VM RAM serialization/deserialization.
	if d, ok := snapCtx.Deadline(); ok {
		_ = m.conn.SetDeadline(d)
	}
	return m.hmpSnapshot(snapCtx, op, name)
}

func (m *monitor) hmpSnapshot(ctx context.Context, op, name string) error {
	raw, err := m.callWithArgs("human-monitor-command", map[string]any{
		"command-line": fmt.Sprintf("%s %s", op, name),
	})
	if err != nil {
		return classifySnapshotError(monitorError(ctx, err), "")
	}
	var output string
	if err := json.Unmarshal(raw, &output); err != nil {
		return fmt.Errorf("解析 QMP %s 输出失败：%w", op, err)
	}
	trimmed := strings.TrimSpace(output)
	if trimmed != "" && !isHMCWarningOnly(trimmed) {
		return classifySnapshotError(errors.New(trimmed), trimmed)
	}
	return nil
}

func isHMCWarningOnly(output string) bool {
	lines := strings.Split(output, "\n")
	sawWarning := false
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(l), "warning:") {
			return false
		}
		sawWarning = true
	}
	return sawWarning
}

func classifySnapshotError(err error, output string) error {
	combined := strings.ToLower(err.Error() + " " + output)
	for _, needle := range []string{
		"non-migratable", "unmigratable", "migration blocker", "migration is disabled",
		"migration state blocked by",
		"no block device can accept snapshots", "no block device supports snapshots",
		"does not support snapshots", "doesn't support snapshots", "no writable",
	} {
		if strings.Contains(combined, needle) {
			return fmt.Errorf("%w：%s", ErrLiveSnapshotUnsupported, strings.TrimSpace(err.Error()))
		}
	}
	return err
}

// SaveLiveSnapshot captures a running VM's memory + device state into the
// active qcow2 overlay under name via QMP human-monitor-command savevm.
func SaveLiveSnapshot(ctx context.Context, endpoint, name string) error {
	return runHMCSnapshot(ctx, endpoint, "savevm", name)
}

// LoadLiveSnapshot restores a running VM's memory + device state from a
// previously saved live snapshot via QMP human-monitor-command loadvm.
func LoadLiveSnapshot(ctx context.Context, endpoint, name string) error {
	return runHMCSnapshot(ctx, endpoint, "loadvm", name)
}

// DeleteLiveSnapshot removes a named live snapshot from the active qcow2 overlay.
func DeleteLiveSnapshot(ctx context.Context, endpoint, name string) error {
	return runHMCSnapshot(ctx, endpoint, "delvm", name)
}

// blockSnapshots reads snapshots from the active writable image of each drive.
// A full snapshot has VM state on one drive and disk-only entries on the others.
func (m *monitor) blockSnapshots(ctx context.Context) ([]vm.SnapshotRecord, error) {
	data, err := m.call("query-block")
	if err != nil {
		return nil, monitorError(ctx, err)
	}
	var drives []struct {
		Inserted struct {
			ReadOnly bool `json:"ro"`
			Image    struct {
				Snapshots []struct {
					Name       string
					StateBytes int64 `json:"vm-state-size"`
					Seconds    int64 `json:"date-sec"`
					Nanos      int64 `json:"date-nsec"`
				}
			}
		}
	}
	if err := json.Unmarshal(data, &drives); err != nil {
		return nil, err
	}
	records := make([]vm.SnapshotRecord, 0)
	for _, drive := range drives {
		if drive.Inserted.ReadOnly {
			continue
		}
		for _, s := range drive.Inserted.Image.Snapshots {
			records = append(records, vm.SnapshotRecord{Name: s.Name, Live: true, CreatedAt: time.Unix(s.Seconds, s.Nanos).UTC(), VMStateBytes: s.StateBytes})
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].CreatedAt.After(records[j].CreatedAt) })
	return records, nil
}

// LiveSnapshot uses QEMU's inventory so a retry cannot overwrite an existing
// tag, and an absent tag is rejected before loadvm can stop the guest.
func LiveSnapshot(ctx context.Context, endpoint, op, name string) (any, error) {
	if op != "snapshot.list" {
		if err := vm.ValidateSnapshotName(name); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	m, err := openMonitor(ctx, endpoint)
	if err != nil {
		return nil, monitorError(ctx, err)
	}
	defer m.close()
	deadline, _ := ctx.Deadline()
	if err := m.conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	records, err := m.blockSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	if op == "snapshot.list" {
		return slices.DeleteFunc(records, func(s vm.SnapshotRecord) bool { return s.VMStateBytes == 0 }), nil
	}
	var found *vm.SnapshotRecord
	for i := range records {
		s := &records[i]
		if s.Name != name {
			continue
		}
		if op == "snapshot.create" {
			return nil, fmt.Errorf("快照 %q 已存在", name)
		}
		if s.VMStateBytes > 0 {
			found = s
			break
		}
	}
	switch op {
	case "snapshot.create":
		if err := m.hmpSnapshot(ctx, "savevm", name); err != nil {
			return nil, err
		}
		records, err = m.blockSnapshots(ctx)
		if err != nil {
			return nil, fmt.Errorf("QEMU 已保存快照，读取记录失败：%w", err)
		}
		for _, s := range records {
			if s.Name == name && s.VMStateBytes > 0 {
				return s, nil
			}
		}
		return nil, errors.New("QEMU 未返回含运行状态的快照记录")
	case "snapshot.restore", "snapshot.delete":
		if found == nil {
			return nil, fmt.Errorf("找不到名为 %q 的热快照", name)
		}
		if op == "snapshot.restore" {
			return *found, m.hmpSnapshot(ctx, "loadvm", name)
		}
		return map[string]string{"deleted": name}, m.hmpSnapshot(ctx, "delvm", name)
	default:
		return nil, fmt.Errorf("未知快照操作 %q", op)
	}
}
