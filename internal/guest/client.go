// Package guest implements native agent v1 and vphoned clients independently of the launcher UI.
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
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxReplyBytes       = 4 << 20
	maxOperationTimeout = 10 * time.Minute
	touchIdleTimeout    = 5 * time.Second
)

type Client struct {
	http        *http.Client
	transport   *http.Transport
	touchMu     sync.Mutex
	touch       *Client
	touchClosed bool
	base        string
	sequence    atomic.Uint64
	edgeTouch   atomic.Bool
	isTouch     bool
}

func touchKeepAliveEnabled() bool {
	return strings.TrimSpace(os.Getenv("SINAPIS_TOUCH_KEEPALIVE")) == "1"
}

func newClient(t *http.Transport, base string) *Client {
	h := &http.Client{Transport: t, Timeout: maxOperationTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{
		http:      h,
		transport: t,
		base:      base,
	}
}

// NewWithDialer uses a daemon-owned local transport, such as a native userspace
// vsock stream. Callers must bind it to one VM before exposing the bridge.
func NewWithDialer(dial func(context.Context, string, string) (net.Conn, error)) *Client {
	t := &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10, MaxConnsPerHost: 1, ForceAttemptHTTP2: false}
	// net/http detaches dials from request deadlines. Bound the vsock
	// handshake separately from the much longer guest operation.
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return dial(ctx, network, addr)
	}
	return newClient(t, "http://localhost")
}

func DefaultEndpoint() string {
	if runtime.GOOS == "linux" {
		return "vsock://3:1339"
	}
	return "http://127.0.0.1:1339"
}

type guestEndpoint struct {
	address   string
	cid, port uint32
}

func parseEndpoint(endpoint string) (*guestEndpoint, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("无效的客体地址：%w", err)
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("客体地址不能带认证、路径、查询或 fragment")
	}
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
		return &guestEndpoint{address: net.JoinHostPort(host, strconv.FormatUint(port, 10))}, nil
	case "vsock":
		cid, err := strconv.ParseUint(u.Hostname(), 10, 32)
		if err != nil || cid < 3 || cid >= 1<<32-1 {
			return nil, errors.New("vsock CID 必须是 3 到 4294967294 的整数")
		}
		port, err := strconv.ParseUint(u.Port(), 10, 32)
		if err != nil || port == 0 || port >= 1<<32-1 {
			return nil, errors.New("无效的 vsock 端口")
		}
		return &guestEndpoint{cid: uint32(cid), port: uint32(port)}, nil
	default:
		return nil, errors.New("客体地址应为 vsock://CID:PORT 或 http://127.0.0.1:PORT")
	}
}

func New(endpoint string) (*Client, error) {
	ep, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	t := &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, MaxConnsPerHost: 1, ForceAttemptHTTP2: false}
	base := "http://" + ep.address
	if ep.cid == 0 {
		t.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	} else {
		t.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return dialVSock(ctx, ep.cid, ep.port)
		}
		base = "http://localhost"
	}
	return newClient(t, base), nil
}

func (c *Client) Close() {
	c.touchMu.Lock()
	c.touchClosed = true
	touch := c.touch
	c.touch = nil
	c.touchMu.Unlock()
	if touch != nil {
		touch.Close()
	}
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

func (c *Client) touchClient() (*Client, error) {
	if c.transport == nil || c.http == nil {
		return c, nil
	}
	c.touchMu.Lock()
	defer c.touchMu.Unlock()
	if c.touchClosed {
		return nil, errors.New("客体客户端已关闭")
	}
	if c.touch != nil {
		return c.touch, nil
	}
	touchTransport := c.transport.Clone()
	touchTransport.MaxConnsPerHost = 1
	touchTransport.ForceAttemptHTTP2 = false
	if touchKeepAliveEnabled() {
		touchTransport.DisableKeepAlives = false
		touchTransport.MaxIdleConns = 1
		touchTransport.MaxIdleConnsPerHost = 1
		touchTransport.IdleConnTimeout = touchIdleTimeout
	} else {
		touchTransport.DisableKeepAlives = true
	}
	touchHTTP := *c.http
	touchHTTP.Transport = touchTransport
	c.touch = &Client{
		http:      &touchHTTP,
		transport: touchTransport,
		base:      c.base,
		isTouch:   true,
	}
	return c.touch, nil
}

func (c *Client) withHeaderTimeout(timeout time.Duration) *Client {
	transport := c.transport.Clone()
	transport.ResponseHeaderTimeout = timeout
	httpClient := *c.http
	httpClient.Transport = transport
	return &Client{http: &httpClient, transport: transport, base: c.base}
}

type httpStatusError struct {
	code int
	error
}

func (c *Client) request(ctx context.Context, method, path, contentType string, body io.Reader, size int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	if c.isTouch {
		// Never let net/http silently replay a touch RPC on an ambiguous
		// transport error or slow ACK.
		req.GetBody = nil
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	launch, _ := ctx.Value(launchRequestKey{}).(*LaunchTiming)
	if launch != nil {
		req.Header.Set(bridgeTimingHeader, "1")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil || c.isTouch {
			// Discard detached dials or broken sockets before the next request
			// queues behind the single per-guest connection slot.
			c.http.CloseIdleConnections()
		}
		return nil, fmt.Errorf("客体请求失败：%w", err)
	}
	defer resp.Body.Close()
	if launch != nil {
		launch.Bridge = parseBridgeTiming(resp.Header.Get(bridgeTimingHeader))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取客体响应：%w", err)
	}
	if len(data) > maxReplyBytes {
		return nil, errors.New("客体响应超过 4 MiB 上限")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := &httpStatusError{resp.StatusCode, fmt.Errorf("客体返回 HTTP %d：%s", resp.StatusCode, limited(data, 1024))}
		if path == appDeviceReportPath && resp.StatusCode == http.StatusServiceUnavailable && len(data) <= 4096 {
			return data, err
		}
		// APIWire returns RPC errors as HTTP 400. Keep small envelopes for
		// callers that can distinguish a rejection from a lost reply by ID.
		if path == "/v1/rpc" && resp.StatusCode == http.StatusBadRequest && len(data) <= 4096 {
			return data, err
		}
		return nil, err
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
	return c.decodeHealthReport(data, true)
}

func (c *Client) decodeHealthReport(data []byte, updateCapabilities bool) (json.RawMessage, error) {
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
	if updateCapabilities {
		var caps []string
		c.edgeTouch.Store(json.Unmarshal(object["capabilities"], &caps) == nil && slices.Contains(caps, "touch_edge"))
	}
	return json.RawMessage(data), nil
}

func fileEndpoint(path string) string {
	// Foundation's URLComponents treats '+' as a literal, not a space.
	return "/v1/files/content?path=" + strings.ReplaceAll(url.QueryEscape(path), "+", "%20")
}

func (c *Client) Upload(ctx context.Context, guestPath string, r io.Reader, size int64) error {
	if r == nil || size < 0 || !strings.HasPrefix(guestPath, "/") || strings.ContainsRune(guestPath, 0) {
		return errors.New("无效的客体上传路径、来源或长度")
	}
	// The local bridge can buffer the tail of the upload well before
	// the guest drains it and acknowledges the final disk write.
	uploader := c
	if c.transport != nil && c.transport.ResponseHeaderTimeout < maxOperationTimeout {
		uploader = c.withHeaderTimeout(maxOperationTimeout)
		defer uploader.Close()
	}
	data, err := uploader.request(ctx, http.MethodPut, fileEndpoint(guestPath), "application/octet-stream", r, size)
	if err != nil {
		return err
	}
	var reply struct {
		OK     *bool
		Result json.RawMessage
		Error  json.RawMessage
	}
	if json.Unmarshal(data, &reply) != nil || reply.OK != nil && !*reply.OK || len(reply.Error) > 0 && string(reply.Error) != "null" {
		return errors.New("客体未确认文件写入")
	}
	// Older adapters only send an explicit positive acknowledgement.
	if reply.Result == nil && reply.OK != nil && *reply.OK {
		return nil
	}
	var receipt struct {
		Path string
		Size *int64
	}
	if json.Unmarshal(reply.Result, &receipt) != nil || receipt.Path != guestPath || receipt.Size == nil || *receipt.Size != size {
		return errors.New("客体上传回执的目标路径或字节数与请求不符")
	}
	return nil
}

// RPCRejection is a negative acknowledgement for this request. Transport
// failures and ambiguous replies cannot establish a rejected operation.
type RPCRejection struct {
	Method, Code, Message string
}

func (e *RPCRejection) Error() string {
	return fmt.Sprintf("%s 失败：%s", e.Method, e.Message)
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
	// DataMigration, screen capture, app enumeration and log collection
	// can all delay headers long after health checks have started working.
	var timeout time.Duration
	switch method {
	case "apps.install", "apps.launch":
		timeout = maxOperationTimeout
	case "device.info", "device.screen":
		timeout = deviceReadTimeout
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > timeout {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
	case "setup.status", "setup.skip", "screen.unlock", "screen.screenshot",
		"apps.foreground", "apps.list", "apps.terminate", "logs.syslog", "logs.crashes", "logs.crash":
		timeout = 2 * time.Minute
	}
	// Keep edge touches off the single connection shared with health checks,
	// and keep full snapshots / long RPCs off both.
	if method == "input.touch" {
		touch, err := c.touchClient()
		if err != nil {
			return nil, err
		}
		requestClient = touch
	} else if c.transport != nil && (method == "device.info" || timeout > c.transport.ResponseHeaderTimeout) {
		requestClient = c.withHeaderTimeout(timeout)
		defer requestClient.Close()
	}
	data, err := requestClient.request(ctx, http.MethodPost, "/v1/rpc", "application/json", bytes.NewReader(body), int64(len(body)))
	if err != nil && (len(data) == 0 || (method != "device.screen" && method != "agent.apply_update")) {
		return nil, err
	}
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, fmt.Errorf("%s 返回无效 JSON：%w", method, err)
	}
	if replyID, ok := reply["id"]; ok {
		var value uint64
		if err := json.Unmarshal(replyID, &value); err != nil || value != id {
			return nil, fmt.Errorf("%s 返回的 RPC id 不匹配", method)
		}
	}
	if e, ok := reply["error"]; ok && string(e) != "null" {
		message := limited(e, 1024)
		if _, hasResult := reply["result"]; hasResult && string(reply["result"]) != "null" || reply["id"] == nil {
			return nil, fmt.Errorf("%s 失败：%s", method, message)
		}
		var detail struct {
			Code    json.RawMessage
			Message string
		}
		var code string
		if len(e) <= 4096 && json.Unmarshal(e, &detail) == nil {
			if json.Unmarshal(detail.Code, &code) != nil || code == "" {
				code = detail.Message
			}
		}
		return nil, &RPCRejection{Method: method, Code: code, Message: message}
	}
	if err != nil {
		return nil, err
	}
	result, ok := reply["result"]
	if !ok {
		return nil, fmt.Errorf("%s 响应缺少 result，不能确认操作成功", method)
	}
	return result, nil
}
