package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/nativevsock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// 对端只读取完整帧。重连成功用例在替代连接上实际完成握手和 HTTP 请求。
func bootPeer(t *testing.T, healthy bool) *nativevsock.Mux {
	t.Helper()
	return bootPeerWithReply(t, healthy, func(body []byte) string {
		if len(body) < 14 || string(body[:14]) != "GET /v1/health" {
			t.Error("unexpected HTTP request")
		}
		return `{"status":"ok"}`
	})
}

func bootPeerWithReply(t *testing.T, healthy bool, reply func([]byte) string) *nativevsock.Mux {
	t.Helper()
	host, peer := net.Pipe()
	mux, err := nativevsock.New(host, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close(); mux.Close() })
	go func() {
		var header [44]byte
		le := binary.LittleEndian
		for {
			if _, err := io.ReadFull(peer, header[:]); err != nil {
				return
			}
			body := make([]byte, le.Uint32(header[24:]))
			if _, err := io.ReadFull(peer, body); err != nil {
				return
			}
			if !healthy {
				continue
			}
			switch le.Uint16(header[30:]) {
			case 1:
				le.PutUint16(header[30:], 2)
			case 5:
				data := reply(body)
				body = []byte(fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(data), data))
			default:
				continue
			}
			le.PutUint64(header[:], 3)
			le.PutUint64(header[8:], 2)
			le.PutUint32(header[20:], le.Uint32(header[16:]))
			le.PutUint32(header[16:], 1339)
			le.PutUint32(header[24:], uint32(len(body)))
			if _, err := peer.Write(append(header[:], body...)); err != nil {
				return
			}
		}
	}()
	return mux
}

func TestColdIOSBridgeRetry(t *testing.T) {
	s := &nativeChannels{checkRX: func(context.Context) (bool, bool) { return false, true }}
	handler := s.coldHealthBridge(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		path, origin string
		want         int
	}{
		{"/v1/health", "", http.StatusServiceUnavailable},
		{"/v1/health", "https://example.org", http.StatusNoContent},
		{"/v1/rpc", "", http.StatusNoContent},
		{"/v1/health", "", http.StatusNoContent},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want || (w.Header().Get("Retry-After") == "1") != (tc.want == http.StatusServiceUnavailable) {
			t.Fatal(tc, w.Code, w.Header())
		}
		if tc.path == "/v1/rpc" {
			s.checkRX = nil
		}
	}
}

func TestColdIOSBootTiming(t *testing.T) {
	m := NewManager(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		start := time.Now()
		timing := newPhoneBootTiming(&log, start, 23)
		s := &nativeChannels{ready: make(chan struct{}), closed: make(chan struct{})}
		close(s.ready)
		s.mux = bootPeerWithReply(t, true, func([]byte) string {
			time.Sleep(300 * time.Millisecond)
			return `{"status":"ok","instance":"private"}`
		})
		s.canResetVSock = func(context.Context) bool { t.Error("unexpected reset"); return false }
		s.checkRX = func(context.Context) (bool, bool) { return time.Since(start) >= time.Second, true }
		client := iosProbeClient(s.dialGuest)
		defer client.Close()
		attempts := 0
		s.probe = warmHealthProbe{health: func(ctx context.Context) error {
			attempts++
			if attempts <= 2 {
				return nativevsock.ErrGuestReset
			}
			_, err := client.Health(ctx)
			return err
		}}
		p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Engine: "sinapis-ios", System: "ios"}, State: "starting"}, channels: s, done: make(chan struct{}), bootTiming: timing}
		m.active["phone"] = p
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if r, err := m.WaitReady(ctx, "phone"); err != nil || !r.GuestReady || attempts != 3 {
			t.Fatal(r, err, attempts)
		}
		if _, err := m.WaitReady(ctx, "phone"); err != nil || attempts != 4 {
			t.Fatal("explicit recheck failed", err, attempts)
		}
		const want = "ios_boot pid=23 stage=rx_ready elapsed_ms=1000\n" +
			"ios_boot pid=23 stage=vsock_reset elapsed_ms=1000\n" +
			"ios_boot pid=23 stage=vsock_connected elapsed_ms=1150\n" +
			"ios_boot pid=23 stage=http_first_byte elapsed_ms=1450\n" +
			"ios_boot pid=23 stage=health_ok elapsed_ms=1450\n"
		if got := log.String(); got != want {
			t.Fatalf("timing stages differ: %q", got)
		}
	})
}

func TestBootTimingTenMilestonesAndMissingReasons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		origin := time.Now()
		time.Sleep(50 * time.Millisecond)
		engineCreated := time.Now()
		bt := newPhoneBootTimingWithOrigin(&log, origin, engineCreated, 42, true)
		bt.setMissingReason(BootStageRX, "engine_check_rx_unsupported")
		time.Sleep(100 * time.Millisecond)
		bt.markScreenAwake("resume_unlock")
		time.Sleep(80 * time.Millisecond)
		bt.markUnlock("resume_unlock")
		time.Sleep(20 * time.Millisecond)
		bt.markFirstEffectiveOp("vm.guest.launch")

		snap := bt.snapshot()
		if len(snap.Points) != 10 {
			t.Fatalf("expected 10 milestones, got %d", len(snap.Points))
		}
		byStage := make(map[BootTimingStage]BootTimingPoint, len(snap.Points))
		for _, pt := range snap.Points {
			byStage[pt.Stage] = pt
		}
		if pt := byStage[BootStageStartRequest]; !pt.Reached || pt.ElapsedMS == nil || *pt.ElapsedMS != 0 {
			t.Fatalf("start_request=%+v", pt)
		}
		if pt := byStage[BootStageEngineCreate]; !pt.Reached || pt.ElapsedMS == nil || *pt.ElapsedMS != 50 {
			t.Fatalf("engine_create=%+v", pt)
		}
		if pt := byStage[BootStageRX]; pt.Reached || pt.ElapsedMS != nil || pt.MissingReason != "engine_check_rx_unsupported" {
			t.Fatalf("rx should be unreached with explicit missing reason, got %+v", pt)
		}
		if pt := byStage[BootStageHealth]; pt.Reached || pt.ElapsedMS != nil || pt.MissingReason == "" {
			t.Fatalf("unreached health must not be fabricated as 0ms: %+v", pt)
		}
		if pt := byStage[BootStageScreenAwake]; !pt.Reached || pt.ElapsedMS == nil || *pt.ElapsedMS != 150 || pt.Source != "resume_unlock" {
			t.Fatalf("screen_awake=%+v", pt)
		}
		if pt := byStage[BootStageUnlock]; !pt.Reached || pt.ElapsedMS == nil || *pt.ElapsedMS != 230 {
			t.Fatalf("unlock=%+v", pt)
		}
		if pt := byStage[BootStageFirstEffectiveOp]; !pt.Reached || pt.ElapsedMS == nil || *pt.ElapsedMS != 250 || pt.Source != "vm.guest.launch" {
			t.Fatalf("first_effective_op=%+v", pt)
		}
	})
}

func TestColdIOSFirstReceiveBuffer(t *testing.T) {
	for _, mode := range []string{"delayed", "old engine", "timeout", "rebound", "control busy", "query failed after support", "cancel", "channel closed"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				s := &nativeChannels{mux: bootPeer(t, true), ready: make(chan struct{}), closed: make(chan struct{})}
				close(s.ready)
				client := iosProbeClient(s.dialGuest)
				defer client.Close()
				s.probe = iosProbe{client: client}
				p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Engine: "sinapis-ios"}, State: "starting"}, channels: s, done: make(chan struct{})}
				m.active["phone"] = p
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
				defer cancel()
				queries := 0
				s.checkRX = func(probe context.Context) (bool, bool) {
					queries++
					if !m.mu.TryLock() {
						t.Fatal("QMP query holds manager lock")
					}
					m.mu.Unlock()
					if deadline, ok := probe.Deadline(); !ok || time.Until(deadline) > time.Second {
						t.Fatal("unbounded QMP query")
					}
					switch mode {
					case "old engine":
						return false, false
					case "rebound":
						if queries == 1 {
							s.mux = bootPeer(t, true)
							return true, true
						}
					case "timeout":
						return false, true
					case "cancel":
						cancel()
						return true, true
					case "channel closed":
						close(s.closed)
						return false, true
					case "query failed after support":
						if queries > 1 && queries < 6 {
							return false, false
						}
					}
					return time.Since(start) >= time.Minute, true
				}
				if mode == "control busy" {
					p.control.Lock()
					// 在两次轮询之间解锁，避免同一时刻两个定时器的调度顺序影响断言。
					time.AfterFunc(time.Minute-250*time.Millisecond, p.control.Unlock)
				}
				// 模拟外部代理，验证被拒绝的拨号完全没有发送握手。
				if conn, err := s.dialGuest(ctx, 1339); err == nil || conn != nil || !s.mux.SilentIdle() {
					t.Fatal("bridge sent an early handshake", err)
				}
				r, err := m.WaitReady(ctx, "phone")
				if mode == "cancel" || mode == "timeout" || mode == "channel closed" {
					if err == nil || r.GuestReady || s.checkRX == nil || !s.mux.SilentIdle() || s.resetAttempted {
						t.Fatal(r, err, queries)
					}
					return
				}
				want := time.Minute
				if mode == "old engine" {
					want = time.Second
				}
				if err != nil || !r.GuestReady || s.checkRX != nil || s.resetAttempted || time.Since(start) != want {
					t.Fatal(r, err, queries, time.Since(start))
				}
				if mode == "control busy" && queries != 1 {
					t.Fatal("query during control operation", queries)
				}
				if _, err := client.Health(ctx); err != nil {
					t.Fatal("subsequent health", err)
				}
			})
		})
	}
}

func TestColdIOSHandshakeRecovery(t *testing.T) {
	for _, mode := range []string{"healthy", "silent again", "warm", "expired", "old engine", "new binding", "busy", "paused", "already ready", "normal dial", "not bound"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				old := bootPeer(t, false)
				fresh := bootPeer(t, mode == "healthy")
				s := &nativeChannels{mux: old, ready: make(chan struct{}), closed: make(chan struct{})}
				close(s.ready)
				client := iosProbeClient(s.dialGuest)
				defer client.Close()
				s.probe = iosProbe{client: client}
				p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone", Engine: "sinapis-ios"}, State: "starting"}, channels: s, done: make(chan struct{}), warmStart: mode == "warm"}
				m.active["phone"] = p
				start := time.Now()
				queries := 0
				s.canResetVSock = func(context.Context) bool {
					queries++
					if time.Since(start) != 30*time.Second {
						t.Errorf("unexpected reset check at %s", time.Since(start))
					}
					if mode == "new binding" {
						s.mu.Lock()
						s.mux = fresh
						s.mu.Unlock()
					}
					return mode != "old engine"
				}
				budget := 35 * time.Second
				switch mode {
				case "silent again":
					budget = 75 * time.Second
				case "expired":
					budget = 29 * time.Second
				case "busy":
					p.control.Lock()
					defer p.control.Unlock()
				case "paused":
					p.record.State = "paused"
				case "already ready":
					p.record.State, p.record.GuestReady = "running", true
				case "normal dial", "not bound":
					ctx := t.Context()
					if mode == "not bound" {
						s.unbind(old)
						ctx = context.WithValue(ctx, coldProbeDial{}, true)
					}
					_, err := client.Health(ctx)
					var timeout *handshakeTimeout
					if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) {
						t.Fatal(err)
					}
					return
				}
				ctx, cancel := context.WithTimeout(t.Context(), budget)
				defer cancel()
				go func() {
					select {
					case <-old.Done():
						time.Sleep(250 * time.Millisecond)
						s.mu.Lock()
						s.mux = fresh
						close(s.ready)
						s.mu.Unlock()
					case <-ctx.Done():
					}
				}()
				record, err := m.WaitReady(ctx, "phone")
				wantReset := mode == "healthy" || mode == "silent again"
				wantQuery := wantReset || mode == "old engine" || mode == "new binding"
				if s.resetAttempted != wantReset || queries != 0 && !wantQuery || wantQuery && queries != 1 {
					t.Fatal("attempted", s.resetAttempted, "queries", queries, "elapsed", time.Since(start), err)
				}
				if mode == "healthy" {
					if err != nil || !record.GuestReady || time.Since(start) != 30250*time.Millisecond {
						t.Fatal(record, err, time.Since(start))
					}
				} else if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				select {
				case <-fresh.Done():
					t.Fatal("retired replacement")
				default:
				}
			})
		})
	}
}
