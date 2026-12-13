package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Kuddev/sinapis/internal/agentproto"
)

// AgentClient owns a single negotiated session, including its notification queue.
type AgentClient struct{ *agentproto.Session }

// ConnectAgent takes ownership of a daemon-provided stream even on handshake failure.
func ConnectAgent(ctx context.Context, conn net.Conn, expectedOS, token string) (*AgentClient, error) {
	s, err := agentproto.Connect(ctx, conn, token)
	if err != nil {
		return nil, err
	}
	if got := s.Handshake().Os; got != expectedOS {
		s.Close()
		return nil, fmt.Errorf("客体代理报告系统 %q，期望 %q", got, expectedOS)
	}
	return &AgentClient{s}, nil
}

// DialAgent uses native vsock or an authenticated HTTP/1.1 upgrade on loopback.
func DialAgent(ctx context.Context, endpoint, expectedOS, token string) (*AgentClient, error) {
	ep, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var conn net.Conn
	if ep.cid != 0 {
		conn, err = dialVSock(ctx, ep.cid, ep.port)
	} else {
		conn, err = upgradeAgent(ctx, ep.address, token)
	}
	if err != nil {
		return nil, err
	}
	return ConnectAgent(ctx, conn, expectedOS, token)
}

type upgradedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *upgradedConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

func upgradeAgent(ctx context.Context, address, token string) (net.Conn, error) {
	if token == "" || len(token) > 4096 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return nil, errors.New("回环 HTTP 代理需要有效的访问令牌")
	}
	const protocol = agentproto.Protocol
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/v1/agent", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	fail := func(e error) (net.Conn, error) {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, e
	}
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return fail(err)
	}
	if err = req.Write(conn); err != nil {
		return fail(err)
	}
	limit := &io.LimitedReader{R: conn, N: 64 << 10}
	reader := bufio.NewReader(limit)
	res, err := http.ReadResponse(reader, req)
	if err != nil {
		return fail(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(res.Header.Get("Connection"), "Upgrade") || res.Header.Get("Upgrade") != protocol {
		return fail(fmt.Errorf("客体代理未升级到 %s (HTTP %d)", protocol, res.StatusCode))
	}
	// The handshake may already be buffered behind the header terminator.
	limit.N = math.MaxInt64
	if err = conn.SetDeadline(time.Time{}); err != nil {
		return fail(err)
	}
	if !stop() {
		return fail(context.Canceled)
	}
	return &upgradedConn{conn, reader}, nil
}

func (c *AgentClient) Health(ctx context.Context) error {
	reply, err := c.Call(ctx, "health", nil)
	if err == nil && string(reply) != "ok" {
		return errors.New("客体代理未确认健康状态")
	}
	return err
}

func (c *AgentClient) Shutdown(ctx context.Context) error {
	reply, err := c.Call(ctx, "system.shutdown", nil)
	if err == nil && len(reply) != 0 && string(reply) != "ok" {
		return errors.New("客体代理未确认关机请求")
	}
	return err
}

func (c *AgentClient) request(ctx context.Context, method string, req, resp any) error {
	var data []byte
	var err error
	if req != nil {
		data, err = json.Marshal(req)
		if err != nil {
			return err
		}
	}
	data, err = c.Call(ctx, method, data)
	if err != nil {
		return err
	}
	if !utf8.Valid(data) || json.Unmarshal(data, resp) != nil {
		return fmt.Errorf("客体代理 %s 响应格式无效", method)
	}
	return nil
}

type SystemVersion struct {
	Version string `json:"version"`
	Build   string `json:"build,omitempty"`
}

func (c *AgentClient) Version(ctx context.Context) (SystemVersion, error) {
	var v SystemVersion
	if err := c.request(ctx, "system.version", nil, &v); err != nil {
		return SystemVersion{}, err
	}
	if strings.TrimSpace(v.Version) == "" || len(v.Version) > 256 || len(v.Build) > 256 || strings.ContainsAny(v.Version+v.Build, "\r\n\x00") {
		return SystemVersion{}, errors.New("无效的客体版本")
	}
	return v, nil
}

type Resolution struct {
	PixelsPerPoint float32 `json:"pixels_per_point,omitempty"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
}

func (c *AgentClient) Resolution(ctx context.Context) (Resolution, error) {
	var r Resolution
	if err := c.request(ctx, "display.info", nil, &r); err != nil {
		return Resolution{}, err
	}
	if r.Width <= 0 || r.Height <= 0 || r.Width > 65536 || r.Height > 65536 || r.PixelsPerPoint < 0 || r.PixelsPerPoint > 16 {
		return Resolution{}, errors.New("无效的客体分辨率")
	}
	return r, nil
}

// LaunchApp accepts a registered application ID and returns the started PID.
func (c *AgentClient) LaunchApp(ctx context.Context, id string) (int64, error) {
	if id == "" || len(id) > 256 || !utf8.ValidString(id) || strings.TrimSpace(id) != id || strings.ContainsAny(id, "/\\\r\n\x00") {
		return 0, errors.New("无效的应用标识")
	}
	var result struct {
		PID int64 `json:"pid"`
	}
	if err := c.request(ctx, "apps.launch", map[string]string{"id": id}, &result); err != nil {
		return 0, err
	}
	if result.PID <= 0 {
		return 0, errors.New("客体代理未返回应用进程号")
	}
	return result.PID, nil
}
