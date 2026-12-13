package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestGuestControlAgent(t *testing.T) {
	m := NewManager(t.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "desk", System: "macos", Engine: "sinapis-ios", Directory: t.TempDir(), Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	close(ready)
	p := &process{record: vm.Record{Spec: spec, State: "starting"}, done: make(chan struct{}), channels: &nativeChannels{ready: ready}}
	m.active[spec.ID] = p
	dir := t.TempDir()
	path := filepath.Join(dir, "out")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, method, name, reply string }{
		{"health", "health", "", "ok"},
		{"version", "system.version", "", `{"version":"26.6"}`},
		{"resolution", "display.info", "", `{"width":1920,"height":1080}`},
		{"launch", "apps.launch", "org.test", `{"pid":9}`},
		{"download", "files.read", "bad", ""},
		{"download", "files.read", "good", ""},
		{"upload", "files.write", "saved", ""},
		{"screenshot", "display.screenshot", "200", ""},
		{"shutdown", "system.shutdown", "", "ok"},
	} {
		host, remote := net.Pipe()
		p.channels.probe = agentProbe{os: "macos", dial: func(_ context.Context, port uint32) (net.Conn, error) {
			if port != 6201 {
				return nil, fmt.Errorf("port %d", port)
			}
			return host, nil
		}}
		done := make(chan error, 1)
		go func() {
			defer remote.Close()
			h := &pb.Handshake{AgentVersion: "1.0", Os: "macos", Capabilities: []string{tc.method}}
			if err := agentproto.Write(remote, &pb.Envelope{Message: &pb.Envelope_Handshake{Handshake: h}}); err != nil {
				done <- err
				return
			}
			for i := 0; ; i++ {
				msg, err := agentproto.Read(remote)
				if err != nil {
					done <- err
					return
				}
				rpc := msg.GetRequest()
				if rpc.GetMethod() != tc.method {
					done <- fmt.Errorf("got %s", rpc.GetMethod())
					return
				}
				data := []byte(tc.reply)
				more := false
				switch tc.action {
				case "launch":
					if string(rpc.Payload) != `{"id":"org.test"}` {
						done <- fmt.Errorf("bad launch")
						return
					}
				case "screenshot":
					data, _ = json.Marshal(guest.Screenshot{MIMEType: "image/png", Width: 3, Height: 2, Bytes: img.Len(), Data: img.Bytes()})
				case "download", "upload":
					var b struct {
						Path   string
						Data   []byte
						Offset int
						SHA256 string
					}
					digest := fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))
					if json.Unmarshal(rpc.Payload, &b) != nil || b.Path != tc.name || b.Offset != 3*i {
						done <- fmt.Errorf("file request %s", rpc.Payload)
						return
					}
					if tc.action == "upload" && (i == 0 && string(b.Data) != "abc" || i == 1 && b.SHA256 != digest) {
						done <- fmt.Errorf("bad upload")
						return
					}
					if i == 0 {
						more = true
						data = []byte(`{"offset":0,"data":"YWJj"}`)
						if tc.action == "upload" {
							data = []byte(`{"offset":3}`)
						}
					} else {
						if tc.name == "bad" {
							digest = "bad"
						}
						data = []byte(fmt.Sprintf(`{"offset":3,"sha256":"%s"}`, digest))
					}
				}
				err = agentproto.Write(remote, &pb.Envelope{Message: &pb.Envelope_Response{Response: &pb.Response{Id: rpc.Id, Payload: data}}})
				if !more || err != nil {
					if tc.action == "shutdown" {
						m.mu.Lock()
						p.record.State = "stopped"
						close(p.done)
						m.mu.Unlock()
					}
					done <- err
					return
				}
			}
		}()
		r := uiapi.Request{ID: spec.ID, Action: "vm.guest." + tc.action, Name: tc.name, Path: path}
		if tc.action == "health" {
			if _, err := m.GuestControl(ctx, uiapi.Request{Action: "vm.guest.version", ID: spec.ID}); err == nil {
				t.Fatal("premature operation")
			}
		}
		if tc.action == "version" {
			p.restoring = true
			if _, err := m.GuestControl(ctx, r); err == nil {
				t.Fatal("during restore")
			}
			p.restoring = false
			p.control.Lock()
			if _, err := m.GuestControl(ctx, r); err == nil {
				t.Fatal("concurrent control")
			}
			p.control.Unlock()
		}
		if tc.action == "screenshot" {
			r.Path = path + ".png"
		}
		event, err := m.GuestControl(ctx, r)
		if err != nil && tc.name != "bad" {
			t.Fatalf("%s: %v", tc.action, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if tc.name == "bad" {
			entries, _ := os.ReadDir(dir)
			if err == nil || len(entries) != 0 {
				t.Fatal("invalid file was published")
			}
			continue
		}
		if !json.Valid(event.ResultJSON) || strings.Contains(string(event.ResultJSON), dir) || strings.Contains(string(event.ResultJSON), "data") || event.Launched != (tc.action == "launch") {
			t.Fatal(tc.action, event)
		}
		if tc.action == "screenshot" {
			got, e := os.ReadFile(r.Path)
			if e != nil || !bytes.Equal(got, img.Bytes()) {
				t.Fatal(e)
			}
		}
	}
}

func BenchmarkGuestControlHealth(b *testing.B) {
	m := NewManager(b.TempDir())
	spec, err := m.library.Create(vm.Spec{Name: "phone", System: "ios", Engine: "sinapis-ios", Directory: b.TempDir(), Runtime: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	ready := make(chan struct{})
	close(ready)
	m.active[spec.ID] = &process{record: vm.Record{Spec: spec, State: "running", GuestReady: true}, done: make(chan struct{}),
		channels: &nativeChannels{ready: ready, probe: warmHealthProbe{health: func(context.Context) error { return nil }}}}
	req := uiapi.Request{ID: spec.ID, Action: "vm.guest.health"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := m.GuestControl(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

func TestGuestControlUsesLiveGeneration(t *testing.T) {
	m := NewManager(t.TempDir()) // No vm.toml read is needed for an active UUID.
	const id = "019acfa1-65a0-7000-8000-000000000001"
	ready := make(chan struct{})
	close(ready)
	calls := 0
	p := &process{record: vm.Record{Spec: vm.Spec{ID: id}, State: "starting"}, done: make(chan struct{}),
		channels: &nativeChannels{ready: ready, probe: warmHealthProbe{health: func(context.Context) error { calls++; return nil }}}}
	m.active[id] = p
	req := uiapi.Request{ID: id, Action: "vm.guest.health"}
	if _, err := m.GuestControl(t.Context(), req); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	p.control.Lock()
	if _, err := m.GuestControl(t.Context(), uiapi.Request{ID: id, Action: "vm.guest.launch"}); err == nil || !strings.Contains(err.Error(), "另一项控制") {
		t.Fatal("launch bypassed exclusive control", err)
	}
	p.control.Unlock()
	m.active[id] = &process{record: p.record}
	if _, err := m.GuestControl(t.Context(), req); err == nil || calls != 1 {
		t.Fatal("reused health from replaced process", err, calls)
	}
	for _, name := range []string{"../bad", strings.Repeat("0", 32)} {
		m.active[name] = p
		req.ID = name
		if _, err := m.GuestControl(t.Context(), req); err == nil || calls != 1 {
			t.Fatal("noncanonical ID bypassed library validation", err, calls)
		}
	}
}
