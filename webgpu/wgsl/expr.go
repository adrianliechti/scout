package wgsl

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

func literal(t *shader.Type, v uint32) shader.Expr { return &shader.Lit{T: t, V: []uint32{v}} }
func u32(n uint32) shader.Expr                     { return literal(uintType, n) }
func f32(n float32) shader.Expr                    { return literal(floatType, math.Float32bits(n)) }
func boolean(b bool) shader.Expr {
	if b {
		return literal(boolType, 1)
	}
	return literal(boolType, 0)
}
func cast(x shader.Expr, t *shader.Type) shader.Expr {
	if x.Type().Same(t) {
		return x
	}
	return shader.Fold(&shader.Construct{T: t, Args: []shader.Expr{x}})
}
func (p *parser) number(s string) shader.Expr {
	hex := strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X")
	suffix := s[len(s)-1]
	if strings.ContainsAny(s, ".pP") || !hex && strings.ContainsAny(s, "eEfh") {
		if suffix == 'f' || suffix == 'h' {
			s = s[:len(s)-1]
		}
		if hex && !strings.ContainsAny(s, "pP") {
			s += "p0"
		}
		n, err := strconv.ParseFloat(s, 32)
		if err != nil {
			p.fail("invalid floating point literal %q", s)
		}
		x := f32(float32(n))
		if suffix == 'h' {
			if !p.f16 {
				p.fail("half literal requires enable f16")
			}
			return p.halfLiteral(x)
		}
		if p.f16 && suffix != 'f' {
			return p.abstractFloat(x)
		}
		return x
	}
	if suffix == 'u' || suffix == 'i' {
		s = s[:len(s)-1]
	}
	if !hex && len(s) > 1 && s[0] == '0' {
		p.fail("leading zero in decimal literal")
	}
	n, err := strconv.ParseUint(s, 0, 63)
	if err != nil || suffix == 'i' && n > math.MaxInt32 || suffix == 'u' && n > math.MaxUint32 {
		p.fail("invalid integer literal %q", s)
	}
	switch suffix {
	case 'u':
		return u32(uint32(n))
	case 'i':
		return literal(intType, uint32(n))
	}
	return p.abstractInt([]int64{int64(n)})
}

func integer(t *shader.Type) bool { return t.Basic == shader.Uint || t.Basic == shader.Int }
func numeric(t *shader.Type) bool { return integer(t) || t.Basic == shader.Float }
func (p *parser) coerce(x shader.Expr, t *shader.Type) shader.Expr {
	a := x.Type()
	if t.Half && a.Rows == t.Rows && a.Cols == t.Cols && (p.abstract(x) != nil || p.isAbstractFloat(x)) {
		return p.halfLiteral(x)
	}
	if p.abstract(x) != nil && numeric(t) && t.Cols == 1 && a.Rows == t.Rows {
		return p.materialize(x, t.Basic)
	}
	if a.Same(t) {
		return x
	}
	p.fail("cannot use %s as %s", a, t)
	return nil
}

var operators = map[string]struct {
	op   shader.Op
	prec int
}{
	"||": {shader.LogicOr, 1}, "&&": {shader.LogicAnd, 2}, "|": {shader.Or, 3}, "^": {shader.Xor, 4}, "&": {shader.And, 5},
	"==": {shader.Equal, 6}, "!=": {shader.NotEqual, 6},
	"<": {shader.Less, 7}, "<=": {shader.LessEqual, 7}, ">": {shader.Greater, 7}, ">=": {shader.GreaterEqual, 7},
	"<<": {shader.Shl, 8}, ">>": {shader.Shr, 8}, "+": {shader.Add, 9}, "-": {shader.Sub, 9},
	"*": {shader.Mul, 10}, "/": {shader.Div, 10}, "%": {shader.Mod, 10},
}

func (p *parser) expr() shader.Expr { return p.binary(1) }
func (p *parser) binary(minPrec int) shader.Expr {
	defer p.nest()()
	x := p.unary()
	for n := 0; ; n++ {
		if n > 256 {
			p.fail("expression is too long")
		}
		s := p.current().text
		if s == ">" && p.current().pos+1 == p.tokens[p.pos+1].pos {
			if next := p.tokens[p.pos+1].text; next == ">" || next == "=" {
				s += next
			}
		}
		op := operators[s]
		if op.prec < minPrec {
			return x
		}
		p.take()
		if s == ">>" || s == ">=" {
			p.take()
		}
		x = p.op(op.op, x, p.binary(op.prec+1))
	}
}

func (p *parser) match(x, y shader.Expr) (shader.Expr, shader.Expr) {
	a, b := x.Type(), y.Type()
	if b.Half && (p.abstract(x) != nil || p.isAbstractFloat(x)) {
		x = p.halfLiteral(x)
	}
	if a.Half && (p.abstract(y) != nil || p.isAbstractFloat(y)) {
		y = p.halfLiteral(y)
	}
	if numeric(a) && numeric(b) {
		if p.abstract(y) == nil {
			x = p.materialize(x, b.Basic)
		}
		if p.abstract(x) == nil {
			y = p.materialize(y, a.Basic)
		}
	}
	return x, y
}
func isLiteral(x shader.Expr) bool { _, ok := x.(*shader.Lit); return ok }

func (p *parser) op(o shader.Op, x, y shader.Expr) shader.Expr {
	p.spend(1)
	if a, b := p.abstract(x), p.abstract(y); a != nil && b != nil {
		return p.integerOp(o, a, b)
	}
	shift := o == shader.Shl || o == shader.Shr
	if shift {
		x = p.materialize(x, shader.Int)
		y = p.materialize(y, shader.Uint)
	} else {
		x, y = p.match(x, y)
	}
	a, b := x.Type(), y.Type()
	bad := func() { p.fail("invalid operands of %s: %s and %s", o, a, b) }
	if !(numeric(a) || a.Basic == shader.Bool) || a.Half != b.Half || a.Basic != b.Basic && !(shift && integer(a) && integer(b)) {
		bad()
	}
	t := a
	switch {
	case o == shader.LogicAnd || o == shader.LogicOr:
		if a != boolType || b != boolType {
			bad()
		}
	case o >= shader.Less && o <= shader.NotEqual:
		if a != b || a.Matrix() || a.Basic == shader.Bool && o < shader.Equal {
			bad()
		}
		if a.Vector() {
			name := map[shader.Op]string{shader.Less: "lessThan", shader.Greater: "greaterThan", shader.LessEqual: "lessThanEqual", shader.GreaterEqual: "greaterThanEqual", shader.Equal: "equal", shader.NotEqual: "notEqual"}[o]
			return shader.Fold(&shader.Builtin{Name: name, Args: []shader.Expr{x, y}, T: shader.VectorType(shader.Bool, a.Rows)})
		}
		t = boolType
	case a.Matrix() || b.Matrix():
		switch {
		case (o == shader.Add || o == shader.Sub) && a == b:
		case o == shader.Mul && a.Scalar():
			t = b
		case (o == shader.Mul || o == shader.Div) && b.Scalar():
		case o == shader.Mul && a.Matrix() && a.Cols == b.Rows:
			o = shader.MatMul
			t = a.Shape(1, a.Rows)
			if b.Matrix() {
				t = a.Shape(b.Cols, a.Rows)
			}
		case o == shader.Mul && b.Matrix() && a.Vector() && a.Rows == b.Rows:
			o = shader.MatMul
			t = b.Shape(1, b.Cols)
		default:
			bad()
		}
	default:
		if a.Rows != b.Rows && !a.Scalar() && !b.Scalar() {
			bad()
		}
		// The shift amount is unsigned even for a signed left operand.
		if a.Scalar() && !shift {
			t = b
		}
		if shift && (!integer(a) || a.Rows != b.Rows) || o >= shader.And && o <= shader.Xor && a.Basic == shader.Float {
			bad()
		}
		if a.Basic == shader.Bool && o != shader.And && o != shader.Or {
			bad()
		}
		if o == shader.Mod && a.Basic == shader.Float {
			// Evaluate both operands once, even in a chain of remainders.
			return shader.Fold(&shader.Builtin{Name: "fmod", Args: []shader.Expr{x, y}, T: t})
		}
	}
	return shader.Fold(&shader.Binary{Op: o, X: x, Y: y, T: t})
}

func (p *parser) unary() shader.Expr {
	defer p.nest()()
	if p.accept("&") {
		return p.address()
	}
	o := map[string]shader.Op{"!": shader.Not, "~": shader.BitNot, "-": shader.Neg}[p.current().text]
	if o != shader.NoOp {
		p.take()
		x := p.unary()
		t := x.Type()
		if o == shader.Not && t.Basic != shader.Bool || o == shader.BitNot && !integer(t) || o == shader.Neg && !numeric(t) {
			p.fail("invalid operand for %s", o)
		}
		if ints := p.abstract(x); ints != nil {
			v := make([]int64, len(ints))
			for i, n := range ints {
				if o == shader.Neg {
					if n == math.MinInt64 {
						p.fail("integer negation overflow")
					}
					v[i] = -n
				} else {
					v[i] = ^n
				}
			}
			return p.abstractInt(v)
		}
		r := shader.Fold(&shader.Unary{Op: o, X: x})
		if p.isAbstractFloat(x) {
			return p.abstractFloat(r)
		}
		return r
	}
	return p.postfix(false)
}

func (p *parser) postfix(address bool) shader.Expr {
	x := p.primary()
	for n := 0; ; n++ {
		if n > 64 {
			p.fail("access chain too long")
		}
		if ref, ok := x.(*pointer); ok && (p.at("[") || p.at(".")) {
			x = ref.target
		}
		switch {
		case p.accept("["):
			i := p.expr()
			p.expect("]")
			x = p.index(x, i)
		case p.accept("."):
			x = p.member(x, p.id())
		default:
			if b, ok := x.(*shader.Memory); ok && !address {
				// A parenthesized reference, as in (*p)[i], has not
				// loaded the aggregate yet.
				if p.at(")") && (p.tokens[p.pos+1].text == "[" || p.tokens[p.pos+1].text == ".") {
					return b
				}
				p.localSize(b.T)
				return &shader.Memory{Block: b.Block, Offset: b.Offset, T: b.T, Offsets: p.offsets(b.T)}
			}
			return x
		}
	}
}

func (p *parser) primary() shader.Expr {
	if p.accept("*") {
		ref, ok := p.unary().(*pointer)
		if !ok {
			p.fail("expected pointer")
		}
		return ref.target
	}
	if p.accept("(") {
		x := p.expr()
		p.expect(")")
		return x
	}
	if p.accept("true") {
		return boolean(true)
	}
	if p.accept("false") {
		return boolean(false)
	}
	if s := p.current().text; s != "" && (digit(s[0]) || s[0] == '.') {
		return p.number(p.take())
	}
	name := p.id()
	value := p.lookup(name)
	switch v := value.(type) {
	case shader.Expr:
		return v
	case *shader.Var:
		return &shader.Ref{Var: v}
	case *global:
		if p.fn == nil {
			p.fail("global variable in a constant expression")
		}
		p.fn.globals = append(p.fn.globals, v)
		if v.v.Block != nil {
			return &shader.Memory{Block: v.v.Block, Offset: u32(0), T: v.v.Type}
		}
		if v.r != nil {
			return &handle{v}
		}
		return &shader.Ref{Var: v.v}
	case *shader.Type:
		return p.construct(name, v, p.args())
	case *function:
		if p.fn == nil || v.stage != 0 {
			p.fail("cannot call %q here", name)
		}
		return p.call(v, p.args())
	}
	if scalars[name] != nil || name == "array" || isVecOrMat(name) {
		t := p.typeName(name, true)
		return p.construct(name, t, p.args())
	}
	if name == "bufferView" || name == "bufferArrayView" || name == "bufferLength" {
		return p.bufferView(name)
	}
	if name == "bitcast" {
		p.expect("<")
		t := p.typ()
		p.expect(">")
		args := p.args()
		if len(args) != 1 || !numeric(t) || !numeric(args[0].Type()) || t.Matrix() || args[0].Type().Matrix() || t.Size()*t.ScalarBytes() != args[0].Type().Size()*args[0].Type().ScalarBytes() {
			p.fail("invalid bitcast")
		}
		a := args[0]
		if a.Type().Half != t.Half {
			return &shader.Builtin{Name: "bitcast", Args: args, T: t}
		}
		if a.Type().Basic != shader.Float && t.Basic != shader.Float || a.Type() == t {
			return cast(a, t)
		}
		if v, ok := a.(*shader.Lit); ok {
			return &shader.Lit{T: t, V: v.V}
		}
		k := "floatBitsToUint"
		if t.Basic == shader.Int {
			k = "floatBitsToInt"
		}
		if t.Basic == shader.Float {
			k = "uintBitsToFloat"
			if a.Type().Basic == shader.Int {
				k = "intBitsToFloat"
			}
		}
		return &shader.Builtin{Name: k, Args: args, T: t}
	}
	if !p.at("(") {
		p.pos--
		p.fail("unknown identifier %q", name)
	}
	args := p.args()
	if strings.HasPrefix(name, "atomic") || name == "arrayLength" || name == "workgroupUniformLoad" {
		if len(args) == 0 {
			p.fail("expected pointer")
		}
		ref, ok := args[0].(*pointer)
		if !ok {
			p.fail("expected pointer")
		}
		args[0] = ref.target
	}
	return p.builtin(name, args)
}

func (p *parser) args() []shader.Expr {
	p.expect("(")
	var args []shader.Expr
	for !p.at(")") {
		args = append(args, p.expr())
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return args
}
