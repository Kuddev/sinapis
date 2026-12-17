package apiv1

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/eventbus"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type backendFixture struct {
	calls        atomic.Int32
	displayScale atomic.Int32
}

func (f *backendFixture) Load(context.Context) (uiapi.Snapshot, error) {
	return uiapi.Snapshot{Revision: 17, Settings: uiapi.Settings{LimitMBps: 42}, Devices: []uiapi.Device{{ID: "vm", Name: "Fixture"}}}, nil
}
func (f *backendFixture) Run(ctx context.Context, r uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	f.calls.Add(1)
	f.displayScale.Store(int32(r.Resources.DisplayScale))
	if r.Name == "wait" {
		<-ctx.Done()
		return uiapi.Event{}, ctx.Err()
	}
	emit(uiapi.Event{Task: &uiapi.Task{ID: "task", DeviceID: "vm", State: "running"}})
	if r.Action == "ipa.install" {
		return uiapi.Event{Installed: true, BundleID: "org.fixture"}, errors.New("launch failed")
	}
	snap, _ := f.Load(ctx)
	return uiapi.Event{Snapshot: &snap, Stage: r.Action}, nil
}

func TestProvisionDisplayScaleCrossesAPIAndIsValidated(t *testing.T) {
	c, _, backend := startAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Run(ctx, uiapi.Request{Action: "provision", Resources: uiapi.Resources{DisplayScale: 3}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := backend.displayScale.Load(); got != 3 {
		t.Fatalf("API converted display scale %d; want 3", got)
	}
	if _, err := c.Run(ctx, uiapi.Request{Action: "provision", Resources: uiapi.Resources{DisplayScale: 4}}, nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid display scale returned %v", err)
	}
	if calls := backend.calls.Load(); calls != 1 {
		t.Fatalf("invalid display scale reached backend; calls=%d", calls)
	}
}

func startAPI(t *testing.T) (*Client, *Server, *backendFixture) {
	t.Helper()
	root, err := os.MkdirTemp("", "sp-api-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bus, err := eventbus.Open(filepath.Join(root, "events"))
	if err != nil {
		t.Fatal(err)
	}
	writer, err := audit.Open(filepath.Join(root, "audit"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &backendFixture{}
	s := &Server{Backend: fixture, Tokens: &Tokens{}, Bus: bus, Audit: writer}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, s) }()
	c := NewClient(root)
	c.NoStart = true
	t.Cleanup(func() {
		c.Close()
		cancel()
		<-done
		l.Close()
		bus.Close()
		writer.Close()
	})
	return c, s, fixture
}

func TestLocalAPIDirectoriesAreIsolated(t *testing.T) {
	first, _, firstBackend := startAPI(t)
	second, _, secondBackend := startAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, client := range []*Client{first, second} {
		if _, err := client.Load(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, client := range []*Client{first, second, second} {
		if _, err := client.Run(ctx, uiapi.Request{Action: "refresh"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if firstBackend.calls.Load() != 1 || secondBackend.calls.Load() != 2 {
		t.Fatalf("requests crossed data directories: first=%d second=%d",
			firstBackend.calls.Load(), secondBackend.calls.Load())
	}
}

func TestMacProvisionPlanScope(t *testing.T) {
	for _, action := range []string{"provision.plan", "provision"} {
		p, ok := route(action)
		if !ok || p.service != "Vms" || p.scope != "install" || p.write != (action == "provision") {
			t.Fatal(action, p)
		}
	}
}

func TestCompactRequiresOperateAndRestrictsToolOverride(t *testing.T) {
	c, s, backend := startAPI(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ scope, runtime string }{{"read", ""}, {"operate", t.TempDir()}} {
		token, err := s.Tokens.Issue("client", tc.scope)
		if err != nil {
			t.Fatal(err)
		}
		stream, err := pb.NewVmsClient(conn).Run(bearer(ctx, token), &pb.Operation{Action: "vm.compact", Id: "vm", Runtime: tc.runtime})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied || backend.calls.Load() != 0 {
			t.Fatal(tc.scope, err)
		}
	}
}

func TestTaskInstallBindingRequiresInstallPermission(t *testing.T) {
	c, s, backend := startAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.Tokens.Issue("operator", "read", "operate")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := pb.NewTasksClient(conn).Run(bearer(ctx, token), &pb.Operation{Action: "task.attach-install", Id: "task", Path: "/install.json"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied || backend.calls.Load() != 0 {
		t.Fatal("operate scope changed install inputs", err)
	}
	if _, err := c.Run(ctx, uiapi.Request{Action: "task.attach-install", ID: "task", Path: "/install.json"}, nil); err != nil {
		t.Fatal(err)
	}
	if backend.calls.Load() != 1 {
		t.Fatal("authorized binding did not reach backend")
	}
}

func TestLocalAPIAuthenticationRoutingAuditAndPartialSuccess(t *testing.T) {
	c, s, backend := startAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, err := c.Load(ctx)
	if err != nil || snap.Settings.LimitMBps != 42 || snap.Revision != 17 {
		t.Fatal(snap, err)
	}
	conn, admin, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pb.NewVmsClient(conn).List(ctx, &pb.Query{}); status.Code(err) != codes.Unauthenticated {
		t.Fatal("missing token accepted", err)
	}
	grant, err := pb.NewAccessClient(conn).Grant(bearer(ctx, admin), &pb.GrantRequest{ClientId: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := pb.NewDevicesClient(conn).Run(bearer(ctx, grant.Token), &pb.Operation{Action: "ipa.install"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stream.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatal("MCP installed without scope", err)
	}
	wrong, err := pb.NewVmsClient(conn).Run(bearer(ctx, admin), &pb.Operation{Action: "settings.save"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wrong.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatal("cross-service action accepted", err)
	}
	if backend.calls.Load() != 0 {
		t.Fatal("unauthorized backend invocation")
	}
	result, err := c.Run(ctx, uiapi.Request{Action: "ipa.install"}, nil)
	if err == nil || !result.Installed || result.Launched || result.BundleID != "org.fixture" || result.Err == nil {
		t.Fatal("partial outcome lost", result, err)
	}
	if s.Bus.Last() < 3 {
		t.Fatal("audit/task events missing")
	}
	if _, err = pb.NewAccessClient(conn).Revoke(bearer(ctx, admin), grant); err != nil {
		t.Fatal(err)
	}
	if _, err = pb.NewVmsClient(conn).List(bearer(ctx, grant.Token), &pb.Query{}); status.Code(err) != codes.Unauthenticated {
		t.Fatal("revoked token accepted", err)
	}
}
func TestCancellationStopsBackendAndTCPIsRejected(t *testing.T) {
	c, _, _ := startAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.Load(ctx); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := c.Run(short, uiapi.Request{Action: "start", Name: "wait"}, nil); err == nil {
		t.Fatal("cancelled operation succeeded")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	go func() { conn, _ := l.Accept(); accepted <- conn }()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	other := <-accepted
	defer other.Close()
	if _, _, err = (localCredentials{}).ServerHandshake(other); err == nil {
		t.Fatal("TCP authenticated as local OS user")
	}
}
func TestExpiredCursorReturnsOutOfRange(t *testing.T) {
	c, s, _ := startAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := 0; i < eventbus.Capacity+2; i++ {
		s.Bus.Publish(eventbus.Event{Type: "metrics.sample"})
	}
	conn, token, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := pb.NewEventsClient(conn).Subscribe(bearer(ctx, token), &pb.Subscription{Since: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stream.Recv(); status.Code(err) != codes.OutOfRange {
		t.Fatal(err)
	}
}

var _ grpc.ServiceRegistrar = (*grpc.Server)(nil)

func TestGuestControlScopes(t *testing.T) {
	c, s, backend := startAPI(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for action, scope := range map[string]string{
		"health": "read", "resolution": "read", "version": "read", "launch": "operate", "shutdown": "operate",
		"resume_unlock": "operate", "upload": "admin", "download": "admin", "screenshot": "admin",
	} {
		op := &pb.Operation{Action: "vm.guest." + action, Id: "vm"}
		if p, ok := route(op.Action); !ok || p.scope != scope || p.service != "Devices" || p.write != (scope != "read") {
			t.Fatal(op.Action, p)
		}
		token, err := s.Tokens.Issue("viewer", "files")
		if err != nil {
			t.Fatal(err)
		}
		stream, err := pb.NewDevicesClient(conn).Run(bearer(ctx, token), op)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied || backend.calls.Load() != 0 {
			t.Fatal(op.Action, err)
		}
	}
}

func TestCrashDiagnosisScope(t *testing.T) {
	const action = "vm.guest.crash"
	if p, ok := route(action); !ok || p.service != "Devices" || p.scope != "files" || p.write {
		t.Fatal(p)
	}
	c, s, backend := startAPI(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.Tokens.Issue("viewer", "read")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := pb.NewDevicesClient(conn).Run(bearer(ctx, token), &pb.Operation{Action: action, Id: "vm", Name: "/log.ips"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied || backend.calls.Load() != 0 {
		t.Fatal(err)
	}
}
