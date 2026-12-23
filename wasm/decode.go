package wasm

import (
	"encoding/binary"
	"fmt"
	"unicode/utf8"
)

// The binary format (the WebAssembly specification, chapter 5). Decoding
// checks that a module is well formed; compile.go validates it.

// A Module is a decoded and validated module, ready to be instantiated any
// number of times, from any goroutine.
type Module struct {
	Imports []Import
	Exports []Export
	Customs []Custom

	types   []*typeDef
	funcs   []uint32 // the type index of every function, imported ones first
	tables  []tableDef
	mems    []Limits
	globals []globalDef // imported ones first, with no init
	tags    []uint32    // type indexes, imported ones first
	start   int         // function index, or -1
	elems   []elemSeg
	datas   []dataSeg
	codes   []codeBody

	importedFuncs, importedTables, importedMems, importedGlobals, importedTags int

	hasDataCount bool
	dataCount    uint32

	code []*funcCode // the compiled functions the module defines
	// nativeErr is why the functions are not compiled to machine code
	nativeErr error
}

type globalDef struct {
	GlobalType
	init constExpr
}

type tableDef struct {
	TableType
	init constExpr // of its elements, nil for null
}

// A constExpr is a constant expression, kept as its instructions.
type constExpr []constOp

type constOp struct {
	op  uint16 // 0x41..0x44, 0x23 global.get, 0xd0 ref.null, 0xd2 ref.func, 0x6a..0x6c, 0x7c..0x7e, 0xfd v128.const, constGC+...
	val uint64
	hi  uint64 // v128.const, array.new_fixed's length
}

// constGC is where the instructions of prefix 0xfb are among a constOp's.
const constGC = 0xfb00

const (
	segActive = iota
	segPassive
	segDeclarative
)

type elemSeg struct {
	mode   int
	table  uint32
	offset constExpr
	typ    ValType
	items  []constExpr
}

type dataSeg struct {
	mode   int
	mem    uint32
	offset constExpr
	bytes  []byte
}

type codeBody struct {
	locals []ValType // without the parameters
	body   []byte    // the instructions, with their final end
	offset int       // of the body in the module
}

// maxLocals is the most locals a function may declare (V8's limit).
const maxLocals = 50000

type decoder struct {
	b   []byte
	p   int
	err *CompileError
	// The module's types, by index, and how many more those of the group
	// that is read make: a reference to one of those is recursiveRef.
	types []*typeDef
	group int
}

func (d *decoder) fail(format string, args ...any) {
	if d.err == nil {
		d.err = &CompileError{Msg: fmt.Sprintf(format, args...), Offset: d.p}
	}
	d.p = len(d.b) // stop reading
}

func (d *decoder) eof() bool { return d.p >= len(d.b) }

func (d *decoder) byte() byte {
	if d.p >= len(d.b) {
		d.fail("unexpected end")
		return 0
	}
	d.p++
	return d.b[d.p-1]
}

// uleb reads an unsigned LEB128 number of at most bits bits.
func (d *decoder) uleb(bits uint) uint64 {
	var v uint64
	var shift uint
	maxBytes := (bits + 6) / 7
	for i := uint(0); ; i++ {
		if d.p >= len(d.b) {
			d.fail("unexpected end")
			return 0
		}
		b := d.b[d.p]
		d.p++
		if i == maxBytes-1 {
			// the last byte: no continuation, no bits beyond the width
			if b&0x80 != 0 {
				d.fail("integer representation too long")
				return 0
			}
			if rest := bits - shift; rest < 7 && b>>rest != 0 {
				d.fail("integer too large")
				return 0
			}
		}
		v |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return v
		}
		shift += 7
	}
}

// sleb reads a signed LEB128 number of at most bits bits.
func (d *decoder) sleb(bits uint) int64 {
	var v int64
	var shift uint
	maxBytes := (bits + 6) / 7
	for i := uint(0); ; i++ {
		if d.p >= len(d.b) {
			d.fail("unexpected end")
			return 0
		}
		b := d.b[d.p]
		d.p++
		if i == maxBytes-1 {
			if b&0x80 != 0 {
				d.fail("integer representation too long")
				return 0
			}
			// the unused bits must all be copies of the sign bit
			rest := bits - shift // bits that count in this byte
			if rest < 7 {
				mask := byte(0x7f) >> rest << rest // the unused bits
				sign := b >> (rest - 1) & 1
				if sign == 1 && b&mask != mask || sign == 0 && b&mask != 0 {
					d.fail("integer too large")
					return 0
				}
			}
		}
		v |= int64(b&0x7f) << shift
		shift += 7
		if b&0x80 == 0 {
			if shift < 64 && b&0x40 != 0 {
				v |= -1 << shift
			}
			return v
		}
	}
}

func (d *decoder) u32() uint32 { return uint32(d.uleb(32)) }

func (d *decoder) bytes(n int) []byte {
	if n < 0 || n > len(d.b)-d.p {
		d.fail("unexpected end")
		return nil
	}
	d.p += n
	return d.b[d.p-n : d.p]
}

func (d *decoder) name() string {
	n := d.u32()
	b := d.bytes(int(n))
	if d.err == nil && !utf8.Valid(b) {
		d.fail("malformed UTF-8 encoding")
	}
	return string(b)
}

// count reads the length of a vector whose items take at least min bytes
// each, so that a length beyond the bytes left fails at once.
func (d *decoder) count(min int) int {
	n := d.u32()
	if d.err == nil && min > 0 && uint64(n)*uint64(min) > uint64(len(d.b)-d.p) {
		d.fail("length out of bounds")
		return 0
	}
	return int(n)
}

func (d *decoder) valType() ValType {
	at := d.p
	switch t := ValType(d.byte()); t {
	case I32, I64, F32, F64, V128:
		return t
	default:
		d.p = min(at, len(d.b))
		if r := d.refTypeOr0(); r != 0 {
			return r
		}
		if d.err == nil {
			d.p = at
			d.fail("malformed value type 0x%02x", byte(t))
		}
	}
	return 0
}

func (d *decoder) refType() ValType {
	at := d.p
	t := d.refTypeOr0()
	if t == 0 && d.err == nil {
		b := d.b[at]
		d.p = at
		d.fail("malformed reference type 0x%02x", b)
	}
	return t
}

// refTypeOr0 reads a reference type: 0 if there is none.
func (d *decoder) refTypeOr0() ValType {
	b := ValType(d.byte())
	switch {
	case b >= ExnRef && b <= NullExnRef:
		return b
	case b == 0x63:
		return d.heapType()
	case b == 0x64:
		return d.heapType().NonNull()
	}
	return 0
}

// heapType reads a heap type: it is the nullable reference to it.
func (d *decoder) heapType() ValType {
	at := d.p
	x := d.sleb(33)
	if d.err != nil {
		return AnyRef
	}
	if x < 0 {
		if t := ValType(x & 0x7f); x >= -64 && t >= ExnRef && t <= NullExnRef {
			return t
		}
		d.p = at
		d.fail("unknown heap type %d", x)
		return AnyRef
	}
	if x < int64(len(d.types)) {
		return refTo(d.types[x].id, true)
	}
	if g := x - int64(len(d.types)); g < int64(d.group) {
		return recursiveRef | ValType(g)<<refIDShift
	}
	d.p = at
	d.fail("unknown type %d", x)
	return AnyRef
}

// typeSection reads the types, group by group.
func (d *decoder) typeSection() {
	for range d.count(1) {
		n := 1
		if !d.eof() && d.b[d.p] == 0x4e { // rec
			d.p++
			n = d.count(1)
		}
		if len(d.types)+n > maxTypes {
			d.fail("type count %d exceeds internal limit of %d", len(d.types)+n, maxTypes)
		}
		d.group = n
		group := make([]typeDef, n)
		for i := range group {
			d.subType(&group[i], i)
		}
		d.group = 0
		if d.err != nil {
			return
		}
		first, err := defineTypes(group)
		if err != nil {
			d.fail("%s", err)
			return
		}
		for i := range group {
			d.types = append(d.types, typeAt(first+uint32(i)))
		}
	}
}

// maxTypes is the most types a module may define (the JavaScript API's
// limit).
const maxTypes = 1000000

// subType reads type i of a group.
func (d *decoder) subType(t *typeDef, i int) {
	t.super, t.final = -1, true
	b := d.byte()
	if b == 0x50 || b == 0x4f {
		t.final = b == 0x4f
		switch n := d.count(1); n {
		case 0:
		case 1:
			x := int(d.u32())
			switch {
			case x < len(d.types):
				t.super = int64(d.types[x].id)
			case x < len(d.types)+i:
				t.super = -2 - int64(x-len(d.types))
			default:
				d.fail("unknown type: type %d: invalid supertype %d", len(d.types)+i, x)
			}
		default:
			d.fail("unknown type: type %d has %d supertypes", len(d.types)+i, n)
		}
		b = d.byte()
	}
	switch b {
	case 0x60:
		t.kind = defFunc
		t.fn.Params = []ValType{}
		for range d.count(1) {
			t.fn.Params = append(t.fn.Params, d.valType())
		}
		for range d.count(1) {
			t.fn.Results = append(t.fn.Results, d.valType())
		}
	case 0x5f:
		t.kind = defStruct
		n := d.count(2)
		if n > maxFields {
			d.fail("struct has more than %d fields", maxFields)
			return
		}
		for range n {
			t.fields = append(t.fields, d.field())
		}
	case 0x5e:
		t.kind = defArray
		t.fields = []field{d.field()}
	default:
		if d.err == nil {
			d.p--
			d.fail("invalid function type form")
		}
	}
}

// maxFields is the most fields a struct may have (the JavaScript API's
// limit).
const maxFields = 10000

func (d *decoder) field() (f field) {
	if !d.eof() && (d.b[d.p] == byte(packedI8) || d.b[d.p] == byte(packedI16)) {
		f.typ = ValType(d.byte())
	} else {
		f.typ = d.valType()
	}
	f.mutable = d.mutability()
	return
}

func (d *decoder) limits(memory bool) (l Limits) {
	flags := d.byte()
	max := uint(32)
	switch {
	case flags == 0 || flags == 1:
	case memory && (flags == 2 || flags == 3):
		l.Shared = true
	default:
		if d.err == nil {
			d.p--
			d.fail("malformed limits flags 0x%02x", flags)
		}
		return
	}
	l.Min = d.uleb(max)
	if flags&1 != 0 {
		l.HasMax, l.Max = true, d.uleb(max)
	}
	return
}

func (d *decoder) globalType() (g GlobalType) {
	g.Type = d.valType()
	g.Mutable = d.mutability()
	return
}

func (d *decoder) mutability() bool {
	b := d.byte()
	if b > 1 && d.err == nil {
		d.p--
		d.fail("malformed mutability")
	}
	return b == 1
}

func (d *decoder) constExpr() constExpr {
	var e constExpr
	for d.err == nil {
		op := uint16(d.byte())
		switch op {
		case 0x0b:
			return e
		case 0x41:
			e = append(e, constOp{op: op, val: uint64(uint32(d.sleb(32)))})
		case 0x42:
			e = append(e, constOp{op: op, val: uint64(d.sleb(64))})
		case 0x43:
			if b := d.bytes(4); b != nil {
				e = append(e, constOp{op: op, val: uint64(binary.LittleEndian.Uint32(b))})
			}
		case 0x44:
			if b := d.bytes(8); b != nil {
				e = append(e, constOp{op: op, val: binary.LittleEndian.Uint64(b)})
			}
		case 0x23, 0xd2:
			e = append(e, constOp{op: op, val: uint64(d.u32())})
		case 0xd0:
			e = append(e, constOp{op: op, val: uint64(d.heapType())})
		case 0xfb:
			c := constOp{op: constGC + uint16(min(d.u32(), 0xff))}
			switch c.op - constGC {
			case 0, 1, 6, 7: // struct.new, struct.new_default, array.new, array.new_default
				c.val = uint64(d.u32())
			case 8: // array.new_fixed
				c.val, c.hi = uint64(d.u32()), uint64(d.u32())
			case 26, 27, 28: // any.convert_extern, extern.convert_any, ref.i31
			default:
				d.fail("constant expression required")
				return nil
			}
			e = append(e, c)
		case 0x6a, 0x6b, 0x6c, 0x7c, 0x7d, 0x7e:
			e = append(e, constOp{op: op})
		case 0xfd:
			if d.u32() != 0x0c {
				d.fail("constant expression required")
				return nil
			}
			if b := d.bytes(16); b != nil {
				e = append(e, constOp{op: op, val: binary.LittleEndian.Uint64(b), hi: binary.LittleEndian.Uint64(b[8:])})
			}
		default:
			d.p--
			d.fail("constant expression required")
			return nil
		}
	}
	return e
}

// sectionOrder is where each known section must come, by id.
var sectionOrder = map[byte]int{1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 13: 6, 6: 7, 7: 8, 8: 9, 9: 10, 12: 11, 10: 12, 11: 13}

// decode reads a module's sections.
func decode(b []byte) (*Module, error) {
	d := &decoder{b: b}
	if len(b) < 4 || string(b[:4]) != "\x00asm" {
		if len(b) < 4 {
			return nil, &CompileError{Msg: "BufferSource argument is empty", Offset: 0}
		}
		return nil, &CompileError{Msg: fmt.Sprintf("expected magic word 00 61 73 6d, found % x", b[:4]), Offset: 0}
	}
	if len(b) < 8 || binary.LittleEndian.Uint32(b[4:8]) != 1 {
		if len(b) < 8 {
			return nil, &CompileError{Msg: "expected 4 bytes, fell off end", Offset: 4}
		}
		return nil, &CompileError{Msg: fmt.Sprintf("expected version 01 00 00 00, found % x", b[4:8]), Offset: 4}
	}
	d.p = 8
	m := &Module{start: -1}
	last := 0
	var funcTypes []uint32 // the function section
	for !d.eof() && d.err == nil {
		id := d.byte()
		size := d.u32()
		if d.err != nil {
			break
		}
		start := d.p
		if uint64(size) > uint64(len(b)-d.p) {
			d.fail("section (code %d) extends past end of the module (length %d, remaining bytes %d)", id, size, len(b)-d.p)
			break
		}
		end := d.p + int(size)
		sd := &decoder{b: b[:end], p: d.p, types: m.types}
		if id != 0 {
			order, ok := sectionOrder[id]
			if !ok {
				d.p = start - 1
				d.fail("unknown section code #0x%x", id)
				break
			}
			if order <= last {
				d.p = start - 1
				d.fail("unexpected section <%d>", id)
				break
			}
			last = order
		}
		switch id {
		case 0:
			name := sd.name()
			if sd.err == nil {
				m.Customs = append(m.Customs, Custom{Name: name, Data: b[sd.p:end]})
				sd.p = end
			}
		case 1:
			sd.typeSection()
			m.types = sd.types
		case 2:
			for range sd.count(4) {
				im := Import{Module: sd.name(), Name: sd.name()}
				im.Kind = ExternKind(sd.byte())
				switch im.Kind {
				case KindFunc:
					im.typeIdx = sd.u32()
					m.funcs = append(m.funcs, im.typeIdx)
					m.importedFuncs++
				case KindTable:
					im.Table.Elem = sd.refType()
					im.Table.Limits = sd.limits(false)
					m.tables = append(m.tables, tableDef{TableType: im.Table})
					m.importedTables++
				case KindMemory:
					im.Memory = sd.limits(true)
					m.mems = append(m.mems, im.Memory)
					m.importedMems++
				case KindGlobal:
					im.Global = sd.globalType()
					m.globals = append(m.globals, globalDef{GlobalType: im.Global})
					m.importedGlobals++
				case KindTag:
					if sd.byte() != 0 && sd.err == nil {
						sd.fail("malformed tag attribute")
					}
					im.typeIdx = sd.u32()
					m.tags = append(m.tags, im.typeIdx)
					m.importedTags++
				default:
					if sd.err == nil {
						sd.p--
						sd.fail("malformed import kind %d", im.Kind)
					}
				}
				m.Imports = append(m.Imports, im)
			}
		case 3:
			for range sd.count(1) {
				funcTypes = append(funcTypes, sd.u32())
			}
		case 4:
			for range sd.count(2) {
				var t tableDef
				init := !sd.eof() && sd.b[sd.p] == 0x40
				if init {
					sd.p++
					if sd.byte() != 0 && sd.err == nil {
						sd.p--
						sd.fail("malformed table")
					}
				}
				t.Elem = sd.refType()
				t.Limits = sd.limits(false)
				if init {
					t.init = sd.constExpr()
				}
				m.tables = append(m.tables, t)
			}
		case 5:
			for range sd.count(2) {
				m.mems = append(m.mems, sd.limits(true))
			}
		case 13:
			for range sd.count(2) {
				if sd.byte() != 0 && sd.err == nil {
					sd.fail("malformed tag attribute")
				}
				m.tags = append(m.tags, sd.u32())
			}
		case 6:
			for range sd.count(3) {
				g := globalDef{GlobalType: sd.globalType()}
				g.init = sd.constExpr()
				m.globals = append(m.globals, g)
			}
		case 7:
			for range sd.count(3) {
				name := sd.name()
				k := ExternKind(sd.byte())
				if k > KindTag && sd.err == nil {
					sd.p--
					sd.fail("malformed export kind %d", k)
				}
				m.Exports = append(m.Exports, Export{Name: name, Kind: k, Index: sd.u32()})
			}
		case 8:
			m.start = int(sd.u32())
		case 9:
			for range sd.count(1) {
				m.elems = append(m.elems, sd.elemSeg())
			}
		case 12:
			m.hasDataCount, m.dataCount = true, sd.u32()
		case 10:
			n := sd.count(1)
			if n != len(funcTypes) && sd.err == nil {
				sd.fail("function and code section have inconsistent lengths")
			}
			for range n {
				if sd.err != nil {
					break
				}
				size := sd.u32()
				if uint64(size) > uint64(end-sd.p) {
					sd.fail("function body extends past end of the code section")
					break
				}
				fend := sd.p + int(size)
				fd := &decoder{b: b[:fend], p: sd.p, types: m.types}
				var c codeBody
				total := uint64(0)
				for range fd.count(2) {
					n := fd.u32()
					t := fd.valType()
					total += uint64(n)
					if total > maxLocals {
						fd.fail("local count too large")
						break
					}
					for range n {
						c.locals = append(c.locals, t)
					}
				}
				if fd.err != nil {
					d.err = fd.err
					break
				}
				c.body, c.offset = b[fd.p:fend], fd.p
				m.codes = append(m.codes, c)
				sd.p = fend
			}
		case 11:
			n := sd.count(1)
			if m.hasDataCount && uint32(n) != m.dataCount && sd.err == nil {
				sd.fail("data segments count %d mismatch (%d expected)", n, m.dataCount)
			}
			for range n {
				var s dataSeg
				switch flags := sd.u32(); flags {
				case 0:
					s.offset = sd.constExpr()
				case 1:
					s.mode = segPassive
				case 2:
					s.mem = sd.u32()
					s.offset = sd.constExpr()
				default:
					if sd.err == nil {
						sd.fail("illegal flag value %d", flags)
					}
				}
				s.bytes = sd.bytes(int(sd.u32()))
				m.datas = append(m.datas, s)
			}
		}
		if d.err != nil {
			break
		}
		if sd.err != nil {
			d.err = sd.err
			break
		}
		if sd.p != end {
			d.p = sd.p
			d.fail("section was shorter than expected size (%d bytes expected, %d decoded)", size, sd.p-start)
			break
		}
		d.p = end
	}
	if d.err != nil {
		return nil, d.err
	}
	if len(funcTypes) != len(m.codes) {
		return nil, &CompileError{Msg: "function and code section have inconsistent lengths", Offset: len(b)}
	}
	if m.hasDataCount && int(m.dataCount) != len(m.datas) {
		return nil, &CompileError{Msg: fmt.Sprintf("data segments count 0 mismatch (%d expected)", m.dataCount), Offset: len(b)}
	}
	m.funcs = append(m.funcs, funcTypes...)
	return m, nil
}

func (d *decoder) elemSeg() (s elemSeg) {
	flags := d.u32()
	if flags > 7 {
		if d.err == nil {
			d.fail("illegal flag value %d", flags)
		}
		return
	}
	exprs := flags&4 != 0
	s.typ = FuncRef
	if !exprs {
		s.typ = FuncRef.NonNull()
	}
	switch {
	case flags&1 == 0:
		s.mode = segActive
		if flags&2 != 0 {
			s.table = d.u32()
		}
		s.offset = d.constExpr()
	case flags&2 == 0:
		s.mode = segPassive
	default:
		s.mode = segDeclarative
	}
	if flags&3 != 0 {
		// an explicit element kind or reference type
		if exprs {
			s.typ = d.refType()
		} else if d.byte() != 0 && d.err == nil {
			d.p--
			d.fail("malformed element kind")
		}
	}
	for range d.count(1) {
		if exprs {
			s.items = append(s.items, d.constExpr())
		} else {
			s.items = append(s.items, constExpr{{op: 0xd2, val: uint64(d.u32())}})
		}
	}
	return
}
