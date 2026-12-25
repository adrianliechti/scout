package browser

import (
	"errors"
	"io"
	"sync"
	"time"
)

// Responses that reach their page as they arrive: fetch() resolves with
// the head, and its body, like XMLHttpRequest's, grows with what comes in.
// A server that answers over time (a chat, a log, a large file) is read as
// it does so.
//
// Most responses are small and complete within a moment. Those are given
// to the page whole, in a single task, as handing over in parts costs more
// than it gains.

const (
	// streamDelay is how long a response may take to complete before the
	// page gets what there is.
	streamDelay = 2 * time.Millisecond
	// streamSettled is how long after its head a streamed response still
	// keeps the page from being idle: one open for longer may never end.
	streamSettled = 5 * time.Second
	// maxStreamSize bounds a streamed body.
	maxStreamSize = 1 << 30
	// maxReportedBody bounds what of a streamed body is kept together for
	// the listeners of page events.
	maxReportedBody = 10 << 20
)

var errBodyTooLarge = errors.New("response body too large")

// A responseStream is filled by the goroutine that performs the request
// (read) and emptied on the page's loop (take).
type responseStream struct {
	arrived func() // the head came, before the body is read
	ready   func() // called when there is something to take

	// For the goroutine: whether a body was streamed, its size, and the
	// body (nil when it is longer than maxReportedBody).
	started bool
	size    int
	whole   []byte

	mu      sync.Mutex
	res     *resourceResponse
	pending []byte
	taken   bool // the head was taken
	asked   bool // ready was called, take was not since
	done    bool
}

var streamBuffers = sync.Pool{New: func() any { return new([32 << 10]byte) }}

// read reads a response's body to its end.
func (s *responseStream) read(res *resourceResponse, body io.Reader) error {
	s.started = true
	s.arrived()
	s.mu.Lock()
	s.res = res
	// A cache hit already has a private, complete body. Transfer it to
	// the response without building another copy in 32 KiB chunks.
	if b, ok := body.(*bufferedBody); ok && b.Len() == len(b.data) && b.Len() <= maxStreamSize {
		s.pending = b.take()
		s.size = len(s.pending)
		s.complete()
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	timer := time.AfterFunc(streamDelay, s.notify)
	defer timer.Stop()
	buf := streamBuffers.Get().(*[32 << 10]byte)
	defer streamBuffers.Put(buf)
	for {
		n, err := body.Read(buf[:])
		s.mu.Lock()
		if s.size += n; s.size > maxStreamSize {
			s.mu.Unlock()
			return errBodyTooLarge
		}
		s.pending = append(s.pending, buf[:n]...)
		s.report(buf[:n])
		if err == io.EOF {
			s.complete()
			s.mu.Unlock()
			return nil
		}
		taken := s.taken
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if n > 0 && taken {
			s.notify()
		}
	}
}

// complete finishes a successful stream while holding s.mu.
func (s *responseStream) complete() {
	s.done = true
	if !s.taken && s.size <= maxReportedBody {
		s.whole = s.pending
	}
}

// report adds b to whole, once parts of the body went to the page. (s.mu)
func (s *responseStream) report(b []byte) {
	switch {
	case s.size > maxReportedBody:
		s.whole = nil
	case s.taken:
		s.whole = append(s.whole, b...)
	}
}

// notify has the page take what there is, unless it is about to.
func (s *responseStream) notify() {
	s.mu.Lock()
	ask := !s.asked && !s.done
	s.asked = s.asked || ask
	s.mu.Unlock()
	if ask {
		s.ready()
	}
}

// take returns what came since the last call: the head, if it was not
// taken yet, and the body's next part. When the response completed in the
// meantime it leaves both for the request's end.
func (s *responseStream) take() (*resourceResponse, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = false
	if s.done || s.res == nil {
		return nil, nil
	}
	var head *resourceResponse
	if !s.taken {
		s.taken, head = true, s.res
		if len(s.pending) <= maxReportedBody {
			s.whole = append([]byte(nil), s.pending...)
		}
	}
	b := s.pending
	s.pending = nil
	return head, b
}

// rest returns what was not taken when the request ended: the head (nil
// if it was, or never came) and the rest of the body.
func (s *responseStream) rest() (*resourceResponse, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	head, b := s.res, s.pending
	if s.taken {
		head = nil
	}
	s.pending, s.done = nil, true
	return head, b
}
