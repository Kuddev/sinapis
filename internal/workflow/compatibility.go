package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
)

// One install and its optional re-sign share a single guest target. Never
// reuse device facts on a later deployment or after a failed request.
func resolveDevice(ctx context.Context, client Guest, device *ipa.Device) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if device.Version != "" {
		return nil
	}
	var data json.RawMessage
	var err error
	if source, ok := client.(interface {
		AppDeviceInfo(context.Context) (json.RawMessage, error)
	}); ok {
		data, err = source.AppDeviceInfo(ctx)
	} else {
		data, err = client.RPC(ctx, "device.info", map[string]any{})
	}
	if err != nil {
		return fmt.Errorf("检查客体 iOS 版本与设备能力：%w", err)
	}
	d, err := appDevice(data)
	if err != nil {
		return err
	}
	*device = d
	return nil
}

// Check the running guest once, even when only an embedded library has
// a deployment target. Do not compare watchOS requirements with iOS.
func checkCompatibility(ctx context.Context, client Guest, app *ipa.Info, device *ipa.Device, notify Update) (string, error) {
	for _, b := range app.Binaries {
		if b.Watch {
			continue
		}
		needDevice := len(b.Families) > 0 || b.MinimumOS != "" || len(b.Required) > 0
		for _, s := range b.Slices {
			needDevice = needDevice || s.MinimumOS != "" || s.Arch == "arm64e"
		}
		if !needDevice {
			continue
		}
		if device.Version == "" {
			notify("核对客体版本和设备能力", -1)
		}
		if err := resolveDevice(ctx, client, device); err != nil {
			return "", err
		}
		unknown, err := app.CheckDeviceContext(ctx, *device)
		if err != nil {
			return "", err
		}
		if len(unknown) > 0 {
			return "客体未报告应用要求的设备能力：" + strings.Join(unknown, "、"), nil
		}
		break
	}
	return "", nil
}

func appDevice(data json.RawMessage) (ipa.Device, error) {
	version, caps, err := guest.DecodeAppDevice(data)
	if err != nil {
		return ipa.Device{}, err
	}
	var facts struct {
		Family  int    `json:"device_family"`
		Product string `json:"product_type"`
	}
	if err := json.Unmarshal(data, &facts); err != nil || facts.Family < 0 || facts.Family > 2 {
		return ipa.Device{}, fmt.Errorf("客体 device_family 无效")
	}
	if facts.Family == 0 {
		switch {
		case strings.HasPrefix(facts.Product, "iPhone"):
			facts.Family = 1
		case strings.HasPrefix(facts.Product, "iPad"):
			facts.Family = 2
		}
	}
	return ipa.Device{Version: version, Capabilities: caps, Family: facts.Family}, nil
}
