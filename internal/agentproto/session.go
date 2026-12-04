package agentproto

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"google.golang.org/protobuf/proto"
)

const MaxPending = 64

var ErrUnsupported = errors.New("guest capability unavailable")
var ErrSlowObserver = errors.New("guest notification consumer fell behind")

type reply struct {
	response *pb.Response
	err      error
}
type Session struct {
	conn           net.Conn
	handshake      *pb.Handshake
	token          string
	mu             sync.Mutex
	writeMu        sync.Mutex
	next, observed uint64
	pending        map[uint64]chan reply
	notifications  chan *pb.Notification
	done           chan struct{}
	err            error
	once           sync.Once
}

// Connect reads the agent's first handshake. TCP fallback requires a token;
// the caller supplies an already-connected vsock/virtio-serial stream otherwise.
func Connect(ctx context.Context, conn net.Conn, token string) (*Session, error) {
	if conn == nil {
		return nil, errors.New("agent connection missing")
	}
	fail := func(err error) (*Session, error) { conn.Close(); return nil, err }
	if conn.RemoteAddr().Network() == "tcp" && token == "" {
		return fail(errors.New("TCP agent fallback requires a token"))
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	until := time.Now().Add(10 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until) {
		until = deadline
	}
	if err := conn.SetReadDeadline(until); err != nil {
		return fail(err)
	}
	message, err := Read(conn)
	if err != nil {
		return fail(err)
	}
	h := message.GetHandshake()
	if h == nil || !strings.HasPrefix(h.AgentVersion, "1.") || len(h.AgentVersion) > 64 || len(h.Capabilities) > 128 {
		return fail(errors.New("agent v1 handshake required"))
	}
	switch h.Os {
	case "ios", "macos", "android", "windows", "linux":
	default:
		return fail(errors.New("unknown agent OS"))
	}
	seen := map[string]bool{}
	for _, capability := range h.Capabilities {
		if capability == "" || len(capability) > 64 || seen[capability] {
			return fail(errors.New("invalid agent capabilities"))
		}
		seen[capability] = true
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	if !stop() {
		return fail(context.Canceled)
	}
	if err = conn.SetReadDeadline(time.Time{}); err != nil {
		return fail(err)
	}
	s := &Session{conn: conn, handshake: proto.Clone(h).(*pb.Handshake), token: token, pending: make(map[uint64]chan reply), notifications: make(chan *pb.Notification, 128), done: make(chan struct{})}
	go s.readLoop()
	return s, nil
}
func (s *Session) Handshake() *pb.Handshake               { return proto.Clone(s.handshake).(*pb.Handshake) }
func (s *Session) Notifications() <-chan *pb.Notification { return s.notifications }
func (s *Session) Done() <-chan struct{}                  { return s.done }
func (s *Session) Err() error                             { s.mu.Lock(); defer s.mu.Unlock(); return s.err }
func (s *Session) fail(err error) {
	s.once.Do(func() {
		s.conn.Close()
		s.mu.Lock()
		s.err = err
		for id, c := range s.pending {
			c <- reply{err: err}
			delete(s.pending, id)
		}
		close(s.done)
		s.mu.Unlock()
	})
}
func (s *Session) Close() error { s.fail(net.ErrClosed); return nil }
func (s *Session) readLoop() {
	defer close(s.notifications)
	for {
		e, err := Read(s.conn)
		if err != nil {
			s.fail(err)
			return
		}
		if r := e.GetResponse(); r != nil {
			s.mu.Lock()
			ch, ok := s.pending[r.Id]
			delete(s.pending, r.Id)
			s.mu.Unlock()
			if !ok {
				s.fail(errors.New("unsolicited guest response"))
				return
			}
			ch <- reply{response: r}
		} else if n := e.GetNotification(); n != nil {
			if n.Seq == 0 || n.Seq <= s.observed || n.Type == "" {
				s.fail(errors.New("invalid guest notification cursor"))
				return
			}
			s.observed = n.Seq
			select {
			case s.notifications <- n:
			default:
				s.fail(ErrSlowObserver)
				return
			}
		} else {
			s.fail(errors.New("unexpected agent message after handshake"))
			return
		}
	}
}
func (s *Session) Call(ctx context.Context, method string, payload []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	available := false
	for _, capability := range s.handshake.Capabilities {
		if capability == method {
			available = true
			break
		}
	}
	if !available {
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, method)
	}
	if len(payload) > MaxFrame-4096 {
		return nil, errors.New("agent request exceeds v1 limits")
	}
	s.mu.Lock()
	if s.err != nil {
		err := s.err
		s.mu.Unlock()
		return nil, err
	}
	if len(s.pending) >= MaxPending {
		s.mu.Unlock()
		return nil, errors.New("agent request concurrency exhausted")
	}
	if s.next == ^uint64(0) {
		s.mu.Unlock()
		return nil, errors.New("agent request ID exhausted")
	}
	s.next++
	id := s.next
	ch := make(chan reply, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { s.fail(ctx.Err()) })
	defer stop()
	s.writeMu.Lock()
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	err := s.conn.SetWriteDeadline(deadline)
	if err == nil {
		err = Write(s.conn, &pb.Envelope{Message: &pb.Envelope_Request{Request: &pb.Request{Id: id, Method: method, Payload: payload, Token: s.token}}})
	}
	s.writeMu.Unlock()
	if err != nil {
		s.fail(err)
		return nil, err
	}
	select {
	case <-ctx.Done():
		s.fail(ctx.Err())
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		if r.response.Error != "" {
			return r.response.Payload, errors.New(r.response.Error)
		}
		return r.response.Payload, nil
	}
}
