package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"math"
	"path"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/ipa"
)

type LogOptions struct {
	Seconds         float64 `json:"seconds"`
	MaxLines        int     `json:"max_lines"`
	Process         string  `json:"process,omitempty"`
	Level           string  `json:"level"`
	Subsystem       string  `json:"subsystem,omitempty"`
	Category        string  `json:"category,omitempty"`
	MessageContains string  `json:"message_contains,omitempty"`
}

func (o LogOptions) Validate() error {
	if math.IsNaN(o.Seconds) || math.IsInf(o.Seconds, 0) || o.Seconds < 0.1 || o.Seconds > 60 {
		return errors.New("日志采集 seconds 必须在 0.1 到 60 之间")
	}
	if o.MaxLines < 1 || o.MaxLines > 5000 {
		return errors.New("日志 max-lines 必须在 1 到 5000 之间")
	}
	switch o.Level {
	case "all", "debug", "info", "default", "notice", "error", "fault":
		return nil
	default:
		return errors.New("无效的日志级别")
	}
}

// Logs captures one bounded interval. The guest applies filters before its line cap.
func (c *Client) Logs(ctx context.Context, options LogOptions) (json.RawMessage, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	// A 60-second capture may not send response headers until it has finished.
	// Keep the longer deadline local to this request, without racing other RPCs.
	transport := c.transport.Clone()
	transport.ResponseHeaderTimeout = time.Duration(options.Seconds*float64(time.Second)) + 10*time.Second
	httpClient := *c.http
	httpClient.Transport = transport
	scoped := &Client{http: &httpClient, transport: transport, base: c.base}
	defer scoped.Close()
	return scoped.debugResult(ctx, "logs.syslog", options, "entries", "count", "truncated")
}

func (c *Client) CrashReports(ctx context.Context, bundleID, cursor string, limit int) (json.RawMessage, error) {
	if bundleID != "" && !ipa.ValidBundleID(bundleID) {
		return nil, errors.New("无效的 bundle ID")
	}
	if limit < 1 || limit > 1000 {
		return nil, errors.New("崩溃列表 limit 必须在 1 到 1000 之间")
	}
	params := map[string]any{"limit": limit}
	if bundleID != "" {
		params["bundle_id"] = bundleID
	}
	if cursor != "" {
		params["cursor"] = cursor
	}
	return c.debugResult(ctx, "logs.crashes", params, "crashes", "count", "truncated")
}

func (c *Client) CrashReport(ctx context.Context, guestPath string) (json.RawMessage, error) {
	if !path.IsAbs(guestPath) || strings.ContainsRune(guestPath, 0) {
		return nil, errors.New("请使用崩溃列表返回的客体绝对路径")
	}
	return c.debugResult(ctx, "logs.crash", map[string]string{"path": guestPath}, "path", "content", "bytes", "encoding", "truncated")
}

func (c *Client) Foreground(ctx context.Context) (json.RawMessage, error) {
	return c.debugResult(ctx, "apps.foreground", map[string]any{}, "bundle_id", "pid", "verified", "source")
}

func (c *Client) Terminate(ctx context.Context, bundleID string) (json.RawMessage, error) {
	if !ipa.ValidBundleID(bundleID) {
		return nil, errors.New("无效的 bundle ID")
	}
	data, err := c.debugResult(ctx, "apps.terminate", map[string]string{"bundle_id": bundleID}, "killed", "pids", "already_stopped")
	if err != nil {
		return nil, err
	}
	var result struct {
		Killed         string `json:"killed"`
		PIDs           []int  `json:"pids"`
		AlreadyStopped bool   `json:"already_stopped"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.Killed != bundleID {
		return nil, errors.New("客体没有确认停止指定应用")
	}
	return data, nil
}

type Screenshot struct {
	MIMEType string `json:"mime_type"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Bytes    int    `json:"bytes"`
	Data     []byte `json:"data"`
}

func (c *Client) Screenshot(ctx context.Context, maxDimension int) (Screenshot, error) {
	if maxDimension < 1 || maxDimension > 4096 {
		return Screenshot{}, errors.New("截图 max-dimension 必须在 1 到 4096 之间")
	}
	data, err := c.debugResult(ctx, "screen.screenshot", map[string]int{"max_dimension": maxDimension}, "mime_type", "width", "height", "bytes", "data")
	if err != nil {
		return Screenshot{}, err
	}
	var shot Screenshot
	if err := json.Unmarshal(data, &shot); err != nil {
		return Screenshot{}, fmt.Errorf("解析客体截图：%w", err)
	}
	if shot.MIMEType != "image/jpeg" || shot.Bytes != len(shot.Data) || shot.Width < 1 || shot.Height < 1 || shot.Width > maxDimension || shot.Height > maxDimension {
		return Screenshot{}, errors.New("客体截图格式、大小或分辨率无效")
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(shot.Data))
	if err != nil || config.Width != shot.Width || config.Height != shot.Height {
		return Screenshot{}, errors.New("客体截图尺寸与 JPEG 内容不符")
	}
	if _, err := jpeg.Decode(bytes.NewReader(shot.Data)); err != nil {
		return Screenshot{}, fmt.Errorf("客体 JPEG 截图不完整：%w", err)
	}
	return shot, nil
}

func (c *Client) debugResult(ctx context.Context, method string, params any, required ...string) (json.RawMessage, error) {
	data, err := c.RPC(ctx, method, params)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := decodeAppResult(method, data, &fields); err != nil {
		return nil, err
	}
	if failure, ok := fields["error"]; ok && !bytes.Equal(bytes.TrimSpace(failure), []byte("null")) {
		return nil, fmt.Errorf("%s 失败：%s", method, limited(failure, 1024))
	}
	if err := decodeAppResult(method, data, &fields, required...); err != nil {
		return nil, err
	}
	return data, nil
}
