package guest

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// BridgeHandler exposes only the protocol surface the launcher currently uses.
// The caller must bind its HTTP server to a loopback address.
func (c *Client) BridgeHandler() http.Handler {
	target, _ := url.Parse(c.base)
	transport := c.transport.Clone()
	// A log capture can wait 60 seconds before sending headers. Keep a second
	// connection available for control requests while that capture is running.
	transport.ResponseHeaderTimeout = max(transport.ResponseHeaderTimeout, 70*time.Second)
	transport.MaxConnsPerHost = max(transport.MaxConnsPerHost, 2)
	transport.DisableKeepAlives = true
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(target); r.Out.Host = target.Host },
		Transport: transport,
	}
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
		proxy.ServeHTTP(w, r)
	})
}
