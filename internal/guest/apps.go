package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

// App is one apps.list entry. PID and State describe the guest's observation at
// the time it produced this page; they are not a continuously monitored status.
type App struct {
	BundleID string `json:"bundle_id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Type     string `json:"type"`
	State    string `json:"state"`
	PID      int    `json:"pid"`
	Path     string `json:"path"`
}

type AppsPage struct {
	Apps       []App  `json:"apps"`
	Total      int    `json:"total"`
	Truncated  bool   `json:"truncated"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type InstallResult struct {
	BundleID            string            `json:"bundle_id"`
	BundlePath          string            `json:"bundle_path"`
	BundleContainer     string            `json:"bundle_container"`
	DataContainer       string            `json:"data_container"`
	Containerized       bool              `json:"containerized"`
	Method              string            `json:"method"`
	Message             string            `json:"msg"`
	Registration        string            `json:"registration"`
	Plugins             []json.RawMessage `json:"plugins"`
	UnregisteredPlugins []json.RawMessage `json:"unregistered_plugins"`
	Upgraded            bool              `json:"upgraded"`
}

// DecodeAppDevice reads only iOS hardware facts. A list advertises positive
// capabilities, and an explicit false in a dictionary means unavailable.
// Older agents only report ios_version. RPC feature names are unrelated.
func DecodeAppDevice(data json.RawMessage) (string, map[string]bool, error) {
	var info struct {
		Version      string `json:"ios_version"`
		Capabilities any    `json:"device_capabilities"`
	}
	if err := json.Unmarshal(data, &info); err != nil || info.Version == "" {
		return "", nil, errors.New("客体未返回有效的 iOS 版本，无法确认应用兼容性")
	}
	invalid := errors.New("device.info 的 device_capabilities 必须是名称数组或布尔字典")
	caps := make(map[string]bool)
	switch v := info.Capabilities.(type) {
	case nil:
	case []any:
		for _, value := range v {
			name, ok := value.(string)
			if !ok || name == "" {
				return "", nil, invalid
			}
			caps[name] = true
		}
	case map[string]any:
		for name, value := range v {
			have, ok := value.(bool)
			if !ok || name == "" {
				return "", nil, invalid
			}
			caps[name] = have
		}
	default:
		return "", nil, invalid
	}
	return info.Version, caps, nil
}

type LaunchResult struct {
	PID               int    `json:"pid"`
	FrontmostVerified bool   `json:"frontmost_verified"`
	Warning           string `json:"warning,omitempty"`
}

// Started reports evidence that the app is running. An observed PID alone does
// not confirm that the app has become the foreground application.
func (r LaunchResult) Started() bool { return r.PID > 0 || r.FrontmostVerified }

// Apps returns one bounded page. A cursor is an offset into a fresh guest listing;
// callers should bound the number of pages and tolerate changes between calls.
func (c *Client) Apps(ctx context.Context, filter, cursor string, limit int) (AppsPage, error) {
	if filter == "" {
		filter = "all"
	}
	switch filter {
	case "all", "running", "user", "system":
	default:
		return AppsPage{}, errors.New("应用筛选必须是 all、running、user 或 system")
	}
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 1000 {
		return AppsPage{}, errors.New("应用列表 limit 必须在 1 到 1000 之间")
	}
	params := map[string]any{"filter": filter, "limit": limit}
	if cursor != "" {
		params["cursor"] = cursor
	}
	data, err := c.RPC(ctx, "apps.list", params)
	if err != nil {
		return AppsPage{}, err
	}
	var page AppsPage
	if err := decodeAppResult("apps.list", data, &page, "apps", "total", "truncated"); err != nil {
		return AppsPage{}, err
	}
	if len(page.Apps) > limit || page.Total < len(page.Apps) || page.Total < 0 {
		return AppsPage{}, errors.New("apps.list 返回的数量与分页上限不符")
	}
	if page.Truncated && (len(page.Apps) == 0 || page.NextCursor == "" || page.NextCursor == cursor) {
		return AppsPage{}, errors.New("apps.list 没有返回可继续读取的游标")
	}
	if !page.Truncated && page.NextCursor != "" {
		return AppsPage{}, errors.New("apps.list 的末页仍包含下一页游标")
	}
	for i, app := range page.Apps {
		if strings.TrimSpace(app.BundleID) == "" || app.PID < 0 ||
			(app.Type != "user" && app.Type != "system") ||
			(app.PID > 0 && app.State != "running") || (app.PID == 0 && app.State != "not_running") {
			return AppsPage{}, fmt.Errorf("apps.list 第 %d 个应用的信息无效", i+1)
		}
	}
	return page, nil
}

func (c *Client) Install(ctx context.Context, guestPath string) (InstallResult, error) {
	if !path.IsAbs(guestPath) {
		return InstallResult{}, errors.New("安装路径必须是 iOS 客体中的绝对路径")
	}
	data, err := c.RPC(ctx, "apps.install", map[string]string{"path": guestPath})
	if err != nil {
		return InstallResult{}, err
	}
	return DecodeInstall(data)
}

func (c *Client) Launch(ctx context.Context, bundleID string) (LaunchResult, error) {
	return LaunchApp(ctx, c.RPC, bundleID)
}

// LaunchApp runs the same launch and evidence checks for direct and post-install launches.
// A failed or timed-out request must never result in a second apps.launch.
func LaunchApp(ctx context.Context, rpc launchRPC, bundleID string) (LaunchResult, error) {
	if strings.TrimSpace(bundleID) == "" {
		return LaunchResult{}, errors.New("启动应用需要 bundle ID")
	}
	if err := ctx.Err(); err != nil {
		return LaunchResult{}, err
	}
	var timing LaunchTiming
	report := LaunchObserver(ctx)
	if report != nil {
		rpc = timing.observe(rpc)
	}
	data, err := rpc(ctx, "apps.launch", map[string]string{"bundle_id": bundleID})
	var result LaunchResult
	if err == nil {
		result, err = ConfirmLaunch(ctx, rpc, bundleID, data)
	}
	if report != nil {
		timing.Verified = result.FrontmostVerified
		report(timing)
	}
	return result, err
}

// DecodeInstall validates the result contract exposed by vphoned's
// GuestAPICoreMethods.swift. A successful RPC envelope alone is not an install
// acknowledgement. The caller also compares BundleID to the selected IPA.
func DecodeInstall(data json.RawMessage) (InstallResult, error) {
	var result InstallResult
	err := decodeAppResult("apps.install", data, &result,
		"bundle_id", "bundle_path", "bundle_container", "data_container", "containerized",
		"method", "msg", "registration", "plugins", "unregistered_plugins", "upgraded")
	if err != nil {
		return InstallResult{}, err
	}
	if strings.TrimSpace(result.BundleID) == "" || !path.IsAbs(result.BundlePath) || result.Method == "" ||
		(!strings.EqualFold(result.Registration, "User") && !strings.EqualFold(result.Registration, "System")) {
		return InstallResult{}, errors.New("apps.install 返回的应用标识、路径或注册信息无效")
	}
	return result, nil
}

var errLaunchPending = errors.New("客体尚未确认应用进程或前台状态")

// ConfirmLaunch allows one read-only observation after a valid but inconclusive
// launch reply. SpringBoard may publish a new scene after the installer returns.
func ConfirmLaunch(ctx context.Context, rpc launchRPC, bundleID string, data json.RawMessage) (LaunchResult, error) {
	result, err := DecodeLaunch(data)
	if !errors.Is(err, errLaunchPending) {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	reply, err := rpc(ctx, "apps.foreground", map[string]any{})
	if err != nil {
		return result, fmt.Errorf("%w，读取前台状态失败：%w", errLaunchPending, err)
	}
	var front struct {
		BundleID string `json:"bundle_id"`
		PID      int
		Verified bool
		Source   string
		Error    json.RawMessage
	}
	if err := decodeAppResult("apps.foreground", reply, &front, "bundle_id", "pid", "verified", "source"); err != nil {
		return result, fmt.Errorf("%w，%w", errLaunchPending, err)
	}
	if front.BundleID != bundleID || !front.Verified || front.PID <= 0 || strings.TrimSpace(front.Source) == "" ||
		len(front.Error) != 0 && string(front.Error) != "null" {
		return result, fmt.Errorf("%w，请确认设备已解锁后单独启动应用", errLaunchPending)
	}
	result.PID, result.FrontmostVerified = front.PID, true
	return result, nil
}

// DecodeLaunch preserves the distinction between a running process and verified
// foreground state, including the guest's warning when only the process started.
func DecodeLaunch(data json.RawMessage) (LaunchResult, error) {
	var reply struct {
		LaunchResult
		Error json.RawMessage
	}
	if err := decodeAppResult("apps.launch", data, &reply, "pid", "frontmost_verified"); err != nil {
		return LaunchResult{}, err
	}
	if len(reply.Error) != 0 && string(reply.Error) != "null" {
		return LaunchResult{}, errors.New("客体报告启动失败")
	}
	result := reply.LaunchResult
	if result.PID < 0 {
		return LaunchResult{}, errors.New("apps.launch 返回了无效的进程编号")
	}
	if !result.Started() {
		return result, errLaunchPending
	}
	if !result.FrontmostVerified && result.Warning == "" {
		result.Warning = "应用进程已启动，前台状态尚未确认"
	}
	return result, nil
}

func decodeAppResult(method string, data json.RawMessage, result any, required ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("%s 没有返回有效的结果对象", method)
	}
	for _, name := range required {
		value, ok := fields[name]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("%s 响应缺少有效的 %s", method, name)
		}
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("%s 结果字段类型无效：%w", method, err)
	}
	return nil
}
