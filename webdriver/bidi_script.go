package webdriver

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/js/parser"
)

type serOpts struct {
	maxDom int // < 0: unlimited (null)
	maxObj int // < 0: unlimited
	shadow string
}

var defaultSerOpts = serOpts{maxDom: 0, maxObj: -1, shadow: "none"}

func serializationOpts(r *bidiRequest) (serOpts, error) {
	o := defaultSerOpts
	if !r.has("serializationOptions") {
		return o, nil
	}
	return parseSerOpts(r.params["serializationOptions"])
}

func parseSerOpts(raw jsontext.Value) (serOpts, error) {
	o := defaultSerOpts
	var p struct {
		MaxDomDepth       *jsontext.Value
		MaxObjectDepth    *jsontext.Value
		IncludeShadowTree string
	}
	if err := json.Unmarshal(raw, &p, wire.Decode); err != nil {
		return o, errorf(errInvalidArgument, "serializationOptions: %v", jsonErrText(err))
	}
	depth := func(raw *jsontext.Value, def int) (int, error) {
		if raw == nil {
			return def, nil
		}
		if string(*raw) == "null" {
			return -1, nil
		}
		var n int
		if json.Unmarshal(*raw, &n, wire.Decode) != nil || n < 0 {
			return 0, errorf(errInvalidArgument, "serialization depths must be non-negative integers or null")
		}
		return n, nil
	}
	var err error
	if o.maxDom, err = depth(p.MaxDomDepth, 0); err != nil {
		return o, err
	}
	if o.maxObj, err = depth(p.MaxObjectDepth, -1); err != nil {
		return o, err
	}
	switch p.IncludeShadowTree {
	case "":
	case "none", "open", "all":
		o.shadow = p.IncludeShadowTree
	default:
		return o, errorf(errInvalidArgument, "includeShadowTree must be none, open or all")
	}
	return o, nil
}

func jsDepth(n int) js.Value {
	if n < 0 {
		return js.Null
	}
	return js.Int(int64(n))
}

// realmOf returns the realm of document c (and sandbox) of browsing
// context b, announcing a new sandbox realm. It runs on the page loop.
func (ss *Session) realmOf(c *browser.Context, sandbox string, b *bctx) *realm {
	ss.mu.Lock()
	r, created := ss.realmForLocked(c, sandbox, b)
	ss.mu.Unlock()
	ss.worldOf(r)
	if created {
		ss.emit("script.realmCreated", b.id, realmInfo(r, c.Origin()))
	}
	return r
}

// worldOf returns the world realm r's scripts run in, creating a sandbox's
// isolated world (on the page loop, without ss.mu: creating it emits page
// events).
func (ss *Session) worldOf(r *realm) *browser.Context {
	ss.mu.Lock()
	w := r.w
	ss.mu.Unlock()
	if w != nil {
		return w
	}
	w = r.c.IsolatedWorld(r.sandbox)
	if w == nil {
		w = r.c
	}
	ss.mu.Lock()
	r.w = w
	ss.mu.Unlock()
	return w
}

// realmOfWorld returns the realm of the world c (a document's main world or
// one of its isolated worlds).
func (ss *Session) realmOfWorld(c *browser.Context, b *bctx) *realm {
	return ss.realmOf(c.MainWorld(), c.WorldName(), b)
}

// sharedNode resolves a node's shared id in document c (any of its worlds).
func (ss *Session) sharedNode(c *browser.Context, id string) (*html.Node, error) {
	r := ss.lookup(id)
	if r == nil || r.gone || r.c != c.MainWorld() || r.c.Disposed() {
		return nil, errorf(errNoSuchNode, "no such node: %s", id)
	}
	return r.n, nil
}

// nodeRef resolves a SharedReference parameter in document c.
func (ss *Session) nodeRef(c *browser.Context, raw jsontext.Value) (*html.Node, error) {
	var ref struct{ SharedID string }
	if err := json.Unmarshal(raw, &ref, wire.Decode); err != nil || ref.SharedID == "" {
		return nil, errorf(errInvalidArgument, "expected a node reference ({sharedId})")
	}
	return ss.sharedNode(c, ref.SharedID)
}

// channelFn makes the function a channel argument stands for: calling it
// sends script.message.
func (ss *Session) channelFn(c *browser.Context, re *realm, spec string) (js.Value, error) {
	var ch struct {
		Channel              string
		SerializationOptions jsontext.Value
		Ownership            string
	}
	if err := json.Unmarshal([]byte(spec), &ch, wire.Decode); err != nil || ch.Channel == "" {
		return js.Undefined, errorf(errInvalidArgument, "a channel value needs a channel id")
	}
	o := defaultSerOpts
	if len(ch.SerializationOptions) > 0 && string(ch.SerializationOptions) != "null" {
		var err error
		if o, err = parseSerOpts(ch.SerializationOptions); err != nil {
			return js.Undefined, err
		}
	}
	own := ch.Ownership
	if own == "" {
		own = "none"
	}
	return jsport.NewFn(c.VM(), "", func(call *js.Call) (js.Value, error) {
		data, err := ss.serialize(c, re, call.Arg(0), o, own)
		if err != nil {
			return js.Undefined, nil
		}
		ss.emit("script.message", re.ctx.id, map[string]any{
			"channel": ch.Channel,
			"data":    data,
			"source":  map[string]any{"realm": re.id, "context": re.ctx.id},
		})
		return js.Undefined, nil
	}), nil
}

// ---------------------------------------------------------------------------
// Targets

// target resolves a script target ({context, sandbox?} or {realm}) to its
// browsing context and sandbox; a realm target also gives the realm.
func (ss *Session) target(r *bidiRequest) (*bctx, string, *realm, error) {
	var t struct {
		Context *string
		Sandbox string
		Realm   *string
	}
	if err := r.decode("target", &t, true); err != nil {
		return nil, "", nil, err
	}
	switch {
	case t.Realm != nil:
		ss.mu.Lock()
		re := ss.bidi.realms[*t.Realm]
		ss.mu.Unlock()
		if re == nil || re.c.Disposed() {
			return nil, "", nil, errorf(errNoSuchFrame, "no such frame: realm %s not found", *t.Realm)
		}
		return re.ctx, re.sandbox, re, nil
	case t.Context != nil:
		b := ss.contextByID(*t.Context)
		if b == nil {
			return nil, "", nil, errorf(errNoSuchFrame, "no such frame: browsing context %s not found", *t.Context)
		}
		return b, t.Sandbox, nil, nil
	}
	return nil, "", nil, errorf(errInvalidArgument, "target needs a context or a realm")
}

// inRealm runs fn in the target's realm on the page loop.
func (ss *Session) inRealm(b *bctx, sandbox string, fixed *realm, fn func(c *browser.Context, re *realm) error) error {
	return ss.inCtx(b, func(c *browser.Context) error {
		if fixed != nil {
			if fixed.c != c || c.Disposed() {
				return errorf(errNoSuchFrame, "no such frame: the realm's document is gone")
			}
			return fn(ss.worldOf(fixed), fixed)
		}
		re := ss.realmOf(c, sandbox, b)
		return fn(re.w, re)
	})
}

// ---------------------------------------------------------------------------
// script.evaluate and script.callFunction

type evalResult struct {
	res map[string]any
	err error
}

func init() {
	bidiHandlers["script.evaluate"] = func(ss *Session, r *bidiRequest) (any, error) {
		expr, err := r.str("expression", true)
		if err != nil {
			return nil, err
		}
		return ss.runScript(r, func(c *browser.Context, re *realm) (js.Value, error) {
			return c.Evaluate(expr)
		})
	}
	bidiHandlers["script.callFunction"] = func(ss *Session, r *bidiRequest) (any, error) {
		decl, err := r.str("functionDeclaration", true)
		if err != nil {
			return nil, err
		}
		var args []jsontext.Value
		if err := r.decode("arguments", &args, false); err != nil {
			return nil, err
		}
		return ss.runScript(r, func(c *browser.Context, re *realm) (js.Value, error) {
			vals, err := ss.deserialize(c, re, args...)
			if err != nil {
				return js.Undefined, err
			}
			this := js.Undefined
			if r.has("this") {
				t, err := ss.deserialize(c, re, r.params["this"])
				if err != nil {
					return js.Undefined, err
				}
				this = t[0]
			}
			return c.CallFunction(decl, this, vals...)
		})
	}
	bidiHandlers["script.disown"] = func(ss *Session, r *bidiRequest) (any, error) {
		var handles []string
		if err := r.decode("handles", &handles, true); err != nil {
			return nil, err
		}
		b, sandbox, fixed, err := ss.target(r)
		if err != nil {
			return nil, err
		}
		return nil, ss.inRealm(b, sandbox, fixed, func(c *browser.Context, re *realm) error {
			ss.mu.Lock()
			defer ss.mu.Unlock()
			for _, h := range handles {
				delete(re.handles, h)
			}
			return nil
		})
	}
	bidiHandlers["script.getRealms"] = func(ss *Session, r *bidiRequest) (any, error) {
		var only *bctx
		if r.has("context") {
			b, err := ss.ctxArg(r, "context")
			if err != nil {
				return nil, err
			}
			only = b
		}
		typ, err := r.str("type", false)
		if err != nil {
			return nil, err
		}
		out := []any{}
		if typ != "" && typ != "window" {
			return map[string]any{"realms": out}, nil
		}
		ss.mu.Lock()
		var ctxs []*bctx
		for _, b := range ss.bidi.ctxOrder() {
			if !b.closed && (only == nil || b == only) {
				ctxs = append(ctxs, b)
			}
		}
		ss.mu.Unlock()
		for _, b := range ctxs {
			_ = ss.inCtx(b, func(c *browser.Context) error {
				ss.realmOf(c, "", b)
				ss.mu.Lock()
				defer ss.mu.Unlock()
				for k, re := range ss.bidi.byDoc {
					if k.c == c {
						out = append(out, realmInfo(re, c.Origin()))
					}
				}
				return nil
			})
		}
		return map[string]any{"realms": out}, nil
	}
	bidiHandlers["script.addPreloadScript"] = func(ss *Session, r *bidiRequest) (any, error) {
		p := &preloadScript{id: newID()}
		var err error
		if p.fn, err = r.str("functionDeclaration", true); err != nil {
			return nil, err
		}
		if err := r.decode("arguments", &p.args, false); err != nil {
			return nil, err
		}
		for _, a := range p.args {
			var x struct{ Type string }
			if json.Unmarshal(a, &x, wire.Decode) != nil || x.Type != "channel" {
				return nil, errorf(errInvalidArgument, "preload script arguments must be channels")
			}
		}
		if p.sandbox, err = r.str("sandbox", false); err != nil {
			return nil, err
		}
		var contexts, users []string
		if err := r.decode("contexts", &contexts, false); err != nil {
			return nil, err
		}
		if err := r.decode("userContexts", &users, false); err != nil {
			return nil, err
		}
		if r.has("contexts") && r.has("userContexts") {
			return nil, errorf(errInvalidArgument, "contexts and userContexts are exclusive")
		}
		if r.has("contexts") {
			if len(contexts) == 0 {
				return nil, errorf(errInvalidArgument, "contexts must not be empty")
			}
			p.contexts = map[string]bool{}
			for _, id := range contexts {
				b := ss.contextByID(id)
				if b == nil {
					return nil, errorf(errNoSuchFrame, "no such frame: %s", id)
				}
				if b.parent != nil {
					return nil, errorf(errInvalidArgument, "%s is not a top-level browsing context", id)
				}
				p.contexts[id] = true
			}
		}
		if r.has("userContexts") {
			if len(users) == 0 {
				return nil, errorf(errInvalidArgument, "userContexts must not be empty")
			}
			p.users = map[string]bool{}
			for _, u := range users {
				if ss.userContext(u) == nil {
					return nil, errorf(errNoSuchUserContext, "no such user context: %s", u)
				}
				p.users[u] = true
			}
		}
		// check that the function compiles
		ss.mu.Lock()
		ss.bidi.preloads = append(ss.bidi.preloads, p)
		ss.mu.Unlock()
		return map[string]any{"script": p.id}, nil
	}
	bidiHandlers["script.removePreloadScript"] = func(ss *Session, r *bidiRequest) (any, error) {
		id, err := r.str("script", true)
		if err != nil {
			return nil, err
		}
		ss.mu.Lock()
		defer ss.mu.Unlock()
		for i, p := range ss.bidi.preloads {
			if p.id == id {
				ss.bidi.preloads = append(ss.bidi.preloads[:i:i], ss.bidi.preloads[i+1:]...)
				return nil, nil
			}
		}
		return nil, errorf(errNoSuchScript, "no such script: %s", id)
	}
}

// runScript runs a script.evaluate or script.callFunction command.
func (ss *Session) runScript(r *bidiRequest, run func(c *browser.Context, re *realm) (js.Value, error)) (any, error) {
	b, sandbox, fixed, err := ss.target(r)
	if err != nil {
		return nil, err
	}
	var await bool
	if err := r.decode("awaitPromise", &await, true); err != nil {
		return nil, err
	}
	own, err := r.str("resultOwnership", false)
	if err != nil {
		return nil, err
	}
	if own == "" {
		own = "none"
	}
	if own != "none" && own != "root" {
		return nil, errorf(errInvalidArgument, "resultOwnership must be root or none")
	}
	o, err := serializationOpts(r)
	if err != nil {
		return nil, err
	}
	results := make(chan evalResult, 1)
	send := func(x evalResult) {
		select {
		case results <- x:
		default:
		}
	}
	var doc *browser.Context
	var re *realm
	err = ss.inRealm(b, sandbox, fixed, func(c *browser.Context, rr *realm) error {
		doc, re = c, rr
		success := func(v js.Value) evalResult {
			m, err := ss.serialize(c, re, v, o, own)
			if err != nil {
				return evalResult{err: err}
			}
			return evalResult{res: map[string]any{"type": "success", "result": m, "realm": re.id}}
		}
		v, err := run(c, re)
		if err != nil {
			var we *Error
			if errors.As(err, &we) {
				return err
			}
			send(ss.exceptionResult(c, re, err, own))
			return nil
		}
		if !await || !isThenable(v) {
			send(success(v))
			return nil
		}
		vm := c.VM()
		ok := jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
			send(success(call.Arg(0)))
			return js.Undefined, nil
		})
		fail := jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
			send(ss.exceptionResult(c, re, &rejection{call.Arg(0)}, own))
			return js.Undefined, nil
		})
		if _, err := c.CallFunction(`function (p, ok, fail) { try { Promise.resolve(p).then(ok, fail); } catch (e) { fail(e); } }`, js.Undefined, v, ok, fail); err != nil {
			send(ss.exceptionResult(c, re, err, own))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case x := <-results:
			return x.res, x.err
		case <-tick.C:
			if ss.isClosed() {
				return nil, errorf(errInvalidSessionID, "the session has ended")
			}
			gone := false
			err := b.ps.page.Do(func(*browser.Context) { gone = doc.Disposed() })
			if gone || errors.Is(err, browser.ErrPageClosed) {
				select {
				case x := <-results:
					return x.res, x.err
				default:
				}
				return nil, errorf(errUnknown, "Inspected target navigated or closed: the document was unloaded while awaiting the promise")
			}
		}
	}
}

// exceptionResult builds the exception result of a script that threw.
func (ss *Session) exceptionResult(c *browser.Context, re *realm, err error, own string) evalResult {
	var syn *parser.SyntaxError
	var intr *js.InterruptedError
	text := err.Error()
	exc := map[string]any{"type": "error"}
	line, col := 0, 0
	stack := []any{}
	val, isValue := exceptionValue(err)
	switch {
	case isValue:
		text = valueText(val)
		if m, serr := ss.serialize(c, re, val, defaultSerOpts, own); serr == nil {
			exc = m
		}
		if o := val.Object(); o != nil {
			if s := jsport.Get(o, "stack"); !s.IsUndefined() {
				stack = parseStack(jsport.ToStr(s))
				if len(stack) > 0 {
					f := stack[0].(map[string]any)
					line, col = f["lineNumber"].(int), f["columnNumber"].(int)
				}
			}
		}
	case errors.As(err, &syn):
		text = "SyntaxError: " + syn.Msg
	case errors.As(err, &intr):
		text = "Error: script interrupted (the script ran too long)"
	}
	return evalResult{res: map[string]any{
		"type":  "exception",
		"realm": re.id,
		"exceptionDetails": map[string]any{
			"text":         text,
			"exception":    exc,
			"lineNumber":   line,
			"columnNumber": col,
			"stackTrace":   map[string]any{"callFrames": stack},
		},
	}}
}

// parseStack turns an Error.stack ("    at fn (url:line:col)") into BiDi
// stack frames.
func parseStack(s string) []any {
	out := []any{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "at ") {
			continue
		}
		l = strings.TrimPrefix(l, "at ")
		fn, loc := "", l
		if i := strings.Index(l, " (eval at "); i >= 0 && strings.HasSuffix(l, ")") {
			// eval code: "eval (eval at f (url:1:2), <anonymous>:1:7)"
			fn, loc = l[:i], l[strings.LastIndex(l, ", ")+2:len(l)-1]
		} else if i := strings.LastIndex(l, " ("); i >= 0 && strings.HasSuffix(l, ")") {
			fn, loc = l[:i], l[i+2:len(l)-1]
		}
		url, ln, cn := loc, 0, 0
		if i := strings.LastIndex(loc, ":"); i > 0 {
			if n, err := strconv.Atoi(loc[i+1:]); err == nil {
				cn = n
				url = loc[:i]
				if j := strings.LastIndex(url, ":"); j > 0 {
					if n, err := strconv.Atoi(url[j+1:]); err == nil {
						ln = n
						url = url[:j]
					}
				}
			}
		}
		if url == "<anonymous>" {
			url = "" // an unnamed script
		}
		out = append(out, map[string]any{"functionName": fn, "url": url, "lineNumber": max(ln-1, 0), "columnNumber": max(cn-1, 0)})
	}
	return out
}

// ---------------------------------------------------------------------------
// Preload scripts

type preloadScript struct {
	id       string
	fn       string
	args     []jsontext.Value // channels
	sandbox  string
	contexts map[string]bool // top-level browsing contexts; nil: all
	users    map[string]bool
}

// runPreloads runs the preload scripts for a new document c of b, before
// its own scripts (on the page loop).
func (ss *Session) runPreloads(b *bctx, c *browser.Context) {
	ss.mu.Lock()
	var run []*preloadScript
	top := b.top().id
	for _, p := range ss.bidi.preloads {
		if (p.contexts == nil || p.contexts[top]) && (p.users == nil || p.users[b.ps.user]) {
			run = append(run, p)
		}
	}
	ss.mu.Unlock()
	for _, p := range run {
		re := ss.realmOf(c, p.sandbox, b)
		args, err := ss.deserialize(re.w, re, p.args...)
		if err != nil {
			continue
		}
		if _, err := re.w.CallFunction(p.fn, js.Undefined, args...); err != nil {
			ss.srv.log.Debug("webdriver: preload script failed", "err", err)
		}
	}
}
