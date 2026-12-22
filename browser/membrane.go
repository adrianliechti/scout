package browser

import (
	"errors"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// Cross-realm access.
//
// Every browsing context (top-level page, iframe, popup) and worker has its
// own Context and realm, and all realms of a page share one js.Runtime
// (jsruntime.go). Objects therefore pass between realms directly: a frame's
// document, nodes, functions and promises are the same objects in every
// realm. What the goja-era membrane did and is still needed:
//
//   - windows of other browsing contexts are seen through WindowProxy
//     objects (frames.go, windowFor) that forward to the frame's current
//     Window, so they survive navigations and enforce cross-origin rules;
//     importValue maps a realm's global object (and another realm's
//     WindowProxy) to the proxy the receiving realm uses;
//   - the incumbent realm stack (pushRealm), which approximates the
//     incumbent/entry settings objects;
//   - a native of one realm invoked on another realm's wrapper runs the
//     member of that object's own realm (class.boundary in context.go).

// frameRealm holds the per-Context state used by frames.
type frameRealm struct {
	frame    *frame
	children map[*html.Node]*frame

	// origin and base override the document's for about:blank and srcdoc
	// documents, which inherit them from their creator; originKey
	// identifies the origin (see Context.originKey).
	origin    string
	originKey string
	base      string

	// frames of this document in tree order, cached by mutation version.
	list        []*frame
	listVersion int

	initialBlank bool                  // the initial about:blank document of its frame
	docURLs      map[*html.Node]string // URLs of other documents of the realm (DOMParser's)
	currentEvent js.Value              // window.event
	xoLocations  map[*frame]*js.Object // cross-origin Location views
	delayCount   int                   // child navigations delaying this document's load event
	loadWaiter   func()                // the rest of the load steps, once nothing delays them

	winProxies   map[*frame]*js.Object // WindowProxy objects this realm uses
	winFrames    map[*js.Object]*frame
	proxyFactory callable
	objToString  callable // Object.prototype.toString (foreignBrand)
}

func (c *Context) fx() *frameRealm {
	if c.fr == nil {
		c.fr = &frameRealm{
			children:    map[*html.Node]*frame{},
			winProxies:  map[*frame]*js.Object{},
			winFrames:   map[*js.Object]*frame{},
			listVersion: -1,
		}
	}
	return c.fr
}

// pushRealm records the realm on whose behalf the code that follows runs
// (an approximation of the incumbent/entry settings object).
func (c *Context) pushRealm(r *Context) func() {
	pf := c.page.pf()
	pf.realms = append(pf.realms, r)
	n := len(pf.realms)
	return func() {
		if len(pf.realms) >= n {
			pf.realms = pf.realms[:n-1]
		}
	}
}

// incumbent returns the realm of the script that is calling into c, or c.
func (c *Context) incumbent() *Context {
	// The realm of the innermost script on the stack (natives skipped),
	// else the realm Go code runs on behalf of.
	if c.rt != nil {
		if d := ctxOf(c.rt.ScriptRealm()); d != nil {
			return d
		}
	}
	pf := c.page.pf()
	if n := len(pf.realms); n > 0 && pf.realms[n-1] != nil {
		return pf.realms[n-1]
	}
	return c
}

// callIn runs f on behalf of realm c with realm src's objects. Realms share
// the runtime, so this only records c as the incumbent realm.
func (c *Context) callIn(src *Context, f func()) {
	if src == c || src == nil {
		f()
		return
	}
	defer c.pushRealm(c)()
	f()
}

func (c *Context) importArgs(src *Context, args []js.Value) []js.Value {
	out := make([]js.Value, len(args))
	for i, a := range args {
		out[i] = c.importValue(src, a)
	}
	return out
}

// importValue returns how the value v of realm src is seen from realm c:
// the same value, except that windows of other browsing contexts are
// replaced by c's WindowProxy for them.
func (c *Context) importValue(src *Context, v js.Value) js.Value {
	o := v.Object()
	if o == nil {
		return v
	}
	if f := c.page.windowObjFrame(o); f != nil {
		return c.windowFor(f)
	}
	return v
}

// windowFrame returns the browsing context whose Window is o (a realm's
// global object or any realm's WindowProxy), or nil.
func (p *Page) windowFrame(o *js.Object) *frame {
	cs := append([]*Context{p.ctx}, p.frameContexts()...)
	if p.ctx != nil {
		cs = append(cs, p.worldContexts(cs)...)
	}
	for _, d := range cs {
		if d == nil || d.fr == nil {
			continue
		}
		if o == d.window() && d.fr.frame != nil {
			return d.fr.frame
		}
		if f := d.fr.winFrames[o]; f != nil {
			return f
		}
	}
	return nil
}

// foreignTarget returns the realm owning v and the object behind it when
// that is another realm of the page (for one of c's WindowProxy objects,
// the frame's current Window), else nil.
func (c *Context) foreignTarget(v js.Value) (*Context, *js.Object) {
	o := v.Object()
	if o == nil {
		return nil, nil
	}
	if f := c.page.proxyFrames[o]; f != nil {
		if f.ctx != nil && f.ctx != c && f.ctx.hasRealm() {
			return f.ctx, f.ctx.window()
		}
		return nil, nil
	}
	d := c.page.ownerOf(o)
	if d == nil || d == c || !d.hasRealm() {
		return nil, nil
	}
	return d, o
}

// ownerOf returns the realm owning o: the realm of a global object, of the
// Window a WindowProxy stands for, of a platform object's class, else the
// realm whose Object.prototype ends o's prototype chain; or nil.
func (p *Page) ownerOf(o *js.Object) *Context {
	if d := p.globals[o]; d != nil {
		return d
	}
	if f := p.proxyFrames[o]; f != nil {
		return f.ctx
	}
	if cls := o.Class(); cls != nil {
		if d := p.classOwner[cls]; d != nil {
			return d
		}
	}
	// The end of the prototype chain is a realm's Object.prototype, whose
	// constructor is that realm's Object (also for a realm that is gone).
	end := o
	for i := 0; i < 100; i++ {
		x, err := end.Prototype()
		if err != nil || x == nil {
			break
		}
		end = x
	}
	if end == o {
		return nil
	}
	if ctor, ok := asObj(jsGet(end, "constructor")); ok {
		return ctxOf(ctor.Realm())
	}
	return nil
}

// foreignReceiver returns the object of another realm that a member of
// this realm was invoked on, unwrapping WindowProxy objects, or nil.
func (c *Context) foreignReceiver(this js.Value) *js.Object {
	o := this.Object()
	if o == nil {
		return nil
	}
	d := c.page.ownerOf(o)
	if d == nil || d == c || d.disposed || !d.hasRealm() {
		return nil
	}
	if c.page.proxyFrames[o] != nil {
		return d.window()
	}
	return o
}

// forwardGet, forwardSet and forwardThis run a member invoked on another
// realm's object (its window, event or Location: objects whose state lives
// in their own realm) as that realm's member of the same name.
func (c *Context) forwardGet(this js.Value, name string) (js.Value, bool) {
	o := c.foreignReceiver(this)
	if o == nil {
		return js.Undefined, false
	}
	return must(o.Get(name)), true
}

func (c *Context) forwardSet(this js.Value, name string, v js.Value) bool {
	o := c.foreignReceiver(this)
	if o == nil {
		return false
	}
	if err := o.Set(name, v); err != nil {
		throwErr(err)
	}
	return true
}

func (c *Context) forwardThis(call *js.Call, name string) (js.Value, bool) {
	o := c.foreignReceiver(call.This())
	if o == nil {
		return js.Undefined, false
	}
	f, ok := assertFunction(must(o.Get(name)))
	if !ok {
		throwErr(js.TypeError("Illegal invocation"))
	}
	return must(f(o.Value(), call.Args()...)), true
}

// hasProperty implements `key in o`.
func (c *Context) hasProperty(o *js.Object, key string) bool {
	ok, err := o.Has(key)
	return err == nil && ok
}

// foreignNode returns the node behind a proxy of another realm's node, and
// that realm (whose maps hold the node's state).
func (c *Context) foreignNode(v js.Value) (*Context, *html.Node) {
	src, t := c.foreignTarget(v)
	if t == nil {
		return nil, nil
	}
	if n := src.nodeOfObj(t); n != nil {
		return src, n
	}
	return nil, nil
}

// forwardGlobalCall answers a call of global function name of c, whose first
// argument is another realm's node, with that realm's own global function
// (getComputedStyle(el) with an iframe's element computes in the iframe).
// ok is false when the argument is not another realm's node.
func (c *Context) forwardGlobalCall(call *js.Call, name string) (js.Value, bool) {
	src, n := c.foreignNode(call.Arg(0))
	if n == nil || !src.hasRealm() {
		return js.Undefined, false
	}
	args := src.importArgs(c, call.Args())
	var res js.Value
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		fn, ok := assertFunction(jsGet(src.window(), name))
		if !ok {
			throwErr(js.TypeError("Illegal invocation"))
		}
		v, err := fn(src.window().Value(), args...)
		if err != nil {
			throwErr(err)
		}
		res = v
	})
	return c.importValue(src, res), true
}

// setDocURL records the URL of a document d of c that is not c's own: u is
// a URL string, or true for the URL of c's document (DOMParser's).
func (c *Context) setDocURL(d *html.Node, u js.Value) {
	if d == nil || isNullish(u) || u == js.Value(js.Undefined) {
		return
	}
	s := toStr(u)
	if u.Kind() == js.KindBool {
		b := u.Truthy()
		if !b {
			return
		}
		s = c.url.String()
	}
	r := c.fx()
	if r.docURLs == nil {
		r.docURLs = map[*html.Node]string{}
	}
	r.docURLs[d] = s
}

// foreignCall calls fn, a function of realm src, there with c's arguments
// args (imported into src) and returns its result imported into c. A
// throw is rethrown in c.
func (c *Context) foreignCall(src *Context, fn js.Value, args []js.Value) (js.Value, error) {
	f, ok := assertFunction(fn)
	if !ok {
		return js.Undefined, errors.New("not a function")
	}
	in := src.importArgs(c, args)
	var res js.Value
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		v, err := f(js.Undefined, in...)
		if err != nil {
			throwErr(err)
		}
		res = v
	})
	return c.importValue(src, res), nil
}

// Nodes across realms. A node's wrapper and state (shadow root, form value,
// adopted sheets...) stay in the realm that wrapped it, even once another
// realm's tree takes it in: that realm is its home (pageFrames.homes), and
// the other realms see it through the membrane. While any node lives in
// another realm's tree, wrap() asks nodeHome before making a wrapper.

// noteForeignNode records src as the home of n (another realm's node that a
// native of c received).
func (c *Context) noteForeignNode(src *Context, n *html.Node) {
	pf := c.page.pf()
	if pf.homes == nil {
		pf.homes = map[*html.Node]*Context{}
	}
	pf.homes[n] = src
}

// nodeHome returns the realm, other than c, whose wrapper n must be seen
// through: the home of n or of an ancestor, else the realm of the document
// n is in. nil when c wraps n itself.
func (c *Context) nodeHome(n *html.Node) *Context {
	pf := c.page.pf()
	if len(pf.homes) == 0 {
		return nil
	}
	a := n
	for ; ; a = a.Parent {
		if h := pf.homes[a]; h != nil {
			if h == c || h.disposed || !h.hasRealm() {
				return nil
			}
			return h
		}
		if a.Parent == nil {
			break
		}
	}
	if a.Type == html.DocumentNode && a != c.doc && !c.fragments[a] {
		return c.docContext(a)
	}
	return nil
}

// moveFromOtherRealm runs at the start of an insertion of n by c: another
// realm's node leaves its tree there. The returned func runs once n is in
// its new document (a shadow root drops the adopted sheets of its old one).
func (c *Context) moveFromOtherRealm(n *html.Node) func() {
	pf := c.page.pf()
	src := pf.homes[n]
	if src == nil || src == c || src.disposed || !src.hasRealm() {
		return func() {}
	}
	if n.Parent != nil {
		c.callIn(src, func() { src.removeNode(n) })
	}
	// A script keeps its "already started" flag: inserting it here does
	// not prepare it again.
	mark := func(x *html.Node) bool {
		if src.startedScripts[x] {
			c.startedScripts[x] = true
		}
		return true
	}
	mark(n)
	walkDescendants(n, mark)
	return func() { c.callIn(src, func() { src.dropOtherDocSheets(n) }) }
}

// dropOtherDocSheets removes from the shadow roots in n's subtree the
// adopted sheets constructed for another document than theirs.
func (c *Context) dropOtherDocSheets(n *html.Node) {
	st := c.cssState()
	walk := func(el *html.Node) bool {
		sr := c.shadowRoots[el]
		if sr == nil {
			return true
		}
		a := st.adoptedArr[sr]
		if a == nil {
			return true
		}
		doc := c.ownerDocument(sr)
		var keep []js.Value
		l := int(toInt(jsGet(a, "length")))
		for i := 0; i < l; i++ {
			v := jsGet(a, strconv.Itoa(i))
			if s := c.cssSheetOf(v); s != nil && s.constructorDoc == doc {
				keep = append(keep, v)
			}
		}
		if len(keep) != l {
			_ = a.Set("length", js.Int(0))
			for i, v := range keep {
				_ = a.Set(strconv.Itoa(i), v)
			}
			c.cssChanged()
		}
		return true
	}
	walk(n)
	walkDescendants(n, walk)
}

// anyNodeParam is nodeParam accepting another realm's node too.
func (c *Context) anyNodeParam(call *js.Call, i int, method, iface string) *html.Node {
	if n := c.nodeArg(call.Arg(i)); n != nil {
		return n
	}
	if _, n := c.foreignNode(call.Arg(i)); n != nil {
		return n
	}
	return c.nodeParam(call, i, method, iface)
}

// docContext returns the live realm, other than c, whose document is d.
func (c *Context) docContext(d *html.Node) *Context {
	if c.page == nil {
		return nil
	}
	if p := c.page.ctx; p != nil && p != c && p.doc == d && !p.disposed {
		return p
	}
	for _, o := range c.page.frameContexts() {
		if o != c && o.doc == d {
			return o
		}
	}
	return nil
}

// adoptForeignNode adopts the node n of realm src into the document d of c
// (document.adoptNode with another realm's node). The node keeps its wrapper
// and state in src, which records d as its node document.
func (c *Context) adoptForeignNode(src *Context, n, d *html.Node) {
	if src.isDocument(n) {
		c.throwDOM("NotSupportedError", "The node provided is a document, which may not be adopted.")
	}
	if src.shadowHosts[n] != nil {
		c.throwDOM("HierarchyRequestError", "The node provided is a shadow root, which may not be adopted.")
	}
	c.callIn(src, func() {
		src.ceScope(func() {
			src.removeNode(n)
			src.adopt(n, d)
			if d != src.doc {
				src.nodeDocs[n] = d
			} else {
				delete(src.nodeDocs, n)
			}
		})
	})
}

// installRealmHelpers adds the helpers the polyfills use about realms:
//
//   - N.realmGone(): whether this realm's document is gone (navigated away
//     from or discarded): its APIs then stop doing work and calling back;
//   - N.foreignBrand(v): the class of another realm's object as that realm
//     sees it ("Blob", "MessagePort"...), or undefined for a value of ours;
//   - N.forwardMethod(o, name, args): calls method name of another realm's
//     object in that realm (a method of ours borrowed onto it);
//   - N.foreignNative(o, name, ...args): calls that realm's own N[name] with
//     the object behind o;
//   - N.foreignBytes(v): a copy (ArrayBuffer) of the bytes of another realm's
//     Blob or buffer source, or null.
func (c *Context) installRealmHelpers(n *js.Object) {
	vm := c.realm()
	c.installFunctionSource()
	_ = n.Set("realmGone", newFn(vm, "realmGone", func(*js.Call) (js.Value, error) { return js.Bool(c.disposed), nil }))
	// N.listLength(o): the length of an indexed list object (dynobj.go), or -1.
	_ = n.Set("listLength", newFn(vm, "listLength", func(call *js.Call) (js.Value, error) {
		if o := call.Arg(0).Object(); o != nil {
			if l, ok := o.Host().(dynLen); ok {
				return js.Int(int64(l.dynLen())), nil
			}
		}
		return js.Int(-1), nil
	}))
	_ = n.Set("foreignBrand", newFn(vm, "foreignBrand", func(call *js.Call) (js.Value, error) {
		if b := c.foreignBrand(call.Arg(0)); b != "" {
			return js.Str(b), nil
		}
		return js.Undefined, nil
	}))
	_ = n.Set("forwardMethod", newFn(vm, "forwardMethod", func(call *js.Call) (js.Value, error) {
		src, t := c.foreignTarget(call.Arg(0))
		if t == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		name := call.String(1)
		var args []js.Value
		if o, ok := asObj(call.Arg(2)); ok {
			for i, l := 0, int(toInt(jsGet(o, "length"))); i < l; i++ {
				args = append(args, jsGet(o, strconv.Itoa(i)))
			}
		}
		args = src.importArgs(c, args)
		var res js.Value
		c.callIn(src, func() {
			defer c.pushRealm(c)()
			fn, ok := assertFunction(jsGet(t, name))
			if !ok {
				throwErr(js.TypeError("Illegal invocation"))
			}
			v, err := fn(t.Value(), args...)
			if err != nil {
				throwErr(err)
			}
			res = v
		})
		return c.importValue(src, res), nil
	}))
	_ = n.Set("foreignNative", newFn(vm, "foreignNative", func(call *js.Call) (js.Value, error) {
		src, t := c.foreignTarget(call.Arg(0))
		if t == nil || !src.hasRealm() {
			return js.Undefined, nil
		}
		args := append([]js.Value{t.Value()}, src.importArgs(c, call.Args()[min(2, call.Len()):])...)
		name := call.String(1)
		var res js.Value
		c.callIn(src, func() {
			fn, ok := assertFunction(jsGet(src.native(), name))
			if !ok {
				return
			}
			v, err := fn(js.Undefined, args...)
			if err != nil {
				throwErr(err)
			}
			res = v
		})
		return c.importValue(src, res), nil
	}))
	_ = n.Set("foreignBytes", newFn(vm, "foreignBytes", func(call *js.Call) (js.Value, error) {
		if b, ok := c.foreignBytes(call.Arg(0)); ok {
			return vm.NewArrayBuffer(b).Value(), nil
		}
		return js.Null, nil
	}))
}

// installFunctionSource is a no-op: realms share function objects, so
// Function.prototype.toString already sees another realm's functions.
func (c *Context) installFunctionSource() {}

// foreignBrand returns the class tag of another realm's object in its realm
// ("" for a value of c).
func (c *Context) foreignBrand(v js.Value) string {
	src, t := c.foreignTarget(v)
	if t == nil {
		return ""
	}
	var s string
	c.callIn(src, func() {
		r := src.fx()
		if r.objToString == nil {
			if op, ok := asObj(jsGet(src.realm().Global(), "Object")); ok {
				if p, ok := asObj(jsGet(op, "prototype")); ok {
					r.objToString, _ = assertFunction(jsGet(p, "toString"))
				}
			}
		}
		if r.objToString == nil {
			return
		}
		if res, err := r.objToString(t.Value()); err == nil {
			s = toStr(res)
		}
	})
	s = strings.TrimPrefix(s, "[object ")
	return strings.TrimSuffix(s, "]")
}

// foreignBytes copies the bytes of another realm's Blob, ArrayBuffer, typed
// array or DataView.
func (c *Context) foreignBytes(v js.Value) ([]byte, bool) {
	src, t := c.foreignTarget(v)
	if t == nil {
		return nil, false
	}
	brand := c.foreignBrand(v)
	isBuf := brand == "ArrayBuffer" || brand == "SharedArrayBuffer"
	isView := brand == "DataView" || (brand != "Array" && strings.HasSuffix(brand, "Array"))
	var out []byte
	ok := false
	c.callIn(src, func() {
		if src.nativeIfMade != nil && !isBuf && !isView {
			if f, isFn := assertFunction(jsGet(src.native(), "blobBytes")); isFn {
				if b, err := f(js.Undefined, t.Value()); err == nil && !isNullish(b) {
					out, ok = append([]byte(nil), bytesOf(b)...), true
					return
				}
			}
		}
		if isBuf || isView {
			if b, isBytes := t.Bytes(); isBytes {
				out, ok = append([]byte(nil), b...), true
			}
		}
	})
	return out, ok
}
