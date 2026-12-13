package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestEncryptedIPARejectedBeforeAnyGuestCall(t *testing.T) {
	data := testfixture.Archive(t,
		testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
		testfixture.Entry{Name: "Payload/Example.app/Example", Data: testfixture.MachO(true)})
	// A nil client makes any accidental upload or RPC fail the test immediately.
	result, err := Install(context.Background(), nil, testfixture.File(t, data), true, nil)
	if !errors.Is(err, ipa.ErrEncrypted) || result.Installed || result.Launched {
		t.Fatalf("encrypted archive: %+v, %v", result, err)
	}
}

func TestUnsignedIPARejectedBeforeAnyGuestCall(t *testing.T) {
	data := testfixture.Archive(t,
		testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
		testfixture.Entry{Name: "Payload/Example.app/Example", Data: testfixture.UnsignedMachO()})
	result, err := Install(context.Background(), nil, testfixture.File(t, data), true, nil)
	if !errors.Is(err, ipa.ErrUnsigned) || result.Installed || result.Launched || result.App.CodeSigned {
		t.Fatalf("unsigned archive: %+v, %v", result, err)
	}
}

func TestInstallProtocolAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, fail                   string
		want                         []string
		installed, launched, wantErr bool
	}{
		{"success", "", []string{"health", "device.info", "upload", "apps.install", "apps.launch"}, true, true, false},
		{"pinned vphoned", "", []string{"health", "upload", "apps.install", "apps.launch"}, true, true, false},
		{"health facts", "", []string{"health", "upload", "apps.install", "apps.launch"}, true, true, false},
		{"late foreground", "pending", []string{"health", "device.info", "upload", "apps.install", "apps.launch", "apps.foreground"}, true, true, false},
		{"version failure", "device.info", []string{"health", "device.info"}, false, false, true},
		{"upload failure", "upload", []string{"health", "device.info", "upload"}, false, false, true},
		{"install failure", "apps.install", []string{"health", "device.info", "upload", "apps.install"}, false, false, true},
		{"launch failure", "apps.launch", []string{"health", "device.info", "upload", "apps.install", "apps.launch"}, true, false, true},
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
				if r.URL.Path == "/v1/health" {
					calls = append(calls, "health")
					switch tc.name {
					case "pinned vphoned":
						io.WriteString(w, `{"name":"vphoned","api_version":1,"status":"ok","instance":"first","ios":"26.6.2","binary_hash":"`+guest.Vphoned2171SHA256+`"}`)
					case "health facts":
						io.WriteString(w, `{"name":"vphoned","api_version":1,"status":"ok","instance":"second","ios":"26.6.2","sinapis_device":{"ios_version":"26.6.2","product_type":"iPhone16,2"}}`)
					default:
						io.WriteString(w, `{"ok":true}`)
					}
					return
				}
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
				result := installAcknowledgement("dev.sinapis.example")
				if request.Method == "device.info" {
					result = json.RawMessage(`{"ios_version":"27.0.1"}`)
				}
				if request.Method == "apps.launch" {
					result = json.RawMessage(`{"pid":42,"frontmost_verified":true}`)
					if tc.fail == "pending" {
						result = json.RawMessage(`{"pid":0,"frontmost_verified":false}`)
					}
				}
				if request.Method == "apps.foreground" {
					result = json.RawMessage(`{"bundle_id":"dev.sinapis.example","verified":true,"pid":42,"source":"frontboard"}`)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": result})
			}))
			defer srv.Close()
			client, err := guest.New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			var stages []string
			result, err := Install(context.Background(), client, path, true, func(stage string, _ float32) {
				if len(stages) == 0 || stages[len(stages)-1] != stage {
					stages = append(stages, stage)
				}
			})
			if tc.fail == "pending" && !reflect.DeepEqual(stages, []string{
				"检查 IPA", "核对客体版本和设备能力", "上传 IPA", "等待客体确认 IPA 写入", "在 iOS 客体中安装", "启动应用", "核实应用前台状态",
			}) {
				t.Fatalf("deployment stages: %v", stages)
			}
			if tc.fail == "pending" && (!result.FrontmostVerified || result.PID != 42) {
				t.Fatalf("lost verified foreground observation: %+v", result)
			}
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

func installAcknowledgement(bundleID string) json.RawMessage {
	data, _ := json.Marshal(guest.InstallResult{
		BundleID: bundleID, BundlePath: "/var/containers/Bundle/Application/uuid/Example.app",
		BundleContainer: "/var/containers/Bundle/Application/uuid", DataContainer: "/var/mobile/Containers/Data/Application/uuid",
		Containerized: true, Method: "LSApplicationWorkspace", Message: "Installed", Registration: "User",
		Plugins: []json.RawMessage{}, UnregisteredPlugins: []json.RawMessage{},
	})
	return data
}

// Model a transport that exposes the response before its request writer has
// performed the final drain. That late read must not publish upload progress.
type lateDrainGuest struct{ reader io.Reader }

func (g *lateDrainGuest) Upload(_ context.Context, _ string, r io.Reader, n int64) error {
	g.reader = r
	_, err := io.CopyN(io.Discard, r, n)
	return err
}
func (g *lateDrainGuest) RPC(_ context.Context, method string, _ any) (json.RawMessage, error) {
	if method == "device.info" {
		return json.RawMessage(`{"ios_version":"27.0.1"}`), nil
	}
	return installAcknowledgement("dev.sinapis.example"), nil
}

func TestUploadProgressEndsBeforeInstallationReturns(t *testing.T) {
	g := &lateDrainGuest{}
	path := testfixture.File(t, testfixture.IPA(t, plist.BinaryFormat))
	var updates []string
	result, err := Install(context.Background(), g, path, false, func(stage string, _ float32) { updates = append(updates, stage) })
	if err != nil || !result.Installed {
		t.Fatalf("install=%+v %v", result, err)
	}
	count := len(updates)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = io.Copy(io.Discard, g.reader) }()
	<-done
	if len(updates) != count {
		t.Fatal("late HTTP request drain emitted progress after install")
	}
}

type scriptedGuest struct {
	install, launch json.RawMessage
	deviceInfo      json.RawMessage
	calls           []string
	afterInstall    func()
}

func (g *scriptedGuest) Upload(_ context.Context, _ string, reader io.Reader, _ int64) error {
	g.calls = append(g.calls, "upload")
	_, err := io.Copy(io.Discard, reader)
	return err
}

func (g *scriptedGuest) RPC(_ context.Context, method string, _ any) (json.RawMessage, error) {
	g.calls = append(g.calls, method)
	if method == "device.info" {
		if g.deviceInfo != nil {
			return g.deviceInfo, nil
		}
		return json.RawMessage(`{"ios_version":"27.0.1"}`), nil
	}
	if method == "apps.install" {
		if g.afterInstall != nil {
			g.afterInstall()
		}
		return g.install, nil
	}
	return g.launch, nil
}

func TestInstallResultEvidence(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		install, launch            json.RawMessage
		installed, launched, front bool
		warning, wantErr           bool
		calls                      int
	}{
		{"wrong app", installAcknowledgement("dev.sinapis.other"), nil, false, false, false, false, true, 3},
		{"null install", json.RawMessage(`null`), nil, false, false, false, false, true, 3},
		{"empty install", json.RawMessage(`{}`), nil, false, false, false, false, true, 3},
		{"null launch", installAcknowledgement("dev.sinapis.example"), json.RawMessage(`null`), true, false, false, false, true, 4},
		{"unconfirmed launch", installAcknowledgement("dev.sinapis.example"), json.RawMessage(`{"pid":0,"frontmost_verified":false}`), true, false, false, false, true, 5},
		{"process started", installAcknowledgement("dev.sinapis.example"), json.RawMessage(`{"pid":22,"frontmost_verified":false,"warning":"foreground unavailable"}`), true, true, false, true, false, 4},
		{"foreground verified", installAcknowledgement("dev.sinapis.example"), json.RawMessage(`{"pid":22,"frontmost_verified":true}`), true, true, true, false, false, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &scriptedGuest{install: tc.install, launch: tc.launch}
			p := testfixture.File(t, testfixture.IPA(t, plist.XMLFormat))
			result, err := Install(context.Background(), g, p, true, nil)
			if (err != nil) != tc.wantErr || result.Installed != tc.installed || result.Launched != tc.launched ||
				result.FrontmostVerified != tc.front || (result.Warning != "") != tc.warning || len(g.calls) != tc.calls {
				t.Fatalf("result=%+v calls=%v error=%v", result, g.calls, err)
			}
		})
	}
}

func TestCancelAfterInstallKeepsPartialSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := &scriptedGuest{install: installAcknowledgement("dev.sinapis.example"), afterInstall: cancel}
	p := testfixture.File(t, testfixture.IPA(t, plist.XMLFormat))
	result, err := Install(ctx, g, p, true, nil)
	if !errors.Is(err, context.Canceled) || !result.Installed || result.Launched || len(g.calls) != 3 {
		t.Fatalf("result=%+v calls=%v error=%v", result, g.calls, err)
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
