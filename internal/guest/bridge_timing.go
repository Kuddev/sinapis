package guest

import (
	"context"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// These durations are measured on the bridge's guest-facing transport.
// Sending ends at the transport write, not at acknowledgement by the app.
type BridgeLaunchTiming struct {
	ConnectUS int64 `json:"connect_us"`
	SendUS    int64 `json:"send_us"`
	WaitUS    int64 `json:"wait_first_byte_us"`
}

const bridgeTimingHeader = "Sinapis-Bridge-Timing"

type launchRequestKey struct{}
type bridgeTraceKey struct{}

type bridgeTrace struct {
	start                   time.Time
	connected, wrote, first atomic.Int64
}

func traceBridgeRequest(r *httputil.ProxyRequest) {
	enabled := r.Out.Header.Get(bridgeTimingHeader) == "1" && r.Out.Method == http.MethodPost && r.Out.URL.Path == "/v1/rpc"
	r.Out.Header.Del(bridgeTimingHeader)
	if !enabled {
		return
	}
	tr := &bridgeTrace{start: time.Now()}
	// 连接复用时首个回调也可能耗时为零，缺失的回调必须单独标记。
	tr.connected.Store(-1)
	tr.wrote.Store(-1)
	tr.first.Store(-1)
	ctx := context.WithValue(r.Out.Context(), bridgeTraceKey{}, tr)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { tr.connected.Store(time.Since(tr.start).Nanoseconds()) },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				tr.wrote.Store(time.Since(tr.start).Nanoseconds())
			}
		},
		GotFirstResponseByte: func() { tr.first.CompareAndSwap(-1, time.Since(tr.start).Nanoseconds()) },
	})
	r.Out = r.Out.WithContext(ctx)
}

func reportBridgeTiming(resp *http.Response) error {
	// Never pass through a guest-supplied measurement as a bridge observation.
	resp.Header.Del(bridgeTimingHeader)
	tr, _ := resp.Request.Context().Value(bridgeTraceKey{}).(*bridgeTrace)
	if tr != nil {
		c, w, f := tr.connected.Load(), tr.wrote.Load(), tr.first.Load()
		if c >= 0 && w >= c && f >= w {
			resp.Header.Set(bridgeTimingHeader, strconv.FormatInt(c/1000, 10)+","+strconv.FormatInt(w/1000, 10)+","+strconv.FormatInt(f/1000, 10))
		}
	}
	return nil
}

func parseBridgeTiming(value string) *BridgeLaunchTiming {
	if value == "" || len(value) > 32 {
		return nil
	}
	a, rest, _ := strings.Cut(value, ",")
	b, d, _ := strings.Cut(rest, ",")
	c, e1 := strconv.ParseInt(a, 10, 64)
	w, e2 := strconv.ParseInt(b, 10, 64)
	f, e3 := strconv.ParseInt(d, 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || c < 0 || w < c || f < w || f > maxOperationTimeout.Microseconds() {
		return nil
	}
	return &BridgeLaunchTiming{c, w - c, f - w}
}
