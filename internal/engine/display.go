package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/vm"
)

type NativeDisplayUpdate struct {
	Frame                *framebus.Frame
	Path                 string
	Generation, Revision uint64
	Err                  error
}

// NativeDisplay owns one native producer binding. The daemon serializes access
// to a display; pixels remain mapped while a delivered Frame has a lease.
type NativeDisplay struct {
	qmp                                  *qmpStream
	ctx                                  context.Context
	cancel                               context.CancelFunc
	done                                 chan struct{}
	updates                              chan NativeDisplayUpdate
	refresh                              chan struct{}
	display, fps, scale                  uint32
	directory                            string
	endpoint                             string
	lock                                 *filelock.Lock
	buffer                               *framebus.Buffer
	previous                             <-chan struct{}
	path                                 string
	mode, generation, sequence, revision uint64
	inputMu                              sync.Mutex
	touch                                nativeTouch
	desktop                              bool
	tablet                               tabletState
	closing                              bool
	cleanupErr                           error
}

func OpenNativeDisplay(ctx context.Context, endpoint, directory string, display, fps, scale uint32) (*NativeDisplay, error) {
	return OpenGuestDisplay(ctx, vm.IOSARM64, endpoint, directory, display, fps, scale)
}

func OpenGuestDisplay(ctx context.Context, profile vm.GuestProfileID, endpoint, directory string, display, fps, scale uint32) (*NativeDisplay, error) {
	if profile != vm.IOSARM64 && (profile != vm.MacOSARM64 || display != 0) {
		return nil, errors.New("unsupported guest display")
	}
	if fps == 0 {
		fps = DefaultDisplayHz
	}
	if display > 15 || fps > 240 || (scale != 1 && scale != 2 && scale != 4) {
		return nil, errors.New("invalid native display request")
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("display directory must be absolute")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	owner, err := filelock.Acquire(filepath.Join(directory, fmt.Sprintf("display-%d.lock", display)))
	if err != nil {
		return nil, fmt.Errorf("display already has an active session: %w", err)
	}
	// Keep control alive for release/unbind when the subscription is cancelled.
	qmpCtx, qmpCancel := context.WithCancel(context.WithoutCancel(ctx))
	stopOpen := context.AfterFunc(ctx, qmpCancel)
	qmp, err := openQMPStream(qmpCtx, endpoint)
	stopOpen()
	if err != nil {
		qmpCancel()
		owner.Close()
		return nil, err
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	s := &NativeDisplay{refresh: make(chan struct{}, 1), desktop: profile == vm.MacOSARM64, qmp: qmp, ctx: sessionCtx, cancel: cancel, done: make(chan struct{}), updates: make(chan NativeDisplayUpdate, 1), display: display, fps: fps, scale: scale, directory: directory, endpoint: endpoint, lock: owner}
	if err = s.bind(ctx); err != nil {
		s.retire()
		qmp.close()
		qmpCancel()
		cancel()
		owner.Close()
		return nil, err
	}
	go func() { defer qmpCancel(); s.run() }()
	return s, nil
}

func (s *NativeDisplay) Updates() <-chan NativeDisplayUpdate { return s.updates }
func (s *NativeDisplay) Close() error                        { s.cancel(); <-s.done; return s.cleanupErr }

// RefreshAfterRestore rebinds even a static, same-size scanout. A lease on
// the last pre-restore frame may outlive the control operation.
func (s *NativeDisplay) RefreshAfterRestore() {
	select {
	case s.refresh <- struct{}{}:
	default:
	}
}

func (s *NativeDisplay) bind(ctx context.Context) error {
	// A mode event has detached the old producer. Keep at most one old
	// mapping pinned alongside the new one, even during a resize storm.
	if s.buffer != nil {
		s.dropPending()
		done := s.retire()
		if s.previous != nil {
			select {
			case <-s.previous:
			case <-done:
				done = s.previous
			case <-ctx.Done():
				return ctx.Err()
			case <-s.qmp.done:
				return errors.New("display disconnected during resize")
			}
		}
		s.previous = done
	}
	for {
		mode := s.qmp.signal(s.display).Mode
		data, err := s.qmp.call(ctx, "x-sinapis-display-info", map[string]any{"display": s.display})
		if err != nil {
			return err
		}
		var info struct{ Width, Height uint32 }
		if err = json.Unmarshal(data, &info); err != nil {
			return err
		}
		if s.qmp.signal(s.display).Mode != mode {
			continue
		}
		if info.Width == 0 || info.Height == 0 {
			if _, err = s.qmp.call(ctx, "x-sinapis-display-unbind", map[string]any{"display": s.display}); err != nil {
				return err
			}
			s.retire()
			s.mode = mode
			return nil
		}
		width, height, err := framebus.OutputSize(info.Width, info.Height, s.scale)
		if err != nil {
			return err
		}
		dir, err := os.MkdirTemp(s.directory, "frames-")
		if err != nil {
			return err
		}
		path := filepath.Join(dir, "pixels")
		b, err := framebus.Create(path, width, height)
		if err != nil {
			os.Remove(dir)
			return err
		}
		b.SetSubscribers(1)
		_, err = s.qmp.call(ctx, "x-sinapis-display-bind", map[string]any{"display": s.display, "path": path, "fps": s.fps, "scale": s.scale})
		if changed := s.qmp.signal(s.display).Mode != mode; changed || err != nil {
			<-retireDisplayBuffer(b, path)
			if changed {
				continue
			}
			return err
		}
		s.buffer, s.path, s.mode = b, path, mode
		s.generation++
		s.sequence = 0
		return nil
	}
}

func retireDisplayBuffer(b *framebus.Buffer, path string) <-chan struct{} {
	b.SetSubscribers(0)
	done := b.Retire()
	go func() {
		<-done
		if b.RetireError() == nil {
			// A Windows client can still be unmapping a cached view.
			for delay := time.Millisecond; delay <= time.Second; delay *= 2 {
				err := os.Remove(path)
				if err == nil || errors.Is(err, os.ErrNotExist) {
					os.Remove(filepath.Dir(path))
					break
				}
				time.Sleep(delay)
			}
		}
	}()
	return done
}
func (s *NativeDisplay) retire() <-chan struct{} {
	if s.buffer != nil {
		done := retireDisplayBuffer(s.buffer, s.path)
		s.buffer = nil
		s.path = ""
		return done
	}
	return nil
}

func (s *NativeDisplay) dropPending() bool {
	select {
	case old := <-s.updates:
		if old.Frame != nil {
			old.Frame.Release()
			return true
		}
	default:
	}
	return false
}

func (s *NativeDisplay) publish(update NativeDisplayUpdate) {
	if s.dropPending() && update.Frame != nil {
		update.Frame.Dirty = nil
	}
	s.updates <- update
}

func (s *NativeDisplay) latest() error {
	if s.buffer == nil {
		return nil
	}
	f, err := s.buffer.Acquire(s.sequence)
	if errors.Is(err, framebus.ErrNoFrame) {
		return nil
	}
	if err != nil {
		return err
	}
	s.sequence = f.Sequence
	s.revision++
	s.publish(NativeDisplayUpdate{Frame: f, Path: s.path, Generation: s.generation, Revision: s.revision})
	return nil
}

func (s *NativeDisplay) run() {
	defer close(s.done)
	defer close(s.updates)
	defer s.lock.Close()
	defer s.qmp.close()
	defer s.retire()
	defer s.cleanup()
	for {
		if err := s.latest(); err != nil {
			s.publish(NativeDisplayUpdate{Err: err})
			return
		}
		select {
		case <-s.ctx.Done():
			s.dropPending()
			return
		case <-s.qmp.done:
			s.qmp.mu.Lock()
			err := s.qmp.err
			s.qmp.mu.Unlock()
			if err == nil {
				err = errors.New("native display disconnected")
			}
			s.publish(NativeDisplayUpdate{Err: err})
			return
		case <-s.refresh:
			// A memory restore can change pixels without changing dimensions.
			// Explicitly detach the producer before retiring the old file.
			_, err := s.qmp.call(s.ctx, "x-sinapis-display-unbind", map[string]any{"display": s.display})
			if err == nil {
				err = s.bind(s.ctx)
			}
			if err != nil {
				s.publish(NativeDisplayUpdate{Err: err})
				return
			}
		case <-s.qmp.wake:
			if s.qmp.signal(s.display).Mode != s.mode {
				if err := s.bind(s.ctx); err != nil {
					s.publish(NativeDisplayUpdate{Err: err})
					return
				}
			}
		}
	}
}

func (s *NativeDisplay) cleanup() {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.closing = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	edgeActive := !s.desktop && s.touch.active && s.touch.edge != 0
	releaseErr := s.releaseTouch(ctx)
	_, unbindErr := s.qmp.call(ctx, "x-sinapis-display-unbind", map[string]any{"display": s.display})
	if releaseErr == nil && unbindErr == nil {
		return
	}
	// If only an edge release failed while QMP unbind succeeded, do not
	// reconnect QMP or retry/replay the contact onto USB.
	if unbindErr == nil && edgeActive {
		s.cleanupErr = releaseErr
		return
	}
	// Reconnect once when a broken control stream could have left a USB press
	// or producer binding active. Closing the UI never stops the VM itself.
	s.qmp.close()
	retryCtx, retryCancel := context.WithTimeout(context.Background(), time.Second)
	defer retryCancel()
	qmp, err := openQMPStream(retryCtx, s.endpoint)
	if err != nil {
		s.cleanupErr = errors.Join(releaseErr, unbindErr, err)
		return
	}
	defer qmp.close()
	s.qmp = qmp
	retryReleaseErr := s.releaseTouch(retryCtx)
	_, retryUnbindErr := qmp.call(retryCtx, "x-sinapis-display-unbind", map[string]any{"display": s.display})
	if retryReleaseErr == nil && retryUnbindErr == nil {
		// Edge failure is never retried, so preserve it if it occurred;
		// a recovered USB release + unbind clears the transient error.
		if edgeActive {
			s.cleanupErr = releaseErr
		}
		return
	}
	s.cleanupErr = errors.Join(releaseErr, retryReleaseErr, retryUnbindErr)
}
