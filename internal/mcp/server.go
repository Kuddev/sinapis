// Package mcp implements a zero-dependency pure-Go Model Context Protocol
// (MCP) JSON-RPC 2.0 stdio server for Sinapis VMs and iOS guests on both
// Windows and Linux.
package mcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/uitree"
	"github.com/Kuddev/sinapis/internal/vm"
)

const (
	ProtocolVersion = "2024-11-05"
	ServerName      = "sinapis-mcp"
	ServerVersion   = "0.1.0"
)

// Backend abstracts daemon, snapshot, and iOS guest operations so the MCP
// server is deterministic to test and portable across Windows and Linux.
type Backend interface {
	ListVMs(ctx context.Context) ([]uiapi.Device, error)
	StartVM(ctx context.Context, id string, force bool) (uiapi.Device, error)
	StopVM(ctx context.Context, id string) (uiapi.Device, error)
	CreateSnapshot(ctx context.Context, vmID, name string) (vm.SnapshotRecord, error)
	ListSnapshots(ctx context.Context, vmID string) ([]vm.SnapshotRecord, error)
	RestoreSnapshot(ctx context.Context, vmID, name string) (vm.SnapshotRecord, error)
	DeleteSnapshot(ctx context.Context, vmID, name string) error

	IOSHealth(ctx context.Context, endpoint string) (json.RawMessage, error)
	IOSApps(ctx context.Context, endpoint, filter, cursor string, limit int) (guest.AppsPage, error)
	IOSInstall(ctx context.Context, endpoint, ipaPath string, launch bool) (map[string]any, error)
	IOSLaunch(ctx context.Context, endpoint, bundleID string) (guest.LaunchResult, error)
	IOSTerminate(ctx context.Context, endpoint, bundleID string) (json.RawMessage, error)
	IOSScreenshot(ctx context.Context, endpoint string, maxDimension int) (guest.Screenshot, error)
	IOSTap(ctx context.Context, endpoint string, x, y float64) (json.RawMessage, error)
	IOSSwipe(ctx context.Context, endpoint string, x1, y1, x2, y2 float64, durationMS int) (json.RawMessage, error)
	IOSType(ctx context.Context, endpoint, text string) error
	IOSLogs(ctx context.Context, endpoint string, opts guest.LogOptions) (json.RawMessage, error)
	IOSCrashes(ctx context.Context, endpoint, bundleID, cursor string, limit int) (json.RawMessage, error)
	IOSUITree(ctx context.Context, endpoint string) (json.RawMessage, error)
}

type Server struct {
	Backend            Backend
	UITreeTimeout      time.Duration
	UITreePollInterval time.Duration

	sessionsMu sync.Mutex
	sessions   map[string]*uitree.Session
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

type toolResult struct {
	Content []contentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

func NewServer(backend Backend) *Server {
	return &Server{
		Backend:       backend,
		UITreeTimeout: 10 * time.Second,
	}
}

// Serve processes newline-delimited JSON-RPC 2.0 MCP messages until EOF or ctx cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	enc := json.NewEncoder(out)

	type lineItem struct {
		text string
		err  error
	}
	lines := make(chan lineItem, 1)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			lines <- lineItem{text: scanner.Text()}
		}
		if err := scanner.Err(); err != nil {
			lines <- lineItem{err: err}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-lines:
			if !ok {
				return nil
			}
			if item.err != nil {
				return item.err
			}
			if len(item.text) == 0 {
				continue
			}
			resp := s.HandleMessage(ctx, []byte(item.text))
			if resp == nil {
				continue
			}
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
}

func (s *Server) HandleMessage(ctx context.Context, raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		}
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32600, Message: "invalid jsonrpc version"},
		}
	}
	// JSON-RPC notification (no id) does not produce a response.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil
	}

	switch req.Method {
	case "initialize":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}
	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": s.Tools()},
		}
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil || call.Name == "" {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}
		}
		res, rpcErr := s.callTool(ctx, call.Name, call.Arguments)
		if rpcErr != nil {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	default:
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) Tools() []toolDefinition {
	obj := func(props map[string]any, required ...string) map[string]any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	epProp := map[string]any{"type": "string", "description": "Guest endpoint (e.g. vsock://3:1339 or http://127.0.0.1:1339). Optional when a single running VM exists."}
	tools := []toolDefinition{
		{Name: "vm_list", Description: "List all Sinapis VMs and their runtime status.", InputSchema: obj(map[string]any{})},
		{Name: "vm_start", Description: "Start a Sinapis VM by ID.", InputSchema: obj(map[string]any{"id": map[string]any{"type": "string"}, "force": map[string]any{"type": "boolean"}}, "id")},
		{Name: "vm_stop", Description: "Gracefully stop a Sinapis VM by ID.", InputSchema: obj(map[string]any{"id": map[string]any{"type": "string"}}, "id")},
		{Name: "vm_snapshot_create", Description: "Create a named snapshot. Running VMs use QMP and stopped VMs use a qcow2 baseline.", InputSchema: obj(map[string]any{"vm_id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}, "vm_id", "name")},
		{Name: "vm_snapshot_list", Description: "List QMP snapshots for a running VM or qcow2 baselines for a stopped VM.", InputSchema: obj(map[string]any{"vm_id": map[string]any{"type": "string"}}, "vm_id")},
		{Name: "vm_snapshot_restore", Description: "Restore a named QMP snapshot on a running VM or a verified baseline on a stopped VM.", InputSchema: obj(map[string]any{"vm_id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}, "vm_id", "name")},
		{Name: "vm_snapshot_delete", Description: "Delete a named snapshot for the VM's current power state.", InputSchema: obj(map[string]any{"vm_id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}, "vm_id", "name")},
		{Name: "ios_health", Description: "Check iOS guest vphoned health.", InputSchema: obj(map[string]any{"endpoint": epProp})},
		{Name: "ios_apps", Description: "List installed or running iOS apps.", InputSchema: obj(map[string]any{"endpoint": epProp, "filter": map[string]any{"type": "string"}, "cursor": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}})},
		{Name: "ios_install", Description: "Upload and install an .ipa on the iOS guest.", InputSchema: obj(map[string]any{"endpoint": epProp, "ipa_path": map[string]any{"type": "string"}, "launch": map[string]any{"type": "boolean"}}, "ipa_path")},
		{Name: "ios_launch", Description: "Launch an iOS app by bundle ID.", InputSchema: obj(map[string]any{"endpoint": epProp, "bundle_id": map[string]any{"type": "string"}}, "bundle_id")},
		{Name: "ios_terminate", Description: "Terminate a running iOS app by bundle ID.", InputSchema: obj(map[string]any{"endpoint": epProp, "bundle_id": map[string]any{"type": "string"}}, "bundle_id")},
		{Name: "ios_screenshot", Description: "Capture a JPEG screenshot of the iOS guest screen.", InputSchema: obj(map[string]any{"endpoint": epProp, "max_dimension": map[string]any{"type": "integer"}})},
		{Name: "ios_tap", Description: "Tap a coordinate on the iOS screen.", InputSchema: obj(map[string]any{"endpoint": epProp, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"}}, "x", "y")},
		{Name: "ios_swipe", Description: "Swipe from (x1, y1) to (x2, y2) on the iOS screen.", InputSchema: obj(map[string]any{"endpoint": epProp, "x1": map[string]any{"type": "number"}, "y1": map[string]any{"type": "number"}, "x2": map[string]any{"type": "number"}, "y2": map[string]any{"type": "number"}, "duration_ms": map[string]any{"type": "integer"}}, "x1", "y1", "x2", "y2")},
		{Name: "ios_type", Description: "Type UTF-8 text into the active iOS input field.", InputSchema: obj(map[string]any{"endpoint": epProp, "text": map[string]any{"type": "string"}}, "text")},
		{Name: "ios_logs", Description: "Collect bounded iOS syslog lines.", InputSchema: obj(map[string]any{"endpoint": epProp, "process": map[string]any{"type": "string"}, "seconds": map[string]any{"type": "number"}, "max_lines": map[string]any{"type": "integer"}, "level": map[string]any{"type": "string"}})},
		{Name: "ios_crashes", Description: "List iOS crash reports.", InputSchema: obj(map[string]any{"endpoint": epProp, "bundle_id": map[string]any{"type": "string"}, "cursor": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}})},
		{Name: "ios_ui_tree", Description: "Query the raw iOS accessibility UI tree; degrades with guidance to ios_screenshot on timeout.", InputSchema: obj(map[string]any{"endpoint": epProp})},
	}
	return append(tools, s.uiToolDefinitions(obj, epProp)...)
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (toolResult, *rpcError) {
	if s.Backend == nil {
		return errorResult("MCP backend is not configured"), nil
	}
	if len(rawArgs) == 0 {
		rawArgs = []byte("{}")
	}

	switch name {
	case "vm_list":
		vms, err := s.Backend.ListVMs(ctx)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(vms), nil

	case "vm_start":
		var a struct {
			ID    string `json:"id"`
			Force bool   `json:"force"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.ID == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "vm_start requires non-empty id"}
		}
		dev, err := s.Backend.StartVM(ctx, a.ID, a.Force)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		s.resetAllUISessions()
		return jsonResult(dev), nil

	case "vm_stop":
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.ID == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "vm_stop requires non-empty id"}
		}
		dev, err := s.Backend.StopVM(ctx, a.ID)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		s.resetAllUISessions()
		return jsonResult(dev), nil

	case "vm_snapshot_create":
		var a struct {
			VMID string `json:"vm_id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.VMID == "" || a.Name == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "vm_snapshot_create requires vm_id and name"}
		}
		rec, err := s.Backend.CreateSnapshot(ctx, a.VMID, a.Name)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(rec), nil

	case "vm_snapshot_list":
		var a struct {
			VMID string `json:"vm_id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.VMID == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "vm_snapshot_list requires vm_id"}
		}
		list, err := s.Backend.ListSnapshots(ctx, a.VMID)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(list), nil

	case "vm_snapshot_restore", "vm_snapshot_delete":
		var a struct {
			VMID string `json:"vm_id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.VMID == "" || a.Name == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "snapshot mutation requires vm_id and name"}
		}
		if name == "vm_snapshot_delete" {
			if err := s.Backend.DeleteSnapshot(ctx, a.VMID, a.Name); err != nil {
				return errorResult(err.Error()), nil
			}
			return jsonResult(map[string]string{"deleted": a.Name}), nil
		}
		rec, err := s.Backend.RestoreSnapshot(ctx, a.VMID, a.Name)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		s.resetAllUISessions()
		return jsonResult(rec), nil

	case "ios_health":
		var a struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		res, err := s.Backend.IOSHealth(ctx, a.Endpoint)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	case "ios_apps":
		var a struct {
			Endpoint string `json:"endpoint"`
			Filter   string `json:"filter"`
			Cursor   string `json:"cursor"`
			Limit    int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if a.Limit <= 0 {
			a.Limit = 100
		}
		res, err := s.Backend.IOSApps(ctx, a.Endpoint, a.Filter, a.Cursor, a.Limit)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(res), nil

	case "ios_install":
		var a struct {
			Endpoint string `json:"endpoint"`
			IPAPath  string `json:"ipa_path"`
			Launch   bool   `json:"launch"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.IPAPath == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_install requires ipa_path"}
		}
		res, err := s.Backend.IOSInstall(ctx, a.Endpoint, a.IPAPath, a.Launch)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(res), nil

	case "ios_launch":
		var a struct {
			Endpoint string `json:"endpoint"`
			BundleID string `json:"bundle_id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.BundleID == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_launch requires bundle_id"}
		}
		res, err := s.Backend.IOSLaunch(ctx, a.Endpoint, a.BundleID)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(res), nil

	case "ios_terminate":
		var a struct {
			Endpoint string `json:"endpoint"`
			BundleID string `json:"bundle_id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.BundleID == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_terminate requires bundle_id"}
		}
		res, err := s.Backend.IOSTerminate(ctx, a.Endpoint, a.BundleID)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	case "ios_screenshot":
		var a struct {
			Endpoint     string `json:"endpoint"`
			MaxDimension int    `json:"max_dimension"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if a.MaxDimension <= 0 {
			a.MaxDimension = 1280
		}
		shot, err := s.Backend.IOSScreenshot(ctx, a.Endpoint, a.MaxDimension)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		mime := shot.MIMEType
		if mime == "" {
			mime = "image/jpeg"
		}
		meta, _ := json.Marshal(map[string]any{
			"mime_type": mime,
			"width":     shot.Width,
			"height":    shot.Height,
			"bytes":     len(shot.Data),
		})
		return toolResult{
			Content: []contentBlock{
				{Type: "text", Text: string(meta)},
				{Type: "image", Data: base64.StdEncoding.EncodeToString(shot.Data), MIMEType: mime},
			},
		}, nil

	case "ios_tap":
		var a struct {
			Endpoint string  `json:"endpoint"`
			X        float64 `json:"x"`
			Y        float64 `json:"y"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		res, err := s.Backend.IOSTap(ctx, a.Endpoint, a.X, a.Y)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	case "ios_swipe":
		var a struct {
			Endpoint   string  `json:"endpoint"`
			X1         float64 `json:"x1"`
			Y1         float64 `json:"y1"`
			X2         float64 `json:"x2"`
			Y2         float64 `json:"y2"`
			DurationMS int     `json:"duration_ms"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if a.DurationMS <= 0 {
			a.DurationMS = 250
		}
		res, err := s.Backend.IOSSwipe(ctx, a.Endpoint, a.X1, a.Y1, a.X2, a.Y2, a.DurationMS)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	case "ios_type":
		var a struct {
			Endpoint string `json:"endpoint"`
			Text     string `json:"text"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || a.Text == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_type requires non-empty text"}
		}
		if err := s.Backend.IOSType(ctx, a.Endpoint, a.Text); err != nil {
			return errorResult(err.Error()), nil
		}
		return jsonResult(map[string]any{"typed": true, "length": len(a.Text)}), nil

	case "ios_logs":
		var a struct {
			Endpoint string  `json:"endpoint"`
			Process  string  `json:"process"`
			Seconds  float64 `json:"seconds"`
			MaxLines int     `json:"max_lines"`
			Level    string  `json:"level"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if a.Seconds <= 0 {
			a.Seconds = 5
		}
		if a.MaxLines <= 0 {
			a.MaxLines = 200
		}
		if a.Level == "" {
			a.Level = "all"
		}
		res, err := s.Backend.IOSLogs(ctx, a.Endpoint, guest.LogOptions{
			Seconds:  a.Seconds,
			MaxLines: a.MaxLines,
			Process:  a.Process,
			Level:    a.Level,
		})
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	case "ios_crashes":
		var a struct {
			Endpoint string `json:"endpoint"`
			BundleID string `json:"bundle_id"`
			Cursor   string `json:"cursor"`
			Limit    int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if a.Limit <= 0 {
			a.Limit = 50
		}
		res, err := s.Backend.IOSCrashes(ctx, a.Endpoint, a.BundleID, a.Cursor, a.Limit)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	case "ios_ui_tree":
		var a struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		timeout := s.UITreeTimeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		treeCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		res, err := s.Backend.IOSUITree(treeCtx, a.Endpoint)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(treeCtx.Err(), context.DeadlineExceeded) {
				payload := map[string]any{
					"error":           "ios_ui_tree timed out waiting for guest accessibility hierarchy",
					"fallback_tool":   "ios_screenshot",
					"recommendation":  "Use ios_screenshot to inspect visual layout and interact via ios_tap / ios_swipe.",
					"timeout_seconds": timeout.Seconds(),
				}
				b, _ := json.Marshal(payload)
				return toolResult{
					Content: []contentBlock{{Type: "text", Text: string(b)}},
					IsError: true,
				}, nil
			}
			return errorResult(err.Error()), nil
		}
		return rawJSONResult(res), nil

	default:
		if res, rpcErr, handled := s.callUITool(ctx, name, rawArgs); handled {
			return res, rpcErr
		}
		return toolResult{}, &rpcError{Code: -32601, Message: fmt.Sprintf("unknown tool: %s", name)}
	}
}

func jsonResult(v any) toolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return errorResult("marshal tool result: " + err.Error())
	}
	return toolResult{Content: []contentBlock{{Type: "text", Text: string(b)}}}
}

func rawJSONResult(raw json.RawMessage) toolResult {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	return toolResult{Content: []contentBlock{{Type: "text", Text: string(raw)}}}
}

func errorResult(msg string) toolResult {
	return toolResult{
		Content: []contentBlock{{Type: "text", Text: msg}},
		IsError: true,
	}
}
