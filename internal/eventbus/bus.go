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

const (
	Capacity            = 65_536
	MaxRingPayloadBytes = 8 << 20
	MaxJournalBytes     = 16 << 20
)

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
	payloadBytes int
	seq          uint64
	changed      chan struct{}
	closed       bool
	path         string
	file         *os.File
	fileSize     int64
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
	path := filepath.Join(root, "events.jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	b := &Bus{changed: make(chan struct{}), path: path, file: file, fileSize: info.Size(), owner: owner}
	truncatedTail := false
	var reader io.Reader = file
	if info.Size() > MaxJournalBytes {
		offset := info.Size() - MaxJournalBytes
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			file.Close()
			return nil, err
		}
		br := bufio.NewReaderSize(file, 64<<10)
		// Discard the partial line split by seeking into the middle of the file.
		if _, err := br.ReadBytes('\n'); err != nil && !errors.Is(err, io.EOF) {
			file.Close()
			return nil, err
		}
		reader = br
		truncatedTail = true
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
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
	if truncatedTail {
		// The last reservation line may precede the tail window. Advance the
		// reservation past any sequence that could have been issued before restart.
		minReserved := b.seq + Capacity
		if minReserved < b.seq {
			minReserved = ^uint64(0)
		}
		if b.reserved < minReserved {
			b.reserved = minReserved
		}
	}
	// Reservations prevent reuse of volatile sequence numbers after a crash.
	// Holes remain explicit and cause non-durable subscriptions to reload.
	b.seq = max(b.seq, b.reserved)
	if truncatedTail {
		if err := b.compactLocked(); err != nil {
			return nil, err
		}
	}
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

func isDurableType(kind string) bool {
	return strings.HasPrefix(kind, "task.") || kind == "audit"
}

func (b *Bus) evictOldest() {
	if b.count == 0 {
		return
	}
	if old := b.ring[b.first]; old != nil {
		b.payloadBytes -= len(old.Payload)
	}
	b.ring[b.first] = nil
	b.first = (b.first + 1) % Capacity
	b.count--
}

func (b *Bus) append(e Event) {
	if b.count == Capacity {
		b.evictOldest()
	}
	b.ring[(b.first+b.count)%Capacity] = &e
	b.payloadBytes += len(e.Payload)
	b.count++
	for b.count > 1 && b.payloadBytes > MaxRingPayloadBytes {
		b.evictOldest()
	}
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
	if b.file != nil && isDurableType(e.Type) {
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
	if b.file != nil && b.fileSize > MaxJournalBytes*2 {
		if err := b.compactLocked(); err != nil {
			return Event{}, err
		}
	}
	close(b.changed)
	b.changed = make(chan struct{})
	return clone(e), nil
}

func (b *Bus) failPersistenceLocked(err error) error {
	// A failed append or compaction may leave persistence uncertain. Never
	// publish later events using a sequence whose durability is unknown.
	if !b.closed {
		b.closed = true
		close(b.changed)
	}
	if b.file != nil {
		b.file.Close()
		b.file = nil
	}
	if b.owner != nil {
		b.owner.Close()
		b.owner = nil
	}
	return err
}

func (b *Bus) write(line []byte) error {
	line = append(line, '\n')
	n, err := b.file.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err == nil {
		b.fileSize += int64(n)
		err = b.file.Sync()
	}
	if err != nil {
		return b.failPersistenceLocked(err)
	}
	return nil
}

func (b *Bus) compactLocked() error {
	if b.path == "" {
		return nil
	}
	tmpPath := b.path + ".compact.tmp"
	tmp, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return b.failPersistenceLocked(err)
	}
	var written int64
	writeLine := func(v Event) error {
		line, err := json.Marshal(v)
		if err != nil {
			return err
		}
		line = append(line, '\n')
		n, err := tmp.Write(line)
		if err == nil && n != len(line) {
			err = io.ErrShortWrite
		}
		written += int64(n)
		return err
	}
	reserve := max(b.reserved, b.seq)
	if reserve > 0 {
		if err := writeLine(Event{Seq: reserve, Type: "sequence.reserve"}); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			return b.failPersistenceLocked(err)
		}
	}
	for i := 0; i < b.count; i++ {
		e := b.ring[(b.first+i)%Capacity]
		if e == nil || !isDurableType(e.Type) {
			continue
		}
		if err := writeLine(*e); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			return b.failPersistenceLocked(err)
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return b.failPersistenceLocked(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return b.failPersistenceLocked(err)
	}
	if b.file != nil {
		if err := b.file.Close(); err != nil {
			os.Remove(tmpPath)
			b.file = nil
			return b.failPersistenceLocked(err)
		}
		b.file = nil
	}
	if err := os.Rename(tmpPath, b.path); err != nil {
		os.Remove(tmpPath)
		return b.failPersistenceLocked(err)
	}
	reopened, err := os.OpenFile(b.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return b.failPersistenceLocked(err)
	}
	b.file = reopened
	b.fileSize = written
	b.reserved = reserve
	return nil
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
