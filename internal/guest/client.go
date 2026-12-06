// Package guest implements the vphoned protocol independently of the launcher UI.
package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxReplyBytes       = 4 << 20
	maxOperationTimeout = 10 * time.Minute
)

type Client struct {
	http      *http.Client
	transport *http.Transport
	base      string
	sequence  atomic.Uint64
}

// NewWithDialer uses a daemon-owned local transport, such as a native userspace
// vsock stream. Callers must bind it to one VM before exposing the bridge.
func NewWithDialer(dial func(context.Context, string, string) (net.Conn, error)) *Client {
	t := &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10, MaxConnsPerHost: 1, ForceAttemptHTTP2: false, DialContext: dial}
	h := &http.Client{Transport: t, Timeout: maxOperationTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{http: h, transport: t, base: "http://localhost"}
}

func DefaultEndpoint() string {
	if runtime.GOOS == "linux" {
		return "vsock://3:1339"
	}
	return "http://127.0.0.1:1339"
}

func New(endpoint string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("无效的客体地址：%w", err)
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("客体地址不能带认证、路径、查询或 fragment")
	}
	t := &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, MaxConnsPerHost: 1, ForceAttemptHTTP2: false}
	base := ""
	switch u.Scheme {
	case "http":
		host := u.Hostname()
		if host != "localhost" {
			ip := net.ParseIP(host)
			if ip == nil || !ip.IsLoopback() {
				return nil, errors.New("HTTP 客体地址只允许 localhost 或回环 IP；请显式建立本地转发")
			}
		}
		if u.Port() == "" {
			return nil, errors.New("HTTP 客体地址必须包含明确端口")
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, errors.New("无效的 HTTP 端口")
		}
		if host == "localhost" {
			host = "127.0.0.1"
		}
		base = "http://" + net.JoinHostPort(host, strconv.FormatUint(port, 10))
		t.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	case "vsock":
		cid, err := strconv.ParseUint(u.Hostname(), 10, 32)
		if err != nil || cid < 3 || cid >= 1<<32-1 {
			return nil, errors.New("vsock CID 必须是 3 到 4294967294 的整数")
		}
		port, err := strconv.ParseUint(u.Port(), 10, 32)
		if err != nil || port == 0 || port >= 1<<32-1 {
			return nil, errors.New("无效的 vsock 端口")
		}
		t.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return dialVSock(ctx, uint32(cid), uint32(port))
		}
		base = "http://localhost"
	default:
		return nil, errors.New("客体地址应为 vsock://CID:PORT 或 http://127.0.0.1:PORT")
	}
	h := &http.Client{Transport: t, Timeout: maxOperationTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{http: h, transport: t, base: base}, nil
}

func (c *Client) Close() { c.transport.CloseIdleConnections() }

func (c *Client) withHeaderTimeout(timeout time.Duration) *Client {
	transport := c.transport.Clone()
	transport.ResponseHeaderTimeout = timeout
	httpClient := *c.http
	httpClient.Transport = transport
	return &Client{http: &httpClient, transport: transport, base: c.base}
}

func (c *Client) request(ctx context.Context, method, path, contentType string, body io.Reader, size int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("客体请求失败：%w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取客体响应：%w", err)
	}
	if len(data) > maxReplyBytes {
		return nil, errors.New("客体响应超过 4 MiB 上限")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("客体返回 HTTP %d：%s", resp.StatusCode, limited(data, 1024))
	}
	return data, nil
}

func limited(data []byte, n int) string {
	if len(data) > n {
		data = data[:n]
	}
	return strings.TrimSpace(string(data))
}

func (c *Client) Health(ctx context.Context) (json.RawMessage, error) {
	data, err := c.request(ctx, http.MethodGet, "/v1/health", "", nil, 0)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || len(object) == 0 {
		return nil, errors.New("客体健康检查没有返回有效 JSON 对象")
	}
	if value, ok := object["error"]; ok && string(value) != "null" {
		return nil, fmt.Errorf("客体健康检查失败：%s", limited(value, 1024))
	}
	if value, ok := object["ok"]; ok && string(value) == "false" {
		return nil, errors.New("客体报告未就绪")
	}
	if value, ok := object["status"]; ok {
		var status string
		if json.Unmarshal(value, &status) != nil || status != "ok" {
			return nil, errors.New("客体健康检查未报告 status=ok")
		}
	} else if value, ok := object["ok"]; !ok || string(value) != "true" {
		return nil, errors.New("客体健康检查缺少明确的成功状态")
	}
	return json.RawMessage(data), nil
}

func (c *Client) Upload(ctx context.Context, guestPath string, r io.Reader, size int64) error {
	_, err := c.request(ctx, http.MethodPut, "/v1/files/content?"+url.Values{"path": {guestPath}}.Encode(), "application/octet-stream", r, size)
	return err
}

func (c *Client) RPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.sequence.Add(1)
	body, err := json.Marshal(struct {
		Method string `json:"method"`
		Params any    `json:"params"`
		ID     uint64 `json:"id"`
	}{method, params, id})
	if err != nil {
		return nil, err
	}
	requestClient := c
	if method == "apps.install" || method == "apps.launch" {
		// A cold install or launch can take longer than the ordinary header
		// timeout. The caller's deadline and total HTTP limit still apply.
		requestClient = c.withHeaderTimeout(maxOperationTimeout)
		defer requestClient.Close()
	}
	data, err := requestClient.request(ctx, http.MethodPost, "/v1/rpc", "application/json", bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, err
	}
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, fmt.Errorf("%s 返回无效 JSON：%w", method, err)
	}
	if e, ok := reply["error"]; ok && string(e) != "null" {
		return nil, fmt.Errorf("%s 失败：%s", method, limited(e, 1024))
	}
	if replyID, ok := reply["id"]; ok {
		var value uint64
		if err := json.Unmarshal(replyID, &value); err != nil || value != id {
			return nil, fmt.Errorf("%s 返回的 RPC id 不匹配", method)
		}
	}
	result, ok := reply["result"]
	if !ok {
		return nil, fmt.Errorf("%s 响应缺少 result，不能确认操作成功", method)
	}
	return result, nil
}
