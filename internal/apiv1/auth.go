// Package apiv1 implements the shared sinapis.v1 daemon API.
package apiv1

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type Principal struct {
	ID      string
	Scopes  []string
	Expires time.Time
	revoked chan struct{}
	key     [sha256.Size]byte
}
type Tokens struct {
	mu      sync.RWMutex
	entries map[[32]byte]Principal
}
type principalKey struct{}
type methodKey struct{}

func (t *Tokens) Issue(id string, scopes ...string) (string, error) {
	if id == "" {
		return "", errors.New("client identity is required")
	}
	for _, scope := range scopes {
		switch scope {
		case "read", "operate", "install", "files", "shell", "admin", "ai":
		default:
			return "", errors.New("unknown permission scope")
		}
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(random[:])
	sum := sha256.Sum256([]byte(token))
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = make(map[[32]byte]Principal)
	}
	for key, entry := range t.entries {
		if time.Now().After(entry.Expires) {
			if entry.revoked != nil {
				close(entry.revoked)
			}
			delete(t.entries, key)
		}
	}
	if len(t.entries) >= 4096 {
		return "", errors.New("too many active client sessions")
	}
	t.entries[sum] = Principal{ID: id, Scopes: append([]string(nil), scopes...), Expires: time.Now().Add(24 * time.Hour), revoked: make(chan struct{})}
	return token, nil
}

func (t *Tokens) Revoke(token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := sha256.Sum256([]byte(token))
	if principal, ok := t.entries[key]; ok && principal.revoked != nil {
		close(principal.revoked)
	}
	delete(t.entries, key)
}

func (t *Tokens) authenticate(ctx context.Context, method string) (context.Context, error) {
	values := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
		return nil, status.Error(codes.Unauthenticated, "client token required")
	}
	token := strings.TrimPrefix(values[0], "Bearer ")
	if len(token) > 256 {
		return nil, status.Error(codes.Unauthenticated, "invalid client token")
	}
	key := sha256.Sum256([]byte(token))
	principal, err := t.lookup(key)
	if err != nil {
		return nil, err
	}
	principal.key = key
	return context.WithValue(context.WithValue(ctx, principalKey{}, principal), methodKey{}, method), nil
}

func (t *Tokens) lookup(key [sha256.Size]byte) (Principal, error) {
	t.mu.RLock()
	p, ok := t.entries[key]
	t.mu.RUnlock()
	if !ok || !time.Now().Before(p.Expires) {
		return Principal{}, status.Error(codes.Unauthenticated, "invalid client token")
	}
	return p, nil
}

// Stream metadata is immutable. Recheck the live grant on every frame and
// input without copying metadata, rehashing the token or creating a context.
func (t *Tokens) reauthorize(stream Principal, scope string) error {
	p, err := t.lookup(stream.key)
	if err != nil {
		return err
	}
	if p.revoked != stream.revoked {
		return status.Error(codes.Unauthenticated, "client session changed")
	}
	return p.require(scope)
}

func require(ctx context.Context, scope string) error {
	p, ok := ctx.Value(principalKey{}).(Principal)
	if !ok {
		return status.Error(codes.Unauthenticated, "client identity missing")
	}
	return p.require(scope)
}

func (p Principal) require(scope string) error {
	for _, value := range p.Scopes {
		if value == "admin" || value == scope {
			return nil
		}
	}
	return status.Errorf(codes.PermissionDenied, "scope %s required", scope)
}

func (t *Tokens) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if info.FullMethod == "/sinapis.v1.Access/LocalSession" {
		return handler(ctx, req)
	}
	ctx, err := t.authenticate(ctx, info.FullMethod)
	if err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

type authorizedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s authorizedStream) Context() context.Context { return s.ctx }
func (t *Tokens) Stream(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx, err := t.authenticate(stream.Context(), info.FullMethod)
	if err != nil {
		return err
	}
	return handler(srv, authorizedStream{stream, ctx})
}
