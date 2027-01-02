package browser

import (
	"strconv"

	"github.com/adrianliechti/scout/js"
)

// Shared memory: SharedArrayBuffers and the shared memories of WebAssembly.
// The documents of an origin in a tab and the dedicated workers they start are
// an agent cluster (HTML §8.1.2.2). A message takes shared memory to another
// realm of the cluster if they are cross-origin isolated. Outside it can't be
// deserialized: the other realm gets a messageerror event.

type agentCluster struct {
	page   *Page
	group  int // of browsing contexts
	origin string
	worker *workerState // a shared or a service worker has one of its own
}

func (c *Context) cluster() agentCluster {
	if ws := c.worker; ws != nil {
		if ws.shared || ws.service != nil {
			return agentCluster{worker: ws}
		}
		return ws.owner.cluster
	}
	a := agentCluster{page: c.page, origin: c.originKey()}
	if f := c.bctx(); f != nil {
		a.group = f.top().group
	}
	return a
}

// sharesWith reports whether a message from c takes shared memory to d.
func (c *Context) sharesWith(d *Context) bool {
	return c == d && c.isolated || c.isolated && d.isolated && c.cluster() == d.cluster()
}

// isolates reports whether the document res in f is in a cross-origin
// isolated browsing context group: its response asks for that, and for a
// frame also the document around it. What comes from no server is as its
// creator.
func (f *frame) isolates(res *fetchedDocument, creator *Context) bool {
	if f.parent != nil && (f.parent.ctx == nil || !f.parent.ctx.isolatedGroup) {
		return false
	}
	if inheritsPolicy(res.url) {
		return creator != nil && creator.isolatedGroup
	}
	return res.coep && (f.parent != nil || res.coop && potentiallyTrustworthy(res.url))
}

// A sharing follows a message between realms of one loop, where nothing
// takes it apart: from is the realm whose memory it has, if any.
type sharing struct{ from *Context }

// beginShare starts to follow a message that is cloned until done.
func (p *Page) beginShare() (s *sharing, done func()) {
	outer := p.sharing
	s = &sharing{}
	p.sharing = s
	return s, func() { p.sharing = outer }
}

// reaches reports whether the message can be deserialized in c.
func (s *sharing) reaches(c *Context) bool { return s.from == nil || s.from.sharesWith(c) }

// clusterID tells the agent clusters of c's loop apart, for scripts. It is
// empty for a realm that can't share its memory.
func (c *Context) clusterID() string {
	if !c.isolated {
		return ""
	}
	a := c.cluster()
	return strconv.Itoa(a.group) + " " + a.origin
}

// A sharedMessage is a value with shared memory on its way to another loop.
type sharedMessage struct {
	from agentCluster
	m    *js.Packed
	part bool // it is a SharedArrayBuffer in a record of worker.js
}

// open unpacks m in c's realm, if that is in the cluster.
func (m *sharedMessage) open(c *Context) (js.Value, bool) {
	if !c.isolated || c.cluster() != m.from {
		return js.Undefined, false
	}
	v, _ := m.m.Unpack(c.realm())
	return v, true
}

// packMessage takes v apart for another loop (importNeutral), if it is plain
// data.
func (c *Context) packMessage(v, transfer js.Value) (any, bool) {
	m, ok := c.pack(v, transfer, c.isolated)
	if !ok {
		return nil, false
	}
	if m.Shared() {
		return &sharedMessage{from: c.cluster(), m: m}, true
	}
	return m, true
}

// shareMemory returns a SharedArrayBuffer or a view of one for c's realm: a
// new object on the same memory. Undefined: v is something else.
func (c *Context) shareMemory(v js.Value) (js.Value, error) {
	src := c
	if d, o := c.foreignTarget(v); o != nil {
		src, v = d, o.Value()
	}
	o := v.Object()
	if o == nil {
		return js.Undefined, nil
	}
	if b := o.Buffer(); b != nil {
		o = b
	}
	if !o.IsSharedArrayBuffer() {
		return js.Undefined, nil
	}
	s := c.page.sharing
	switch {
	case src.sharesWith(c):
		if m, ok := src.realm().Pack(v, nil, true); ok {
			if s != nil {
				s.from = src
			}
			shared, _ := m.Unpack(c.realm())
			return shared, nil
		}
	case src.isolated && s != nil:
		s.from = src // the message does not reach c
		return js.Null, nil
	}
	return js.Undefined, js.DOMException("DataCloneError", "SharedArrayBuffer transfer requires self.crossOriginIsolated.")
}

func (c *Context) installSharingNatives(n *js.Object) {
	if !c.isolatedGroup {
		return
	}
	vm := c.realm()
	// N.clusterID: see there. N.sharing(f) -> [f(), id]: id is that of the
	// realm whose memory f clones, undefined if it clones none.
	_ = n.Set("clusterID", js.Str(c.clusterID()))
	_ = n.Set("sharing", newFn(vm, "sharing", func(call *js.Call) (js.Value, error) {
		f, _ := assertFunction(call.Arg(0))
		s, done := c.page.beginShare()
		defer done()
		v, err := f(js.Undefined)
		if err != nil {
			return js.Undefined, err
		}
		from := js.Undefined
		if s.from != nil {
			from = js.Str(s.from.clusterID())
		}
		return vm.NewArray(v, from).Value(), nil
	}))
}

// takePorts tells MessagePorts that a window message took to c whose they are
// now.
func (c *Context) takePorts(ports js.Value) {
	o, _ := asObj(ports)
	if o == nil {
		return
	}
	els, err := o.Elements()
	if err != nil {
		return
	}
	if set, ok := assertFunction(jsGet(c.native(), "setPortHome")); ok {
		for _, p := range els {
			_, _ = set(js.Undefined, p, js.Str(c.clusterID()))
		}
	}
}
