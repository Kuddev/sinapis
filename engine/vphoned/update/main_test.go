package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
)

func TestCheckAndLaunch(t *testing.T) {
	verifyUpdate(t, "")
}

func TestLateForegroundEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		check := func(ctx context.Context) (json.RawMessage, error) {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 6*time.Second {
				t.Fatal("unbounded probe")
			}
			if time.Since(start) < 30*time.Second {
				return json.RawMessage(`{"bundle_id":"another","pid":12,"verified":true,"source":"test"}`), nil
			}
			return json.RawMessage(`{"bundle_id":"dev.hello","pid":12,"verified":true,"source":"test"}`), nil
		}
		if err := waitForeground(t.Context(), check, "dev.hello", 12); err != nil || time.Since(start) != 30*time.Second {
			t.Fatal(err, time.Since(start))
		}
		if err := waitForeground(t.Context(), check, "dev.hello", 99); err == nil {
			t.Fatal("accepted another process")
		}
		if err := waitForeground(t.Context(), check, "another", 12); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	})
}

// Exercise the published bytes through a real daemon HTTP bridge. The
// receiving guest and its launch timestamps are protocol fixtures.
func TestSignedAgentUpdate(t *testing.T) {
	image := os.Getenv("SINAPIS_TEST_VPHONED")
	if image == "" {
		t.Skip("requires the signed guest binary")
	}
	verifyUpdate(t, image)
}

func verifyUpdate(t *testing.T, image string) {
	var uploads, applies, launches atomic.Int32
	vm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			hash, id := guest.SinapisVphonedSHA256, "new"
			if image != "" && applies.Load() == 0 {
				hash, id = guest.Vphoned2171SHA256, "old"
			}
			fmt.Fprintf(w, `{"name":"vphoned","api_version":1,"status":"ok","binary_hash":%q,"ios":"26.6.2","instance":%q,"sinapis_device":{"ios_version":"26.6.2","product_type":"iPhone17,3"}}`, hash, id)
		case "/v1/files/content":
			h := sha256.New()
			n, err := io.Copy(h, r.Body)
			if err != nil || hex.EncodeToString(h.Sum(nil)) != guest.SinapisVphonedSHA256 || n != guest.SinapisVphonedSize {
				t.Error("unexpected signed image", n, err)
			}
			uploads.Add(1)
			fmt.Fprintf(w, `{"result":{"path":%q,"size":%d}}`, r.URL.Query().Get("path"), n)
		case "/v1/rpc":
			var req struct{ Method string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			switch req.Method {
			case "agent.apply_update":
				applies.Add(1)
				io.WriteString(w, `{"result":{"restarting":true}}`)
			case "apps.launch":
				launches.Add(1)
				io.WriteString(w, `{"result":{"frontmost_verified":true,"pid":123,"sinapis_timing":{"preflight_us":2000,"launch_app_us":3000,"foreground_us":6000,"stages_ms":{"ls_query":1,"rbs_before":1,"spawn":3,"pid_queries":2,"pid_ready":2,"foreground_confirm":5,"total":11}}}}`)
			default:
				t.Error("unexpected method", req.Method)
			}
		default:
			t.Error("unexpected request", r.URL)
		}
	}))
	defer vm.Close()
	client, err := guest.New(vm.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	bridge := httptest.NewServer(client.BridgeHandler())
	defer bridge.Close()
	var out bytes.Buffer
	if err := run(t.Context(), bridge.URL, image, "dev.hello", &out); err != nil {
		t.Fatal(err, out.String())
	}
	var got struct {
		Runtime          guest.AgentRuntime
		Launch           guest.LaunchResult
		Timing           guest.LaunchTiming
		HostForegroundMS *int64 `json:"host_foreground_ms"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Runtime.Instance != "new" || !got.Launch.FrontmostVerified || got.HostForegroundMS == nil ||
		got.Timing.Guest == nil || got.Timing.Guest.StagesMS == nil || got.Timing.Guest.StagesMS.Total != 11 {
		t.Fatal(err, out.String())
	}
	if image != "" {
		if err := run(t.Context(), bridge.URL, image, "", io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if launches.Load() != 1 || uploads.Load() != applies.Load() || image != "" && applies.Load() != 1 || image == "" && applies.Load() != 0 {
		t.Fatal(uploads.Load(), applies.Load(), launches.Load())
	}
}
