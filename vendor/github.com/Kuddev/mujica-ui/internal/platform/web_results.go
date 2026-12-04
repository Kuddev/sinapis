package platform

import "errors"

var ErrWebViewClosed = errors.New("web view is closed")

// WebResults owns native asynchronous replies on the UI thread. Closing a page
// settles every outstanding call; late native callbacks become no-ops.
type WebResults struct {
	next    uint64
	closed  bool
	pending map[uint64]func(string, error)
}

func (r *WebResults) Add(done func(string, error)) (uint64, bool) {
	if r.closed {
		done("", ErrWebViewClosed)
		return 0, false
	}
	if len(r.pending) >= 256 {
		done("", errors.New("too many pending web calls"))
		return 0, false
	}
	if r.pending == nil {
		r.pending = make(map[uint64]func(string, error))
	}
	r.next++
	r.pending[r.next] = done
	return r.next, true
}

func (r *WebResults) Finish(id uint64, value string, err error) {
	if done := r.pending[id]; done != nil {
		delete(r.pending, id)
		done(value, err)
	}
}

func (r *WebResults) Close() {
	r.closed = true
	for id := range r.pending {
		r.Finish(id, "", ErrWebViewClosed)
	}
}
