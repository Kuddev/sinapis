package apiv1

import (
	"context"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func BenchmarkDisplayAuthorization(b *testing.B) {
	var tokens Tokens
	token, err := tokens.Issue("display", "read", "operate")
	if err != nil {
		b.Fatal(err)
	}
	ctx := metadata.NewIncomingContext(b.Context(), metadata.Pairs(
		"authorization", "Bearer "+token, "content-type", "application/grpc", "user-agent", "sinapis", ":authority", "localhost"))
	ctx, err = tokens.authenticate(ctx, "/sinapis.v1.Devices/Display")
	if err != nil {
		b.Fatal(err)
	}
	stream := ctx.Value(principalKey{}).(Principal)
	b.ReportAllocs()
	for b.Loop() {
		if err := tokens.reauthorize(stream, "read"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDisplayAuthorizationUsesLiveGrant(t *testing.T) {
	var tokens Tokens
	token, err := tokens.Issue("display", "read", "operate")
	if err != nil {
		t.Fatal(err)
	}
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("authorization", "Bearer "+token))
	ctx, err = tokens.authenticate(ctx, "/sinapis.v1.Devices/Display")
	if err != nil {
		t.Fatal(err)
	}
	stream := ctx.Value(principalKey{}).(Principal)
	check := func(scope string, want codes.Code) {
		t.Helper()
		if err := tokens.reauthorize(stream, scope); status.Code(err) != want {
			t.Fatalf("scope %s: got %v, want %s", scope, err, want)
		}
	}
	check("operate", codes.OK)
	current := tokens.entries[stream.key]
	current.Scopes = []string{"read"}
	tokens.entries[stream.key] = current
	check("operate", codes.PermissionDenied)
	check("read", codes.OK)
	current.Expires = time.Now()
	tokens.entries[stream.key] = current
	check("read", codes.Unauthenticated)
	current.Expires = stream.Expires
	current.revoked = make(chan struct{})
	tokens.entries[stream.key] = current
	check("read", codes.Unauthenticated)
	tokens.Revoke(token)
	check("read", codes.Unauthenticated)
}

func TestDisplayRevokedDuringOpen(t *testing.T) {
	var token string
	c, _, backend := startDisplayAPI(t, false, func(s *Server) {
		var err error
		token, err = s.Tokens.Issue("reader", "read")
		if err != nil {
			t.Fatal(err)
		}
		b := s.Backend.(*displayBackendFixture)
		s.DisplayBackend = uiapi.DisplayBackendFunc(func(ctx context.Context, req uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
			session, err := b.OpenDisplay(ctx, req)
			s.Tokens.Revoke(token)
			return session, err
		})
	})
	stream, cancel := rawDisplay(t, c, token)
	defer cancel()
	if reply, err := stream.Recv(); status.Code(err) != codes.Unauthenticated || reply != nil {
		t.Fatalf("opened revoked display: %v, %v", reply, err)
	}
	awaitClosed(t, receive(t, backend.opened).closed)
}
