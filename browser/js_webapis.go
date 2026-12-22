package browser

import (
	"net/url"
	"strings"

	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

// installWebAPIHelpers adds the native helpers used by webapis.js to the
// helper object N: firing trusted events from JS-implemented interfaces and
// the permissions policy of the frames containing this document.
func (c *Context) installWebAPIHelpers(n *js.Object) {
	vm := c.realm()
	c.installAnimNatives(n) // css_anim.go
	// webMCP() reports whether document.modelContext is on (Options.WebMCP).
	webMCP := c.page != nil && c.page.b != nil && c.page.b.opts.WebMCP
	_ = n.Set("webMCP", newFn(vm, "webMCP", func(*js.Call) (js.Value, error) { return js.Bool(webMCP), nil }))
	// windowThis(v) reports whether v may be the receiver of a Window
	// member: the global object, a WindowProxy of it, undefined or null.
	_ = n.Set("windowThis", newFn(vm, "windowThis", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.windowThis(call.Arg(0))), nil
	}))
	// closeWatcher(cancel, close) opens a close watcher and returns the
	// function that destroys, closes or requests to close it.
	_ = n.Set("closeWatcher", newFn(vm, "closeWatcher", c.closeWatcherHost)) // close_watcher.go
	// dispatchTrusted(target, event) dispatches event as a user-agent
	// (isTrusted) event and returns dispatchEvent's result.
	_ = n.Set("dispatchTrusted", newFn(vm, "dispatchTrusted", func(call *js.Call) (js.Value, error) {
		t, ok := asObj(call.Arg(0))
		ev, ok2 := asObj(call.Arg(1))
		if !ok || !ok2 || c.events.Get(ev) == nil {
			return js.Undefined, js.TypeError("dispatchTrusted: invalid target or event")
		}
		es := c.events.Get(ev)
		if es.dispatching {
			return js.Undefined, js.DOMException("InvalidStateError", "The event is already being dispatched.")
		}
		es.trusted = true
		return js.Bool(c.dispatch(t, ev)), nil
	}))
	// shadowSetHTMLUnsafe(shadowRoot, html) parses html with declarative
	// shadow roots in the context of the host and replaces the shadow
	// root's children (ShadowRoot.setHTMLUnsafe).
	_ = n.Set("shadowSetHTMLUnsafe", newFn(vm, "shadowSetHTMLUnsafe", func(call *js.Call) (js.Value, error) {
		root := c.nodeArg(call.Arg(0))
		host := c.shadowHosts.get(root)
		if host == nil {
			return js.Undefined, js.TypeError("shadowSetHTMLUnsafe: not a shadow root")
		}
		html := call.String(1)
		c.ceScope(func() { // a [CEReactions] method
			c.dsdParse, c.dsdNoContextHost = true, true
			defer func() { c.dsdParse, c.dsdNoContextHost = false, false }()
			c.replaceChildren(root, c.parseFragment(html, host))
		})
		return js.Undefined, nil
	}))
	// parseHTMLFor(parent, html, runScripts) parses html with the HTML
	// parser (also in XML documents) and declarative shadow roots, in the
	// context of the element that children of parent are parsed in: parent
	// itself, a shadow root's host or a template content's template. It
	// returns a DocumentFragment, or null when parent has no such element
	// (the HTML parsing methods). With runScripts, the fragment's scripts
	// run once inserted.
	_ = n.Set("parseHTMLFor", newFn(vm, "parseHTMLFor", func(call *js.Call) (js.Value, error) {
		ctx, _ := c.htmlInsertionContext(c.nodeArg(call.Arg(0)))
		if ctx == nil {
			return js.Null, nil
		}
		markup := call.String(1)
		var nodes []*html.Node
		c.ceScope(func() {
			c.dsdParse, c.dsdNoContextHost, c.forceHTMLParse = true, true, true
			defer func() { c.dsdParse, c.dsdNoContextHost, c.forceHTMLParse = false, false, false }()
			nodes = c.parseFragment(markup, ctx)
		})
		frag := c.createdIn(c.ownerDocument(ctx), c.newFragment())
		for _, x := range nodes {
			frag.AppendChild(x)
		}
		if call.Bool(2) {
			c.unmarkScripts(frag)
		}
		return c.wrap(frag), nil
	}))
	// streamParser(parent, ref, runScripts, filter) starts an incremental
	// fragment parser whose nodes go into parent (before ref): the HTML
	// streaming methods. It returns {write, close, abort}, or null when
	// parent has no context element. filter(node) sanitizes each element
	// or comment as it is inserted: 0 keep, 1 drop, 2 replace with children.
	_ = n.Set("streamParser", newFn(vm, "streamParser", func(call *js.Call) (js.Value, error) {
		parent := c.nodeArg(call.Arg(0))
		ctx, target := c.htmlInsertionContext(parent)
		if ctx == nil {
			return js.Null, nil
		}
		ref := c.nodeArg(call.Arg(1))
		lp := newLiveParser(c, c.docForInsert(target))
		lp.fragment, lp.scripts, lp.rootRef = true, call.Bool(2), ref
		if fn, ok := assertFunction(call.Arg(3)); ok {
			lp.filter = func(r *html.Node) int {
				v, err := fn(js.Undefined, c.wrap(r))
				if err != nil {
					c.reportException(err)
					return 0
				}
				return int(toNum(v))
			}
		}
		ps, err := htmlparse.NewFragmentParser(parseContextFor(ctx), lp.hooks(), true)
		if err != nil {
			return js.Null, nil
		}
		lp.ps = ps
		lp.real[ps.Root()] = target
		check := func() error {
			if lp.refGone {
				return js.DOMException("HierarchyRequestError", "The node to insert before is no longer a child of the target.")
			}
			return nil
		}
		// whenDone(cb) calls cb(ok) once the input is parsed and no
		// parser-blocking script is pending; ok is false when the reference
		// node left the target meanwhile.
		var waiters []js.Value
		settle := func(cb js.Value) {
			if f, ok := assertFunction(cb); ok {
				if _, err := f(js.Undefined, js.Bool(check() == nil)); err != nil {
					c.reportException(err)
				}
			}
		}
		lp.onDone = func() {
			ws := waiters
			waiters = nil
			for _, w := range ws {
				settle(w)
			}
		}
		h := vm.NewObject()
		_ = h.Set("whenDone", newFn(vm, "whenDone", func(call *js.Call) (js.Value, error) {
			if lp.stopped || (lp.ps.Done() && lp.blocking == nil && lp.scriptDepth == 0) {
				settle(call.Arg(0))
			} else {
				waiters = append(waiters, call.Arg(0))
			}
			return js.Undefined, nil
		}))
		_ = h.Set("write", newFn(vm, "write", func(call *js.Call) (js.Value, error) {
			if err := check(); err != nil || lp.stopped {
				return js.Undefined, err
			}
			markup := call.String(0)
			c.ceScope(func() { lp.write(markup) })
			return js.Undefined, check()
		}))
		_ = h.Set("close", newFn(vm, "close", func(call *js.Call) (js.Value, error) {
			if lp.stopped {
				return js.Undefined, check()
			}
			c.ceScope(func() { lp.close() })
			return js.Undefined, check()
		}))
		_ = h.Set("abort", newFn(vm, "abort", func(call *js.Call) (js.Value, error) {
			lp.stop()
			return js.Undefined, nil
		}))
		return h.Value(), nil
	}))
	// htmlContextOf(parent) reports whether markup can be parsed for parent.
	_ = n.Set("htmlContextOf", newFn(vm, "htmlContextOf", func(call *js.Call) (js.Value, error) {
		ctx, _ := c.htmlInsertionContext(c.nodeArg(call.Arg(0)))
		return js.Bool(ctx != nil), nil
	}))
	// policyAllows(feature) reports whether the permissions policy lets this
	// document use feature (one whose default allowlist is 'self').
	_ = n.Set("policyAllows", newFn(vm, "policyAllows", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.policyAllows(call.String(0))), nil
	}))
}

// policyAllows walks up the frame tree applying each container's allow
// attribute ("feature [allowlist]") or, when the feature isn't declared
// there, the default 'self' allowlist.
func (c *Context) policyAllows(feature string) bool {
	for f := c.bctx(); f != nil && f.parent != nil; f = f.parent {
		if f.owner == nil || f.element == nil || f.ctx == nil {
			return false
		}
		origin, parentOrigin := f.ctx.origin(), f.owner.origin()
		allow, _ := getAttr(f.element, "allow")
		list, declared := allowlistFor(allow, feature)
		if !declared {
			if origin != parentOrigin || origin == "null" {
				return false
			}
			continue
		}
		src := ""
		if s, ok := getAttr(f.element, "src"); ok {
			if u, err := f.owner.resolve(s); err == nil {
				src = urlOrigin(u)
			}
		}
		if len(list) == 0 {
			list = []string{"'src'"}
		}
		allowed := false
		for _, t := range list {
			switch t {
			case "*":
				allowed = true
			case "'self'":
				allowed = allowed || origin == parentOrigin
			case "'src'":
				allowed = allowed || origin == src
			case "'none'":
			default:
				if u, err := url.Parse(t); err == nil && urlOrigin(u) == origin {
					allowed = true
				}
			}
		}
		if !allowed || origin == "null" && !allowlistHas(list, "*") {
			return false
		}
	}
	return true
}

// allowlistFor finds feature's directive in an iframe allow attribute.
func allowlistFor(allow, feature string) ([]string, bool) {
	for _, d := range strings.Split(allow, ";") {
		if fs := strings.Fields(d); len(fs) > 0 && fs[0] == feature {
			return fs[1:], true
		}
	}
	return nil, false
}

func allowlistHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// htmlInsertionContext returns the context element that markup inserted
// into parent is parsed in (parent itself, a shadow root's host, a template
// content's template) and the node it goes into (a template's content for
// a template), or nils.
func (c *Context) htmlInsertionContext(parent *html.Node) (ctx, target *html.Node) {
	switch {
	case parent == nil:
		return nil, nil
	case c.shadowHosts.get(parent) != nil:
		return c.shadowHosts.get(parent), parent
	case c.isFragment(parent):
		if t := c.templateHostOf(parent); t != nil {
			return t, parent
		}
		return nil, nil
	case parent.Type != html.ElementNode:
		return nil, nil
	case isTag(parent, "template"):
		if f := c.templateContent.get(parent); f != nil {
			return parent, f
		}
	}
	return parent, parent
}

// parseContextFor returns a detached stand-in for context element n that
// the parser accepts: XML and null-namespace elements parse like a div.
func parseContextFor(n *html.Node) *html.Node {
	if n.Namespace != "" && n.Namespace != "svg" && n.Namespace != "math" {
		return &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	}
	return &html.Node{Type: html.ElementNode, Data: n.Data, DataAtom: atom.Lookup([]byte(n.Data)), Namespace: n.Namespace}
}
