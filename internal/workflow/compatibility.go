package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
)

// Check the running guest once, even when only an embedded library has
// a deployment target. Do not compare watchOS requirements with iOS.
func checkCompatibility(ctx context.Context, client Guest, app *ipa.Info, device *ipa.Device) (string, error) {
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
		data, err := client.RPC(ctx, "device.info", map[string]any{})
		if err != nil {
			return "", fmt.Errorf("检查客体 iOS 版本与设备能力：%w", err)
		}
		d, err := appDevice(data)
		if err != nil {
			return "", err
		}
		*device = d
		unknown, err := app.CheckDeviceContext(ctx, d)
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
