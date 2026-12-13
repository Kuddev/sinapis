package runtimeui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/uitree"
)

func readUITree(ctx context.Context, controller Controller, id string) (uiapi.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	records, err := controller.List(ctx)
	if err != nil {
		return uiapi.Event{}, err
	}
	for _, record := range records {
		if id == "" || record.ID != id {
			continue
		}
		// Older iOS records omit System. Only vphoned implements ui.tree.
		if record.System != "" && record.System != "ios" {
			return uiapi.Event{}, ErrUnsupported
		}
		if record.State != "running" || record.Endpoint == "" {
			return uiapi.Event{}, errors.New("设备尚未提供运行中的客体代理")
		}
		client, err := guest.New(record.Endpoint)
		if err != nil {
			return uiapi.Event{}, err
		}
		defer client.Close()
		raw, err := client.RPC(ctx, "ui.tree", map[string]any{})
		if err != nil {
			return uiapi.Event{}, err
		}
		tree, err := uitree.Parse(raw)
		if err != nil {
			return uiapi.Event{}, fmt.Errorf("解析客体元素树：%w", err)
		}
		dom, count, truncated := uitree.FormatDOM(tree, uitree.FormatOptions{MaxNodes: 250})
		data, err := json.Marshal(map[string]any{"dom": dom, "total_nodes": len(tree.Nodes), "emitted_nodes": count, "truncated": truncated, "foreground_app": tree.ForegroundApp})
		return uiapi.Event{Stage: "元素树已读取", Detail: dom, ResultJSON: data}, err
	}
	return uiapi.Event{}, errors.New("未找到要读取元素树的设备")
}
