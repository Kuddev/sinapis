package apiv1

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/eventbus"
	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const displayVM = "019acfa1-65a0-7000-8000-000000000001"

type displayBackendFixture struct {
	backendFixture
	opened       chan *displaySessionFixture
	capabilities map[string]uiapi.Capability
	blockInput   bool
	inputErr     error
}
type displaySessionFixture struct {
	updates    chan uiapi.DisplayUpdate
	inputs     chan uiapi.DisplayInput
	closed     chan struct{}
	once       sync.Once
	blockInput bool
	inputErr   error
}

func (b *displayBackendFixture) Load(context.Context) (uiapi.Snapshot, error) {
	return uiapi.Snapshot{Devices: []uiapi.Device{{ID: displayVM, State: "running", System: "ios", Capabilities: b.capabilities}}}, nil
}
func (b *displayBackendFixture) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	s := &displaySessionFixture{updates: make(chan uiapi.DisplayUpdate, 8), inputs: make(chan uiapi.DisplayInput, 8), closed: make(chan struct{}), blockInput: b.blockInput, inputErr: b.inputErr}
	select {
	case b.opened <- s:
		return s, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *displaySessionFixture) Updates() <-chan uiapi.DisplayUpdate { return s.updates }
func (s *displaySessionFixture) Send(ctx context.Context, input uiapi.DisplayInput) error {
	select {
	case s.inputs <- input:
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.blockInput {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.inputErr
}
func (s *displaySessionFixture) Close() error {
	s.once.Do(func() {
		close(s.closed)
		for {
			select {
			case update, ok := <-s.updates:
				if !ok {
					return
				}
				releaseFrame(update.Frame)
			default:
				return
			}
		}
	})
	return nil
}

func startDisplayAPI(t *testing.T, block bool, configure ...func(*Server)) (*Client, *Server, *displayBackendFixture) {
	t.Helper()
	root, err := os.MkdirTemp("", "sp-display-")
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
	listener, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	backend := &displayBackendFixture{opened: make(chan *displaySessionFixture, 8), blockInput: block, capabilities: map[string]uiapi.Capability{"console.embed": {Available: true}, "frames.shm": {Available: true}, uiapi.InputTouch: {Available: true}, "button.home": {Available: true}}}
	server := &Server{Backend: backend, Tokens: &Tokens{}, Bus: bus, Audit: writer}
	for _, apply := range configure {
		apply(server)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, listener, server) }()
	client := NewClient(root)
	client.NoStart = true
	t.Cleanup(func() {
		client.Close()
		cancel()
		<-done
		listener.Close()
		bus.Close()
		writer.Close()
	})
	return client, server, backend
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value, ok := <-ch:
		if !ok {
			t.Fatal("channel closed before value")
		}
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for display event")
	}
	var zero T
	return zero
}
func awaitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("display did not close")
	}
}

// Three immutable synthetic slots with sequence 3 published last. This catches
// clients that accidentally use Acquire(latest) for a descriptor naming seq 1.
func sharedFixture(t *testing.T) (string, *framebus.Buffer) {
	t.Helper()
	return sharedFixtureSize(t, 7, 5)
}

func sharedFixtureSize(t testing.TB, width, height int) (string, *framebus.Buffer) {
	t.Helper()
	stride, size, err := framebus.Layout(width, height)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, size)
	if err := framebus.Initialize(data, width, height); err != nil {
		t.Fatal(err)
	}
	for slot := 0; slot < 3; slot++ {
		offset := 128 + 320*slot
		binary.LittleEndian.PutUint64(data[offset+8:], uint64(slot+1))
		binary.LittleEndian.PutUint64(data[offset+16:], uint64(100+slot))
		for i := framebus.HeaderBytes + slot*stride*height; i < framebus.HeaderBytes+(slot+1)*stride*height; i++ {
			data[i] = byte(17 * (slot + 1))
		}
		if slot == 1 {
			// Sequence 2 changes only the first row of sequence 1.
			base := framebus.HeaderBytes + stride*height
			copy(data[base+stride:base+stride*height], data[framebus.HeaderBytes+stride:base])
			binary.LittleEndian.PutUint32(data[offset+24:], 1)
			binary.LittleEndian.PutUint32(data[offset+40:], uint32(width))
			binary.LittleEndian.PutUint32(data[offset+44:], 1)
		}
	}
	binary.LittleEndian.PutUint64(data[16:], 3)
	binary.LittleEndian.PutUint32(data[24:], 2)
	path := filepath.Join(t.TempDir(), "pixels")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	buffer, err := framebus.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { buffer.Close() })
	return path, buffer
}

// Replay the two adjacent slots of a warm mapping, including lease return.
func BenchmarkDisplayMappedLease(b *testing.B) {
	path, _ := sharedFixtureSize(b, 7, 5)
	s := &remoteDisplay{releases: make(chan uint64, 1)}
	defer s.retireMapping()
	first := uiapi.FrameDescriptor{Path: path, Generation: 1, Sequence: 1, Revision: 1,
		Width: 7, Height: 5, Stride: 64, TimestampNS: 100, ABIVersion: 1, Format: 1}
	second := first
	second.Sequence, second.Revision, second.TimestampNS = 2, 2, 101
	f, err := s.mapFrame(1, &first)
	if err != nil {
		b.Fatal(err)
	}
	f.Release()
	<-s.releases
	b.ReportAllocs()
	for b.Loop() {
		s.lastFrame = first
		f, err := s.mapFrame(2, &second)
		if err != nil {
			b.Fatal(err)
		}
		f.Release()
		<-s.releases
	}
}

type trackedFrame struct {
	frame    *uiapi.DisplayFrame
	count    atomic.Int32
	released chan struct{}
}

func leaseFixture(t *testing.T, path string, buffer *framebus.Buffer, seq, gen, rev uint64) *trackedFrame {
	t.Helper()
	frame, err := buffer.AcquireSequence(seq)
	if err != nil {
		t.Fatal(err)
	}
	tracked := &trackedFrame{released: make(chan struct{}, 1)}
	tracked.frame = &uiapi.DisplayFrame{Descriptor: &uiapi.FrameDescriptor{Path: path, Generation: gen, Sequence: seq, Revision: rev, Width: uint32(frame.Width), Height: uint32(frame.Height), Stride: uint32(frame.Stride), TimestampNS: frame.TimestampNS, ABIVersion: 1, Format: 1}, Release: func() {
		tracked.count.Add(1)
		frame.Release()
		select {
		case tracked.released <- struct{}{}:
		default:
		}
	}}
	return tracked
}
func openRemote(t *testing.T, c *Client, b *displayBackendFixture) (*remoteDisplay, *displaySessionFixture) {
	t.Helper()
	s, err := c.OpenDisplay(context.Background(), uiapi.DisplayRequest{ID: displayVM, Scale: 1, FPS: 120})
	if err != nil {
		t.Fatal(err)
	}
	r := s.(*remoteDisplay)
	t.Cleanup(func() { r.Close() })
	return r, receive(t, b.opened)
}

type rejectedDisplayStream struct {
	grpc.BidiStreamingClient[pb.DisplayClientMessage, pb.DisplayServerMessage]
	err error
}

func (s rejectedDisplayStream) Send(*pb.DisplayClientMessage) error { return s.err }

func TestDisplayOpenDefersOnlyEOFToRecv(t *testing.T) {
	for _, tc := range []struct{ send, want error }{
		{nil, nil}, {io.EOF, nil}, {io.ErrClosedPipe, io.ErrClosedPipe},
	} {
		if err := sendDisplayOpen(rejectedDisplayStream{err: tc.send}, &pb.DisplayOpen{}); err != tc.want {
			t.Errorf("send %v: got %v, want %v", tc.send, err, tc.want)
		}
	}
}

func rawDisplay(t *testing.T, c *Client, token string) (grpc.BidiStreamingClient[pb.DisplayClientMessage, pb.DisplayServerMessage], context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, _, err := c.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := pb.NewDevicesClient(conn).Display(bearer(ctx, token))
	if err != nil {
		t.Fatal(err)
	}
	if err := sendDisplayOpen(stream, &pb.DisplayOpen{Id: displayVM, Scale: 1, Fps: 120}); err != nil {
		t.Fatal(err)
	}
	return stream, cancel
}
func touchBatch(seq uint64) *pb.DisplayInput {
	return &pb.DisplayInput{RequestId: seq, Events: []*agentv1.InputEvent{{Sequence: seq, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{Phase: agentv1.Touch_BEGIN, X: .5, Y: .5, Pressure: 1}}}}}
}

func TestDisplayMappedLeaseConcurrentRetirement(t *testing.T) {
	path, owner := sharedFixture(t)
	s := &remoteDisplay{releases: make(chan uint64, 2)}
	tracked := leaseFixture(t, path, owner, 1, 1, 10)
	defer tracked.frame.Release()
	frame, err := s.mapFrame(7, tracked.frame.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	mapping := s.mapping
	local, err := mapping.buffer.AcquireSequence(1)
	if err != nil {
		t.Fatal(err)
	}
	if &local.Pixels[0] != &frame.Frame.BGRA[0] {
		t.Fatal("client copied shared pixels onto the Go heap")
	}
	local.Release()
	done := make(chan struct{})
	go func() {
		frame.Release()
		close(done)
	}()
	s.retireMapping()
	frame.Release()
	<-done
	if receive(t, s.releases) != 7 || len(s.releases) != 0 || mapping.refs.Load() != 0 {
		t.Fatal("lease or mapping released incorrectly")
	}
	if f, err := mapping.buffer.AcquireSequence(1); err == nil {
		f.Release()
		t.Fatal("retired file was still mapped after the last release")
	}
}

func TestDisplaySharedSequenceAndLeaseSurviveClose(t *testing.T) {
	path, owner := sharedFixture(t)
	c, _, backend := startDisplayAPI(t, false)
	s, engine := openRemote(t, c, backend)
	tracked := leaseFixture(t, path, owner, 1, 1, 10)
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	frame := receive(t, s.Updates()).Frame
	if frame == nil || frame.Frame.Revision != 10 || frame.Frame.BGRA[0] != 17 {
		t.Fatalf("descriptor substituted latest frame: %+v", frame)
	}
	if tracked.count.Load() != 0 {
		t.Fatal("server released frame on send")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, engine.closed)
	if tracked.count.Load() != 0 || frame.Frame.BGRA[0] != 17 {
		t.Fatal("Close invalidated a delivered frame")
	}
	select {
	case <-s.done:
		t.Fatal("release stream closed with outstanding lease")
	default:
	}
	frame.Release()
	frame.Release()
	receive(t, tracked.released)
	awaitClosed(t, s.done)
	if tracked.count.Load() != 1 {
		t.Fatal("frame release not exactly once")
	}
	if err := owner.Close(); err != nil {
		t.Fatal("server lease leaked", err)
	}
}

func TestDisplayDamageComesFromTheLeasedSlot(t *testing.T) {
	path, owner := sharedFixture(t)
	client, _, backend := startDisplayAPI(t, false)
	session, engine := openRemote(t, client, backend)
	for seq := uint64(1); seq <= 2; seq++ {
		tracked := leaseFixture(t, path, owner, seq, 1, seq)
		engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
		frame := receive(t, session.Updates()).Frame
		want := framebus.Rect{Width: 7, Height: 5}
		if seq == 2 {
			want.Height = 1
		}
		if len(frame.Dirty) != 1 || frame.Dirty[0] != want || frame.Frame.BGRA[0] != byte(seq*17) || frame.Frame.BGRA[frame.Frame.Stride] != 17 {
			t.Errorf("sequence %d: damage and pixels disagree: %v", seq, frame.Dirty)
		}
		frame.Release()
		receive(t, tracked.released)
	}
}

func TestDisplayGenerationChangeRetainsBothMappings(t *testing.T) {
	path1, owner1 := sharedFixture(t)
	path2, owner2 := sharedFixtureSize(t, 5, 7)
	c, _, backend := startDisplayAPI(t, false)
	s, engine := openRemote(t, c, backend)
	a := leaseFixture(t, path1, owner1, 1, 1, 1)
	engine.updates <- uiapi.DisplayUpdate{Frame: a.frame}
	first := receive(t, s.Updates()).Frame
	defer first.Release()
	// A busy producer may drop frames; sequences need not be contiguous.
	skipped := leaseFixture(t, path1, owner1, 3, 1, 2)
	engine.updates <- uiapi.DisplayUpdate{Frame: skipped.frame}
	intermediate := receive(t, s.Updates()).Frame
	if len(intermediate.Dirty) != 1 || intermediate.Dirty[0] != (framebus.Rect{Width: 7, Height: 5}) {
		t.Fatal("skipped sequence used stale damage", intermediate.Dirty)
	}
	if intermediate.Descriptor.Sequence != 3 || intermediate.Frame.BGRA[0] != 51 {
		t.Fatal("dropped producer sequence rejected or substituted")
	}
	intermediate.Release()
	receive(t, skipped.released)
	// A new mapping restarts its sequence while the UI revision keeps advancing.
	b := leaseFixture(t, path2, owner2, 2, 2, 3)
	engine.updates <- uiapi.DisplayUpdate{Frame: b.frame}
	second := receive(t, s.Updates()).Frame
	defer second.Release()
	if first.Frame.BGRA[0] != 17 || first.Frame.Width != 7 || first.Frame.Height != 5 || second.Frame.Width != 5 || second.Frame.Height != 7 || second.Frame.Revision != 3 || second.Descriptor.Sequence != 2 || len(second.Dirty) != 1 || second.Dirty[0] != (framebus.Rect{Width: 5, Height: 7}) {
		t.Fatal("generation mapping swapped")
	}
	s.Close()
	second.Release()
	receive(t, b.released)
	if a.count.Load() != 0 || first.Frame.BGRA[0] != 17 {
		t.Fatal("new generation release retired old client's lease")
	}
	first.Release()
	receive(t, a.released)
	awaitClosed(t, s.done)
	if s.mapping != nil {
		t.Fatal("retired mappings leaked")
	}
}

func TestDisplayPermissionAndVerifiedInputCapabilities(t *testing.T) {
	c, server, backend := startDisplayAPI(t, false)
	_, _, err := c.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"files", "read"} {
		token, _ := server.Tokens.Issue("restricted", scope)
		stream, cancel := rawDisplay(t, c, token)
		message, err := stream.Recv()
		if scope == "files" {
			if status.Code(err) != codes.PermissionDenied {
				t.Fatal("display opened without read", err)
			}
			cancel()
			continue
		}
		if err != nil || message.GetOpened() == nil {
			t.Fatal(message, err)
		}
		engine := receive(t, backend.opened)
		stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(1)}})
		expectDisplayClosed(t, stream, codes.PermissionDenied)
		awaitClosed(t, engine.closed)
		if len(engine.inputs) != 0 {
			t.Fatal("unauthorized input reached backend")
		}
		cancel()
	}
	s, engine := openRemote(t, c, backend)
	if err := s.Send(context.Background(), uiapi.DisplayInput{Events: touchBatch(1).Events}); err != nil {
		t.Fatal(err)
	}
	receive(t, engine.inputs)
	key := &agentv1.InputEvent{Sequence: 2, Event: &agentv1.InputEvent_Key{Key: &agentv1.Key{UsagePage: 7, Code: 4, Pressed: true}}}
	if err := s.Send(context.Background(), uiapi.DisplayInput{Events: []*agentv1.InputEvent{key}}); status.Code(err) != codes.FailedPrecondition {
		t.Fatal("unverified keyboard enabled", err)
	}
	awaitClosed(t, engine.closed)
	if len(engine.inputs) != 0 {
		t.Fatal("unsupported keyboard reached backend")
	}
}

func TestDisplayRevocationIsCheckedWithinStream(t *testing.T) {
	c, server, backend := startDisplayAPI(t, false)
	token, _ := server.Tokens.Issue("operator", "read", "operate")
	stream, cancel := rawDisplay(t, c, token)
	defer cancel()
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	engine := receive(t, backend.opened)
	server.Tokens.Revoke(token)
	stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(1)}})
	expectDisplayClosed(t, stream, codes.Unauthenticated)
	awaitClosed(t, engine.closed)
	if len(engine.inputs) != 0 {
		t.Fatal("revoked input reached backend")
	}
}

func TestDisplayBoundedLeasesRetainLatestPendingFrame(t *testing.T) {
	path, owner := sharedFixture(t)
	path2, owner2 := sharedFixture(t)
	c, server, backend := startDisplayAPI(t, false)
	token, _ := server.Tokens.Issue("reader", "read")
	stream, cancel := rawDisplay(t, c, token)
	defer cancel()
	stream.Recv()
	engine := receive(t, backend.opened)
	a := leaseFixture(t, path, owner, 1, 1, 1)
	b := leaseFixture(t, path, owner, 2, 1, 2)
	discarded := leaseFixture(t, path, owner, 3, 1, 3)
	latest := leaseFixture(t, path2, owner2, 1, 2, 4)
	engine.updates <- uiapi.DisplayUpdate{Frame: a.frame}
	one, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	engine.updates <- uiapi.DisplayUpdate{Frame: b.frame}
	two, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	engine.updates <- uiapi.DisplayUpdate{Frame: discarded.frame}
	engine.updates <- uiapi.DisplayUpdate{Frame: latest.frame}
	receive(t, discarded.released)
	if a.count.Load() != 0 || b.count.Load() != 0 || latest.count.Load() != 0 {
		t.Fatal("in-flight or newest lease dropped")
	}
	stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: one.GetFrame().LeaseId}}})
	three, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if three.GetFrame().Descriptor_.Revision != 4 {
		t.Fatal("release sent stale pending frame")
	}
	stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Close{Close: &pb.DisplayClose{}}})
	closed, err := stream.Recv()
	if err != nil || closed.GetClosed() == nil {
		t.Fatal("close did not acknowledge before releases", err)
	}
	if b.count.Load() != 0 || latest.count.Load() != 0 {
		t.Fatal("close released client-owned slots")
	}
	for _, id := range []uint64{two.GetFrame().LeaseId, three.GetFrame().LeaseId} {
		stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: id}}})
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatal("release drain did not finish", err)
	}
	for _, tracked := range []*trackedFrame{a, b, discarded, latest} {
		if tracked.count.Load() != 1 {
			t.Fatal("lease leak or duplicate release")
		}
	}
}

func TestDisplayMalformedMappingAndDisconnectCleanUp(t *testing.T) {
	path, owner := sharedFixture(t)
	c, _, backend := startDisplayAPI(t, false)
	s, engine := openRemote(t, c, backend)
	tracked := leaseFixture(t, path, owner, 1, 1, 1)
	tracked.frame.Descriptor.Width = 8
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	update := receive(t, s.Updates())
	if status.Code(update.Err) != codes.DataLoss {
		t.Fatal("mismatched mapping accepted", update.Err)
	}
	awaitClosed(t, engine.closed)
	receive(t, tracked.released)
	if tracked.count.Load() != 1 {
		t.Fatal("mapping failure leaked server lease")
	}
	if _, err := owner.AcquireSequence(99); !errors.Is(err, framebus.ErrNoFrame) {
		t.Fatal("missing sequence substituted latest", err)
	}
}

func TestDisplaySubscriptionCancellationKeepsReleasePath(t *testing.T) {
	path, owner := sharedFixture(t)
	c, _, backend := startDisplayAPI(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	remote, err := c.OpenDisplay(ctx, uiapi.DisplayRequest{ID: displayVM, Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	s := remote.(*remoteDisplay)
	engine := receive(t, backend.opened)
	tracked := leaseFixture(t, path, owner, 1, 1, 1)
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	frame := receive(t, s.Updates()).Frame
	cancel()
	awaitClosed(t, s.closeAck)
	if tracked.count.Load() != 0 || frame.Frame.BGRA[0] != 17 {
		t.Fatal("subscription cancellation invalidated a lease")
	}
	frame.Release()
	receive(t, tracked.released)
	awaitClosed(t, s.done)
}

// Construct the two immutable gRPC messages sent per delivered F7 lease.
func BenchmarkDisplayWireLease(b *testing.B) {
	d := &uiapi.FrameDescriptor{Path: "pixels", Generation: 1, Sequence: 1, Revision: 1,
		Width: 393, Height: 852, Stride: 1600, TimestampNS: 100, ABIVersion: 1, Format: 1}
	var frame *pb.DisplayServerMessage
	var release *pb.DisplayClientMessage
	b.ReportAllocs()
	for b.Loop() {
		frame = displayFrameMessage(d.Sequence, d)
		release = displayReleaseMessage(d.Sequence)
		d.Sequence++
	}
	if frame.GetFrame().GetLeaseId() != d.Sequence-1 || frame.GetFrame().GetDescriptor_().GetSequence() != d.Sequence-1 ||
		release.GetRelease().GetLeaseId() != d.Sequence-1 {
		b.Fatal("incorrect lease identity")
	}
}
