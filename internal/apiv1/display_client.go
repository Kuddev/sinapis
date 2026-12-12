package apiv1

import (
	"context"
	"errors"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type displaySend struct {
	ctx    context.Context
	input  uiapi.DisplayInput
	result chan error
}
type displayMapping struct {
	buffer     *framebus.Buffer
	generation uint64
	refs       int
	retired    bool
}

type remoteDisplay struct {
	stream                       grpc.BidiStreamingClient[pb.DisplayClientMessage, pb.DisplayServerMessage]
	cancel                       context.CancelFunc
	stopParent                   func() bool
	updates                      chan uiapi.DisplayUpdate
	sends                        chan displaySend
	releases                     chan uint64
	closeRequest, closeAck, done chan struct{}
	closeOnce, ackOnce           sync.Once
	closing                      atomic.Bool
	inputAllowed                 bool
	mu                           sync.Mutex
	pending                      map[uint64]chan error
	err                          error
	mapMu                        sync.Mutex
	mappings                     map[uint64]*displayMapping
	lastFrame                    *uiapi.FrameDescriptor
	lastLease                    uint64
}

var _ uiapi.DisplayBackend = (*Client)(nil)

func sendDisplayOpen(stream grpc.BidiStreamingClient[pb.DisplayClientMessage, pb.DisplayServerMessage], open *pb.DisplayOpen) error {
	err := stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Open{Open: open}})
	// An interceptor may reject the stream before Send. The caller must
	// still Recv to retrieve the actual RPC status instead of a bare EOF.
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (c *Client) OpenDisplay(ctx context.Context, request uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, token, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Subscription cancellation sends Close; it must not kill the RPC that
	// still owns release IDs for pixels retained by the window.
	wireCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopOpen := context.AfterFunc(ctx, cancel)
	stream, err := pb.NewDevicesClient(conn).Display(bearer(wireCtx, token))
	if err == nil {
		err = sendDisplayOpen(stream, &pb.DisplayOpen{Id: request.ID, Display: request.Display, Fps: request.FPS, Scale: request.Scale})
	}
	var ready *pb.DisplayServerMessage
	if err == nil {
		ready, err = stream.Recv()
	}
	stopOpen()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if ready.GetOpened() == nil || ready.GetOpened().MaxInFlight != uiapi.DisplayMaxInFlight {
		cancel()
		return nil, status.Error(codes.DataLoss, "invalid display handshake")
	}
	s := &remoteDisplay{stream: stream, cancel: cancel, updates: make(chan uiapi.DisplayUpdate, 1), sends: make(chan displaySend, 16), releases: make(chan uint64, uiapi.DisplayMaxInFlight+1), closeRequest: make(chan struct{}), closeAck: make(chan struct{}), done: make(chan struct{}), pending: make(map[uint64]chan error), mappings: make(map[uint64]*displayMapping), inputAllowed: ready.GetOpened().InputAllowed}
	s.stopParent = context.AfterFunc(ctx, func() { _ = s.Close() })
	go s.write()
	go s.read()
	if ctx.Err() != nil {
		s.requestClose()
	}
	return s, nil
}

func (s *remoteDisplay) Updates() <-chan uiapi.DisplayUpdate { return s.updates }

func (s *remoteDisplay) requestClose() {
	s.closing.Store(true)
	s.closeOnce.Do(func() { close(s.closeRequest) })
}

func (s *remoteDisplay) Close() error {
	s.requestClose()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-s.closeAck:
		return s.failure()
	case <-s.done:
		return s.failure()
	case <-timer.C:
		s.cancel()
		return status.Error(codes.DeadlineExceeded, "display close acknowledgement timed out")
	}
}

func (s *remoteDisplay) Send(ctx context.Context, input uiapi.DisplayInput) error {
	if s.closing.Load() {
		return status.Error(codes.FailedPrecondition, "display session closed")
	}
	if !s.inputAllowed {
		return status.Error(codes.PermissionDenied, "scope operate required")
	}
	command := displaySend{ctx: ctx, input: input, result: make(chan error, 1)}
	select {
	case s.sends <- command:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return s.failureOrClosed()
	}
	select {
	case err := <-command.result:
		return err
	case <-ctx.Done():
		s.requestClose()
		return ctx.Err()
	case <-s.done:
		select {
		case err := <-command.result:
			return err
		default:
			return s.failureOrClosed()
		}
	}
}

func (s *remoteDisplay) failure() error { s.mu.Lock(); defer s.mu.Unlock(); return s.err }
func (s *remoteDisplay) failureOrClosed() error {
	if err := s.failure(); err != nil {
		return err
	}
	return status.Error(codes.FailedPrecondition, "display session closed")
}
func (s *remoteDisplay) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
	s.cancel()
}

func (s *remoteDisplay) write() {
	closeRequest := s.closeRequest
	var next uint64
	for {
		var message *pb.DisplayClientMessage
		select {
		case <-s.done:
			return
		case id := <-s.releases:
			message = &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: id}}}
		case <-closeRequest:
			closeRequest = nil
			select {
			case <-s.closeAck:
				continue
			default:
			}
			message = &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Close{Close: &pb.DisplayClose{}}}
		case command := <-s.sends:
			if err := command.ctx.Err(); err != nil {
				command.result <- err
				continue
			}
			s.mu.Lock()
			if s.closing.Load() {
				s.mu.Unlock()
				command.result <- status.Error(codes.FailedPrecondition, "display session closed")
				continue
			}
			next++
			s.pending[next] = command.result
			s.mu.Unlock()
			message = &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: &pb.DisplayInput{RequestId: next, Events: command.input.Events, Button: command.input.Button}}}
		}
		if err := s.stream.Send(message); err != nil {
			// gRPC reports EOF here when the peer has finished sending its
			// status. Let read consume Closed/trailers before deciding failure.
			if !errors.Is(err, io.EOF) {
				s.fail(err)
			}
			return
		}
	}
}

func (s *remoteDisplay) returnLease(id uint64) {
	select {
	case <-s.done:
		return
	default:
	}
	select {
	case s.releases <- id:
	case <-s.done:
	default:
		s.fail(status.Error(codes.ResourceExhausted, "display release queue overflow"))
	}
}

func (s *remoteDisplay) publish(update uiapi.DisplayUpdate) {
	select {
	case previous := <-s.updates:
		if update.Frame == nil {
			update.Frame = previous.Frame
		} else if previous.Frame != nil {
			update.Frame.Dirty = nil
			releaseFrame(previous.Frame)
		}
		if !update.HealthKnown {
			update.HealthKnown, update.Healthy = previous.HealthKnown, previous.Healthy
		}
		if update.PixelsPerPoint == 0 {
			update.PixelsPerPoint = previous.PixelsPerPoint
		}
	default:
	}
	s.updates <- update
}

func (s *remoteDisplay) finishInputs() {
	err := s.failureOrClosed()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, waiter := range s.pending {
		waiter <- err
		delete(s.pending, id)
	}
}

func (s *remoteDisplay) read() {
	updatesClosed := false
	closeUpdates := func(err error) {
		if updatesClosed {
			return
		}
		updatesClosed = true
		select {
		case previous := <-s.updates:
			releaseFrame(previous.Frame)
		default:
		}
		if err != nil {
			s.updates <- uiapi.DisplayUpdate{Err: err}
		}
		close(s.updates)
	}
	defer func() {
		s.closing.Store(true)
		s.cancel()
		s.stopParent()
		s.retireMappings()
		s.finishInputs()
		close(s.done)
		closeUpdates(s.failure())
	}()
	for {
		message, err := s.stream.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) || !updatesClosed {
				s.mu.Lock()
				if s.err == nil {
					s.err = err
				}
				s.mu.Unlock()
			}
			return
		}
		switch value := message.GetMessage().(type) {
		case *pb.DisplayServerMessage_Frame:
			wire := value.Frame
			if wire == nil || wire.LeaseId == 0 || wire.LeaseId <= s.lastLease || updatesClosed {
				s.fail(status.Error(codes.DataLoss, "invalid display lease identity"))
				return
			}
			s.lastLease = wire.LeaseId
			if s.closing.Load() {
				s.returnLease(wire.LeaseId)
				continue
			}
			frame, err := s.mapFrame(wire.LeaseId, frameDescriptorUI(wire.Descriptor_))
			if err != nil {
				s.returnLease(wire.LeaseId)
				s.fail(err)
				return
			}
			s.publish(uiapi.DisplayUpdate{Frame: frame})
		case *pb.DisplayServerMessage_Health:
			if updatesClosed || value.Health == nil {
				s.fail(status.Error(codes.DataLoss, "invalid display health update"))
				return
			}
			h := value.Health
			if math.IsNaN(float64(h.PixelsPerPoint)) || math.IsInf(float64(h.PixelsPerPoint), 0) || h.PixelsPerPoint < 0 || h.PixelsPerPoint > 16 {
				s.fail(status.Error(codes.DataLoss, "invalid display point scale"))
				return
			}
			// Health must not displace a queued frame. Both are one observation.
			s.publish(uiapi.DisplayUpdate{HealthKnown: h.Known, Healthy: h.Healthy, PixelsPerPoint: h.PixelsPerPoint})
		case *pb.DisplayServerMessage_InputResult:
			id := value.InputResult.GetRequestId()
			s.mu.Lock()
			waiter, ok := s.pending[id]
			delete(s.pending, id)
			s.mu.Unlock()
			if !ok {
				s.fail(status.Error(codes.DataLoss, "unexpected input acknowledgement"))
				return
			}
			waiter <- nil
		case *pb.DisplayServerMessage_Closed:
			if updatesClosed || value.Closed == nil {
				s.fail(status.Error(codes.DataLoss, "duplicate display close acknowledgement"))
				return
			}
			s.closing.Store(true)
			if value.Closed.Error != "" {
				s.mu.Lock()
				code := codes.Code(value.Closed.Code)
				if code == codes.OK || code > codes.Unauthenticated {
					code = codes.Unknown
				}
				if s.err == nil {
					s.err = status.Error(code, value.Closed.Error)
				}
				s.mu.Unlock()
			}
			s.finishInputs()
			s.retireMappings()
			closeUpdates(s.failure())
			s.ackOnce.Do(func() { close(s.closeAck) })
		default:
			s.fail(status.Error(codes.DataLoss, "unexpected display server message"))
			return
		}
	}
}

func (s *remoteDisplay) mapFrame(id uint64, descriptor *uiapi.FrameDescriptor) (*uiapi.DisplayFrame, error) {
	if descriptor == nil {
		return nil, status.Error(codes.DataLoss, "missing shared frame descriptor")
	}
	if err := descriptor.Validate(); err != nil {
		return nil, status.Error(codes.DataLoss, err.Error())
	}
	d := *descriptor
	if p := s.lastFrame; p != nil && (d.Revision <= p.Revision || d.Generation < p.Generation || (d.Generation == p.Generation && (d.Path != p.Path || d.Sequence <= p.Sequence || d.Width != p.Width || d.Height != p.Height || d.Stride != p.Stride))) {
		return nil, status.Error(codes.DataLoss, "shared frame identity did not advance")
	}
	s.mapMu.Lock()
	mapping := s.mappings[d.Generation]
	s.mapMu.Unlock()
	if mapping == nil {
		buffer, err := framebus.Open(d.Path)
		if err != nil {
			return nil, status.Error(codes.DataLoss, "cannot map shared display frame")
		}
		mapping = &displayMapping{buffer: buffer, generation: d.Generation}
		s.mapMu.Lock()
		s.mappings[d.Generation] = mapping
		s.mapMu.Unlock()
	}
	var after uint64
	if p := s.lastFrame; p != nil && p.Generation == d.Generation && p.Revision+1 == d.Revision {
		after = p.Sequence
	}
	frame, err := mapping.buffer.AcquireSequenceAfter(d.Sequence, after)
	if err != nil {
		return nil, status.Error(codes.DataLoss, "leased display sequence is unavailable")
	}
	if uint32(frame.Width) != d.Width || uint32(frame.Height) != d.Height || uint32(frame.Stride) != d.Stride || frame.TimestampNS != d.TimestampNS {
		frame.Release()
		return nil, status.Error(codes.DataLoss, "shared frame header disagrees with descriptor")
	}
	s.mapMu.Lock()
	mapping.refs++
	s.mapMu.Unlock()
	s.lastFrame = &d
	s.retireBefore(d.Generation)
	var released atomic.Bool
	return &uiapi.DisplayFrame{Descriptor: &d, Dirty: frame.Dirty, Texture: frame.SharedTexture(), Frame: &uiapi.Frame{Revision: d.Revision, Width: frame.Width, Height: frame.Height, Stride: frame.Stride, BGRA: frame.Pixels}, Release: func() {
		if released.Swap(true) {
			return
		}
		frame.Release()
		s.mapMu.Lock()
		mapping.refs--
		retire := mapping.retired && mapping.refs == 0
		if retire {
			delete(s.mappings, mapping.generation)
		}
		s.mapMu.Unlock()
		if retire {
			// Release can run on the window thread. Unmapping is infrequent
			// (generation change/close), and stays off that thread. Finish
			// unmapping before allowing the server to remove the retired file.
			go func() {
				_ = mapping.buffer.Close()
				s.returnLease(id)
			}()
			return
		}
		s.returnLease(id)
	}}, nil
}

func (s *remoteDisplay) retireBefore(generation uint64) {
	var retired []*framebus.Buffer
	s.mapMu.Lock()
	for id, mapping := range s.mappings {
		if id < generation {
			mapping.retired = true
			if mapping.refs == 0 {
				delete(s.mappings, id)
				retired = append(retired, mapping.buffer)
			}
		}
	}
	s.mapMu.Unlock()
	for _, buffer := range retired {
		_ = buffer.Close()
	}
}

func (s *remoteDisplay) retireMappings() {
	var retired []*framebus.Buffer
	s.mapMu.Lock()
	for id, mapping := range s.mappings {
		mapping.retired = true
		if mapping.refs == 0 {
			delete(s.mappings, id)
			retired = append(retired, mapping.buffer)
		}
	}
	s.mapMu.Unlock()
	for _, buffer := range retired {
		_ = buffer.Close()
	}
}
