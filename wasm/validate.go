package wasm

import (
	"fmt"
	"runtime"
	"sync"
)

// Compile decodes, validates and compiles a module.
func Compile(bin []byte) (*Module, error) {
	m, err := decode(bin)
	if err != nil {
		return nil, err
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	if err := m.compileFuncs(); err != nil {
		return nil, err
	}
	m.compileNative()
	return m, nil
}

// Validate reports whether bin is a valid module.
func Validate(bin []byte) error {
	_, err := Compile(bin)
	return err
}

const (
	maxPages      = 65536
	maxTableElems = 1<<32 - 1
)

func invalid(format string, args ...any) error {
	return &CompileError{Msg: fmt.Sprintf(format, args...), Offset: -1}
}

func (m *Module) funcType(i uint32) *FuncType { return &m.types[m.funcs[i]].fn }

// tagType is the signature of a tag.
func (m *Module) tagType(i int) *FuncType { return &m.types[m.tags[i]].fn }

// checkFuncType checks type index t, of a function or a tag.
func (m *Module) checkFuncType(t uint32, tag bool) error {
	switch {
	case int(t) >= len(m.types):
		return invalid("unknown type %d", t)
	case m.types[t].kind != defFunc:
		return invalid("unknown type: type %d is not a function type", t)
	case tag && len(m.types[t].fn.Results) != 0:
		return invalid("non-empty tag result type")
	}
	return nil
}

// validate checks what is outside the functions' code.
func (m *Module) validate() error {
	for i, t := range m.types {
		if err := t.check(i); err != nil {
			return err
		}
	}
	for i := range m.Imports {
		im := &m.Imports[i]
		switch im.Kind {
		case KindFunc, KindTag:
			if err := m.checkFuncType(im.typeIdx, im.Kind == KindTag); err != nil {
				return err
			}
			im.typ = m.types[im.typeIdx]
			im.Func = im.typ.fn
		case KindTable:
			if err := checkTable(im.Table); err != nil {
				return err
			}
		case KindMemory:
			if err := checkMemory(im.Memory); err != nil {
				return err
			}
		}
	}
	for _, t := range m.funcs {
		if err := m.checkFuncType(t, false); err != nil {
			return err
		}
	}
	for _, t := range m.tables[m.importedTables:] {
		if err := checkTable(t.TableType); err != nil {
			return err
		}
		if t.init == nil {
			if !t.Elem.Nullable() {
				return invalid("type mismatch: table of non-nullable references must have an initializer")
			}
		} else if err := m.checkConst(t.init, t.Elem, m.importedGlobals); err != nil {
			return err
		}
	}
	for _, l := range m.mems[m.importedMems:] {
		if err := checkMemory(l); err != nil {
			return err
		}
	}
	if len(m.mems) > 1 {
		return invalid("multiple memories")
	}
	for _, t := range m.tags[m.importedTags:] {
		if err := m.checkFuncType(t, true); err != nil {
			return err
		}
	}
	for i, g := range m.globals[m.importedGlobals:] {
		if err := m.checkConst(g.init, g.Type, m.importedGlobals+i); err != nil {
			return err
		}
	}
	names := map[string]bool{}
	counts := [...]int{KindFunc: len(m.funcs), KindTable: len(m.tables), KindMemory: len(m.mems), KindGlobal: len(m.globals), KindTag: len(m.tags)}
	for _, e := range m.Exports {
		if names[e.Name] {
			return invalid("duplicate export name %q", e.Name)
		}
		names[e.Name] = true
		if uint64(e.Index) >= uint64(counts[e.Kind]) {
			return invalid("unknown %s %d", e.Kind, e.Index)
		}
	}
	if m.start >= 0 {
		if m.start >= len(m.funcs) {
			return invalid("unknown function %d", m.start)
		}
		if t := m.funcType(uint32(m.start)); len(t.Params) != 0 || len(t.Results) != 0 {
			return invalid("start function must not have parameters or results")
		}
	}
	for _, s := range m.elems {
		for _, e := range s.items {
			if err := m.checkConst(e, s.typ, len(m.globals)); err != nil {
				return err
			}
		}
		if s.mode == segActive {
			if int(s.table) >= len(m.tables) {
				return invalid("unknown table %d", s.table)
			}
			if !matches(s.typ, m.tables[s.table].Elem) {
				return invalid("type mismatch: element segment of %s in a table of %s", s.typ, m.tables[s.table].Elem)
			}
			if err := m.checkConst(s.offset, I32, len(m.globals)); err != nil {
				return err
			}
		}
	}
	for _, s := range m.datas {
		if s.mode == segActive {
			if int(s.mem) >= len(m.mems) {
				return invalid("unknown memory %d", s.mem)
			}
			if err := m.checkConst(s.offset, I32, len(m.globals)); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkTable(t TableType) error {
	if t.HasMax && t.Max < t.Min {
		return invalid("size minimum must not be greater than maximum")
	}
	return nil
}

func checkMemory(l Limits) error {
	if l.Min > maxPages {
		return invalid("memory size must be at most 65536 pages (4GiB)")
	}
	if l.HasMax && l.Max > maxPages {
		return invalid("memory size must be at most 65536 pages (4GiB)")
	}
	if l.HasMax && l.Max < l.Min {
		return invalid("size minimum must not be greater than maximum")
	}
	if l.Shared && !l.HasMax {
		return invalid("shared memory must have maximum")
	}
	return nil
}

// checkConst validates a constant expression that is to have type want
// and may use the first globals globals.
func (m *Module) checkConst(e constExpr, want ValType, globals int) error {
	var stack []ValType
	push := func(t ValType) { stack = append(stack, t) }
	pop := func(t ValType) bool {
		if len(stack) == 0 || !matches(stack[len(stack)-1], t) {
			return false
		}
		stack = stack[:len(stack)-1]
		return true
	}
	mismatch := invalid("type mismatch in constant expression")
	def := func(x uint64, kind defKind) (*typeDef, error) {
		if x >= uint64(len(m.types)) || m.types[x].kind != kind {
			return nil, invalid("unknown type %d", x)
		}
		return m.types[x], nil
	}
	for _, op := range e {
		switch op.op {
		case 0x41:
			push(I32)
		case 0x42:
			push(I64)
		case 0x43:
			push(F32)
		case 0x44:
			push(F64)
		case 0xfd:
			push(V128)
		case 0x23:
			if op.val >= uint64(globals) {
				return invalid("unknown global %d", op.val)
			}
			g := m.globals[op.val]
			if g.Mutable {
				return invalid("constant expression required")
			}
			push(g.Type)
		case 0xd0:
			push(ValType(op.val))
		case 0xd2:
			if op.val >= uint64(len(m.funcs)) {
				return invalid("unknown function %d", op.val)
			}
			push(m.types[m.funcs[op.val]].ref(false))
		case 0x6a, 0x6b, 0x6c:
			if !pop(I32) || !pop(I32) {
				return mismatch
			}
			push(I32)
		case 0x7c, 0x7d, 0x7e:
			if !pop(I64) || !pop(I64) {
				return mismatch
			}
			push(I64)
		case constGC + 0, constGC + 1:
			d, err := def(op.val, defStruct)
			if err != nil {
				return err
			}
			for i := len(d.fields) - 1; i >= 0; i-- {
				if op.op == constGC+0 && !pop(d.fields[i].val()) || op.op == constGC+1 && !defaultable(d.fields[i].typ) {
					return mismatch
				}
			}
			push(d.ref(false))
		case constGC + 6, constGC + 7, constGC + 8:
			d, err := def(op.val, defArray)
			if err != nil {
				return err
			}
			switch f := &d.fields[0]; op.op {
			case constGC + 6:
				if !pop(I32) || !pop(f.val()) {
					return mismatch
				}
			case constGC + 7:
				if !pop(I32) || !defaultable(f.typ) {
					return mismatch
				}
			default:
				if op.hi > maxFixedArray {
					return invalid("array.new_fixed length %d exceeds the limit of %d", op.hi, maxFixedArray)
				}
				for range op.hi {
					if !pop(f.val()) {
						return mismatch
					}
				}
			}
			push(d.ref(false))
		case constGC + 26, constGC + 27:
			from, to := ExternRef, AnyRef
			if op.op == constGC+27 {
				from, to = to, from
			}
			if len(stack) == 0 || !matches(stack[len(stack)-1], from) {
				return mismatch
			}
			stack[len(stack)-1] = to | stack[len(stack)-1]&nonNull
		case constGC + 28:
			if !pop(I32) {
				return mismatch
			}
			push(I31Ref.NonNull())
		}
	}
	if len(stack) != 1 || !matches(stack[0], want) {
		return mismatch
	}
	return nil
}

// maxFixedArray is the most operands of array.new_fixed (the JavaScript
// API's limit).
const maxFixedArray = 10000

// defaultable says whether t has a default value: zero, or null.
func defaultable(t ValType) bool { return !t.IsRef() || t.Nullable() }

// declaredRefs are the functions that ref.func may name: those named
// outside the functions' code, in element segments, exports and globals.
func (m *Module) declaredRefs() []bool {
	refs := make([]bool, len(m.funcs))
	mark := func(e constExpr) {
		for _, op := range e {
			if op.op == 0xd2 && op.val < uint64(len(refs)) {
				refs[op.val] = true
			}
		}
	}
	for _, g := range m.globals {
		mark(g.init)
	}
	for _, t := range m.tables {
		mark(t.init)
	}
	for _, s := range m.elems {
		for _, e := range s.items {
			mark(e)
		}
	}
	for _, e := range m.Exports {
		if e.Kind == KindFunc {
			refs[e.Index] = true
		}
	}
	return refs
}

// compileFuncs compiles the functions the module defines, several at a
// time for a module with many.
func (m *Module) compileFuncs() error {
	refs := m.declaredRefs()
	n := len(m.codes)
	m.code = make([]*funcCode, n)
	errs := make([]error, n)
	work := func(i int) {
		m.code[i], errs[i] = m.compileFunc(i, refs)
	}
	workers := min(runtime.GOMAXPROCS(0), n/64)
	if workers <= 1 {
		for i := range n {
			if work(i); errs[i] != nil {
				return errs[i]
			}
		}
		return nil
	}
	var wg sync.WaitGroup
	next := make(chan int, n)
	for i := range n {
		next <- i
	}
	close(next)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				work(i)
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
