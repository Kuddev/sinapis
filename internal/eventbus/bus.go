// Package eventbus is the daemon's single ordered event stream.
package eventbus

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

const Capacity = 65_536

var ErrCursorExpired = errors.New("event cursor expired; reload a snapshot")
var ErrClosed = errors.New("event bus closed")

type Event struct {
	Seq     uint64    `json:"seq"`
	Time    time.Time `json:"time"`
	VMID    string    `json:"vm_id,omitempty"`
	TaskID  string    `json:"task_id,omitempty"`
	Type    string    `json:"type"`
	Payload []byte    `json:"payload,omitempty"`
}

type Filter struct{ Types, VMIDs, TaskIDs []string }

func contains(list []string, value string) bool {
	if len(list) == 0 {
		return true
	}
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}
func (f Filter) match(e Event) bool {
	return contains(f.Types, e.Type) && contains(f.VMIDs, e.VMID) && contains(f.TaskIDs, e.TaskID)
}
func clone(e Event) Event { e.Payload = append([]byte(nil), e.Payload...); return e }

type Bus struct {
	mu           sync.Mutex
	ring         [Capacity]*Event
	first, count int
	seq          uint64
	changed      chan struct{}
	closed       bool
	file         *os.File
	owner        *filelock.Lock
	reserved     uint64
}

// Open replays durable task/audit events. Other event kinds expire across a
// daemon restart; clients receive an explicit cursor error and reload state.
func Open(root string) (*Bus, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("event directory must be absolute")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	owner, err := filelock.Acquire(filepath.Join(root, ".lock"))
	if err != nil {
		return nil, err
	}
	opened := false
	defer func() {
		if !opened {
			owner.Close()
		}
	}()
	file, err := os.OpenFile(filepath.Join(root, "events.jsonl"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	b := &Bus{changed: make(chan struct{}), file: file, owner: owner}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	for scanner.Scan() {
		var e Event
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			file.Close()
			return nil, fmt.Errorf("invalid durable event: %w", err)
		}
		if e.Type == "sequence.reserve" {
			if e.Seq <= b.reserved {
				file.Close()
				return nil, errors.New("invalid sequence reservation")
			}
			b.reserved = e.Seq
			continue
		}
		if !validType(e.Type) || e.Seq <= b.seq || (b.reserved != 0 && e.Seq > b.reserved) {
			file.Close()
			return nil, errors.New("durable event sequence is not increasing")
		}
		b.seq = e.Seq
		b.append(e)
	}
	if err := scanner.Err(); err != nil {
		file.Close()
		return nil, err
	}
	// Reservations prevent reuse of volatile sequence numbers after a crash.
	// Holes remain explicit and cause non-durable subscriptions to reload.
	b.seq = max(b.seq, b.reserved)
	opened = true
	return b, nil
}

func New() *Bus { return &Bus{changed: make(chan struct{})} }

func validType(value string) bool {
	switch value {
	case "vm.state", "task.progress", "task.step", "task.log", "engine.state", "metrics.sample", "device.ui.changed", "device.notification", "guest.log", "audit":
		return true
	}
	return false
}

func (b *Bus) append(e Event) {
	if b.count == Capacity {
		b.ring[b.first] = &e
		b.first = (b.first + 1) % Capacity
		return
	}
	b.ring[(b.first+b.count)%Capacity] = &e
	b.count++
}

func (b *Bus) Publish(e Event) (Event, error) {
	if !validType(e.Type) || len(e.Payload) > 1<<20 {
		return Event{}, errors.New("invalid event type or payload size")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return Event{}, ErrClosed
	}
	if b.seq == ^uint64(0) {
		return Event{}, errors.New("event sequence exhausted")
	}
	if b.file != nil && b.seq >= b.reserved {
		limit := b.seq + Capacity
		if limit < b.seq {
			limit = ^uint64(0)
		}
		line, _ := json.Marshal(Event{Seq: limit, Type: "sequence.reserve"})
		if err := b.write(line); err != nil {
			return Event{}, err
		}
		b.reserved = limit
	}
	e = clone(e)
	e.Seq = b.seq + 1
	e.Time = time.Now().UTC()
	if b.file != nil && (strings.HasPrefix(e.Type, "task.") || e.Type == "audit") {
		line, err := json.Marshal(e)
		if err != nil {
			return Event{}, err
		}
		if err = b.write(line); err != nil {
			return Event{}, err
		}
	}
	b.seq = e.Seq
	b.append(e)
	close(b.changed)
	b.changed = make(chan struct{})
	return clone(e), nil
}

func (b *Bus) write(line []byte) error {
	line = append(line, '\n')
	n, err := b.file.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = b.file.Sync()
	}
	if err != nil {
		// A failed append may be partially durable. Never publish later events
		// using a sequence whose persistence is uncertain.
		b.closed = true
		close(b.changed)
		b.file.Close()
		b.owner.Close()
	}
	return err
}

func (b *Bus) Last() uint64 { b.mu.Lock(); defer b.mu.Unlock(); return b.seq }

// Subscribe delivers strictly after since. A slow reader gets an explicit gap
// error instead of silently dropping events or blocking publishers.
func (b *Bus) Subscribe(ctx context.Context, since uint64, filter Filter, send func(Event) error) error {
	allowGaps := since == 0 || durableFilter(filter)
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return ErrClosed
		}
		if since > b.seq || (since != 0 && b.count > 0 && since+1 < b.ring[b.first].Seq) {
			b.mu.Unlock()
			return ErrCursorExpired
		}
		var batch []Event
		for i := 0; i < b.count; i++ {
			e := b.ring[(b.first+i)%Capacity]
			if e.Seq <= since {
				continue
			}
			if !allowGaps && e.Seq != since+1 {
				b.mu.Unlock()
				return ErrCursorExpired
			}
			since = e.Seq
			if filter.match(*e) {
				batch = append(batch, clone(*e))
			}
			if len(batch) >= 128 {
				break
			}
		}
		if len(batch) == 0 && since < b.seq {
			if !allowGaps {
				b.mu.Unlock()
				return ErrCursorExpired
			}
			since = b.seq
		}
		changed := b.changed
		b.mu.Unlock()
		for _, e := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := send(e); err != nil {
				return err
			}
		}
		if len(batch) > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func durableFilter(f Filter) bool {
	if len(f.Types) == 0 {
		return false
	}
	for _, kind := range f.Types {
		if kind != "audit" && !strings.HasPrefix(kind, "task.") {
			return false
		}
	}
	return true
}

func (b *Bus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	close(b.changed)
	if b.file != nil {
		return errors.Join(b.file.Close(), b.owner.Close())
	}
	return nil
}

var _ io.Closer = (*Bus)(nil)
