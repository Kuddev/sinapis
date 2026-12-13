package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// qmpStream keeps replies reliable while coalescing frame notifications. Unlike
// the short-lived monitor, its read budget applies to each message, not the
// lifetime of an open display.
type qmpStream struct {
	conn     net.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	write    sync.Mutex
	mu       sync.Mutex
	next     uint64
	pending  map[uint64]chan qmpReply
	err      error
	done     chan struct{}
	wake     chan struct{}
	displays map[uint32]displaySignal
}

type qmpReply struct {
	ID     *uint64         `json:"id"`
	Result json.RawMessage `json:"return"`
	Error  json.RawMessage `json:"error"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

type displaySignal struct {
	Mode          uint64
	Width, Height uint32
	Sequence      uint64
}

func openQMPStream(ctx context.Context, endpoint string) (*qmpStream, error) {
	network, address, err := monitorAddress(endpoint)
	if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	s := &qmpStream{conn: conn, ctx: streamCtx, cancel: cancel, pending: make(map[uint64]chan qmpReply), done: make(chan struct{}), wake: make(chan struct{}, 1), displays: make(map[uint32]displaySignal)}
	stop := context.AfterFunc(streamCtx, func() { conn.Close() })
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if !scanner.Scan() {
		stop()
		cancel()
		conn.Close()
		return nil, errors.Join(errors.New("QMP greeting missing"), scanner.Err())
	}
	var greeting struct {
		QMP json.RawMessage `json:"QMP"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &greeting); err != nil || len(greeting.QMP) == 0 || greeting.QMP[0] != '{' {
		stop()
		cancel()
		conn.Close()
		return nil, errors.New("invalid QMP greeting")
	}
	conn.SetReadDeadline(time.Time{})
	go func() { defer stop(); s.read(scanner) }()
	if _, err := s.call(ctx, "qmp_capabilities", nil); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *qmpStream) read(scanner *bufio.Scanner) {
	defer close(s.done)
	defer s.cancel()
	defer s.conn.Close()
	for scanner.Scan() {
		var r qmpReply
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			s.fail(err)
			return
		}
		if r.Event != "" {
			if err := s.event(r); err != nil {
				s.fail(err)
				return
			}
			continue
		}
		if r.ID == nil || (len(r.Result) == 0 && len(r.Error) == 0) {
			s.fail(errors.New("incomplete QMP response"))
			return
		}
		s.mu.Lock()
		ch := s.pending[*r.ID]
		delete(s.pending, *r.ID)
		s.mu.Unlock()
		// A cancelled call may have a late response. IDs are never reused.
		if ch != nil {
			ch <- r
		}
	}
	err := scanner.Err()
	if err == nil {
		err = net.ErrClosed
	}
	s.fail(err)
}

func (s *qmpStream) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *qmpStream) event(r qmpReply) error {
	if r.Event != "SINAPIS_FRAME" && r.Event != "SINAPIS_DISPLAY_MODE" {
		return nil
	}
	var d struct {
		Display       uint32 `json:"display"`
		Width, Height uint32
		Sequence      uint64 `json:"seq"`
	}
	if err := json.Unmarshal(r.Data, &d); err != nil {
		return err
	}
	if d.Display > 15 || d.Width > 8192 || d.Height > 8192 {
		return errors.New("invalid QMP display event")
	}
	s.mu.Lock()
	v := s.displays[d.Display]
	if r.Event == "SINAPIS_DISPLAY_MODE" {
		v.Mode++
		v.Width, v.Height, v.Sequence = d.Width, d.Height, 0
	} else {
		v.Sequence = d.Sequence
	}
	s.displays[d.Display] = v
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *qmpStream) signal(display uint32) displaySignal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.displays[display]
}

func (s *qmpStream) call(ctx context.Context, command string, args any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.err != nil {
		err := s.err
		s.mu.Unlock()
		return nil, err
	}
	if len(s.pending) >= 64 || s.next == ^uint64(0) {
		s.mu.Unlock()
		return nil, errors.New("QMP command limit reached")
	}
	s.next++
	id := s.next
	ch := make(chan qmpReply, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pending, id); s.mu.Unlock() }()
	message := struct {
		Execute   string `json:"execute"`
		Arguments any    `json:"arguments,omitempty"`
		ID        uint64 `json:"id"`
	}{command, args, id}
	s.write.Lock()
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	s.conn.SetWriteDeadline(deadline)
	err := json.NewEncoder(s.conn).Encode(message)
	s.write.Unlock()
	if err != nil {
		s.fail(err)
		s.cancel()
		return nil, err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case r := <-ch:
		if len(r.Error) > 0 && string(r.Error) != "null" {
			return nil, fmt.Errorf("QMP %s: %s", command, r.Error)
		}
		if len(r.Result) == 0 {
			return nil, errors.New("QMP result missing")
		}
		return r.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ctx.Done():
		s.mu.Lock()
		err = s.err
		s.mu.Unlock()
		if err == nil {
			err = s.ctx.Err()
		}
		return nil, err
	case <-timer.C:
		return nil, errors.New("QMP response timed out")
	}
}

func (s *qmpStream) close() {
	s.cancel()
	s.conn.Close()
	<-s.done
}
