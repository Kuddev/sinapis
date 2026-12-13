// Package workflow is shared by the desktop and CLI entry points.
package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
)

type Guest interface {
	Upload(context.Context, string, io.Reader, int64) error
	RPC(context.Context, string, any) (json.RawMessage, error)
}

type Result struct {
	Plan *ipa.CompatibilityPlan `json:"compatibility_plan,omitempty"`
	// FallbackReason is set only when the private signing workflow starts.
	FallbackReason    string              `json:"fallback_reason,omitempty"`
	Prepared          *ipa.Prepared       `json:"prepared,omitempty"`
	App               ipa.Info            `json:"app"`
	Installed         bool                `json:"installed"`
	Launched          bool                `json:"launched"`
	PID               int                 `json:"pid"`
	FrontmostVerified bool                `json:"frontmost_verified"`
	Warning           string              `json:"warning,omitempty"`
	GuestInstall      guest.InstallResult `json:"-"`
	GuestLaunch       guest.LaunchResult  `json:"-"`
}

func (r *Result) warn(warning string) {
	if warning == "" {
		return
	}
	if r.Warning != "" {
		r.Warning += "。"
	}
	r.Warning += warning
}

// Update calls are serialized and finish before Install returns. Upload updates
// may originate on the HTTP writer. A negative progress means a named phase.
type Update func(stage string, progress float32)

func Install(ctx context.Context, client Guest, path string, launch bool, update Update) (Result, error) {
	return InstallWithProgress(ctx, client, path, launch, func(stage string, progress float32, _ string, _ int64) {
		if update != nil {
			update(stage, progress)
		}
	})
}

// InstallWithProgress reports the bundle and byte count from the file
// descriptor used for preflight and upload. Both are zero before inspection.
func InstallWithProgress(ctx context.Context, client Guest, path string, launch bool, update func(stage string, progress float32, bundleID string, size int64)) (Result, error) {
	return InstallWithFallback(ctx, client, path, launch, ipa.Options{}, update)
}

type Progress func(stage string, progress float32, bundleID string, size int64)

func installFile(ctx context.Context, client Guest, device *ipa.Device, f *os.File, launch bool, update Progress) (Result, error) {
	var result Result
	notify := func(stage string, progress float32) {
		if update != nil {
			update(stage, progress, result.App.BundleID, result.App.Bytes)
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	notify("检查 IPA", -1)
	s, err := f.Stat()
	if err != nil {
		return result, err
	}
	if !s.Mode().IsRegular() {
		return result, fmt.Errorf("IPA 必须是普通文件")
	}
	preflightFailure := func(cause error) (Result, error) {
		if ctx.Err() == nil {
			_, plan, scanErr := ipa.PlanFile(ctx, f, ipa.Options{Device: *device, StripIncompatible: true})
			if scanErr == nil {
				result.Plan = &plan
			}
		}
		return result, cause
	}
	result.App, err = ipa.ReadContext(ctx, f, s.Size())
	result.App.File = s.Name()
	// Offline inspection prefers arm64. For a universal binary, check the
	// guest-selected graph before rejecting a load unique to that slice.
	if err != nil && !(errors.Is(err, ipa.ErrMissingDependency) && result.App.HasAlternateSlices()) {
		return preflightFailure(err)
	}
	if !result.App.CodeSigned {
		return preflightFailure(ipa.ErrUnsigned)
	}
	result.Warning, err = checkCompatibility(ctx, client, &result.App, device, notify)
	if err != nil {
		if device.Version != "" {
			return preflightFailure(err)
		}
		return result, err
	}
	plan := result.App.Compatibility(*device)
	result.Plan = &plan
	return installVerified(ctx, client, f, result, launch, update)
}

func installVerified(ctx context.Context, client Guest, f io.ReaderAt, result Result, launch bool, update Progress) (Result, error) {
	notify := func(stage string, progress float32) {
		if update != nil {
			update(stage, progress, result.App.BundleID, result.App.Bytes)
		}
	}
	if weak := result.App.MissingWeakLibraries; len(weak) != 0 {
		result.warn("缺少可选动态库：" + strings.Join(weak, "\n"))
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return result, err
	}
	guestPath := "/var/root/Library/Caches/sinapis-" + hex.EncodeToString(suffix[:]) + ".ipa"
	data, err := uploadAndInstall(ctx, client, guestPath, f, result.App.Bytes, notify)
	if err != nil {
		return result, err
	}
	installed, err := guest.DecodeInstall(data)
	if err != nil {
		return result, fmt.Errorf("确认安装结果：%w", err)
	}
	if installed.BundleID != result.App.BundleID {
		return result, fmt.Errorf("客体返回的安装应用 %q 与所选 IPA %q 不符；请检查设备中的应用列表", installed.BundleID, result.App.BundleID)
	}
	result.Installed = true
	result.GuestInstall = installed
	if count := len(installed.UnregisteredPlugins); count > 0 {
		result.warn(fmt.Sprintf("客体有 %d 个应用扩展未注册", count))
	}
	if !launch {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return result, fmt.Errorf("应用已安装，启动前取消：%w", err)
	}
	notify("启动应用", -1)
	var launchFailed bool
	launched, err := guest.LaunchApp(ctx, func(ctx context.Context, method string, params any) (json.RawMessage, error) {
		if method == "apps.foreground" {
			notify("核实应用前台状态", -1)
		}
		reply, err := client.RPC(ctx, method, params)
		launchFailed = method == "apps.launch" && err != nil
		return reply, err
	}, result.App.BundleID)
	if launchFailed {
		return result, fmt.Errorf("应用已安装，但启动失败：%w", err)
	}
	result.GuestLaunch = launched
	result.PID, result.FrontmostVerified = launched.PID, launched.FrontmostVerified
	result.warn(launched.Warning)
	if err != nil {
		return result, fmt.Errorf("应用已安装，但启动未确认：%w", err)
	}
	result.Launched = launched.Started()
	return result, nil
}

type progressReader struct {
	mu          sync.Mutex
	stopped     bool
	reader      io.Reader
	total, read int64
	last        time.Time
	update      Update
}

func (r *progressReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return 0, io.EOF
	}
	n, err := r.reader.Read(p)
	r.read += int64(n)
	if n > 0 && r.total > 0 && (time.Since(r.last) >= 100*time.Millisecond || r.read == r.total) {
		r.last = time.Now()
		r.update("上传 IPA", float32(r.read)/float32(r.total))
		if r.read == r.total {
			// HTTP can still be flushing buffered bytes after the last file read.
			r.update("等待客体确认 IPA 写入", -1)
		}
	}
	return n, err
}

// net/http can finish draining a request after its response is available. Stop
// joins any in-flight callback and prevents stale upload events after RPC phases.
func (r *progressReader) stop() { r.mu.Lock(); r.stopped = true; r.mu.Unlock() }
