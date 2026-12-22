package webdriver

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/js/parser"
)

func executeSync(_ *Server, ss *Session, r *request) (any, error)  { return ss.execute(r, false) }
func executeAsync(_ *Server, ss *Session, r *request) (any, error) { return ss.execute(r, true) }

type scriptResult struct {
	v   any
	err error
}

// execute runs a script body as a function with the arguments, waiting
// for a returned promise (sync) or for the callback added as the last
// argument (async), at most the script timeout.
func (ss *Session) execute(r *request, async bool) (any, error) {
	body, err := r.str("script")
	if err != nil {
		return nil, err
	}
	var args []jsontext.Value
	if raw, ok := r.body["args"]; ok {
		if err := json.Unmarshal(raw, &args, wire.Decode); err != nil {
			return nil, errorf(errInvalidArgument, "args must be an array")
		}
	} else {
		return nil, errorf(errInvalidArgument, "missing 'args'")
	}
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	opened := w.ps.promptOpened()
	results := make(chan scriptResult, 1)
	send := func(res scriptResult) {
		select {
		case results <- res:
		default:
		}
	}
	var ctx *browser.Context
	err = ss.inContext(func(c *browser.Context) error {
		ctx = c
		vals := make([]js.Value, 0, len(args)+1)
		for _, a := range args {
			v, err := ss.fromJSON(c, a)
			if err != nil {
				return err
			}
			vals = append(vals, v)
		}
		vm := c.VM()
		settle := func(rejected bool) js.Value {
			return jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
				if rejected {
					send(scriptResult{err: &Error{Code: errJavaScript, Message: "javascript error: " + valueText(call.Arg(0))}})
					return js.Undefined, nil
				}
				v, err := ss.clone(c, call.Arg(0))
				send(scriptResult{v: v, err: err})
				return js.Undefined, nil
			})
		}
		ok, fail := settle(false), settle(true)
		if async {
			vals = append(vals, ok)
		}
		this := c.Window(c.Frame())
		if this.IsNull() {
			this = vm.Global().Value()
		}
		v, err := c.CallFunction("function () {\n"+body+"\n}", this, vals...)
		if err != nil {
			send(scriptResult{err: scriptErr(err)})
			return nil
		}
		if async && !isThenable(v) {
			return nil // the callback settles it
		}
		if !isThenable(v) {
			res, err := ss.clone(c, v)
			send(scriptResult{v: res, err: err})
			return nil
		}
		if _, err := c.CallFunction(`function (p, ok, fail) { try { p.then(ok, fail); } catch (e) { fail(e); } }`, js.Undefined, v, ok, fail); err != nil {
			send(scriptResult{err: scriptErr(err)})
		}
		return nil
	})
	if errors.Is(err, errPromptOpened) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t := ss.timeoutsNow()
	var timeout <-chan time.Time
	if t.script >= 0 {
		timer := time.NewTimer(ms(t.script))
		defer timer.Stop()
		timeout = timer.C
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case res := <-results:
			return res.v, res.err
		case <-opened:
			return nil, nil
		case <-timeout:
			return nil, errorf(errScriptTimeout, "script timeout: result was not received in %.3f seconds", float64(t.script)/1000)
		case <-tick.C:
			gone := false
			derr := w.ps.do(func(*browser.Context) { gone = ctx.Disposed() })
			if errors.Is(derr, browser.ErrPageClosed) {
				return nil, errorf(errNoSuchWindow, "no such window: target window already closed")
			}
			if gone {
				select {
				case res := <-results:
					return res.v, res.err
				default:
				}
				return nil, errorf(errJavaScript, "javascript error: document unloaded while waiting for result")
			}
		}
	}
}

func isThenable(v js.Value) bool {
	o := v.Object()
	if o == nil {
		return false
	}
	if o.IsPromise() {
		return true
	}
	then, err := o.Get("then")
	return err == nil && then.IsCallable()
}

func scriptErr(err error) error {
	var syn *parser.SyntaxError
	if errors.As(err, &syn) {
		return &Error{Code: errJavaScript, Message: "javascript error: SyntaxError: " + syn.Msg}
	}
	return asError(err)
}

// exceptionText renders a thrown value: "TypeError: x is not a function".
func exceptionText(ex *js.Exception) string { return valueText(ex.Value()) }

func valueText(v js.Value) (s string) {
	defer func() {
		if recover() != nil {
			s = "uncaught exception"
		}
	}()
	if o := v.Object(); o != nil {
		name, msg := jsport.Get(o, "name"), jsport.Get(o, "message")
		if !msg.IsUndefined() {
			if name.IsUndefined() {
				return jsport.ToStr(msg)
			}
			if m := jsport.ToStr(msg); m != "" {
				return jsport.ToStr(name) + ": " + m
			}
			return jsport.ToStr(name)
		}
	}
	return jsport.ToStr(v)
}

func errText(err error) string {
	var ex *js.Exception
	if errors.As(err, &ex) {
		return exceptionText(ex)
	}
	return err.Error()
}

// ---------------------------------------------------------------------------
// JSON clone (results) and JSON deserialize (arguments)

// collections are the classes cloned as arrays (by their toStringTag:
// the DOM's collections are exotic objects).
var collections = map[string]bool{
	"Array": true, "Arguments": true, "NodeList": true, "HTMLCollection": true, "HTMLAllCollection": true,
	"HTMLFormControlsCollection": true, "HTMLOptionsCollection": true, "RadioNodeList": true, "FileList": true,
}

func isCollection(c *browser.Context, o *js.Object) bool {
	if o.IsArray() {
		return true
	}
	if o.ClassName() == "Function" {
		return false
	}
	tag, err := c.CallFunction(`function () { return Object.prototype.toString.call(this); }`, o.Value())
	if err != nil {
		return false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(jsport.ToStr(tag), "[object "), "]")
	return collections[name]
}

// clone converts a script result to JSON: web element references for
// elements, arrays for collections, toJSON, own enumerable properties.
// It runs on the page loop and may run page code (getters, toJSON).
func (ss *Session) clone(c *browser.Context, v js.Value) (res any, err error) {
	defer func() {
		if p := recover(); p != nil {
			var e error
			if t, ok := p.(*jsport.HostThrow); ok {
				e = t.Unwrap()
			} else if x, ok := p.(error); ok {
				e = x
			} else {
				panic(p)
			}
			res, err = nil, asError(e)
		}
	}()
	return ss.cloneValue(c, v, map[*js.Object]bool{}, 0)
}

func (ss *Session) cloneValue(c *browser.Context, v js.Value, seen map[*js.Object]bool, depth int) (any, error) {
	if depth > 1000 {
		return nil, errorf(errJavaScript, "javascript error: the result is nested too deeply")
	}
	switch v.Kind() {
	case js.KindUndefined, js.KindNull, js.KindSymbol:
		return nil, nil
	case js.KindBool:
		return v.BoolValue(), nil
	case js.KindNumber:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, nil
		}
		if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			return int64(f), nil
		}
		return f, nil
	case js.KindString:
		return jsport.ToStr(v), nil
	case js.KindBigInt:
		return nil, errorf(errJavaScript, "javascript error: a BigInt cannot be serialized")
	}
	o := v.Object()
	if o == nil {
		return nil, nil
	}
	if n := c.NodeOf(v); n != nil {
		if c.ShadowHost(n) != nil {
			if !c.IsConnected(n) {
				return nil, errorf(errDetachedShadowRoot, "detached shadow root")
			}
			return map[string]any{shadowKey: ss.ref(c, n, true)}, nil
		}
		if n.Type == html.ElementNode && !ownerContext(c, n).IsConnected(n) {
			return nil, staleErr()
		}
		return map[string]any{elementKey: ss.ref(c, n, false)}, nil
	}
	if f := c.WindowFrame(v); !f.IsZero() {
		if f.Parent().IsZero() {
			return map[string]any{windowKey: ss.windowHandleOf(f)}, nil
		}
		return map[string]any{frameKey: ss.frameID(f)}, nil
	}
	if seen[o] {
		return nil, errorf(errJavaScript, "javascript error: cyclic object value")
	}
	seen[o] = true
	defer delete(seen, o)
	if isCollection(c, o) {
		items := arrayItems(v)
		out := make([]any, 0, len(items))
		for _, it := range items {
			x, err := ss.cloneValue(c, it, seen, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	}
	if toJSON := jsport.Get(o, "toJSON"); toJSON.IsCallable() {
		fn, _ := jsport.AssertFunction(toJSON)
		r, err := fn(v)
		if err != nil {
			return nil, asError(err)
		}
		if r.Object() == o {
			return map[string]any{}, nil
		}
		return ss.cloneValue(c, r, seen, depth+1)
	}
	out := map[string]any{}
	for _, k := range jsport.KeysOf(o) {
		x, err := ss.cloneValue(c, jsport.Get(o, k), seen, depth+1)
		if err != nil {
			return nil, err
		}
		out[k] = x
	}
	return out, nil
}

func (ss *Session) windowHandleOf(f browser.Frame) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for _, w := range ss.windows {
		if w.frame == f {
			return w.handle
		}
	}
	return ""
}

func (ss *Session) frameID(f browser.Frame) string { return ss.idOf(f) }

func (ss *Session) frameByID(id string) browser.Frame {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for f, x := range ss.frameIDs {
		if x == id {
			return f
		}
	}
	for _, w := range ss.windows {
		if w.handle == id {
			return w.frame
		}
	}
	return browser.Frame{}
}

// fromJSON converts a script argument, resolving element, shadow root,
// window and frame references in c.
func (ss *Session) fromJSON(c *browser.Context, raw jsontext.Value) (js.Value, error) {
	var x any
	if err := json.Unmarshal(raw, &x, wire.Decode); err != nil {
		return js.Undefined, errorf(errInvalidArgument, "invalid script argument: %v", err)
	}
	return ss.toJS(c, x, 0)
}

func (ss *Session) toJS(c *browser.Context, x any, depth int) (js.Value, error) {
	if depth > 1000 {
		return js.Undefined, errorf(errInvalidArgument, "script argument nested too deeply")
	}
	vm := c.VM()
	switch v := x.(type) {
	case nil:
		return js.Null, nil
	case bool:
		return js.Bool(v), nil
	case float64:
		return js.Number(v), nil
	case string:
		return js.Str(v), nil
	case []any:
		vals := make([]js.Value, len(v))
		for i, e := range v {
			jv, err := ss.toJS(c, e, depth+1)
			if err != nil {
				return js.Undefined, err
			}
			vals[i] = jv
		}
		return vm.NewArrayOf(vals).Value(), nil
	case map[string]any:
		if id, ok := v[elementKey].(string); ok {
			n, err := ss.element(c, id)
			if err != nil {
				return js.Undefined, err
			}
			return c.Wrap(n), nil
		}
		if id, ok := v[shadowKey].(string); ok {
			n, err := ss.shadowRoot(c, id)
			if err != nil {
				return js.Undefined, err
			}
			return c.Wrap(n), nil
		}
		for _, k := range []string{windowKey, frameKey} {
			if id, ok := v[k].(string); ok {
				f := ss.frameByID(id)
				if f.IsZero() || f.Context() == nil {
					return js.Undefined, errorf(errNoSuchWindow, "no such window: %s", id)
				}
				return c.Window(f), nil
			}
		}
		o := vm.NewObject()
		for k, e := range v {
			jv, err := ss.toJS(c, e, depth+1)
			if err != nil {
				return js.Undefined, err
			}
			_ = o.Set(k, jv)
		}
		return o.Value(), nil
	}
	return js.Undefined, nil
}
