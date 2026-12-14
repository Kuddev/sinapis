package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentUpdateViaBridge(t *testing.T) {
	for _, tc := range []struct {
		name          string
		puts, applies int32
		success       bool
	}{
		{"restart", 1, 1, true}, {"windows-resigned", 1, 1, true}, {"lost-reply", 1, 1, true},
		{"same-instance", 1, 1, false}, {"rollback", 1, 1, false},
		{"changed", 1, 0, false}, {"unknown", 0, 0, false},
		{"already", 0, 0, true}, {"missing-device", 0, 0, false},
		{"wrong-ios", 0, 0, false}, {"rejected", 1, 1, false}, {"wrong-id", 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var puts, applies atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/health":
					hash, instance, version := Vphoned2171SHA256, "one", "26.6.2"
					switch tc.name {
					case "windows-resigned":
						hash = windowsVphoned2171SHA256
					case "wrong-ios":
						version = "26.5"
					case "unknown":
						hash = "unknown"
					case "already", "missing-device":
						hash = SinapisVphonedSHA256
					case "changed":
						if puts.Load() != 0 {
							instance = "other"
						}
					}
					if applies.Load() > 0 {
						if tc.name != "same-instance" {
							instance = "two"
						}
						if tc.name != "rollback" {
							hash = SinapisVphonedSHA256
						}
					}
					h := map[string]any{"name": "vphoned", "status": "ok", "api_version": 1, "binary_hash": hash, "instance": instance, "ios": version}
					if hash == SinapisVphonedSHA256 && tc.name != "missing-device" {
						h["sinapis_device"] = map[string]string{"ios_version": version, "product_type": "iPhone17,3"}
					}
					json.NewEncoder(w).Encode(h)
				case "/v1/files/content":
					puts.Add(1)
					data, err := io.ReadAll(r.Body)
					if err != nil || r.Method != "PUT" || r.URL.Query().Get("path") != agentStagingPath || string(data) != "image" {
						t.Error(r.Method, r.URL, err)
					}
					fmt.Fprintf(w, `{"result":{"path":%q,"size":5}}`, agentStagingPath)
				case "/v1/rpc":
					applies.Add(1)
					var req struct {
						Method string
						Params map[string]string
						ID     uint64
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "agent.apply_update" || req.Params["sha256"] != SinapisVphonedSHA256 || len(req.Params) != 1 {
						t.Error(req, err)
					}
					switch tc.name {
					case "rejected":
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprintf(w, `{"id":%d,"error":{"code":"invalid_request"}}`, req.ID)
					case "wrong-id":
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprintf(w, `{"id":%d,"error":{"code":"invalid_request"}}`, req.ID+1)
					case "lost-reply":
						io.WriteString(w, `{"result":`)
					default:
						io.WriteString(w, `{"result":{"restarting":true}}`)
					}
				default:
					t.Error(r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			upstream, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer upstream.Close()
			bridge := httptest.NewServer(upstream.BridgeHandler())
			defer bridge.Close()
			c, err := New(bridge.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if tc.name == "same-instance" {
				ctx, cancel = context.WithTimeout(ctx, 800*time.Millisecond)
				defer cancel()
			}
			h, err := c.applyAgent(ctx, []byte("image"))
			var rejection *RPCRejection
			if tc.name == "rejected" && (!errors.As(err, &rejection) || rejection.Code != "invalid_request") {
				t.Fatal("expected the guest's explicit rejection", err)
			}
			if (err == nil) != tc.success || puts.Load() != tc.puts || applies.Load() != tc.applies ||
				tc.success && h.Hash != SinapisVphonedSHA256 || tc.name == "rollback" && !strings.Contains(err.Error(), "2.17.1") {
				t.Fatal(h, err, puts.Load(), applies.Load())
			}
		})
	}
}

func TestAgentUpdateRejectsUnpinnedBytesBeforeDial(t *testing.T) {
	c := &Client{}
	for _, image := range [][]byte{nil, make([]byte, SinapisVphonedSize)} {
		if _, err := c.UpdateSinapisAgent(t.Context(), image); err == nil {
			t.Fatal("accepted unpinned binary")
		}
	}
}
