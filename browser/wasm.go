package browser

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"unsafe"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/wasm"
)

// WebAssembly. scout/wasm compiles and runs the modules. wasm.js has the
// JavaScript API's classes and their checks of arguments; the natives here
// convert between JavaScript's values and WebAssembly's (toWasm, toJS: the
// API's ToWebAssemblyValue and ToJSValue), make the exported functions and
// call the imported ones.
//
// What wasm.js wraps (modules, memories, tables, globals and tags) it knows
// by handles of a store that the browser's pages and workers share
// (wasmStore): a module compiled in a page can be instantiated in a worker
// it was sent to, and a shared memory is the same in both. A handle stands
// for one object of scout/wasm, and an object has one handle, so that the
// wrappers keep their identity.
//
// An exported function is a function that the realm makes once for each
// scout/wasm function (wasmFunction); the page knows the function of each
// (Page.wasmFuncs), so that one realm's exported function imported into
// another's instance is the same function there.
//
// The realms of a page share a heap of structs, arrays and references to
// JavaScript values (wasmAgent), so that references pass from the code of
// one to that of another.

type wasmStore struct {
	mu    sync.Mutex
	seq   int64
	objs  map[int64]any // *wasmModule, *wasm.Memory, *wasm.Table, *wasm.Global, *wasm.Tag
	ids   map[any]int64
	jsTag *wasm.Tag // WebAssembly.JSTag
}

// wasmRealm is a realm's WebAssembly state.
type wasmRealm struct {
	agent     *wasmAgent
	thread    *wasm.Thread     // runs the realm's calls into code
	instances []*wasm.Instance // closed with the realm
	handles   []int64          // the handles of what the realm made, dropped with it
	funcs     map[*wasm.Func]*js.Object
	helpers   map[string]callable // of wasm.js
}

// wasmAgent is what the realms of a page share, while there is one that uses
// it.
type wasmAgent struct {
	realms  int
	heap    *wasm.Heap
	externs *wasm.Externs[js.Value]   // the JavaScript values that code has
	objects *wasm.Objects[js.Object]  // the JavaScript objects of structs and arrays
	refs    js.ObjectMap[*wasmObject] // what those stand for
}

// A wasmObject is what the JavaScript object of a struct or an array knows.
type wasmObject struct {
	ref  uint64
	keep []*js.Object // that live as long as the object (wasm.Objects)
}

func (c *Context) wasmAgent() *wasmAgent {
	if a := c.wasm.agent; a != nil {
		return a
	}
	a := c.page.wasm
	if a == nil {
		h := wasm.NewHeap()
		a = &wasmAgent{heap: h, externs: wasm.NewExterns[js.Value](h)}
		a.objects = wasm.NewObjects(h, func(o *js.Object, others []*js.Object) { a.refs.Get(o).keep = others })
		c.page.wasm = a
	}
	a.realms++
	c.wasm.agent = a
	return a
}

// object is the JavaScript object of a struct or an array: frozen, with
// no prototype and no properties.
func (a *wasmAgent) object(rt *js.Runtime, ref uint64) js.Value {
	o := a.objects.Get(ref)
	if o == nil {
		o = rt.NewOpaque(func(*js.Object) { a.objects.Observe(ref) })
		a.refs.Set(o, &wasmObject{ref: ref})
		a.objects.Add(ref, o)
	}
	return o.Value()
}

// wasmError is a failure that wasm.js throws as the realm's error of that
// kind: CompileError, LinkError, RuntimeError, SuspendError, TypeError or
// RangeError.
type wasmError struct{ kind, msg string }

func (e *wasmError) Error() string { return e.kind + ": " + e.msg }

var errIncompatible = &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}

func (b *Browser) wasmStore() *wasmStore {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wasm == nil {
		b.wasm = &wasmStore{objs: map[int64]any{}, ids: map[any]int64{}, jsTag: wasm.NewTag([]wasm.ValType{wasm.ExternRef})}
	}
	return b.wasm
}

// handle is o's handle, made if it has none.
func (s *wasmStore) handle(o any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.ids[o]; ok {
		return h
	}
	s.seq++
	s.objs[s.seq] = o
	s.ids[o] = s.seq
	return s.seq
}

func (s *wasmStore) get(h int64) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objs[h]
}

func (s *wasmStore) drop(hs []int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hs {
		if o, ok := s.objs[h]; ok {
			delete(s.ids, o)
			delete(s.objs, h)
		}
	}
}

// wasmOwn gives the realm a handle of o: one it drops when it goes.
func (c *Context) wasmOwn(o any) int64 {
	s := c.page.b.wasmStore()
	s.mu.Lock()
	_, had := s.ids[o]
	s.mu.Unlock()
	h := s.handle(o)
	if !had {
		c.wasm.handles = append(c.wasm.handles, h)
	}
	return h
}

// compile validates and compiles a module.
func (s *wasmStore) compile(bin []byte, opts wasmOptions) (int64, error) {
	m, err := wasm.Compile(bin)
	if err != nil {
		return 0, &wasmError{"CompileError", err.Error()}
	}
	wm, err := opts.module(m)
	if err != nil {
		return 0, err
	}
	return s.handle(wm), nil
}

// wasmThread is the thread that runs the realm's calls.
func (c *Context) wasmThread() *wasm.Thread {
	if c.wasm.thread == nil {
		c.wasm.thread = c.newWasmThread()
	}
	return c.wasm.thread
}

func (c *Context) newWasmThread() *wasm.Thread {
	t := c.wasmAgent().heap.NewThread()
	t.Data = c
	rt := c.rt
	t.Interrupt = func() error { return rt.CheckInterrupt() }
	t.Waiter = rt.SharedWaiter() // that Atomics.wait and notify have
	t.CanBlock = c.worker != nil && c.worker.service == nil
	return t
}

// helper is wasm.js's function of that name.
func (c *Context) helper(name string) callable {
	if f, ok := c.wasm.helpers[name]; ok {
		return f
	}
	f, _ := assertFunction(jsGet(c.native(), name))
	if c.wasm.helpers == nil {
		c.wasm.helpers = map[string]callable{}
	}
	c.wasm.helpers[name] = f
	return f
}

// ---------------------------------------------------------------------------
// Values

// numToInt32 is ToInt32 of a number.
func numToInt32(f float64) int32 {
	if i := int32(f); float64(i) == f {
		return i
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	f = math.Mod(math.Trunc(f), 4294967296)
	if f < 0 {
		f += 4294967296
	}
	return int32(uint32(f))
}

// toWasm converts v to the bits of a value of type t (ToWebAssemblyValue),
// failing with the exception of a conversion that throws.
func (c *Context) toWasm(t wasm.ValType, v js.Value) (uint64, error) {
	switch t {
	case wasm.I32, wasm.F32, wasm.F64:
		n, err := c.rt.ToNumber(v)
		if err != nil {
			return 0, err
		}
		switch t {
		case wasm.I32:
			return uint64(uint32(numToInt32(n))), nil
		case wasm.F32:
			return uint64(math.Float32bits(float32(n))), nil
		}
		return math.Float64bits(n), nil
	case wasm.I64:
		n, err := c.rt.ToBigInt64(v)
		return uint64(n), err
	}
	if t.IsRef() {
		return c.refToWasm(t, v)
	}
	return 0, errIncompatible
}

// The integers that are references of their own (wasm.I31).
const minI31, maxI31 = -1 << 30, 1<<30 - 1

// refToWasm is toWasm for a reference type; it runs no JavaScript.
func (c *Context) refToWasm(t wasm.ValType, v js.Value) (uint64, error) {
	if t.Top() == wasm.ExnRef {
		return 0, errIncompatible
	}
	if v.IsNull() {
		if t.Nullable() {
			return 0, nil
		}
		return 0, errIncompatible
	}
	a := c.wasmAgent()
	top := t.Top()
	switch top {
	case wasm.FuncRef:
		if f := c.page.wasmFuncs.Get(v.Object()); f != nil {
			if ref := a.heap.FuncRef(f); t.Has(ref) {
				return ref, nil
			}
		}
	case wasm.ExternRef, wasm.AnyRef:
		if n := v.Float(); v.IsNumber() && n >= minI31 && n <= maxI31 && n == float64(int32(n)) && (n != 0 || !math.Signbit(n)) {
			if ref := wasm.I31(int32(n)); t.Has(ref) {
				return ref, nil
			}
		} else if o := a.refs.Get(v.Object()); o != nil {
			if t.Has(o.ref) {
				return o.ref, nil
			}
		} else if t.OrNull() == top {
			return a.externs.Ref(v), nil
		}
	}
	return 0, errIncompatible
}

// toWasmFor is toWasm for the value of a global or a table. Its error says
// after what, in V8's words, why a value is no reference of the type.
func (c *Context) toWasmFor(t wasm.ValType, v js.Value, what string) (uint64, error) {
	bits, err := c.toWasm(t, v)
	if err != errIncompatible || !t.IsRef() {
		return bits, err
	}
	why := "JS object does not match expected wasm type"
	switch t.OrNull() {
	case wasm.FuncRef:
		why = "function-typed object must be null (if nullable) or a Wasm function object"
	case wasm.ExternRef:
		why = "null is not allowed for (ref extern)"
	case wasm.AnyRef:
		why = "null is not allowed for (ref any)"
	case wasm.EqRef:
		why = "eqref object must be null (if nullable), or a wasm struct/array, or a Number that fits in i31ref range"
	case wasm.I31Ref:
		why = "i31ref object must be null (if nullable) or a Number that fits in i31ref range"
	case wasm.StructRef:
		why = "structref object must be null (if nullable) or a wasm struct"
	case wasm.ArrayRef:
		why = "arrayref object must be null (if nullable) or a wasm array"
	case wasm.NullRef, wasm.NullFuncRef, wasm.NullExternRef:
		why = "only null allowed for null types"
	default:
		if c.page.wasmFuncs.Get(v.Object()) != nil {
			why = "assigned exported function has to be a subtype of the expected type"
		} else if c.wasmAgent().refs.Get(v.Object()) != nil {
			why = "object is not a subtype of expected type"
		}
	}
	return 0, &wasmError{"TypeError", what + why}
}

// toJS converts the bits of a value of type t to a JavaScript value
// (ToJSValue).
func (c *Context) toJS(t wasm.ValType, bits uint64) (js.Value, error) {
	switch t {
	case wasm.I32:
		return js.Number(float64(int32(uint32(bits)))), nil
	case wasm.I64:
		return js.BigInt64(int64(bits)), nil
	case wasm.F32:
		return js.Number(float64(math.Float32frombits(uint32(bits)))), nil
	case wasm.F64:
		return js.Number(math.Float64frombits(bits)), nil
	}
	if !t.IsRef() {
		return js.Undefined, errIncompatible
	}
	switch t.Top() {
	case wasm.ExternRef, wasm.AnyRef:
		return c.refToJS(bits), nil
	case wasm.FuncRef:
		if f := wasm.FuncOf(bits); f != nil {
			return c.wasmFunction(f, -1), nil
		}
		return js.Null, nil
	}
	return js.Undefined, errIncompatible
}

// refToJS is the JavaScript value of an externref or an anyref.
func (c *Context) refToJS(ref uint64) js.Value {
	if ref == 0 {
		return js.Null
	}
	if n, ok := wasm.IsI31(ref); ok {
		return js.Number(float64(n))
	}
	a := c.wasmAgent()
	if wasm.IsObject(ref) {
		return a.object(c.rt, ref)
	}
	v, _ := a.externs.Value(ref)
	return v
}

// wasmArgs converts arguments to the bits of params, after buf. References
// come last: converting the others may run code, which may collect what
// only buf refers to.
func (c *Context) wasmArgs(params []wasm.ValType, arg func(int) js.Value, buf []uint64) ([]uint64, error) {
	refs := false
	for i, t := range params {
		if t.IsRef() {
			refs = true
			buf = append(buf, 0)
			continue
		}
		b, err := c.toWasm(t, arg(i))
		if err != nil {
			return nil, err
		}
		buf = append(buf, b)
	}
	if refs { // there is no v128: the slots are the parameters'
		for i, t := range params {
			if t.IsRef() {
				b, err := c.refToWasm(t, arg(i))
				if err != nil {
					return nil, err
				}
				buf[len(buf)-len(params)+i] = b
			}
		}
	}
	return buf, nil
}

// wasmReturn is the JavaScript result of results: undefined, a value, or
// an array of them.
func (c *Context) wasmReturn(types []wasm.ValType, bits []uint64) (js.Value, error) {
	if len(types) == 1 {
		return c.toJS(types[0], bits[0])
	}
	if len(types) == 0 {
		return js.Undefined, nil
	}
	out := make([]js.Value, len(types))
	for i, t := range types {
		v, err := c.toJS(t, bits[i])
		if err != nil {
			return js.Undefined, err
		}
		out[i] = v
	}
	return newArray(c.realm(), out).Value(), nil
}

// wasmSetResults converts what a JavaScript function returned to the bits
// of results, at stack: a value, or an iterable of several.
func (c *Context) wasmSetResults(types []wasm.ValType, stack []uint64, ret js.Value) error {
	switch len(types) {
	case 0:
		return nil
	case 1:
		b, err := c.toWasm(types[0], ret)
		stack[0] = b
		return err
	}
	arr, err := c.helper("wasmIterate")(js.Undefined, ret, js.Number(float64(len(types))))
	if err != nil {
		return err
	}
	o := arr.Object()
	bits, err := c.wasmArgs(types, func(i int) js.Value { v, _ := o.GetIndex(i); return v }, nil)
	copy(stack, bits)
	return err
}

// ---------------------------------------------------------------------------
// Functions

// wasmFunction is the realm's exported function of f, which is named by
// its index in the module that exports it.
func (c *Context) wasmFunction(f *wasm.Func, index int) js.Value {
	if o := c.wasm.funcs[f]; o != nil {
		return o.Value()
	}
	if index < 0 {
		index = max(f.Index(), 0)
	}
	ft := f.Type()
	re := c.realm()
	// (no newFn: nothing below throws but by its error)
	done := func(call *js.Call, res []uint64, err error) (js.Value, error) {
		c.wasmRefreshBuffers()
		v := js.Undefined
		if err == nil {
			v, err = c.wasmReturn(ft.Results, res)
		}
		if err != nil {
			return js.Undefined, c.wasmJSErr(err)
		}
		if o := v.Object(); o != nil {
			v = mapWindow(re, call, o, v)
		}
		return v, nil
	}
	var o *js.Object
	called := false
	o = re.NewFunction(strconv.Itoa(index), len(ft.Params), func(call *js.Call) (js.Value, error) {
		var buf, res [8]uint64
		args, err := c.wasmArgs(ft.Params, call.Arg, buf[:0])
		if err != nil {
			return js.Undefined, c.wasmJSErr(err)
		}
		t := c.wasmThread()
		if !called {
			called = true
			defer c.wasmMachineCode(o, f, done)
		}
		out, err := t.CallTo(res[:0], f, args)
		return done(call, out, err)
	})
	if c.wasm.funcs == nil {
		c.wasm.funcs = map[*wasm.Func]*js.Object{}
	}
	c.wasm.funcs[f] = o
	c.page.wasmFuncs.Set(o, f)
	return o.Value()
}

// wasmMachineCode lets compiled JavaScript call o, which is f, without
// leaving for Go, if f is compiled and of numbers. done is what follows a
// call.
func (c *Context) wasmMachineCode(o *js.Object, f *wasm.Func, done func(*js.Call, []uint64, error) (js.Value, error)) {
	ft := f.Type()
	if len(ft.Results) > 1 {
		return
	}
	var types []js.MachineType
	for _, t := range append(slices.Clip(ft.Params), ft.Results...) {
		switch t {
		case wasm.I32:
			types = append(types, js.MachineInt32)
		case wasm.F32:
			types = append(types, js.MachineFloat32)
		case wasm.F64:
			types = append(types, js.MachineFloat64)
		default:
			return
		}
	}
	d := c.wasmThread().Direct(f)
	if d == nil {
		return
	}
	m := &js.MachineFunc{Params: types[:len(ft.Params)], Args: d.TopWord(), Code: wasm.DirectCode(), Data: unsafe.Pointer(d),
		Finish: func(call *js.Call) (js.Value, error) {
			res, err := d.Finish()
			return done(call, res, err)
		}}
	if len(ft.Results) == 1 {
		m.Result = types[len(ft.Params)]
	}
	o.SetMachineCode(m)
}

// wasmHostFunc is the function of a JavaScript import fn.
func (c *Context) wasmHostFunc(fn js.Value, ft *wasm.FuncType, suspending bool) wasm.HostFunc {
	callFn, _ := assertFunction(fn)
	return func(t *wasm.Thread, stack []uint64) error {
		c.wasmRefreshBuffers()
		var buf [8]js.Value
		args := buf[:0]
		i := 0
		for _, p := range ft.Params {
			v, err := c.toJS(p, stack[i])
			if err != nil {
				return c.wasmFromJS(c.wasmJSErr(err))
			}
			args = append(args, v)
			i += slotsOf(p)
		}
		ret, err := callFn(js.Undefined, args...)
		if err != nil {
			return c.wasmFromJS(err)
		}
		if suspending && c.thenable(ret) {
			run, _ := t.Data.(*jspiRun)
			if run == nil || !t.CanSuspend() {
				return c.wasmFromJS(c.wasmJSErr(&wasmError{"SuspendError", "trying to suspend JS frames"}))
			}
			if run.pending, err = c.helper("wasmPromise")(js.Undefined, ret); err != nil {
				return c.wasmFromJS(err)
			}
			return wasm.ErrSuspend
		}
		if err := c.wasmSetResults(ft.Results, stack, ret); err != nil {
			return c.wasmFromJS(c.wasmJSErr(err))
		}
		return nil
	}
}

func slotsOf(t wasm.ValType) int {
	if t == wasm.V128 {
		return 2
	}
	return 1
}

// thenable reports whether v is an object with a then method.
func (c *Context) thenable(v js.Value) bool {
	o, ok := asObj(v)
	if !ok {
		return false
	}
	then, err := o.Get("then")
	if err != nil {
		return false
	}
	_, ok = assertFunction(then)
	return ok
}

// ---------------------------------------------------------------------------
// Errors and exceptions

// wasmJSErr turns what code failed with into what the native throws: a
// WebAssembly exception as its JavaScript value, a trap as a RuntimeError
// (stack exhaustion as a RangeError), a wasmError as the realm's error of
// its kind. A JavaScript exception or an interrupt that went through the
// code goes on as it is.
func (c *Context) wasmJSErr(err error) error {
	var exc *wasm.Exception
	if errors.As(err, &exc) {
		return c.wasmThrowException(exc)
	}
	var tr *wasm.Trap
	if errors.As(err, &tr) {
		return js.Throw(c.wasmErrorValue(wasmTrapError(tr)))
	}
	var we *wasmError
	if errors.As(err, &we) {
		return js.Throw(c.wasmErrorValue(we))
	}
	return err
}

func wasmTrapError(tr *wasm.Trap) *wasmError {
	if tr.Code == wasm.TrapStringTooLong {
		return &wasmError{"RangeError", tr.Error()}
	}
	if tr.Code == wasm.TrapStackExhausted {
		return &wasmError{"RangeError", "Maximum call stack size exceeded"}
	}
	return &wasmError{"RuntimeError", tr.Error()}
}

// wasmErrorValue is the realm's error object for err (wasm.js's
// WebAssembly.CompileError, LinkError, RuntimeError, or TypeError ...).
func (c *Context) wasmErrorValue(err error) js.Value {
	var we *wasmError
	if !errors.As(err, &we) {
		var tr *wasm.Trap
		if errors.As(err, &tr) {
			we = wasmTrapError(tr)
		} else {
			we = &wasmError{"RuntimeError", err.Error()}
		}
	}
	mk := c.helper("wasmError")
	if mk == nil {
		return js.Str(we.msg)
	}
	v, _ := mk(js.Undefined, js.Str(we.kind), js.Str(we.msg))
	return v
}

// wasmThrowException is the JavaScript exception of a WebAssembly
// exception: the value that was thrown into the code, the externref of
// JSTag's, or a WebAssembly.Exception.
func (c *Context) wasmThrowException(exc *wasm.Exception) error {
	switch d := exc.Data.(type) {
	case error:
		return d
	case js.Value:
		return js.Throw(d)
	}
	if exc.Tag == c.page.b.wasmStore().jsTag {
		v, _ := c.toJS(wasm.ExternRef, exc.Payload[0])
		return js.Throw(v)
	}
	vals := make([]js.Value, 0, len(exc.Tag.Params()))
	i := 0
	for _, t := range exc.Tag.Params() {
		v, err := c.toJS(t, exc.Payload[i])
		if err != nil {
			return c.wasmJSErr(err)
		}
		vals = append(vals, v)
		i += slotsOf(t)
	}
	v, err := c.helper("wasmExceptionNew")(js.Undefined, js.Number(float64(c.wasmOwn(exc.Tag))), newArray(c.realm(), vals).Value())
	if err != nil {
		return err
	}
	exc.Data = v
	return js.Throw(v)
}

// wasmFromJS turns what a JavaScript import threw into what the code gets:
// a WebAssembly exception, which it may catch: a WebAssembly.Exception's
// own, or one of JSTag with the value. A trap of other code, an interrupt
// or a Go error goes through the code uncaught.
func (c *Context) wasmFromJS(err error) error {
	var v js.Value
	var ex *js.Exception
	if errors.As(err, &ex) {
		v = ex.Value()
	} else if tv, ok := err.(interface{ JSValue(*js.Realm) js.Value }); ok {
		v = tv.JSValue(c.realm())
	} else {
		return err
	}
	s := c.page.b.wasmStore()
	r, ierr := c.helper("wasmExceptionInfo")(js.Undefined, v)
	if ierr != nil {
		return err
	}
	if r.IsNull() || r.IsUndefined() {
		ref, _ := c.refToWasm(wasm.ExternRef, v)
		return c.wasmException(s.jsTag, []uint64{ref}, err)
	}
	o, ok := asObj(r)
	if !ok {
		return err // a trap's RuntimeError
	}
	tag, _ := s.get(int64(toNum(jsGet(o, "0")))).(*wasm.Tag)
	vals, _ := asObj(jsGet(o, "1"))
	if tag == nil || vals == nil {
		return err
	}
	var payload []uint64
	payload, perr := c.wasmArgs(tag.Params(), func(i int) js.Value { v, _ := vals.GetIndex(i); return v }, nil)
	if perr != nil {
		return err
	}
	return c.wasmException(tag, payload, err)
}

// wasmException is the exception that code gets of a JavaScript one.
func (c *Context) wasmException(tag *wasm.Tag, payload []uint64, err error) error {
	exc := c.wasmAgent().heap.NewException(tag, payload)
	exc.Data = err
	return exc
}

// ---------------------------------------------------------------------------
// Instances

// wasmInstantiate instantiates a module with its imports, in import order:
// for a function a JavaScript function, or {suspending: fn}; for the others
// their handles. Those that the module's options provide are not among them
// (wasm_strings.go). It returns the exports, in export order: an exported
// function, or the handle of the others.
func (c *Context) wasmInstantiate(wm *wasmModule, args []js.Value) ([]js.Value, error) {
	m := wm.Module
	s := c.page.b.wasmStore()
	imports := make([]wasm.Extern, len(m.Imports))
	link := func(i int, msg string) error {
		im := m.Imports[i]
		return &wasmError{"LinkError", "Import #" + strconv.Itoa(i) + " \"" + im.Module + "\" \"" + im.Name + "\": " + msg}
	}
	next := 0
	for i := range m.Imports {
		im := &m.Imports[i]
		if imports[i] = c.wasmProvided(wm, i); imports[i] != nil {
			continue
		}
		arg := args[next]
		next++
		if im.Kind == wasm.KindFunc {
			if f := c.page.wasmFuncs.Get(arg.Object()); f != nil {
				imports[i] = f
			} else if _, ok := assertFunction(arg); ok {
				imports[i] = im.NewHostFunc(c.wasmHostFunc(arg, &im.Func, false))
			} else if o, ok := asObj(arg); ok {
				imports[i] = im.NewHostFunc(c.wasmHostFunc(jsGet(o, "suspending"), &im.Func, true))
			} else {
				return nil, link(i, "function import requires a callable")
			}
			continue
		}
		ex, ok := s.get(int64(toNum(arg))).(wasm.Extern)
		if !ok || ex.Kind() != im.Kind {
			return nil, link(i, map[wasm.ExternKind]string{
				wasm.KindMemory: "memory import must be a WebAssembly.Memory object",
				wasm.KindTable:  "table import requires a WebAssembly.Table",
				wasm.KindGlobal: "global import must be a number, valid Wasm reference, or WebAssembly.Global object",
				wasm.KindTag:    "tag import requires a WebAssembly.Tag",
			}[im.Kind])
		}
		imports[i] = ex
	}
	inst, err := m.Instantiate(imports, c.wasmThread())
	c.wasmRefreshBuffers()
	if err != nil {
		var le *wasm.LinkError
		if errors.As(err, &le) {
			if le.Index >= 0 {
				return nil, link(le.Index, le.Msg)
			}
			return nil, &wasmError{"LinkError", le.Msg}
		}
		return nil, err
	}
	c.wasm.instances = append(c.wasm.instances, inst)
	out := make([]js.Value, len(m.Exports))
	for i, ex := range inst.Exports() {
		switch ex := ex.(type) {
		case *wasm.Func:
			out[i] = c.wasmFunction(ex, int(m.Exports[i].Index))
		case *wasm.Memory:
			if ex.Shared() {
				out[i] = js.Number(float64(s.handle(ex))) // other agents may use it
				break
			}
			out[i] = js.Number(float64(c.wasmOwn(ex)))
		default:
			out[i] = js.Number(float64(c.wasmOwn(ex)))
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Memories

// wasmBuffer is a Memory's buffer in a realm, valid while the memory keeps
// its size.
type wasmBuffer struct {
	c    *Context
	mem  *wasm.Memory
	ab   *js.Object
	size int
}

// wasmMemoryBuffer is the realm's buffer of a memory: an ArrayBuffer over
// the memory's bytes (a SharedArrayBuffer for a shared memory).
func (c *Context) wasmMemoryBuffer(m *wasm.Memory) *js.Object {
	p := c.page
	data := m.Bytes()
	for _, b := range p.wasmBuffers {
		if b.c == c && b.mem == m && b.size == len(data) && !b.ab.IsDetached() {
			return b.ab
		}
	}
	c.wasmRefreshBuffers()
	var ab *js.Object
	if m.Shared() {
		ab = c.realm().NewSharedArrayBuffer(data[:len(data):len(data)])
	} else {
		ab = c.realm().NewArrayBuffer(data[:len(data):len(data)])
		ab.PreventTransfer(m)
	}
	p.wasmBuffers = append(p.wasmBuffers, &wasmBuffer{c: c, mem: m, ab: ab, size: len(data)})
	return ab
}

// wasmRefreshBuffers detaches the buffers of memories that grew (their
// bytes may have moved): the next read of buffer makes a new one.
func (c *Context) wasmRefreshBuffers() {
	p := c.page
	if p == nil || len(p.wasmBuffers) == 0 {
		return
	}
	kept := p.wasmBuffers[:0]
	for _, b := range p.wasmBuffers {
		if b.c.disposed || b.ab.IsDetached() {
			continue
		}
		if len(b.mem.Bytes()) != b.size {
			if !b.mem.Shared() {
				_ = b.ab.Detach()
			}
			continue
		}
		kept = append(kept, b)
	}
	p.wasmBuffers = kept
}

// wasmDispose lets go of what the realm instantiated and made (a module
// or a shared memory, which another agent may use, stays).
func (c *Context) wasmDispose() {
	for _, in := range c.wasm.instances {
		in.Close()
	}
	for _, o := range c.wasm.funcs {
		c.page.wasmFuncs.Delete(o)
	}
	if a := c.wasm.agent; a != nil {
		if a.realms--; a.realms == 0 {
			c.page.wasm = nil // the heap goes with the last realm
		} else if len(c.wasm.instances) > 0 {
			a.heap.Release()
		}
	}
	c.wasm.instances, c.wasm.funcs = nil, nil
	c.page.b.wasmStore().drop(c.wasm.handles)
	c.wasm.handles = nil
}

// ---------------------------------------------------------------------------
// JavaScript Promise Integration
//
// A promising export runs on a thread of its own. When a Suspending import
// returns a promise, the thread suspends: the call returns, the loop goes
// on, and the promise's settling resumes the thread. A Suspending import
// called with JavaScript frames between it and the promising export (or
// outside one) cannot suspend: SuspendError.

type jspiRun struct {
	c       *Context
	t       *wasm.Thread
	results []wasm.ValType
	resolve func(js.Value)
	reject  func(js.Value)
	pending js.Value // the promise of the suspending import's results
}

// step goes on after the thread returned res, err: it waits for the
// promise of a suspension, or settles the call's promise.
func (run *jspiRun) step(res []uint64, err error) {
	c := run.c
	c.wasmRefreshBuffers()
	if err == wasm.ErrSuspended {
		onValue := newFn(c.realm(), "", func(call *js.Call) (js.Value, error) {
			if c.disposed {
				return js.Undefined, nil
			}
			types := run.t.SuspendedResults()
			bits := make([]uint64, 2*len(types))
			if err := c.wasmSetResults(types, bits, call.Arg(0)); err != nil {
				run.step(run.t.Resume(nil, c.wasmFromJS(c.wasmJSErr(err))))
				return js.Undefined, nil
			}
			run.step(run.t.Resume(bits, nil))
			return js.Undefined, nil
		})
		onError := newFn(c.realm(), "", func(call *js.Call) (js.Value, error) {
			if !c.disposed {
				run.step(run.t.Resume(nil, c.wasmFromJS(js.Throw(call.Arg(0)))))
			}
			return js.Undefined, nil
		})
		p := run.pending
		run.pending = js.Undefined
		if then, ok := assertFunction(jsGetv(p, "then")); ok {
			_, _ = then(p, onValue, onError)
		}
		return
	}
	if err != nil {
		run.reject(jsErrorValue(c.realm(), c.wasmJSErr(err)))
		return
	}
	v, err := c.wasmReturn(run.results, res)
	if err != nil {
		run.reject(c.wasmErrorValue(err))
		return
	}
	run.resolve(v)
}

// wasmCallPromising starts a promising call of the exported function fn:
// a promise of its results.
func (c *Context) wasmCallPromising(fn js.Value, arg func(int) js.Value) js.Value {
	p, resolve, reject := c.realm().NewPromise()
	f := c.page.wasmFuncs.Get(fn.Object())
	if f == nil || f.Instance() == nil {
		reject(c.wasmErrorValue(&wasmError{"TypeError", "WebAssembly.promising(): Argument 0 must be a WebAssembly exported function"}))
		return p.Value()
	}
	ft := f.Type()
	params, err := c.wasmArgs(ft.Params, arg, nil)
	if err != nil {
		reject(jsErrorValue(c.realm(), c.wasmJSErr(err)))
		return p.Value()
	}
	t := c.newWasmThread()
	run := &jspiRun{c: c, t: t, results: ft.Results, resolve: resolve, reject: reject}
	t.Data = run
	run.step(t.Start(f, params...))
	return p.Value()
}

// jsErrorValue is the value a JavaScript exception threw.
func jsErrorValue(re *js.Realm, err error) js.Value {
	var ex *js.Exception
	if errors.As(err, &ex) {
		return ex.Value()
	}
	if tv, ok := err.(interface{ JSValue(*js.Realm) js.Value }); ok {
		return tv.JSValue(re)
	}
	return js.Str(err.Error())
}
