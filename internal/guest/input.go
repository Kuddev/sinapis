package guest

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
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
	if !textAcknowledged(data, text) {
		return errors.New("客体没有确认文本输入")
	}
	return nil
}

func textAcknowledged(data json.RawMessage, text string) bool {
	var result struct {
		Accepted json.RawMessage `json:"accepted"`
		Method   json.RawMessage `json:"method"`
		Sent     json.RawMessage `json:"sent"`
	}
	if json.Unmarshal(data, &result) != nil {
		return false
	}
	// An explicit rejection or malformed acceptance overrides a count.
	if result.Accepted != nil && string(result.Accepted) != "true" {
		return false
	}
	if result.Method == nil && result.Sent == nil {
		return result.Accepted != nil
	}
	// vphoned 2.17.1 returns icli's Swift String.count, measured in
	// extended grapheme clusters. A receipt confirms dispatch only.
	var method string
	var sent int
	if json.Unmarshal(result.Method, &method) != nil || method != "unicode_hid" ||
		json.Unmarshal(result.Sent, &sent) != nil || sent <= 0 {
		return false
	}
	it := graphemes.FromString(text)
	for it.Next() {
		sent--
	}
	return sent == 0
}

// SupportsEdgeTouch reflects the last successful health check on this VM.
func (c *Client) SupportsEdgeTouch() bool { return c.edgeTouch.Load() }

// EdgeTouch sends one point in a contact already bound to the top (1) or
// bottom (2) edge. Always permit release after a capability change.
func (c *Client) EdgeTouch(ctx context.Context, edge int, phase string, x, y float64) error {
	if (edge != 1 && edge != 2) || (phase != "down" && phase != "move" && phase != "up") ||
		math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 1 || y < 0 || y > 1 {
		return errors.New("invalid edge touch")
	}
	data, err := c.RPC(ctx, "input.touch", map[string]any{"phase": phase, "edge": edge, "x": x, "y": y, "normalized": true})
	if err != nil {
		return err
	}
	var receipt struct {
		Phase string `json:"phase"`
		Edge  int    `json:"edge"`
	}
	if json.Unmarshal(data, &receipt) != nil || receipt.Phase != phase || receipt.Edge != edge {
		return errors.New("客体没有确认边缘触摸")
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
