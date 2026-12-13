package guest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptrace"
	"testing"
)

func TestLaunchTiming(t *testing.T) {
	for _, tc := range []struct {
		name, reply                         string
		fallback, guestTime, verified, fail bool
	}{
		{"legacy", `{"pid":5,"frontmost_verified":false}`, false, false, false, false},
		{"measured", `{"pid":9,"frontmost_verified":true,"sinapis_timing":{"preflight_us":0,"launch_app_us":200,"foreground_us":8}}`, false, true, true, false},
		{"late", `{"pid":0,"frontmost_verified":false}`, true, false, true, false},
		{"partial", `{"pid":7,"frontmost_verified":true,"sinapis_timing":{"launch_app_us":5}}`, false, false, true, false},
		{"negative", `{"pid":7,"frontmost_verified":true,"sinapis_timing":{"preflight_us":0,"launch_app_us":-1,"foreground_us":8}}`, false, false, true, false},
		{"invalid", `{"pid":7,"frontmost_verified":true,"sinapis_timing":"broken"}`, false, false, true, false},
		{"denied", "", false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got LaunchTiming
			var calls, reports int
			ctx := WithLaunchTiming(t.Context(), func(m LaunchTiming) { reports++; got = m })
			result, err := LaunchApp(ctx, func(ctx context.Context, method string, params any) (json.RawMessage, error) {
				calls++
				tr := httptrace.ContextClientTrace(ctx)
				if calls == 1 {
					if method != "apps.launch" || tr == nil || len(params.(map[string]string)) != 1 {
						t.Fatal(method, params)
					}
					tr.WroteRequest(httptrace.WroteRequestInfo{})
					tr.GotFirstResponseByte()
					if tc.fail {
						return nil, errors.New("denied")
					}
					return json.RawMessage(tc.reply), nil
				}
				if !tc.fallback || calls != 2 || method != "apps.foreground" || tr != nil {
					t.Fatal(method, calls)
				}
				return json.RawMessage(`{"bundle_id":"dev.app","verified":true,"source":"frontboard","pid":11}`), nil
			}, "dev.app")
			if reports != 1 || (err != nil) != tc.fail || got.Verified != tc.verified || result.FrontmostVerified != tc.verified ||
				(got.Guest != nil) != tc.guestTime || (got.ForegroundUS != nil) != tc.fallback ||
				got.SendUS == nil || got.WaitUS == nil || got.ReceiveUS == nil ||
				*got.SendUS+*got.WaitUS+*got.ReceiveUS != got.RPCUS {
				t.Fatal(reports, got, err)
			}
			if got.Guest != nil && *got.Guest != (GuestLaunchTiming{0, 200, 8}) {
				t.Fatal(*got.Guest)
			}
		})
	}
}
