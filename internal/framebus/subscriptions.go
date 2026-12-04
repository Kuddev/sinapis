package framebus

import (
	"errors"
	"sync"
)

const DefaultFPS = 120

type Subscription struct {
	FPS   int
	Scale int
}
type Demand struct {
	Scale       int
	FPS         int
	Subscribers int
}
type Subscriptions struct {
	mu      sync.Mutex
	next    uint64
	entries map[uint64]Subscription
	changed func([]Demand)
}

func NewSubscriptions(changed func([]Demand)) *Subscriptions {
	return &Subscriptions{entries: make(map[uint64]Subscription), changed: changed}
}
func (s *Subscriptions) Add(request Subscription) (uint64, error) {
	if request.FPS == 0 {
		request.FPS = DefaultFPS
	}
	if request.FPS < 1 || request.FPS > 240 || (request.Scale != 1 && request.Scale != 2 && request.Scale != 4) {
		return 0, errors.New("frame subscription requires 1..240 FPS and scale 1, 2 or 4")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= 128 || s.next == ^uint64(0) {
		return 0, errors.New("frame subscription limit reached")
	}
	s.next++
	s.entries[s.next] = request
	s.publish()
	return s.next, nil
}
func (s *Subscriptions) Remove(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[id]; !ok {
		return
	}
	delete(s.entries, id)
	s.publish()
}

// Changed runs serialized under the registry lock and must not re-enter it.
func (s *Subscriptions) publish() {
	if s.changed == nil {
		return
	}
	var result []Demand
	for _, scale := range []int{1, 2, 4} {
		d := Demand{Scale: scale}
		for _, request := range s.entries {
			if request.Scale == scale {
				d.Subscribers++
				d.FPS = max(d.FPS, request.FPS)
			}
		}
		if d.Subscribers > 0 {
			result = append(result, d)
		}
	}
	s.changed(result)
}
