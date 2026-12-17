package guest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type screenTransport func(*http.Request) (*http.Response, error)

func (f screenTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func screenClient(replies []string, calls *int) *Client {
	return &Client{base: "http://localhost", http: &http.Client{Transport: screenTransport(func(r *http.Request) (*http.Response, error) {
		body := replies[min(*calls, len(replies)-1)]
		*calls++
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
}

func TestResumeUnlockNeedsOneExplicitAwakeReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		wantOK      bool
	}{
		{"awake", `{"id":1,"result":{"locked":false,"screen_off":false}}`, true},
		{"dark", `{"id":1,"result":{"locked":false,"screen_off":true}}`, false},
		{"locked", `{"id":1,"result":{"locked":true,"screen_off":false}}`, false},
		{"missing", `{"id":1,"result":{"locked":false}}`, false},
		{"null", `{"id":1,"result":{"locked":null,"screen_off":false}}`, false},
		{"mismatched", `{"id":2,"result":{"locked":false,"screen_off":false}}`, false},
		{"unavailable", `{"id":1,"error":{"code":"unavailable"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := screenClient([]string{tc.reply}, &calls)
			err := client.UnlockScreenOnce(t.Context())
			if (err == nil) != tc.wantOK || calls != 1 {
				t.Fatalf("calls=%d, error=%v", calls, err)
			}
		})
	}
}

func TestUnlockWaitsForExplicitGuestConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		client := screenClient([]string{`{"error":{"message":"SpringBoard is starting"}}`, `{"result":{"locked":true}}`, `{"result":{"locked":false}}`}, &calls)
		start := time.Now()
		if err := client.UnlockScreen(context.Background()); err != nil {
			t.Fatal(err)
		}
		if calls != 3 || time.Since(start) != 750*time.Millisecond {
			t.Fatal("unlock did not wait for the confirmed state", calls, time.Since(start))
		}
	})
	for _, response := range []string{`{"result":{}}`, `{"result":{"locked":null}}`, `{"result":{"locked":"false"}}`} {
		calls := 0
		if err := screenClient([]string{response}, &calls).UnlockScreen(context.Background()); err == nil || calls != 1 {
			t.Fatal("missing or malformed lock state accepted", response, err)
		}
	}
}

func TestUnlockDeadlineRetainsLastGuestFailure(t *testing.T) {
	for _, duration := range []time.Duration{time.Second, 10 * time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			calls := 0
			client := screenClient([]string{`{"error":{"message":"Lock Screen did not dismiss"}}`}, &calls)
			ctx, cancel := context.WithTimeout(context.Background(), duration)
			defer cancel()
			start := time.Now()
			err := client.UnlockScreen(ctx)
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "Lock Screen did not dismiss") {
				t.Fatal(err)
			}
			if calls > 65 {
				t.Fatalf("failed unlock kept polling at the startup rate: %d calls", calls)
			}
			if time.Since(start) != min(duration, 5*time.Minute) {
				t.Fatal("unlock exceeded the operation budget", time.Since(start))
			}
		})
	}
}

func TestUnlockFailureClassificationAndLegacyCompat(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reply     string
		wantKind  UnlockFailureKind
		wantAwake TriState
	}{
		{"still_locked", `{"id":1,"result":{"locked":true,"screen_off":false}}`, UnlockFailureStillLocked, TriTrue},
		{"screen_off", `{"id":1,"result":{"locked":false,"screen_off":true}}`, UnlockFailureScreenOff, TriFalse},
		{"fields_missing_legacy", `{"id":1,"result":{"locked":false}}`, UnlockFailureFieldsMissing, TriUnknown},
		{"fields_missing_locked", `{"id":1,"result":{"screen_off":false}}`, UnlockFailureFieldsMissing, TriTrue},
		{"rejected", `{"id":1,"error":{"code":"busy","message":"Lock Screen busy"}}`, UnlockFailureRejected, TriUnknown},
		{"reply_lost_id_mismatch", `{"id":9,"result":{"locked":false,"screen_off":false}}`, UnlockFailureReplyLost, TriUnknown},
		{"reply_lost_invalid_json", `not-json`, UnlockFailureReplyLost, TriUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := screenClient([]string{tc.reply}, &calls)
			res, err := client.UnlockScreenOnceWithResult(t.Context())
			if err == nil {
				t.Fatalf("expected error for %s, got result=%+v", tc.name, res)
			}
			if got := ClassifyUnlockError(err); got != tc.wantKind {
				t.Fatalf("kind=%q, want %q (err=%v)", got, tc.wantKind, err)
			}
			if res.Awake != tc.wantAwake {
				t.Fatalf("awake=%q, want %q", res.Awake, tc.wantAwake)
			}
			if res.AwakeConfirmed && tc.wantAwake != TriTrue {
				t.Fatalf("must never report unknown/false awake as confirmed: %+v", res)
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		client := &Client{base: "http://localhost", http: &http.Client{Transport: screenTransport(func(r *http.Request) (*http.Response, error) {
			return nil, context.DeadlineExceeded
		})}}
		_, err := client.UnlockScreenOnceWithResult(t.Context())
		if ClassifyUnlockError(err) != UnlockFailureTimeout {
			t.Fatalf("got kind=%q, err=%v", ClassifyUnlockError(err), err)
		}
	})

	t.Run("legacy_unlock_keeps_awake_unknown", func(t *testing.T) {
		calls := 0
		client := screenClient([]string{`{"id":1,"result":{"locked":false}}`}, &calls)
		res, err := client.UnlockScreenWithResult(t.Context())
		if err != nil {
			t.Fatalf("legacy unlock failed: %v", err)
		}
		if res.Locked == nil || *res.Locked || res.Awake != TriUnknown || res.AwakeConfirmed || !res.LegacyReply {
			t.Fatalf("unexpected legacy unlock result: %+v", res)
		}
	})
}

func TestUnlockPreventsConcurrentDuplicateHomeAndHandlesUncertainReply(t *testing.T) {
	t.Run("no_concurrent_duplicate_home", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var unlockCalls atomic.Int32
		client := &Client{base: "http://localhost", http: &http.Client{Transport: screenTransport(func(r *http.Request) (*http.Response, error) {
			if unlockCalls.Add(1) == 1 {
				close(started)
				<-release
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"id":1,"result":{"locked":false,"screen_off":false}}`)),
			}, nil
		})}}

		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs[0] = client.UnlockScreenOnce(t.Context())
		}()
		<-started
		go func() {
			defer wg.Done()
			errs[1] = client.UnlockScreenOnce(t.Context())
		}()
		time.Sleep(20 * time.Millisecond)
		close(release)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("unexpected errors: %v", errs)
		}
		if got := unlockCalls.Load(); got != 1 {
			t.Fatalf("duplicate Home dispatched while in flight: calls=%d", got)
		}
	})

	t.Run("uncertain_reply_observes_device_screen_without_resending_home", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var methods []string
			var mu sync.Mutex
			client := &Client{base: "http://localhost", http: &http.Client{Transport: screenTransport(func(r *http.Request) (*http.Response, error) {
				var req struct {
					Method string `json:"method"`
					ID     uint64 `json:"id"`
				}
				bodyBytes, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(bodyBytes, &req)
				mu.Lock()
				methods = append(methods, req.Method)
				n := len(methods)
				mu.Unlock()
				if n == 1 {
					return nil, io.ErrUnexpectedEOF
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"id":2,"result":{"locked":false,"screen_off":false}}`)),
				}, nil
			})}}
			res, err := client.UnlockScreenWithResult(context.Background())
			if err != nil {
				t.Fatalf("expected recovery via read-only device.screen: %v", err)
			}
			if !res.AwakeConfirmed || res.Locked == nil || *res.Locked {
				t.Fatalf("unexpected result: %+v", res)
			}
			if len(methods) != 2 || methods[0] != "screen.unlock" || methods[1] != "device.screen" {
				t.Fatalf("expected [screen.unlock device.screen], got %v", methods)
			}
		})
	})

	t.Run("passcode_rejection_stops_immediately", func(t *testing.T) {
		calls := 0
		client := screenClient([]string{`{"id":1,"error":{"code":"passcode_required","message":"passcode is enabled"}}`}, &calls)
		_, err := client.UnlockScreenWithResult(t.Context())
		if calls != 1 || ClassifyUnlockError(err) != UnlockFailureRejected {
			t.Fatalf("passcode rejection retried or misclassified: calls=%d err=%v", calls, err)
		}
		var ue *UnlockError
		if !errors.As(err, &ue) || !ue.Permanent {
			t.Fatalf("expected permanent UnlockError, got %v", err)
		}
	})

	t.Run("cancel_stops_dispatch_immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		calls := 0
		client := screenClient([]string{`{"id":1,"result":{"locked":false,"screen_off":false}}`}, &calls)
		if err := client.UnlockScreen(ctx); !errors.Is(err, context.Canceled) || calls != 0 {
			t.Fatalf("expected immediate cancellation without dispatch, calls=%d err=%v", calls, err)
		}
	})
}

func TestParseScreenStatusOrientationAndPowerPolicy(t *testing.T) {
	for _, tc := range []struct {
		name              string
		raw               string
		wantLocked        TriState
		wantAwake         TriState
		wantOrientUnavail bool
		wantAllowPower    bool
	}{
		{
			name:              "orientation_unavailable_alone_never_allows_power_press",
			raw:               `{"orientation_unavailable":true,"locked":true,"serial":"SENSITIVE-1234"}`,
			wantLocked:        TriTrue,
			wantAwake:         TriUnknown,
			wantOrientUnavail: true,
			wantAllowPower:    false,
		},
		{
			name:              "orientation_unavailable_with_awake_true_never_allows_power_press",
			raw:               `{"orientation":"unknown","locked":false,"screen_off":false}`,
			wantLocked:        TriFalse,
			wantAwake:         TriTrue,
			wantOrientUnavail: true,
			wantAllowPower:    false,
		},
		{
			name:              "confirmed_screen_off_allows_power_press",
			raw:               `{"orientation_unavailable":true,"locked":true,"screen_off":true}`,
			wantLocked:        TriTrue,
			wantAwake:         TriFalse,
			wantOrientUnavail: true,
			wantAllowPower:    true,
		},
		{
			name:              "contradictory_awake_fields_collapse_to_unknown",
			raw:               `{"locked":true,"screen_off":true,"awake":true}`,
			wantLocked:        TriTrue,
			wantAwake:         TriUnknown,
			wantOrientUnavail: false,
			wantAllowPower:    false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseScreenStatus(json.RawMessage(tc.raw))
			if err != nil {
				t.Fatalf("ParseScreenStatus failed: %v", err)
			}
			if got.Locked != tc.wantLocked || got.Awake != tc.wantAwake ||
				got.OrientationUnavailable != tc.wantOrientUnavail || got.AllowPowerPress != tc.wantAllowPower {
				t.Fatalf("got=%+v wantLocked=%q wantAwake=%q wantOrientUnavail=%t wantAllowPower=%t",
					got, tc.wantLocked, tc.wantAwake, tc.wantOrientUnavail, tc.wantAllowPower)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "SENSITIVE-1234") {
				t.Fatalf("sensitive guest field leaked into ScreenStatus: %s", encoded)
			}
		})
	}
}
