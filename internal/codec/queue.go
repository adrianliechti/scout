package codec

import "sync"

// Queue runs a codec's calls in order off the page's event loop. Its zero
// value is ready to use. An idle queue has no goroutine.
type Queue struct {
	mu      sync.Mutex
	calls   []func()
	running bool
	closed  bool
}

// Do queues a call unless the codec has closed.
func (q *Queue) Do(call func()) { q.push(call, false) }

// Close drops queued calls and runs last, if any, after the current call.
func (q *Queue) Close(last func()) { q.push(last, true) }

func (q *Queue) push(call func(), last bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	if last {
		q.closed, q.calls = true, nil
	}
	if call == nil {
		return
	}
	q.calls = append(q.calls, call)
	if !q.running {
		q.running = true
		go q.run()
	}
}

func (q *Queue) run() {
	q.mu.Lock()
	for len(q.calls) > 0 {
		call := q.calls[0]
		q.calls[0] = nil // release the sample or frame captured by the call
		if len(q.calls) == 1 {
			q.calls = q.calls[:0]
		} else {
			q.calls = q.calls[1:]
		}
		q.mu.Unlock()
		call()
		q.mu.Lock()
	}
	q.running = false
	q.mu.Unlock()
}
