package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
)

// InstallWithFallback tries the original first. Only a caller-provided
// signer authorizes one private rebuild, never an ambiguous RPC outcome.
func InstallWithFallback(ctx context.Context, client Guest, path string, launch bool, opts ipa.Options, update Progress) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	var device ipa.Device
	result, first := installFile(ctx, client, &device, f, launch, update)
	if first == nil || opts.Signer == "" || result.Installed || ctx.Err() != nil {
		return result, first
	}
	result.FallbackReason = fallbackReason(first, opts)
	if result.FallbackReason == "" {
		return result, first
	}
	if update != nil && device.Version == "" {
		update("核对客体版本和设备能力", -1, result.App.BundleID, result.App.Bytes)
	}
	if err := resolveDevice(ctx, client, &device); err != nil {
		return result, errors.Join(first, err)
	}
	if update != nil {
		update("按目标设备重新签名", -1, result.App.BundleID, result.App.Bytes)
	}
	opts.Device = device
	rebuilt, err := ipa.PrepareForInstall(ctx, f, opts)
	if err != nil {
		if _, plan, e := ipa.PlanFile(ctx, f, opts); e == nil {
			result.Plan = &plan
		}
		return result, errors.Join(first, fmt.Errorf("重新制备 IPA 失败：%w", err))
	}
	defer rebuilt.Close()
	prepared := &rebuilt.Prepared
	result.Prepared = prepared
	result.Plan = &prepared.Plan
	if result.App.BundleID != "" && rebuilt.App.BundleID != result.App.BundleID {
		return result, errors.Join(first, errors.New("重签前后 IPA 应用标识发生变化"))
	}
	// PrepareForInstall already checked the signed output against this
	// device. Upload from the same descriptor that passed readback.
	retry := Result{App: rebuilt.App, Plan: result.Plan, Prepared: prepared, FallbackReason: result.FallbackReason}
	if unknown := prepared.Plan.Unknown; len(unknown) > 0 {
		retry.Warning = "客体未报告应用要求的设备能力：" + strings.Join(unknown, "、")
	}
	retry, err = installVerified(ctx, client, rebuilt, retry, launch, update)
	retry.warn(fmt.Sprintf("使用临时重签副本，移除 %d 个组件、调整 %d 个切片的权限", len(prepared.Removed), len(prepared.Entitlements)))
	if err != nil {
		return retry, errors.Join(first, err)
	}
	return retry, nil
}

func rejectionCode(err error) string {
	var e *guest.RPCRejection
	if errors.As(err, &e) && e.Method == "apps.install" {
		return e.Code
	}
	return ""
}

// Keep the audit reason and the retry gate on the same allowlist.
func fallbackReason(err error, opts ipa.Options) string {
	switch code := rejectionCode(err); code {
	case "ApplicationVerificationFailed", "InvalidSignature", "InvalidEntitlements", "0xe8008016", "0xe800801c":
		return code
	}
	if errors.Is(err, ipa.ErrUnsigned) {
		return "unsigned"
	}
	if opts.StripWatch || opts.StripIncompatible {
		for _, eligible := range []error{ipa.ErrPlatform, ipa.ErrUnsupportedArch, ipa.ErrSimulatorBinary, ipa.ErrMinimumOS, ipa.ErrDeviceFamily, ipa.ErrCapability, ipa.ErrMissingDependency} {
			if errors.Is(err, eligible) {
				return "incompatible_component"
			}
		}
	}
	return ""
}

// Never infer permission to replay from human-readable diagnostics.
func installDiagnostic(err error) error {
	message := strings.ToLower(err.Error() + " " + rejectionCode(err))
	var hint string
	switch {
	case strings.Contains(message, "0xe8008016"), strings.Contains(message, "entitlement"):
		hint = "应用权限与签名不匹配，请核对应用和扩展的 Entitlements"
	case strings.Contains(message, "0xe800801c"), strings.Contains(message, "signature"), strings.Contains(message, "applicationverificationfailed"), strings.Contains(message, "provisioning profile"):
		hint = "应用签名或描述文件校验失败，请检查主应用及嵌套组件"
	case strings.Contains(message, "enospc"), strings.Contains(message, "no space left"), strings.Contains(message, "insufficientstorage"):
		hint = "客体可用空间不足，请在客体内释放空间"
	case strings.Contains(message, "architecture"), strings.Contains(message, "wrongarch"):
		hint = "应用架构与客体不兼容，请使用 ARM64 真机版本"
	case strings.Contains(message, "appex"), strings.Contains(message, "plugin"):
		hint = "请检查扩展的标识、平台及依赖"
	case strings.Contains(message, "miinstallerbusy"), strings.Contains(message, "mobileinstallationbusy"), strings.Contains(message, "applicationinstallationinprogress"):
		hint = "安装服务仍忙，请稍后重试"
	default:
		return fmt.Errorf("安装 IPA：%w", err)
	}
	return fmt.Errorf("安装 IPA，%s：%w", hint, err)
}

// Replay an interrupted PUT from byte zero. The same random destination
// bounds partial uploads. Retry install only on an explicit busy rejection.
func uploadAndInstall(ctx context.Context, client Guest, path string, f io.ReaderAt, size int64, notify Update) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		notify("上传 IPA", 0)
		r := &progressReader{reader: io.NewSectionReader(f, 0, size), total: size, update: notify}
		err := client.Upload(ctx, path, r, size)
		r.stop()
		if err == nil {
			break
		}
		if attempt != 0 || !(errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return nil, fmt.Errorf("上传 IPA：%w", err)
		}
		notify("连接中断，重新上传 IPA", -1)
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		notify("在 iOS 客体中安装", -1)
		data, err := client.RPC(ctx, "apps.install", map[string]string{"path": path})
		if err == nil {
			return data, nil
		}
		code := rejectionCode(err)
		if attempt != 0 || (code != "MIInstallerBusy" && code != "ApplicationInstallationInProgress" && code != "MobileInstallationBusy") {
			return nil, installDiagnostic(err)
		}
		notify("等待 iOS 安装服务空闲", -1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
