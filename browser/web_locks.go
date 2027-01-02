package browser

import (
	"cmp"
	"maps"
	"slices"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// Web Locks (webapis.js has the API). The documents and workers of a storage
// key, in all tabs of the browser, have one lockManager. They make their
// requests on their own loops, where they also hear what becomes of them.

type lockManager struct {
	mu     sync.Mutex
	seq    int64
	byID   map[int64]*lockRequest
	queues map[string]*lockQueue // by the locks' name
}

// A lockQueue has the locks of a name that are held, and the requests that
// wait for one, both in order. It is there while it has any.
type lockQueue struct {
	seq           int64
	held, waiting []*lockRequest
}

type lockRequest struct {
	id     int64
	c      *Context
	client string // c's client id
	name   string
	mode   string   // exclusive or shared
	fn     callable // of c's realm: told how it went
}

// tell calls the request's function on its loop. how is granted, unavailable
// (ifAvailable) or stolen.
func (r *lockRequest) tell(how string) {
	r.c.post(func() {
		if !r.c.disposed {
			_, _ = r.c.Call(r.fn, js.Undefined, js.Str(how))
		}
	})
}

// locks returns the lock manager of c's storage key, nil for an opaque origin.
func (c *Context) locks() *lockManager {
	key := c.storageKey()
	if key == "" {
		return nil
	}
	b := c.page.b
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.locks[key]
	if m == nil {
		m = &lockManager{byID: map[int64]*lockRequest{}, queues: map[string]*lockQueue{}}
		if b.locks == nil {
			b.locks = map[string]*lockManager{}
		}
		b.locks[key] = m
	}
	return m
}

// free reports whether a lock of the mode can be held besides those that are.
func (q *lockQueue) free(mode string) bool {
	return len(q.held) == 0 || mode == "shared" && q.held[0].mode == "shared"
}

func (m *lockManager) request(r *lockRequest, steal, ifAvailable bool) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	r.id = m.seq
	q := m.queues[r.name]
	if q == nil {
		q = &lockQueue{seq: r.id}
		m.queues[r.name] = q
	}
	if ifAvailable && (len(q.waiting) > 0 || !q.free(r.mode)) {
		r.tell("unavailable")
		return r.id
	}
	m.byID[r.id] = r
	if steal {
		for _, h := range q.held {
			delete(m.byID, h.id)
			h.tell("stolen")
		}
		q.held, q.waiting = nil, slices.Insert(q.waiting, 0, r)
	} else {
		q.waiting = append(q.waiting, r)
	}
	m.grant(r.name, q)
	return r.id
}

// grant gives the next requests of a queue their locks.
func (m *lockManager) grant(name string, q *lockQueue) {
	for len(q.waiting) > 0 && q.free(q.waiting[0].mode) {
		r := q.waiting[0]
		q.waiting = removeLock(q.waiting, 0)
		q.held = append(q.held, r)
		r.tell("granted")
	}
	if len(q.held)+len(q.waiting) == 0 {
		delete(m.queues, name)
	}
}

// release ends the requests that f selects: those with a lock give it back,
// the others wait no more.
func (m *lockManager) release(f func(r *lockRequest) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, q := range m.queues {
		gone := func(r *lockRequest) bool {
			if !f(r) {
				return false
			}
			delete(m.byID, r.id)
			return true
		}
		n := len(q.held) + len(q.waiting)
		q.held, q.waiting = slices.DeleteFunc(q.held, gone), slices.DeleteFunc(q.waiting, gone)
		if len(q.held)+len(q.waiting) < n {
			m.grant(name, q)
		}
	}
}

// releaseID is release for one request. It may have ended before.
func (m *lockManager) releaseID(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.byID[id]
	if r == nil {
		return
	}
	delete(m.byID, id)
	q := m.queues[r.name]
	if i := slices.Index(q.held, r); i >= 0 {
		q.held = removeLock(q.held, i)
	} else if i := slices.Index(q.waiting, r); i >= 0 {
		q.waiting = removeLock(q.waiting, i)
	}
	m.grant(r.name, q)
}

// Granting and releasing in order should not shift the entire queue
// for every request. Keep the last slot for the next uncontended lock.
func removeLock(list []*lockRequest, i int) []*lockRequest {
	if i == 0 && len(list) > 1 {
		list[0] = nil
		return list[1:]
	}
	return slices.Delete(list, i, i+1)
}

// snapshot lists the held locks and the requests that wait, of all clients.
func (m *lockManager) snapshot() (held, waiting []*lockRequest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, q := range slices.SortedFunc(maps.Values(m.queues), func(a, b *lockQueue) int { return cmp.Compare(a.seq, b.seq) }) {
		held, waiting = append(held, q.held...), append(waiting, q.waiting...)
	}
	return held, waiting
}

func (c *Context) installLockNatives(n *js.Object) {
	vm := c.realm()
	var m *lockManager // once it has a request
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// N.lockRequest(name, mode, steal, ifAvailable, fn) -> id, undefined if
	// the origin has no locks. fn hears of it: see lockRequest.tell.
	def("lockRequest", func(call *js.Call) js.Value {
		if m == nil {
			if m = c.locks(); m == nil {
				return js.Undefined
			}
			c.onDispose = append(c.onDispose, func() {
				m.release(func(r *lockRequest) bool { return r.c == c })
			})
		}
		fn, _ := assertFunction(call.Arg(4))
		r := &lockRequest{c: c, client: c.swClientID(), name: call.String(0), mode: call.String(1), fn: fn}
		return js.Int(m.request(r, call.Bool(2), call.Bool(3)))
	})
	// N.lockRelease(id) gives a lock back, or takes back its request.
	def("lockRelease", func(call *js.Call) js.Value {
		if m != nil {
			m.releaseID(toInt(call.Arg(0)))
		}
		return js.Undefined
	})
	// N.lockQuery() -> [held, waiting], lists of [name, mode, client id].
	def("lockQuery", func(*js.Call) js.Value {
		all := c.locks()
		if all == nil {
			return js.Undefined
		}
		list := func(rs []*lockRequest) js.Value {
			out := make([]js.Value, len(rs))
			for i, r := range rs {
				out[i] = vm.NewArray(js.Str(r.name), js.Str(r.mode), js.Str(r.client)).Value()
			}
			return vm.NewArrayOf(out).Value()
		}
		held, waiting := all.snapshot()
		return vm.NewArray(list(held), list(waiting)).Value()
	})
}
