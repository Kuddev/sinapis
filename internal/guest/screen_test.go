package guest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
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
