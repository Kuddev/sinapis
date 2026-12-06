package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/workflow"
)

const guestOperationTimeout = 10 * time.Minute

func (s *Service) guest(ctx context.Context, request uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	if request.Action == "ipa.inspect" || request.Action == "inspect" {
		info, err := ipa.Inspect(request.Path)
		if err != nil {
			return uiapi.Event{}, err
		}
		if err := ctx.Err(); err != nil {
			return uiapi.Event{}, err
		}
		data, _ := json.Marshal(info)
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
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
	case "ipa.install", "install":
		ctx, cancel := context.WithTimeout(ctx, guestOperationTimeout)
		defer cancel()
		info, err := ipa.Inspect(request.Path)
		if err != nil {
			return uiapi.Event{}, err
		}
		result, err := workflow.Install(ctx, client, request.Path, request.Launch, func(stage string, progress float32) {
			if emit == nil {
				return
			}
			event := uiapi.Event{Stage: stage, BundleID: info.BundleID}
			if progress >= 0 {
				event.Total, event.Bytes = info.Bytes, int64(float64(progress)*float64(info.Bytes))
			}
			emit(event)
		})
		event := uiapi.Event{Installed: result.Installed, Launched: result.Launched, Frontmost: result.FrontmostVerified,
			BundleID: result.App.BundleID, Total: result.App.Bytes, Detail: result.Warning}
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
