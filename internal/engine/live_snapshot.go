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

// ErrSnapshotBusy indicates transient contention, not a failed capability probe.
var ErrSnapshotBusy = errors.New("设备正在处理另一项控制操作")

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
	return m.hmpSnapshot(snapCtx, op, name)
}

func (m *monitor) hmpSnapshot(ctx context.Context, op, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Only the mutation needs the longer budget for RAM and disk I/O.
	if deadline, ok := ctx.Deadline(); ok {
		if err := m.conn.SetDeadline(deadline); err != nil {
			return monitorError(ctx, err)
		}
	}
	raw, err := m.callWithArgs("human-monitor-command", map[string]any{
		"command-line": fmt.Sprintf("%s %s", op, name),
	})
	if err != nil {
		return classifySnapshotError(monitorError(ctx, err), "")
	}
	var output *string
	if err := json.Unmarshal(raw, &output); err != nil {
		return fmt.Errorf("解析 QMP %s 输出失败：%w", op, err)
	}
	if output == nil {
		return fmt.Errorf("QMP %s 缺少输出", op)
	}
	trimmed := strings.TrimSpace(*output)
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
func (m *monitor) blockSnapshots(ctx context.Context, profile vm.GuestProfileID, name string) ([]vm.SnapshotRecord, error) {
	// A stalled inventory holds the VM control lock, including shutdown.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := m.conn.SetDeadline(deadline); err != nil {
		return nil, monitorError(ctx, err)
	}
	data, err := m.call("query-block")
	if err != nil {
		return nil, monitorError(ctx, err)
	}
	if name == "" {
		return snapshotInventory(data, profile)
	}
	return matchingSnapshots(data, profile, name)
}

func snapshotInventory(data []byte, profile vm.GuestProfileID) ([]vm.SnapshotRecord, error) {
	records, err := matchingSnapshots(data, profile, "")
	if len(records) > 1 {
		sort.Slice(records, func(i, j int) bool { return records[i].CreatedAt.After(records[j].CreatedAt) })
	}
	return records, err
}

// A named operation still checks every writable drive but only builds the
// requested generation. An empty name selects the full inventory.
func matchingSnapshots(data []byte, profile vm.GuestProfileID, name string) ([]vm.SnapshotRecord, error) {
	var drives []struct {
		Inserted *struct {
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
	if drives == nil {
		return nil, errors.New("QMP 未返回磁盘列表")
	}
	// Interrupted savevm can leave only part of a drive set. Keep its
	// name reserved, but never offer it as a restorable generation.
	type group struct {
		record         vm.SnapshotRecord
		drives, states int
		lastDrive      int
		invalid        bool
	}
	groups := make(map[string]*group)
	writable := 0
	for _, drive := range drives {
		if drive.Inserted == nil || drive.Inserted.ReadOnly {
			continue
		}
		writable++
		for _, s := range drive.Inserted.Image.Snapshots {
			if name != "" && s.Name != name || vm.ValidateSnapshotName(s.Name) != nil {
				continue
			}
			g := groups[s.Name]
			if g == nil {
				g = &group{record: vm.SnapshotRecord{Profile: profile, Name: s.Name, Live: true, CreatedAt: time.Unix(s.Seconds, s.Nanos).UTC()}}
				groups[s.Name] = g
				if slot, ok := strings.CutPrefix(s.Name, "sinapis-warm-"); ok {
					if _, err := vm.WarmTag(slot); err == nil {
						g.record.WarmSlot = int(slot[0] - '0')
					}
				}
			}
			if g.lastDrive == writable || s.StateBytes < 0 || s.Nanos < 0 || s.Nanos >= 1e9 || !g.record.CreatedAt.Equal(time.Unix(s.Seconds, s.Nanos)) {
				g.invalid = true
			}
			g.lastDrive = writable
			g.drives++
			if s.StateBytes > 0 {
				g.states++
				g.record.VMStateBytes = s.StateBytes
			}
		}
	}
	records := make([]vm.SnapshotRecord, 0, len(groups))
	for _, g := range groups {
		if g.invalid || g.drives != writable || g.states != 1 {
			g.record.VMStateBytes = 0
		}
		records = append(records, g.record)
	}
	return records, nil
}

// LiveSnapshot uses QEMU's inventory so a retry cannot overwrite an existing
// tag, and an absent tag is rejected before loadvm can stop the guest.
func LiveSnapshot(ctx context.Context, endpoint, op, name string) (any, error) {
	return GuestLiveSnapshot(ctx, endpoint, op, name, "")
}

func GuestLiveSnapshot(ctx context.Context, endpoint, op, name string, profile vm.GuestProfileID) (any, error) {
	switch op {
	case "snapshot.list":
		name = ""
	case "snapshot.create", "snapshot.restore", "snapshot.delete":
		if err := vm.ValidateSnapshotName(name); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("未知快照操作 %q", op)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	m, err := openMonitor(ctx, endpoint)
	if err != nil {
		return nil, monitorError(ctx, err)
	}
	defer m.close()
	records, err := m.blockSnapshots(ctx, profile, name)
	if err != nil {
		return nil, err
	}
	if op == "snapshot.list" {
		return slices.DeleteFunc(records, func(s vm.SnapshotRecord) bool { return s.VMStateBytes == 0 }), nil
	}
	if op == "snapshot.create" {
		if len(records) != 0 {
			return nil, fmt.Errorf("快照 %q 已存在", name)
		}
		if err := m.hmpSnapshot(ctx, "savevm", name); err != nil {
			return nil, err
		}
		records, err = m.blockSnapshots(ctx, profile, name)
		if err != nil {
			return nil, fmt.Errorf("QEMU 已保存快照，读取记录失败：%w", err)
		}
		if len(records) == 0 || records[0].VMStateBytes == 0 {
			return nil, errors.New("QEMU 未返回含运行状态的快照记录")
		}
		return records[0], nil
	}
	// Incomplete warm slots remain deletable so a failed save can be cleaned up.
	if len(records) == 0 || records[0].VMStateBytes == 0 && !(op == "snapshot.delete" && records[0].WarmSlot > 0) {
		return nil, fmt.Errorf("找不到名为 %q 的热快照", name)
	}
	if op == "snapshot.restore" {
		return records[0], m.hmpSnapshot(ctx, "loadvm", name)
	}
	return map[string]string{"deleted": name}, m.hmpSnapshot(ctx, "delvm", name)
}
