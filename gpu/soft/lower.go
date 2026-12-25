package soft

import (
	"math"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Inputs with numbers from inSpecial on are the gl_ variables'; those below
// are the scalars of the varyings, or in the vertex shader four for each
// attribute location.
const (
	inSpecial = 1 << 16
	inFragX   = inSpecial + iota - 1
	inFragY
	inFragZ
	inFragW
	inFront
	inPrimitiveID
	inSampleID
	inSampleMask
	inPointX
	inPointY
	inVertexID
	inInstanceID
	inGlobalX
	inGlobalY
	inGlobalZ
	inLocalX
	inLocalY
	inLocalZ
	inWorkX
	inWorkY
	inWorkZ
	inNumX
	inNumY
	inNumZ
	inLocalIndex
)

// output is what a shader leaves.
type output struct {
	colors     [8][4]val // of a fragment shader, by location; none: not written
	depth      val
	sampleMask val
	killed     val   // the lanes that discarded
	position   []val // of a vertex shader
	pointSize  val
	varyings   []val
}

// lower turns a shader's tree into operations: every call is inlined, and
// a variable is the values it has at a point of the program.
type lower struct {
	*builder
	prog *shader.Program
	vars map[*shader.Var][]val
	// changes are what a branch did to vars, to undo and merge
	changes []change
	live    *shader.Var // the lanes that haven't left the loop, function or switch
	killed  *shader.Var
	fns     []*frame
	breaks  []*shader.Var // the lanes that left each loop or switch around
	depth   int           // of branches and loops
	end     uint32        // the label at the end of main
	effects map[*shader.Func]map[*shader.Var]bool
	mask    val // enclosing branch conditions for writes visible outside the invocation
	fail    string
}

type frame struct {
	returned, result *shader.Var
}

type change struct {
	v   *shader.Var
	old []val
}

func lowerShader(p *shader.Program, s *shader.Shader) (*builder, output, string) {
	l := &lower{builder: newBuilder(), prog: p, vars: map[*shader.Var][]val{}, live: &shader.Var{}, killed: &shader.Var{},
		effects: map[*shader.Func]map[*shader.Var]bool{}}
	l.mask = l.imm(1)
	l.end = l.label()
	l.vars[l.live], l.vars[l.killed] = []val{l.imm(1)}, []val{l.imm(0)}
	for _, v := range s.Globals {
		if v.Storage == shader.Uniform || !v.Used && v.Storage != shader.Output {
			continue
		}
		switch {
		case v.Storage == shader.Input:
			l.vars[v] = l.inputs(v, s.Fragment)
		case v.Init != nil:
			l.vars[v] = l.expr(v.Init)
		default:
			l.vars[v] = l.zeros(v.Type.Size())
		}
	}
	special := func(name string, in ...int) {
		if v := s.Special(name); v != nil {
			for _, i := range in {
				l.vars[v] = append(l.vars[v], l.input(i))
			}
		}
	}
	special("gl_FragCoord", inFragX, inFragY, inFragZ, inFragW)
	special("gl_FrontFacing", inFront)
	special("gl_PrimitiveID", inPrimitiveID)
	special("gl_SampleID", inSampleID)
	special("gl_SampleMaskIn", inSampleMask)
	special("gl_PointCoord", inPointX, inPointY)
	special("gl_VertexID", inVertexID)
	special("gl_InstanceID", inInstanceID)
	special("gl_GlobalInvocationID", inGlobalX, inGlobalY, inGlobalZ)
	special("gl_LocalInvocationID", inLocalX, inLocalY, inLocalZ)
	special("gl_WorkGroupID", inWorkX, inWorkY, inWorkZ)
	special("gl_NumWorkGroups", inNumX, inNumY, inNumZ)
	special("gl_LocalInvocationIndex", inLocalIndex)
	outs := map[string]*shader.Var{}
	for _, n := range []string{"gl_Position", "gl_PointSize", "gl_FragColor", "gl_FragData", "gl_SampleMask", "gl_FragDepth", "gl_FragDepthEXT"} {
		if v := s.Special(n); v != nil {
			l.vars[v] = l.zeros(v.Type.Size())
			outs[n] = v
		}
	}
	l.call(s.Main, nil)
	l.control(opLabel, none, none, none, l.end)

	o := output{depth: none, sampleMask: none, pointSize: none, killed: none}
	for i := range o.colors {
		o.colors[i] = [4]val{none, none, none, none}
	}
	if s == p.Compute {
		return l.builder, o, l.fail
	}
	if !s.Fragment {
		o.position = l.zeros(4)
		if v := outs["gl_Position"]; v != nil {
			o.position = l.vars[v]
		}
		if v := outs["gl_PointSize"]; v != nil {
			o.pointSize = l.vars[v][0]
		}
		o.varyings = l.zeros(len(p.Varyings))
		for _, v := range s.Globals {
			if at := p.Slot(v); v.Storage == shader.Output && at >= 0 {
				copy(o.varyings[at:], l.vars[v])
			}
		}
		return l.builder, o, l.fail
	}
	if v := outs["gl_FragColor"]; v != nil && v.Written {
		copy(o.colors[0][:], l.vars[v])
		if s.Exts["GL_EXT_draw_buffers"] { // to all of them
			for i := range o.colors {
				o.colors[i] = o.colors[0]
			}
		}
	}
	if v := outs["gl_FragData"]; v != nil && v.Written {
		for i := range v.Type.Len {
			copy(o.colors[i][:], l.vars[v][4*i:])
		}
	}
	if v := outs["gl_SampleMask"]; v != nil {
		o.sampleMask = l.vars[v][0]
	}
	for _, n := range []string{"gl_FragDepth", "gl_FragDepthEXT"} {
		if v := outs[n]; v != nil && v.Written {
			o.depth = l.vars[v][0]
		}
	}
	for _, v := range s.Globals {
		if v.Storage != shader.Output {
			continue
		}
		e, n := v.Type, 1
		if e.Basic == shader.Array {
			e, n = v.Type.Elem, v.Type.Len
		}
		for i := range n {
			c := &o.colors[max(v.Location, 0)+i]
			copy(c[:], l.vars[v][i*e.Size():(i+1)*e.Size()])
		}
	}
	if k := l.vars[l.killed][0]; s.Discards {
		if c, ok := l.isConst(k); !ok || c != 0 {
			o.killed = k
		}
	}
	return l.builder, o, l.fail
}

func (l *lower) input(i int) val {
	return l.node(node{op: opInput, class: varying, a: none, b: none, c: none, imm: uint32(i)})
}

// inputs are the values of an attribute or a fragment shader's varying.
func (l *lower) inputs(v *shader.Var, fragment bool) []val {
	at := l.prog.Slot(v)
	out := make([]val, 0, v.Type.Size())
	if fragment {
		for i := range v.Type.Size() {
			out = append(out, l.input(at+i))
		}
		return out
	}
	for c := range v.Type.Cols {
		for r := range v.Type.Rows {
			out = append(out, l.input(4*(at+c)+r))
		}
	}
	return out
}

func (l *lower) zeros(n int) []val {
	l.spend(n)
	z := l.imm(0)
	out := make([]val, n)
	for i := range out {
		out[i] = z
	}
	return out
}

func (l *lower) set(v *shader.Var, vals []val) {
	l.changes = append(l.changes, change{v, l.vars[v]})
	l.vars[v] = vals
}

func (l *lower) get1(v *shader.Var) val    { return l.vars[v][0] }
func (l *lower) set1(v *shader.Var, x val) { l.set(v, []val{x}) }

func (l *lower) isTrue(v val) bool {
	c, ok := l.isConst(v)
	return ok && c != 0
}

func (l *lower) isFalse(v val) bool {
	c, ok := l.isConst(v)
	return ok && c == 0
}

// ---------------------------------------------------------------------------
// Places

// place is something an expression names: scalars of a variable, or of the
// uniforms.
type place struct {
	memory *shader.Memory
	t      *shader.Type
	v      *shader.Var
	// sel are the scalars of v it is, one list for each value of index
	sel   [][]int
	index val
	// a uniform's: the first word, or the byte in a block, and what is
	// added to it
	uniform bool
	block   int // -1: outside of blocks
	at      int
	plus    val
	row     bool // matrices are row by row
	step    int  // from a vector's component to the next, in a block
}

// place finds the place of an expression; ok is false when it is a value
// that has none.
func (l *lower) place(e shader.Expr) (p place, ok bool) {
	switch x := e.(type) {
	case *shader.Memory:
		return place{t: x.T, v: x.Block.Var, memory: x, block: l.prog.BlockIndex(x.Block), plus: l.expr(x.Offset)[0], index: none}, true
	case *shader.Ref:
		v := x.Var
		p = place{t: v.Type, v: v, index: none, plus: none, block: -1, step: 4}
		switch {
		case v.Block != nil:
			p.uniform, p.block, p.at, p.row = true, l.prog.BlockIndex(v.Block), v.Offset, v.RowMajor
		case v.Storage == shader.Uniform || v.Name == "gl_DepthRange" && v.Storage == shader.Special:
			p.uniform, p.at = true, l.prog.Slot(v)
		default:
			l.spend(v.Type.Size())
			all := make([]int, v.Type.Size())
			for i := range all {
				all[i] = i
			}
			p.sel = [][]int{all}
		}
		return p, true
	case *shader.Index:
		if p, ok = l.place(x.X); !ok {
			return p, false
		}
		return l.element(p, x), true
	case *shader.Member:
		if p, ok = l.place(x.X); !ok {
			return p, false
		}
		s := p.t.Struct
		t := s.Fields[x.Field].Type
		if p.uniform && p.block >= 0 {
			if p.v.Block != nil && p.t == p.v.Block.Type { // the block itself
				p.at, p.row = p.at+s.Fields[x.Field].Offset, s.Fields[x.Field].RowMajor
			} else {
				p.at += shader.FieldOffset140(s, x.Field, p.row)
			}
			p.t = t
			return p, true
		}
		at := 0
		for _, f := range s.Fields[:x.Field] {
			at += f.Type.Size()
		}
		if p.uniform {
			p.at += at
		} else {
			p.sel = cut(p.sel, at, t.Size())
		}
		p.t = t
		return p, true
	case *shader.Swizzle:
		if p, ok = l.place(x.X); !ok || p.uniform || p.memory != nil {
			return p, false
		}
		sel := make([][]int, len(p.sel))
		for i, s := range p.sel {
			for _, c := range x.Comps {
				sel[i] = append(sel[i], s[c])
			}
		}
		p.sel, p.t = sel, x.T
		return p, true
	}
	return p, false
}

func cut(sel [][]int, at, n int) [][]int {
	out := make([][]int, len(sel))
	for i, s := range sel {
		out[i] = s[at : at+n]
	}
	return out
}

// element is the place of an array's element, a matrix's column or a
// vector's component.
func (l *lower) element(p place, x *shader.Index) place {
	i := l.expr(x.I)[0]
	c, fixed := l.isConst(i)
	n := x.T.Size()
	total := p.t.Size() / max(n, 1)
	if p.t.Basic == shader.Array {
		total = p.t.Len
	}
	if fixed {
		c = min(c, uint32(total-1))
	}
	if p.uniform {
		step := n
		if p.block >= 0 {
			switch {
			case p.t.Basic == shader.Array && p.t == p.v.Type && p.v.Block.Var == p.v: // an array of blocks
				p.block, p.t = p.block+int(c), x.T
				return p
			case p.t.Basic == shader.Array:
				step = shader.Stride140(p.t, p.row)
			case p.t.Matrix() && p.row:
				step, p.step = 4, 16
			case p.t.Matrix():
				step = 16
			default:
				step = p.step
			}
		}
		p.t = x.T
		if fixed {
			p.at += int(c) * step
			return p
		}
		d := l.do(opIMul, i, l.imm(uint32(step)))
		if p.plus != none {
			d = l.do(opIAdd, p.plus, d)
		}
		p.plus = d
		return p
	}
	p.t = x.T
	if fixed {
		p.sel = cut(p.sel, int(c)*n, n)
		return p
	}
	var sel [][]int
	for _, s := range p.sel {
		for k := range total {
			sel = append(sel, s[k*n:(k+1)*n])
		}
	}
	last := l.imm(uint32(total - 1))
	i = l.do(opSelect, l.do(opULe, i, last), i, last) // reads and writes stay inside
	if p.index != none {
		i = l.do(opIAdd, l.do(opIMul, p.index, l.imm(uint32(total))), i)
	}
	p.sel, p.index = sel, i
	return p
}

// load reads a place.
func (l *lower) load(p place) []val {
	if m := p.memory; m != nil {
		out := make([]val, m.T.Size())
		for i, t := range m.T.Components(nil) {
			n := node{op: opBlock, class: max(uniform, l.classOf(p.plus)), a: p.plus, b: val(p.block), c: none, imm: uint32(m.ScalarOffset(i))}
			if t.Half {
				n.op = opBlockHalf
			}
			if m.Block.Writable {
				// An earlier instruction or a neighbouring invocation can
				// change writable storage, even at a constant address.
				n.class, n.list = varying, []val{}
			}
			out[i] = l.node(n)
		}
		return out
	}
	if p.uniform {
		if p.block >= 0 {
			return l.loadBlock(p.t, p.block, p.at, p.plus, p.row, p.step, nil)
		}
		out := make([]val, p.t.Size())
		for i := range out {
			if p.t.Has(shader.Sampler) {
				if s := l.prog.SamplerAt(p.at + i); s >= 0 {
					out[i] = l.imm(uint32(s))
					continue
				}
			}
			out[i] = l.immOp(opUniform, none, none, uint32(p.at+i))
			if p.plus != none {
				out[i] = l.immOp(opUniDyn, p.plus, none, uint32(p.at+i))
			}
		}
		if p.plus != none && p.t.Basic == shader.Sampler { // an array of samplers: which slot
			var list []val
			for w := p.at; ; w++ {
				s := l.prog.SamplerAt(w)
				if s < 0 || l.prog.Samplers[s].Type != p.t {
					break
				}
				list = append(list, l.imm(uint32(s)))
			}
			return []val{l.gather(p.plus, list)}
		}
		return out
	}
	vals := l.vars[p.v]
	if vals == nil {
		vals = l.zeros(p.v.Type.Size())
	}
	if p.index == none {
		s := p.sel[0]
		out := make([]val, len(s))
		for i, c := range s {
			out[i] = vals[c]
		}
		return out
	}
	out := make([]val, len(p.sel[0]))
	for i := range out {
		list := make([]val, len(p.sel))
		for k, s := range p.sel {
			list[k] = vals[s[i]]
		}
		out[i] = l.gather(p.index, list)
	}
	return out
}

func (l *lower) loadBlock(t *shader.Type, block, at int, plus val, row bool, step int, out []val) []val {
	word := func(at int) {
		out = append(out, l.node(node{op: opBlock, class: max(uniform, l.classOf(plus)), a: plus, b: val(block), c: none, imm: uint32(at)}))
	}
	switch {
	case t.Basic == shader.Array:
		n := shader.Stride140(t, row)
		for i := range t.Len {
			out = l.loadBlock(t.Elem, block, at+i*n, plus, row, 4, out)
		}
	case t.Basic == shader.StructOf:
		for i, f := range t.Struct.Fields {
			off, r := shader.FieldOffset140(t.Struct, i, row), row
			if f.Offset != 0 || f.RowMajor { // a block's own members
				off, r = f.Offset, f.RowMajor
			}
			out = l.loadBlock(f.Type, block, at+off, plus, r, 4, out)
		}
	case t.Matrix():
		for c := range t.Cols {
			for r := range t.Rows {
				if row {
					word(at + 16*r + 4*c)
				} else {
					word(at + 16*c + 4*r)
				}
			}
		}
	default:
		for i := range t.Rows {
			if t.Basic == shader.Bool {
				word(at + i*step)
				out[len(out)-1] = l.do(opINe, out[len(out)-1], l.imm(0))
				continue
			}
			word(at + i*step)
		}
	}
	return out
}

// store writes a place, in the lanes that are live.
func (l *lower) store(p place, vals []val) {
	if m := p.memory; m != nil {
		active := l.active()
		for i, t := range m.T.Components(nil) {
			addr := l.do(opIAdd, p.plus, l.imm(uint32(m.ScalarOffset(i))))
			op := opStore
			if t.Half {
				op = opStoreHalf
			}
			l.control(op, addr, vals[i], active, uint32(p.block))
		}
		return
	}
	old := l.vars[p.v]
	if old == nil {
		old = l.zeros(p.v.Type.Size())
	}
	now := append([]val(nil), old...)
	live := l.get1(l.live)
	for k, s := range p.sel {
		m := live
		if p.index != none {
			m = l.do(opAnd, m, l.do(opIEq, p.index, l.imm(uint32(k))))
		}
		for i, c := range s {
			now[c] = l.do(opSelect, m, vals[i], now[c])
		}
	}
	l.set(p.v, now)
}

// ---------------------------------------------------------------------------
// Expressions

func (l *lower) conv(v val, from, to shader.Basic) val {
	switch {
	case from == to:
		return v
	case to == shader.Bool:
		if from == shader.Float {
			return l.do(opFNe, v, l.imm(0))
		}
		return l.do(opINe, v, l.imm(0))
	case to == shader.Float:
		if from == shader.Uint {
			return l.do(opU2F, v)
		}
		return l.do(opI2F, v)
	case from == shader.Float && to == shader.Int:
		return l.do(opF2I, v)
	case from == shader.Float:
		return l.do(opF2U, v)
	}
	return v
}

// expr computes an expression's scalars.
func (l *lower) expr(e shader.Expr) []val {
	v := l.evaluate(e)
	if t := e.Type(); t != nil && t.Half {
		switch e.(type) {
		case *shader.Construct, *shader.Binary, *shader.Builtin, *shader.Unary:
			return l.half(v)
		}
	}
	return v
}

func (l *lower) half(v []val) []val {
	out := make([]val, len(v))
	for i, x := range v {
		out[i] = l.do(opQuantizeHalf, x)
	}
	return out
}

func (l *lower) evaluate(e shader.Expr) []val {
	l.spend(1)
	switch x := e.(type) {
	case *shader.Lit:
		out := make([]val, len(x.V))
		for i, v := range x.V {
			out[i] = l.imm(v)
		}
		return out
	case *shader.Ref, *shader.Memory:
		p, _ := l.place(x)
		return l.load(p)
	case *shader.Index:
		if p, ok := l.place(x); ok {
			return l.load(p)
		}
		all := l.expr(x.X)
		i := l.expr(x.I)[0]
		n := x.T.Size()
		out := make([]val, n)
		for c := range out {
			var list []val
			for k := c; k < len(all); k += n {
				list = append(list, all[k])
			}
			out[c] = l.gather(i, list)
		}
		return out
	case *shader.Member:
		if p, ok := l.place(x); ok {
			return l.load(p)
		}
		all, at := l.expr(x.X), 0
		for _, f := range x.X.Type().Struct.Fields[:x.Field] {
			at += f.Type.Size()
		}
		return all[at : at+x.Type().Size()]
	case *shader.Swizzle:
		all := l.expr(x.X)
		out := make([]val, len(x.Comps))
		for i, c := range x.Comps {
			out[i] = all[c]
		}
		return out
	case *shader.Unary:
		vals := l.expr(x.X)
		out := make([]val, len(vals))
		for i, v := range vals {
			switch {
			case x.Op == shader.Not:
				out[i] = l.not(v)
			case x.Op == shader.BitNot:
				out[i] = l.do(opXor, v, l.imm(math.MaxUint32))
			case x.Type().Basic == shader.Float:
				out[i] = l.do(opFNeg, v)
			default:
				out[i] = l.do(opISub, l.imm(0), v)
			}
		}
		return out
	case *shader.Binary:
		if x.Op == shader.LogicAnd || x.Op == shader.LogicOr {
			a := l.expr(x.X)[0]
			if and := x.Op == shader.LogicAnd; and && l.isFalse(a) || !and && l.isTrue(a) {
				return []val{a}
			}
			if l.simple(x.Y) {
				return []val{l.do(map[shader.Op]op{shader.LogicAnd: opAnd, shader.LogicOr: opOr}[x.Op], a, l.expr(x.Y)[0])}
			}
			second := func() []val { return l.expr(x.Y) }
			if x.Op == shader.LogicAnd {
				return l.branch(a, second, func() []val { return []val{l.imm(0)} })
			}
			return l.branch(a, func() []val { return []val{l.imm(1)} }, second)
		}
		return l.binary(x.Op, l.expr(x.X), l.expr(x.Y), x.X.Type(), x.Y.Type())
	case *shader.Assign:
		p, _ := l.place(x.X)
		vals := l.expr(x.Y)
		if x.Op != shader.NoOp {
			vals = l.binary(x.Op, l.load(p), vals, x.X.Type(), x.Y.Type())
			if x.Type().Half {
				vals = l.half(vals)
			}
		}
		l.store(p, vals)
		return vals
	case *shader.IncDec:
		p, _ := l.place(x.X)
		old := l.load(p)
		now := make([]val, len(old))
		for i, v := range old {
			o, one := opIAdd, l.imm(1)
			if x.Dec {
				one = l.imm(math.MaxUint32)
			}
			if x.X.Type().Basic == shader.Float {
				if o, one = opFAdd, l.f(1); x.Dec {
					one = l.f(-1)
				}
			}
			now[i] = l.do(o, v, one)
		}
		l.store(p, now)
		if x.Post {
			return old
		}
		return now
	case *shader.Cond:
		c := l.expr(x.C)[0]
		if v, ok := l.isConst(c); ok {
			if v != 0 {
				return l.expr(x.X)
			}
			return l.expr(x.Y)
		}
		if l.simple(x.X) && l.simple(x.Y) {
			return l.choose(c, l.expr(x.X), l.expr(x.Y))
		}
		return l.branch(c, func() []val { return l.expr(x.X) }, func() []val { return l.expr(x.Y) })
	case *shader.Comma:
		l.expr(x.X)
		return l.expr(x.Y)
	case *shader.Construct:
		return l.construct(x)
	case *shader.Call:
		return l.call(x.Fn, x.Args)
	case *shader.Builtin:
		return l.builtin(x)
	case *shader.Texture:
		return l.texture(x)
	}
	panic("webgl: unknown expression")
}

func (l *lower) choose(c val, a, b []val) []val {
	out := make([]val, len(a))
	for i := range a {
		out[i] = l.do(opSelect, c, a[i], b[i])
	}
	return out
}

// simple reports whether an expression has no effects and is cheap enough
// to compute in every lane.
func (l *lower) simple(e shader.Expr) bool {
	n := 0
	ok := true
	walkExpr(e, func(e shader.Expr) {
		n++
		switch e.(type) {
		case *shader.Assign, *shader.IncDec, *shader.Call, *shader.Texture, *shader.Memory:
			ok = false
		}
	})
	return ok && n < 24
}

func (l *lower) binary(o shader.Op, a, b []val, ta, tb *shader.Type) []val {
	k := ta.Basic
	if o == shader.Equal || o == shader.NotEqual {
		same := l.imm(1)
		for i, k := range ta.Kinds(nil) {
			eq := opIEq
			if k == shader.Float {
				eq = opFEq
			}
			same = l.do(opAnd, same, l.do(eq, a[i], b[i]))
		}
		if o == shader.NotEqual {
			same = l.not(same)
		}
		return []val{same}
	}
	if o == shader.MatMul {
		return l.matMul(a, b, ta, tb)
	}
	var f op
	swap, not := false, false
	pick := func(fl, i, u op) {
		f = map[shader.Basic]op{shader.Float: fl, shader.Int: i, shader.Uint: u, shader.Bool: i}[k]
	}
	switch o {
	case shader.Add:
		pick(opFAdd, opIAdd, opIAdd)
	case shader.Sub:
		pick(opFSub, opISub, opISub)
	case shader.Mul:
		pick(opFMul, opIMul, opIMul)
	case shader.Div:
		pick(opFDiv, opIDiv, opUDiv)
	case shader.Mod:
		pick(opNop, opIMod, opUMod)
	case shader.And, shader.LogicAnd:
		f = opAnd
	case shader.Or, shader.LogicOr:
		f = opOr
	case shader.Xor, shader.LogicXor:
		f = opXor
	case shader.Shl:
		f = opShl
	case shader.Shr:
		pick(opNop, opShr, opUShr)
	case shader.Less:
		pick(opFLt, opILt, opULt)
	case shader.Greater:
		pick(opFLt, opILt, opULt)
		swap = true
	case shader.LessEqual:
		pick(opFLe, opILe, opULe)
	case shader.GreaterEqual:
		pick(opFLe, opILe, opULe)
		swap = true
	}
	out := make([]val, max(len(a), len(b)))
	for i := range out {
		x, y := a[i%len(a)], b[i%len(b)]
		if swap {
			x, y = y, x
		}
		if out[i] = l.do(f, x, y); not {
			out[i] = l.not(out[i])
		}
	}
	return out
}

func (l *lower) matMul(a, b []val, ta, tb *shader.Type) []val {
	sum := func(n int, x, y func(k int) val) val {
		var s val
		for k := range n {
			p := l.do(opFMul, x(k), y(k))
			if k == 0 {
				s = p
			} else {
				s = l.do(opFAdd, s, p)
			}
		}
		return s
	}
	var out []val
	if !ta.Matrix() { // a row
		for c := range tb.Cols {
			out = append(out, sum(tb.Rows, func(k int) val { return a[k] }, func(k int) val { return b[c*tb.Rows+k] }))
		}
		return out
	}
	for c := range tb.Cols { // (1 for a vector)
		for r := range ta.Rows {
			out = append(out, sum(ta.Cols, func(k int) val { return a[k*ta.Rows+r] }, func(k int) val { return b[c*tb.Rows+k] }))
		}
	}
	return out
}

func (l *lower) construct(x *shader.Construct) []val {
	t := x.T
	var out []val
	if t.Basic == shader.Array || t.Basic == shader.StructOf {
		for _, a := range x.Args {
			out = append(out, l.expr(a)...)
		}
		return out
	}
	if len(x.Args) == 1 {
		at := x.Args[0].Type()
		a := l.expr(x.Args[0])
		switch {
		case t.Matrix() && (at.Matrix() || at.Size() == 1):
			for c := range t.Cols {
				for r := range t.Rows {
					switch {
					case at.Matrix() && c < at.Cols && r < at.Rows:
						out = append(out, a[c*at.Rows+r])
					case at.Matrix() && c == r:
						out = append(out, l.f(1))
					case !at.Matrix() && c == r:
						out = append(out, l.conv(a[0], at.Basic, shader.Float))
					default:
						out = append(out, l.imm(0))
					}
				}
			}
			return out
		case at.Size() == 1:
			v := l.conv(a[0], at.Basic, t.Basic)
			for range t.Size() {
				out = append(out, v)
			}
			return out
		}
		for i := range t.Size() {
			out = append(out, l.conv(a[i], at.Basic, t.Basic))
		}
		return out
	}
	for _, a := range x.Args {
		for _, v := range l.expr(a) {
			if len(out) < t.Size() {
				out = append(out, l.conv(v, a.Type().Basic, t.Basic))
			}
		}
	}
	return out
}

func (l *lower) call(f *shader.Func, args []shader.Expr) []val {
	if len(l.fns) > 200 {
		panic(complexityLimit{})
	}
	var in [][]val
	outs := make([]place, len(args))
	for i, a := range args {
		p := f.Params[i]
		if p.Out {
			outs[i], _ = l.place(a)
			if p.In {
				in = append(in, l.load(outs[i]))
			} else {
				in = append(in, l.zeros(p.Type.Size()))
			}
			continue
		}
		in = append(in, l.expr(a))
	}
	for i := range args {
		l.set(f.Params[i], in[i])
	}
	fr := &frame{returned: &shader.Var{}, result: &shader.Var{Type: f.Result}}
	l.set1(fr.returned, l.imm(0))
	l.set(fr.result, l.zeros(f.Result.Size()))
	live := l.get1(l.live)
	l.fns = append(l.fns, fr)
	breaks := l.breaks
	l.breaks = nil
	l.stmts(f.Body.List)
	l.breaks = breaks
	l.fns = l.fns[:len(l.fns)-1]
	l.set1(l.live, live)
	for i := range args {
		if f.Params[i].Out {
			l.store(outs[i], l.vars[f.Params[i]])
		}
	}
	return l.vars[fr.result]
}

func (l *lower) texture(x *shader.Texture) []val {
	t := &texOp{how: x.How, component: x.Component, of: x.Sampler.Type().Of, dim: x.Sampler.Type().Dim, ref: none, lod: none}
	t.coord = [4]val{none, none, none, none}
	t.dx, t.dy = [3]val{none, none, none}, [3]val{none, none, none}
	t.slot = l.expr(x.Sampler)[0]
	if t.dim == shader.DimExternal {
		t.dim = shader.Dim2D
	}
	if x.How != shader.SampleSize {
		c := l.expr(x.Coord)
		t.n = map[shader.Dim]int{shader.Dim2D: 2, shader.DimCube: 3, shader.Dim3D: 3, shader.Dim2DArray: 3, shader.DimCubeArray: 4}[t.dim]
		if x.Compare != nil {
			t.ref = l.expr(x.Compare)[0]
		} else if x.Sampler.Type().Shadow {
			t.ref = c[t.n]
		}
		if x.Proj {
			q := c[len(c)-1]
			c = append([]val(nil), c...)
			for i := range t.n {
				c[i] = l.do(opFDiv, c[i], q)
			}
			if t.ref != none {
				t.ref = l.do(opFDiv, t.ref, q)
			}
		}
		copy(t.coord[:t.n], c)
	}
	if x.Lod != nil {
		t.lod = l.expr(x.Lod)[0]
	}
	if x.Dx != nil {
		copy(t.dx[:], l.expr(x.Dx))
		copy(t.dy[:], l.expr(x.Dy))
	}
	copy(t.offset[:], x.Offset)
	t.lanes = l.classOf(t.slot) != constant
	n := l.node(node{op: opTex, class: varying, a: none, b: none, c: none, tex: t})
	outs := make([]val, x.T.Size())
	for i := range outs {
		outs[i] = l.node(node{op: opTexOut, class: varying, a: n, b: none, c: none, imm: uint32(i)})
	}
	l.nodes[n].list = outs
	return outs
}

// ---------------------------------------------------------------------------
// Statements

func (l *lower) stmts(list []shader.Stmt) {
	for _, s := range list {
		if l.isFalse(l.get1(l.live)) || l.fail != "" {
			return
		}
		l.stmt(s)
	}
}

func (l *lower) stmt(s shader.Stmt) {
	l.spend(1)
	switch x := s.(type) {
	case *shader.BlockStmt:
		l.stmts(x.List)
	case *shader.DeclStmt:
		if x.Init != nil {
			l.set(x.Var, l.expr(x.Init))
		} else {
			l.set(x.Var, l.zeros(x.Var.Type.Size()))
		}
	case *shader.ExprStmt:
		l.expr(x.X)
	case *shader.IfStmt:
		c := l.expr(x.Cond)[0]
		killed := l.get1(l.killed)
		els := func() []val { return nil }
		if x.Else != nil {
			els = func() []val { l.stmts(x.Else.List); return nil }
		}
		l.branch(c, func() []val { l.stmts(x.Then.List); return nil }, els)
		if k := l.get1(l.killed); k != killed && l.depth == 0 {
			l.control(opJumpDead, k, none, none, l.end) // nothing is left to compute
		}
	case *shader.LoopStmt:
		l.loop(x)
	case *shader.SwitchStmt:
		l.switchStmt(x)
	case *shader.ReturnStmt:
		f := l.fns[len(l.fns)-1]
		live := l.get1(l.live)
		if x.X != nil {
			l.set(f.result, l.choose(live, l.expr(x.X), l.vars[f.result]))
		}
		l.set1(f.returned, l.do(opOr, l.get1(f.returned), live))
		l.set1(l.live, l.imm(0))
	case *shader.BreakStmt:
		b := l.breaks[len(l.breaks)-1]
		l.set1(b, l.do(opOr, l.get1(b), l.get1(l.live)))
		l.set1(l.live, l.imm(0))
	case *shader.ContinueStmt:
		l.set1(l.live, l.imm(0)) // until the iteration's end
	case *shader.DiscardStmt:
		// the lanes go on, for the derivatives of others
		l.set1(l.killed, l.do(opOr, l.get1(l.killed), l.get1(l.live)))
	}
}

// branch runs then and els for the lanes that have c or not, and merges
// what they changed and returned.
func (l *lower) branch(c val, then, els func() []val) []val {
	if v, ok := l.isConst(c); ok {
		if v != 0 {
			return then()
		}
		return els()
	}
	c = l.do(opAnd, c, l.get1(l.live))
	outer := l.changes
	run := func(f func() []val, yes bool) (map[*shader.Var][]val, []val) {
		l.changes = nil
		l.push()
		l.depth++
		mask := l.mask
		if l.prog.Compute != nil || l.prog.Fragment.WGSL {
			cond := c
			if !yes {
				cond = l.not(cond)
			}
			l.mask = l.do(opAnd, mask, cond)
		}
		out := f()
		l.mask = mask
		l.depth--
		l.pop()
		now := map[*shader.Var][]val{}
		for _, ch := range l.changes {
			now[ch.v] = l.vars[ch.v]
		}
		for i := len(l.changes) - 1; i >= 0; i-- {
			l.vars[l.changes[i].v] = l.changes[i].old
		}
		return now, out
	}
	at, other, end := len(l.code), l.label(), l.label()
	l.control(opJumpNo, c, none, none, other)
	a, x := run(then, true)
	seq := l.changes
	l.control(opLabel, none, none, none, other)
	mid := len(l.code)
	l.control(opJumpAll, c, none, none, end)
	b, y := run(els, false)
	seq = append(seq, l.changes...)
	if len(l.code) == mid+1 { // nothing to run otherwise
		l.code = l.code[:mid]
	} else {
		l.control(opLabel, none, none, none, end)
	}
	if n := mid - 1 - at - 1; n < 4 && !l.jumps(at+1, mid-1) { // jumping costs more
		l.nodes[l.code[at]].op = opNop
		l.nodes[l.code[mid-1]].op = opNop
	}
	l.changes = outer
	done := map[*shader.Var]bool{}
	for _, ch := range seq {
		if done[ch.v] {
			continue
		}
		done[ch.v] = true
		old := l.vars[ch.v]
		p, q := a[ch.v], b[ch.v]
		if p == nil {
			p = old
		}
		if q == nil {
			q = old
		}
		if old == nil && (p == nil || q == nil) {
			continue // it was declared in there
		}
		now := make([]val, len(p))
		same := true
		for i := range p {
			now[i] = l.do(opSelect, c, p[i], q[i])
			same = same && old != nil && now[i] == old[i]
		}
		if !same {
			l.set(ch.v, now)
		}
	}
	if x == nil {
		return nil
	}
	return l.choose(c, x, y)
}

func (l *lower) jumps(from, to int) bool {
	for _, v := range l.code[from:to] {
		if o := l.nodes[v].op; o == opJump || o == opJumpNo || o == opJumpAll || o == opLoop || o == opTex {
			return true
		}
	}
	return false
}

func (l *lower) switchStmt(s *shader.SwitchStmt) {
	x := l.expr(s.X)[0]
	left := &shader.Var{}
	l.set1(left, l.imm(0))
	l.breaks = append(l.breaks, left)
	var match []val
	other := l.imm(1)
	for _, c := range s.Cases {
		m := l.imm(0)
		if !c.Default {
			m = l.do(opIEq, x, l.imm(c.Value))
			other = l.do(opAnd, other, l.not(m))
		}
		match = append(match, m)
	}
	for _, c := range s.Cases { // a case may use what one before it declares
		for _, st := range c.Body {
			if d, ok := st.(*shader.DeclStmt); ok {
				l.set(d.Var, l.zeros(d.Var.Type.Size()))
			}
		}
	}
	in := l.imm(0) // the lanes that run a case, as it matches or from the one before
	for i, c := range s.Cases {
		if c.Default {
			match[i] = other
		}
		in = l.do(opOr, in, match[i])
		if len(c.Body) == 0 {
			continue
		}
		l.branch(in, func() []val { l.stmts(c.Body); return nil }, func() []val { return nil })
	}
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.set1(l.live, l.do(opOr, l.get1(l.live), l.get1(left)))
}

func (l *lower) loop(s *shader.LoopStmt) {
	if s.Init != nil {
		l.stmt(s.Init)
	}
	if l.unroll(s) {
		return
	}
	info := l.loopInfo(s)
	left := &shader.Var{}
	fr := l.fns[len(l.fns)-1]
	entry := l.get1(l.live)

	// what changes lives in registers that the end of each run writes
	var carried []*shader.Var
	for _, v := range info.order {
		if l.vars[v] != nil {
			carried = append(carried, v)
		}
	}
	if info.discards {
		carried = append(carried, l.killed)
	}
	if info.returns {
		carried = append(carried, fr.returned, fr.result)
	}
	mine := map[val]bool{}
	regs := map[*shader.Var][]val{}
	for _, v := range carried {
		phis := make([]val, len(l.vars[v]))
		for i, x := range l.vars[v] {
			phis[i] = l.phi()
			if l.isBool(x) && (v == l.killed || v == fr.returned || v.Type != nil && v.Type.Basic == shader.Bool) {
				l.nodes[phis[i]].imm = 1
			}
			mine[phis[i]] = true
			l.control(opMove, phis[i], x, none, 0)
		}
		regs[v] = phis
	}
	active := l.phi()
	l.nodes[active].imm = 1
	l.control(opMove, active, entry, none, 0)
	start, exit := l.label(), l.label()
	l.control(opLoop, none, none, none, start)
	l.push()
	l.depth++
	for _, v := range carried {
		l.set(v, regs[v])
	}
	l.set1(l.live, active)
	l.breaks = append(l.breaks, left)
	l.set1(left, l.imm(0))
	cond := func() val {
		c := l.expr(s.Cond)[0]
		if s.CondVar != nil {
			l.set1(s.CondVar, c)
		}
		return c
	}
	run := active
	if s.Cond != nil && !s.Do {
		if l.simple(s.Cond) {
			run = l.do(opAnd, active, cond())
			l.set1(l.live, run)
			l.control(opJumpNo, run, none, none, exit)
		} else { // it may change things: as if (!cond) break
			c := cond()
			l.set1(left, l.do(opAnd, l.get1(l.live), l.not(c)))
			l.set1(l.live, l.do(opAnd, l.get1(l.live), c))
		}
	}
	l.stmts(s.Body.List)
	next := l.do(opAnd, run, l.not(l.do(opOr, l.get1(left), l.get1(fr.returned))))
	l.set1(l.live, next)
	if s.Post != nil {
		l.expr(s.Post)
	}
	if s.Do && s.Cond != nil {
		next = l.do(opAnd, next, cond())
	}
	type move struct{ to, from val }
	var moves []move
	for _, v := range carried {
		for i, x := range l.vars[v] {
			if x != regs[v][i] {
				moves = append(moves, move{regs[v][i], x})
			}
		}
	}
	for i, m := range moves { // a register another move writes first is copied
		if mine[m.from] {
			moves[i].from = l.node(node{op: opCopy, class: varying, a: m.from, b: none, c: none})
		}
	}
	for _, m := range moves {
		l.control(opMove, m.to, m.from, active, 0)
	}
	l.control(opLoopEnd, next, active, none, start)
	l.control(opLabel, none, none, none, exit)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.depth--
	l.pop()
	for _, v := range carried {
		l.set(v, regs[v])
	}
	l.set1(l.live, l.do(opAnd, entry, l.not(l.get1(fr.returned))))
}

// loopFacts are what a loop's code does.
type loopFacts struct {
	assigns          map[*shader.Var]bool
	order            []*shader.Var // of assigns
	declares         map[*shader.Var]bool
	discards         bool
	returns          bool
	breaks           bool // out of the loop itself
	size             int
	samplers         bool // indexes an array of samplers
	texturesOrDerivs bool
}

func (l *lower) loopInfo(s *shader.LoopStmt) *loopFacts {
	f := &loopFacts{assigns: map[*shader.Var]bool{}, declares: map[*shader.Var]bool{}}
	assign := func(v *shader.Var) {
		if !f.assigns[v] {
			f.assigns[v] = true
			f.order = append(f.order, v)
		}
	}
	expr := func(e shader.Expr) {
		walkExpr(e, func(e shader.Expr) {
			f.size++
			switch x := e.(type) {
			case *shader.Assign:
				assign(root(x.X))
			case *shader.IncDec:
				assign(root(x.X))
			case *shader.Call:
				for i, a := range x.Args {
					if x.Fn.Params[i].Out {
						assign(root(a))
					}
				}
				g := l.funcInfo(x.Fn)
				for _, v := range g.order {
					if v.Storage != shader.Local {
						assign(v)
					}
				}
				f.size += g.size
				f.discards = f.discards || g.discards
				f.samplers = f.samplers || g.samplers
			case *shader.Builtin:
				if x.Name == "modf" {
					assign(root(x.Args[1]))
				}
			case *shader.Index:
				if _, ok := x.I.(*shader.Lit); !ok && x.T.Basic == shader.Sampler {
					f.samplers = true
				}
			}
		})
	}
	var stmts func(list []shader.Stmt, inner bool)
	stmts = func(list []shader.Stmt, inner bool) {
		for _, s := range list {
			switch x := s.(type) {
			case *shader.BlockStmt:
				stmts(x.List, inner)
			case *shader.DeclStmt:
				f.declares[x.Var] = true
				if x.Init != nil {
					expr(x.Init)
				}
			case *shader.ExprStmt:
				expr(x.X)
			case *shader.IfStmt:
				expr(x.Cond)
				stmts(x.Then.List, inner)
				if x.Else != nil {
					stmts(x.Else.List, inner)
				}
			case *shader.LoopStmt:
				n := f.size
				if x.Init != nil {
					stmts([]shader.Stmt{x.Init}, true)
				}
				if x.CondVar != nil {
					f.declares[x.CondVar] = true
				}
				for _, e := range []shader.Expr{x.Cond, x.Post} {
					if e != nil {
						expr(e)
					}
				}
				stmts(x.Body.List, true)
				f.size += 3 * (f.size - n) // it runs some times
			case *shader.SwitchStmt:
				expr(x.X)
				for _, c := range x.Cases {
					stmts(c.Body, true)
				}
			case *shader.ReturnStmt:
				f.returns = true
				if x.X != nil {
					expr(x.X)
				}
			case *shader.BreakStmt:
				f.breaks = f.breaks || !inner
			case *shader.DiscardStmt:
				f.discards = true
			}
		}
	}
	if s.CondVar != nil {
		f.declares[s.CondVar] = true
	}
	for _, e := range []shader.Expr{s.Cond, s.Post} {
		if e != nil {
			expr(e)
		}
	}
	stmts(s.Body.List, false)
	order := f.order[:0]
	for _, v := range f.order {
		if !f.declares[v] {
			order = append(order, v)
		}
	}
	f.order = order
	return f
}

func (l *lower) funcInfo(fn *shader.Func) *loopFacts {
	return l.loopInfo(&shader.LoopStmt{Body: fn.Body})
}

// root is the variable an assignment changes.
func root(e shader.Expr) *shader.Var {
	for {
		switch x := e.(type) {
		case *shader.Ref:
			return x.Var
		case *shader.Memory:
			return x.Block.Var
		case *shader.Index:
			e = x.X
		case *shader.Member:
			e = x.X
		case *shader.Swizzle:
			e = x.X
		default:
			return nil
		}
	}
}

// unroll writes out a loop that counts from one constant to another, when
// it is short.
func (l *lower) unroll(s *shader.LoopStmt) bool {
	b, ok := s.Init.(*shader.BlockStmt)
	if !ok || len(b.List) != 1 || s.Cond == nil || s.Post == nil || s.Do {
		return false
	}
	d, ok := b.List[0].(*shader.DeclStmt)
	if !ok || !d.Var.Type.Scalar() {
		return false
	}
	i := d.Var
	if _, ok := l.isConst(l.vars[i][0]); !ok {
		return false
	}
	only := func(e shader.Expr) bool {
		ok := true
		walkExpr(e, func(e shader.Expr) {
			switch x := e.(type) {
			case *shader.Ref:
				ok = ok && x.Var == i
			case *shader.Call, *shader.Texture, *shader.Memory:
				ok = false
			}
		})
		return ok
	}
	if !only(s.Cond) || !only(s.Post) || l.funcInfo(&shader.Func{Body: s.Body}).assigns[i] {
		return false
	}
	f := l.loopInfo(s)
	most := 256
	if f.breaks && !f.samplers {
		most = 4 // leaving early saves more
	}
	live := l.get1(l.live)
	l.set1(l.live, l.imm(1)) // the counter is the same in every lane
	var counts []val
	first := l.vars[i][0]
	for {
		c, ok := l.isConst(l.expr(s.Cond)[0])
		if !ok || len(counts) > most {
			l.set1(i, first)
			l.set1(l.live, live)
			return false
		}
		if c == 0 {
			break
		}
		counts = append(counts, l.vars[i][0])
		l.expr(s.Post)
	}
	last := l.vars[i][0]
	if len(counts)*f.size > 8000 && !f.samplers && len(counts) > 1 {
		l.set1(i, first)
		l.set1(l.live, live)
		return false
	}
	l.set1(l.live, live)
	left := &shader.Var{}
	l.set1(left, l.imm(0))
	l.breaks = append(l.breaks, left)
	fr := l.fns[len(l.fns)-1]
	for _, c := range counts {
		l.set1(i, c)
		now := l.get1(l.live)
		if l.isFalse(now) {
			break
		}
		l.stmts(s.Body.List)
		l.set1(l.live, l.do(opAnd, now, l.not(l.do(opOr, l.get1(left), l.get1(fr.returned)))))
	}
	l.set1(i, last)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.set1(l.live, l.do(opAnd, live, l.not(l.get1(fr.returned))))
	return true
}

// walkExpr calls f for an expression and those in it.
func walkExpr(e shader.Expr, f func(shader.Expr)) {
	if e == nil {
		return
	}
	f(e)
	switch x := e.(type) {
	case *shader.Memory:
		walkExpr(x.Offset, f)
	case *shader.Unary:
		walkExpr(x.X, f)
	case *shader.Binary:
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *shader.Assign:
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *shader.IncDec:
		walkExpr(x.X, f)
	case *shader.Cond:
		walkExpr(x.C, f)
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *shader.Comma:
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *shader.Index:
		walkExpr(x.X, f)
		walkExpr(x.I, f)
	case *shader.Swizzle:
		walkExpr(x.X, f)
	case *shader.Member:
		walkExpr(x.X, f)
	case *shader.Call:
		for _, a := range x.Args {
			walkExpr(a, f)
		}
	case *shader.Builtin:
		for _, a := range x.Args {
			walkExpr(a, f)
		}
	case *shader.Construct:
		for _, a := range x.Args {
			walkExpr(a, f)
		}
	case *shader.Texture:
		walkExpr(x.Sampler, f)
		for _, a := range []shader.Expr{x.Coord, x.Lod, x.Dx, x.Dy} {
			if a != nil {
				walkExpr(a, f)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// The language's functions

func (l *lower) active() val {
	// Discarded fragments remain available for derivatives but can
	// no longer affect storage. Coverage excludes helper lanes at execution.
	return l.do(opAnd, l.mask, l.do(opAnd, l.get1(l.live), l.not(l.get1(l.killed))))
}

func (l *lower) builtin(x *shader.Builtin) []val {
	switch x.Name {
	case "workgroupUniformLoad":
		l.control(opBarrier, none, none, none, 0)
		v := l.expr(x.Args[0])
		l.control(opBarrier, none, none, none, 0)
		return v
	case "workgroupBarrier", "storageBarrier", "textureBarrier":
		l.control(opBarrier, none, none, none, 0)
		return nil
	case "textureStore":
		slot := l.prog.SamplerAt(l.prog.Slot(x.Args[0].(*shader.Ref).Var))
		coords := l.expr(x.Args[1])
		if len(coords) == 2 {
			coords = append(coords[:2:2], l.imm(0))
		}
		args := append(coords[:3:3], l.expr(x.Args[2])...)
		args = append(args, l.active())
		i := l.control(opImageStore, none, none, none, uint32(slot))
		l.nodes[i].list = args
		return nil
	}
	if strings.HasPrefix(x.Name, "atomic") {
		m := x.Args[0].(*shader.Memory)
		addr := l.expr(m.Offset)[0]
		v := l.imm(0)
		if len(x.Args) > 1 {
			v = l.expr(x.Args[1])[0]
		}
		k := atomicOps[x.Name]
		if m.T.Basic == shader.Int && (k == atomicMin || k == atomicMax) {
			k += 2
		}
		n := node{op: opAtomic, class: varying, a: addr, b: v, c: l.active(), imm: uint32(l.prog.BlockIndex(m.Block))<<8 | k}
		if k == atomicCompareExchange {
			n.list = []val{l.expr(x.Args[2])[0]}
			old := l.node(n)
			return []val{old, l.do(opIEq, old, v)}
		}
		i := l.node(n)
		if x.T.Basic == shader.Void {
			return nil
		}
		return []val{i}
	}
	var a [][]val
	for _, e := range x.Args {
		if x.Name == "modf" && len(a) == 1 {
			break
		}
		a = append(a, l.expr(e))
	}
	kind := x.Args[0].Type().Basic
	float := kind == shader.Float
	at := func(i, c int) val { return a[i][c%len(a[i])] }
	each := func(f func(c int) val) []val {
		out := make([]val, x.T.Size())
		for c := range out {
			out[c] = f(c)
		}
		return out
	}
	one := func(o op) []val { return each(func(c int) val { return l.do(o, at(0, c)) }) }
	dot := func(p, q []val) val {
		s := l.do(opFMul, p[0], q[0])
		for i := 1; i < len(p); i++ {
			s = l.do(opFAdd, s, l.do(opFMul, p[i], q[i]))
		}
		return s
	}
	mul, add, sub := func(p, q val) val { return l.do(opFMul, p, q) }, func(p, q val) val { return l.do(opFAdd, p, q) }, func(p, q val) val { return l.do(opFSub, p, q) }
	minmax := func(p, q val, larger bool) val {
		if float {
			if larger {
				return l.do(opFMax, p, q)
			}
			return l.do(opFMin, p, q)
		}
		lt := opILt
		if kind == shader.Uint {
			lt = opULt
		}
		if larger {
			return l.do(opSelect, l.do(lt, p, q), q, p)
		}
		return l.do(opSelect, l.do(lt, q, p), q, p)
	}
	switch x.Name {
	case "radians":
		return each(func(c int) val { return mul(at(0, c), l.f(math.Pi/180)) })
	case "degrees":
		return each(func(c int) val { return mul(at(0, c), l.f(180/math.Pi)) })
	case "sin":
		return one(opFSin)
	case "cos":
		return one(opFCos)
	case "sqrt":
		return one(opFSqrt)
	case "inversesqrt":
		return one(opFRsq)
	case "exp2":
		return one(opFExp2)
	case "log2":
		return one(opFLog2)
	case "exp":
		return each(func(c int) val { return l.do(opFExp2, mul(at(0, c), l.f(math.Log2E))) })
	case "log":
		return each(func(c int) val { return mul(l.do(opFLog2, at(0, c)), l.f(math.Ln2)) })
	case "floor":
		return one(opFFloor)
	case "fract":
		return one(opFFract)
	case "ceil":
		return each(func(c int) val { return l.do(opFNeg, l.do(opFFloor, l.do(opFNeg, at(0, c)))) })
	case "round":
		return each(func(c int) val { return l.fn("roundEven", at(0, c)) })
	case "atan":
		if len(a) == 2 {
			return each(func(c int) val { return l.do(opFAtan2, at(0, c), at(1, c)) })
		}
		fallthrough
	case "tan", "asin", "acos", "sinh", "cosh", "tanh", "asinh", "acosh", "atanh", "trunc", "roundEven":
		return each(func(c int) val { return l.fn(x.Name, at(0, c)) })
	case "pow":
		return each(func(c int) val { return l.do(opFPow, at(0, c), at(1, c)) })
	case "abs":
		if float {
			return one(opFAbs)
		}
		return each(func(c int) val {
			v := at(0, c)
			return l.do(opSelect, l.do(opILt, v, l.imm(0)), l.do(opISub, l.imm(0), v), v)
		})
	case "sign":
		if float {
			return each(func(c int) val { return l.fn("sign", at(0, c)) })
		}
		return each(func(c int) val {
			v := at(0, c)
			return l.do(opISub, l.do(opILt, l.imm(0), v), l.do(opILt, v, l.imm(0)))
		})
	case "fmod":
		return each(func(c int) val {
			return sub(at(0, c), mul(at(1, c), l.fn("trunc", l.do(opFDiv, at(0, c), at(1, c)))))
		})
	case "mod":
		return each(func(c int) val {
			return sub(at(0, c), mul(at(1, c), l.do(opFFloor, l.do(opFDiv, at(0, c), at(1, c)))))
		})
	case "extractBits":
		op := opExtractU
		if kind == shader.Int {
			op = opExtractI
		}
		return each(func(c int) val { return l.do(op, at(0, c), at(1, 0), at(2, 0)) })
	case "insertBits":
		offset := at(2, 0)
		mask := l.do(opBitMask, offset, at(3, 0))
		return each(func(c int) val {
			keep := l.do(opAnd, at(0, c), l.do(opXor, mask, l.imm(0xffffffff)))
			bits := l.do(opAnd, l.do(opShl, at(1, c), offset), mask)
			return l.do(opOr, keep, bits)
		})
	case "wgslModf", "frexp":
		n := len(a[0])
		out := make([]val, 2*n)
		for c, v := range a[0] {
			if x.Name == "frexp" {
				out[c], out[n+c] = l.do(opFrexpMantissa, v), l.do(opFrexpExponent, v)
			} else {
				out[n+c] = l.fn("trunc", v)
				out[c] = sub(v, out[n+c])
			}
		}
		return out
	case "ldexp":
		return each(func(c int) val { return l.do(opLdexp, at(0, c), at(1, c)) })
	case "bitcast":
		var out []val
		if x.T.Half {
			n := packIndex("unpackHalf2x16")
			for _, v := range a[0] {
				out = append(out, l.immOp(opUnpack, v, none, n), l.immOp(opUnpack, v, none, n|16))
			}
		} else {
			for i := 0; i < len(a[0]); i += 2 {
				out = append(out, l.immOp(opPack, a[0][i], a[0][i+1], packIndex("packHalf2x16")))
			}
		}
		return out
	case "quantizeToF16":
		return one(opQuantizeHalf)
	case "modf":
		whole := each(func(c int) val { return l.fn("trunc", at(0, c)) })
		p, _ := l.place(x.Args[1])
		l.store(p, whole)
		return each(func(c int) val { return sub(at(0, c), whole[c]) })
	case "min":
		return each(func(c int) val { return minmax(at(0, c), at(1, c), false) })
	case "max":
		return each(func(c int) val { return minmax(at(0, c), at(1, c), true) })
	case "clamp":
		return each(func(c int) val { return minmax(minmax(at(0, c), at(1, c), true), at(2, c), false) })
	case "mix":
		if x.Args[2].Type().Basic == shader.Bool {
			return each(func(c int) val { return l.do(opSelect, at(2, c), at(1, c), at(0, c)) })
		}
		return each(func(c int) val { return add(at(0, c), mul(sub(at(1, c), at(0, c)), at(2, c))) })
	case "step":
		return each(func(c int) val { return l.do(opSelect, l.do(opFLt, at(1, c), at(0, c)), l.imm(0), l.f(1)) })
	case "smoothstep":
		return each(func(c int) val {
			t := l.do(opFDiv, sub(at(2, c), at(0, c)), sub(at(1, c), at(0, c)))
			t = l.do(opFMin, l.do(opFMax, t, l.imm(0)), l.f(1))
			return mul(mul(t, t), sub(l.f(3), mul(l.f(2), t)))
		})
	case "isnan":
		return each(func(c int) val { return l.do(opFNe, at(0, c), at(0, c)) })
	case "isinf":
		return each(func(c int) val { return l.do(opFEq, l.do(opFAbs, at(0, c)), l.f(float32(math.Inf(1)))) })
	case "floatBitsToInt", "floatBitsToUint", "intBitsToFloat", "uintBitsToFloat":
		return a[0]
	case "countOneBits", "countLeadingZeros", "countTrailingZeros", "reverseBits", "firstLeadingBit", "firstTrailingBit":
		id := uint32(slices.Index(bitNames, x.Name))
		if kind == shader.Int {
			id |= 16
		}
		return each(func(c int) val { return l.immOp(opBitFunc, at(0, c), none, id) })
	case "dot4I8Packed", "dot4U8Packed":
		return []val{l.immOp(opPackedDot, a[0][0], a[1][0], b2u(x.Name == "dot4I8Packed"))}
	case "pack4xI8", "pack4xU8", "pack4xI8Clamp", "pack4xU8Clamp", "pack4x8unorm", "pack4x8snorm":
		id := uint32(slices.Index(byteNames, x.Name))
		lo := l.immOp(opPackBytes, a[0][0], a[0][1], id)
		hi := l.immOp(opPackBytes, a[0][2], a[0][3], id)
		return []val{l.do(opOr, lo, l.do(opShl, hi, l.imm(16)))}
	case "unpack4xI8", "unpack4xU8", "unpack4x8unorm", "unpack4x8snorm":
		id := uint32(slices.Index(byteNames, x.Name))
		return each(func(c int) val { return l.immOp(opUnpackByte, a[0][0], none, id|uint32(c)<<4) })
	case "packSnorm2x16", "packUnorm2x16", "packHalf2x16":
		return []val{l.immOp(opPack, a[0][0], a[0][1], packIndex(x.Name))}
	case "unpackSnorm2x16", "unpackUnorm2x16", "unpackHalf2x16":
		n := packIndex(x.Name)
		return []val{l.immOp(opUnpack, a[0][0], none, n), l.immOp(opUnpack, a[0][0], none, n|16)}
	case "length":
		if len(a[0]) == 1 {
			return []val{l.do(opFAbs, a[0][0])}
		}
		return []val{l.do(opFSqrt, dot(a[0], a[0]))}
	case "distance":
		d := make([]val, len(a[0]))
		for i := range d {
			d[i] = sub(a[0][i], a[1][i])
		}
		return []val{l.do(opFSqrt, dot(d, d))}
	case "dot":
		if !float {
			sum := l.imm(0)
			for c, x := range a[0] {
				sum = l.do(opIAdd, sum, l.do(opIMul, x, at(1, c)))
			}
			return []val{sum}
		}
		return []val{dot(a[0], a[1])}
	case "cross":
		return each(func(c int) val {
			i, j := (c+1)%3, (c+2)%3
			return sub(mul(a[0][i], a[1][j]), mul(a[0][j], a[1][i]))
		})
	case "normalize":
		if len(a[0]) == 1 {
			return []val{l.fn("sign", a[0][0])}
		}
		r := l.do(opFRsq, dot(a[0], a[0]))
		return each(func(c int) val { return mul(a[0][c], r) })
	case "faceforward":
		m := l.do(opFLt, dot(a[2], a[1]), l.imm(0))
		return each(func(c int) val { return l.do(opSelect, m, a[0][c], l.do(opFNeg, a[0][c])) })
	case "reflect":
		d := mul(l.f(2), dot(a[1], a[0]))
		return each(func(c int) val { return sub(a[0][c], mul(d, a[1][c])) })
	case "refract":
		d, eta := dot(a[1], a[0]), a[2][0]
		k := sub(l.f(1), mul(mul(eta, eta), sub(l.f(1), mul(d, d))))
		s := add(mul(eta, d), l.do(opFSqrt, k))
		m := l.do(opFLt, k, l.imm(0))
		return each(func(c int) val {
			return l.do(opSelect, m, l.imm(0), sub(mul(eta, a[0][c]), mul(s, a[1][c])))
		})
	case "matrixCompMult":
		return each(func(c int) val { return mul(a[0][c], a[1][c]) })
	case "outerProduct":
		return each(func(c int) val { return mul(a[0][c%x.T.Rows], a[1][c/x.T.Rows]) })
	case "transpose":
		n := x.Args[0].Type().Rows
		return each(func(c int) val { return a[0][c%x.T.Rows*n+c/x.T.Rows] })
	case "determinant":
		n := x.Args[0].Type().Cols
		return []val{l.det(n, func(c, r int) val { return a[0][c*n+r] })}
	case "inverse":
		return l.inverse(x.T.Cols, a[0])
	case "lessThan", "lessThanEqual", "greaterThan", "greaterThanEqual":
		o := map[string]shader.Op{"lessThan": shader.Less, "lessThanEqual": shader.LessEqual, "greaterThan": shader.Greater, "greaterThanEqual": shader.GreaterEqual}[x.Name]
		return l.binary(o, a[0], a[1], x.Args[0].Type(), x.Args[1].Type())
	case "equal", "notEqual":
		eq := map[bool]op{true: opFEq, false: opIEq}[float]
		if x.Name == "notEqual" {
			eq = map[bool]op{true: opFNe, false: opINe}[float]
		}
		return each(func(c int) val { return l.do(eq, a[0][c], a[1][c]) })
	case "any", "all":
		o := map[string]op{"any": opOr, "all": opAnd}[x.Name]
		v := a[0][0]
		for _, w := range a[0][1:] {
			v = l.do(o, v, w)
		}
		return []val{v}
	case "not":
		return each(func(c int) val { return l.not(a[0][c]) })
	case "dFdx":
		return one(opDFdx)
	case "dFdy":
		return one(opDFdy)
	case "fwidth":
		return each(func(c int) val {
			return add(l.do(opFAbs, l.do(opDFdx, at(0, c))), l.do(opFAbs, l.do(opDFdy, at(0, c))))
		})
	}
	panic("webgl: unknown function " + x.Name)
}

func packIndex(name string) uint32 {
	for i, n := range packNames {
		if strings.EqualFold(n, name) {
			return uint32(i)
		}
	}
	return 0
}

// det is the determinant of the n by n matrix at gives.
func (l *lower) det(n int, at func(c, r int) val) val {
	if n == 2 {
		return l.do(opFSub, l.do(opFMul, at(0, 0), at(1, 1)), l.do(opFMul, at(1, 0), at(0, 1)))
	}
	var s val
	for i := range n {
		m := l.do(opFMul, at(i, 0), l.det(n-1, minor(at, i, 0)))
		switch {
		case i == 0:
			s = m
		case i%2 == 1:
			s = l.do(opFSub, s, m)
		default:
			s = l.do(opFAdd, s, m)
		}
	}
	return s
}

// minor is a matrix without a column and a row.
func minor(at func(c, r int) val, col, row int) func(c, r int) val {
	return func(c, r int) val {
		if c >= col {
			c++
		}
		if r >= row {
			r++
		}
		return at(c, r)
	}
}

func (l *lower) inverse(n int, m []val) []val {
	at := func(c, r int) val { return m[c*n+r] }
	d := l.do(opFDiv, l.f(1), l.det(n, at))
	out := make([]val, n*n)
	for c := range n {
		for r := range n {
			v := l.f(1)
			if n == 2 {
				v = at(1-r, 1-c)
			} else {
				v = l.det(n-1, minor(at, r, c))
			}
			if (c+r)%2 == 1 {
				v = l.do(opFNeg, v)
			}
			out[c*n+r] = l.do(opFMul, v, d)
		}
	}
	return out
}
