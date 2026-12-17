package apiv1

import (
	"context"
	"errors"
	"io"
	"math"
	"sync"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type displayReceived struct {
	message *pb.DisplayClientMessage
	err     error
}

type displayInputResult struct {
	id     uint64
	err    error
	denied bool
}

// A single worker preserves input order while the stream continues to receive
// Close and Release during the audit fsync and a slow backend Send.
func runDisplayInputs(ctx context.Context, session uiapi.DisplaySession, inputs <-chan *pb.DisplayInput, results chan<- displayInputResult, done chan<- struct{}, admit func() error) {
	defer close(done)
	var budget uiapi.DisplayInputBudget
	for {
		select {
		case <-ctx.Done():
			return
		case input := <-inputs:
			if ctx.Err() != nil {
				return
			}
			result := displayInputResult{id: input.RequestId}
			if err := admit(); err != nil {
				result.err, result.denied = err, true
			} else {
				if ctx.Err() != nil {
					return
				}
				inputCtx, cancel := context.WithTimeout(ctx, budget.Timeout(input.Events))
				result.err = session.Send(inputCtx, uiapi.DisplayInput{Events: input.Events, Button: input.Button})
				cancel()
			}
			select {
			case results <- result:
			case <-ctx.Done():
				return
			}
			if result.err != nil {
				return
			}
		}
	}
}

func (v deviceService) Display(stream grpc.BidiStreamingServer[pb.DisplayClientMessage, pb.DisplayServerMessage]) error {
	return v.s.display(stream)
}

// An active native display needs one live process record. Preserve snapshot
// lookup for inactive devices, separate display backends and other runtimes.
func (s *Server) displayTarget(ctx context.Context, id string) (uiapi.DisplayBackend, *uiapi.Device, error) {
	if source, ok := s.Backend.(interface {
		ResolveDisplayBackend(context.Context) (uiapi.DisplayBackend, error)
	}); ok && s.DisplayBackend == nil {
		resolved, err := source.ResolveDisplayBackend(ctx)
		if err != nil {
			return nil, nil, err
		}
		if live, ok := resolved.(interface {
			ActiveDisplayTarget(string) (uiapi.DisplayBackend, *uiapi.Device)
		}); ok {
			if target, device := live.ActiveDisplayTarget(id); device != nil {
				return target, device, nil
			}
		}
	}
	backend := s.DisplayBackend
	if backend == nil {
		backend, _ = s.Backend.(uiapi.DisplayBackend)
	}
	if backend == nil {
		return nil, nil, nil
	}
	snapshot, err := s.Backend.Load(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i := range snapshot.Devices {
		if snapshot.Devices[i].ID == id {
			return backend, &snapshot.Devices[i], nil
		}
	}
	return backend, nil, nil
}

func (s *Server) display(stream grpc.BidiStreamingServer[pb.DisplayClientMessage, pb.DisplayServerMessage]) (result error) {
	ctx, stopReader := context.WithCancel(stream.Context())
	defer stopReader()
	if err := require(ctx, "read"); err != nil {
		return err
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	open := first.GetOpen()
	if open == nil || !vm.ValidID(open.Id) || open.Display > 15 || open.Fps > 240 || (open.Scale != 1 && open.Scale != 2 && open.Scale != 4) {
		return status.Error(codes.InvalidArgument, "first display message must contain a valid open request")
	}
	backend, device, err := s.displayTarget(ctx, open.Id)
	if err != nil {
		return status.Error(codes.Unavailable, "cannot load display capabilities")
	}
	if backend == nil {
		return status.Error(codes.Unimplemented, "native display backend unavailable")
	}
	if device == nil || device.ID != open.Id {
		return status.Error(codes.NotFound, "device not found")
	}
	if open.Fps == 0 && device.DisplayHz > 0 {
		open.Fps = uint32(device.DisplayHz)
	}
	if !device.Capabilities["console.embed"].Available || !device.Capabilities["frames.shm"].Available {
		return status.Error(codes.FailedPrecondition, "shared native display is not available")
	}
	if device.State != "running" && device.State != "starting" && device.State != "paused" {
		return status.Error(codes.FailedPrecondition, "device has no active display")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	session, err := backend.OpenDisplay(runCtx, uiapi.DisplayRequest{ID: open.Id, Display: open.Display, FPS: open.Fps, Scale: open.Scale})
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	if session == nil {
		return status.Error(codes.Internal, "display backend returned no session")
	}
	inputs := make(chan *pb.DisplayInput, 16)
	inputResults := make(chan displayInputResult)
	inputDone := make(chan struct{})
	principal, _ := ctx.Value(principalKey{}).(Principal)
	authorize := func(scope string) error {
		return s.Tokens.reauthorize(principal, scope)
	}
	// Only the ordered worker writes these flags. Teardown waits for inputDone.
	// A viewer never needs an input audit. An interactive operator can overlap
	// both durable appends with first-frame delivery, even on a slow drive.
	hint := metadata.ValueFromIncomingContext(ctx, interactiveDisplayHeader)
	interactive := len(hint) == 1 && hint[0] == "1"
	var audited, used bool
	go func() {
		prepare := sync.OnceValue(func() error {
			err := s.record(ctx, "display.input", open.Id, "accepted")
			audited = err == nil
			return err
		})
		if interactive && runCtx.Err() == nil && authorize("operate") == nil {
			// A failed preparation still permits viewing. Surface it on input.
			_ = prepare()
		}
		runDisplayInputs(runCtx, session, inputs, inputResults, inputDone, func() error {
			if err := prepare(); err != nil {
				return err
			}
			// Preparation is not a grant. Recheck after disk I/O and queue delay.
			if err := authorize("operate"); err != nil {
				return err
			}
			used = true
			return nil
		})
	}()
	caps := device.Capabilities
	leases := make(map[uint64]*uiapi.DisplayFrame, uiapi.DisplayMaxInFlight)
	var pending *uiapi.DisplayFrame
	var nextLease, lastInput, lastRequest uint64
	var lastFrame uiapi.FrameDescriptor
	closed := false
	var closeErr, failure error
	closeBackend := func() error {
		if !closed {
			closed = true
			cancel()
			<-inputDone
			releaseFrame(pending)
			pending = nil
			closeErr = session.Close()
		}
		return closeErr
	}
	defer func() {
		closeBackend()
		for _, frame := range leases {
			releaseFrame(frame)
		}
		if audited {
			outcome := "completed"
			if result != nil || closeErr != nil || failure != nil {
				outcome = "failed"
			} else if !used {
				outcome = "unused"
			}
			if auditErr := s.record(ctx, "display.input", open.Id, outcome); result == nil && auditErr != nil {
				result = auditErr
			}
		}
	}()
	// The grant may have changed during the native producer handshake.
	if err := authorize("read"); err != nil {
		return err
	}
	// One audit pair records this ordered input session, never keystrokes or
	// coordinates. Disk writes are outside the per-event input path.
	if err := stream.Send(&pb.DisplayServerMessage{Message: &pb.DisplayServerMessage_Opened{Opened: &pb.DisplayOpened{MaxInFlight: uiapi.DisplayMaxInFlight, InputAllowed: authorize("operate") == nil}}}); err != nil {
		return err
	}
	commands := make(chan displayReceived, 1)
	go func() {
		for {
			message, err := stream.Recv()
			select {
			case commands <- displayReceived{message, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	updates := session.Updates()
	revoked := principal.revoked
	var expiry <-chan time.Time
	if !principal.Expires.IsZero() {
		timer := time.NewTimer(time.Until(principal.Expires))
		defer timer.Stop()
		expiry = timer.C
	}
	sendPending := func() error {
		if pending == nil || len(leases) >= uiapi.DisplayMaxInFlight {
			return nil
		}
		if err := authorize("read"); err != nil {
			return err
		}
		nextLease++
		frame := pending
		pending = nil
		leases[nextLease] = frame
		return stream.Send(displayFrameMessage(nextLease, frame.Descriptor))
	}
	finish := func(reason error) error {
		if err := closeBackend(); reason == nil {
			reason = err
		}
		updates = nil
		message := ""
		code := codes.OK
		if reason != nil {
			message = reason.Error()
			code = status.Code(reason)
			failure = reason
		}
		return stream.Send(&pb.DisplayServerMessage{Message: &pb.DisplayServerMessage_Closed{Closed: &pb.DisplayClosed{Error: message, Code: uint32(code)}}})
	}
	for {
		if closed && len(leases) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-revoked:
			if !closed {
				if err := finish(status.Error(codes.Unauthenticated, "display session revoked")); err != nil {
					return err
				}
			}
			revoked = nil
		case <-expiry:
			if !closed {
				if err := finish(status.Error(codes.Unauthenticated, "display session expired")); err != nil {
					return err
				}
			}
			expiry = nil
		case input := <-inputResults:
			if input.err != nil {
				if !input.denied {
					input.err = status.Error(codes.Unavailable, input.err.Error())
				}
				if err := finish(input.err); err != nil {
					return err
				}
				continue
			}
			if err := stream.Send(&pb.DisplayServerMessage{Message: &pb.DisplayServerMessage_InputResult{InputResult: &pb.DisplayInputResult{RequestId: input.id}}}); err != nil {
				return err
			}
		case command := <-commands:
			if command.err != nil {
				if errors.Is(command.err, io.EOF) && len(leases) == 0 {
					if !closed {
						return finish(nil)
					}
					return nil
				}
				return command.err
			}
			switch value := command.message.GetMessage().(type) {
			case *pb.DisplayClientMessage_Release:
				id := value.Release.GetLeaseId()
				frame, ok := leases[id]
				if !ok {
					return status.Error(codes.InvalidArgument, "unknown display lease ID")
				}
				delete(leases, id)
				releaseFrame(frame)
				if !closed {
					if err := sendPending(); err != nil {
						if err := finish(err); err != nil {
							return err
						}
					}
				}
			case *pb.DisplayClientMessage_Close:
				if value.Close == nil {
					return status.Error(codes.InvalidArgument, "empty display close")
				}
				if closed {
					continue
				}
				if err := finish(nil); err != nil {
					return err
				}
			case *pb.DisplayClientMessage_Input:
				if closed {
					// Input already in transit can arrive after a backend close.
					// Closed has rejected all input waiters; keep draining leases.
					continue
				}
				if err := authorize("operate"); err != nil {
					if err := finish(err); err != nil {
						return err
					}
					continue
				}
				next, err := validateDisplayInput(value.Input, open.Display, lastInput, caps)
				if value.Input.GetRequestId() <= lastRequest {
					err = status.Error(codes.InvalidArgument, "input request IDs must increase")
				}
				if err != nil {
					if err := finish(err); err != nil {
						return err
					}
					continue
				}
				select {
				case inputs <- value.Input:
					lastInput, lastRequest = next, value.Input.RequestId
				default:
					if err := finish(status.Error(codes.ResourceExhausted, "display input queue full")); err != nil {
						return err
					}
				}
			default:
				return status.Error(codes.InvalidArgument, "unexpected display message")
			}
		case update, ok := <-updates:
			if !ok {
				if err := finish(errors.New("native display disconnected")); err != nil {
					return err
				}
				continue
			}
			if update.Capabilities != nil {
				caps = update.Capabilities
			}
			if update.Err != nil {
				releaseFrame(update.Frame)
				if err := finish(update.Err); err != nil {
					return err
				}
				continue
			}
			if update.Frame != nil {
				frame := update.Frame
				d := frame.Descriptor
				if d == nil || frame.Release == nil {
					releaseFrame(frame)
					if err := finish(status.Error(codes.Internal, "backend frame has no shared descriptor or lease")); err != nil {
						return err
					}
					continue
				}
				if err := d.Validate(); err != nil {
					releaseFrame(frame)
					if err := finish(status.Error(codes.DataLoss, err.Error())); err != nil {
						return err
					}
					continue
				}
				if !advancesDisplayFrame(&lastFrame, d) {
					releaseFrame(frame)
					if err := finish(status.Error(codes.DataLoss, "shared frame identity did not advance")); err != nil {
						return err
					}
					continue
				}
				lastFrame = *d
				releaseFrame(pending)
				pending = frame
				if err := sendPending(); err != nil {
					if err := finish(err); err != nil {
						return err
					}
					continue
				}
			}
			if update.HealthKnown || update.PixelsPerPoint != 0 {
				if math.IsNaN(float64(update.PixelsPerPoint)) || math.IsInf(float64(update.PixelsPerPoint), 0) || update.PixelsPerPoint < 0 || update.PixelsPerPoint > 16 {
					if err := finish(status.Error(codes.DataLoss, "invalid display point scale")); err != nil {
						return err
					}
					continue
				}
				if err := authorize("read"); err != nil {
					if err := finish(err); err != nil {
						return err
					}
					continue
				}
				if err := stream.Send(&pb.DisplayServerMessage{Message: &pb.DisplayServerMessage_Health{Health: &pb.DisplayHealth{Known: update.HealthKnown, Healthy: update.Healthy, PixelsPerPoint: update.PixelsPerPoint}}}); err != nil {
					return err
				}
			}
		}
	}
}
