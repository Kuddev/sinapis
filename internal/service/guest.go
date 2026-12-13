package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/workflow"
)

const (
	guestOperationTimeout  = 10 * time.Minute
	guestInspectionTimeout = 2 * time.Minute
)

func (s *Service) guest(ctx context.Context, request uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	if request.Action == "ipa.inspect" || request.Action == "inspect" {
		info, err := ipa.InspectContext(ctx, request.Path)
		if err != nil {
			return uiapi.Event{}, err
		}
		if err := ctx.Err(); err != nil {
			return uiapi.Event{}, err
		}
		data, _ := json.Marshal(struct {
			ipa.Info
			Plan ipa.CompatibilityPlan `json:"compatibility_plan"`
		}{info, info.Compatibility(ipa.Device{})})
		return uiapi.Event{ResultJSON: data, Stage: "IPA 检查通过", Detail: string(data), BundleID: info.BundleID, Total: info.Bytes}, nil
	}
	endpoint, err := s.endpoint(ctx, request)
	if err != nil {
		return uiapi.Event{}, err
	}
	client, err := guest.New(endpoint)
	if err != nil {
		return uiapi.Event{}, err
	}
	defer client.Close()
	switch request.Action {
	case "apps.list":
		ctx, cancel := context.WithTimeout(ctx, guestInspectionTimeout)
		defer cancel()
		var apps []uiapi.App
		cursor := ""
		seen := map[string]bool{}
		for page := 0; page < 10; page++ {
			result, err := client.Apps(ctx, "user", cursor, 200)
			if err != nil {
				return uiapi.Event{}, err
			}
			for _, app := range result.Apps {
				apps = append(apps, uiapi.App{BundleID: app.BundleID, Name: app.Name, Version: app.Version, State: app.State})
			}
			if !result.Truncated {
				break
			}
			if seen[result.NextCursor] || page == 9 {
				return uiapi.Event{}, errors.New("应用列表分页超出上限")
			}
			seen[result.NextCursor] = true
			cursor = result.NextCursor
		}
		s.mu.Lock()
		snapshot := cloneSnapshot(s.last)
		s.mu.Unlock()
		found := false
		for i := range snapshot.Devices {
			if snapshot.Devices[i].ID == request.ID {
				snapshot.Devices[i].Apps = apps
				found = true
				break
			}
		}
		if !found {
			return uiapi.Event{}, errors.New("应用列表对应的设备已不在资料库中")
		}
		snapshot = s.remember(snapshot)
		return uiapi.Event{Snapshot: &snapshot, Stage: "应用列表已更新"}, nil
	case "guest.health", "connect":
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		reply, err := client.Health(ctx)
		if err != nil {
			return uiapi.Event{}, err
		}
		return uiapi.Event{ResultJSON: reply, Stage: "客体代理已连接", Detail: string(reply)}, nil
	case "input.type":
		if err := client.TypeText(ctx, request.Text); err != nil {
			return uiapi.Event{}, err
		}
		return uiapi.Event{Stage: "文本已注入", Detail: fmt.Sprintf("已发送 %d 字节 UTF-8 文本", len(request.Text))}, nil
	case "device.screenshot":
		if !filepath.IsAbs(request.Path) || filepath.Base(request.Path) == "." || filepath.Base(request.Path) == string(filepath.Separator) || !strings.EqualFold(filepath.Ext(request.Path), ".png") {
			return uiapi.Event{}, errors.New("截图目标必须是 .png 绝对文件路径")
		}
		maxDimension := request.MaxDimension
		if maxDimension == 0 {
			maxDimension = 4096
		}
		ctx, cancel := context.WithTimeout(ctx, guestInspectionTimeout)
		defer cancel()
		shot, err := client.Screenshot(ctx, maxDimension)
		if err != nil {
			return uiapi.Event{}, err
		}
		image, err := jpeg.Decode(bytes.NewReader(shot.Data))
		if err != nil {
			return uiapi.Event{}, fmt.Errorf("解码客体截图：%w", err)
		}
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, image); err != nil {
			return uiapi.Event{}, fmt.Errorf("编码 PNG 截图：%w", err)
		}
		if err := writeScreenshot(request.Path, encoded.Bytes()); err != nil {
			return uiapi.Event{}, err
		}
		data, _ := json.Marshal(map[string]any{"path": request.Path, "width": shot.Width, "height": shot.Height, "format": "png", "bytes": encoded.Len()})
		return uiapi.Event{ResultJSON: data, Stage: "截图已保存", Detail: request.Path}, nil
	case "ipa.install", "install":
		ctx, cancel := context.WithTimeout(ctx, guestOperationTimeout)
		defer cancel()
		// Only the daemon operator can select an executable. Never resolve a
		// signer from a remote install request or a guest error message.
		fallback := ipa.Options{Signer: os.Getenv("SINAPIS_IPA_FALLBACK_SIGNER")}
		vmID := s.installVMID(request.ID, endpoint)
		result, err := workflow.InstallWithFallback(ctx, client, request.Path, request.Launch, fallback, func(stage string, progress float32, bundleID string, size int64) {
			if emit == nil {
				return
			}
			event := uiapi.Event{Stage: stage, BundleID: bundleID}
			if progress >= 0 {
				event.Total, event.Bytes = size, int64(float64(progress)*float64(size))
			}
			emit(event)
		})
		event := uiapi.Event{Installed: result.Installed, Launched: result.Launched, Frontmost: result.FrontmostVerified,
			BundleID: result.App.BundleID, Total: result.App.Bytes, Detail: result.Warning}
		event.IPASigningFallback = s.recordSigningFallback(vmID, result, err)
		if event.IPASigningFallback != nil {
			// Apply the same name budget to the legacy JSON so a large archive
			// cannot crowd the structured result out of the response.
			if a := event.IPASigningFallback; a.Truncated {
				result.Prepared.Entitlements = nil
				result.Prepared.Plan = ipa.CompatibilityPlan{}
				for _, c := range a.EntitlementChanges {
					result.Prepared.Entitlements = append(result.Prepared.Entitlements, ipa.EntitlementChange(c))
				}
			}
			event.ResultJSON, _ = json.Marshal(struct {
				BundleID  string                    `json:"bundle_id"`
				Installed bool                      `json:"installed"`
				Launched  bool                      `json:"launched"`
				Frontmost bool                      `json:"frontmost_verified"`
				Warning   string                    `json:"warning,omitempty"`
				Prepared  *ipa.Prepared             `json:"prepared,omitempty"`
				Fallback  *uiapi.IPASigningFallback `json:"ipa_signing_fallback"`
			}{event.BundleID, event.Installed, event.Launched, event.Frontmost, event.Detail, result.Prepared, event.IPASigningFallback})
		}
		if event.IPASigningFallback == nil && result.Plan != nil && (len(result.Plan.Blockers) > 0 || len(result.Plan.Repairs) > 0) {
			event.ResultJSON, _ = json.Marshal(struct {
				BundleID  string                 `json:"bundle_id"`
				Installed bool                   `json:"installed"`
				Launched  bool                   `json:"launched"`
				Frontmost bool                   `json:"frontmost_verified"`
				Warning   string                 `json:"warning,omitempty"`
				Plan      *ipa.CompatibilityPlan `json:"compatibility_plan"`
			}{event.BundleID, event.Installed, event.Launched, event.Frontmost, event.Detail, result.Plan})
		}
		if result.Installed {
			event.Stage = "应用已安装"
		}
		if result.Launched {
			event.Stage = "应用进程已启动"
		}
		if result.FrontmostVerified {
			event.Stage = "应用已启动并显示"
		}
		return event, err
	default:
		bundleID := request.ID
		if !ipa.ValidBundleID(bundleID) {
			return uiapi.Event{}, errors.New("启动应用需要有效的 bundle ID")
		}
		// Cold launches under translation use the operation budget; a shorter
		// caller deadline (including the CLI timeout) still takes precedence.
		ctx, cancel := context.WithTimeout(ctx, guestOperationTimeout)
		defer cancel()
		result, err := client.Launch(ctx, bundleID)
		event := uiapi.Event{Launched: result.Started(), Frontmost: result.FrontmostVerified,
			BundleID: bundleID, Detail: result.Warning}
		if result.Started() {
			event.Stage = "应用进程已启动"
		}
		if result.FrontmostVerified {
			event.Stage = "应用已启动并显示"
		}
		return event, err
	}
}

func writeScreenshot(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("创建截图目录：%w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sinapis-screenshot-*.png")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("写入截图：%w", err)
	}
	return nil
}

func (s *Service) endpoint(ctx context.Context, request uiapi.Request) (string, error) {
	if request.Endpoint != "" {
		return request.Endpoint, nil
	}
	if request.Action == "app.launch" || request.Action == "launch" || request.ID == "" {
		return guest.DefaultEndpoint(), nil
	}
	snapshot, err := s.Load(ctx)
	if err != nil {
		return "", err
	}
	for _, device := range snapshot.Devices {
		if device.ID == request.ID {
			if device.Endpoint == "" {
				return "", errors.New("设备尚未提供客体代理地址")
			}
			return device.Endpoint, nil
		}
	}
	return "", fmt.Errorf("找不到设备 %q；请刷新资料库后重试", request.ID)
}
