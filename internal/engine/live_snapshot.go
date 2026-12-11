package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrLiveSnapshotUnsupported is returned when the running QEMU engine reports
// an unmigratable device or lacks live VM state snapshot support; callers can
// fall back to cold qcow2 baseline snapshots (`sinapis vm snapshot`).
var ErrLiveSnapshotUnsupported = errors.New("当前 QEMU 引擎不支持运行中热快照，请停机后使用冷基线快照（sinapis vm snapshot）")

func validLiveSnapshotName(name string) error {
	if name == "" || len(name) > 64 {
		return errors.New("热快照名称长度须为 1 到 64 个字符")
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return fmt.Errorf("热快照名称包含不支持的字符：%q", r)
	}
	return nil
}

func runHMCSnapshot(ctx context.Context, endpoint, op, name string) error {
	if err := validLiveSnapshotName(name); err != nil {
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
	raw, err := m.callWithArgs("human-monitor-command", map[string]any{
		"command-line": fmt.Sprintf("%s %s", op, name),
	})
	if err != nil {
		return classifySnapshotError(monitorError(snapCtx, err), "")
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
		"apple-gfx", "sinapis-vsock",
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
