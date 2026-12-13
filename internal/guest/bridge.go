package guest

import (
	"net/http"
	"net/http/httputil"
	"net/url"
)

// BridgeHandler exposes only the protocol surface the launcher currently uses.
// The caller must bind its HTTP server to a loopback address.
func (c *Client) BridgeHandler() http.Handler {
	target, _ := url.Parse(c.base)
	transport := c.transport.Clone()
	// Installs and cold launches send headers only when complete. Keep the
	// operation budget and a second connection for concurrent control requests.
	transport.ResponseHeaderTimeout = max(transport.ResponseHeaderTimeout, maxOperationTimeout)
	transport.MaxConnsPerHost = max(transport.MaxConnsPerHost, 2)
	transport.DisableKeepAlives = true
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
			traceBridgeRequest(r)
		},
		ModifyResponse: reportBridgeTiming,
		Transport:      transport,
	}
	// A long PUT holds its connection through the guest disk receipt.
	// Give uploads their own bounded transport so two active transfers
	// cannot consume both control slots.
	uploads := transport.Clone()
	uploadProxy := *proxy
	uploadProxy.Transport = uploads
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No browser origin is required by the native desktop or CLI. Refuse web
		// origins rather than allowing pages to operate a local guest via fetch.
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origins are not allowed", http.StatusForbidden)
			return
		}
		allowed := r.URL.Path == "/v1/health" && r.Method == http.MethodGet ||
			r.URL.Path == "/v1/rpc" && r.Method == http.MethodPost ||
			r.URL.Path == "/v1/files/content" && r.Method == http.MethodPut
		if !allowed {
			http.Error(w, "unsupported bridge route", http.StatusNotFound)
			return
		}
		handler, active := proxy, transport
		if r.Method == http.MethodPut {
			handler, active = &uploadProxy, uploads
		}
		handler.ServeHTTP(w, r)
		if r.Context().Err() != nil {
			active.CloseIdleConnections()
		}
	})
}
