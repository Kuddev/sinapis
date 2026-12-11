package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// LocalBackend connects MCP tool calls directly to the local Sinapis daemon
// and guest vphoned endpoints on Windows and Linux.
type LocalBackend struct {
	DataDir string
	NoStart bool
}

func (b *LocalBackend) client() *apiv1.Client {
	c := apiv1.NewClient(b.DataDir)
	c.NoStart = b.NoStart
	return c
}

func (b *LocalBackend) ListVMs(ctx context.Context) ([]uiapi.Device, error) {
	c := b.client()
	defer c.Close()
	res, err := c.Run(ctx, uiapi.Request{Action: "refresh"}, nil)
	if err != nil {
		return nil, err
	}
	if res.Snapshot == nil || res.Snapshot.Devices == nil {
		return []uiapi.Device{}, nil
	}
	return res.Snapshot.Devices, nil
}

func (b *LocalBackend) StartVM(ctx context.Context, id string, force bool) (uiapi.Device, error) {
	return b.vmAction(ctx, uiapi.Request{Action: "start", ID: id, Force: force})
}

func (b *LocalBackend) StopVM(ctx context.Context, id string) (uiapi.Device, error) {
	return b.vmAction(ctx, uiapi.Request{Action: "stop", ID: id})
}

func (b *LocalBackend) vmAction(ctx context.Context, req uiapi.Request) (uiapi.Device, error) {
	c := b.client()
	defer c.Close()
	res, err := c.Run(ctx, req, nil)
	if err != nil {
		return uiapi.Device{}, err
	}
	if res.Snapshot != nil {
		for _, d := range res.Snapshot.Devices {
			if d.ID == req.ID {
				return d, nil
			}
		}
	}
	return uiapi.Device{}, fmt.Errorf("未找到设备 %s", req.ID)
}

func (b *LocalBackend) findVM(ctx context.Context, vmID string) (uiapi.Device, error) {
	vms, err := b.ListVMs(ctx)
	if err != nil {
		return uiapi.Device{}, err
	}
	for _, d := range vms {
		if d.ID == vmID {
			return d, nil
		}
	}
	return uiapi.Device{}, fmt.Errorf("未找到设备 %s", vmID)
}

func (b *LocalBackend) CreateSnapshot(ctx context.Context, vmID, name string) (vm.SnapshotRecord, error) {
	d, err := b.findVM(ctx, vmID)
	if err != nil {
		return vm.SnapshotRecord{}, err
	}
	if d.State != "stopped" && d.State != "failed" {
		return vm.SnapshotRecord{}, fmt.Errorf("设备当前状态为 %s，请先停止后再创建快照", d.State)
	}
	return vm.CreateSnapshot(ctx, d.Directory, name, vm.SnapshotOptions{RuntimeDir: d.RuntimePath})
}

func (b *LocalBackend) ListSnapshots(ctx context.Context, vmID string) ([]vm.SnapshotRecord, error) {
	d, err := b.findVM(ctx, vmID)
	if err != nil {
		return nil, err
	}
	return vm.ListSnapshots(d.Directory)
}

func (b *LocalBackend) RestoreSnapshot(ctx context.Context, vmID, name string) (vm.SnapshotRecord, error) {
	d, err := b.findVM(ctx, vmID)
	if err != nil {
		return vm.SnapshotRecord{}, err
	}
	if d.State != "stopped" && d.State != "failed" {
		return vm.SnapshotRecord{}, fmt.Errorf("设备当前状态为 %s，请先停止后再恢复快照", d.State)
	}
	return vm.RestoreSnapshot(ctx, d.Directory, name)
}

func (b *LocalBackend) guestClient(ctx context.Context, endpoint string) (*guest.Client, error) {
	if endpoint == "" {
		vms, err := b.ListVMs(ctx)
		if err == nil {
			for _, d := range vms {
				if d.State == "running" && d.Endpoint != "" {
					endpoint = d.Endpoint
					break
				}
			}
		}
	}
	if endpoint == "" {
		endpoint = "vsock://3:1339"
	}
	return guest.New(endpoint)
}

func (b *LocalBackend) IOSHealth(ctx context.Context, endpoint string) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return g.Health(ctx)
}

func (b *LocalBackend) IOSApps(ctx context.Context, endpoint, filter, cursor string, limit int) (guest.AppsPage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return guest.AppsPage{}, err
	}
	defer g.Close()
	return g.Apps(ctx, filter, cursor, limit)
}

func (b *LocalBackend) IOSInstall(ctx context.Context, endpoint, ipaPath string, launch bool) (map[string]any, error) {
	info, err := ipa.Inspect(ipaPath)
	if err != nil {
		return nil, err
	}
	if !info.CodeSigned {
		return nil, ipa.ErrUnsigned
	}
	f, err := os.Open(ipaPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	remotePath := "/tmp/sinapis-mcp-install.ipa"
	if err := g.Upload(ctx, remotePath, f, stat.Size()); err != nil {
		return nil, err
	}
	installed, err := g.Install(ctx, remotePath)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"bundle_id": info.BundleID,
		"installed": installed,
	}
	if launch && info.BundleID != "" {
		launched, err := g.Launch(ctx, info.BundleID)
		if err != nil {
			return nil, err
		}
		out["launched"] = launched
	}
	return out, nil
}

func (b *LocalBackend) IOSLaunch(ctx context.Context, endpoint, bundleID string) (guest.LaunchResult, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return guest.LaunchResult{}, err
	}
	defer g.Close()
	return g.Launch(ctx, bundleID)
}

func (b *LocalBackend) IOSTerminate(ctx context.Context, endpoint, bundleID string) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return g.Terminate(ctx, bundleID)
}

func (b *LocalBackend) IOSScreenshot(ctx context.Context, endpoint string, maxDimension int) (guest.Screenshot, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return guest.Screenshot{}, err
	}
	defer g.Close()
	return g.Screenshot(ctx, maxDimension)
}

func (b *LocalBackend) IOSTap(ctx context.Context, endpoint string, x, y float64) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return g.RPC(ctx, "input.tap", map[string]any{"x": x, "y": y})
}

func (b *LocalBackend) IOSSwipe(ctx context.Context, endpoint string, x1, y1, x2, y2 float64, durationMS int) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return g.RPC(ctx, "input.swipe", map[string]any{
		"x1": x1, "y1": y1, "x2": x2, "y2": y2, "duration_ms": durationMS,
	})
}

func (b *LocalBackend) IOSType(ctx context.Context, endpoint, text string) error {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return err
	}
	defer g.Close()
	return g.TypeText(ctx, text)
}

func (b *LocalBackend) IOSLogs(ctx context.Context, endpoint string, opts guest.LogOptions) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return g.Logs(ctx, opts)
}

func (b *LocalBackend) IOSCrashes(ctx context.Context, endpoint, bundleID, cursor string, limit int) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return g.CrashReports(ctx, bundleID, cursor, limit)
}

func (b *LocalBackend) IOSUITree(ctx context.Context, endpoint string) (json.RawMessage, error) {
	g, err := b.guestClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	if g == nil {
		return nil, errors.New("guest client unavailable")
	}
	return g.RPC(ctx, "ui.tree", map[string]any{})
}
