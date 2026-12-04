package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestInstallProtocolAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, fail                   string
		want                         []string
		installed, launched, wantErr bool
	}{
		{"success", "", []string{"upload", "apps.install", "apps.launch"}, true, true, false},
		{"upload failure", "upload", []string{"upload"}, false, false, true},
		{"install failure", "apps.install", []string{"upload", "apps.install"}, false, false, true},
		{"launch failure", "apps.launch", []string{"upload", "apps.install", "apps.launch"}, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := testfixture.IPA(t, plist.BinaryFormat)
			path := testfixture.File(t, data)
			var mu sync.Mutex
			var calls []string
			guestPath := ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "PUT" && r.URL.Path == "/v1/files/content" {
					calls = append(calls, "upload")
					guestPath = r.URL.Query().Get("path")
					if !strings.HasPrefix(guestPath, "/var/root/Library/Caches/sinapis-") || !strings.HasSuffix(guestPath, ".ipa") {
						t.Errorf("bad guest path: %q", guestPath)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					if r.ContentLength != int64(len(data)) || !bytes.Equal(body, data) {
						t.Error("upload body or content length changed")
					}
					if tc.fail == "upload" {
						http.Error(w, "upload rejected", 400)
						return
					}
					io.WriteString(w, `{"ok":true}`)
					return
				}
				var request struct {
					Method string            `json:"method"`
					Params map[string]string `json:"params"`
					ID     uint64            `json:"id"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					http.Error(w, "bad request", 400)
					return
				}
				calls = append(calls, request.Method)
				if request.Method == "apps.install" && request.Params["path"] != guestPath {
					t.Error("install did not use uploaded path")
				}
				if request.Method == "apps.launch" && request.Params["bundle_id"] != "dev.sinapis.example" {
					t.Error("wrong app launched")
				}
				if request.Method == tc.fail {
					json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "error": map[string]string{"message": "test rejection"}})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": map[string]any{"ok": true}})
			}))
			defer srv.Close()
			client, err := guest.New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			result, err := Install(context.Background(), client, path, true, nil)
			if (err != nil) != tc.wantErr || result.Installed != tc.installed || result.Launched != tc.launched {
				t.Fatalf("result=%+v, error=%v", result, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(calls, tc.want) {
				t.Fatalf("calls=%v, want=%v", calls, tc.want)
			}
		})
	}
}

func TestInvalidIPADoesNotContactGuest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	client, err := guest.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := Install(context.Background(), client, testfixture.File(t, []byte("invalid")), true, nil); err == nil {
		t.Fatal("accepted invalid IPA")
	}
	if called {
		t.Fatal("invalid IPA reached guest")
	}
}
