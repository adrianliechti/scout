package soft

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/webgl/glsl"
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
	inPointX
	inPointY
	inVertexID
	inInstanceID
)

// output is what a shader leaves.
type output struct {
	colors    [8][4]val // of a fragment shader, by location; none: not written
	depth     val
	killed    val   // the lanes that discarded
	position  []val // of a vertex shader
	pointSize val
	varyings  []val
}

// lower turns a shader's tree into operations: every call is inlined, and
// a variable is the values it has at a point of the program.
type lower struct {
	*builder
	prog *glsl.Program
	vars map[*glsl.Var][]val
	// changes are what a branch did to vars, to undo and merge
	changes []change
	live    *glsl.Var // the lanes that haven't left the loop, function or switch
	killed  *glsl.Var
	fns     []*frame
	breaks  []*glsl.Var // the lanes that left each loop or switch around
	depth   int         // of branches and loops
	end     uint32      // the label at the end of main
	effects map[*glsl.Func]map[*glsl.Var]bool
	fail    string
}

type frame struct {
	returned, result *glsl.Var
}

type change struct {
	v   *glsl.Var
	old []val
}

func lowerShader(p *glsl.Program, s *glsl.Shader) (*builder, output, string) {
	l := &lower{builder: newBuilder(), prog: p, vars: map[*glsl.Var][]val{}, live: &glsl.Var{}, killed: &glsl.Var{},
		effects: map[*glsl.Func]map[*glsl.Var]bool{}}
	l.end = l.label()
	l.vars[l.live], l.vars[l.killed] = []val{l.imm(1)}, []val{l.imm(0)}
	for _, v := range s.Globals {
		if v.Storage == glsl.Uniform || !v.Used && v.Storage != glsl.Output {
			continue
		}
		switch {
		case v.Storage == glsl.Input:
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
	special("gl_PointCoord", inPointX, inPointY)
	special("gl_VertexID", inVertexID)
	special("gl_InstanceID", inInstanceID)
	outs := map[string]*glsl.Var{}
	for _, n := range []string{"gl_Position", "gl_PointSize", "gl_FragColor", "gl_FragData", "gl_FragDepth", "gl_FragDepthEXT"} {
		if v := s.Special(n); v != nil {
			l.vars[v] = l.zeros(v.Type.Size())
			outs[n] = v
		}
	}
	l.call(s.Main, nil)
	l.control(opLabel, none, none, none, l.end)

	o := output{depth: none, pointSize: none, killed: none}
	for i := range o.colors {
		o.colors[i] = [4]val{none, none, none, none}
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
			if at := p.Slot(v); v.Storage == glsl.Output && at >= 0 {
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
	for _, n := range []string{"gl_FragDepth", "gl_FragDepthEXT"} {
		if v := outs[n]; v != nil && v.Written {
			o.depth = l.vars[v][0]
		}
	}
	for _, v := range s.Globals {
		if v.Storage != glsl.Output {
			continue
		}
		e, n := v.Type, 1
		if e.Basic == glsl.Array {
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
func (l *lower) inputs(v *glsl.Var, fragment bool) []val {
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
	z := l.imm(0)
	out := make([]val, n)
	for i := range out {
		out[i] = z
	}
	return out
}

func (l *lower) set(v *glsl.Var, vals []val) {
	l.changes = append(l.changes, change{v, l.vars[v]})
	l.vars[v] = vals
}

func (l *lower) get1(v *glsl.Var) val    { return l.vars[v][0] }
func (l *lower) set1(v *glsl.Var, x val) { l.set(v, []val{x}) }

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
	t *glsl.Type
	v *glsl.Var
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
func (l *lower) place(e glsl.Expr) (p place, ok bool) {
	switch x := e.(type) {
	case *glsl.Ref:
		v := x.Var
		p = place{t: v.Type, v: v, index: none, plus: none, block: -1, step: 4}
		switch {
		case v.Block != nil:
			p.uniform, p.block, p.at, p.row = true, l.prog.BlockIndex(v.Block), v.Offset, v.RowMajor
		case v.Storage == glsl.Uniform || v.Name == "gl_DepthRange" && v.Storage == glsl.Special:
			p.uniform, p.at = true, l.prog.Slot(v)
		default:
			all := make([]int, v.Type.Size())
			for i := range all {
				all[i] = i
			}
			p.sel = [][]int{all}
		}
		return p, true
	case *glsl.Index:
		if p, ok = l.place(x.X); !ok {
			return p, false
		}
		return l.element(p, x), true
	case *glsl.Member:
		if p, ok = l.place(x.X); !ok {
			return p, false
		}
		s := p.t.Struct
		t := s.Fields[x.Field].Type
		if p.uniform && p.block >= 0 {
			if p.v.Block != nil && p.t == p.v.Block.Type { // the block itself
				p.at, p.row = p.at+s.Fields[x.Field].Offset, s.Fields[x.Field].RowMajor
			} else {
				p.at += glsl.FieldOffset140(s, x.Field, p.row)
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
	case *glsl.Swizzle:
		if p, ok = l.place(x.X); !ok || p.uniform {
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
func (l *lower) element(p place, x *glsl.Index) place {
	i := l.expr(x.I)[0]
	c, fixed := l.isConst(i)
	n := x.T.Size()
	total := p.t.Size() / max(n, 1)
	if p.t.Basic == glsl.Array {
		total = p.t.Len
	}
	if fixed {
		c = min(c, uint32(total-1))
	}
	if p.uniform {
		step := n
		if p.block >= 0 {
			switch {
			case p.t.Basic == glsl.Array && p.t == p.v.Type && p.v.Block.Var == p.v: // an array of blocks
				p.block, p.t = p.block+int(c), x.T
				return p
			case p.t.Basic == glsl.Array:
				step = glsl.Stride140(p.t, p.row)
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
	if p.uniform {
		if p.block >= 0 {
			return l.loadBlock(p.t, p.block, p.at, p.plus, p.row, p.step, nil)
		}
		out := make([]val, p.t.Size())
		for i := range out {
			if p.t.Has(glsl.Sampler) {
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
		if p.plus != none && p.t.Basic == glsl.Sampler { // an array of samplers: which slot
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

func (l *lower) loadBlock(t *glsl.Type, block, at int, plus val, row bool, step int, out []val) []val {
	word := func(at int) {
		out = append(out, l.node(node{op: opBlock, class: max(uniform, l.classOf(plus)), a: plus, b: val(block), c: none, imm: uint32(at)}))
	}
	switch {
	case t.Basic == glsl.Array:
		n := glsl.Stride140(t, row)
		for i := range t.Len {
			out = l.loadBlock(t.Elem, block, at+i*n, plus, row, 4, out)
		}
	case t.Basic == glsl.StructOf:
		for i, f := range t.Struct.Fields {
			off, r := glsl.FieldOffset140(t.Struct, i, row), row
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
			if t.Basic == glsl.Bool {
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

func (l *lower) conv(v val, from, to glsl.Basic) val {
	switch {
	case from == to:
		return v
	case to == glsl.Bool:
		if from == glsl.Float {
			return l.do(opFNe, v, l.imm(0))
		}
		return l.do(opINe, v, l.imm(0))
	case to == glsl.Float:
		if from == glsl.Uint {
			return l.do(opU2F, v)
		}
		return l.do(opI2F, v)
	case from == glsl.Float && to == glsl.Int:
		return l.do(opF2I, v)
	case from == glsl.Float:
		return l.do(opF2U, v)
	}
	return v
}

// expr computes an expression's scalars.
func (l *lower) expr(e glsl.Expr) []val {
	switch x := e.(type) {
	case *glsl.Lit:
		out := make([]val, len(x.V))
		for i, v := range x.V {
			out[i] = l.imm(v)
		}
		return out
	case *glsl.Ref:
		p, _ := l.place(x)
		return l.load(p)
	case *glsl.Index:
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
	case *glsl.Member:
		if p, ok := l.place(x); ok {
			return l.load(p)
		}
		all, at := l.expr(x.X), 0
		for _, f := range x.X.Type().Struct.Fields[:x.Field] {
			at += f.Type.Size()
		}
		return all[at : at+x.Type().Size()]
	case *glsl.Swizzle:
		all := l.expr(x.X)
		out := make([]val, len(x.Comps))
		for i, c := range x.Comps {
			out[i] = all[c]
		}
		return out
	case *glsl.Unary:
		vals := l.expr(x.X)
		out := make([]val, len(vals))
		for i, v := range vals {
			switch {
			case x.Op == glsl.Not:
				out[i] = l.not(v)
			case x.Op == glsl.BitNot:
				out[i] = l.do(opXor, v, l.imm(math.MaxUint32))
			case x.Type().Basic == glsl.Float:
				out[i] = l.do(opFNeg, v)
			default:
				out[i] = l.do(opISub, l.imm(0), v)
			}
		}
		return out
	case *glsl.Binary:
		if x.Op == glsl.LogicAnd || x.Op == glsl.LogicOr {
			a := l.expr(x.X)[0]
			if and := x.Op == glsl.LogicAnd; and && l.isFalse(a) || !and && l.isTrue(a) {
				return []val{a}
			}
			if l.simple(x.Y) {
				return []val{l.do(map[glsl.Op]op{glsl.LogicAnd: opAnd, glsl.LogicOr: opOr}[x.Op], a, l.expr(x.Y)[0])}
			}
			second := func() []val { return l.expr(x.Y) }
			if x.Op == glsl.LogicAnd {
				return l.branch(a, second, func() []val { return []val{l.imm(0)} })
			}
			return l.branch(a, func() []val { return []val{l.imm(1)} }, second)
		}
		return l.binary(x.Op, l.expr(x.X), l.expr(x.Y), x.X.Type(), x.Y.Type())
	case *glsl.Assign:
		p, _ := l.place(x.X)
		vals := l.expr(x.Y)
		if x.Op != glsl.NoOp {
			vals = l.binary(x.Op, l.load(p), vals, x.X.Type(), x.Y.Type())
		}
		l.store(p, vals)
		return vals
	case *glsl.IncDec:
		p, _ := l.place(x.X)
		old := l.load(p)
		now := make([]val, len(old))
		for i, v := range old {
			o, one := opIAdd, l.imm(1)
			if x.Dec {
				one = l.imm(math.MaxUint32)
			}
			if x.X.Type().Basic == glsl.Float {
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
	case *glsl.Cond:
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
	case *glsl.Comma:
		l.expr(x.X)
		return l.expr(x.Y)
	case *glsl.Construct:
		return l.construct(x)
	case *glsl.Call:
		return l.call(x.Fn, x.Args)
	case *glsl.Builtin:
		return l.builtin(x)
	case *glsl.Texture:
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
func (l *lower) simple(e glsl.Expr) bool {
	n := 0
	ok := true
	walkExpr(e, func(e glsl.Expr) {
		n++
		switch e.(type) {
		case *glsl.Assign, *glsl.IncDec, *glsl.Call, *glsl.Texture:
			ok = false
		}
	})
	return ok && n < 24
}

func (l *lower) binary(o glsl.Op, a, b []val, ta, tb *glsl.Type) []val {
	k := ta.Basic
	if o == glsl.Equal || o == glsl.NotEqual {
		same := l.imm(1)
		for i, k := range ta.Kinds(nil) {
			eq := opIEq
			if k == glsl.Float {
				eq = opFEq
			}
			same = l.do(opAnd, same, l.do(eq, a[i], b[i]))
		}
		if o == glsl.NotEqual {
			same = l.not(same)
		}
		return []val{same}
	}
	if o == glsl.MatMul {
		return l.matMul(a, b, ta, tb)
	}
	var f op
	swap, not := false, false
	pick := func(fl, i, u op) {
		f = map[glsl.Basic]op{glsl.Float: fl, glsl.Int: i, glsl.Uint: u, glsl.Bool: i}[k]
	}
	switch o {
	case glsl.Add:
		pick(opFAdd, opIAdd, opIAdd)
	case glsl.Sub:
		pick(opFSub, opISub, opISub)
	case glsl.Mul:
		pick(opFMul, opIMul, opIMul)
	case glsl.Div:
		pick(opFDiv, opIDiv, opUDiv)
	case glsl.Mod:
		pick(opNop, opIMod, opUMod)
	case glsl.And, glsl.LogicAnd:
		f = opAnd
	case glsl.Or, glsl.LogicOr:
		f = opOr
	case glsl.Xor, glsl.LogicXor:
		f = opXor
	case glsl.Shl:
		f = opShl
	case glsl.Shr:
		pick(opNop, opShr, opUShr)
	case glsl.Less:
		pick(opFLt, opILt, opULt)
	case glsl.Greater:
		pick(opFLt, opILt, opULt)
		swap = true
	case glsl.LessEqual:
		pick(opFLe, opILe, opULe)
	case glsl.GreaterEqual:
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

func (l *lower) matMul(a, b []val, ta, tb *glsl.Type) []val {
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

func (l *lower) construct(x *glsl.Construct) []val {
	t := x.T
	var out []val
	if t.Basic == glsl.Array || t.Basic == glsl.StructOf {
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
						out = append(out, l.conv(a[0], at.Basic, glsl.Float))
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

func (l *lower) call(f *glsl.Func, args []glsl.Expr) []val {
	if len(l.fns) > 200 || len(l.nodes) > 1<<20 {
		l.fail = "shader is too complex"
		return l.zeros(f.Result.Size())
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
	fr := &frame{returned: &glsl.Var{}, result: &glsl.Var{Type: f.Result}}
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

func (l *lower) texture(x *glsl.Texture) []val {
	t := &texOp{how: x.How, of: x.Sampler.Type().Of, dim: x.Sampler.Type().Dim, ref: none, lod: none}
	t.coord = [4]val{none, none, none, none}
	t.dx, t.dy = [3]val{none, none, none}, [3]val{none, none, none}
	t.slot = l.expr(x.Sampler)[0]
	if t.dim == glsl.DimExternal {
		t.dim = glsl.Dim2D
	}
	if x.How != glsl.SampleSize {
		c := l.expr(x.Coord)
		t.n = map[glsl.Dim]int{glsl.Dim2D: 2, glsl.DimCube: 3, glsl.Dim3D: 3, glsl.Dim2DArray: 3}[t.dim]
		if x.Sampler.Type().Shadow {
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

func (l *lower) stmts(list []glsl.Stmt) {
	for _, s := range list {
		if l.isFalse(l.get1(l.live)) || l.fail != "" {
			return
		}
		l.stmt(s)
	}
}

func (l *lower) stmt(s glsl.Stmt) {
	switch x := s.(type) {
	case *glsl.BlockStmt:
		l.stmts(x.List)
	case *glsl.DeclStmt:
		if x.Init != nil {
			l.set(x.Var, l.expr(x.Init))
		} else {
			l.set(x.Var, l.zeros(x.Var.Type.Size()))
		}
	case *glsl.ExprStmt:
		l.expr(x.X)
	case *glsl.IfStmt:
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
	case *glsl.LoopStmt:
		l.loop(x)
	case *glsl.SwitchStmt:
		l.switchStmt(x)
	case *glsl.ReturnStmt:
		f := l.fns[len(l.fns)-1]
		live := l.get1(l.live)
		if x.X != nil {
			l.set(f.result, l.choose(live, l.expr(x.X), l.vars[f.result]))
		}
		l.set1(f.returned, l.do(opOr, l.get1(f.returned), live))
		l.set1(l.live, l.imm(0))
	case *glsl.BreakStmt:
		b := l.breaks[len(l.breaks)-1]
		l.set1(b, l.do(opOr, l.get1(b), l.get1(l.live)))
		l.set1(l.live, l.imm(0))
	case *glsl.ContinueStmt:
		l.set1(l.live, l.imm(0)) // until the iteration's end
	case *glsl.DiscardStmt:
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
	run := func(f func() []val) (map[*glsl.Var][]val, []val) {
		l.changes = nil
		l.push()
		l.depth++
		out := f()
		l.depth--
		l.pop()
		now := map[*glsl.Var][]val{}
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
	a, x := run(then)
	seq := l.changes
	l.control(opLabel, none, none, none, other)
	mid := len(l.code)
	l.control(opJumpAll, c, none, none, end)
	b, y := run(els)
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
	done := map[*glsl.Var]bool{}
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

func (l *lower) switchStmt(s *glsl.SwitchStmt) {
	x := l.expr(s.X)[0]
	left := &glsl.Var{}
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
			if d, ok := st.(*glsl.DeclStmt); ok {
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

func (l *lower) loop(s *glsl.LoopStmt) {
	if s.Init != nil {
		l.stmt(s.Init)
	}
	if l.unroll(s) {
		return
	}
	info := l.loopInfo(s)
	left := &glsl.Var{}
	fr := l.fns[len(l.fns)-1]
	entry := l.get1(l.live)

	// what changes lives in registers that the end of each run writes
	var carried []*glsl.Var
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
	regs := map[*glsl.Var][]val{}
	for _, v := range carried {
		phis := make([]val, len(l.vars[v]))
		for i, x := range l.vars[v] {
			phis[i] = l.phi()
			if l.isBool(x) && (v == l.killed || v == fr.returned || v.Type != nil && v.Type.Basic == glsl.Bool) {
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
	assigns          map[*glsl.Var]bool
	order            []*glsl.Var // of assigns
	declares         map[*glsl.Var]bool
	discards         bool
	returns          bool
	breaks           bool // out of the loop itself
	size             int
	samplers         bool // indexes an array of samplers
	texturesOrDerivs bool
}

func (l *lower) loopInfo(s *glsl.LoopStmt) *loopFacts {
	f := &loopFacts{assigns: map[*glsl.Var]bool{}, declares: map[*glsl.Var]bool{}}
	assign := func(v *glsl.Var) {
		if !f.assigns[v] {
			f.assigns[v] = true
			f.order = append(f.order, v)
		}
	}
	expr := func(e glsl.Expr) {
		walkExpr(e, func(e glsl.Expr) {
			f.size++
			switch x := e.(type) {
			case *glsl.Assign:
				assign(root(x.X))
			case *glsl.IncDec:
				assign(root(x.X))
			case *glsl.Call:
				for i, a := range x.Args {
					if x.Fn.Params[i].Out {
						assign(root(a))
					}
				}
				g := l.funcInfo(x.Fn)
				for _, v := range g.order {
					if v.Storage != glsl.Local {
						assign(v)
					}
				}
				f.size += g.size
				f.discards = f.discards || g.discards
				f.samplers = f.samplers || g.samplers
			case *glsl.Builtin:
				if x.Name == "modf" {
					assign(root(x.Args[1]))
				}
			case *glsl.Index:
				if _, ok := x.I.(*glsl.Lit); !ok && x.T.Basic == glsl.Sampler {
					f.samplers = true
				}
			}
		})
	}
	var stmts func(list []glsl.Stmt, inner bool)
	stmts = func(list []glsl.Stmt, inner bool) {
		for _, s := range list {
			switch x := s.(type) {
			case *glsl.BlockStmt:
				stmts(x.List, inner)
			case *glsl.DeclStmt:
				f.declares[x.Var] = true
				if x.Init != nil {
					expr(x.Init)
				}
			case *glsl.ExprStmt:
				expr(x.X)
			case *glsl.IfStmt:
				expr(x.Cond)
				stmts(x.Then.List, inner)
				if x.Else != nil {
					stmts(x.Else.List, inner)
				}
			case *glsl.LoopStmt:
				n := f.size
				if x.Init != nil {
					stmts([]glsl.Stmt{x.Init}, true)
				}
				if x.CondVar != nil {
					f.declares[x.CondVar] = true
				}
				for _, e := range []glsl.Expr{x.Cond, x.Post} {
					if e != nil {
						expr(e)
					}
				}
				stmts(x.Body.List, true)
				f.size += 3 * (f.size - n) // it runs some times
			case *glsl.SwitchStmt:
				expr(x.X)
				for _, c := range x.Cases {
					stmts(c.Body, true)
				}
			case *glsl.ReturnStmt:
				f.returns = true
				if x.X != nil {
					expr(x.X)
				}
			case *glsl.BreakStmt:
				f.breaks = f.breaks || !inner
			case *glsl.DiscardStmt:
				f.discards = true
			}
		}
	}
	if s.CondVar != nil {
		f.declares[s.CondVar] = true
	}
	for _, e := range []glsl.Expr{s.Cond, s.Post} {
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

func (l *lower) funcInfo(fn *glsl.Func) *loopFacts {
	return l.loopInfo(&glsl.LoopStmt{Body: fn.Body})
}

// root is the variable an assignment changes.
func root(e glsl.Expr) *glsl.Var {
	for {
		switch x := e.(type) {
		case *glsl.Ref:
			return x.Var
		case *glsl.Index:
			e = x.X
		case *glsl.Member:
			e = x.X
		case *glsl.Swizzle:
			e = x.X
		default:
			return nil
		}
	}
}

// unroll writes out a loop that counts from one constant to another, when
// it is short.
func (l *lower) unroll(s *glsl.LoopStmt) bool {
	b, ok := s.Init.(*glsl.BlockStmt)
	if !ok || len(b.List) != 1 || s.Cond == nil || s.Post == nil || s.Do {
		return false
	}
	d, ok := b.List[0].(*glsl.DeclStmt)
	if !ok || !d.Var.Type.Scalar() {
		return false
	}
	i := d.Var
	if _, ok := l.isConst(l.vars[i][0]); !ok {
		return false
	}
	only := func(e glsl.Expr) bool {
		ok := true
		walkExpr(e, func(e glsl.Expr) {
			switch x := e.(type) {
			case *glsl.Ref:
				ok = ok && x.Var == i
			case *glsl.Call, *glsl.Texture:
				ok = false
			}
		})
		return ok
	}
	if !only(s.Cond) || !only(s.Post) || l.funcInfo(&glsl.Func{Body: s.Body}).assigns[i] {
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
	left := &glsl.Var{}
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
func walkExpr(e glsl.Expr, f func(glsl.Expr)) {
	if e == nil {
		return
	}
	f(e)
	switch x := e.(type) {
	case *glsl.Unary:
		walkExpr(x.X, f)
	case *glsl.Binary:
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *glsl.Assign:
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *glsl.IncDec:
		walkExpr(x.X, f)
	case *glsl.Cond:
		walkExpr(x.C, f)
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *glsl.Comma:
		walkExpr(x.X, f)
		walkExpr(x.Y, f)
	case *glsl.Index:
		walkExpr(x.X, f)
		walkExpr(x.I, f)
	case *glsl.Swizzle:
		walkExpr(x.X, f)
	case *glsl.Member:
		walkExpr(x.X, f)
	case *glsl.Call:
		for _, a := range x.Args {
			walkExpr(a, f)
		}
	case *glsl.Builtin:
		for _, a := range x.Args {
			walkExpr(a, f)
		}
	case *glsl.Construct:
		for _, a := range x.Args {
			walkExpr(a, f)
		}
	case *glsl.Texture:
		walkExpr(x.Sampler, f)
		for _, a := range []glsl.Expr{x.Coord, x.Lod, x.Dx, x.Dy} {
			if a != nil {
				walkExpr(a, f)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// The language's functions

func (l *lower) builtin(x *glsl.Builtin) []val {
	var a [][]val
	for _, e := range x.Args {
		if x.Name == "modf" && len(a) == 1 {
			break
		}
		a = append(a, l.expr(e))
	}
	kind := x.Args[0].Type().Basic
	float := kind == glsl.Float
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
		if kind == glsl.Uint {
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
	case "mod":
		return each(func(c int) val {
			return sub(at(0, c), mul(at(1, c), l.do(opFFloor, l.do(opFDiv, at(0, c), at(1, c)))))
		})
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
		if x.Args[2].Type().Basic == glsl.Bool {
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
		o := map[string]glsl.Op{"lessThan": glsl.Less, "lessThanEqual": glsl.LessEqual, "greaterThan": glsl.Greater, "greaterThanEqual": glsl.GreaterEqual}[x.Name]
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
