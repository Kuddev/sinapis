package daemon

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestWarmIOSBoundsOnlyFirstVSockHandshake(t *testing.T) {
	for _, tc := range []struct {
		warm, stall bool
	}{
		{true, true}, {false, true}, {true, false},
	} {
		m := NewManager(t.TempDir())
		synctest.Test(t, func(t *testing.T) {
			ready := make(chan struct{})
			close(ready)
			attempt := 0
			initial := 10 * time.Second
			if tc.warm {
				initial = 2 * time.Second
			}
			client := iosProbeClient(func(ctx context.Context, port uint32) (net.Conn, error) {
				attempt++
				want := 10 * time.Second
				if attempt == 1 {
					want = initial
				}
				d, ok := ctx.Deadline()
				if !ok || time.Until(d) != want || port != 1339 {
					t.Errorf("dial #%d port %d budget %v", attempt, port, time.Until(d))
				}
				if attempt == 1 && tc.stall {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				local, remote := net.Pipe()
				go func() {
					defer remote.Close()
					r, err := http.ReadRequest(bufio.NewReader(remote))
					if err != nil || r.URL.Path != "/v1/health" {
						t.Error(err)
						return
					}
					r.Body.Close()
					time.Sleep(4 * time.Second)
					io.WriteString(remote, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n"+`{"status":"ok"}`)
				}()
				return local, nil
			})
			defer client.Close()
			p := &process{record: vm.Record{Spec: vm.Spec{ID: "vm", Engine: "sinapis-ios"}, State: "starting"}, warmStart: tc.warm,
				done: make(chan struct{}), channels: &nativeChannels{ready: ready, probe: iosProbe{client: client}}}
			m.active["vm"] = p
			start := time.Now()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			record, err := m.WaitReady(ctx, "vm")
			calls, elapsed := 1, 4*time.Second
			if tc.stall {
				calls, elapsed = 2, initial+elapsed
			}
			if err != nil || !record.GuestReady || attempt != calls || time.Since(start) != elapsed {
				t.Fatal(tc, record.GuestReady, err, attempt, time.Since(start))
			}
			t.Log("warm", tc.warm, "stalled", tc.stall, "simulated readiness", time.Since(start))
		})
	}
}
