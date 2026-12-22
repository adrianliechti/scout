package browser

import (
	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// The page's JavaScript agent.
//
// Every document, frame, popup and worker of a page has its own realm
// (Context.realm), and all of them share one js.Runtime: they run on the
// page's event loop, so objects pass between realms directly (no
// membrane). Runtime-wide hooks find the realm's Context through
// Realm.Data.

// jsRuntime returns the page's runtime, creating it on first use.
func (p *Page) jsRuntime() *js.Runtime {
	if p.rt != nil {
		return p.rt
	}
	preparePolyfill()
	rt := js.New()
	// V8's limit is its stack's size, so its depth depends on the frames:
	// in Chrome 158 a function calling itself gets 16,195 calls deep, one
	// with a few locals about 8,900, one recursing through forEach about
	// 3,900. A count of frames that lets the first get as deep keeps pages
	// that recurse deeply working, as in Chrome.
	rt.SetMaxCallStackSize(16200)
	rt.SetTimeZone(p.zone())
	// Intl's default locale is the UI language, navigator.language
	rt.SetLocale(p.profile().Languages[0])
	rt.SetPromiseRejectionTracker(func(pr *js.Object, op js.RejectionOp) {
		if c := p.currentContext(); c != nil {
			c.trackRejection(pr, op)
		}
	})
	rt.SetErrorReporter(func(err error) {
		if c := p.currentContext(); c != nil {
			c.reportException(err)
		}
	})
	rt.SetModuleFetcher(p.fetchModule)
	rt.SetImportMeta(p.importMetaHook)
	rt.SetImportScheduler(p.importScheduler)
	p.rt = rt
	return rt
}

// ctxOf returns the Context of a realm (nil for the runtime's unused main
// realm).
func ctxOf(re *js.Realm) *Context {
	if re == nil {
		return nil
	}
	c, _ := re.Data().(*Context)
	return c
}

// currentContext returns the Context of the running JavaScript: the
// realm of the running function, else the innermost guarded realm, else
// the top-level document.
func (p *Page) currentContext() *Context {
	if p.rt != nil {
		if c := ctxOf(p.rt.CurrentRealm()); c != nil {
			return c
		}
	}
	if p.fx != nil {
		if n := len(p.fx.realms); n > 0 && p.fx.realms[n-1] != nil {
			return p.fx.realms[n-1]
		}
	}
	return p.ctx
}

// nodeOfObj returns the node behind a node wrapper of any realm of the
// page (the Node brand check: only node wrappers hold a node in their host
// slot), or nil.
func (c *Context) nodeOfObj(o *js.Object) *html.Node {
	if o == nil {
		return nil
	}
	n, _ := o.Host().(*html.Node)
	return n
}

// nodeWrappers returns the page's node -> wrapper map.
func (p *Page) nodeWrappers() map[*html.Node]*js.Object {
	if p.wrappers == nil {
		p.wrappers = map[*html.Node]*js.Object{}
	}
	return p.wrappers
}

// fragmentSet returns the page's set of DocumentNodes that are
// DocumentFragments (or template contents and shadow roots), shared by its
// frames so a fragment from one document is one in another.
func (p *Page) fragmentSet() map[*html.Node]bool {
	if p.fragments == nil {
		p.fragments = map[*html.Node]bool{}
	}
	return p.fragments
}

// setWrapper records o, created by this realm, as n's wrapper.
func (c *Context) setWrapper(n *html.Node, o *js.Object) {
	c.wrappers[n] = o
	c.wrapped = append(c.wrapped, n)
}

// unmapWrappers takes the node wrappers of this realm out of the page's map
// (the realm is gone): they move to a map of the realm's own, which keeps
// their identity for code still holding the realm's objects and is freed
// with the realm. It also forgets the realm's window objects.
func (c *Context) unmapWrappers() {
	own := make(map[*html.Node]*js.Object, len(c.wrapped))
	for _, n := range c.wrapped {
		if o := c.wrappers[n]; o != nil {
			own[n] = o
			delete(c.wrappers, n)
		}
	}
	c.wrappers = own
	c.wrapped = nil
	if c.windowIfMade != nil {
		delete(c.page.globals, c.window())
	}
	if c.fr != nil {
		for o := range c.fr.winFrames {
			delete(c.page.proxyFrames, o)
		}
	}
	for _, cl := range c.classesIfMade {
		delete(c.page.classOwner, cl.js)
	}
}

// ---------------------------------------------------------------------------
// Windows across realms

// windowObjFrame returns the browsing context whose WindowProxy (of any
// realm) or current Window (a realm's global object) is o, or nil.
func (p *Page) windowObjFrame(o *js.Object) *frame {
	if f := p.proxyFrames[o]; f != nil {
		return f
	}
	if c := p.globals[o]; c != nil && c.fr != nil && c.fr.frame != nil && c.fr.frame.ctx == c {
		return c.fr.frame
	}
	return nil
}

// callerWindow maps a Window value returned by a member of this realm to
// what the calling code's realm sees: its own global, or its WindowProxy
// for that browsing context (one object per realm and browsing context).
func (c *Context) callerWindow(call *js.Call, o *js.Object, v js.Value) js.Value {
	f := c.page.windowObjFrame(o)
	if f == nil {
		return v
	}
	cc := ctxOf(call.CallerRealm())
	if cc == nil || cc.disposed {
		cc = c
	}
	return cc.windowFor(f)
}

// mapWindow is callerWindow for natives that are not class members (newFn,
// defineAccessor): re is the native's realm.
func mapWindow(re *js.Realm, call *js.Call, o *js.Object, v js.Value) js.Value {
	if c := ctxOf(re); c != nil && c.page != nil {
		return c.callerWindow(call, o, v)
	}
	return v
}

// unwrapProxyThis replaces a WindowProxy receiver by the Window it stands
// for (WebIDL: "if O is a WindowProxy, set O to its [[Window]]").
func (c *Context) unwrapProxyThis(call *js.Call) {
	o := call.This().Object()
	if o == nil {
		return
	}
	if f := c.page.proxyFrames[o]; f != nil && f.ctx != nil && f.ctx.hasRealm() {
		call.SetThis(f.ctx.window().Value())
	}
}

// foreignOwner returns the realm owning the receiver of a member call when
// it is a platform object (or the global object) of another live realm of
// the page: its state lives in that realm, so the member of that realm must
// run (forwardMember).
func (c *Context) foreignOwner(call *js.Call) *Context {
	o := call.This().Object()
	if o == nil {
		return nil
	}
	p := c.page
	var d *Context
	if cls := o.Class(); cls != nil {
		d = p.classOwner[cls]
	} else {
		d = p.globals[o]
	}
	if d == nil || d == c || d.disposed || d.realmIfMade == nil {
		return nil
	}
	return d
}
