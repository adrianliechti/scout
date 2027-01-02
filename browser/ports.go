package browser

import (
	"slices"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Message ports and broadcast channels between realms (worker.js, and
// polyfill.js for those within one).

// A portBridge links two MessagePorts entangled across realms, each on the
// loop of its realm. ends[i] is the receiving side in one of them. The
// group's lock guards it.
type portBridge struct {
	ends [2]portEnd
	left time.Time // since when one side is gone and the other on its way
}

type portEnd struct {
	ctx     *Context // nil while the port is on its way to a realm
	fn      js.Value
	pending []any
	gone    bool // its realm was discarded
}

// portTransit is how long the messages for a port that is on its way wait for
// it to arrive once the other port is gone. It may have been lost.
const portTransit = time.Minute

func (g *workerGroup) newBridge() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ports == nil {
		g.ports = map[int64]*portBridge{}
	}
	g.portSeq++
	g.ports[g.portSeq] = &portBridge{}
	return g.portSeq
}

// attach has fn, a function of c, receive what is sent to a side of a bridge.
func (g *workerGroup) attach(id int64, side int, c *Context, fn js.Value) {
	g.mu.Lock()
	b := g.ports[id]
	if b == nil || c.page.Closed() { // (nothing would drop it)
		g.mu.Unlock()
		return
	}
	e := &b.ends[side]
	e.ctx, e.fn = c, fn
	n := len(e.pending)
	if b.ends[1-side].gone {
		delete(g.ports, id)
	}
	g.mu.Unlock()
	for range n {
		c.post(func() { g.deliver(b, side, c) })
	}
}

// detach takes a side from c: its port moves to another realm, and what
// comes meanwhile waits there.
func (g *workerGroup) detach(id int64, side int, c *Context) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if b := g.ports[id]; b != nil && b.ends[side].ctx == c {
		b.ends[side].ctx, b.ends[side].fn = nil, js.Undefined
	}
}

// receives reports whether a side of a bridge has a realm, or will.
func (g *workerGroup) receives(id int64, side int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.ports[id]
	return b != nil && !b.ends[side].gone
}

// send queues a message for a side of a bridge: see importNeutral.
func (g *workerGroup) send(id int64, side int, data any) {
	g.mu.Lock()
	b := g.ports[id]
	if b == nil || b.ends[side].gone {
		g.mu.Unlock()
		return
	}
	e := &b.ends[side]
	e.pending = append(e.pending, data)
	c := e.ctx
	g.mu.Unlock()
	if c != nil {
		c.post(func() { g.deliver(b, side, c) })
	}
}

// deliver gives c, which had a side of the bridge when this was queued, the
// oldest message waiting there.
func (g *workerGroup) deliver(b *portBridge, side int, c *Context) {
	g.mu.Lock()
	e := &b.ends[side]
	if e.ctx != c || len(e.pending) == 0 {
		g.mu.Unlock()
		return
	}
	data, receive := e.pending[0], e.fn
	e.pending[0] = nil
	e.pending = e.pending[1:]
	g.mu.Unlock()
	if c.disposed {
		return
	}
	if fn, ok := assertFunction(receive); ok {
		_, _ = c.Call(fn, js.Undefined, importNeutral(c, data))
	}
}

// dropPorts disconnects the ports of the realms that gone selects, which are
// discarded.
func (g *workerGroup) dropPorts(gone func(c *Context) bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	for id, b := range g.ports {
		if !b.left.IsZero() && now.Sub(b.left) > portTransit {
			delete(g.ports, id)
			continue
		}
		for side := range b.ends {
			if c := b.ends[side].ctx; c == nil || !gone(c) {
				continue
			}
			b.ends[side] = portEnd{fn: js.Undefined, gone: true}
			// Queued deliveries already hold b. A port still in
			// transit needs its ID until it can drain its queue.
			peer := &b.ends[1-side]
			if peer.ctx != nil || len(peer.pending) == 0 {
				delete(g.ports, id)
			} else {
				b.left = now
			}
		}
	}
}

func (c *Context) installPortNatives(n *js.Object) {
	vm, g := c.realm(), c.page.group()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	side := func(v js.Value) int { return int(toInt(v)) & 1 }
	def("portBridgeNew", func(*js.Call) js.Value { return js.Int(g.newBridge()) })
	// N.portBridgeAttach(id, side, receive)
	def("portBridgeAttach", func(call *js.Call) js.Value {
		g.attach(toInt(call.Arg(0)), side(call.Arg(1)), c, call.Arg(2))
		return js.Undefined
	})
	def("portBridgeDetach", func(call *js.Call) js.Value {
		g.detach(toInt(call.Arg(0)), side(call.Arg(1)), c)
		return js.Undefined
	})
	// N.portBridgeSend(id, side, record) sends from a side to the other.
	def("portBridgeSend", func(call *js.Call) js.Value {
		g.send(toInt(call.Arg(0)), 1-side(call.Arg(1)), c.exportNeutral(call.Arg(2)))
		return js.Undefined
	})
	// N.portBridgePlain(id, side, value) sends plain data and returns true,
	// or false if portBridgeSend has to.
	def("portBridgePlain", func(call *js.Call) js.Value {
		id, to := toInt(call.Arg(0)), 1-side(call.Arg(1))
		if !g.receives(id, to) {
			return js.False
		}
		m, ok := c.packMessage(call.Arg(2), js.Undefined)
		if ok {
			g.send(id, to, m)
		}
		return js.Bool(ok)
	})
}

// broadcast sends a message of a BroadcastChannel to the documents and
// workers of the storage key on other loops, in all tabs, and to its service
// workers that run. (N.bcPost has those of c's.)
func (c *Context) broadcast(name, origin string, value js.Value) {
	b := c.page.b
	to := b.Pages()
	for _, ws := range b.workers.running() {
		to = append(to, ws.page)
	}
	service := c.worker != nil && c.worker.service != nil // (one serves all browser contexts)
	to = slices.DeleteFunc(to, func(p *Page) bool { return !service && p.BrowserContextID != c.page.BrowserContextID })
	b.sw.mu.Lock()
	to = append(to, b.sw.hosts...)
	b.sw.mu.Unlock()
	to = slices.DeleteFunc(to, func(p *Page) bool { return p == c.page })
	if len(to) == 0 {
		return
	}
	var data any
	if m, ok := c.packMessage(value, js.Undefined); ok {
		data = m
	} else if encode, ok := assertFunction(jsGet(c.native(), "storableEncode")); ok {
		v, err := encode(js.Undefined, value)
		if err != nil {
			throwErr(err)
		}
		data = c.exportNeutral(v)
	}
	key, storage := c.originKey(), c.storageKey()
	for _, p := range to {
		p.post(func() {
			for _, d := range append([]*Context{p.ctx}, p.frameContexts()...) {
				if d == nil || d.disposed || d.realmIfMade == nil || d.nativeIfMade == nil || d.originKey() != key || d.storageKey() != storage {
					continue
				}
				if receive, ok := assertFunction(jsGet(d.native(), "bcReceive")); ok {
					m := data
					switch q := m.(type) {
					case *js.Packed:
						m = q.Copy()
					case *sharedMessage:
						m = &sharedMessage{from: q.from, m: q.m.Copy()}
					}
					_, _ = d.Call(receive, js.Undefined, js.Str(name), importNeutral(d, m), js.Str(origin))
				}
			}
		})
	}
}

// pack takes plain data apart for another realm. transfer is a JavaScript
// array. ok is false for what worker.js has to make records of.
func (c *Context) pack(v, transfer js.Value, shared bool) (m *js.Packed, ok bool) {
	var list []js.Value
	if o, is := asObj(transfer); is {
		els, err := o.Elements()
		if err != nil {
			return nil, false
		}
		list = slices.Clone(els)
	}
	return c.realm().Pack(v, list, shared)
}
