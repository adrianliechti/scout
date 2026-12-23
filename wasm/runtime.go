package wasm

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"
)

// An Extern is a function, table, memory, global or tag: what an instance
// imports and exports.
type Extern interface {
	Kind() ExternKind
}

// A HostFunc is a function of the embedder. stack holds its arguments
// when it is called, and it leaves its results there: stack has room for
// whichever are more. An i32 or f32 is in the low 32 bits of its word, a
// v128 takes two words, a reference is its handle (Func.Ref, Exception.Ref,
// or the embedder's own for an externref; 0 is null).
//
// The error it returns: an *Exception is thrown in the calling code, which
// may catch it; ErrSuspend suspends the thread (Thread.CanSuspend); any
// other error unwinds the code to the embedder that called it.
type HostFunc func(t *Thread, stack []uint64) error

// ErrSuspend, returned by a HostFunc, suspends a suspendable thread
// (Thread.Start) until it is resumed with the function's results.
var ErrSuspend = errors.New("wasm: suspend")

// ---------------------------------------------------------------------------
// Functions

// A Func is a function of an instance or of the embedder.
type Func struct {
	typ  *FuncType
	tid  uint32    // the id of its type
	inst *Instance // nil for a host function
	code *funcCode
	host HostFunc
	// Compiled code: where the function begins, and its instance's
	// context (native.go); 0 for a function that is interpreted. The first
	// is of the threads that may use the instance at once (machine).
	native uintptr
	nctx   uintptr
	marked int // the last collection that found a reference (Heap.Release)
}

func (*Func) Kind() ExternKind { return KindFunc }

// Type is the function's signature.
func (f *Func) Type() *FuncType { return f.typ }

// Index is the function's index in its module, or -1 for a host function.
func (f *Func) Index() int {
	if f.code == nil {
		return -1
	}
	return int(f.code.index)
}

// machine is f.native.
func (f *Func) machine() uintptr { return atomic.LoadUintptr(&f.native) }

// Instance is the instance that the function is of (nil for a host
// function).
func (f *Func) Instance() *Instance { return f.inst }

// NewHostFunc makes a function of the embedder.
func NewHostFunc(t FuncType, fn HostFunc) *Func { return newHostFunc(typeAt(typeID(t)), fn) }

// NewHostFunc makes a function of the embedder of just the type that the
// import asks for.
func (im *Import) NewHostFunc(fn HostFunc) *Func { return newHostFunc(im.typ, fn) }

func newHostFunc(d *typeDef, fn HostFunc) *Func { return &Func{typ: &d.fn, tid: d.id, host: fn} }

// A reference to a function, a funcref that is not null, is the address of
// its Func. Go's collector does not see it, so that something else has to
// hold on to the function while there may be one: a heap (Heap.FuncRef).

func (f *Func) addr() uint64 { return uint64(uintptr(unsafe.Pointer(f))) }

// FuncOf is the function of a reference, nil for null.
func FuncOf(ref uint64) *Func {
	p := uintptr(ref)
	return *(**Func)(unsafe.Pointer(&p))
}

// ---------------------------------------------------------------------------
// Memories

const pageSize = 65536

// The words of an instance's context (Instance.ctx), what compiled code
// reaches of it.
const (
	ctxMem     = iota // the address of the memory's bytes
	ctxMemLen         // and their number (Memory.tell)
	ctxFuncs          // the address of the instance's functions ([]*Func)
	ctxTables         // and tables ([]*Table)
	ctxHeap           // the address of the heap's run (Heap.nat)
	ctxGlobals        // the address of each global's value
)

// A Memory is a linear memory. A shared memory never moves: it takes the
// address space of its maximum at once, and may be used from several
// goroutines.
type Memory struct {
	mu     sync.Mutex
	buf    []byte // not shared: its bytes
	all    []byte // shared: the bytes it may grow to
	size   atomic.Uint64
	limits Limits
	// The contexts of the instances that use it, for compiled code: they have
	// the address of its bytes and their length, which another goroutine may
	// change for a shared memory.
	ctxs []weak.Pointer[uint64]
	some int // how many were left when the dead ones were last removed
}

func (*Memory) Kind() ExternKind { return KindMemory }

// NewMemory makes a memory of l.Min pages that grows to l.Max.
func NewMemory(l Limits) (*Memory, error) {
	if l.Min > maxPages || l.HasMax && (l.Max > maxPages || l.Max < l.Min) {
		return nil, errors.New("wasm: invalid memory limits")
	}
	if l.Shared && !l.HasMax {
		return nil, errors.New("wasm: shared memory must have a maximum")
	}
	m := &Memory{limits: l}
	size := l.Min * pageSize
	if l.Shared {
		if l.Max*pageSize > uint64(math.MaxInt) {
			return nil, errors.New("wasm: could not allocate memory")
		}
		m.all = make([]byte, l.Max*pageSize)
	} else {
		if size > uint64(math.MaxInt) {
			return nil, errors.New("wasm: could not allocate memory")
		}
		m.buf = make([]byte, size)
	}
	m.size.Store(size)
	return m, nil
}

// attach has ctx, an instance's context, follow the memory.
func (m *Memory) attach(ctx []uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.ctxs) >= 2*m.some+8 {
		m.ctxs = slices.DeleteFunc(m.ctxs, func(w weak.Pointer[uint64]) bool { return w.Value() == nil })
		m.some = len(m.ctxs)
	}
	m.ctxs = append(m.ctxs, weak.Make(&ctx[ctxMem]))
	m.tell(&ctx[ctxMem])
}

// tell writes where the memory is, and its length, to a context.
func (m *Memory) tell(ctx *uint64) {
	b := m.buf
	if m.all != nil {
		b = m.all
	}
	words := (*[2]uint64)(unsafe.Pointer(ctx)) // ctxMem, ctxMemLen
	if cap(b) > 0 {
		words[0] = uint64(uintptr(unsafe.Pointer(&b[:1][0])))
	}
	atomic.StoreUint64(&words[1], m.size.Load())
}

// Type is the memory's limits (Min as declared).
func (m *Memory) Type() Limits { return m.limits }

// Shared reports whether the memory is shared.
func (m *Memory) Shared() bool { return m.limits.Shared }

// Bytes is the memory. Those of a memory that is not shared move when it
// grows.
func (m *Memory) Bytes() []byte {
	if m.all != nil {
		return m.all[:m.size.Load()]
	}
	return m.buf
}

// Pages is the memory's size in pages.
func (m *Memory) Pages() uint64 { return m.size.Load() / pageSize }

// Grow adds delta pages: it returns the size before, or false if the
// memory cannot grow that much.
func (m *Memory) Grow(delta uint64) (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	size := m.size.Load()
	prev := size / pageSize
	max := uint64(maxPages)
	if m.limits.HasMax {
		max = m.limits.Max
	}
	if delta > max || prev+delta > max {
		return prev, false
	}
	if delta == 0 {
		return prev, true
	}
	n := (prev + delta) * pageSize
	if n > uint64(math.MaxInt) {
		return prev, false
	}
	if m.all == nil {
		if n <= uint64(cap(m.buf)) {
			m.buf = m.buf[:n]
		} else {
			c := uint64(cap(m.buf)) * 2
			if c < n {
				c = n
			}
			if c > max*pageSize {
				c = max * pageSize
			}
			if c > uint64(math.MaxInt) {
				c = n
			}
			nb := make([]byte, n, c)
			copy(nb, m.buf)
			m.buf = nb
		}
	}
	m.size.Store(n)
	for _, w := range m.ctxs {
		if ctx := w.Value(); ctx != nil {
			m.tell(ctx)
		}
	}
	return prev, true
}

// ---------------------------------------------------------------------------
// Tables

// maxTableSize is the most elements a table may have (V8's limit).
const maxTableSize = 10000000

// A Table is a table of references.
type Table struct {
	typ   TableType
	elems []uint64
	// The functions of a table of functions (nil for null), which has no
	// elems: compiled code calls through them, and Go's collector sees them.
	funcs  []*Func
	isFunc bool
	heap   *Heap // that knows of it
}

func (*Table) Kind() ExternKind { return KindTable }

// NewTable makes a table of t.Min elements init.
func NewTable(t TableType, init uint64) (*Table, error) {
	if t.Min > maxTableSize || t.HasMax && t.Max < t.Min {
		return nil, errors.New("wasm: invalid table limits")
	}
	tb := &Table{typ: t, isFunc: t.Elem.Top() == FuncRef}
	tb.Grow(uint32(t.Min), init)
	return tb, nil
}

func (t *Table) size() uint64 { return uint64(len(t.elems) + len(t.funcs)) }

// fill sets elements [i, i+n) to v.
func (t *Table) fill(i, n, v uint64) {
	if t.isFunc {
		fs, f := t.funcs[i:i+n], FuncOf(v)
		for j := range fs {
			fs[j] = f
		}
		return
	}
	es := t.elems[i : i+n]
	for j := range es {
		es[j] = v
	}
}

// copyFrom copies n elements of src from s on to d on.
func (t *Table) copyFrom(d uint64, src *Table, s, n uint64) {
	if t.isFunc {
		copy(t.funcs[d:d+n], src.funcs[s:s+n])
	} else {
		copy(t.elems[d:d+n], src.elems[s:s+n])
	}
}

// put sets elements from d on to refs.
func (t *Table) put(d uint64, refs []uint64) {
	if !t.isFunc {
		copy(t.elems[d:], refs)
		return
	}
	for i, r := range refs {
		t.funcs[d+uint64(i)] = FuncOf(r)
	}
}

// Type is the table's type (Min as declared).
func (t *Table) Type() TableType { return t.typ }

// Size is how many elements the table has.
func (t *Table) Size() uint32 { return uint32(t.size()) }

// Get is element i.
func (t *Table) Get(i uint32) (uint64, bool) {
	if uint64(i) >= t.size() {
		return 0, false
	}
	if t.isFunc {
		if f := t.funcs[i]; f != nil {
			return f.addr(), true
		}
		return 0, true
	}
	return t.elems[i], true
}

// Set sets element i.
func (t *Table) Set(i uint32, v uint64) bool {
	if uint64(i) >= t.size() {
		return false
	}
	t.fill(uint64(i), 1, v)
	return true
}

// Grow adds n elements init: it returns the size before, or false if the
// table cannot grow that much.
func (t *Table) Grow(n uint32, init uint64) (uint32, bool) {
	prev := t.size()
	max := uint64(maxTableSize)
	if t.typ.HasMax && t.typ.Max < max {
		max = t.typ.Max
	}
	if prev+uint64(n) > max {
		return uint32(prev), false
	}
	if t.isFunc {
		t.funcs = append(t.funcs, make([]*Func, n)...)
	} else {
		t.elems = append(t.elems, make([]uint64, n)...)
	}
	if init != 0 {
		t.fill(prev, uint64(n), init)
	}
	return uint32(prev), true
}

// ---------------------------------------------------------------------------
// Globals and tags

// A Global is a global variable.
type Global struct {
	typ     GlobalType
	val, hi uint64
	heap    *Heap // that knows of it
}

func (*Global) Kind() ExternKind { return KindGlobal }

// NewGlobal makes a global of value v.
func NewGlobal(t GlobalType, v uint64) *Global { return &Global{typ: t, val: v} }

// Type is the global's type.
func (g *Global) Type() GlobalType { return g.typ }

// Get is the global's value (a v128's low half).
func (g *Global) Get() uint64 { return g.val }

// Set sets the global's value.
func (g *Global) Set(v uint64) { g.val = v }

// A Tag is the tag of exceptions.
type Tag struct {
	typ  *FuncType
	tid  uint32
	refs bool // some of the values are references
}

func (*Tag) Kind() ExternKind { return KindTag }

// NewTag makes a tag of exceptions with these values.
func NewTag(params []ValType) *Tag {
	return newTag(typeAt(typeID(FuncType{Params: append([]ValType{}, params...)})))
}

func newTag(d *typeDef) *Tag {
	return &Tag{typ: &d.fn, tid: d.id, refs: slices.ContainsFunc(d.fn.Params, ValType.IsRef)}
}

// Params are the types of the values of the tag's exceptions.
func (t *Tag) Params() []ValType { return t.typ.Params }

// An Exception is a WebAssembly exception: its tag and its values. Data is
// the embedder's (the JavaScript value it stands for).
type Exception struct {
	Tag     *Tag
	Payload []uint64
	Data    any
	heap    *Heap // whose reference, an exnref, is ref (Heap.exnRef)
	ref     uint64
}

func (e *Exception) Error() string { return "wasm: uncaught exception" }

// NewException makes an exception with the values of payload, whose
// references are of the heap.
func (h *Heap) NewException(tag *Tag, payload []uint64) *Exception {
	e := &Exception{Tag: tag, Payload: payload}
	if tag.refs {
		h.mu.Lock()
		h.thrown.add(e)
		h.mu.Unlock()
	}
	return e
}

// ---------------------------------------------------------------------------
// Instances

// An Instance is a module's functions with their state.
type Instance struct {
	Module  *Module
	funcs   []*Func
	tables  []*Table
	mems    []*Memory
	globals []*Global
	tags    []*Tag
	elems   [][]uint64 // passive element segments (nil when dropped)
	datas   [][]byte   // passive data segments (nil when dropped)
	exports []Extern
	mem     *Memory  // memory 0
	ctx     []uint64 // what compiled code reaches of the instance (native.go)
	heap    *Heap
	pinned  bool // the heap holds on to it (Heap.pin)
	closed  bool
}

// Exports are the instance's exports, in the order of the module's.
func (in *Instance) Exports() []Extern { return in.exports }

// Export is the export of that name, or nil.
func (in *Instance) Export(name string) Extern {
	for i, e := range in.Module.Exports {
		if e.Name == name {
			return in.exports[i]
		}
	}
	return nil
}

// Heap is the heap that the instance's references are of.
func (in *Instance) Heap() *Heap { return in.heap }

// Close says that the embedder is done with the instance: its heap lets go
// of it once nothing refers to its functions (Heap.Release).
func (in *Instance) Close() { in.closed = true }

// ref is the reference of function i.
func (in *Instance) ref(i uint32) uint64 {
	f := in.funcs[i]
	if f.inst != nil && f.inst.pinned {
		return f.addr()
	}
	return in.heap.FuncRef(f)
}

// linkErr is a LinkError of import i, its message as V8 has it.
func linkErr(i int, _ *Import, format string, args ...any) error {
	return &LinkError{Index: i, Msg: fmt.Sprintf(format, args...)}
}

// Instantiate makes an instance of the module with its imports, in the
// module's order of them, and runs its start function on t (a new thread
// if t is nil), whose heap is the instance's. Imports that have references
// to structs, arrays or values of the embedder are to be of that heap too.
// Code that traps or throws while the instance is set up fails it with that
// error, after what it has done.
func (m *Module) Instantiate(imports []Extern, t *Thread) (*Instance, error) {
	if len(imports) != len(m.Imports) {
		return nil, &LinkError{Index: -1, Msg: fmt.Sprintf("module needs %d imports, got %d", len(m.Imports), len(imports))}
	}
	if t == nil {
		t = NewThread()
	}
	in := &Instance{Module: m, heap: t.heap}
	for i := range m.Imports {
		im := &m.Imports[i]
		ex := imports[i]
		if ex == nil || ex.Kind() != im.Kind {
			return nil, linkErr(i, im, "%s import requires a %s", im.Kind, im.Kind)
		}
		switch im.Kind {
		case KindFunc:
			f := ex.(*Func)
			if !isSub(f.tid, im.typ.id) {
				return nil, linkErr(i, im, "imported function does not match the expected type")
			}
			in.funcs = append(in.funcs, f)
		case KindTable:
			tb := ex.(*Table)
			if tb.typ.Elem != im.Table.Elem {
				return nil, linkErr(i, im, "imported table does not match the expected type")
			}
			if size := tb.size(); size < im.Table.Min {
				return nil, linkErr(i, im, "table import has %d elements which is smaller than the declared initial of %d", size, im.Table.Min)
			}
			if im.Table.HasMax {
				if !tb.typ.HasMax {
					return nil, linkErr(i, im, "table import has no maximum length, expected %d", im.Table.Max)
				}
				if tb.typ.Max > im.Table.Max {
					return nil, linkErr(i, im, "table import has a larger maximum size %d than the module's declared maximum %d", tb.typ.Max, im.Table.Max)
				}
			}
			in.heap.AddTable(tb)
			in.tables = append(in.tables, tb)
		case KindMemory:
			mem := ex.(*Memory)
			if mem.limits.Shared != im.Memory.Shared {
				return nil, linkErr(i, im, "mismatch in shared state of memory declaration and import")
			}
			if pages := mem.Pages(); pages < im.Memory.Min {
				return nil, linkErr(i, im, "memory import has %d pages which is smaller than the declared initial of %d", pages, im.Memory.Min)
			}
			if im.Memory.HasMax {
				if !mem.limits.HasMax {
					return nil, linkErr(i, im, "memory import has no maximum limit, expected at most %d", im.Memory.Max)
				}
				if mem.limits.Max > im.Memory.Max {
					return nil, linkErr(i, im, "memory import has a larger maximum size %d than the module's declared maximum %d", mem.limits.Max, im.Memory.Max)
				}
			}
			in.mems = append(in.mems, mem)
		case KindGlobal:
			g := ex.(*Global)
			if g.typ.Mutable != im.Global.Mutable {
				return nil, linkErr(i, im, "imported global does not match the expected mutability")
			}
			if g.typ.Type != im.Global.Type && (g.typ.Mutable || !matches(g.typ.Type, im.Global.Type)) {
				return nil, linkErr(i, im, "imported global does not match the expected type")
			}
			in.heap.AddGlobal(g)
			in.globals = append(in.globals, g)
		case KindTag:
			tg := ex.(*Tag)
			if tg.tid != im.typ.id {
				return nil, linkErr(i, im, "imported tag does not match the expected signature")
			}
			in.tags = append(in.tags, tg)
		}
	}
	fs := make([]Func, len(m.code))
	for i, code := range m.code {
		d := m.types[m.funcs[m.importedFuncs+i]]
		fs[i] = Func{typ: &d.fn, tid: d.id, inst: in, code: code, native: m.address(i)}
		in.funcs = append(in.funcs, &fs[i])
	}
	for _, l := range m.mems[m.importedMems:] {
		mem, err := NewMemory(l)
		if err != nil {
			return nil, &LinkError{Index: -1, Msg: "could not allocate memory"}
		}
		in.mems = append(in.mems, mem)
	}
	if len(in.mems) > 0 {
		in.mem = in.mems[0]
	}
	for _, g := range m.globals[m.importedGlobals:] {
		v, hi, err := in.eval(g.init)
		if err != nil {
			return nil, err
		}
		gl := &Global{typ: g.GlobalType, val: v, hi: hi}
		in.heap.AddGlobal(gl)
		in.globals = append(in.globals, gl)
	}
	for _, tt := range m.tables[m.importedTables:] {
		init, _, err := in.eval(tt.init)
		if err != nil {
			return nil, err
		}
		tb, err := NewTable(tt.TableType, init)
		if err != nil {
			return nil, &LinkError{Index: -1, Msg: "could not allocate table"}
		}
		in.heap.AddTable(tb)
		in.tables = append(in.tables, tb)
	}
	for _, ti := range m.tags[m.importedTags:] {
		in.tags = append(in.tags, newTag(m.types[ti]))
	}
	in.setupNative()
	in.exports = make([]Extern, len(m.Exports))
	for i, e := range m.Exports {
		switch e.Kind {
		case KindFunc:
			in.exports[i] = in.funcs[e.Index]
		case KindTable:
			in.exports[i] = in.tables[e.Index]
		case KindMemory:
			in.exports[i] = in.mems[e.Index]
		case KindGlobal:
			in.exports[i] = in.globals[e.Index]
		case KindTag:
			in.exports[i] = in.tags[e.Index]
		}
	}
	in.elems = make([][]uint64, len(m.elems))
	for i, s := range m.elems {
		refs := make([]uint64, len(s.items))
		if s.mode != segDeclarative {
			for j, e := range s.items {
				var err error
				if refs[j], _, err = in.eval(e); err != nil {
					return nil, err
				}
			}
		}
		in.elems[i] = refs
	}
	in.heap.mu.Lock()
	in.heap.instances.add(in)
	in.heap.mu.Unlock()
	in.datas = make([][]byte, len(m.datas))
	for i, s := range m.datas {
		in.datas[i] = s.bytes
	}
	for i, s := range m.elems {
		switch s.mode {
		case segActive:
			off, _, err := in.eval(s.offset)
			if err != nil {
				return nil, err
			}
			if err := in.tableInit(s.table, uint32(i), uint32(off), 0, uint32(len(s.items))); err != nil {
				return nil, err
			}
			in.elems[i] = nil
		case segDeclarative:
			in.elems[i] = nil
		}
	}
	for i, s := range m.datas {
		if s.mode == segActive {
			off, _, err := in.eval(s.offset)
			if err != nil {
				return nil, err
			}
			if err := in.memoryInit(uint32(i), uint32(off), 0, uint32(len(s.bytes))); err != nil {
				return nil, err
			}
			in.datas[i] = nil
		}
	}
	if m.start >= 0 {
		if _, err := t.Call(in.funcs[m.start]); err != nil {
			return nil, err
		}
	}
	return in, nil
}

// eval evaluates a constant expression (null if it is nil).
func (in *Instance) eval(e constExpr) (uint64, uint64, error) {
	var room [8][2]uint64
	stack := room[:0]
	push := func(v, hi uint64) { stack = append(stack, [2]uint64{v, hi}) }
	pop := func() uint64 {
		v := stack[len(stack)-1][0]
		stack = stack[:len(stack)-1]
		return v
	}
	for _, op := range e {
		switch op.op {
		case 0x41, 0x42, 0x43, 0x44, 0xfd:
			push(op.val, op.hi)
		case 0x23:
			g := in.globals[op.val]
			push(g.val, g.hi)
		case 0xd0:
			push(0, 0)
		case 0xd2:
			push(in.ref(uint32(op.val)), 0)
		case 0x6a:
			y, x := pop(), pop()
			push(uint64(uint32(x)+uint32(y)), 0)
		case 0x6b:
			y, x := pop(), pop()
			push(uint64(uint32(x)-uint32(y)), 0)
		case 0x6c:
			y, x := pop(), pop()
			push(uint64(uint32(x)*uint32(y)), 0)
		case 0x7c:
			y, x := pop(), pop()
			push(x+y, 0)
		case 0x7d:
			y, x := pop(), pop()
			push(x-y, 0)
		case 0x7e:
			y, x := pop(), pop()
			push(x*y, 0)
		case constGC + 0, constGC + 1:
			// no collection comes between here and where the object goes
			d := in.Module.types[op.val]
			ref := in.heap.alloc(d, uint64(d.size))
			if ref == 0 {
				return 0, 0, trap(TrapOutOfMemory)
			}
			if op.op == constGC+0 {
				vals := stack[len(stack)-len(d.fields):]
				for i := range d.fields {
					f := &d.fields[i]
					storeField(ref+uint64(f.off), fieldKind(f, false), vals[i][0], vals[i][1])
				}
				stack = stack[:len(stack)-len(d.fields)]
			}
			push(ref, 0)
		case constGC + 6, constGC + 7, constGC + 8:
			d := in.Module.types[op.val]
			n := op.hi
			if op.op != constGC+8 {
				n = uint64(uint32(pop()))
			}
			ref, tc := in.heap.newArray(d, n)
			if tc != noTrap {
				return 0, 0, trap(tc)
			}
			f := &d.fields[0]
			switch op.op {
			case constGC + 6:
				v := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				fillArray(ref, f, 0, n, v[0], v[1])
			case constGC + 8:
				vals := stack[uint64(len(stack))-n:]
				for i, v := range vals {
					storeField(ref+arrayData+uint64(i)*uint64(f.size()), fieldKind(f, false), v[0], v[1])
				}
				stack = stack[:uint64(len(stack))-n]
			}
			push(ref, 0)
		case constGC + 28:
			push(I31(int32(uint32(pop()))), 0)
		}
	}
	if len(stack) == 0 {
		return 0, 0, nil
	}
	v := stack[len(stack)-1]
	return v[0], v[1], nil
}

func (in *Instance) tableInit(table, elem, d, s, n uint32) error {
	tb := in.tables[table]
	src := in.elems[elem]
	if uint64(s)+uint64(n) > uint64(len(src)) || uint64(d)+uint64(n) > tb.size() {
		return trap(TrapTableOutOfBounds)
	}
	tb.put(uint64(d), src[s:s+n])
	return nil
}

func (in *Instance) memoryInit(data, d, s, n uint32) error {
	src := in.datas[data]
	mem := in.mem.Bytes()
	if uint64(s)+uint64(n) > uint64(len(src)) || uint64(d)+uint64(n) > uint64(len(mem)) {
		return trap(TrapMemoryOutOfBounds)
	}
	copy(mem[d:uint64(d)+uint64(n)], src[s:s+n])
	return nil
}
