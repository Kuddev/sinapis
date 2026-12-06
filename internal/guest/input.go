package guest

import (
	"context"
	"encoding/json"
	"errors"
)

// NativeTouchscreenReady checks guest enumeration, independently of whether QMP
// accepted an input event. Other virtual HID devices are not touchscreens.
func (c *Client) NativeTouchscreenReady(ctx context.Context) (bool, error) {
	data, err := c.RPC(ctx, "device.input_devices", map[string]any{})
	if err != nil {
		return false, err
	}
	var result struct {
		Available bool `json:"available"`
		Services  []struct {
			Product           string `json:"Product"`
			UsagePage         int    `json:"PrimaryUsagePage"`
			Usage             int    `json:"PrimaryUsage"`
			DisplayIntegrated bool   `json:"DisplayIntegrated"`
		} `json:"services"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return false, err
	}
	if !result.Available || result.Services == nil {
		return false, errors.New("guest HID enumeration is unavailable")
	}
	for _, service := range result.Services {
		if service.Product == "Virtual USB Touch Screen" && service.UsagePage == 13 && service.Usage == 4 && service.DisplayIntegrated {
			return true, nil
		}
	}
	return false, nil
}
