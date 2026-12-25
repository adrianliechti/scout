package wgsl

import (
	"math"

	"github.com/adrianliechti/scout/gpu/shader"
)

// An unsuffixed floating literal can also materialize as f16. An
// explicitly typed f32 requires a conversion even when it is constant.
func (p *parser) isAbstractFloat(x shader.Expr) bool {
	l, _ := x.(*shader.Lit)
	return p.floats[l]
}
func (p *parser) abstractFloat(x shader.Expr) shader.Expr {
	if p.floats == nil {
		p.floats = make(map[*shader.Lit]bool)
	}
	p.floats[x.(*shader.Lit)] = true
	return x
}
func (p *parser) halfLiteral(x shader.Expr) shader.Expr {
	x = p.materialize(x, shader.Float)
	t := x.Type()
	v := cast(x, shader.HalfType(t.Cols, t.Rows)).(*shader.Lit)
	for _, bits := range v.V {
		if math.IsInf(float64(math.Float32frombits(bits)), 0) {
			p.fail("value cannot be represented as f16")
		}
	}
	return v
}

// An unsuffixed integer has 64 bits until the context fixes its type.
// Keep those values beside the temporary literals. For example, f32(0xffffffff)
// converts 4294967295, and a const vector of seeds can later become vec4u.
func (p *parser) abstract(x shader.Expr) []int64 {
	l, _ := x.(*shader.Lit)
	return p.integers[l]
}

func (p *parser) abstractInt(v []int64) shader.Expr {
	l := &shader.Lit{T: shader.VectorType(shader.Int, len(v)), V: make([]uint32, len(v))}
	for i, n := range v {
		l.V[i] = uint32(n)
	}
	if p.integers == nil {
		p.integers = make(map[*shader.Lit][]int64)
	}
	p.integers[l] = v
	return l
}

func (p *parser) materialize(x shader.Expr, basic shader.Basic) shader.Expr {
	v := p.abstract(x)
	if v == nil {
		return x
	}
	l := &shader.Lit{T: shader.VectorType(basic, len(v)), V: make([]uint32, len(v))}
	for i, n := range v {
		switch basic {
		case shader.Int:
			if n < math.MinInt32 || n > math.MaxInt32 {
				p.fail("%d cannot be represented as i32", n)
			}
			l.V[i] = uint32(n)
		case shader.Uint:
			if n < 0 || n > math.MaxUint32 {
				p.fail("%d cannot be represented as u32", n)
			}
			l.V[i] = uint32(n)
		case shader.Float:
			l.V[i] = math.Float32bits(float32(n))
		default:
			p.fail("expected a numeric type")
		}
	}
	return l
}

func (p *parser) integerOp(o shader.Op, x, y []int64) shader.Expr {
	if len(x) != len(y) && len(x) != 1 && len(y) != 1 {
		p.fail("mismatched vector dimensions")
	}
	out := make([]int64, max(len(x), len(y)))
	for i := range out {
		a, b := x[i%len(x)], y[i%len(y)]
		var n int64
		switch o {
		case shader.Add:
			n = a + b
			if (n < a) != (b < 0) {
				p.fail("integer addition overflow")
			}
		case shader.Sub:
			n = a - b
			if (n > a) != (b < 0) {
				p.fail("integer subtraction overflow")
			}
		case shader.Mul:
			n = a * b
			if a != 0 && (n/a != b || a == -1 && b == math.MinInt64) {
				p.fail("integer multiplication overflow")
			}
		case shader.Div, shader.Mod:
			if b == 0 {
				p.fail("division by zero")
			}
			if a == math.MinInt64 && b == -1 {
				p.fail("integer division overflow")
			}
			if o == shader.Div {
				n = a / b
			} else {
				n = a % b
			}
		case shader.Shl, shader.Shr:
			if b < 0 || b >= 64 {
				p.fail("invalid shift")
			}
			if o == shader.Shl {
				n = a << b
				if n>>b != a {
					p.fail("integer shift overflow")
				}
			} else {
				n = a >> b
			}
		case shader.And:
			n = a & b
		case shader.Or:
			n = a | b
		case shader.Xor:
			n = a ^ b
		case shader.Less, shader.Greater, shader.LessEqual, shader.GreaterEqual, shader.Equal, shader.NotEqual:
			if len(x) != len(y) {
				p.fail("invalid comparison")
			}
			if o == shader.Less && a < b || o == shader.Greater && a > b || o == shader.LessEqual && a <= b || o == shader.GreaterEqual && a >= b || o == shader.Equal && a == b || o == shader.NotEqual && a != b {
				n = 1
			}
		default:
			p.fail("invalid integer operator %s", o)
		}
		out[i] = n
	}
	if o >= shader.Less && o <= shader.NotEqual {
		v := &shader.Lit{T: shader.VectorType(shader.Bool, len(out)), V: make([]uint32, len(out))}
		for i, n := range out {
			v.V[i] = uint32(n)
		}
		return v
	}
	return p.abstractInt(out)
}
