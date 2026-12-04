// Package scheduler owns host-memory admission and device execution priorities.
package scheduler

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

const HeadroomBytes uint64 = 2 << 30

type Priority string

const (
	Foreground Priority = "foreground"
	Background Priority = "background"
	Pool       Priority = "pool"
)

type entry struct {
	bytes    uint64
	priority Priority
}
type Admission struct {
	mu            sync.Mutex
	pending       map[string]entry
	pressureSince time.Time
	Available     func() (uint64, error)
}

func (a *Admission) Reserve(id string, bytes uint64, priority Priority, force bool) (func(), error) {
	if id == "" || bytes == 0 || bytes > 128<<30 || (priority != Foreground && priority != Background && priority != Pool) {
		return nil, errors.New("invalid VM admission")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.pending = map[string]entry{}
	}
	if _, exists := a.pending[id]; exists {
		return nil, errors.New("VM admission already reserved")
	}
	available := a.Available
	if available == nil {
		available = AvailableMemory
	}
	if !force {
		free, err := available()
		if err != nil {
			return nil, fmt.Errorf("cannot measure available memory: %w", err)
		}
		required := bytes + HeadroomBytes
		for _, pending := range a.pending {
			required += pending.bytes
		}
		if free < required {
			return nil, fmt.Errorf("insufficient available memory: need %d MiB including 2048 MiB headroom, have %d MiB", required>>20, free>>20)
		}
	}
	a.pending[id] = entry{bytes, priority}
	var once sync.Once
	return func() { once.Do(func() { a.mu.Lock(); delete(a.pending, id); a.mu.Unlock() }) }, nil
}

// BackgroundPauseRequired becomes true only after ten uninterrupted seconds at
// more than 90% memory pressure. Foreground policy remains under daemon control.
func (a *Admission) BackgroundPauseRequired(now time.Time, used, total uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if total == 0 || used > total || float64(used)/float64(total) <= .9 {
		a.pressureSince = time.Time{}
		return false
	}
	if a.pressureSince.IsZero() || now.Before(a.pressureSince) {
		a.pressureSince = now
		return false
	}
	return now.Sub(a.pressureSince) >= 10*time.Second
}
