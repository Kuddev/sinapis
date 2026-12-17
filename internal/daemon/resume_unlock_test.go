package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestResumeUnlockNeedsHealthFromImmediatelyPreviousRun(t *testing.T) {
	p := &process{record: vm.Record{Spec: vm.Spec{Engine: "sinapis-ios", System: "ios"}, State: "running", GuestReady: true}, channels: &nativeChannels{}}
	p.pausePhoneHealth()
	p.record.State = "paused"
	p.pausePhoneHealth()
	if !p.resumePending || p.record.GuestReady {
		t.Fatal("duplicate pause lost the last confirmed run")
	}
	// Resume, then pause again before the probe goroutine starts.
	p.record.State = "starting"
	p.pausePhoneHealth()
	if p.resumePending || p.record.GuestReady || !p.warmStart {
		t.Fatal("new pause inherited an earlier run's unlock eligibility")
	}
}

func TestResumeUnlockBeforeHealth(t *testing.T) {
	for _, mode := range []string{"ordinary", "confirmed", "locked", "legacy", "screenOff", "replaced", "replacedOnResume", "unready"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager(t.TempDir())
			spec, err := m.library.Create(vm.Spec{Name: "phone", Engine: uiapi.NativeIOSEngine, System: "ios", Directory: t.TempDir(), Runtime: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			var resumed, unlocks atomic.Int32
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				in, out := json.NewDecoder(conn), json.NewEncoder(conn)
				out.Encode(map[string]any{"QMP": map[string]any{}})
				for {
					var req struct {
						Execute string
						ID      uint64
					}
					if in.Decode(&req) != nil {
						return
					}
					value := map[string]any{}
					switch req.Execute {
					case "qmp_capabilities":
					case "cont":
						resumed.Add(1)
						if mode == "replacedOnResume" {
							m.mu.Lock()
							m.active[spec.ID] = &process{}
							m.mu.Unlock()
						}
					case "query-status":
						running := resumed.Load() != 0
						value["running"], value["status"] = running, "paused"
						if running {
							value["status"] = "running"
						}
					default:
						return
					}
					if out.Encode(map[string]any{"return": value, "id": req.ID}) != nil {
						return
					}
				}
			}()
			channels := &nativeChannels{ready: make(chan struct{}), closed: make(chan struct{})}
			close(channels.ready)
			channels.mux = bootPeerWithReply(t, true, func(body []byte) string {
				if bytes.Contains(body, []byte(`"time.clock"`)) {
					return `{"id":1,"result":{"automatic":true,"time":100}}`
				}
				if !bytes.Contains(body, []byte(`"screen.unlock"`)) || resumed.Load() != 1 {
					t.Error("unexpected request or unlock before resume")
				}
				unlocks.Add(1)
				if mode == "replaced" {
					m.mu.Lock()
					m.active[spec.ID] = &process{}
					m.mu.Unlock()
				}
				switch mode {
				case "legacy":
					return `{"id":1,"result":{"locked":false}}`
				case "screenOff":
					return `{"id":1,"result":{"locked":false,"screen_off":true}}`
				case "locked":
					return `{"id":1,"result":{"locked":true,"screen_off":false}}`
				}
				return `{"id":1,"result":{"locked":false,"screen_off":false}}`
			})
			channels.client = iosProbeClient(channels.dialGuest)
			defer channels.client.Close()
			channels.probe = warmHealthProbe{health: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
			p := &process{record: vm.Record{Spec: spec, State: "paused", GuestReady: mode != "unready"}, done: make(chan struct{}), channels: channels, qmp: "tcp://" + listener.Addr().String()}
			defer close(p.done)
			p.bootTiming = newPhoneBootTiming(nil, time.Now(), 1)
			m.active[spec.ID] = p
			p.pausePhoneHealth()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if mode == "ordinary" {
				r, err := m.SetPaused(ctx, spec.ID, false)
				if err != nil || r.State != "starting" || r.GuestReady || resumed.Load() != 1 || unlocks.Load() != 0 {
					t.Fatal(r, err)
				}
				return
			}
			event, err := m.GuestControl(ctx, uiapi.Request{ID: spec.ID, Action: "vm.guest.resume_unlock"})
			wantTiming := map[BootTimingStage]bool{
				BootStageScreenAwake:      mode == "confirmed" || mode == "locked",
				BootStageUnlock:           mode == "confirmed",
				BootStageFirstEffectiveOp: mode == "confirmed",
			}
			for _, pt := range p.bootTiming.snapshot().Points {
				if reached, ok := wantTiming[pt.Stage]; ok && pt.Reached != reached {
					t.Fatalf("%s reached=%v, want %v", pt.Stage, pt.Reached, reached)
				}
			}
			if mode == "unready" {
				if err == nil || resumed.Load() != 0 || unlocks.Load() != 0 {
					t.Fatal("unready phone was resumed")
				}
				return
			}
			if mode == "replacedOnResume" {
				if err == nil || resumed.Load() != 1 || unlocks.Load() != 0 || len(event.ResultJSON) != 0 {
					t.Fatal("replacement was reported as a resumed phone", err)
				}
				return
			}
			if resumed.Load() != 1 || unlocks.Load() != 1 {
				t.Fatalf("resume=%d unlock=%d error=%v", resumed.Load(), unlocks.Load(), err)
			}
			if mode == "replaced" {
				if err == nil || len(event.ResultJSON) != 0 {
					t.Fatal("stale acknowledgement accepted", err)
				}
				return
			}
			var reply struct {
				ID              string              `json:"id"`
				Phase           ResumeUnlockPhase   `json:"phase"`
				Phases          []ResumeUnlockPhase `json:"phases"`
				Resumed         bool                `json:"resumed"`
				UnlockRequested bool                `json:"unlock_requested"`
				Confirmed       bool                `json:"unlock_confirmed"`
				Ready           bool                `json:"guest_ready"`
				FailureKind     string              `json:"failure_kind"`
				FailureReason   string              `json:"failure_reason"`
			}
			if json.Unmarshal(event.ResultJSON, &reply) != nil || reply.ID != spec.ID || !reply.Resumed || !reply.UnlockRequested || reply.Ready || reply.Confirmed != (mode == "confirmed") || (err == nil) != reply.Confirmed {
				t.Fatal(string(event.ResultJSON), err)
			}
			if mode == "legacy" && reply.FailureKind != "fields_missing" || mode == "screenOff" && reply.FailureKind != "screen_off" {
				t.Fatalf("incorrect failure for %s: %+v", mode, reply)
			}
			if mode == "confirmed" && reply.Phase != ResumePhaseUnlockConfirmed {
				t.Fatalf("expected %s, got %+v", ResumePhaseUnlockConfirmed, reply)
			}
			if mode == "locked" && (reply.Phase != ResumePhaseUnlockFailed || reply.FailureKind != "still_locked" || reply.FailureReason == "") {
				t.Fatalf("expected structured still_locked failure, got %+v", reply)
			}
			if len(reply.Phases) != 3 || reply.Phases[0] != ResumePhaseResumed || reply.Phases[1] != ResumePhaseUnlockRequested {
				t.Fatalf("expected explicit 4-phase trace, got %+v", reply.Phases)
			}
		})
	}
}
