package browser

import (
	"errors"
	"math"
	"strconv"
	"sync"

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

type wasmStore struct {
	mu    sync.Mutex
	seq   int64
	objs  map[int64]any // *wasm.Module, *wasm.Memory, *wasm.Table, *wasm.Global, *wasm.Tag
	ids   map[any]int64
	jsTag *wasm.Tag // WebAssembly.JSTag
}

// wasmRealm is a realm's WebAssembly state.
type wasmRealm struct {
	thread    *wasm.Thread     // runs the realm's calls into code
	instances []*wasm.Instance // closed with the realm
	handles   []int64          // the handles of what the realm made, dropped with it
	funcs     map[*wasm.Func]*js.Object
	helpers   map[string]callable // of wasm.js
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
func (s *wasmStore) compile(bin []byte) (int64, error) {
	m, err := wasm.Compile(bin)
	if err != nil {
		return 0, &wasmError{"CompileError", err.Error()}
	}
	return s.handle(m), nil
}

// wasmThread is the thread that runs the realm's calls.
func (c *Context) wasmThread() *wasm.Thread {
	if c.wasm.thread == nil {
		c.wasm.thread = c.newWasmThread()
	}
	return c.wasm.thread
}

func (c *Context) newWasmThread() *wasm.Thread {
	t := wasm.NewThread()
	t.Data = c
	rt := c.rt
	t.Interrupt = func() error { return rt.CheckInterrupt() }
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
	case wasm.ExternRef:
		return c.externOf(v), nil
	case wasm.FuncRef:
		if v.IsNull() {
			return 0, nil
		}
		if f := c.page.wasmFuncs[v.Object()]; f != nil {
			return f.Ref(), nil
		}
	}
	return 0, errIncompatible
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
	case wasm.ExternRef:
		if bits == 0 {
			return js.Null, nil
		}
		return c.page.wasmExterns[bits], nil
	case wasm.FuncRef:
		if f := wasm.FuncOf(bits); f != nil {
			return c.wasmFunction(f, -1), nil
		}
		return js.Null, nil
	}
	return js.Undefined, errIncompatible
}

// externKey is what tells primitives apart for their externrefs.
type externKey struct {
	k js.Kind
	n uint64
	s string
}

// externOf is v's externref: one for each object, and for each primitive
// value but symbols, of the page.
func (c *Context) externOf(v js.Value) uint64 {
	if v.IsNull() {
		return 0
	}
	p := c.page
	var key any
	switch v.Kind() {
	case js.KindObject:
		key = v.Object()
	case js.KindNumber:
		f := v.Float()
		switch {
		case f == 0:
			f = 0 // SameValueZero
		case f != f:
			f = math.NaN()
		}
		key = externKey{k: js.KindNumber, n: math.Float64bits(f)}
	case js.KindString:
		s, _ := v.AsString()
		key = externKey{k: js.KindString, s: s}
	case js.KindBool:
		key = externKey{k: js.KindBool, n: uint64(toNum(v))}
	case js.KindUndefined, js.KindBigInt:
		key = externKey{k: v.Kind(), s: v.String()}
	}
	if id, ok := p.wasmExternIDs[key]; ok && key != nil {
		return id
	}
	if p.wasmExterns == nil {
		p.wasmExterns, p.wasmExternIDs = map[uint64]js.Value{}, map[any]uint64{}
	}
	p.wasmExternSeq++
	p.wasmExterns[p.wasmExternSeq] = v
	if key != nil {
		p.wasmExternIDs[key] = p.wasmExternSeq
	}
	return p.wasmExternSeq
}

// wasmArgs converts arguments to the bits of params.
func (c *Context) wasmArgs(params []wasm.ValType, arg func(int) js.Value, buf []uint64) ([]uint64, error) {
	for i, t := range params {
		b, err := c.toWasm(t, arg(i))
		if err != nil {
			return nil, err
		}
		buf = append(buf, b)
		if t == wasm.V128 {
			buf = append(buf, 0)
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
	for i, t := range types {
		v, err := o.GetIndex(i)
		if err != nil {
			return err
		}
		if stack[i], err = c.toWasm(t, v); err != nil {
			return err
		}
	}
	return nil
}

func typeString(ts []wasm.ValType) string {
	b := make([]byte, len(ts))
	for i, t := range ts {
		b[i] = byte(t)
	}
	return string(b)
}

func typesOf(s string) []wasm.ValType {
	ts := make([]wasm.ValType, len(s))
	for i := range len(s) {
		ts[i] = wasm.ValType(s[i])
	}
	return ts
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
	v := newFnN(c.realm(), strconv.Itoa(index), len(ft.Params), func(call *js.Call) (js.Value, error) {
		var buf [8]uint64
		args, err := c.wasmArgs(ft.Params, call.Arg, buf[:0])
		if err != nil {
			return js.Undefined, c.wasmJSErr(err)
		}
		res, err := c.wasmThread().Call(f, args...)
		c.wasmRefreshBuffers()
		if err != nil {
			return js.Undefined, c.wasmJSErr(err)
		}
		v, err := c.wasmReturn(ft.Results, res)
		if err != nil {
			return js.Undefined, c.wasmJSErr(err)
		}
		return v, nil
	})
	o := v.Object()
	if c.wasm.funcs == nil {
		c.wasm.funcs = map[*wasm.Func]*js.Object{}
	}
	c.wasm.funcs[f] = o
	if c.page.wasmFuncs == nil {
		c.page.wasmFuncs = map[*js.Object]*wasm.Func{}
	}
	c.page.wasmFuncs[o] = f
	return v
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
		return &wasm.Exception{Tag: s.jsTag, Payload: []uint64{c.externOf(v)}, Data: err}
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
	return &wasm.Exception{Tag: tag, Payload: payload, Data: err}
}

// ---------------------------------------------------------------------------
// Instances

// wasmInstantiate instantiates a module with its imports, in import order:
// for a function a JavaScript function, or {suspending: fn}; for the others
// their handles. It returns the exports, in export order: an exported
// function, or the handle of the others.
func (c *Context) wasmInstantiate(m *wasm.Module, args []js.Value) ([]js.Value, error) {
	s := c.page.b.wasmStore()
	imports := make([]wasm.Extern, len(m.Imports))
	link := func(i int, msg string) error {
		im := m.Imports[i]
		return &wasmError{"LinkError", "Import #" + strconv.Itoa(i) + " \"" + im.Module + "\" \"" + im.Name + "\": " + msg}
	}
	for i, im := range m.Imports {
		arg := args[i]
		if im.Kind == wasm.KindFunc {
			if f := c.page.wasmFuncs[arg.Object()]; f != nil {
				imports[i] = f
			} else if _, ok := assertFunction(arg); ok {
				imports[i] = wasm.NewHostFunc(im.Func, c.wasmHostFunc(arg, &im.Func, false))
			} else if o, ok := asObj(arg); ok {
				imports[i] = wasm.NewHostFunc(im.Func, c.wasmHostFunc(jsGet(o, "suspending"), &im.Func, true))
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
		delete(c.page.wasmFuncs, o)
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
	f := c.page.wasmFuncs[fn.Object()]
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
