package apiv1

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type doctorActionFixture struct {
	backendFixture
	requests chan uiapi.Request
	err      error
}

func (b *doctorActionFixture) Run(_ context.Context, r uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	b.requests <- r
	return uiapi.Event{Stage: r.Action}, b.err
}

func TestDoctorActionRequiresAdminAndPreservesBackendResult(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		name := "available"
		if unavailable {
			name = "unavailable"
		}
		t.Run(name, func(t *testing.T) {
			backend := &doctorActionFixture{requests: make(chan uiapi.Request, 1)}
			if unavailable {
				backend.err = errors.New("native settings action unavailable")
			}
			c, server, _ := startDisplayAPI(t, false, func(s *Server) { s.Backend = backend })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, _, err := c.connect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			request := uiapi.Request{Action: "doctor.action", ID: "windows.storage", Engine: uiapi.NativeIOSEngine}
			for _, scope := range []string{"read", "operate", "files"} {
				token, err := server.Tokens.Issue(scope, scope)
				if err != nil {
					t.Fatal(err)
				}
				stream, err := pb.NewSettingsClient(conn).Run(bearer(ctx, token), operation(request))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied {
					t.Fatalf("%s scope opened host settings: %v", scope, err)
				}
			}
			if len(backend.requests) != 0 || server.Bus.Last() != 0 {
				t.Fatal("unauthorized settings action reached backend or audit")
			}
			result, err := c.Run(ctx, request, nil)
			if got := receive(t, backend.requests); got.Action != request.Action || got.ID != request.ID || got.Engine != request.Engine {
				t.Fatal("repair action or engine changed in transit", got)
			}
			if result.Stage != request.Action || !result.Finished {
				t.Fatal("repair result missing", result)
			}
			if unavailable {
				if err == nil || result.Err == nil || !strings.Contains(err.Error(), backend.err.Error()) {
					t.Fatal("backend refusal was hidden", result, err)
				}
			} else if err != nil || result.Err != nil {
				t.Fatal("authorized repair failed", result, err)
			}
			if server.Bus.Last() != 2 {
				t.Fatal("repair acceptance and outcome audit missing")
			}
		})
	}
}
