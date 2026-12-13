package guest

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// TypeText commits UTF-8 text through the guest input method. It is a text
// commit operation rather than key synthesis, so IME and shifted symbols stay
// intact across guest keyboard layouts.
func (c *Client) TypeText(ctx context.Context, text string) error {
	if !utf8.ValidString(text) || len(text) == 0 || len(text) > 64<<10 {
		return errors.New("文本输入必须是 1 至 65536 字节的有效 UTF-8")
	}
	data, err := c.RPC(ctx, "input.type", map[string]string{"text": text})
	if err != nil {
		return err
	}
	var result struct {
		Accepted bool `json:"accepted"`
	}
	if err := json.Unmarshal(data, &result); err != nil || !result.Accepted {
		return errors.New("客体没有确认文本输入")
	}
	return nil
}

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
