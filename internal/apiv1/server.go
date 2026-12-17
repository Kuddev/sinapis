package apiv1

import (
	"context"
	"errors"
	"strings"
	"sync"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/eventbus"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type Server struct {
	pb.UnimplementedVmsServer
	pb.UnimplementedEventsServer
	pb.UnimplementedAccessServer
	pb.UnimplementedPoolServer
	Backend uiapi.Backend
	// DisplayBackend may be supplied by the host independently of Backend.
	// When nil, Backend's optional DisplayBackend implementation is used.
	DisplayBackend uiapi.DisplayBackend
	Tokens         *Tokens
	Bus            *eventbus.Bus
	Audit          interface{ Append(audit.Entry) error }
}

type policy struct {
	service, scope string
	write          bool
}

func route(action string) (policy, bool) {
	switch action {
	case "refresh", "logs", "snapshot.list":
		return policy{"Vms", "read", false}, true
	case "start", "start.warm", "start.cold", "stop", "pause", "resume", "snapshot.create", "snapshot.restore", "snapshot.delete", "vm.display-scale", "vm.configure", "vm.compact":
		return policy{"Vms", "operate", true}, true
	case "register", "provision", "provision.template":
		return policy{"Vms", "install", true}, true
	case "provision.plan":
		return policy{"Vms", "install", false}, true
	case "task.resume", "task.retry", "task.pause", "task.cancel":
		return policy{"Tasks", "operate", true}, true
	case "task.attach-install":
		return policy{"Tasks", "install", true}, true
	case "runtime", "runtime.fetch":
		return policy{"Engines", "install", true}, true
	case "recipe.list", "catalog", "notices", "update.check":
		return policy{"Engines", "read", false}, true
	case "vm.guest.health", "vm.guest.version", "vm.guest.resolution", "guest.health", "connect", "apps.list", "ai.ui_snapshot":
		return policy{"Devices", "read", false}, true
	case "vm.guest.launch", "vm.guest.shutdown", "vm.guest.resume_unlock", "input.type":
		return policy{"Devices", "operate", true}, true
	// Guest transfers can read or create arbitrary paths on the daemon host.
	case "vm.guest.upload", "vm.guest.download", "vm.guest.screenshot":
		return policy{"Devices", "admin", true}, true
	case "device.screenshot":
		return policy{"Devices", "files", true}, true
	case "ipa.inspect", "inspect", "vm.guest.crash":
		return policy{"Devices", "files", false}, true
	case "ipa.install", "install":
		return policy{"Devices", "install", true}, true
	case "app.launch", "launch":
		return policy{"Devices", "operate", true}, true
	case "cache.remove", "cache.clean":
		return policy{"Store", "admin", true}, true
	case "cache.list":
		return policy{"Store", "read", false}, true
	case "settings.save", "settings":
		return policy{"Settings", "admin", true}, true
	case "doctor", "proxy.test":
		return policy{"Settings", "read", false}, true
	case "doctor.action":
		return policy{"Settings", "admin", true}, true
	case "diagnostics.export", "diagnostics", "path.open":
		return policy{"Settings", "files", true}, true
	}
	return policy{}, false
}

func (s *Server) Register(g *grpc.Server) {
	pb.RegisterVmsServer(g, s)
	pb.RegisterTasksServer(g, taskService{s: s})
	pb.RegisterEnginesServer(g, engineService{s: s})
	pb.RegisterDevicesServer(g, deviceService{s: s})
	pb.RegisterStoreServer(g, storeService{s: s})
	pb.RegisterSettingsServer(g, settingsService{s: s})
	pb.RegisterEventsServer(g, s)
	pb.RegisterAccessServer(g, s)
	pb.RegisterPoolServer(g, s)
}

// Generated service interfaces have identical Run methods but distinct embedding
// requirements. Each wrapper retains the service identity for authorization.
type taskService struct {
	pb.UnimplementedTasksServer
	s *Server
}
type engineService struct {
	pb.UnimplementedEnginesServer
	s *Server
}
type deviceService struct {
	pb.UnimplementedDevicesServer
	s *Server
}
type storeService struct {
	pb.UnimplementedStoreServer
	s *Server
}
type settingsService struct {
	pb.UnimplementedSettingsServer
	s *Server
}

func (v taskService) Run(r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	return v.s.run("Tasks", r, stream)
}
func (v engineService) Run(r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	return v.s.run("Engines", r, stream)
}
func (v deviceService) Run(r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	return v.s.run("Devices", r, stream)
}
func (v storeService) Run(r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	return v.s.run("Store", r, stream)
}
func (v settingsService) Run(r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	return v.s.run("Settings", r, stream)
}
func (s *Server) Run(r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	return s.run("Vms", r, stream)
}

func (s *Server) List(ctx context.Context, _ *pb.Query) (*pb.Snapshot, error) {
	if err := require(ctx, "read"); err != nil {
		return nil, err
	}
	cursor := uint64(0)
	if s.Bus != nil {
		cursor = s.Bus.Last()
	}
	snap, err := s.Backend.Load(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	result := snapshot(snap)
	result.EventCursor = cursor
	return result, nil
}
func (s *Server) record(ctx context.Context, action, target, result string) error {
	p, _ := ctx.Value(principalKey{}).(Principal)
	if s.Audit == nil {
		return status.Error(codes.FailedPrecondition, "audit writer unavailable")
	}
	if err := s.Audit.Append(audit.Entry{Actor: p.ID, Action: action, Target: target, Result: result}); err != nil {
		return status.Error(codes.Internal, "audit append failed: "+err.Error())
	}
	if s.Bus != nil {
		_, err := s.Bus.Publish(eventbus.Event{Type: "audit", Payload: []byte(action + ":" + result)})
		if err != nil {
			return status.Error(codes.Internal, err.Error())
		}
	}
	return nil
}
func (s *Server) run(service string, r *pb.Operation, stream grpc.ServerStreamingServer[pb.Update]) error {
	ctx := stream.Context()
	p, ok := route(r.GetAction())
	if !ok || p.service != service {
		return status.Error(codes.InvalidArgument, "operation does not belong to this service")
	}
	if err := require(ctx, p.scope); err != nil {
		return err
	}
	// A runtime override selects an executable on the daemon host.
	if r.Action == "vm.compact" && r.Runtime != "" {
		if err := require(ctx, "admin"); err != nil {
			return err
		}
	}
	if r.Launch {
		if err := require(ctx, "operate"); err != nil {
			return err
		}
	}
	if r.Resources != nil && (r.Resources.Cpu < 0 || r.Resources.Cpu > 64 || r.Resources.RamMb < 0 || r.Resources.RamMb > 128*1024 || r.Resources.RamMb%1024 != 0 || r.Resources.DiskGb < 0 || r.Resources.DiskGb > 2048 || r.Resources.DisplayScale < 0 || r.Resources.DisplayScale > 3) {
		return status.Error(codes.InvalidArgument, "invalid resources")
	}
	if r.IdempotencyKey != "" {
		return status.Error(codes.Unimplemented, "idempotency keys are not implemented; request was not executed")
	}
	if r.SnapshotCold && r.SnapshotLive {
		return status.Error(codes.InvalidArgument, "conflicting snapshot modes")
	}
	if r.DisplayScale < 0 || r.DisplayScale > 3 || (r.DisplayHz != 0 && r.DisplayHz != 30 && r.DisplayHz != 60 && r.DisplayHz != 120) {
		return status.Error(codes.InvalidArgument, "invalid display scale or refresh rate")
	}
	if r.Force && r.Action != "start" && r.Action != "start.cold" {
		return status.Error(codes.InvalidArgument, "force applies only to VM start")
	}
	if p.write {
		if err := s.record(ctx, r.Action, r.Id, "accepted"); err != nil {
			return err
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var publishErr error
	publish := func(e uiapi.Event, final bool) {
		mu.Lock()
		defer mu.Unlock()
		if publishErr != nil {
			return
		}
		e.Finished = final
		u := update(e)
		if s.Bus != nil {
			kind := ""
			if e.Task != nil {
				kind = "task.progress"
			} else if e.Snapshot != nil && p.write {
				kind = "vm.state"
			}
			if kind != "" {
				data, err := proto.Marshal(u)
				if err != nil {
					publishErr = err
					cancel()
					return
				}
				event := eventbus.Event{Type: kind, VMID: r.Id, Payload: data}
				if e.Task != nil {
					event.TaskID = e.Task.ID
					event.VMID = e.Task.DeviceID
				}
				if _, err = s.Bus.Publish(event); err != nil {
					publishErr = err
					cancel()
					return
				}
			}
		}
		if err := stream.Send(u); err != nil {
			publishErr = err
			cancel()
		}
	}
	runCtx = serveLaunchTiming(runCtx, r, publish)
	final, err := s.Backend.Run(runCtx, operationUI(r), func(e uiapi.Event) { publish(e, false) })
	if err == nil {
		err = final.Err
	}
	final.Err = err
	if p.write {
		result := "completed"
		if err != nil {
			result = "failed"
		}
		if errors.Is(err, context.Canceled) {
			result = "cancelled"
		}
		if auditErr := s.record(ctx, r.Action, r.Id, result); auditErr != nil {
			return auditErr
		}
	}
	publish(final, true)
	mu.Lock()
	defer mu.Unlock()
	return publishErr
}
func (s *Server) Subscribe(r *pb.Subscription, stream grpc.ServerStreamingServer[pb.Event]) error {
	if err := require(stream.Context(), "read"); err != nil {
		return err
	}
	if s.Bus == nil {
		return status.Error(codes.Unavailable, "event bus unavailable")
	}
	for _, kind := range r.Types {
		if kind == "audit" {
			if err := require(stream.Context(), "admin"); err != nil {
				return err
			}
		}
	}
	types := r.Types
	if len(types) == 0 && require(stream.Context(), "admin") != nil {
		types = []string{"vm.state", "task.progress", "task.step", "task.log", "engine.state", "metrics.sample", "device.ui.changed", "device.notification", "guest.log"}
	}
	err := s.Bus.Subscribe(stream.Context(), r.Since, eventbus.Filter{Types: types, VMIDs: r.VmIds, TaskIDs: r.TaskIds}, func(e eventbus.Event) error {
		return stream.Send(&pb.Event{Seq: e.Seq, TimeUnixNs: e.Time.UnixNano(), VmId: e.VMID, TaskId: e.TaskID, Type: e.Type, Payload: e.Payload})
	})
	if errors.Is(err, eventbus.ErrCursorExpired) {
		return status.Error(codes.OutOfRange, err.Error())
	}
	if errors.Is(err, eventbus.ErrClosed) {
		return status.Error(codes.Unavailable, err.Error())
	}
	return err
}
func (s *Server) LocalSession(ctx context.Context, _ *pb.Empty) (*pb.Session, error) {
	remote, ok := peer.FromContext(ctx)
	if !ok || remote.AuthInfo == nil || remote.AuthInfo.AuthType() != "sinapis-local-user" {
		return nil, status.Error(codes.PermissionDenied, "local OS user transport required")
	}
	token, err := s.Tokens.Issue("local-user", "admin")
	if err != nil {
		return nil, status.Error(codes.ResourceExhausted, err.Error())
	}
	return &pb.Session{Token: token}, nil
}
func (s *Server) Grant(ctx context.Context, r *pb.GrantRequest) (*pb.Session, error) {
	if err := require(ctx, "admin"); err != nil {
		return nil, err
	}
	if len(r.ClientId) > 128 || strings.TrimSpace(r.ClientId) == "" {
		return nil, status.Error(codes.InvalidArgument, "client identity required")
	}
	scopes := r.Scopes
	if len(scopes) == 0 {
		scopes = []string{"read", "operate"}
	}
	if err := s.record(ctx, "access.grant", r.ClientId, "accepted"); err != nil {
		return nil, err
	}
	token, err := s.Tokens.Issue(r.ClientId, scopes...)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &pb.Session{Token: token}, nil
}
func (s *Server) Revoke(ctx context.Context, r *pb.Session) (*pb.Empty, error) {
	if err := require(ctx, "admin"); err != nil {
		return nil, err
	}
	if err := s.record(ctx, "access.revoke", "", "accepted"); err != nil {
		return nil, err
	}
	s.Tokens.Revoke(r.Token)
	return &pb.Empty{}, nil
}
