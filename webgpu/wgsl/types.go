package wgsl

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

var (
	voidType  = shader.NamedType("void")
	boolType  = shader.VectorType(shader.Bool, 1)
	uintType  = shader.VectorType(shader.Uint, 1)
	intType   = shader.VectorType(shader.Int, 1)
	floatType = shader.VectorType(shader.Float, 1)
	halfType  = shader.HalfType(1, 1)
	// Distinct types until lowering. Drivers store atomic integers in
	// the same number of bytes as their non-atomic counterparts.
	atomicInt  = *intType
	atomicUint = *uintType
	scalars    = map[string]*shader.Type{"bool": boolType, "i32": intType, "u32": uintType, "f32": floatType, "f16": halfType}
)

// Layout is in bytes, unlike the tightly packed values in registers.
// A runtime-sized array contributes one element to the minimum binding.
type layout struct {
	size, align     int
	runtime, opaque bool
	atomic, hasBool bool
	start, stride   int
	fields          []attributes
	offsets         []int
}

func align(n, a int) int { return (n + a - 1) & -a }

func (p *parser) layout(t *shader.Type) *layout {
	if l := p.layouts[t]; l != nil {
		return l
	}
	l := &layout{}
	switch t.Basic {
	case shader.Array:
		e := p.layout(t.Elem)
		if e.runtime || e.opaque {
			p.fail("array element must have a fixed size")
		}
		l.atomic, l.hasBool = e.atomic, e.hasBool
		l.align = e.align
		l.stride = align(e.size, e.align)
		l.runtime = t.Len == 0
		if max(t.Len, 1) > (1<<27)/l.stride {
			p.fail("array is too large")
		}
		l.size = max(t.Len, 1) * l.stride
	case shader.Bool, shader.Float, shader.Int, shader.Uint:
		l.atomic = t == &atomicInt || t == &atomicUint
		l.hasBool = t.Basic == shader.Bool
		l.align = []int{0, 1, 2, 4, 4}[t.Rows] * t.ScalarBytes()
		l.size = t.Rows * t.ScalarBytes()
		if t.Matrix() {
			l.stride = l.align
			l.size = t.Cols * l.stride
		}
	default:
		p.fail("no host layout for this type")
	}
	p.layouts[t] = l
	return l
}

// offsets gives the byte offset of each scalar of a loaded value.
// A buffer access path never needs the whole buffer's offsets.
func (p *parser) offsets(t *shader.Type) []int {
	if t.Basic != shader.Array && t.Basic != shader.StructOf && !t.Matrix() {
		return nil
	}
	l := p.layout(t)
	if l.offsets != nil {
		return l.offsets
	}
	if l.runtime || t.Size() > 4096 {
		p.fail("buffer value is too large to load")
	}
	p.spend(t.Size())
	var offsets []int
	var walk func(*shader.Type, int)
	walk = func(t *shader.Type, base int) {
		switch t.Basic {
		case shader.Array:
			for i := range t.Len {
				walk(t.Elem, base+i*p.layout(t).stride)
			}
		case shader.StructOf:
			for _, f := range t.Struct.Fields {
				walk(f.Type, base+f.Offset)
			}
		default:
			for c := range t.Cols {
				for r := range t.Rows {
					offsets = append(offsets, base+c*p.layout(t).stride+r*t.ScalarBytes())
				}
			}
		}
	}
	walk(t, 0)
	l.offsets = offsets
	return offsets
}

func (p *parser) localSize(t *shader.Type) {
	if t == voidType || t.Basic == shader.Sampler || t.Size() > 4096 || p.layout(t).runtime || p.layout(t).opaque || p.layout(t).atomic {
		p.fail("invalid or oversized value type")
	}
	p.spend(t.Size())
}
func (p *parser) structure(name string) *shader.Type {
	s := &shader.Struct{Name: name}
	l := &layout{align: 1}
	used := map[string]bool{}
	p.expect("{")
	for !p.at("}") {
		if l.runtime {
			p.fail("a runtime-sized array must be the last field")
		}
		a := p.attributes()
		k := p.id()
		if used[k] {
			p.fail("duplicate member %q", k)
		}
		used[k] = true
		p.expect(":")
		t := p.typ()
		m := p.layout(t)
		if m.opaque {
			p.fail("a buffer cannot be a structure member")
		}
		l.atomic = l.atomic || m.atomic
		l.hasBool = l.hasBool || m.hasBool
		if m.runtime && t.Basic != shader.Array {
			p.fail("runtime-sized structure member")
		}
		alignment, size := m.align, m.size
		if a.has("align") {
			alignment = p.attrInt(a, "align")
			if alignment < m.align || alignment > 1<<26 || alignment&(alignment-1) != 0 {
				p.fail("invalid @align")
			}
		}
		if a.has("size") {
			size = p.attrInt(a, "size")
			if size < m.size || size > 1<<27 || m.runtime {
				p.fail("invalid @size")
			}
		}
		at := align(l.size, alignment)
		if at+size > 1<<27 {
			p.fail("structure is too large")
		}
		l.size, l.align = at+size, max(l.align, alignment)
		if m.runtime {
			l.runtime, l.start, l.stride = true, at, m.stride
		}
		l.fields = append(l.fields, a)
		s.Fields = append(s.Fields, shader.Field{Name: k, Type: t, Offset: at})
		if !p.accept(",") {
			break
		}
	}
	p.expect("}")
	if len(s.Fields) == 0 {
		p.fail("empty structure")
	}
	l.size = align(l.size, l.align)
	t := shader.StructType(s)
	p.layouts[t] = l
	return t
}

func (p *parser) typ() *shader.Type {
	defer p.nest()()
	name := p.id()
	if t, ok := p.lookup(name).(*shader.Type); ok {
		return t
	}
	t := p.typeName(name, false)
	if t == nil {
		p.fail("unknown type %q", name)
	}
	return t
}

// typeName also parses constructor templates. For an inferred constructor
// (vec3, array, ...) it returns nil until the arguments have been read.
func (p *parser) typeName(name string, ctor bool) *shader.Type {
	if t := scalars[name]; t != nil {
		if t.Half && !p.f16 {
			p.fail("f16 requires enable f16")
		}
		return t
	}
	switch name {
	case "buffer":
		if ctor {
			p.fail("a buffer cannot be constructed")
		}
		return p.bufferType()
	case "array":
		if ctor && !p.at("<") {
			return nil
		}
		p.expect("<")
		t := p.typ()
		n := 0
		if p.accept(",") {
			n = p.constInt(p.binary(9)) // stop before the closing '>'
			if n < 1 || n > 1<<25 {
				p.fail("array length out of range")
			}
		}
		p.expect(">")
		if n == 0 && ctor {
			p.fail("array length required")
		}
		r := shader.ArrayType(t, n)
		p.layout(r)
		return r
	case "atomic":
		p.expect("<")
		t := p.typ()
		p.expect(">")
		switch t {
		case intType:
			return &atomicInt
		case uintType:
			return &atomicUint
		}
		p.fail("atomic must contain an integer")
	}
	if len(name) < 4 {
		return nil
	}
	c, r, n := 1, 0, 4
	switch {
	case strings.HasPrefix(name, "vec"):
		r = int(name[3] - '0')
	case strings.HasPrefix(name, "mat") && len(name) >= 6 && name[4] == 'x':
		c, r, n = int(name[3]-'0'), int(name[5]-'0'), 6
		if c < 2 || c > 4 {
			return nil
		}
	default:
		return nil
	}
	if r < 2 || r > 4 {
		return nil
	}
	var base *shader.Type
	switch {
	case len(name) == n+1:
		base = map[byte]*shader.Type{'i': intType, 'u': uintType, 'f': floatType, 'h': halfType}[name[n]]
	case len(name) == n && p.at("<"):
		p.take()
		base = p.typ()
		p.expect(">")
	case len(name) == n && ctor:
		return nil
	}
	if base == nil || !base.Scalar() {
		return nil
	}
	if base.Half && !p.f16 {
		p.fail("f16 requires enable f16")
	}
	if c > 1 && base.Basic != shader.Float {
		p.fail("matrix must have floating point elements")
	}
	return base.Shape(c, r)
}

func (p *parser) constInt(e shader.Expr) int {
	v, ok := e.(*shader.Lit)
	if !ok || (v.T != uintType && v.T != intType) {
		p.fail("expected constant integer")
	}
	if a := p.abstract(e); a != nil {
		if a[0] < -1<<31 || a[0] > 1<<32-1 {
			p.fail("integer constant is out of range")
		}
		return int(a[0])
	}
	if v.T == intType {
		return int(int32(v.V[0]))
	}
	return int(v.V[0])
}

func (p *parser) construct(name string, t *shader.Type, args []shader.Expr) shader.Expr {
	inferred := t == nil
	if t == nil {
		if len(args) == 0 {
			p.fail("cannot infer type of %s()", name)
		}
		switch {
		case name == "array":
			t = shader.ArrayType(args[0].Type(), len(args))
		case len(name) == 4 && strings.HasPrefix(name, "vec") && name[3] >= '2' && name[3] <= '4':
			base := args[0].Type()
			for _, arg := range args {
				if p.abstract(arg) == nil {
					base = arg.Type()
					break
				}
			}
			if base.Basic < shader.Bool || base.Basic > shader.Float {
				p.fail("invalid vector components")
			}
			t = base.Shape(1, int(name[3]-'0'))
		case len(name) == 6 && strings.HasPrefix(name, "mat") && name[4] == 'x':
			suffix := "f"
			if args[0].Type().Half {
				suffix = "h"
			}
			t = p.typeName(name+suffix, false)
		}
		if t == nil {
			p.fail("unknown constructor %q", name)
		}
	}
	p.localSize(t)
	if len(args) == 0 {
		return &shader.Lit{T: t, V: make([]uint32, t.Size())}
	}
	switch t.Basic {
	case shader.StructOf, shader.Array:
		n := t.Len
		if t.Struct != nil {
			n = len(t.Struct.Fields)
		}
		if len(args) != n {
			p.fail("expected %d arguments for %s", n, name)
		}
		for i, a := range args {
			typ := t.Elem
			if t.Struct != nil {
				typ = t.Struct.Fields[i].Type
			}
			args[i] = p.coerce(a, typ)
		}
	default:
		count := 0
		for _, a := range args {
			if !a.Type().Scalar() && !a.Type().Vector() && !(len(args) == 1 && a.Type() == t && t.Matrix()) {
				p.fail("invalid numeric constructor")
			}
			count += a.Type().Size()
		}
		if count != t.Size() && !(count == 1 && t.Vector()) {
			p.fail("invalid number of components for %s", name)
		}
		if inferred && t.Vector() {
			var v []int64
			for _, a := range args {
				v = append(v, p.abstract(a)...)
			}
			if len(v) == count {
				for len(v) < t.Rows {
					v = append(v, v[0])
				}
				return p.abstractInt(v)
			}
		}
		for i, arg := range args {
			if p.abstract(arg) != nil && numeric(t) {
				args[i] = p.materialize(arg, t.Basic)
			}
		}
	}
	return shader.Fold(&shader.Construct{T: t, Args: args})
}

func (p *parser) index(x, i shader.Expr) shader.Expr {
	t := x.Type()
	if i.Type() != intType && i.Type() != uintType {
		p.fail("index must be an integer")
	}
	var elem *shader.Type
	n, stride := t.Len, 4
	switch {
	case t.Basic == shader.Array:
		elem, stride = t.Elem, p.layout(t).stride
	case t.Matrix():
		elem, n, stride = t.Shape(1, t.Rows), t.Cols, p.layout(t).stride
	case t.Vector():
		elem, n, stride = t.Shape(1, 1), t.Rows, t.ScalarBytes()
	default:
		p.fail("cannot index %s", t)
	}
	if p.abstract(i) != nil {
		i = p.materialize(i, shader.Int)
	}
	if v, ok := i.(*shader.Lit); ok && n > 0 && v.V[0] >= uint32(n) {
		p.fail("index exceeds size of %s", t)
	}
	if b, ok := x.(*shader.Memory); ok {
		last := u32(uint32(n - 1))
		if n == 0 {
			count := p.length(b)
			if b.Block.ViewBytes != nil {
				count = shader.Fold(&shader.Builtin{Name: "max", Args: []shader.Expr{count, u32(1)}, T: uintType})
			}
			last = p.op(shader.Sub, count, u32(1))
		}
		k := cast(i, uintType)
		// Every dynamic offset used in Metal source is bounded by the
		// declaration or the binding size, including nested accesses.
		k = shader.Fold(&shader.Builtin{Name: "min", Args: []shader.Expr{k, last}, T: uintType})
		d := p.op(shader.Mul, k, u32(uint32(stride)))
		return &shader.Memory{Block: b.Block, Offset: p.op(shader.Add, b.Offset, d), T: elem}
	}
	return shader.Fold(&shader.Index{X: x, I: i, T: elem})
}

func (p *parser) member(x shader.Expr, name string) shader.Expr {
	t := x.Type()
	if t.Basic == shader.StructOf {
		for i, f := range t.Struct.Fields {
			if f.Name != name {
				continue
			}
			if b, ok := x.(*shader.Memory); ok {
				return &shader.Memory{Block: b.Block, Offset: p.op(shader.Add, b.Offset, u32(uint32(f.Offset))), T: f.Type, ViewCount: b.ViewCount}
			}
			return shader.Fold(&shader.Member{X: x, Field: i})
		}
		p.fail("unknown member %q", name)
	}
	if !t.Vector() || len(name) > 4 {
		p.fail("invalid field %q", name)
	}
	alphabet := "xyzw"
	if strings.IndexByte("rgba", name[0]) >= 0 {
		alphabet = "rgba"
	}
	var comps []uint8
	for _, c := range name {
		k := strings.IndexRune(alphabet, c)
		if k < 0 || k >= t.Rows {
			p.fail("invalid swizzle %q", name)
		}
		comps = append(comps, uint8(k))
	}
	if _, ok := x.(*shader.Memory); ok && len(comps) == 1 {
		return p.index(x, u32(uint32(comps[0])))
	}
	if a := p.abstract(x); a != nil {
		var out []int64
		for _, i := range comps {
			out = append(out, a[i])
		}
		return p.abstractInt(out)
	}
	return shader.Fold(&shader.Swizzle{X: x, Comps: comps, T: t.Shape(1, len(comps))})
}

func (p *parser) length(x *shader.Memory) shader.Expr {
	if x.T.Basic == shader.Array && x.T.Len == 0 && x.Block.ViewBytes != nil {
		if x.ViewCount != nil {
			return x.ViewCount
		}
		n := x.Block.ViewBytes
		return p.viewCount(p.op(shader.Sub, n, p.viewLimit(x.Offset, n)), 0, p.layout(x.T).stride)
	}
	r := p.buffers[x.Block]
	if r == nil || r.Count == nil || x.T.Basic != shader.Array || x.T.Len != 0 {
		p.fail("arrayLength requires a runtime-sized array")
	}
	return &shader.Ref{Var: r.Count}
}

func isVecOrMat(s string) bool {
	if len(s) < 4 {
		return false
	}
	if strings.HasPrefix(s, "vec") {
		_, err := strconv.Atoi(s[3:4])
		return err == nil
	}
	return strings.HasPrefix(s, "mat") && len(s) >= 6 && s[4] == 'x'
}
