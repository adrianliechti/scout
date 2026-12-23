package wasm

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// A ValType is the type of a value: a number, a vector or a reference. The
// types of numbers and vectors, and those of nullable references to a heap
// type that is not a module's, have the numbers that the binary format has
// for them. A reference that is not null has nonNull besides, and one to a
// type that a module defines (a function, struct or array type) is
// concreteRef with the type's process-wide id.
type ValType uint32

const (
	I32  ValType = 0x7f
	I64  ValType = 0x7e
	F32  ValType = 0x7d
	F64  ValType = 0x7c
	V128 ValType = 0x7b

	NullExnRef    ValType = 0x74 // of no exception: null
	NullFuncRef   ValType = 0x73 // of no function
	NullExternRef ValType = 0x72 // of nothing of the embedder's
	NullRef       ValType = 0x71 // of nothing of any
	FuncRef       ValType = 0x70
	ExternRef     ValType = 0x6f
	AnyRef        ValType = 0x6e
	EqRef         ValType = 0x6d
	I31Ref        ValType = 0x6c
	StructRef     ValType = 0x6b
	ArrayRef      ValType = 0x6a
	ExnRef        ValType = 0x69

	// packed fields and elements only
	packedI8  ValType = 0x78
	packedI16 ValType = 0x77
)

const (
	concreteRef  ValType = 0x64 // a reference to type t>>refIDShift
	recursiveRef ValType = 0x65 // the same within a group of types that has no ids yet: the type's place in the group
	bottomRef    ValType = 0x66 // the result of an instruction on references that no code reaches
	nonNull      ValType = 1 << 8
	refCode      ValType = 0xff
	refIDShift           = 9
	maxTypeID            = 1 << 20
)

// refTo is a reference to the type with an id.
func refTo(id uint32, nullable bool) ValType {
	t := concreteRef | ValType(id)<<refIDShift
	if !nullable {
		t |= nonNull
	}
	return t
}

// IsRef reports whether t is a reference type.
func (t ValType) IsRef() bool {
	c := t & refCode
	return c >= ExnRef && c <= NullExnRef || c == concreteRef || c == bottomRef
}

// Nullable reports whether t is a reference type that has null.
func (t ValType) Nullable() bool { return t.IsRef() && t&nonNull == 0 }

// NonNull is the reference type t without null.
func (t ValType) NonNull() ValType { return t | nonNull }

// OrNull is the reference type t with null.
func (t ValType) OrNull() ValType { return t &^ nonNull }

// def is the type that t refers to, nil if it is not a module's.
func (t ValType) def() *typeDef {
	if t&refCode != concreteRef {
		return nil
	}
	return typeAt(uint32(t >> refIDShift))
}

// Top is the reference type at the top of t's hierarchy, with null:
// anyref, funcref, externref or exnref. A reference is represented alike in
// all types of a hierarchy (doc.go).
func (t ValType) Top() ValType {
	switch t & refCode {
	case FuncRef, NullFuncRef:
		return FuncRef
	case ExternRef, NullExternRef:
		return ExternRef
	case ExnRef, NullExnRef:
		return ExnRef
	case concreteRef:
		if t.def().kind == defFunc {
			return FuncRef
		}
	}
	return AnyRef
}

// slots is how many 64-bit slots a value of type t takes.
func (t ValType) slots() int {
	if t == V128 {
		return 2
	}
	return 1
}

var typeNames = map[ValType]string{
	0: "<unknown>", I32: "i32", I64: "i64", F32: "f32", F64: "f64", V128: "v128", packedI8: "i8", packedI16: "i16",
	NullExnRef: "exn", NullFuncRef: "func", NullExternRef: "extern", NullRef: "ref",
	FuncRef: "func", ExternRef: "extern", AnyRef: "any", EqRef: "eq", I31Ref: "i31", StructRef: "struct", ArrayRef: "array", ExnRef: "exn",
}

// String is the type's name in the text format.
func (t ValType) String() string {
	name, ok := typeNames[t&refCode]
	switch {
	case !t.IsRef():
		if ok {
			return name
		}
		return fmt.Sprintf("<type 0x%02x>", uint32(t))
	case t&refCode == bottomRef:
		return "<unknown reference>"
	case t&refCode == concreteRef:
		name = strconv.Itoa(int(t >> refIDShift))
	case t&refCode >= NullRef:
		if t&nonNull == 0 {
			if name == "ref" {
				return "nullref"
			}
			return "null" + name + "ref"
		}
		name = map[ValType]string{NullExnRef: "noexn", NullFuncRef: "nofunc", NullExternRef: "noextern", NullRef: "none"}[t&refCode]
	case t&nonNull == 0:
		return name + "ref"
	}
	if t&nonNull == 0 {
		return "(ref null " + name + ")"
	}
	return "(ref " + name + ")"
}

// A FuncType is the signature of a function (and the parameters of a tag).
type FuncType struct {
	Params, Results []ValType
}

func (t FuncType) String() string {
	var b strings.Builder
	b.WriteByte('[')
	for i, p := range t.Params {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(p.String())
	}
	b.WriteString("] -> [")
	for i, r := range t.Results {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(r.String())
	}
	b.WriteByte(']')
	return b.String()
}

func slotCount(ts []ValType) int {
	n := 0
	for _, t := range ts {
		n += t.slots()
	}
	return n
}

// ---------------------------------------------------------------------------
// The types that modules define
//
// Types are process-wide: a type of one module and one of another are the
// same if the groups of types they were defined in (rec) are the same but
// for the numbers of the types, which is what importing, call_indirect and
// casts compare. A group is known by a key, its bytes with the ids of the
// types it refers to and, for its own types, their places in it (typeGroup);
// the first time one comes its types get ids. Types are kept for good, as
// is the memory that compiled code reads of them (typeTable).

type defKind uint8

const (
	defFunc defKind = iota
	defStruct
	defArray
)

// A field is a field of a struct, or the elements of an array.
type field struct {
	typ     ValType // packedI8 and packedI16 too
	mutable bool
	off     uint32 // where a struct has it, from the reference on
}

// size is how many bytes the field takes.
func (f *field) size() uint32 {
	switch f.typ {
	case packedI8:
		return 1
	case packedI16:
		return 2
	case I32, F32:
		return 4
	case V128:
		return 16
	}
	return 8
}

// val is the type of the field's value on the stack.
func (f *field) val() ValType {
	if f.typ == packedI8 || f.typ == packedI16 {
		return I32
	}
	return f.typ
}

// packed says whether the field is narrower than its value.
func (f *field) packed() bool { return f.typ == packedI8 || f.typ == packedI16 }

// A typeDef is a type that a module defines.
type typeDef struct {
	id    uint32
	kind  defKind
	final bool
	super int64    // the id of its supertype, or -1 (-2-i: that of type i of its group)
	above []uint32 // the ids of its supertypes from the top down, and its own
	fn    FuncType
	// a struct's fields, or the elements of an array (one)
	fields []field
	size   uint32 // a struct's bytes, with its header
	// what the collector looks at (heap.go): the offsets of a struct's
	// fields with references of anyref's or externref's hierarchy, of
	// functions, and of exceptions
	refs, funcRefs, exnRefs []uint32
}

// rtt is what an object's header has for the type.
func (d *typeDef) rtt() uint32 { return d.id << rttShift }

// ref is a reference to the type.
func (d *typeDef) ref(nullable bool) ValType { return refTo(d.id, nullable) }

var typeDefs struct {
	sync.Mutex
	groups map[string]uint32 // the id of the first type of the group with a key
	// by id, of which 0 is none; an array with room for more is only
	// appended to, so that who has it reads it without the lock
	list atomic.Pointer[[]*typeDef]
}

func init() { typeDefs.list.Store(&[]*typeDef{{super: -1}}) }

// typeAt is the type with an id.
func typeAt(id uint32) *typeDef { return (*typeDefs.list.Load())[id] }

// typeOf is the signature of the function type with an id.
func typeOf(id uint32) *FuncType { return &typeAt(id).fn }

// defineTypes is the ids of the types of a group, whose references to types
// of the group are recursiveRef: the first's, the others follow.
func defineTypes(group []typeDef) (uint32, error) {
	key := groupKey(group)
	typeDefs.Lock()
	defer typeDefs.Unlock()
	if id, ok := typeDefs.groups[key]; ok {
		return id, nil
	}
	if typeDefs.groups == nil {
		typeDefs.groups = map[string]uint32{}
	}
	list := *typeDefs.list.Load()
	first := uint32(len(list))
	if uint64(first)+uint64(len(group)) > maxTypeID {
		return 0, invalid("too many types")
	}
	id := func(t ValType) ValType {
		if t&refCode == recursiveRef {
			return t&nonNull | concreteRef | (t>>refIDShift+ValType(first))<<refIDShift
		}
		return t
	}
	for i := range group {
		d := &group[i]
		d.id = first + uint32(i)
		if d.super <= -2 { // of the group
			d.super = int64(first) - 2 - d.super
		}
		for j := range d.fn.Params {
			d.fn.Params[j] = id(d.fn.Params[j])
		}
		for j := range d.fn.Results {
			d.fn.Results[j] = id(d.fn.Results[j])
		}
		for j := range d.fields {
			d.fields[j].typ = id(d.fields[j].typ)
		}
		list = append(list, d)
	}
	typeDefs.list.Store(&list)
	for i := range group {
		d := &group[i]
		if d.super >= 0 {
			d.above = append(d.above, list[d.super].above...)
		}
		d.above = append(d.above, d.id)
		d.layOut()
		describeType(d)
	}
	typeDefs.groups[key] = first
	return first, nil
}

// groupKey tells groups of types apart.
func groupKey(group []typeDef) string {
	var b []byte
	num := func(v uint64) { b = binary.AppendUvarint(b, v) }
	types := func(ts []ValType) {
		num(uint64(len(ts)))
		for _, t := range ts {
			num(uint64(t))
		}
	}
	for i := range group {
		d := &group[i]
		f := uint64(d.kind) << 1
		if d.final {
			f |= 1
		}
		num(f)
		b = binary.AppendVarint(b, d.super)
		if d.kind == defFunc {
			types(d.fn.Params)
			types(d.fn.Results)
			continue
		}
		num(uint64(len(d.fields)))
		for _, fl := range d.fields {
			v := uint64(fl.typ) << 1
			if fl.mutable {
				v |= 1
			}
			num(v)
		}
	}
	return string(b)
}

// layOut places a struct's fields: each at the first place where it fits
// between those before it, or after them. A field's place depends only on
// the fields before it, so that a struct has the fields of its supertype
// where that has them. The header takes the first four bytes (heap.go).
func (d *typeDef) layOut() {
	note := func(t ValType, off uint32) {
		if !t.IsRef() {
			return
		}
		switch t.Top() {
		case FuncRef:
			d.funcRefs = append(d.funcRefs, off)
		case ExnRef:
			d.exnRefs = append(d.exnRefs, off)
		default:
			d.refs = append(d.refs, off)
		}
	}
	switch d.kind {
	case defArray:
		d.fields[0].off = arrayData
		note(d.fields[0].typ, 0)
	case defStruct:
		type gap struct{ at, end uint32 }
		var gaps []gap
		end := uint32(objectHeader)
	fields:
		for i := range d.fields {
			f := &d.fields[i]
			n := f.size()
			align := min(n, 8)
			for j := range gaps {
				g := &gaps[j]
				at := (g.at + align - 1) &^ (align - 1)
				if at+n > g.end {
					continue
				}
				f.off = at
				if at > g.at {
					gaps = append(gaps, gap{g.at, at})
					g = &gaps[j]
				}
				g.at = at + n
				note(f.typ, f.off)
				continue fields
			}
			at := (end + align - 1) &^ (align - 1)
			if at > end {
				gaps = append(gaps, gap{end, at})
			}
			f.off, end = at, at+n
			note(f.typ, f.off)
		}
		d.size = (end + 7) &^ 7
	}
}

// maxSubtyping is how many supertypes a type may have.
const maxSubtyping = 63

// check says why the type, a module's number i, is not a valid subtype of
// the one it names.
func (d *typeDef) check(i int) error {
	if d.super < 0 {
		return nil
	}
	s := typeAt(uint32(d.super))
	switch {
	case s.final:
		return invalid("type %d extends final type", i)
	case s.kind != d.kind || !d.extends(s):
		return invalid("type %d does not match its supertype: sub type", i)
	case len(d.above) > maxSubtyping+1:
		return invalid("type %d: subtyping depth is greater than allowed", i)
	}
	return nil
}

// extends says whether d's composite type matches s's.
func (d *typeDef) extends(s *typeDef) bool {
	if d.kind == defFunc {
		if len(d.fn.Params) != len(s.fn.Params) || len(d.fn.Results) != len(s.fn.Results) {
			return false
		}
		for i, p := range d.fn.Params {
			if !matches(s.fn.Params[i], p) {
				return false
			}
		}
		for i, r := range d.fn.Results {
			if !matches(r, s.fn.Results[i]) {
				return false
			}
		}
		return true
	}
	if len(d.fields) < len(s.fields) || d.kind == defArray && len(d.fields) != len(s.fields) {
		return false
	}
	for i, sf := range s.fields {
		f := d.fields[i]
		if f.mutable != sf.mutable || f.mutable && f.typ != sf.typ || !matches(f.typ, sf.typ) {
			return false
		}
	}
	return true
}

// isSub says whether the type with id a is b's, or a subtype of it.
func isSub(a, b uint32) bool {
	if a == b {
		return true
	}
	above := typeAt(a).above
	depth := len(typeAt(b).above) - 1
	return depth < len(above) && above[depth] == b
}

// matches says whether a value of type a is one of type b.
func matches(a, b ValType) bool {
	if a == b {
		return true
	}
	if !a.IsRef() || !b.IsRef() || a&nonNull < b&nonNull {
		return false
	}
	ca, cb := a&refCode, b&refCode
	if ca == bottomRef {
		return true
	}
	if ca == concreteRef {
		if cb == concreteRef {
			return isSub(uint32(a>>refIDShift), uint32(b>>refIDShift))
		}
		switch a.def().kind {
		case defFunc:
			return cb == FuncRef
		case defStruct:
			return cb == StructRef || cb == EqRef || cb == AnyRef
		default:
			return cb == ArrayRef || cb == EqRef || cb == AnyRef
		}
	}
	if ca == cb {
		return true
	}
	switch ca {
	case I31Ref, StructRef, ArrayRef:
		return cb == EqRef || cb == AnyRef
	case EqRef:
		return cb == AnyRef
	case NullRef:
		return b.Top() == AnyRef
	case NullFuncRef:
		return b.Top() == FuncRef
	case NullExternRef:
		return cb == ExternRef
	case NullExnRef:
		return cb == ExnRef
	}
	return false
}

func matchAll(a, b []ValType) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !matches(a[i], b[i]) {
			return false
		}
	}
	return true
}

// typeID is the id of a function type that is defined by itself, final and
// without a supertype, as one of the embedder's is.
func typeID(t FuncType) uint32 {
	id, err := defineTypes([]typeDef{{kind: defFunc, final: true, super: -1,
		fn: FuncType{Params: slices.Clone(t.Params), Results: slices.Clone(t.Results)}}})
	if err != nil {
		panic(err)
	}
	return id
}

// ExternKind is the kind of an import or export.
type ExternKind byte

const (
	KindFunc   ExternKind = 0
	KindTable  ExternKind = 1
	KindMemory ExternKind = 2
	KindGlobal ExternKind = 3
	KindTag    ExternKind = 4
)

func (k ExternKind) String() string {
	switch k {
	case KindFunc:
		return "function"
	case KindTable:
		return "table"
	case KindMemory:
		return "memory"
	case KindGlobal:
		return "global"
	case KindTag:
		return "tag"
	}
	return "unknown"
}

// Limits are the size of a memory in pages or of a table in elements.
type Limits struct {
	Min, Max uint64
	HasMax   bool
	Shared   bool
}

// A TableType is the element type and the limits of a table.
type TableType struct {
	Elem ValType
	Limits
}

// A GlobalType is the type and the mutability of a global.
type GlobalType struct {
	Type    ValType
	Mutable bool
}

// An Import is something a module needs from its embedder.
type Import struct {
	Module, Name string
	Kind         ExternKind
	Func         FuncType   // KindFunc; KindTag: the tag's parameters
	Table        TableType  // KindTable
	Memory       Limits     // KindMemory
	Global       GlobalType // KindGlobal
	typeIdx      uint32
	typ          *typeDef // of a function or a tag
}

// An Export is something a module offers by name.
type Export struct {
	Name  string
	Kind  ExternKind
	Index uint32
}

// A Custom is a custom section.
type Custom struct {
	Name string
	Data []byte
}

// A CompileError says that a module is malformed or invalid.
type CompileError struct {
	Msg    string
	Offset int // in the module's bytes, -1 if unknown
}

func (e *CompileError) Error() string {
	if e.Offset >= 0 {
		return fmt.Sprintf("%s @+%d", e.Msg, e.Offset)
	}
	return e.Msg
}

// A LinkError says that an import does not match what the module needs.
// Index is the import's, or -1.
type LinkError struct {
	Index int
	Msg   string
}

func (e *LinkError) Error() string {
	if e.Index >= 0 {
		return fmt.Sprintf("import #%d: %s", e.Index, e.Msg)
	}
	return e.Msg
}

// A TrapCode says why code trapped.
type TrapCode int

const (
	TrapUnreachable TrapCode = iota
	TrapMemoryOutOfBounds
	TrapDivByZero
	TrapRemByZero
	TrapIntOverflow
	TrapInvalidConversion
	TrapTableOutOfBounds
	TrapIndirectCallNull
	TrapIndirectCallType
	TrapStackExhausted
	TrapUnalignedAtomic
	TrapNullReference
	TrapDataSegmentOutOfBounds
	TrapElemSegmentOutOfBounds
	TrapWaitNotAllowed
	TrapExpectedSharedMemory
	TrapRethrowNull
	TrapIllegalCast
	TrapArrayOutOfBounds
	TrapArrayTooLarge
	TrapStringOutOfBounds
	TrapStringTooLong
	TrapInvalidCodePoint
	TrapOutOfMemory
)

// Trap messages, as V8 has them.
var trapMessages = [...]string{
	TrapUnreachable:            "unreachable",
	TrapMemoryOutOfBounds:      "memory access out of bounds",
	TrapDivByZero:              "divide by zero",
	TrapRemByZero:              "remainder by zero",
	TrapIntOverflow:            "divide result unrepresentable",
	TrapInvalidConversion:      "float unrepresentable in integer range",
	TrapTableOutOfBounds:       "table index is out of bounds",
	TrapIndirectCallNull:       "null function or function signature mismatch",
	TrapIndirectCallType:       "null function or function signature mismatch",
	TrapStackExhausted:         "call stack exhausted",
	TrapUnalignedAtomic:        "operation does not support unaligned accesses",
	TrapNullReference:          "dereferencing a null pointer",
	TrapDataSegmentOutOfBounds: "data segment out of bounds",
	TrapElemSegmentOutOfBounds: "element segment out of bounds",
	TrapWaitNotAllowed:         "Atomics.wait cannot be called in this context",
	TrapExpectedSharedMemory:   "expected shared memory",
	TrapRethrowNull:            "rethrowing null value",
	TrapIllegalCast:            "illegal cast",
	TrapArrayOutOfBounds:       "array element access out of bounds",
	TrapArrayTooLarge:          "requested new array is too large",
	TrapStringOutOfBounds:      "string offset out of bounds",
	TrapStringTooLong:          "Invalid string length",
	TrapInvalidCodePoint:       "Invalid code point",
	TrapOutOfMemory:            "out of memory",
}

// A Trap is a failure of running code that the code cannot catch.
type Trap struct{ Code TrapCode }

func (t *Trap) Error() string { return trapMessages[t.Code] }

var traps [len(trapMessages)]*Trap

func init() {
	for i := range traps {
		traps[i] = &Trap{Code: TrapCode(i)}
	}
}

func trap(c TrapCode) *Trap { return traps[c] }

// Has says whether the reference ref is of type t.
func (t ValType) Has(ref uint64) bool { return refIs(ref, t) }

// Matches says whether every function of type t can be used as one of type
// u.
func (t *FuncType) Matches(u *FuncType) bool {
	return matchAll(u.Params, t.Params) && matchAll(t.Results, u.Results)
}

// CharArrayRef is a reference to an array of UTF-16 code units, which code
// makes strings of the embedder's of: (ref null (array (mut i16))).
var CharArrayRef = sync.OnceValue(func() ValType {
	id, err := defineTypes([]typeDef{{kind: defArray, final: true, super: -1, fields: []field{{typ: packedI16, mutable: true}}}})
	if err != nil {
		panic(err)
	}
	return refTo(id, true)
})

// CharArray is the elements of an array that is of type CharArrayRef, where
// they are: they are to be used before code runs again.
func CharArray(ref uint64) []uint16 {
	n := load32(ref + arrayLength)
	if n == 0 {
		return nil
	}
	return unsafe.Slice((*uint16)(mem(ref+arrayData)), n)
}
