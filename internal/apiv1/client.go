package apiv1

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type Client struct {
	Root       string
	NoStart    bool
	mu         sync.Mutex
	conn       *grpc.ClientConn
	token      string
	opening    chan struct{}
	cancelOpen context.CancelFunc
	closed     bool
	cursor     uint64
}

func NewClient(root string) *Client {
	if root == "" {
		root = os.Getenv("SINAPIS_DATA_DIR")
	}
	return &Client{Root: root}
}
func (c *Client) root() (string, error) {
	if c.Root == "" {
		return vm.DefaultRoot()
	}
	return filepath.Abs(c.Root)
}
func (c *Client) connect(ctx context.Context) (*grpc.ClientConn, string, error) {
	c.mu.Lock()
	// Share one local handshake. A shorter-lived request can leave the
	// queue without cancelling the opener or waiting out its deadline.
	for c.opening != nil && !c.closed {
		done := c.opening
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-done:
		}
		c.mu.Lock()
	}
	if c.closed {
		c.mu.Unlock()
		return nil, "", errors.New("API client closed")
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, "", err
	}
	if c.conn != nil {
		conn, token := c.conn, c.token
		c.mu.Unlock()
		return conn, token, nil
	}
	openCtx, cancel := context.WithCancel(ctx)
	c.opening, c.cancelOpen = make(chan struct{}), cancel
	c.mu.Unlock()

	conn, token, err := c.openSession(openCtx)
	cancel()
	c.mu.Lock()
	close(c.opening)
	c.opening, c.cancelOpen = nil, nil
	closed := c.closed
	if !closed && err == nil {
		c.conn, c.token = conn, token
	}
	c.mu.Unlock()
	if closed && conn != nil {
		conn.Close()
		return nil, "", errors.New("API client closed")
	}
	return conn, token, err
}

func (c *Client) openSession(ctx context.Context) (*grpc.ClientConn, string, error) {
	root, err := c.root()
	if err != nil {
		return nil, "", err
	}
	// Resolve the per-user pipe name once for this transport, including
	// retries while a newly launched daemon starts listening.
	path, err := address(root)
	if err != nil {
		return nil, "", err
	}
	// The endpoint is a local socket or named pipe. A just-spawned daemon
	// normally starts listening long before gRPC's default one-second retry.
	retry := backoff.DefaultConfig
	retry.BaseDelay = 10 * time.Millisecond
	var starting atomic.Bool
	conn, err := grpc.NewClient("passthrough:///sinapis",
		grpc.WithTransportCredentials(localCredentials{}),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return dialSession(ctx, path, &starting)
		}),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: retry, MinConnectTimeout: 8 * time.Second}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<20)))
	if err != nil {
		return nil, "", err
	}
	open := func(timeout time.Duration, wait bool) (*pb.Session, error) {
		p, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return pb.NewAccessClient(conn).LocalSession(p, &pb.Empty{}, grpc.WaitForReady(wait))
	}
	// Fail fast on an unwired endpoint, but allow an already connected
	// daemon the full session deadline when the host is busy.
	const sessionTimeout = 8 * time.Second
	firstTimeout := sessionTimeout
	if c.NoStart {
		firstTimeout = 300 * time.Millisecond
	}
	session, err := open(firstTimeout, c.NoStart)
	if !c.NoStart && ctx.Err() == nil && status.Code(err) == codes.Unavailable {
		var owner *filelock.Lock
		owner, err = startDaemon(root)
		if err == nil {
			// Keep ownership until the endpoint accepts sessions. Contending
			// clients wait on the same transport without spawning another process.
			if owner != nil {
				defer owner.Close()
			}
			starting.Store(true)
			conn.ResetConnectBackoff()
			session, err = open(sessionTimeout, true)
			starting.Store(false)
		}
	}
	if err != nil {
		conn.Close()
		return nil, "", err
	}
	return conn, session.Token, nil
}

// Only accelerate a missing endpoint during the startup handshake. gRPC
// retains its normal long backoff after a connected daemon disconnects.
func dialSession(ctx context.Context, path string, starting *atomic.Bool) (net.Conn, error) {
	delay := 10 * time.Millisecond
	for {
		conn, err := dialLocal(ctx, path)
		if err == nil || !starting.Load() || !(errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)) {
			return conn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 40*time.Millisecond)
		}
	}
}

func startDaemon(root string) (*filelock.Lock, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	lock, err := filelock.Acquire(filepath.Join(root, "startup.lock"))
	if errors.Is(err, filelock.ErrBusy) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := spawnDaemon(root); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func spawnDaemon(root string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(root, "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(executable, "daemon", "--data-dir", root)
	cmd.Stdout, cmd.Stderr = log, log
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
func bearer(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}
func (c *Client) Load(ctx context.Context) (uiapi.Snapshot, error) {
	conn, token, err := c.connect(ctx)
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	snap, err := pb.NewVmsClient(conn).List(bearer(ctx, token), &pb.Query{})
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	c.mu.Lock()
	c.cursor = snap.EventCursor
	c.mu.Unlock()
	return snapshotUI(snap), nil
}
func (c *Client) Execute(ctx context.Context, op *pb.Operation, emit func(*pb.Update)) (*pb.Update, error) {
	p, ok := route(op.GetAction())
	if !ok {
		return nil, errors.New("unknown API action")
	}
	conn, token, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	ctx = bearer(ctx, token)
	ctx, consumeTiming := requestLaunchTiming(ctx, op)
	var stream grpc.ServerStreamingClient[pb.Update]
	switch p.service {
	case "Vms":
		stream, err = pb.NewVmsClient(conn).Run(ctx, op)
	case "Tasks":
		stream, err = pb.NewTasksClient(conn).Run(ctx, op)
	case "Engines":
		stream, err = pb.NewEnginesClient(conn).Run(ctx, op)
	case "Devices":
		stream, err = pb.NewDevicesClient(conn).Run(ctx, op)
	case "Store":
		stream, err = pb.NewStoreClient(conn).Run(ctx, op)
	case "Settings":
		stream, err = pb.NewSettingsClient(conn).Run(ctx, op)
	}
	if err != nil {
		return nil, err
	}
	for {
		value, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("API stream ended before a final result")
		}
		if err != nil {
			return nil, err
		}
		if value.Finished {
			if value.Error != "" {
				return value, errors.New(value.Error)
			}
			return value, nil
		}
		if consumeTiming != nil && consumeTiming(value) {
			continue
		}
		if emit != nil {
			emit(value)
		}
	}
}
func (c *Client) Run(ctx context.Context, r uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	result, err := c.Execute(ctx, operation(r), func(v *pb.Update) {
		if emit != nil {
			emit(updateUI(v))
		}
	})
	if result == nil {
		return uiapi.Event{}, err
	}
	return updateUI(result), err
}
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	conn, cancel := c.conn, c.cancelOpen
	c.conn, c.token = nil, ""
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		return conn.Close()
	}
	return nil
}

// Serve runs only on an OS-protected local listener supplied by the owner.
func Serve(ctx context.Context, l net.Listener, s *Server) error {
	g := grpc.NewServer(grpc.Creds(localCredentials{}), grpc.UnaryInterceptor(s.Tokens.Unary), grpc.StreamInterceptor(s.Tokens.Stream), grpc.MaxRecvMsgSize(4<<20), grpc.MaxSendMsgSize(16<<20), grpc.MaxConcurrentStreams(64))
	s.Register(g)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			g.Stop()
		case <-done:
		}
	}()
	err := g.Serve(l)
	close(done)
	if ctx.Err() != nil || errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}
