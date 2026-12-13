package guest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const installReply = `{"bundle_id":"dev.sinapis.example","bundle_path":"/var/containers/Bundle/Application/uuid/Example.app","bundle_container":"/var/containers/Bundle/Application/uuid","data_container":"/var/mobile/Containers/Data/Application/uuid","containerized":true,"method":"LSApplicationWorkspace","msg":"Installed dev.sinapis.example as a User app.","registration":"User","plugins":[],"unregistered_plugins":[],"upgraded":false}`

func TestDecodeAppDevice(t *testing.T) {
	for _, tc := range []struct {
		extra string
		want  map[string]bool
	}{
		{`"capabilities":["apps.install"]`, map[string]bool{}},
		{`"device_capabilities":["gps"]`, map[string]bool{"gps": true}},
		{`"device_capabilities":{"arm64e":false}`, map[string]bool{"arm64e": false}},
		{`"device_capabilities":{"gps":null}`, nil},
		{`"device_capabilities":[1]`, nil},
	} {
		version, got, err := DecodeAppDevice(json.RawMessage(`{"ios_version":"26.6",` + tc.extra + `}`))
		if (err == nil) != (tc.want != nil) || !reflect.DeepEqual(got, tc.want) || err == nil && version != "26.6" {
			t.Fatal(tc.extra, version, got, err)
		}
	}
}

func TestAppsPagination(t *testing.T) {
	var requests []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     uint64         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Method != "apps.list" || r.URL.Path != "/v1/rpc" {
			t.Errorf("unexpected request: %s %s", request.Method, r.URL)
		}
		requests = append(requests, request.Params)
		page := AppsPage{Apps: []App{{BundleID: "dev.sinapis.one", Name: "One", Type: "user", State: "not_running"}}, Total: 2, Truncated: true, NextCursor: "1"}
		if request.Params["cursor"] == "1" {
			page = AppsPage{Apps: []App{{BundleID: "dev.sinapis.two", Name: "Two", Type: "user", State: "running", PID: 23}}, Total: 2}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": page})
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	page, err := c.Apps(context.Background(), "user", "", 1)
	if err != nil || !page.Truncated || page.NextCursor != "1" || len(page.Apps) != 1 {
		t.Fatalf("first page: %+v %v", page, err)
	}
	page, err = c.Apps(context.Background(), "user", page.NextCursor, 1)
	if err != nil || page.Truncated || page.NextCursor != "" || page.Apps[0].PID != 23 {
		t.Fatalf("last page: %+v %v", page, err)
	}
	want := []map[string]any{{"filter": "user", "limit": float64(1)}, {"filter": "user", "limit": float64(1), "cursor": "1"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("requests=%v, want=%v", requests, want)
	}
}

func TestAppsRejectsMalformedPages(t *testing.T) {
	for _, tc := range []struct{ name, result string }{
		{"null", `null`},
		{"missing total", `{"apps":[],"truncated":false}`},
		{"null entries", `{"apps":null,"total":0,"truncated":false}`},
		{"bad type", `{"apps":[],"total":"0","truncated":false}`},
		{"invalid total", `{"apps":[],"total":-1,"truncated":false}`},
		{"empty continuation", `{"apps":[],"total":3,"truncated":true,"next_cursor":"1"}`},
		{"incomplete continuation", `{"apps":[{"bundle_id":"x","type":"user","state":"not_running"}],"total":3,"truncated":true}`},
		{"repeated cursor", `{"apps":[{"bundle_id":"x","type":"user","state":"not_running"}],"total":3,"truncated":true,"next_cursor":"2"}`},
		{"inconsistent running state", `{"apps":[{"bundle_id":"x","type":"user","state":"running","pid":0}],"total":1,"truncated":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, `{"id":1,"result":`+tc.result+`}`)
			}))
			defer srv.Close()
			c, err := New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err := c.Apps(context.Background(), "all", "2", 10); err == nil {
				t.Fatal("malformed page accepted")
			}
		})
	}
}

func TestTypedInstallAndLaunch(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     uint64            `json:"id"`
			Method string            `json:"method"`
			Params map[string]string `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		methods = append(methods, request.Method)
		result := json.RawMessage(installReply)
		if request.Method == "apps.install" && request.Params["path"] != "/tmp/app.ipa" {
			t.Error("install path changed")
		}
		if request.Method == "apps.launch" {
			if request.Params["bundle_id"] != "dev.sinapis.example" {
				t.Error("launch bundle ID changed")
			}
			result = json.RawMessage(`{"pid":42,"frontmost_verified":false,"warning":"App process started, but foreground state could not be confirmed"}`)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": result})
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	installed, err := c.Install(context.Background(), "/tmp/app.ipa")
	if err != nil || installed.BundleID != "dev.sinapis.example" || installed.Registration != "User" {
		t.Fatalf("install=%+v: %v", installed, err)
	}
	launched, err := c.Launch(context.Background(), installed.BundleID)
	if err != nil || !launched.Started() || launched.FrontmostVerified || launched.PID != 42 || launched.Warning == "" {
		t.Fatalf("launch=%+v: %v", launched, err)
	}
	if !reflect.DeepEqual(methods, []string{"apps.install", "apps.launch"}) {
		t.Fatalf("methods=%v", methods)
	}
}

func TestDecodeLaunchEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		wantErr     bool
		frontmost   bool
		warning     bool
	}{
		{"foreground", `{"pid":0,"frontmost_verified":true}`, false, true, false},
		{"process only", `{"pid":18,"frontmost_verified":false}`, false, false, true},
		{"unconfirmed", `{"pid":0,"frontmost_verified":false}`, true, false, false},
		{"reported failure", `{"pid":0,"frontmost_verified":true,"error":"failed"}`, true, false, false},
		{"null", `null`, true, false, false},
		{"empty", `{}`, true, false, false},
		{"null pid", `{"pid":null,"frontmost_verified":true}`, true, false, false},
		{"null verification", `{"pid":10,"frontmost_verified":null}`, true, false, false},
		{"bad verification", `{"pid":10,"frontmost_verified":"true"}`, true, false, false},
		{"negative pid", `{"pid":-1,"frontmost_verified":true}`, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeLaunch(json.RawMessage(tc.reply))
			if (err != nil) != tc.wantErr || got.FrontmostVerified != tc.frontmost || (got.Warning != "") != tc.warning {
				t.Fatalf("result=%+v error=%v", got, err)
			}
		})
	}
}

func TestLaunchVerifiesOneLateScene(t *testing.T) {
	const pending = `{"pid":0,"frontmost_verified":false}`
	const scene = `{"bundle_id":"dev.sinapis.example","pid":729,"verified":true,"source":"frontboard"}`
	for _, tc := range []struct {
		name, launch, foreground string
		want, read               bool
	}{
		{"late", pending, scene, true, true},
		{"other app", pending, strings.Replace(scene, "example", "other", 1), false, true},
		{"inferred", pending, strings.Replace(scene, "true", "false", 1), false, true},
		{"no process", pending, strings.Replace(scene, "729", "0", 1), false, true},
		{"missing source", pending, strings.Replace(scene, "frontboard", "", 1), false, true},
		{"guest error", pending, strings.Replace(scene, "{", `{"error":"failed",`, 1), false, true},
		{"malformed", pending, "null", false, true},
		{"explicit failure", `{"pid":0,"frontmost_verified":false,"error":"failed"}`, scene, false, false},
		{"invalid launch", `{"pid":0}`, scene, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := false
			fetch := func(_ context.Context, method string, _ any) (json.RawMessage, error) {
				if read || method != "apps.foreground" {
					t.Fatalf("unexpected RPC %s", method)
				}
				read = true
				return json.RawMessage(tc.foreground), nil
			}
			r, err := ConfirmLaunch(t.Context(), fetch, "dev.sinapis.example", json.RawMessage(tc.launch))
			if (err == nil) != tc.want || r.Started() != tc.want || read != tc.read || tc.want && (!r.FrontmostVerified || r.PID != 729) {
				t.Fatal(r, err, read)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ConfirmLaunch(ctx, nil, "dev.sinapis.example", json.RawMessage(pending)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDecodeInstallRequiresAcknowledgement(t *testing.T) {
	for _, reply := range []string{
		`null`, `{}`, `{"ok":true}`, `[]`, `false`,
		strings.Replace(installReply, `"dev.sinapis.example"`, `null`, 1),
		strings.Replace(installReply, `"containerized":true`, `"containerized":"true"`, 1),
		strings.Replace(installReply, `"registration":"User"`, `"registration":"Other"`, 1),
	} {
		if _, err := DecodeInstall(json.RawMessage(reply)); err == nil {
			t.Fatalf("accepted invalid install acknowledgement %s", reply)
		}
	}
}

func TestDecodeInstallAcceptsGuestRegistrationCase(t *testing.T) {
	for _, registration := range []string{"User", "user", "System", "system"} {
		t.Run(registration, func(t *testing.T) {
			reply := strings.Replace(installReply, `"registration":"User"`, `"registration":"`+registration+`"`, 1)
			got, err := DecodeInstall(json.RawMessage(reply))
			if err != nil || got.Registration != registration || got.BundleID != "dev.sinapis.example" {
				t.Fatalf("install acknowledgement = %+v, %v", got, err)
			}
		})
	}
}

func TestTypedMethodsPropagateFailureAndCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "guest unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	operations := []func(context.Context) error{
		func(ctx context.Context) error { _, e := c.Apps(ctx, "", "", 0); return e },
		func(ctx context.Context) error { _, e := c.Install(ctx, "/tmp/app.ipa"); return e },
		func(ctx context.Context) error { _, e := c.Launch(ctx, "dev.sinapis.example"); return e },
	}
	for _, operation := range operations {
		if err := operation(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
			t.Fatalf("HTTP error lost: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := operation(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation lost: %v", err)
		}
	}
}
