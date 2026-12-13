package apiv1

import (
	"context"
	"testing"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type captureBackend struct {
	got uiapi.Request
}

func (b *captureBackend) Load(context.Context) (uiapi.Snapshot, error) { return uiapi.Snapshot{}, nil }
func (b *captureBackend) Run(_ context.Context, req uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.got = req
	return uiapi.Event{Stage: "ok", Finished: true}, nil
}

type noopAudit struct{}

func (noopAudit) Append(audit.Entry) error { return nil }

type noopUpdateStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *noopUpdateStream) Context() context.Context { return s.ctx }
func (s *noopUpdateStream) Send(*pb.Update) error    { return nil }

func TestStartColdAndForceValidation(t *testing.T) {
	p, ok := route("start.cold")
	if !ok || p.service != "Vms" || p.scope != "operate" || !p.write {
		t.Fatalf("route(start.cold) = (%+v, %v)", p, ok)
	}

	b := &captureBackend{}
	srv := &Server{Backend: b, Audit: noopAudit{}}
	ctx := context.WithValue(context.Background(), principalKey{}, Principal{Scopes: []string{"operate"}})
	stream := &noopUpdateStream{ctx: ctx}

	if err := srv.run("Vms", &pb.Operation{Action: "start.cold", Id: "vm-1", Force: true}, stream); err != nil {
		t.Fatalf("start.cold with Force=true rejected: %v", err)
	}
	if b.got.Action != "start.cold" || !b.got.Force || b.got.ID != "vm-1" {
		t.Fatalf("captured request = %+v", b.got)
	}

	if err := srv.run("Vms", &pb.Operation{Action: "start.warm", Id: "vm-1", Name: "1", Force: true}, stream); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("start.warm with Force=true = %v, want InvalidArgument", err)
	}
}
