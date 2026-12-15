package daemon

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/nativevsock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// 对端只读取完整帧。重连成功用例在替代连接上实际完成握手和 HTTP 请求。
func bootPeer(t *testing.T, healthy bool) *nativevsock.Mux {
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
				if len(body) < 14 || string(body[:14]) != "GET /v1/health" {
					t.Errorf("unexpected HTTP request")
					return
				}
				body = []byte("HTTP/1.1 200 OK\r\nContent-Length: 15\r\nConnection: close\r\n\r\n" + `{"status":"ok"}`)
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
