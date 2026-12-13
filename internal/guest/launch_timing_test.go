package guest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptrace"
	"testing"
	"testing/synctest"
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
			if got.Guest != nil && *got.Guest != (GuestLaunchTiming{LaunchAppUS: 200, ForegroundUS: 8}) {
				t.Fatal(*got.Guest)
			}
		})
	}
}

func TestLaunchStageEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i, stages := range []string{
			`{"ls_query":17.25,"rbs_before":21,"spawn":450,"pid_queries":32,"pid_ready":111,"foreground_confirm":29995,"total":30500,"secret":"ignored"}`,
			`{"ls_query":1,"rbs_before":1,"spawn":1,"pid_queries":1,"total":30,"pid_ready":31}`, `{"total":30,"spawn":-2}`, `{"total":"bad"}`, `{"total":30}`,
		} {
			var result LaunchTiming
			ctx, finish := result.trace(t.Context())
			trace := httptrace.ContextClientTrace(ctx)
			trace.WroteRequest(httptrace.WroteRequestInfo{})
			trace.GotFirstResponseByte()
			finish(json.RawMessage(`{"sinapis_timing":{"preflight_us":38250,"launch_app_us":450000,"foreground_us":30011750,"stages_ms":` + stages + `}}`))
			if result.Guest == nil || result.Guest.LaunchAppUS != 450000 || result.SendUS == nil || *result.SendUS != 0 || result.WaitUS == nil || result.ReceiveUS == nil {
				t.Fatal(result)
			}
			s := result.Guest.StagesMS
			if i == 0 {
				if s == nil || s.LSQuery != 17.25 || s.PIDReady == nil || *s.PIDReady != 111 || s.ForegroundConfirm == nil || *s.ForegroundConfirm != 29995 {
					t.Fatal(s)
				}
			} else if s != nil {
				t.Fatal("invalid timing retained", s)
			}
		}
	})
}
