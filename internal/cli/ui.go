package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uitree"
)

func runIOSUI(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法: sinapis ios ui snapshot|query|click|fill|wait|assert [选项]")
	}
	sub := args[0]
	switch sub {
	case "snapshot", "query", "click", "fill", "wait", "assert":
	default:
		return fmt.Errorf("未知 ios ui 子命令 %q（支持 snapshot|query|click|fill|wait|assert）", sub)
	}

	flags := flag.NewFlagSet("ios ui "+sub, flag.ContinueOnError)
	flags.SetOutput(errOut)

	endpoint := flags.String("endpoint", guest.DefaultEndpoint(), "vphoned vsock 或回环 HTTP 地址")
	timeout := flags.Duration("timeout", 10*time.Second, "操作超时")
	selector := flags.String("selector", "", "Playwright/CSS 风格选择器（如 button:has-text(\"允许\")、#login_btn）")
	role := flags.String("role", "", "按元素角色筛选（如 button、input、text）")
	id := flags.String("id", "", "按 accessibility identifier 筛选")
	text := flags.String("text", "", "匹配文本（query/assert）或输入文本（fill）")
	contains := flags.String("contains", "", "包含文本筛选")
	interactive := flags.Bool("interactive", false, "仅输出可交互元素")
	visible := flags.Bool("visible", false, "仅输出可见元素")
	maxDepth := flags.Int("max-depth", 0, "最大层级深度（0 不限）")
	maxNodes := flags.Int("max-nodes", 250, "最大输出节点数")
	index := flags.Int("index", 0, "匹配多个元素时的序号（默认 0）")
	state := flags.String("state", "visible", "wait 目标状态：visible|attached|hidden|detached")
	expect := flags.String("expect", "exists", "assert 断言：exists|not_exists|visible|enabled|text_equals|text_contains|count")
	count := flags.Int("count", 0, "count 断言的期望数量")
	withDiff := flags.Bool("diff", false, "click 后返回增量 UI diff")

	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("ios ui %s 不接受额外位置参数: %v", sub, flags.Args())
	}
	if *timeout <= 0 {
		return errors.New("--timeout 必须大于 0")
	}
	if *index < 0 || *maxDepth < 0 || *maxNodes < 0 || *count < 0 {
		return errors.New("--index / --max-depth / --max-nodes / --count 不能小于 0")
	}
	if strings.TrimSpace(*selector) != "" {
		if _, err := uitree.ParseSelector(*selector); err != nil {
			return err
		}
	}

	// Validate subcommand-specific arguments BEFORE dialing the guest.
	switch sub {
	case "click":
		if strings.TrimSpace(*selector) == "" && strings.TrimSpace(*role) == "" && strings.TrimSpace(*id) == "" && strings.TrimSpace(*text) == "" && strings.TrimSpace(*contains) == "" {
			return errors.New("click 需要指定 --selector / --role / --id / --text / --contains")
		}
	case "fill":
		if strings.TrimSpace(*selector) == "" && strings.TrimSpace(*role) == "" && strings.TrimSpace(*id) == "" {
			return errors.New("fill 需要指定 --selector / --role / --id")
		}
		if *text == "" {
			return errors.New("fill 需要指定非空 --text")
		}
	case "wait":
		if strings.TrimSpace(*selector) == "" {
			return errors.New("wait 需要指定 --selector")
		}
		switch strings.ToLower(strings.TrimSpace(*state)) {
		case "visible", "attached", "hidden", "detached":
		default:
			return fmt.Errorf("不支持的 --state %q", *state)
		}
	case "assert":
		if strings.TrimSpace(*selector) == "" {
			return errors.New("assert 需要指定 --selector")
		}
		switch strings.ToLower(strings.TrimSpace(*expect)) {
		case "exists", "not_exists", "visible", "enabled", "text_equals", "text_contains", "count":
		default:
			return fmt.Errorf("不支持的 --expect %q", *expect)
		}
	}

	opCtx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	client, err := guest.New(*endpoint)
	if err != nil {
		return err
	}
	defer client.Close()

	fetchTree := func(callCtx context.Context) (*uitree.Snapshot, error) {
		raw, err := client.RPC(callCtx, "ui.tree", map[string]any{})
		if err != nil {
			return nil, err
		}
		return uitree.Parse(raw)
	}

	switch sub {
	case "snapshot":
		snap, err := fetchTree(opCtx)
		if err != nil {
			return err
		}
		filtered, truncated := uitree.FilterNodes(snap, uitree.FormatOptions{
			MaxDepth:        *maxDepth,
			MaxNodes:        *maxNodes,
			InteractiveOnly: *interactive,
			VisibleOnly:     *visible,
		})
		dom := uitree.FormatNodes(snap, filtered, truncated)
		if wantsJSON(ctx) {
			return encode(out, map[string]any{
				"foreground_app": snap.ForegroundApp,
				"total_nodes":    len(snap.Nodes),
				"emitted_nodes":  len(filtered),
				"truncated":      truncated,
				"dom":            dom,
				"nodes":          filtered,
			})
		}
		_, err = io.WriteString(out, dom)
		return err

	case "query":
		snap, err := fetchTree(opCtx)
		if err != nil {
			return err
		}
		q := uitree.Query{
			Selector:        *selector,
			Role:            *role,
			ID:              *id,
			Text:            *text,
			TextContains:    *contains,
			InteractiveOnly: *interactive,
		}
		if *visible {
			v := true
			q.Visible = &v
		}
		matches, err := snap.Find(q)
		if err != nil {
			return err
		}
		if matches == nil {
			matches = []*uitree.Node{}
		}
		return encode(out, map[string]any{"count": len(matches), "matches": matches})

	case "click":
		sess := uitree.NewSession()
		snap, err := fetchTree(opCtx)
		if err != nil {
			return err
		}
		sess.Record(snap)
		matches, err := snap.Find(uitree.Query{Selector: *selector, Role: *role, ID: *id, Text: *text, TextContains: *contains})
		if err != nil {
			return err
		}
		if len(matches) == 0 {
			return fmt.Errorf("未找到匹配元素: selector=%q id=%q text=%q", *selector, *id, *text)
		}
		if *index >= len(matches) {
			return fmt.Errorf("匹配到 %d 个元素，--index %d 越界", len(matches), *index)
		}
		target := matches[*index]
		if target.Bounds.Empty() || !target.Visible {
			return fmt.Errorf("元素 %s (%s) 不可见或边界为空，无法点击", target.Ref, target.Role)
		}
		if !target.Enabled {
			return fmt.Errorf("元素 %s (%s) 已禁用，无法点击", target.Ref, target.Role)
		}
		tapRes, err := client.RPC(opCtx, "input.tap", map[string]any{"x": target.Center.X, "y": target.Center.Y})
		if err != nil {
			return err
		}
		if len(tapRes) == 0 || !json.Valid(tapRes) {
			tapRes = json.RawMessage(`{}`)
		}
		res := map[string]any{"clicked": target, "point": target.Center, "tap": json.RawMessage(tapRes)}
		if *withDiff {
			select {
			case <-opCtx.Done():
				return opCtx.Err()
			case <-time.After(150 * time.Millisecond):
			}
			after, diffErr := fetchTree(opCtx)
			if diffErr != nil {
				res["diff_error"] = diffErr.Error()
			} else {
				res["diff"] = sess.Record(after)
			}
		}
		return encode(out, res)

	case "fill":
		snap, err := fetchTree(opCtx)
		if err != nil {
			return err
		}
		matches, err := snap.Find(uitree.Query{Selector: *selector, Role: *role, ID: *id})
		if err != nil {
			return err
		}
		if len(matches) == 0 {
			return fmt.Errorf("未找到输入元素: selector=%q id=%q", *selector, *id)
		}
		if *index >= len(matches) {
			return fmt.Errorf("匹配到 %d 个元素，--index %d 越界", len(matches), *index)
		}
		target := matches[*index]
		if target.Bounds.Empty() || !target.Visible {
			return fmt.Errorf("元素 %s (%s) 不可见或边界为空，无法聚焦", target.Ref, target.Role)
		}
		if !target.Enabled {
			return fmt.Errorf("元素 %s (%s) 已禁用，无法输入", target.Ref, target.Role)
		}
		if _, err := client.RPC(opCtx, "input.tap", map[string]any{"x": target.Center.X, "y": target.Center.Y}); err != nil {
			return err
		}
		if err := client.TypeText(opCtx, *text); err != nil {
			return err
		}
		return encode(out, map[string]any{"filled": target, "point": target.Center, "text": *text})

	case "wait":
		st := strings.ToLower(strings.TrimSpace(*state))
		start := time.Now()
		for {
			snap, err := fetchTree(opCtx)
			if err != nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return ctx.Err()
				}
				if errors.Is(opCtx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("等待元素 %q (%s) 超时", *selector, st)
				}
				return err
			}
			matches, err := snap.Find(uitree.Query{Selector: *selector})
			if err != nil {
				return err
			}
			ok := false
			var first *uitree.Node
			switch st {
			case "attached":
				ok = len(matches) > 0
				if ok {
					first = matches[0]
				}
			case "visible":
				for _, m := range matches {
					if m.Visible && !m.Bounds.Empty() {
						ok = true
						first = m
						break
					}
				}
			case "detached":
				ok = len(matches) == 0
			case "hidden":
				ok = true
				for _, m := range matches {
					if m.Visible && !m.Bounds.Empty() {
						ok = false
						break
					}
				}
			}
			if ok {
				return encode(out, map[string]any{
					"ok":         true,
					"selector":   *selector,
					"state":      st,
					"elapsed_ms": time.Since(start).Milliseconds(),
					"matched":    first,
				})
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-opCtx.Done():
				return fmt.Errorf("等待元素 %q (%s) 超时", *selector, st)
			case <-time.After(150 * time.Millisecond):
			}
		}

	case "assert":
		snap, err := fetchTree(opCtx)
		if err != nil {
			return err
		}
		matches, err := snap.Find(uitree.Query{Selector: *selector})
		if err != nil {
			return err
		}
		pass := false
		switch strings.ToLower(strings.TrimSpace(*expect)) {
		case "exists":
			pass = len(matches) > 0
		case "not_exists":
			pass = len(matches) == 0
		case "visible":
			for _, m := range matches {
				if m.Visible && !m.Bounds.Empty() {
					pass = true
					break
				}
			}
		case "enabled":
			pass = len(matches) > 0 && matches[0].Enabled
		case "count":
			pass = len(matches) == *count
		case "text_equals":
			pass = len(matches) > 0 && matches[0].DisplayText() == *text
		case "text_contains":
			pass = len(matches) > 0 && strings.Contains(strings.ToLower(matches[0].DisplayText()), strings.ToLower(*text))
		}
		if err := encode(out, map[string]any{
			"pass":        pass,
			"selector":    *selector,
			"expect":      *expect,
			"match_count": len(matches),
		}); err != nil {
			return err
		}
		if !pass {
			return fmt.Errorf("断言失败: selector=%q expect=%q matches=%d", *selector, *expect, len(matches))
		}
		return nil
	}
	return nil
}
