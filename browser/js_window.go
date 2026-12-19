package browser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

func (c *Context) installWindow() {
	vm := c.realm
	w := c.window
	et := c.classes["EventTarget"]
	win := c.defineClass("Window", et, nil)
	_ = w.SetPrototype(win.proto)
	c.installWindowNamed()
	// [Global]: the window's members are its own properties, its
	// prototype keeps only constants (window_surface.go). A worker realm
	// reshapes its global from Window.prototype's (worker.js).
	if c.worker != nil {
		c.defineHandlerProps(win.proto, windowHandlerNames()) // js_events.go
	} else {
		c.defineHandlerProps(w, windowHandlerNames())
	}
	for _, o := range []*js.Object{win.proto, win.ctor} {
		_ = defineData(o, "TEMPORARY", js.Int(0), false, false, true)
		_ = defineData(o, "PERSISTENT", js.Int(1), false, false, true)
	}

	// [LegacyUnforgeable] attributes are not configurable (top, location:
	// installFrameWindow, below), except in a worker realm, whose global
	// drops them (worker.js).
	unforgeable := func(name string, get func() js.Value) {
		_ = defineAccessorProp(w, name, newFn(vm, "", func(call *js.Call) (js.Value, error) {
			if !c.windowThis(call.This()) {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			return get(), nil
		}), js.Undefined, c.worker != nil, true)
	}
	unforgeable("window", func() js.Value { return w.Value() })
	ro := func(name string, get func() js.Value) {
		_ = defineAccessorProp(w, name, newFn(vm, "", func(call *js.Call) (js.Value, error) {
			if !c.windowThis(call.This()) {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			return get(), nil
		}), js.Undefined, true, true)
	}
	rw := func(name string, get func() js.Value) { c.defineReplaceable(w, name, get) }
	for _, name := range []string{"self", "frames"} {
		rw(name, func() js.Value { return w.Value() })
	}
	unforgeable("document", func() js.Value { return c.wrap(c.doc) })
	// parent, frameElement, opener, closed, length and name: installFrameWindow
	rw("origin", func() js.Value { return js.Str(c.origin()) })
	ro("isSecureContext", func() js.Value { return js.Bool(c.isSecureContext()) })
	ro("crossOriginIsolated", func() js.Value { return js.Bool(c.isolated) })
	// the viewport follows resizes (Page.SetViewport)
	rw("innerWidth", func() js.Value { w, _ := c.viewport(); return js.Number(w) })
	rw("innerHeight", func() js.Value { _, h := c.viewport(); return js.Number(h) })
	prof := c.page.profile() // outer size, position and pixel ratio agree with screen
	for name, v := range map[string]float64{
		"outerWidth": float64(prof.OuterWidth), "outerHeight": float64(prof.OuterHeight),
		"screenX": 0, "screenY": float64(prof.AvailTop), "screenLeft": 0, "screenTop": float64(prof.AvailTop)} {
		v := v
		rw(name, func() js.Value { return js.Number(v) })
	}
	rw("devicePixelRatio", func() js.Value { return js.Number(c.page.profile().DevicePixelRatio) })
	status := ""
	_ = defineAccessorProp(w, "status", newFn(vm, "", func(*js.Call) (js.Value, error) { return js.Str(status), nil }), newFn(vm, "", func(call *js.Call) (js.Value, error) { status = call.String(0); return js.Undefined, nil }), true, true)

	c.installLocation()
	_ = defineAccessorProp(w, "location", newFn(vm, "", func(*js.Call) (js.Value, error) { return c.location.Value(), nil }), newFn(vm, "", func(call *js.Call) (js.Value, error) {
		return js.Undefined, c.location.Set("href", call.Arg(0))
	}), c.worker != nil, true)
	c.installHistory()
	ro("history", func() js.Value { return c.history.Value() })
	nav := c.installNavigator()
	ro("navigator", func() js.Value { return nav.Value() })
	rw("clientInformation", func() js.Value { return nav.Value() })
	screen := c.installScreen()
	rw("screen", func() js.Value { return screen.Value() })
	ro("customElements", func() js.Value { return c.customRegistry.Value() })

	// Storage
	c.installStorage()
	ls := c.storageObject(c.localStorage, "local")
	ss := c.storageObject(c.sessionStorage, "session")
	ro("localStorage", func() js.Value { return ls.Value() })
	ro("sessionStorage", func() js.Value { return ss.Value() })

	// Timers
	timerArgs := func(call *js.Call) (js.Value, time.Duration, []js.Value) {
		fn := call.Arg(0)
		// The timeout is a WebIDL long: 2**31 wraps to a negative, i.e. 0.
		ms := float64(toInt32(call.Arg(1)))
		if ms < 0 {
			ms = 0
		}
		var args []js.Value
		if call.Len() > 2 {
			args = append(args, call.Args()[2:]...)
		}
		if _, ok := assertFunction(fn); !ok {
			if fn.IsSymbol() {
				c.throwType("Failed to execute 'setTimeout' on 'Window': Cannot convert a Symbol value to a string")
			}
			fn = js.Str(toStr(fn))
		}
		return fn, time.Duration(ms * float64(time.Millisecond)), args
	}
	_ = w.Set("setTimeout", newFn(vm, "setTimeout", func(call *js.Call) (js.Value, error) {
		fn, d, args := timerArgs(call)
		return js.Int(int64(c.addTimer(fn, d, false, args))), nil
	}))
	_ = w.Set("setInterval", newFn(vm, "setInterval", func(call *js.Call) (js.Value, error) {
		fn, d, args := timerArgs(call)
		if c.liveIntervals >= maxLiveIntervals {
			return js.Undefined, js.DOMException("QuotaExceededError", "Failed to execute 'setInterval' on 'Window': too many active intervals.")
		}
		return js.Int(int64(c.addTimer(fn, d, true, args))), nil
	}))
	clear := func(call *js.Call) (js.Value, error) {
		c.clearTimer(int(toInt(call.Arg(0))))
		return js.Undefined, nil
	}
	_ = w.Set("clearTimeout", newFn(vm, "clearTimeout", clear))
	_ = w.Set("clearInterval", newFn(vm, "clearInterval", clear))
	for _, name := range []string{"setTimeout", "setInterval"} {
		if f, ok := asObj(jsGet(w, name)); ok {
			_ = defineData(f, "length", js.Int(1), false, false, true)
		}
	}
	_ = w.Set("requestAnimationFrame", newFn(vm, "requestAnimationFrame", func(call *js.Call) (js.Value, error) {
		fn := call.Arg(0)
		cb, ok := assertFunction(fn)
		if !ok {
			return js.Undefined, js.TypeError("Failed to execute 'requestAnimationFrame' on 'Window': The callback provided as parameter 1 is not a function.")
		}
		var id int
		var wrapped js.Value
		wrapped = newFn(vm, "", func(*js.Call) (js.Value, error) {
			if c.renderBlocked() { // render_blocking.go
				c.rearmTimer(id, wrapped, 16*time.Millisecond)
				return js.Undefined, nil
			}
			c.focusFixup() // the rendering update's focus fixup rule (html_dialog.go)
			v, err := cb(w.Value(), js.Number(c.now()))
			if err != nil {
				return js.Undefined, err // reported like any callback's exception
			}
			return v, nil
		})
		id = c.addTimer(wrapped, 16*time.Millisecond, false, nil)
		return js.Int(int64(id)), nil
	}))
	_ = w.Set("cancelAnimationFrame", newFn(vm, "cancelAnimationFrame", clear))
	_ = w.Set("requestIdleCallback", newFn(vm, "requestIdleCallback", func(call *js.Call) (js.Value, error) {
		cb, ok := assertFunction(call.Arg(0))
		if !ok {
			return js.Undefined, js.TypeError("Failed to execute 'requestIdleCallback' on 'Window': parameter 1 is not of type 'IdleRequestCallback'.")
		}
		wrapped := newFn(vm, "", func(*js.Call) (js.Value, error) {
			// A fresh IdleDeadline per callback, with up to 50ms of idle time.
			deadline := c.classes["IdleDeadline"].instance()
			start := time.Now()
			c.idleStarts[deadline] = start
			defer delete(c.idleStarts, deadline) // the idle period ends with the callback
			v, err := cb(w.Value(), deadline.Value())
			if err != nil {
				return js.Undefined, err
			}
			return v, nil
		})
		return js.Int(int64(c.addTimer(wrapped, time.Millisecond, false, nil))), nil
	}))
	_ = w.Set("cancelIdleCallback", newFn(vm, "cancelIdleCallback", clear))
	idle := c.defineClass("IdleDeadline", nil, nil)
	c.idleStarts = map[*js.Object]time.Time{}
	idle.method("timeRemaining", func(call *js.Call) (js.Value, error) {
		o, _ := asObj(call.This())
		start, ok := c.idleStarts[o]
		if !ok {
			return js.Int(0), nil
		}
		left := 50 - float64(time.Since(start).Microseconds())/1000
		if left < 0 {
			left = 0
		}
		return js.Number(left), nil
	})
	idle.getter("didTimeout", func(this js.Value) (js.Value, error) { return js.Bool(false), nil })

	// Base64
	_ = w.Set("btoa", newFn(vm, "btoa", func(call *js.Call) (js.Value, error) {
		s := call.String(0)
		b := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 255 {
				return js.Undefined, js.DOMException("InvalidCharacterError", "Failed to execute 'btoa' on 'Window': The string to be encoded contains characters outside of the Latin1 range.")
			}
			b = append(b, byte(r))
		}
		return js.Str(base64.StdEncoding.EncodeToString(b)), nil
	}))
	_ = w.Set("atob", newFn(vm, "atob", func(call *js.Call) (js.Value, error) {
		s := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r' {
				return -1
			}
			return r
		}, call.String(0))
		if len(s)%4 == 0 {
			s = strings.TrimSuffix(strings.TrimSuffix(s, "="), "=")
		}
		if len(s)%4 == 1 {
			return js.Undefined, js.DOMException("InvalidCharacterError", "Failed to execute 'atob' on 'Window': The string to be decoded is not correctly encoded.")
		}
		b, err := base64.RawStdEncoding.DecodeString(s)
		if err != nil {
			return js.Undefined, js.DOMException("InvalidCharacterError", "Failed to execute 'atob' on 'Window': The string to be decoded is not correctly encoded.")
		}
		r := make([]rune, len(b))
		for i, x := range b {
			r[i] = rune(x)
		}
		return js.Str(string(r)), nil
	}))

	// Dialogs (answered automatically, reported as page events)
	dialog := func(typ string, def func(call *js.Call) (js.Value, error)) func(*js.Call) (js.Value, error) {
		return func(call *js.Call) (js.Value, error) {
			msg := ""
			if call.Len() > 0 && !call.Args()[0].IsUndefined() {
				msg = toStr(call.Args()[0])
			}
			defPrompt := ""
			if typ == "prompt" && call.Len() > 1 {
				defPrompt = toStr(call.Args()[1])
			}
			c.page.emit(DialogEvent{Type: typ, Message: msg, DefaultPrompt: defPrompt, URL: c.url.String(), Context: c})
			return def(call)
		}
	}
	_ = w.Set("alert", newFn(vm, "alert", dialog("alert", func(*js.Call) (js.Value, error) { return js.Undefined, nil })))
	_ = w.Set("confirm", newFn(vm, "confirm", dialog("confirm", func(*js.Call) (js.Value, error) { return js.Bool(c.page.dialogAccept()), nil })))
	_ = w.Set("prompt", newFn(vm, "prompt", dialog("prompt", func(call *js.Call) (js.Value, error) {
		if !c.page.dialogAccept() {
			return js.Null, nil
		}
		if t := c.page.dialogPromptText(); t != "" {
			return js.Str(t), nil
		}
		if call.Len() > 1 {
			return call.Args()[1], nil
		}
		return js.Str(""), nil
	})))
	_ = w.Set("print", newFn(vm, "print", func(*js.Call) (js.Value, error) { return js.Undefined, nil }))
	_ = w.Set("open", newFn(vm, "open", func(call *js.Call) (js.Value, error) {
		u := call.String(0)
		if call.Arg(0).IsUndefined() {
			u = "about:blank"
		}
		if r, err := c.resolve(u); err == nil {
			c.page.emit(WindowOpenEvent{URL: r.String()})
		}
		return js.Null, nil
	}))
	for _, name := range []string{"close", "focus", "blur", "moveTo",
		"moveBy", "resizeTo", "resizeBy", "captureEvents", "releaseEvents"} {
		required := 0
		switch name {
		case "moveTo", "moveBy", "resizeTo", "resizeBy":
			required = 2
		}
		_ = w.Set(name, newFn(vm, "", func(call *js.Call) (js.Value, error) {
			if !c.windowThis(call.This()) {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			if call.Len() < required {
				return js.Undefined, js.TypeError("Failed to execute '%s' on 'Window': %d arguments required, but only %d present.", name, required, call.Len())
			}
			return js.Undefined, nil
		}))
	}
	c.installWindowScroll(w, rw) // scroll.go
	_ = w.Set("stop", newFn(vm, "stop", func(*js.Call) (js.Value, error) {
		c.stopLoading() // navigation.go
		return js.Undefined, nil
	}))
	_ = w.Set("postMessage", newFn(vm, "postMessage", func(call *js.Call) (js.Value, error) {
		data := call.Arg(0)
		var ports js.Value = vm.NewArray().Value()
		// polyfill.js: structured serialization with the transfer list.
		if prep, ok := assertFunction(jsGet(c.native, "prepareWindowMessage")); ok {
			r, err := prep(js.Undefined, call.Args()...)
			if err != nil {
				return js.Undefined, err
			}
			o := toObj(r)
			data, ports = jsGet(o, "data"), jsGet(o, "ports")
		}
		origin := c.origin()
		c.addTimer(newFn(vm, "", func(*js.Call) (js.Value, error) {
			ev := c.newEventObject("MessageEvent", "message", false, false)
			c.setEventField(ev, "data", data)
			c.setEventField(ev, "origin", origin)
			c.setEventField(ev, "source", w)
			c.setEventField(ev, "ports", ports)
			c.dispatch(w, ev)
			return js.Undefined, nil
		}), 0, false, nil)
		return js.Undefined, nil
	}))
	_ = w.Set("getComputedStyle", newFn(vm, "getComputedStyle", func(call *js.Call) (js.Value, error) {
		n := c.nodeArg(call.Arg(0))
		if n == nil || n.Type != html.ElementNode {
			return js.Undefined, js.TypeError("Failed to execute 'getComputedStyle' on 'Window': parameter 1 is not of type 'Element'.")
		}
		return c.computedStyle(n), nil
	}))
	_ = w.Set("matchMedia", newFn(vm, "matchMedia", func(call *js.Call) (js.Value, error) {
		q := call.String(0)
		return c.mediaQueryList(q), nil
	}))
	_ = w.Set("reportError", newFn(vm, "reportError", func(call *js.Call) (js.Value, error) {
		c.reportErrorValue(call.Arg(0)) // js_events.go
		return js.Undefined, nil
	}))

	c.installConsole()
	c.installPerformance()
	c.installFrameWindow()
}

// defineReplaceable defines the global object w's [Replaceable] readonly
// attribute name: get answers until a script assigns it, and assigning
// replaces the accessor with a data property (WebIDL).
func (c *Context) defineReplaceable(w *js.Object, name string, get func() js.Value) {
	vm := c.realm
	_ = defineAccessorProp(w, name, newFn(vm, "", func(call *js.Call) (js.Value, error) {
		if !c.windowThis(call.This()) {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		return get(), nil
	}),
		newFn(vm, "", func(call *js.Call) (js.Value, error) {
			if !c.windowThis(call.This()) {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			return js.Undefined, defineData(w, name, call.Arg(0), true, true, true)
		}), true, true)
}

// windowThis reports whether this is a receiver of the members of c's
// Window: its global object (undefined and null stand for it), or a
// WindowProxy of it.
func (c *Context) windowThis(this js.Value) bool {
	if isNullish(this) {
		return true
	}
	o, ok := asObj(this)
	if !ok {
		return false
	}
	if o == c.window {
		return true
	}
	if c.page != nil {
		if f := c.page.proxyFrames[o]; f != nil && f.ctx == c {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Location

func (c *Context) installLocation() {
	vm := c.realm
	cl := c.defineClass("Location", nil, nil)
	loc := cl.instance()
	c.location = loc
	// locationNavigate is "Location-object navigate": until the document
	// is completely loaded, it replaces the current entry.
	locationNavigate := func(req *navRequest) {
		if !(c.readyState == "complete" && c.firingLoad == 0) {
			req.replace = true
		}
		c.requestNavigation(req)
	}
	navigateTo := func(raw string, replace bool) {
		// Relative to the calling script's document (entry settings).
		entry := c.incumbent()
		if entry.disposed {
			return // called by a function whose realm is gone (frames.go)
		}
		u, err := entry.resolveNav(raw)
		if err != nil {
			c.throwDOM("SyntaxError", "'"+raw+"' is not a valid URL.")
		}
		locationNavigate(&navRequest{url: u, method: http.MethodGet, referrer: entry.navigationReferrer(nil), replace: replace, histIndex: -1,
			initiator: entry, emptyFragment: u.Fragment == "" && strings.HasSuffix(strings.TrimSpace(raw), "#")})
	}
	def := func(name string, get func() string, set func(v string)) {
		var s js.Value
		if set != nil {
			s = newFn(vm, "", func(call *js.Call) (js.Value, error) { set(call.String(0)); return js.Undefined, nil })
		}
		_ = defineAccessorProp(loc, name, newFn(vm, "", func(*js.Call) (js.Value, error) { return js.Str(get()), nil }), s, false, true)
	}
	def("href", c.href, func(v string) { navigateTo(v, false) })
	def("origin", func() string { return urlOrigin(c.url) }, nil)
	for _, part := range []string{"protocol", "host", "hostname", "port", "pathname", "search"} {
		part := part
		def(part, func() string {
			if c.url.Scheme == "about" && part == "pathname" {
				return c.url.Opaque
			}
			return urlPart(c.url, part)
		}, func(v string) {
			// The setters run the URL parser with a state override on a
			// copy of the URL; an invalid scheme throws, other failures
			// leave the component as it was.
			w, err := whatwgParse(c.url.String(), nil)
			if err != nil {
				u := *c.url
				setURLPart(&u, part, v)
				navigateTo(u.String(), false)
				return
			}
			if part == "protocol" {
				if w.parse(v+":", nil, stSchemeStart) != nil {
					c.throwDOM("SyntaxError", "Failed to set the 'protocol' property on 'Location': '"+v+"' is an invalid protocol.")
				}
				if w.scheme != "http" && w.scheme != "https" {
					return
				}
			} else {
				w.set(part, v, false)
			}
			navigateTo(w.String(), false)
		})
	}
	def("hash", func() string { return urlPart(c.url, "hash") }, func(v string) {
		u := *c.url
		v = strings.TrimPrefix(v, "#")
		u.Fragment = v
		u.RawFragment = ""
		if v == c.url.Fragment {
			return // an unchanged fragment ("" also when there is none) is no navigation at all
		}
		// An empty fragment ("#") is still a fragment navigation; Go's URL
		// type can't hold it, so the request says so (navigation.go).
		locationNavigate(&navRequest{url: &u, method: http.MethodGet, histIndex: -1, initiator: c.incumbent(), emptyFragment: v == ""})
	})
	method := func(name string, length int, fn func(call *js.Call) (js.Value, error)) {
		_ = defineData(loc, name, newFnN(vm, name, length, fn), false, false, true)
	}
	method("assign", 1, func(call *js.Call) (js.Value, error) {
		if v, ok := c.forwardThis(call, "assign"); ok { // another window's Location
			return v, nil
		}
		navigateTo(call.String(0), false)
		return js.Undefined, nil
	})
	method("replace", 1, func(call *js.Call) (js.Value, error) {
		if v, ok := c.forwardThis(call, "replace"); ok {
			return v, nil
		}
		navigateTo(call.String(0), true)
		return js.Undefined, nil
	})
	method("reload", 0, func(call *js.Call) (js.Value, error) {
		if v, ok := c.forwardThis(call, "reload"); ok {
			return v, nil
		}
		u := *c.url
		c.requestNavigation(&navRequest{url: &u, method: http.MethodGet, replace: true, reload: true, histIndex: -1,
			initiator: c.incumbent(), emptyFragment: c.emptyFragment})
		return js.Undefined, nil
	})
	method("toString", 0, func(call *js.Call) (js.Value, error) { return js.Str(c.url.String()), nil })
	// valueOf is Object.prototype.valueOf, and @@toPrimitive undefined
	// (HTML's Location object setup).
	if op, err := vm.RunBuiltin("", `Object.prototype.valueOf`); err == nil {
		_ = defineData(loc, "valueOf", op, false, false, false)
	}
	if tp, err := vm.RunBuiltin("", `Symbol.toPrimitive`); err == nil {
		_ = loc.DefineValue(c.rt.SymbolAtom(tp), js.Undefined, 0)
	}
	// ancestorOrigins: a DOMStringList of the origins of the containing
	// browsing contexts (none: frames show their own in theirs).
	var anc js.Value
	_ = defineAccessorProp(loc, "ancestorOrigins", newFn(vm, "", func(*js.Call) (js.Value, error) {
		if anc.IsUndefined() {
			mk, _ := assertFunction(jsGet(c.native, "stringList"))
			if mk == nil {
				return js.Undefined, nil
			}
			v, err := mk(js.Undefined, newArray(vm, nil).Value())
			if err != nil {
				return js.Undefined, err
			}
			anc = v
		}
		return anc, nil
	}), js.Undefined, false, true)
}

// ---------------------------------------------------------------------------
// History

func (c *Context) installHistory() {
	cl := c.defineClass("History", nil, nil)
	h := cl.instance()
	c.history = h
	c.historyState = js.Null
	cl.getter("length", func(js.Value) (js.Value, error) {
		if !c.fullyActive() {
			return js.Undefined, js.DOMException("SecurityError", "Failed to read the 'length' property from 'History': May not use a History object associated with a Document that is not fully active")
		}
		return js.Int(int64(len(c.histFor().entries))), nil
	})
	cl.getter("state", func(js.Value) (js.Value, error) { return c.historyState, nil })
	cl.accessor("scrollRestoration", func(js.Value) (js.Value, error) { return js.Str(c.scrollRestoration), nil },
		func(_ js.Value, v js.Value) error {
			if s := toStr(v); s == "auto" || s == "manual" {
				c.scrollRestoration = s
			}
			return nil
		})
	// navigation.go: the URL rules, the navigate event and the entries.
	cl.method("pushState", func(call *js.Call) (js.Value, error) { c.pushOrReplaceState(call, false); return js.Undefined, nil })
	cl.method("replaceState", func(call *js.Call) (js.Value, error) { c.pushOrReplaceState(call, true); return js.Undefined, nil })
	// Traversal is synchronous: same-document entries are current (and
	// popstate fired) when the call returns, other documents start loading.
	traverse := func(name string, delta int) {
		if !c.fullyActive() {
			c.throwDOM("SecurityError", "Failed to execute '"+name+"' on 'History': May not use a History object associated with a Document that is not fully active")
		}
		c.historyGo(delta)
	}
	cl.method("back", func(call *js.Call) (js.Value, error) { traverse("back", -1); return js.Undefined, nil })
	cl.method("forward", func(call *js.Call) (js.Value, error) { traverse("forward", 1); return js.Undefined, nil })
	cl.method("go", func(call *js.Call) (js.Value, error) {
		traverse("go", int(toInt(call.Arg(0))))
		return js.Undefined, nil
	})
}

// ---------------------------------------------------------------------------
// Navigator and screen

func (c *Context) installNavigator() *js.Object {
	vm := c.realm
	cl := c.defineClass("Navigator", nil, nil)
	nav := cl.instance()
	prof := c.page.profile() // one coherent identity, derived from the user agent
	ua := prof.UserAgent
	appVersion := strings.TrimPrefix(ua, "Mozilla/")
	props := map[string]any{
		"userAgent": ua, "appVersion": appVersion, "appName": "Netscape", "appCodeName": "Mozilla",
		"product": "Gecko", "productSub": "20030107", "vendor": prof.Vendor, "vendorSub": "",
		"platform": prof.Platform, "language": prof.Languages[0], "cookieEnabled": true, "onLine": true,
		"webdriver": false, "hardwareConcurrency": prof.HardwareConcurrency, "maxTouchPoints": prof.MaxTouchPoints,
		"doNotTrack": nil, "pdfViewerEnabled": false, "deviceMemory": prof.DeviceMemory,
	}
	if prof.DeviceMemory == 0 { // Safari and Firefox have no navigator.deviceMemory
		delete(props, "deviceMemory")
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := props[k]
		cl.getter(k, func(js.Value) (js.Value, error) {
			if v == nil {
				return js.Null, nil
			}
			return toValue(vm, v), nil
		})
	}
	langList := make([]any, len(prof.Languages))
	for i, l := range prof.Languages {
		langList[i] = l
	}
	langs := toValue(vm, langList).Object()
	freeze(vm, langs.Value())
	cl.getter("languages", func(js.Value) (js.Value, error) { return langs.Value(), nil })
	c.installUAData(cl, prof)
	cl.method("javaEnabled", func(*js.Call) (js.Value, error) { return js.Bool(false), nil })
	cl.method("sendBeacon", func(call *js.Call) (js.Value, error) {
		u, err := c.resolve(call.String(0))
		if err != nil {
			return js.Undefined, js.TypeError("Failed to execute 'sendBeacon' on 'Navigator': Invalid URL")
		}
		body := []byte{}
		if d := call.Arg(1); !isNullish(d) {
			body = []byte(toStr(d))
		}
		p := c.page
		go func() {
			_, _ = p.doRequest(context.Background(), resourceRequest{url: u, method: http.MethodPost, body: body, typ: "Ping",
				headers: http.Header{"Content-Type": {"text/plain;charset=UTF-8"}}})
		}()
		return js.Bool(true), nil
	})
	c.navigator = nav
	return nav
}

func (c *Context) installScreen() *js.Object {
	vm := c.realm
	cl := c.defineClass("Screen", c.classes["EventTarget"], nil)
	s := cl.instance()
	// A screen larger than the window, as on a real desktop (see Profile).
	prof := c.page.profile()
	sw, sh := float64(prof.ScreenWidth), float64(prof.ScreenHeight)
	for k, v := range map[string]float64{"width": sw, "height": sh, "availWidth": sw,
		"availHeight": sh - float64(prof.AvailTop+prof.AvailBottom), "availLeft": 0, "availTop": float64(prof.AvailTop),
		"colorDepth": float64(prof.ColorDepth), "pixelDepth": float64(prof.ColorDepth)} {
		v := v
		cl.getter(k, func(js.Value) (js.Value, error) { return js.Number(v), nil })
	}
	orient, _ := vm.RunBuiltin("", `({type: "landscape-primary", angle: 0, addEventListener(){}, removeEventListener(){}, lock(){ return Promise.resolve() }, unlock(){}})`)
	cl.getter("orientation", func(js.Value) (js.Value, error) { return orient, nil })
	cl.getter("isExtended", func(js.Value) (js.Value, error) { return js.Bool(false), nil }) // one screen
	c.defineHandlerProps(cl.proto, []string{"change"})
	return s
}

// ---------------------------------------------------------------------------
// Storage

type storageMap struct {
	c    *Context
	area *storageArea
	kind string
}

var storageMethods = map[string]bool{"getItem": true, "setItem": true, "removeItem": true, "clear": true, "key": true, "length": true}

func (s *storageMap) Get(key string) js.Value {
	if storageMethods[key] {
		return js.Undefined
	}
	if v, ok := s.area.get(key); ok {
		return js.Str(v)
	}
	return js.Undefined
}
func (s *storageMap) Set(key string, val js.Value) bool {
	if storageMethods[key] {
		return false
	}
	s.c.storageSet(s, key, toStr(val))
	return true
}
func (s *storageMap) Has(key string) bool {
	_, ok := s.area.get(key)
	return ok && !storageMethods[key]
}
func (s *storageMap) Delete(key string) bool {
	s.c.storageRemove(s, key)
	return true
}
func (s *storageMap) Keys() []string { return s.area.list() }

func (c *Context) storageObject(area *storageArea, kind string) *js.Object {
	sm := &storageMap{c: c, area: area, kind: kind}
	o := c.newDynamic(dynKindStorage, sm, c.classes["Storage"].proto)
	c.storages[o] = sm
	return o
}

func (c *Context) storageSet(s *storageMap, k, v string) {
	if storageQuotaExceeded(s.area, k, v) {
		c.throwDOM("QuotaExceededError", "Failed to execute 'setItem' on 'Storage': Setting the value of '"+k+"' exceeded the quota.")
	}
	old, had := s.area.get(k)
	s.area.set(k, v)
	if !had || old != v {
		c.storageEvent(s, k, old, had, &v)
	}
}

func (c *Context) storageRemove(s *storageMap, k string) {
	old, had := s.area.get(k)
	if !had {
		return
	}
	s.area.remove(k)
	c.storageEvent(s, k, old, had, nil)
}

// storageEvent notifies other pages sharing the area (same origin).
func (c *Context) storageEvent(s *storageMap, key, old string, had bool, nv *string) {
	if s.kind != "local" {
		return
	}
	for _, p := range c.page.b.Pages() {
		if p == c.page {
			continue
		}
		origin := c.origin()
		url := c.url.String()
		p.post(func() {
			oc := p.ctx
			if oc == nil || oc.disposed || oc.realm == nil || oc.origin() != origin {
				return
			}
			ev := oc.newEventObject("StorageEvent", "storage", false, false)
			oc.setEventField(ev, "key", key)
			if had {
				oc.setEventField(ev, "oldValue", old)
			}
			if nv != nil {
				oc.setEventField(ev, "newValue", *nv)
			}
			oc.setEventField(ev, "url", url)
			oc.dispatch(oc.window, ev)
		})
	}
}

func (c *Context) installStorage() {
	cl := c.defineClass("Storage", nil, nil)
	get := func(this js.Value) *storageMap {
		o, _ := asObj(this)
		if s := c.storages[o]; s != nil {
			return s
		}
		c.throwType("Illegal invocation")
		return nil
	}
	cl.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(get(this).area.list()))), nil })
	cl.method("getItem", func(call *js.Call) (js.Value, error) {
		v, ok := get(call.This()).area.get(call.String(0))
		return c.strOrNull(v, ok), nil
	})
	cl.method("setItem", func(call *js.Call) (js.Value, error) {
		c.storageSet(get(call.This()), call.String(0), call.String(1))
		return js.Undefined, nil
	})
	cl.method("removeItem", func(call *js.Call) (js.Value, error) {
		c.storageRemove(get(call.This()), call.String(0))
		return js.Undefined, nil
	})
	cl.method("clear", func(call *js.Call) (js.Value, error) {
		get(call.This()).area.clear()
		return js.Undefined, nil
	})
	cl.method("key", func(call *js.Call) (js.Value, error) {
		keys := get(call.This()).area.list()
		i := int(toInt(call.Arg(0)))
		if i < 0 || i >= len(keys) {
			return js.Null, nil
		}
		return js.Str(keys[i]), nil
	})
}

// ---------------------------------------------------------------------------
// Console

func (c *Context) installConsole() {
	vm := c.realm
	console := vm.NewObject()
	counts := map[string]int{}
	timers := map[string]time.Time{}
	group := 0
	emit := func(level string, args []js.Value) {
		text := c.formatConsole(args)
		if group > 0 {
			text = strings.Repeat("  ", group) + text
		}
		c.page.emit(ConsoleEvent{Context: c, Level: level, Args: args, Text: text, Time: time.Now()})
	}
	for _, lv := range []struct{ name, level string }{
		{"log", "log"}, {"info", "info"}, {"warn", "warning"}, {"error", "error"}, {"debug", "debug"},
		{"trace", "trace"}, {"dir", "dir"}, {"dirxml", "dirxml"}, {"table", "table"},
	} {
		lv := lv
		_ = console.Set(lv.name, newFn(vm, "", func(call *js.Call) (js.Value, error) {
			emit(lv.level, call.Args())
			return js.Undefined, nil
		}))
	}
	_ = console.Set("assert", newFn(vm, "assert", func(call *js.Call) (js.Value, error) {
		if !call.Bool(0) {
			args := append([]js.Value{js.Str("Assertion failed:")}, call.Args()[min(1, call.Len()):]...)
			emit("assert", args)
		}
		return js.Undefined, nil
	}))
	// Groups and clear are reported with the types Chrome's DevTools
	// protocol gives them (startGroup, startGroupCollapsed, endGroup,
	// clear), for a console to nest messages and clear itself.
	for _, g := range []struct{ name, level string }{{"group", "startGroup"}, {"groupCollapsed", "startGroupCollapsed"}} {
		g := g
		_ = console.Set(g.name, newFn(vm, g.name, func(call *js.Call) (js.Value, error) {
			args := call.Args()
			if len(args) == 0 {
				args = []js.Value{js.Str("console." + g.name)}
			}
			emit(g.level, args)
			group++
			return js.Undefined, nil
		}))
	}
	_ = console.Set("groupEnd", newFn(vm, "groupEnd", func(call *js.Call) (js.Value, error) {
		if group > 0 {
			group--
			emit("endGroup", nil)
		}
		return js.Undefined, nil
	}))
	_ = console.Set("clear", newFn(vm, "clear", func(call *js.Call) (js.Value, error) {
		group = 0
		emit("clear", nil)
		return js.Undefined, nil
	}))
	label := func(call *js.Call) string {
		if call.Arg(0).IsUndefined() {
			return "default"
		}
		return call.String(0)
	}
	_ = console.Set("count", newFn(vm, "count", func(call *js.Call) (js.Value, error) {
		l := label(call)
		counts[l]++
		emit("count", []js.Value{js.Str(fmt.Sprintf("%s: %d", l, counts[l]))})
		return js.Undefined, nil
	}))
	_ = console.Set("countReset", newFn(vm, "countReset", func(call *js.Call) (js.Value, error) { delete(counts, label(call)); return js.Undefined, nil }))
	_ = console.Set("time", newFn(vm, "time", func(call *js.Call) (js.Value, error) { timers[label(call)] = time.Now(); return js.Undefined, nil }))
	timeLog := func(end bool) func(*js.Call) (js.Value, error) {
		return func(call *js.Call) (js.Value, error) {
			l := label(call)
			if t, ok := timers[l]; ok {
				emit("timeEnd", []js.Value{js.Str(fmt.Sprintf("%s: %.3f ms", l, float64(time.Since(t).Microseconds())/1000))})
				if end {
					delete(timers, l)
				}
			}
			return js.Undefined, nil
		}
	}
	_ = console.Set("timeEnd", newFn(vm, "timeEnd", timeLog(true)))
	_ = console.Set("timeLog", newFn(vm, "timeLog", timeLog(false)))
	_ = console.Set("timeStamp", newFn(vm, "timeStamp", func(*js.Call) (js.Value, error) { return js.Undefined, nil }))
	_ = console.Set("profile", newFn(vm, "profile", func(*js.Call) (js.Value, error) { return js.Undefined, nil }))
	_ = console.Set("profileEnd", newFn(vm, "profileEnd", func(*js.Call) (js.Value, error) { return js.Undefined, nil }))
	_ = defineData(c.window, "console", console.Value(), true, true, false)
}

// formatConsole renders console arguments roughly like browsers do.
func (c *Context) formatConsole(args []js.Value) string {
	if len(args) == 0 {
		return ""
	}
	var parts []string
	start := 0
	if s, ok := args[0].AsString(); ok && strings.Contains(s, "%") && len(args) > 1 {
		var sb strings.Builder
		ai := 1
		for i := 0; i < len(s); i++ {
			if s[i] == '%' && i+1 < len(s) {
				switch s[i+1] {
				case 's', 'd', 'i', 'f', 'o', 'O', 'c':
					if ai < len(args) {
						switch s[i+1] {
						case 'c':
						case 'd', 'i':
							if n := consoleNumber(args[ai]); n != n || math.IsInf(n, 0) {
								sb.WriteString(formatNumber(n))
							} else {
								sb.WriteString(strconv.FormatFloat(math.Trunc(n), 'f', -1, 64))
							}
						case 'f':
							sb.WriteString(formatNumber(consoleNumber(args[ai])))
						default:
							sb.WriteString(c.FormatValue(args[ai], 1))
						}
						ai++
						i++
						continue
					}
				case '%':
					sb.WriteByte('%')
					i++
					continue
				}
			}
			sb.WriteByte(s[i])
		}
		parts = append(parts, sb.String())
		start = ai
	}
	for _, a := range args[start:] {
		if s, ok := a.AsString(); ok {
			parts = append(parts, s)
			continue
		}
		parts = append(parts, c.FormatValue(a, 2))
	}
	return strings.Join(parts, " ")
}

// consoleNumber converts a %d/%i/%f argument without running script: an
// object is NaN rather than its valueOf.
func consoleNumber(v js.Value) float64 {
	if _, ok := asObj(v); ok {
		return math.NaN()
	}
	return toNum(v)
}

// FormatValue renders a value for logs (depth limits nesting). It runs no
// page script (no getter, Proxy trap, toString or valueOf), so logging a
// value is invisible to the page, as it is in Chrome.
func (c *Context) FormatValue(v js.Value, depth int) string {
	switch {
	case v.IsUndefined():
		return "undefined"
	case v.IsNull():
		return "null"
	}
	o, ok := asObj(v)
	if !ok {
		if s, ok := v.AsString(); ok {
			if depth < 2 {
				return strconv.Quote(s)
			}
			return s
		}
		return toStr(v)
	}
	if n := c.nodeOfObj(o); n != nil {
		switch n.Type {
		case html.ElementNode:
			s := "<" + n.Data
			if id := attr(n, "id"); id != "" {
				s += ` id="` + id + `"`
			}
			if cl := attr(n, "class"); cl != "" {
				s += ` class="` + cl + `"`
			}
			return s + ">"
		case html.TextNode:
			return "#text " + strconv.Quote(n.Data)
		}
		return nodeName(n)
	}
	if o.IsCallable() {
		if name, acc, ok := o.PeekOwn("name"); ok && !acc {
			if s, ok := name.AsString(); ok && s != "" {
				return "ƒ " + s + "()"
			}
		}
		return "ƒ ()"
	}
	if target, _, ok := o.ProxyTarget(); ok {
		if target == nil {
			return "Proxy"
		}
		return "Proxy(" + target.ConstructorName() + ")"
	}
	n, _ := o.PeekLength()
	switch o.ClassName() {
	case "Error":
		return o.ErrorDescription()
	case "Date":
		t, _ := o.DateValue()
		return o.Runtime().DateString(t)
	case "RegExp":
		src, flags, _ := o.RegExpSource()
		return "/" + src + "/" + flags
	case "Promise":
		return "Promise"
	case "Map", "Set":
		return fmt.Sprintf("%s(%d)", o.ClassName(), n)
	}
	field := func(key string) string {
		v, acc, ok := o.PeekOwn(key)
		switch {
		case !ok:
			return "empty"
		case acc:
			return "(...)"
		}
		return c.FormatValue(v, depth-1)
	}
	if o.ClassName() == "Array" {
		if depth <= 0 {
			return "[...]"
		}
		items := make([]string, 0, min(n, 100))
		for i := 0; i < n && i < 100; i++ {
			items = append(items, field(strconv.Itoa(i)))
		}
		if n > 100 {
			items = append(items, fmt.Sprintf("... %d more", n-100))
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	if depth <= 0 {
		return "{...}"
	}
	keys := o.PeekKeys()
	items := make([]string, 0, len(keys))
	for i, k := range keys {
		if i >= 50 {
			items = append(items, "...")
			break
		}
		items = append(items, k+": "+field(k))
	}
	return "{" + strings.Join(items, ", ") + "}"
}

// ---------------------------------------------------------------------------
// Performance, matchMedia

func (c *Context) installPerformance() {
	vm := c.realm
	et := c.classes["EventTarget"]
	cl := c.defineClass("Performance", et, nil)
	perf := cl.instance()
	origin := float64(c.timeOrigin.UnixMicro()/100) / 10 // coarsened like now()
	cl.method("now", func(*js.Call) (js.Value, error) { return js.Number(c.now()), nil })
	cl.getter("timeOrigin", func(js.Value) (js.Value, error) { return js.Number(origin), nil })
	cl.getter("interactionCount", func(js.Value) (js.Value, error) { return js.Int(int64(c.interactions)), nil }) // Event Timing
	cl.method("toJSON", func(*js.Call) (js.Value, error) {
		o := vm.NewObject()
		_ = o.Set("timeOrigin", js.Number(origin))
		return o.Value(), nil
	})
	c.defineReplaceable(c.window, "performance", func() js.Value { return perf.Value() })
	c.performance = perf
}

func (c *Context) mediaQueryList(q string) js.Value {
	vm := c.realm
	matches := c.evalMediaQuery(q)
	o := vm.NewObject()
	_ = o.Set("media", js.Str(q))
	_ = o.Set("matches", js.Bool(matches))
	_ = o.Set("onchange", js.Null)
	noop := func(*js.Call) (js.Value, error) { return js.Undefined, nil }
	for _, m := range []string{"addListener", "removeListener", "addEventListener", "removeEventListener"} {
		_ = o.Set(m, newFn(vm, "", noop))
	}
	_ = o.Set("dispatchEvent", newFn(vm, "dispatchEvent", func(*js.Call) (js.Value, error) { return js.Bool(true), nil }))
	return o.Value()
}

// evalMediaQuery evaluates simple media queries against the viewport.
func (c *Context) evalMediaQuery(q string) bool {
	vw, vh := c.viewport()
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" || q == "all" || q == "screen" {
		return true
	}
	for _, alt := range strings.Split(q, ",") {
		ok := true
		for _, part := range strings.Split(alt, " and ") {
			part = strings.TrimSpace(part)
			neg := false
			if strings.HasPrefix(part, "not ") {
				neg = true
				part = strings.TrimSpace(part[4:])
			}
			part = strings.TrimPrefix(part, "only ")
			res := true
			switch {
			case part == "screen" || part == "all":
			case part == "print" || part == "speech":
				res = false
			case strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")"):
				res = c.mediaFeature(strings.Trim(part, "()"), vw, vh)
			}
			if neg {
				res = !res
			}
			ok = ok && res
		}
		if ok {
			return true
		}
	}
	return false
}

func (c *Context) mediaFeature(f string, vw, vh float64) bool {
	name, val, _ := strings.Cut(f, ":")
	name, val = strings.TrimSpace(name), strings.TrimSpace(val)
	px := func(s string) float64 {
		s = strings.TrimSpace(s)
		mult := 1.0
		switch {
		case strings.HasSuffix(s, "px"):
			s = strings.TrimSuffix(s, "px")
		case strings.HasSuffix(s, "em"), strings.HasSuffix(s, "rem"):
			s = strings.TrimSuffix(strings.TrimSuffix(s, "rem"), "em")
			mult = 16
		}
		v, _ := strconv.ParseFloat(s, 64)
		return v * mult
	}
	switch name {
	case "min-width":
		return vw >= px(val)
	case "max-width":
		return vw <= px(val)
	case "min-height":
		return vh >= px(val)
	case "max-height":
		return vh <= px(val)
	case "width":
		return vw == px(val)
	case "orientation":
		if vw >= vh {
			return val == "landscape"
		}
		return val == "portrait"
	case "prefers-color-scheme":
		_, scheme := c.cssMFeatureValue(name)
		return val == scheme
	case "prefers-reduced-motion":
		return val == "no-preference"
	case "hover", "any-hover":
		return val == "hover" || val == ""
	case "pointer", "any-pointer":
		return val == "fine" || val == ""
	case "display-mode":
		return val == "browser"
	case "color":
		return true
	case "forced-colors":
		return val == "none"
	case "prefers-contrast":
		return val == "no-preference"
	}
	return false
}

// ---------------------------------------------------------------------------
// Cookies

func (c *Context) getCookie() string {
	if c.url.Scheme != "http" && c.url.Scheme != "https" {
		return ""
	}
	if j := c.page.b.Jar(); j != nil {
		return j.header(c.url, false)
	}
	jar := c.page.b.client.Jar // a custom client's
	if jar == nil {
		return ""
	}
	var parts []string
	for _, ck := range jar.Cookies(c.url) {
		if c.page.b.isHTTPOnly(c.url, ck.Name) {
			continue
		}
		parts = append(parts, ck.Name+"="+ck.Value)
	}
	return strings.Join(parts, "; ")
}

func (c *Context) setCookie(s string) {
	if c.url.Scheme != "http" && c.url.Scheme != "https" {
		return
	}
	if j := c.page.b.Jar(); j != nil {
		j.SetCookieString(c.url, s, false)
		return
	}
	jar := c.page.b.client.Jar // a custom client's
	if jar == nil {
		return
	}
	// Whitespace around the name and the value is not part of them.
	if first, rest, ok := strings.Cut(s, ";"); true {
		if name, val, hasEq := strings.Cut(first, "="); hasEq {
			first = strings.TrimSpace(name) + "=" + strings.TrimSpace(val)
		}
		if ok {
			s = first + ";" + rest
		} else {
			s = first
		}
	}
	resp := http.Response{Header: http.Header{"Set-Cookie": {s}}}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		// Nameless cookies ("value" or "=value") are valid for document.cookie:
		// parse their attributes (Max-Age=0 deletes them) under a placeholder name.
		first, rest, hasRest := strings.Cut(s, ";")
		v := strings.TrimSpace(first)
		if strings.HasPrefix(v, "=") || !strings.Contains(v, "=") {
			v = strings.TrimSpace(strings.TrimPrefix(v, "="))
			if hasRest {
				rest = ";" + rest
			}
			r := http.Response{Header: http.Header{"Set-Cookie": {"x=" + v + rest}}}
			if cs := r.Cookies(); len(cs) == 1 && (v != "" || cs[0].MaxAge < 0 || (!cs[0].Expires.IsZero() && cs[0].Expires.Before(time.Now()))) {
				cs[0].Name = ""
				cookies = cs
			}
		}
	}
	var keep []*http.Cookie
	for _, ck := range cookies {
		if ck.HttpOnly {
			continue
		}
		keep = append(keep, ck)
	}
	jar.SetCookies(c.url, keep)
}

// ---------------------------------------------------------------------------

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

var _ = url.Parse
