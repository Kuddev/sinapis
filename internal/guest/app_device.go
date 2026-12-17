package guest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Reserve five seconds beyond the patched daemon's 15 s snapshot deadline.
// Legacy agents can stall even after sending a successful HTTP status.
const deviceReadTimeout = 20 * time.Second

// Vphoned2171SHA256 identifies the unmodified version whose device.info adds
// no install facts beyond the OS version already supplied by /v1/health.
const Vphoned2171SHA256 = "fa91a7b5ab4b6caa2b2f25bb83d234b54bf73b10527ed0d7638bdc84ae13278e"

// 23G90 的首批 Windows 制备包用 rcodesign 重签了同一份 2.17.1。
// 仅接受已核对完整清单和程序内容的两个文件摘要。
const windowsVphoned2171SHA256 = "db73fee69d09d57406deaa4d7e726588645d7823a2d25aea8bef06bdbc7d7f44"

func knownVphoned2171(hash string) bool {
	return hash == Vphoned2171SHA256 || hash == windowsVphoned2171SHA256
}

// Existing agents ignore the query and return the full health report. The
// scoped response is for install compatibility only, never for VM readiness.
const appDeviceReportPath = "/v1/health?sinapis_device=1"

func healthDependencyUnavailable(body []byte) bool {
	var reply struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &reply) == nil &&
		(reply.Error.Code == "health_check_timed_out" || reply.Error.Code == "health_check_busy")
}

// AppDeviceInfo returns only the inputs needed for compatibility checks on
// known agents. Read a fresh report per operation: a loopback port, vsock CID
// and even a restored agent instance can all be reused by a different guest.
func (c *Client) AppDeviceInfo(ctx context.Context) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, deviceReadTimeout)
	defer cancel()
	report, err := c.request(ctx, http.MethodGet, appDeviceReportPath, "", nil, 0)
	if err != nil {
		var status *httpStatusError
		if !errors.As(err, &status) || (status.code != http.StatusNotFound && status.code != http.StatusMethodNotAllowed &&
			!(status.code == http.StatusServiceUnavailable && healthDependencyUnavailable(report))) {
			return nil, err
		}
	} else {
		if _, err := c.decodeHealthReport(report, false); err != nil {
			return nil, err
		}
		var h struct {
			Name     string          `json:"name"`
			API      int             `json:"api_version"`
			Instance string          `json:"instance"`
			Hash     string          `json:"binary_hash"`
			IOS      string          `json:"ios"`
			Device   json.RawMessage `json:"sinapis_device"`
		}
		if err := json.Unmarshal(report, &h); err != nil {
			return nil, err
		}
		if h.Name == "vphoned" && h.API == 1 && h.Instance != "" {
			if h.Device != nil {
				version, _, err := DecodeAppDevice(h.Device)
				if err != nil {
					return nil, err
				}
				if version != h.IOS {
					return nil, errors.New("客体健康响应与设备信息的 iOS 版本不一致")
				}
				return h.Device, nil
			}
			if knownVphoned2171(h.Hash) && h.IOS != "" {
				return json.Marshal(struct {
					Version string `json:"ios_version"`
				}{h.IOS})
			}
		}
	}
	// Other builds may only report device_family or hardware capabilities in
	// the full method. Never infer hardware from the list of RPC features.
	return c.RPC(ctx, "device.info", map[string]any{})
}
