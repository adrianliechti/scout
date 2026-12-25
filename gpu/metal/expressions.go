package metal

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

func literal(b shader.Basic, v uint32) string {
	switch b {
	case shader.Bool:
		return strconv.FormatBool(v != 0)
	case shader.Int:
		if v == 1<<31 {
			return "(-2147483647-1)"
		}
		return strconv.FormatInt(int64(int32(v)), 10)
	case shader.Uint:
		return strconv.FormatUint(uint64(v), 10) + "u"
	default:
		x := float64(math.Float32frombits(v))
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return fmt.Sprintf("as_type<float>(0x%xu)", v)
		}
		s := strconv.FormatFloat(x, 'g', -1, 32)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s + "f"
	}
}

func (e *emitter) constant(t *shader.Type, bits []uint32) string {
	var parts []string
	switch t.Basic {
	case shader.Array:
		for i := range t.Len {
			parts = append(parts, e.constant(t.Elem, bits[i*t.Elem.Size():]))
		}
	case shader.StructOf:
		for _, f := range t.Struct.Fields {
			parts = append(parts, e.constant(f.Type, bits))
			bits = bits[f.Type.Size():]
		}
	default:
		for _, v := range bits[:t.Size()] {
			value := literal(t.Basic, v)
			if t.Half {
				value = "half(" + value + ")"
			}
			parts = append(parts, value)
		}
	}
	return e.aggregate(t, parts)
}

func swizzle(s *shader.Swizzle) string {
	var b strings.Builder
	for _, k := range s.Comps {
		b.WriteByte("xyzw"[k])
	}
	return b.String()
}

// Constant indices have been range checked by shader. Clamp every computed
// index before using it for a load or store, including std140 accesses.
func (e *emitter) index(i *shader.Index) string {
	if v, ok := i.I.(*shader.Lit); ok {
		return strconv.Itoa(int(v.V[0]))
	}
	t := i.X.Type()
	n := t.Len
	if t.Vector() {
		n = t.Rows
	}
	if t.Matrix() {
		n = t.Cols
	}
	return fmt.Sprintf("min(uint(%s), %du)", e.expr(i.I), n-1)
}

func (e *emitter) expr(x shader.Expr) string {
	if x == nil || e.err != nil {
		return ""
	}
	// Aggregate loads, stores and literals expand component by component.
	e.cost += max(1, x.Type().Size())
	if e.cost > 1<<20 {
		e.fail("shader is too complex")
		return ""
	}
	if a, ok := e.address(x); ok {
		return e.uniform(a, x.Type())
	}
	switch v := x.(type) {
	case *shader.Memory:
		return "([&]() { uint offset = uint(" + e.expr(v.Offset) + "); return " + e.loadMemory(v) + "; }())"
	case *shader.Lit:
		return e.constant(v.T, v.V)
	case *shader.Ref:
		return e.name(v.Var)
	case *shader.Unary:
		if v.Op == shader.Neg && v.Type().Matrix() {
			return "(-1.0f * " + e.expr(v.X) + ")"
		}
		return "(" + v.Op.String() + "(" + e.expr(v.X) + "))"
	case *shader.Binary:
		return e.binary(v.Op, e.expr(v.X), e.expr(v.Y), v.X.Type(), v.Y.Type(), v.T)
	case *shader.Assign:
		e.effects++
		if m, ok := v.X.(*shader.Memory); ok {
			return e.storeMemory(m, v)
		}
		if v.Op != shader.NoOp && (v.X.Type().Matrix() || v.Y.Type().Matrix() || v.Op == shader.Shl || v.Op == shader.Shr) {
			var init strings.Builder
			dst := e.destination(v.X, &init)
			val := e.binary(v.Op, dst, e.expr(v.Y), v.X.Type(), v.Y.Type(), v.Type())
			return "([&]() { " + init.String() + "return (" + dst + " = " + val + "); }())"
		}
		return "(" + e.expr(v.X) + " " + v.Op.String() + "= " + e.expr(v.Y) + ")"
	case *shader.IncDec:
		e.effects++
		op := "++"
		if v.Dec {
			op = "--"
		}
		if v.Type().Matrix() {
			var init strings.Builder
			dst := e.destination(v.X, &init)
			fmt.Fprintf(&init, "auto value = %s; ", dst)
			for i := range v.Type().Cols {
				fmt.Fprintf(&init, "%s%s[%d]; ", op, dst, i)
			}
			if v.Post {
				dst = "value"
			}
			return "([&]() { " + init.String() + "return " + dst + "; }())"
		}
		if v.Post {
			return "(" + e.expr(v.X) + op + ")"
		}
		return "(" + op + e.expr(v.X) + ")"
	case *shader.Cond:
		// Evaluate pure derivative-dependent alternatives on every lane.
		// Divergent execution would drop the neighbours needed for LOD.
		effects := e.effects
		cond := e.expr(v.C)
		derivatives := e.derivatives
		yes, no := e.expr(v.X), e.expr(v.Y)
		if e.effects == effects && e.derivatives != derivatives && v.Type().Basic == shader.Float && !v.Type().Matrix() {
			return "select(" + no + ", " + yes + ", " + vector(shader.Bool, v.Type().Rows) + "(" + cond + "))"
		}
		return "(" + cond + " ? " + yes + " : " + no + ")"
	case *shader.Comma:
		return "(" + e.expr(v.X) + ", " + e.expr(v.Y) + ")"
	case *shader.Index:
		return "(" + e.expr(v.X) + ")[" + e.index(v) + "]"
	case *shader.Swizzle:
		return "(" + e.expr(v.X) + ")." + swizzle(v)
	case *shader.Member:
		return fmt.Sprintf("(%s).m%d", e.expr(v.X), v.Field)
	case *shader.Call:
		e.effects++
		return e.call(e.funcs[v.Fn], v.Args, v.Fn.Params, v.Fn.Result)
	case *shader.Builtin:
		switch v.Name {
		case "modf":
			e.effects++
		case "dFdx", "dFdy", "fwidth":
			e.derivatives++
		}
		return e.builtin(v)
	case *shader.Construct:
		return e.construct(v)
	case *shader.Texture:
		if v.How == shader.SampleImplicit || v.How == shader.SampleBias {
			e.derivatives++
		}
		return e.texture(v)
	}
	e.fail("unknown expression %T", x)
	return ""
}

func (e *emitter) binary(op shader.Op, x, y string, a, b, t *shader.Type) string {
	if op == shader.Equal || op == shader.NotEqual {
		if !a.Scalar() {
			cmp := "all(" + x + " == " + y + ")"
			if !a.Vector() {
				var tests []string
				for _, value := range flatten("", a) {
					tests = append(tests, "lhs"+value+" == rhs"+value)
				}
				cmp = "([&]() { auto lhs = " + x + "; auto rhs = " + y + "; return " + strings.Join(tests, " && ") + "; }())"
			}
			if op == shader.NotEqual {
				return "(!" + cmp + ")"
			}
			return cmp
		}
	}
	sign := op.String()
	switch op {
	case shader.LogicXor:
		sign = "!="
	case shader.Shl, shader.Shr:
		y = "(" + vector(a.Basic, b.Rows) + "(" + y + ") & " + scalar(a.Basic) + "(31))"
	case shader.Add, shader.Sub, shader.Div:
		if t.Matrix() {
			return e.matrixOp(sign, x, y, a, b, t)
		}
	}
	return "(" + x + " " + sign + " " + y + ")"
}

func (e *emitter) matrixOp(op, x, y string, a, b, t *shader.Type) string {
	var cols []string
	for i := range t.Cols {
		l, r := "lhs", "rhs"
		if a.Matrix() {
			l += fmt.Sprintf("[%d]", i)
		}
		if b.Matrix() {
			r += fmt.Sprintf("[%d]", i)
		}
		cols = append(cols, l+" "+op+" "+r)
	}
	return "([&]() { auto lhs = " + x + "; auto rhs = " + y + "; return " + e.typ(t) + "(" + strings.Join(cols, ", ") + "); }())"
}

func (e *emitter) construct(v *shader.Construct) string {
	t := v.T
	var args []string
	matrix := t.Matrix()
	for _, x := range v.Args {
		args = append(args, e.expr(x))
		matrix = matrix || x.Type().Matrix()
	}
	if t.Basic == shader.Array || t.Basic == shader.StructOf {
		return e.aggregate(t, args)
	}
	first := v.Args[0].Type()
	if len(args) == 1 && first.Scalar() {
		return e.typ(t) + "(" + e.typ(t.Shape(1, 1)) + "(" + args[0] + "))"
	}
	if !matrix {
		n := t.Size()
		for i, x := range v.Args {
			a := x.Type()
			used := min(a.Size(), n)
			if used < a.Size() {
				args[i] = "(" + args[i] + ")." + "xyzw"[:used]
			}
			if a.Basic != t.Basic || a.Half != t.Half {
				args[i] = e.typ(t.Shape(1, used)) + "(" + args[i] + ")"
			}
			n -= used
		}
		return e.typ(t) + "(" + strings.Join(args, ", ") + ")"
	}
	// Matrix constructors can truncate, extend with an identity matrix,
	// or take a mixture of vectors and scalars, in column order.
	var init strings.Builder
	var parts []string
	for i, x := range v.Args {
		n := fmt.Sprintf("arg%d", i)
		fmt.Fprintf(&init, "auto %s = %s; ", n, args[i])
		parts = append(parts, flatten(n, x.Type())...)
	}
	if t.Matrix() && first.Matrix() {
		parts = nil
		for col := range t.Cols {
			for row := range t.Rows {
				q := "0.0f"
				if col == row {
					q = "1.0f"
				}
				if col < first.Cols && row < first.Rows {
					q = fmt.Sprintf("arg0[%d][%d]", col, row)
				}
				parts = append(parts, q)
			}
		}
	}
	for i := range t.Size() {
		parts[i] = e.typ(t.Shape(1, 1)) + "(" + parts[i] + ")"
	}
	return "([&]() { " + init.String() + "return " + e.aggregate(t, parts[:t.Size()]) + "; }())"
}
