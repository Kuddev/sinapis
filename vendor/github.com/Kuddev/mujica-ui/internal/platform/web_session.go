package platform

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
)

// WebSession owns one nonpersistent engine store. All methods use the UI thread.
// The owner outlives its pages, including windows which temporarily contain no page.
type WebSession struct {
	ID      string
	key     string
	value   any
	release func()
	closed  bool
}

func NewWebSession() *WebSession {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	return &WebSession{ID: "mujica-private-" + hex.EncodeToString(id[:])}
}

// Bind refuses mixed networking policies instead of silently sharing the wrong store.
func (s *WebSession) Bind(key string, create func() (any, func(), error)) (any, error) {
	if s.closed {
		return nil, errors.New("private web session is closed")
	}
	if s.value != nil {
		if s.key != key {
			return nil, errors.New("private web session has a different engine or network policy")
		}
		return s.value, nil
	}
	v, release, err := create()
	if err != nil {
		return nil, err
	}
	s.key, s.value, s.release = key, v, release
	return v, nil
}

// Close prevents reuse. Close all session pages before releasing the owner.
func (s *WebSession) Close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.release != nil {
		s.release()
	}
	s.value, s.release = nil, nil
}
