package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/nativevsock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// nativeChannels lives with the engine process, independent of any UI window.
type nativeChannels struct {
	// Opening a phone display and freezing existing input must not overlap.
	displayQMP  string
	displayGate sync.RWMutex
	interactive func()              // once per engine, only when a display and the guest are both ready
	phones      [16]*displaySession // protected by Manager.mu
	touchProbe  *touchProbeCoordinator
	mu          sync.Mutex
	listener    net.Listener
	http        *http.Server
	client      *guest.Client
	probe       guestProbe
	ram         *os.File
	mux         *nativevsock.Mux
	ready       chan struct{}
	closed      chan struct{}
	once        sync.Once
	wg          sync.WaitGroup

	checkRX        func(context.Context) (ready, known bool) // 首次放行后清空，由 mu 保护
	canResetVSock  func(context.Context) bool
	resetAttempted bool // 由 Manager.mu 保护，与引擎进程同寿命
}

func prepareNative(spec *vm.Spec, qmp string, translationThreads int) (*exec.Cmd, *nativeChannels, error) {
	return prepareNativeBoot(spec, qmp, translationThreads, false, false)
}

func prepareNativeBoot(spec *vm.Spec, qmp string, translationThreads int, first, warm bool) (*exec.Cmd, *nativeChannels, error) {
	bind := guestProbes[spec.NativeGuestID()]
	if bind == nil {
		return nil, nil, errors.New("未注册该客体的生命周期探针")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	ram, ramPath, err := nativeRAM(spec.NativeMemoryGiB(), filepath.Join(spec.Directory, "guest-ram"))
	if err != nil {
		l.Close()
		return nil, nil, err
	}
	s := &nativeChannels{listener: l, ram: ram, ready: make(chan struct{}), closed: make(chan struct{}), touchProbe: newTouchProbeCoordinator()}
	cmd, err := engine.NativeCommandWithAccelerator(*spec, engine.NativeOptions{
		HostCPUs: engine.EffectiveHostCPUs(), FirstBoot: first,
		QMP: qmp, GuestTransport: l.Addr().String(), SharedMemory: ramPath, TranslationThreads: translationThreads,
	}, os.Getenv("SINAPIS_ACCELERATOR"))
	if err != nil {
		s.Close()
		return nil, nil, err
	}
	if qmp != "" {
		s.displayQMP, err = nativeMonitorAddress()
		if err == nil && s.displayQMP == qmp {
			err = errors.New("显示与控制端口冲突，请重试启动")
		}
		if err == nil {
			err = engine.ConfigureDisplayMonitor(cmd, s.displayQMP)
		}
		if err != nil {
			s.Close()
			return nil, nil, err
		}
	}
	engine.ConfigureFrameTextures(cmd)
	if ram != nil {
		// The first ExtraFile becomes fd 3. Ownership locks are appended later.
		cmd.ExtraFiles = append(cmd.ExtraFiles, ram)
	}
	if !first && spec.NativeGuestID() == vm.IOSARM64 && qmp != "" {
		s.canResetVSock = func(ctx context.Context) bool { return engine.CanResetVSock(ctx, qmp) }
		if !warm {
			s.checkRX = func(ctx context.Context) (bool, bool) { return engine.VSockCanReceive(ctx, qmp) }
		}
	}
	s.probe, err = bind(s, spec)
	if err != nil {
		s.Close()
		return nil, nil, err
	}
	s.wg.Add(1)
	go func(cid uint32) { defer s.wg.Done(); s.acceptLoop(cid) }(spec.CID)
	return cmd, s, nil
}

// 通过本轮 HTTP 错误链携带代次，避免已取消请求遗留的异步拨号参与恢复。
type coldProbeDial struct{}
type handshakeTimeout struct{ mux *nativevsock.Mux }

func (*handshakeTimeout) Error() string { return context.DeadlineExceeded.Error() }
func (*handshakeTimeout) Unwrap() error { return context.DeadlineExceeded }

func (s *nativeChannels) dialGuest(ctx context.Context, port uint32) (net.Conn, error) {
	s.mu.Lock()
	// 外部 HTTP 代理也会拨号。不能让被取消的请求在冷启动时排入引擎。
	if s.checkRX != nil {
		s.mu.Unlock()
		return nil, errors.New("客体尚未提供 vsock 接收缓冲")
	}
	mux, ready := s.mux, s.ready
	s.mu.Unlock()
	bound := mux != nil
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closed:
		return nil, net.ErrClosed
	case <-ready:
	}
	if !bound {
		s.mu.Lock()
		mux = s.mux
		s.mu.Unlock()
		if mux == nil {
			return nil, errors.New("引擎客体通道尚未就绪")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := mux.DialContext(ctx, port)
	if bound && err == context.DeadlineExceeded && ctx.Err() == context.DeadlineExceeded && ctx.Value(coldProbeDial{}) == true {
		return nil, &handshakeTimeout{mux}
	}
	return conn, err
}

// Each disconnected interval has its own signal. A first-boot notification
// cannot establish that the transport survived a loadvm.
func (s *nativeChannels) bindingReady() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}

func (s *nativeChannels) ensureTouchProbe() *touchProbeCoordinator {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.touchProbe == nil {
		s.touchProbe = newTouchProbeCoordinator()
	}
	return s.touchProbe
}

func (s *nativeChannels) invalidateTouchProbe() {
	if s == nil {
		return
	}
	s.mu.Lock()
	coord := s.touchProbe
	s.mu.Unlock()
	if coord != nil {
		coord.invalidate()
	}
}

// Capture the pre-load transport. The replacement can arrive before the QMP
// reply on Windows. Never retire that new socket or wait for the old TCP EOF.
func (s *nativeChannels) beforeRestore() func() {
	s.invalidateTouchProbe()
	s.mu.Lock()
	old := s.mux
	s.checkRX = nil // 恢复快照后使用热启动握手预算
	s.mu.Unlock()
	return func() {
		if old != nil {
			s.unbind(old)
			old.Close()
		}
	}
}

func (s *nativeChannels) unbind(old *nativevsock.Mux) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mux == old {
		s.mux = nil
		s.ready = make(chan struct{})
	}
}

func (s *nativeChannels) acceptLoop(cid uint32) {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		mux, err := nativevsock.New(conn, cid)
		if err != nil {
			conn.Close()
			continue
		}
		s.mu.Lock()
		select {
		case <-s.closed:
			s.mu.Unlock()
			mux.Close()
			return
		default:
		}
		// QEMU on Windows can establish a replacement chardev socket after a
		// virtio reset while the previous loopback socket has not delivered EOF.
		// Accept immediately and replace the stale mux instead of blocking on it.
		previous := s.mux
		s.mux = mux
		if previous == nil {
			close(s.ready)
		}
		s.mu.Unlock()
		if previous != nil {
			previous.Close()
		}
		s.wg.Add(1)
		go func(current *nativevsock.Mux) {
			defer s.wg.Done()
			select {
			case <-s.closed:
			case <-current.Done():
			}
			current.Close()
			s.unbind(current)
		}(mux)
	}
}

func (s *nativeChannels) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		s.invalidateTouchProbe()
		close(s.closed)
		s.listener.Close()
		if s.http != nil {
			s.http.Close()
		}
		if s.client != nil {
			s.client.Close()
		}
		s.mu.Lock()
		mux := s.mux
		s.mu.Unlock()
		if mux != nil {
			mux.Close()
		}
		s.wg.Wait()
		if s.ram != nil {
			s.ram.Close()
		}
	})
}

func nativeMonitorAddress() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := "tcp://" + l.Addr().String()
	err = l.Close()
	return address, err
}
