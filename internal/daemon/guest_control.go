package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

const guestFileLimit = 8 << 30

// An active process holds the validated spec and package lock. Only legacy
// aliases need a disk lookup. Callers must still check the live generation.
func (m *Manager) activeID(id string) (string, error) {
	if vm.ValidID(id) {
		return id, nil
	}
	spec, err := m.library.Read(id)
	return spec.ID, err
}

// GuestControl only uses a native channel owned by this process generation.
func (m *Manager) GuestControl(ctx context.Context, r uiapi.Request) (uiapi.Event, error) {
	if r.ID == "" || r.Endpoint != "" || r.GuestCID != 0 {
		return uiapi.Event{}, errors.New("客体通道只能由已登记的设备 ID 选择")
	}
	if err := ctx.Err(); err != nil {
		return uiapi.Event{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if r.Action == "vm.guest.resume_unlock" {
		record, err := m.setPaused(ctx, r.ID, false, true)
		if record.State != "starting" && record.State != "running" {
			return uiapi.Event{}, err
		}
		event, encodeErr := guestResult(map[string]any{
			"id": record.ID, "state": record.State, "resumed": true,
			"unlock_confirmed": err == nil, "guest_ready": record.GuestReady,
		})
		if err != nil {
			event.Stage = "设备已恢复，解锁未确认"
		} else {
			event.Stage = "设备已恢复并解锁"
		}
		return event, errors.Join(err, encodeErr)
	}
	if r.Action == "vm.guest.shutdown" {
		record, err := m.Stop(ctx, r.ID)
		if err != nil {
			return uiapi.Event{}, err
		}
		if record.State != "stopped" {
			return uiapi.Event{}, errors.New("引擎未正常退出")
		}
		return guestResult(map[string]string{"state": record.State})
	}
	id, err := m.activeID(r.ID)
	if err != nil {
		return uiapi.Event{}, err
	}
	if r.Action == "vm.guest.health" {
		if _, err := m.WaitReady(ctx, id); err != nil {
			return uiapi.Event{}, err
		}
		return guestResult(map[string]bool{"ready": true})
	}
	m.mu.Lock()
	p := m.active[id]
	if p == nil || p.channels == nil || p.channels.probe == nil || p.restoring || !p.record.GuestReady || p.record.State != "running" {
		m.mu.Unlock()
		return uiapi.Event{}, errors.New("设备未运行或客体尚未就绪")
	}
	if !p.control.TryLock() {
		m.mu.Unlock()
		return uiapi.Event{}, errors.New("设备正在处理另一项控制操作")
	}
	m.mu.Unlock()
	defer p.control.Unlock()
	go func() {
		select {
		case <-p.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	current := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.active[id] != p || p.record.State != "running" || !p.record.GuestReady {
			return errors.New("操作期间客体已退出或重启")
		}
		return ctx.Err()
	}
	c, release, err := p.channels.probe.Open(ctx)
	if err != nil {
		return uiapi.Event{}, err
	}
	defer release()
	result, err := runGuestControl(ctx, c, r, current)
	if err != nil {
		return uiapi.Event{}, err
	}
	if err := current(); err != nil {
		return uiapi.Event{}, err
	}
	event, err := guestResult(result)
	event.Launched = r.Action == "vm.guest.launch"
	return event, err
}

// Called with p.control held. Health and display must be able to progress
// independently while SpringBoard handles this one explicit request.
func (m *Manager) unlockResumedPhone(ctx context.Context, p *process) (vm.Record, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	ctx = context.WithValue(ctx, warmDialDeadline{}, deadline)
	client := iosProbeClient(p.channels.dialGuest)
	defer client.Close()
	err := client.UnlockScreenOnce(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.canProbe(p) || p.record.State == "paused" {
		return vm.Record{}, errors.New("设备进程已退出或切换，解锁结果已失效")
	}
	if err != nil {
		return p.record, errors.Join(errors.New("引擎已恢复，客体未确认解锁"), err)
	}
	return p.record, nil
}

func guestResult(result any) (uiapi.Event, error) {
	b, err := json.Marshal(result)
	return uiapi.Event{ResultJSON: b}, err
}

func runGuestControl(ctx context.Context, c guest.Control, r uiapi.Request, current func() error) (any, error) {
	switch r.Action {
	case "vm.guest.crash":
		ios, ok := c.(guest.VphonedControl)
		if !ok || ios.Client == nil || r.Path != "" || r.Directory != "" {
			return nil, errors.New("崩溃诊断只接受 iOS 客体内的报告路径")
		}
		report, err := ios.DiagnoseCrash(ctx, r.Name)
		if err != nil {
			return nil, err
		}
		return report.Diagnosis, nil
	case "vm.guest.version":
		return c.Version(ctx)
	case "vm.guest.resolution":
		return c.Resolution(ctx)
	case "vm.guest.launch":
		pid, err := c.LaunchApp(ctx, r.Name)
		return map[string]int64{"pid": pid}, err
	case "vm.guest.upload", "vm.guest.download", "vm.guest.screenshot":
		if !filepath.IsAbs(r.Path) {
			return nil, errors.New("宿主文件须使用绝对路径")
		}
	default:
		return nil, errors.New("未知的客体操作")
	}
	if r.Action == "vm.guest.upload" {
		src, err := os.Lstat(r.Path)
		if err != nil {
			return nil, err
		}
		if !src.Mode().IsRegular() || src.Size() > guestFileLimit {
			return nil, errors.New("只能上传不超过 8 GiB 的普通文件")
		}
		f, err := os.Open(r.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if now, err := f.Stat(); err != nil || !os.SameFile(src, now) || src.Size() != now.Size() {
			return nil, errors.New("上传源文件已变更")
		}
		return map[string]int64{"bytes": src.Size()}, c.Upload(ctx, r.Name, f, src.Size())
	}

	// Publish only a complete verified file. Link is exclusive on both hosts.
	if _, err := os.Lstat(r.Path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(r.Path), ".sinapis-guest-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	result := map[string]any{}
	if r.Action == "vm.guest.screenshot" {
		size := 4096
		if r.Name != "" {
			size, err = strconv.Atoi(r.Name)
			if err != nil || size < 1 || size > 4096 {
				return nil, errors.New("截图最大边长须为 1–4096")
			}
		}
		shot, err := c.Screenshot(ctx, size)
		if err != nil {
			return nil, err
		}
		if _, err = f.Write(shot.Data); err != nil {
			return nil, err
		}
		result["width"], result["height"], result["mime_type"] = shot.Width, shot.Height, shot.MIMEType
	} else if err := c.Download(ctx, r.Name, f, guestFileLimit); err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	result["bytes"] = info.Size()
	if err = f.Sync(); err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = current(); err != nil {
		return nil, err
	}
	return result, os.Link(f.Name(), r.Path)
}
