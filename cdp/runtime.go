package cdp

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/js/parser"
)

func init() {
	handlers["Runtime.enable"] = runtimeEnable
	handlers["Runtime.disable"] = func(r *request) (any, error) { r.s.setEnabled("Runtime", false); return nil, nil }
	handlers["Runtime.evaluate"] = runtimeEvaluate
	handlers["Runtime.callFunctionOn"] = runtimeCallFunctionOn
	handlers["Runtime.getProperties"] = runtimeGetProperties
	handlers["Runtime.releaseObject"] = func(r *request) (any, error) {
		var p struct{ ObjectID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.releaseObject(p.ObjectID)
		return nil, nil
	}
	handlers["Runtime.releaseObjectGroup"] = func(r *request) (any, error) {
		var p struct{ ObjectGroup string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.releaseGroup(p.ObjectGroup)
		return nil, nil
	}
	handlers["Runtime.addBinding"] = func(r *request) (any, error) {
		var p struct {
			Name                 string
			ExecutionContextName string // the worlds of that name
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.AddWorldBinding(p.ExecutionContextName, p.Name)
		return nil, nil
	}
	handlers["Runtime.removeBinding"] = func(r *request) (any, error) { return nil, nil }
	handlers["Runtime.runIfWaitingForDebugger"] = func(r *request) (any, error) { return nil, nil }
	handlers["Runtime.getIsolateId"] = func(r *request) (any, error) { return map[string]any{"id": r.s.target.id}, nil }
	handlers["Runtime.getHeapUsage"] = func(r *request) (any, error) {
		return map[string]any{"usedSize": 8 << 20, "totalSize": 16 << 20, "embedderHeapUsedSize": 0, "backingStorageSize": 0}, nil
	}
	handlers["Runtime.globalLexicalScopeNames"] = func(r *request) (any, error) { return map[string]any{"names": []string{}}, nil }
	handlers["Runtime.compileScript"] = runtimeCompileScript
	handlers["Runtime.runScript"] = runtimeRunScript
	handlers["Runtime.discardConsoleEntries"] = func(r *request) (any, error) { return nil, nil }
}

func runtimeEnable(r *request) (any, error) {
	t := r.s.target
	err := t.page.Do(func(c *browser.Context) {
		r.s.setEnabled("Runtime", true)
		t.mu.Lock()
		var ecs []*execContext
		for _, w := range append([]*browser.Context{c.MainWorld()}, c.IsolatedWorlds()...) {
			ecs = append(ecs, t.byCtx[w]...)
		}
		t.mu.Unlock()
		for _, ec := range ecs {
			r.s.event("Runtime.executionContextCreated", map[string]any{"context": t.execDescription(ec)})
		}
	})
	return nil, err
}

// ---------------------------------------------------------------------------
// RemoteObject

var nodeTypeNames = map[html.NodeType]string{html.DocumentNode: "#document", html.TextNode: "#text", html.CommentNode: "#comment"}

// remote converts v to a CDP RemoteObject. It must run on the page loop.
func (ec *execContext) remote(v js.Value, byValue bool, group string) (map[string]any, error) {
	if v.IsUndefined() {
		return map[string]any{"type": "undefined"}, nil
	}
	if v.IsNull() {
		return map[string]any{"type": "object", "subtype": "null", "value": nil}, nil
	}
	if v.IsSymbol() {
		ro := map[string]any{"type": "symbol", "description": v.String()}
		if !byValue {
			ro["objectId"] = ec.t.addObject(ec, v, group)
		}
		return ro, nil
	}
	o, isObj := jsport.AsObj(v)
	if !isObj {
		switch x := jsport.ExportValue(v).(type) {
		case string:
			return map[string]any{"type": "string", "value": x}, nil
		case bool:
			return map[string]any{"type": "boolean", "value": x}, nil
		case int64:
			return map[string]any{"type": "number", "value": x, "description": strconv.FormatInt(x, 10)}, nil
		case float64:
			return numberObject(x), nil
		case *big.Int:
			s := x.String() + "n"
			return map[string]any{"type": "bigint", "unserializableValue": s, "description": s}, nil
		}
		return map[string]any{"type": "undefined"}, nil
	}
	if byValue {
		val, err := ec.jsonValue(v)
		if err != nil {
			return nil, err
		}
		typ := "object"
		if _, fn := jsport.AssertFunction(o.Value()); fn {
			typ = "function"
		}
		ro := map[string]any{"type": typ}
		if val != nil {
			ro["value"] = val
		} else {
			ro["value"] = map[string]any{}
		}
		return ro, nil
	}
	// Nothing below runs page script: no getter, Proxy trap or toString
	// is called, so a page cannot tell that it is being inspected (as a
	// console.log of an object with a "stack" getter would otherwise show).
	ro := map[string]any{"type": "object", "objectId": ec.t.addObject(ec, v, group)}
	className := o.ConstructorName()
	ro["className"] = className
	c := ec.ctx
	if n := c.NodeOf(o.Value()); n != nil {
		ro["subtype"] = "node"
		ro["description"] = nodeDescription(n)
		return ro, nil
	}
	if o.IsCallable() {
		ro["type"] = "function"
		ro["className"] = "Function"
		ro["description"] = ec.funcSource(o)
		return ro, nil
	}
	if target, _, ok := o.ProxyTarget(); ok {
		ro["subtype"] = "proxy"
		ro["className"] = "Object"
		ro["description"] = "Proxy"
		if target != nil {
			ro["description"] = "Proxy(" + target.ConstructorName() + ")"
		}
		return ro, nil
	}
	n, _ := o.PeekLength()
	switch o.ClassName() {
	case "Array":
		ro["subtype"] = "array"
		ro["description"] = fmt.Sprintf("%s(%d)", className, n)
	case "Error":
		ro["subtype"] = "error"
		ro["description"] = o.ErrorDescription()
	case "RegExp":
		ro["subtype"] = "regexp"
		src, flags, _ := o.RegExpSource()
		ro["description"] = "/" + src + "/" + flags
	case "Date":
		ro["subtype"] = "date"
		t, _ := o.DateValue()
		ro["description"] = o.Runtime().DateString(t)
	case "Map", "Set":
		ro["subtype"] = strings.ToLower(o.ClassName())
		ro["description"] = fmt.Sprintf("%s(%d)", o.ClassName(), n)
	case "WeakMap", "WeakSet":
		ro["subtype"] = strings.ToLower(o.ClassName())
		ro["description"] = o.ClassName()
	case "Promise":
		ro["subtype"] = "promise"
		ro["description"] = "Promise"
	case "ArrayBuffer":
		ro["subtype"] = "arraybuffer"
		ro["description"] = fmt.Sprintf("ArrayBuffer(%d)", n)
	default:
		if o.IsTypedArray() {
			ro["subtype"] = "typedarray"
			ro["description"] = fmt.Sprintf("%s(%d)", className, n)
		} else {
			ro["description"] = className
		}
	}
	return ro, nil
}

func numberObject(x float64) map[string]any {
	switch {
	case math.IsNaN(x):
		return map[string]any{"type": "number", "unserializableValue": "NaN", "description": "NaN"}
	case math.IsInf(x, 1):
		return map[string]any{"type": "number", "unserializableValue": "Infinity", "description": "Infinity"}
	case math.IsInf(x, -1):
		return map[string]any{"type": "number", "unserializableValue": "-Infinity", "description": "-Infinity"}
	case x == 0 && math.Signbit(x):
		return map[string]any{"type": "number", "unserializableValue": "-0", "description": "-0"}
	}
	return map[string]any{"type": "number", "value": x, "description": strconv.FormatFloat(x, 'g', -1, 64)}
}

func (ec *execContext) funcSource(o *js.Object) string {
	h := ec.t.helpersFor(ec.ctx)
	if h.funcStr != nil {
		if v, err := h.funcStr(o.Value()); err == nil {
			return jsport.ToStr(v)
		}
	}
	return "function () { [native code] }"
}

// errorDescription renders an error like V8 does: "Name: message\n    at ...",
// from its stack without calling a getter.
func errorDescription(o *js.Object) string { return o.ErrorDescription() }

func nodeDescription(n *html.Node) string {
	switch n.Type {
	case html.ElementNode:
		s := strings.ToLower(n.Data)
		for _, a := range n.Attr {
			if a.Key == "id" && a.Val != "" {
				s += "#" + a.Val
			}
		}
		for _, a := range n.Attr {
			if a.Key == "class" {
				for _, c := range strings.Fields(a.Val) {
					s += "." + c
				}
			}
		}
		return s
	case html.DoctypeNode:
		return n.Data
	}
	if d, ok := nodeTypeNames[n.Type]; ok {
		return d
	}
	return "#document-fragment"
}

// jsonValue serializes v with the pristine JSON.stringify.
func (ec *execContext) jsonValue(v js.Value) (any, error) {
	h := ec.t.helpersFor(ec.ctx)
	if h.stringify == nil {
		return jsport.ExportValue(v), nil
	}
	s, err := h.stringify(js.Undefined, v)
	if err != nil {
		return nil, serverError("Object reference chain is too long")
	}
	if s.IsUndefined() {
		return nil, nil
	}
	return jsontext.Value(jsport.ToStr(s)), nil
}

// ---------------------------------------------------------------------------
// Exceptions

func (ec *execContext) exceptionDetails(err error) map[string]any {
	vm := ec.ctx.VM()
	d := map[string]any{
		"exceptionId":        exceptionSeq.Add(1),
		"text":               "Uncaught",
		"lineNumber":         0,
		"columnNumber":       0,
		"executionContextId": ec.id,
	}
	var thrown js.Value
	var ex *js.Exception
	var syn *parser.SyntaxError
	var intr *js.InterruptedError
	switch {
	case errors.As(err, &ex):
		thrown = ex.Value()
	case errors.As(err, &syn):
		if v, e2 := jsport.Construct(jsport.Get(vm.Global(), "SyntaxError"), js.Str(syn.Msg)); e2 == nil {
			thrown = v.Value()
		}
		d["lineNumber"] = syn.Line - 1
		d["columnNumber"] = syn.Column - 1
	case errors.As(err, &intr):
		d["text"] = "Execution was terminated"
	default:
		if v, e2 := jsport.Construct(jsport.Get(vm.Global(), "Error"), js.Str(err.Error())); e2 == nil {
			thrown = v.Value()
		}
	}
	if !thrown.IsUndefined() {
		ro, _ := ec.remote(thrown, false, "")
		d["exception"] = ro
		if o, ok := jsport.AsObj(thrown); !ok || o.ClassName() != "Error" {
			d["text"] = "Uncaught"
		}
	}
	return d
}

// ---------------------------------------------------------------------------
// evaluate / callFunctionOn

type evalOpts struct {
	byValue      bool
	awaitPromise bool
	group        string
}

// finishEval turns a completion into a reply, waiting for promises if asked.
// It runs on the page loop.
func (ec *execContext) finishEval(r *request, v js.Value, err error, o evalOpts) {
	if err != nil {
		var ex *js.Exception
		ro := map[string]any{"type": "undefined"}
		if errors.As(err, &ex) {
			ro, _ = ec.remote(ex.Value(), false, o.group)
		}
		r.reply(map[string]any{"result": ro, "exceptionDetails": ec.exceptionDetails(err)}, nil)
		return
	}
	if o.awaitPromise {
		if po, ok := jsport.AsObj(v); ok {
			if po.IsPromise() {
				ec.awaitPromise(r, po, po, o)
				return
			}
		}
	}
	ro, rerr := ec.remote(v, o.byValue, o.group)
	if rerr != nil {
		r.reply(nil, rerr)
		return
	}
	r.reply(map[string]any{"result": ro}, nil)
}

func (ec *execContext) awaitPromise(r *request, po *js.Object, p *js.Object, o evalOpts) {
	settle := func(val js.Value, rejected bool) {
		if rejected {
			ro, _ := ec.remote(val, false, o.group)
			d := ec.exceptionDetails(&js.Exception{})
			d["exception"] = ro
			d["text"] = "Uncaught (in promise)"
			if obj, ok := jsport.AsObj(val); ok && obj.ClassName() == "Error" {
				d["text"] = "Uncaught (in promise) " + errorDescription(obj)
			}
			r.reply(map[string]any{"result": ro, "exceptionDetails": d}, nil)
			return
		}
		ro, err := ec.remote(val, o.byValue, o.group)
		if err != nil {
			r.reply(nil, err)
			return
		}
		r.reply(map[string]any{"result": ro}, nil)
	}
	switch jsport.PromiseState(p) {
	case js.PromiseFulfilled:
		settle(jsport.PromiseResult(p), false)
		return
	case js.PromiseRejected:
		// Mark as handled, then report.
		h := ec.t.helpersFor(ec.ctx)
		if h.then != nil {
			noop := jsport.NewFn(ec.ctx.VM(), "", func(*js.Call) (js.Value, error) { return js.Undefined, nil })
			_, _ = h.then(po.Value(), noop, noop)
		}
		settle(jsport.PromiseResult(p), true)
		return
	}
	t := ec.t
	t.mu.Lock()
	if t.pending[ec.ctx] == nil {
		t.pending[ec.ctx] = map[*request]bool{}
	}
	t.pending[ec.ctx][r] = true
	t.mu.Unlock()
	done := func() {
		t.mu.Lock()
		delete(t.pending[ec.ctx], r)
		t.mu.Unlock()
	}
	vm := ec.ctx.VM()
	onFul := jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
		done()
		settle(call.Arg(0), false)
		return js.Undefined, nil
	})
	onRej := jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
		done()
		settle(call.Arg(0), true)
		return js.Undefined, nil
	})
	h := t.helpersFor(ec.ctx)
	if h.then != nil {
		_, _ = h.then(po.Value(), onFul, onRej)
	} else if then, ok := jsport.AssertFunction(jsport.Get(po, "then")); ok {
		_, _ = then(po.Value(), onFul, onRej)
	}
}

// resolveExec finds the execution context for a request.
func resolveExec(t *target, id int64, unique string) (*execContext, error) {
	if unique != "" {
		if ec := t.execByUnique(unique); ec != nil {
			return ec, nil
		}
		return nil, serverError("Cannot find context with specified id")
	}
	if id != 0 {
		if ec := t.exec(id); ec != nil {
			return ec, nil
		}
		return nil, serverError("Cannot find context with specified id")
	}
	return nil, nil
}

// onLoop runs fn on the page loop with the exec context's document, failing
// if that document is gone.
func (ec *execContext) onLoop(fn func(c *browser.Context)) error {
	var gone bool
	err := ec.t.page.Do(func(c *browser.Context) {
		if ec.ctx.Disposed() {
			gone = true
			return
		}
		fn(ec.ctx)
	})
	if err != nil {
		return serverError("Target closed")
	}
	if gone {
		return serverError("Execution context was destroyed.")
	}
	return nil
}

func runtimeEvaluate(r *request) (any, error) {
	var p struct {
		Expression      string
		ObjectGroup     string
		ContextID       int64
		UniqueContextID string
		ReturnByValue   bool
		AwaitPromise    bool
		ReplMode        bool
		UserGesture     bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	ec, err := resolveExec(t, p.ContextID, p.UniqueContextID)
	if err != nil {
		return nil, err
	}
	if ec == nil {
		_ = t.page.Do(func(c *browser.Context) { ec = t.defaultExec(c) })
		if ec == nil {
			return nil, serverError("Cannot find default execution context")
		}
	}
	expr := p.Expression
	if p.ReplMode && strings.Contains(expr, "await") {
		expr = "(async () => (" + expr + "))()"
		p.AwaitPromise = true
	}
	o := evalOpts{byValue: p.ReturnByValue, awaitPromise: p.AwaitPromise, group: p.ObjectGroup}
	if err := ec.onLoop(func(c *browser.Context) {
		if p.UserGesture {
			c.UserGesture()
		}
		v, err := c.Evaluate(expr)
		ec.finishEval(r, v, err, o)
	}); err != nil {
		return nil, err
	}
	return nil, errAsync
}

type callArgument struct {
	Value               jsontext.Value `json:"value"`
	UnserializableValue string         `json:"unserializableValue"`
	ObjectID            string         `json:"objectId"`
}

var unserializableRe = regexp.MustCompile(`^(NaN|-?Infinity|-0|-?\d+n)$`)

func (ec *execContext) argValue(a callArgument) (js.Value, error) {
	vm := ec.ctx.VM()
	switch {
	case a.ObjectID != "":
		ref := ec.t.object(a.ObjectID)
		if ref == nil {
			return js.Undefined, serverError("Could not find object with given id")
		}
		if ref.ec.ctx != ec.ctx {
			return js.Undefined, serverError("Argument should belong to the same JavaScript world as target object")
		}
		return ref.v, nil
	case a.UnserializableValue != "":
		if !unserializableRe.MatchString(a.UnserializableValue) {
			return js.Undefined, serverError("Couldn't parse value object in call argument")
		}
		return vm.RunScript("", a.UnserializableValue)
	case len(a.Value) > 0:
		h := ec.t.helpersFor(ec.ctx)
		if h.parse != nil {
			return h.parse(js.Undefined, js.Str(string(a.Value)))
		}
		var x any
		_ = json.Unmarshal(a.Value, &x, wire.Decode)
		return jsport.ToValue(vm, x), nil
	}
	return js.Undefined, nil
}

func runtimeCallFunctionOn(r *request) (any, error) {
	var p struct {
		FunctionDeclaration string
		ObjectID            string
		Arguments           []callArgument
		ReturnByValue       bool
		AwaitPromise        bool
		ExecutionContextID  int64
		UniqueContextID     string
		ObjectGroup         string
		UserGesture         bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	var this js.Value = js.Undefined
	var ec *execContext
	if p.ObjectID != "" {
		ref := t.object(p.ObjectID)
		if ref == nil {
			return nil, serverError("Could not find object with given id")
		}
		ec, this = ref.ec, ref.v
		if p.ObjectGroup == "" {
			p.ObjectGroup = ref.group
		}
	} else {
		var err error
		ec, err = resolveExec(t, p.ExecutionContextID, p.UniqueContextID)
		if err != nil {
			return nil, err
		}
		if ec == nil {
			return nil, serverError("Either ObjectId or executionContextId or uniqueContextId must be specified")
		}
	}
	o := evalOpts{byValue: p.ReturnByValue, awaitPromise: p.AwaitPromise, group: p.ObjectGroup}
	var argErr error
	if err := ec.onLoop(func(c *browser.Context) {
		args := make([]js.Value, 0, len(p.Arguments))
		for _, a := range p.Arguments {
			v, err := ec.argValue(a)
			if err != nil {
				argErr = err
				return
			}
			args = append(args, v)
		}
		if p.UserGesture {
			c.UserGesture()
		}
		v, err := c.CallFunction(p.FunctionDeclaration, this, args...)
		ec.finishEval(r, v, err, o)
	}); err != nil {
		return nil, err
	}
	if argErr != nil {
		return nil, argErr
	}
	return nil, errAsync
}

func runtimeGetProperties(r *request) (any, error) {
	var p struct {
		ObjectID               string
		OwnProperties          bool
		AccessorPropertiesOnly bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	ref := t.object(p.ObjectID)
	if ref == nil {
		return nil, serverError("Could not find object with given id")
	}
	ec := ref.ec
	var out []any
	var ferr error
	err := ec.onLoop(func(c *browser.Context) {
		o, ok := jsport.AsObj(ref.v)
		if !ok {
			return
		}
		h := t.helpersFor(c)
		if h.props == nil {
			return
		}
		res, err := h.props(js.Undefined, o.Value(), js.Bool(p.OwnProperties), js.Bool(p.AccessorPropertiesOnly))
		if err != nil {
			ferr = serverError(err.Error())
			return
		}
		arr := res.Object()
		n := int(jsport.ToInt(jsport.Get(arr, "length")))
		for i := 0; i < n; i++ {
			e := jsport.Get(arr, strconv.Itoa(i)).Object()
			name := jsport.ToStr(jsport.Get(e, "0"))
			d := jsport.Get(e, "1").Object()
			own := jsport.Get(e, "2").Truthy()
			prop := map[string]any{
				"name":         name,
				"configurable": jsport.Get(d, "configurable").Truthy(),
				"enumerable":   jsport.Get(d, "enumerable").Truthy(),
				"isOwn":        own,
			}
			if g := jsport.Get(d, "get"); !g.IsUndefined() {
				prop["get"], _ = ec.remote(g, false, ref.group)
			}
			if s := jsport.Get(d, "set"); !s.IsUndefined() {
				prop["set"], _ = ec.remote(s, false, ref.group)
			}
			if _, isAcc := prop["get"]; !isAcc {
				if _, isSet := prop["set"]; !isSet {
					prop["value"], _ = ec.remote(jsport.Get(d, "value"), false, ref.group)
					prop["writable"] = jsport.Get(d, "writable").Truthy()
				}
			}
			out = append(out, prop)
		}
	})
	if err != nil {
		return nil, err
	}
	if ferr != nil {
		return nil, ferr
	}
	if out == nil {
		out = []any{}
	}
	return map[string]any{"result": out, "internalProperties": []any{}}, nil
}

// ---------------------------------------------------------------------------
// compileScript / runScript

var compiledScripts = struct {
	m map[string]string
}{m: map[string]string{}}

func runtimeCompileScript(r *request) (any, error) {
	var p struct {
		Expression         string
		SourceURL          string
		PersistScript      bool
		ExecutionContextID int64
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	ec, err := resolveExec(t, p.ExecutionContextID, "")
	if err != nil {
		return nil, err
	}
	if ec == nil {
		_ = t.page.Do(func(c *browser.Context) { ec = t.defaultExec(c) })
	}
	if ec == nil {
		return nil, serverError("Cannot find default execution context")
	}
	var details map[string]any
	_ = ec.onLoop(func(c *browser.Context) {
		if _, err := js.Compile(p.SourceURL, p.Expression); err != nil {
			details = ec.exceptionDetails(err)
		}
	})
	if details != nil {
		return map[string]any{"exceptionDetails": details}, nil
	}
	if !p.PersistScript {
		return map[string]any{}, nil
	}
	id := randomID()
	t.mu.Lock()
	compiledScripts.m[id] = p.Expression
	t.mu.Unlock()
	return map[string]any{"scriptId": id}, nil
}

func runtimeRunScript(r *request) (any, error) {
	var p struct {
		ScriptID           string
		ExecutionContextID int64
		ObjectGroup        string
		ReturnByValue      bool
		AwaitPromise       bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	t.mu.Lock()
	src, ok := compiledScripts.m[p.ScriptID]
	t.mu.Unlock()
	if !ok {
		return nil, serverError("No script with given id")
	}
	ec, err := resolveExec(t, p.ExecutionContextID, "")
	if err != nil {
		return nil, err
	}
	if ec == nil {
		_ = t.page.Do(func(c *browser.Context) { ec = t.defaultExec(c) })
	}
	if ec == nil {
		return nil, serverError("Cannot find default execution context")
	}
	o := evalOpts{byValue: p.ReturnByValue, awaitPromise: p.AwaitPromise, group: p.ObjectGroup}
	if err := ec.onLoop(func(c *browser.Context) {
		v, err := c.Evaluate(src)
		ec.finishEval(r, v, err, o)
	}); err != nil {
		return nil, err
	}
	return nil, errAsync
}
