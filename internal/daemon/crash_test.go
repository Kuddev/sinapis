package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestGuestControlCrash(t *testing.T) {
	const path = "/var/mobile/Library/Logs/CrashReporter/App.ips"
	const report = `{"incident_id":"private-incident","termination":{"namespace":"DYLD","details":["Library not loaded: @rpath/Test.dylib"]}}`
	httpd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Method string
			ID     uint64
			Params struct{ Path string }
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Method != "logs.crash" || q.Params.Path != path {
			t.Error("wrong guest request")
		}
		json.NewEncoder(w).Encode(map[string]any{"id": q.ID, "result": map[string]any{"path": path, "content": report, "encoding": "utf-8", "bytes": len(report), "truncated": false}})
	}))
	defer httpd.Close()
	c, err := guest.New(httpd.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	m := NewManager(t.TempDir())
	s, err := m.library.Create(vm.Spec{Name: "phone", System: "ios", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	p := &process{record: vm.Record{Spec: s, GuestReady: true, State: "running"}, channels: &nativeChannels{probe: iosProbe{client: c}}, done: make(chan struct{})}
	m.active[s.ID] = p
	req := uiapi.Request{ID: s.ID, Action: "vm.guest.crash", Name: path}
	out, err := m.GuestControl(t.Context(), req)
	data := string(out.ResultJSON)
	if err != nil || !strings.Contains(data, "dyld_missing_library") || strings.Contains(data, "private-incident") || strings.Contains(data, path) {
		t.Fatal(err, data)
	}
	req.Path = "/tmp/host"
	if _, err := m.GuestControl(t.Context(), req); err == nil {
		t.Fatal("host path accepted")
	}
	req.Path = ""
	req.Endpoint = httpd.URL
	if _, err := m.GuestControl(t.Context(), req); err == nil {
		t.Fatal("endpoint override accepted")
	}
}
