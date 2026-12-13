package daemon

import (
	"net"
	"testing"
	"time"
)

func TestNativeAcceptLoopReplacesStaleConnectionWithoutWaitingForEOF(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &nativeChannels{listener: l, ready: make(chan struct{}), closed: make(chan struct{})}
	s.wg.Add(1)
	go func() { defer s.wg.Done(); s.acceptLoop(3) }()
	defer func() {
		close(s.closed)
		l.Close()
		s.mu.Lock()
		mux := s.mux
		s.mu.Unlock()
		if mux != nil {
			mux.Close()
		}
		s.wg.Wait()
	}()

	stale, err := net.DialTimeout("tcp", l.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	select {
	case <-s.bindingReady():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first vsock connection")
	}
	s.mu.Lock()
	firstMux := s.mux
	s.mu.Unlock()
	if firstMux == nil {
		t.Fatal("first mux missing")
	}

	retire := s.beforeRestore()
	// Simulate QEMU reconnecting after a virtio reset while the first socket
	// stays open without sending EOF.
	fresh, err := net.DialTimeout("tcp", l.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		current := s.mux
		s.mu.Unlock()
		if current != nil && current != firstMux {
			select {
			case <-firstMux.Done():
				retire()
				select {
				case <-current.Done():
					t.Fatal("loadvm retired the replacement")
				case <-s.bindingReady():
				default:
					t.Fatal("lost new binding")
				}
				return
			case <-time.After(2 * time.Second):
				t.Fatal("stale mux was not closed when replaced")
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("replacement vsock connection was not accepted while stale connection remained open")
}
