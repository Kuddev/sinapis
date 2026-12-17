package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// MonitorState is QEMU's run state. Paused keeps the process and its guest RAM
// alive; it is not a persistent snapshot and does not survive process exit.
type MonitorState struct {
	Status  string `json:"status"`
	Running bool   `json:"running"`
}

type monitor struct {
	conn             net.Conn
	decoder          *json.Decoder
	encoder          *json.Encoder
	sequence         uint64
	stopCancellation func() bool
}

func monitorAddress(endpoint string) (network, address string, err error) {
	if !strings.Contains(endpoint, "://") {
		if endpoint == "" {
			return "", "", errors.New("QMP 地址为空")
		}
		return "unix", endpoint, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", "", err
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", "", errors.New("QMP 地址不能包含认证、查询或 fragment")
	}
	if u.Scheme == "unix" && u.Host == "" && u.Path != "" {
		return "unix", u.Path, nil
	}
	if u.Scheme != "tcp" || u.Path != "" {
		return "", "", errors.New("QMP 地址应为 Unix socket 或显式 TCP 回环地址")
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if ip == nil || !ip.IsLoopback() || err != nil || port == 0 {
		return "", "", errors.New("QMP TCP 仅允许带明确端口的回环 IP")
	}
	return "tcp", net.JoinHostPort(ip.String(), strconv.FormatUint(port, 10)), nil
}

func openMonitor(ctx context.Context, endpoint string) (*monitor, error) {
	network, address, err := monitorAddress(endpoint)
	if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, err
	}
	m := &monitor{conn: conn, decoder: json.NewDecoder(bufio.NewReader(io.LimitReader(conn, 2<<20))), encoder: json.NewEncoder(conn)}
	m.stopCancellation = context.AfterFunc(ctx, func() { conn.Close() })
	var greeting map[string]json.RawMessage
	if err := m.decoder.Decode(&greeting); err != nil {
		m.close()
		return nil, err
	}
	if raw, ok := greeting["QMP"]; !ok || len(raw) == 0 || raw[0] != '{' {
		m.close()
		return nil, errors.New("控制通道没有返回 QMP greeting")
	}
	if _, err := m.call("qmp_capabilities"); err != nil {
		m.close()
		return nil, err
	}
	return m, nil
}

func (m *monitor) close() { m.stopCancellation(); m.conn.Close() }

func (m *monitor) call(command string) (json.RawMessage, error) {
	return m.callWithArgs(command, nil)
}

func (m *monitor) callWithArgs(command string, arguments any) (json.RawMessage, error) {
	m.sequence++
	req := map[string]any{"execute": command, "id": m.sequence}
	if arguments != nil {
		req["arguments"] = arguments
	}
	if err := m.encoder.Encode(req); err != nil {
		return nil, err
	}
	for i := 0; i < 128; i++ {
		var reply struct {
			ID     *uint64         `json:"id"`
			Result json.RawMessage `json:"return"`
			Error  json.RawMessage `json:"error"`
			Event  string          `json:"event"`
		}
		if err := m.decoder.Decode(&reply); err != nil {
			return nil, err
		}
		if reply.Event != "" {
			continue
		}
		if reply.ID == nil || *reply.ID != m.sequence {
			return nil, errors.New("QMP 响应 ID 不匹配")
		}
		if len(reply.Error) > 0 && string(reply.Error) != "null" {
			return nil, fmt.Errorf("QMP %s：%s", command, reply.Error)
		}
		if len(reply.Result) == 0 {
			return nil, fmt.Errorf("QMP %s 缺少结果", command)
		}
		return reply.Result, nil
	}
	return nil, errors.New("QMP 事件数量超出单次操作上限")
}

func (m *monitor) state() (MonitorState, error) {
	data, err := m.call("query-status")
	if err != nil {
		return MonitorState{}, err
	}
	var wire struct {
		Status  string `json:"status"`
		Running *bool  `json:"running"`
	}
	if err := json.Unmarshal(data, &wire); err != nil || wire.Status == "" || wire.Running == nil {
		return MonitorState{}, errors.New("QMP 没有返回完整运行状态")
	}
	if (wire.Status == "running") != *wire.Running {
		return MonitorState{}, errors.New("QMP 运行状态与 running 标记不一致")
	}
	return MonitorState{Status: wire.Status, Running: *wire.Running}, nil
}

func QueryState(ctx context.Context, endpoint string) (state MonitorState, err error) {
	m, err := openMonitor(ctx, endpoint)
	if err != nil {
		return state, monitorError(ctx, err)
	}
	defer m.close()
	state, err = m.state()
	return state, monitorError(ctx, err)
}

// CanResetVSock 只信任当前设备的明确许可。旧引擎没有该属性，
// 也不能安全调用旧版的 x-query-virtio-status 查询 vsock。
func CanResetVSock(ctx context.Context, endpoint string) bool {
	allowed, _ := vsockProperty(ctx, endpoint, "can-reset-transport")
	return allowed
}

// VSockCanReceive 区分旧引擎不支持查询和客体尚未投放接收缓冲。
func VSockCanReceive(ctx context.Context, endpoint string) (ready, known bool) {
	return vsockProperty(ctx, endpoint, "can-receive-packet")
}

func vsockProperty(ctx context.Context, endpoint, property string) (value, known bool) {
	m, err := openMonitor(ctx, endpoint)
	if err != nil {
		return false, false
	}
	defer m.close()
	data, err := m.call("x-query-virtio")
	var devices []struct{ Name, Path string }
	if err != nil || json.Unmarshal(data, &devices) != nil {
		return false, false
	}
	// QEMU 按 virtio 设备 ID 命名，用户态 vsock 也使用 vhost-vsock。
	var path string
	for _, device := range devices {
		if device.Name == "vhost-vsock" {
			if path != "" || !strings.HasPrefix(device.Path, "/machine/") {
				return false, false
			}
			path = device.Path
		}
	}
	if path == "" {
		return false, false
	}
	data, err = m.callWithArgs("qom-get", map[string]string{"path": path, "property": property})
	if err != nil {
		return false, false
	}
	switch string(data) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// Quit closes a temporary recovery engine and flushes its block devices. Normal
// VM shutdown continues to use the guest shutdown operation.
func Quit(ctx context.Context, endpoint string) error {
	m, err := openMonitor(ctx, endpoint)
	if err != nil {
		return monitorError(ctx, err)
	}
	defer m.close()
	_, err = m.call("quit")
	return monitorError(ctx, err)
}

func Pause(ctx context.Context, endpoint string) (MonitorState, error) {
	return changeRunState(ctx, endpoint, false)
}
func Resume(ctx context.Context, endpoint string) (MonitorState, error) {
	return changeRunState(ctx, endpoint, true)
}

func changeRunState(ctx context.Context, endpoint string, running bool) (state MonitorState, err error) {
	m, err := openMonitor(ctx, endpoint)
	if err != nil {
		return state, monitorError(ctx, err)
	}
	defer m.close()
	state, err = m.state()
	if err != nil {
		return state, monitorError(ctx, err)
	}
	want, command := "paused", "stop"
	if running {
		want, command = "running", "cont"
	}
	if state.Status == want {
		return state, nil
	}
	if state.Status != "running" && state.Status != "paused" {
		return state, fmt.Errorf("QEMU 当前状态 %s 不支持此暂停/恢复操作", state.Status)
	}
	if _, err = m.call(command); err != nil {
		return state, monitorError(ctx, err)
	}
	for i := 0; i < 50; i++ {
		state, err = m.state()
		if err != nil {
			return state, monitorError(ctx, err)
		}
		if state.Status == want {
			return state, nil
		}
		if state.Status != "running" && state.Status != "paused" {
			return state, fmt.Errorf("QEMU 切换后进入 %s 状态", state.Status)
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return state, ctx.Err()
		case <-timer.C:
		}
	}
	return state, fmt.Errorf("QEMU 未确认进入 %s 状态", want)
}

func monitorError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if cause := ctx.Err(); cause != nil {
		return cause
	}
	// The socket and context have independent timers for the same deadline.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) && errors.Is(err, os.ErrDeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}
