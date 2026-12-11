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
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/nativevsock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// nativeChannels lives with the engine process, independent of any UI window.
type nativeChannels struct {
	mu       sync.Mutex
	listener net.Listener
	http     *http.Server
	client   *guest.Client
	ram      *os.File
	mux      *nativevsock.Mux
	ready    chan struct{}
	closed   chan struct{}
	once     sync.Once
	wg       sync.WaitGroup
}

func prepareNative(spec *vm.Spec, qmp string, translationThreads int) (*exec.Cmd, *nativeChannels, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	bridge, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		l.Close()
		return nil, nil, err
	}
	ram, ramPath, err := nativeRAM(spec.MemoryGiB, filepath.Join(spec.Directory, "guest-ram"))
	if err != nil {
		l.Close()
		bridge.Close()
		return nil, nil, err
	}
	s := &nativeChannels{listener: l, ram: ram, ready: make(chan struct{}), closed: make(chan struct{})}
	cmd, err := engine.NativeCommand(*spec, engine.NativeOptions{QMP: qmp, GuestTransport: l.Addr().String(), SharedMemory: ramPath, TranslationThreads: translationThreads})
	if err != nil {
		l.Close()
		bridge.Close()
		if ram != nil {
			ram.Close()
		}
		return nil, nil, err
	}
	if ram != nil {
		// The first ExtraFile becomes fd 3. Ownership locks are appended later.
		cmd.ExtraFiles = append(cmd.ExtraFiles, ram)
	}
	spec.Endpoint = "http://" + bridge.Addr().String()
	s.client = guest.NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.closed:
			return nil, net.ErrClosed
		case <-s.ready:
		}
		s.mu.Lock()
		mux := s.mux
		s.mu.Unlock()
		if mux == nil {
			return nil, errors.New("引擎客体通道尚未就绪")
		}
		return mux.DialContext(ctx, 1339)
	})
	s.http = &http.Server{Handler: s.client.BridgeHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, WriteTimeout: 10 * time.Minute, MaxHeaderBytes: 64 << 10}
	s.wg.Add(2)
	go func() { defer s.wg.Done(); _ = s.http.Serve(bridge) }()
	go func() { defer s.wg.Done(); s.acceptLoop(spec.CID) }()
	return cmd, s, nil
}

func (s *nativeChannels) acceptLoop(cid uint32) {
	first := true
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
		if first {
			close(s.ready)
			first = false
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
			s.mu.Lock()
			if s.mux == current {
				s.mux = nil
			}
			s.mu.Unlock()
		}(mux)
	}
}

func (s *nativeChannels) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.closed)
		s.listener.Close()
		s.http.Close()
		s.client.Close()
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
