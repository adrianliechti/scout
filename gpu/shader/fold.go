package shader

import (
	"math"
	"math/bits"
)

func fbits(v float32) uint32   { return math.Float32bits(v) }
func funbits(v uint32) float32 { return math.Float32frombits(v) }

func b2u(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

// convert turns a scalar of one basic type into another's.
func convert(v uint32, from, to Basic) uint32 {
	if from == to {
		return v
	}
	switch to {
	case Bool:
		if from == Float {
			return b2u(funbits(v) != 0)
		}
		return b2u(v != 0)
	case Float:
		switch from {
		case Int:
			return fbits(float32(int32(v)))
		default:
			return fbits(float32(v))
		}
	case Int:
		if from == Float {
			return uint32(FloatToInt(funbits(v)))
		}
	case Uint:
		if from == Float {
			return FloatToUint(funbits(v))
		}
	}
	return v
}

// FloatToInt converts as int(x) does; the language leaves values outside
// the range open: they saturate, and NaN is 0.
func FloatToInt(f float32) int32 {
	switch {
	case f != f:
		return 0
	case f >= 1<<31:
		return math.MaxInt32
	case f <= -1<<31:
		return math.MinInt32
	}
	return int32(f)
}

// FloatToUint converts as uint(x) does; negative values wrap.
func FloatToUint(f float32) uint32 {
	switch {
	case f != f:
		return 0
	case f >= 1<<32:
		return math.MaxUint32
	case f < 0:
		return uint32(FloatToInt(f))
	}
	return uint32(int64(f))
}

func lits(args ...Expr) ([]*Lit, bool) {
	out := make([]*Lit, len(args))
	for i, a := range args {
		l, ok := a.(*Lit)
		if !ok {
			return nil, false
		}
		out[i] = l
	}
	return out, true
}

// fold computes an expression of constants; others it returns.
func fold(e Expr) Expr {
	switch x := e.(type) {
	case *Unary:
		if l, ok := x.X.(*Lit); ok {
			v := make([]uint32, len(l.V))
			for i, a := range l.V {
				switch {
				case x.Op == Not:
					v[i] = a ^ 1
				case x.Op == BitNot:
					v[i] = ^a
				case l.T.Basic == Float:
					v[i] = fbits(-funbits(a))
				default:
					v[i] = -a
				}
			}
			return &Lit{l.T, v}
		}
	case *Binary:
		if l, ok := lits(x.X, x.Y); ok {
			return &Lit{x.T, FoldBinary(x.Op, l[0], l[1])}
		}
	case *Cond:
		if c, ok := x.C.(*Lit); ok {
			if _, ok := lits(x.X, x.Y); ok {
				if c.V[0] != 0 {
					return x.X
				}
				return x.Y
			}
		}
	case *Index:
		if l, ok := lits(x.X, x.I); ok {
			i := int(int32(l[1].V[0]))
			if n := x.T.size; i >= 0 && (i+1)*n <= len(l[0].V) {
				return &Lit{x.T, l[0].V[i*n : (i+1)*n : (i+1)*n]}
			}
		}
	case *Swizzle:
		if l, ok := x.X.(*Lit); ok {
			v := make([]uint32, len(x.Comps))
			for i, c := range x.Comps {
				v[i] = l.V[c]
			}
			return &Lit{x.T, v}
		}
	case *Member:
		if l, ok := x.X.(*Lit); ok {
			at := 0
			for _, f := range l.T.Struct.Fields[:x.Field] {
				at += f.Type.size
			}
			t := x.Type()
			return &Lit{t, l.V[at : at+t.size : at+t.size]}
		}
	case *Construct:
		if l, ok := lits(x.Args...); ok {
			return &Lit{x.T, foldConstruct(x.T, l)}
		}
	case *Builtin:
		if l, ok := lits(x.Args...); ok {
			if v := foldBuiltin(x.Name, x.T, l); v != nil {
				return &Lit{x.T, v}
			}
		}
	}
	return e
}

func foldConstruct(t *Type, args []*Lit) []uint32 {
	v := make([]uint32, 0, t.size)
	if t.Basic == Array || t.Basic == StructOf {
		for _, a := range args {
			v = append(v, a.V...)
		}
		return v
	}
	if len(args) == 1 {
		a := args[0]
		if t.Matrix() {
			for c := range t.Cols {
				for r := range t.Rows {
					x := uint32(0)
					switch {
					case a.T.Matrix() && c < a.T.Cols && r < a.T.Rows:
						x = a.V[c*a.T.Rows+r]
					case a.T.Matrix() && c == r:
						x = fbits(1)
					case a.T.size == 1 && c == r:
						x = convert(a.V[0], a.T.Basic, Float)
					case !a.T.Matrix() && a.T.size > 1:
						x = convert(a.V[c*t.Rows+r], a.T.Basic, Float)
					}
					v = append(v, x)
				}
			}
			return v
		}
		if a.T.size == 1 {
			for range t.size {
				v = append(v, convert(a.V[0], a.T.Basic, t.Basic))
			}
			return v
		}
	}
	for _, a := range args {
		for _, x := range a.V {
			if len(v) < t.size {
				v = append(v, convert(x, a.T.Basic, t.Basic))
			}
		}
	}
	return v
}

// FoldBinary computes a binary operation of constants.
func FoldBinary(op Op, x, y *Lit) []uint32 {
	switch op {
	case Equal, NotEqual:
		same := true
		for i, k := range x.T.Kinds(nil) {
			if k == Float {
				same = same && funbits(x.V[i]) == funbits(y.V[i])
			} else {
				same = same && x.V[i] == y.V[i]
			}
		}
		return []uint32{b2u(same == (op == Equal))}
	case MatMul:
		return foldMatMul(x, y)
	}
	n := max(len(x.V), len(y.V))
	v := make([]uint32, n)
	for i := range v {
		a, b := x.V[i%len(x.V)], y.V[i%len(y.V)]
		v[i] = foldScalar(op, x.T.Basic, y.T.Basic, a, b)
	}
	return v
}

func foldScalar(op Op, k, ky Basic, a, b uint32) uint32 {
	switch op {
	case LogicAnd:
		return a & b
	case LogicOr:
		return a | b
	case LogicXor:
		return a ^ b
	case And:
		return a & b
	case Or:
		return a | b
	case Xor:
		return a ^ b
	case Shl:
		return a << (b & 31)
	case Shr:
		if k == Int {
			return uint32(int32(a) >> (b & 31))
		}
		return a >> (b & 31)
	}
	switch k {
	case Float:
		x, y := funbits(a), funbits(b)
		switch op {
		case Add:
			return fbits(x + y)
		case Sub:
			return fbits(x - y)
		case Mul:
			return fbits(x * y)
		case Div:
			return fbits(x / y)
		case Less:
			return b2u(x < y)
		case Greater:
			return b2u(x > y)
		case LessEqual:
			return b2u(x <= y)
		case GreaterEqual:
			return b2u(x >= y)
		}
	case Int:
		x, y := int32(a), int32(b)
		switch op {
		case Add:
			return a + b
		case Sub:
			return a - b
		case Mul:
			return a * b
		case Div:
			return uint32(DivInt(x, y))
		case Mod:
			return uint32(ModInt(x, y))
		case Less:
			return b2u(x < y)
		case Greater:
			return b2u(x > y)
		case LessEqual:
			return b2u(x <= y)
		case GreaterEqual:
			return b2u(x >= y)
		}
	case Uint:
		switch op {
		case Add:
			return a + b
		case Sub:
			return a - b
		case Mul:
			return a * b
		case Div:
			if b == 0 {
				return math.MaxUint32
			}
			return a / b
		case Mod:
			if b == 0 {
				return a
			}
			return a % b
		case Less:
			return b2u(a < b)
		case Greater:
			return b2u(a > b)
		case LessEqual:
			return b2u(a <= b)
		case GreaterEqual:
			return b2u(a >= b)
		}
	}
	return 0
}

// DivInt and ModInt are the language's division, which leaves dividing by
// zero (and the overflow) open: here x/0 is -1 or the largest value and
// x%0 is x.
func DivInt(x, y int32) int32 {
	switch y {
	case 0:
		return -1
	case -1:
		return -x
	}
	return x / y
}

func ModInt(x, y int32) int32 {
	switch y {
	case 0:
		return x
	case -1:
		return 0
	}
	return x % y
}

func foldMatMul(x, y *Lit) []uint32 {
	a, b := x.T, y.T
	if a.Matrix() && b.Matrix() || a.Matrix() {
		cols := b.Cols // (1 for a vector)
		v := make([]uint32, 0, cols*a.Rows)
		for c := range cols {
			for r := range a.Rows {
				s := float32(0)
				for k := range a.Cols {
					s += funbits(x.V[k*a.Rows+r]) * funbits(y.V[c*b.Rows+k])
				}
				v = append(v, fbits(s))
			}
		}
		return v
	}
	v := make([]uint32, 0, b.Cols) // a row vector
	for c := range b.Cols {
		s := float32(0)
		for k := range b.Rows {
			s += funbits(x.V[k]) * funbits(y.V[c*b.Rows+k])
		}
		v = append(v, fbits(s))
	}
	return v
}

// roundEven rounds to the nearest integer, halves to the even one.
func roundEven(f float64) float64 { return math.RoundToEven(f) }

// Float1 computes a function of one float, by its name.
func Float1(name string) func(float32) float32 {
	f64 := func(f func(float64) float64) func(float32) float32 {
		return func(x float32) float32 { return float32(f(float64(x))) }
	}
	switch name {
	case "radians":
		return func(x float32) float32 { return x * (math.Pi / 180) }
	case "degrees":
		return func(x float32) float32 { return x * (180 / math.Pi) }
	case "sin":
		return f64(math.Sin)
	case "cos":
		return f64(math.Cos)
	case "tan":
		return f64(math.Tan)
	case "asin":
		return f64(math.Asin)
	case "acos":
		return f64(math.Acos)
	case "atan":
		return f64(math.Atan)
	case "sinh":
		return f64(math.Sinh)
	case "cosh":
		return f64(math.Cosh)
	case "tanh":
		return f64(math.Tanh)
	case "asinh":
		return f64(math.Asinh)
	case "acosh":
		return f64(math.Acosh)
	case "atanh":
		return f64(math.Atanh)
	case "exp":
		return f64(math.Exp)
	case "log":
		return f64(math.Log)
	case "exp2":
		return f64(math.Exp2)
	case "log2":
		return f64(math.Log2)
	case "sqrt":
		return f64(math.Sqrt)
	case "inversesqrt":
		return func(x float32) float32 { return float32(1 / math.Sqrt(float64(x))) }
	case "abs":
		return f64(math.Abs)
	case "sign":
		return func(x float32) float32 {
			switch {
			case x > 0:
				return 1
			case x < 0:
				return -1
			}
			return 0
		}
	case "floor":
		return f64(math.Floor)
	case "ceil":
		return f64(math.Ceil)
	case "fract":
		return func(x float32) float32 { return x - float32(math.Floor(float64(x))) }
	case "trunc":
		return f64(math.Trunc)
	case "round", "roundEven":
		return f64(roundEven)
	}
	return nil
}

func smoothstep(a, b, x float32) float32 {
	t := (x - a) / (b - a)
	t = min(max(t, 0), 1)
	return t * t * (3 - 2*t)
}

// foldBuiltin computes a function of constants, or returns nil.
func foldBuiltin(name string, t *Type, args []*Lit) []uint32 {
	a := args[0]
	k := a.T.Basic
	at := func(i, c int) uint32 { return args[i].V[c%len(args[i].V)] }
	f := func(i, c int) float32 { return funbits(at(i, c)) }
	each := func(fn func(c int) uint32) []uint32 {
		v := make([]uint32, t.size)
		for c := range v {
			v[c] = fn(c)
		}
		return v
	}
	eachF := func(fn func(c int) float32) []uint32 {
		return each(func(c int) uint32 { return fbits(fn(c)) })
	}
	dot := func(i, j int) (s float32) {
		for c := range args[i].V {
			s += f(i, c) * f(j, c)
		}
		return s
	}
	if k == Float && len(args) == 1 && t == a.T {
		if fn := Float1(name); fn != nil {
			return eachF(func(c int) float32 { return fn(f(0, c)) })
		}
	}
	switch name {
	case "atan":
		return eachF(func(c int) float32 { return float32(math.Atan2(float64(f(0, c)), float64(f(1, c)))) })
	case "pow":
		return eachF(func(c int) float32 { return float32(math.Pow(float64(f(0, c)), float64(f(1, c)))) })
	case "wgslModf", "frexp":
		n := len(a.V)
		out := make([]uint32, 2*n)
		for c := range a.V {
			x := float64(f(0, c))
			if name == "frexp" {
				m, e := math.Frexp(x)
				out[c], out[n+c] = fbits(float32(m)), uint32(e)
			} else {
				w, r := math.Modf(x)
				out[c], out[n+c] = fbits(float32(r)), fbits(float32(w))
			}
		}
		return out
	case "ldexp":
		return eachF(func(c int) float32 { return float32(math.Ldexp(float64(f(0, c)), int(int32(at(1, c))))) })
	case "quantizeToF16":
		return eachF(func(c int) float32 { return FloatFromHalf(HalfFromFloat(f(0, c))) })
	case "extractBits":
		return each(func(c int) uint32 { return ExtractBits(at(0, c), at(1, 0), at(2, 0), k == Int) })
	case "insertBits":
		offset := at(2, 0)
		mask := BitMask(offset, at(3, 0))
		return each(func(c int) uint32 { return at(0, c)&^mask | (at(1, c)<<offset)&mask })
	case "fmod":
		return eachF(func(c int) float32 {
			x, y := f(0, c), f(1, c)
			return x - y*float32(math.Trunc(float64(x/y)))
		})
	case "mod":
		return eachF(func(c int) float32 {
			x, y := f(0, c), f(1, c)
			return x - y*float32(math.Floor(float64(x/y)))
		})
	case "abs":
		return each(func(c int) uint32 { return uint32(max(int32(at(0, c)), -int32(at(0, c)))) })
	case "sign":
		return each(func(c int) uint32 { return uint32(min(max(int32(at(0, c)), -1), 1)) })
	case "min", "max", "clamp":
		lo, hi := Less, Greater
		pick := func(op Op, x, y uint32) uint32 {
			if foldScalar(op, k, k, y, x) != 0 {
				return y
			}
			return x
		}
		return each(func(c int) uint32 {
			switch name {
			case "min":
				return pick(lo, at(0, c), at(1, c))
			case "max":
				return pick(hi, at(0, c), at(1, c))
			}
			return pick(lo, pick(hi, at(0, c), at(1, c)), at(2, c))
		})
	case "mix":
		if args[2].T.Basic == Bool {
			return each(func(c int) uint32 {
				if at(2, c) != 0 {
					return at(1, c)
				}
				return at(0, c)
			})
		}
		return eachF(func(c int) float32 { return f(0, c)*(1-f(2, c)) + f(1, c)*f(2, c) })
	case "step":
		return eachF(func(c int) float32 {
			if f(1, c) < f(0, c) {
				return 0
			}
			return 1
		})
	case "smoothstep":
		return eachF(func(c int) float32 { return smoothstep(f(0, c), f(1, c), f(2, c)) })
	case "isnan":
		return each(func(c int) uint32 { return b2u(f(0, c) != f(0, c)) })
	case "isinf":
		return each(func(c int) uint32 { return b2u(math.IsInf(float64(f(0, c)), 0)) })
	case "floatBitsToInt", "floatBitsToUint", "intBitsToFloat", "uintBitsToFloat":
		return a.V
	case "countOneBits", "countLeadingZeros", "countTrailingZeros", "reverseBits", "firstLeadingBit", "firstTrailingBit":
		return each(func(c int) uint32 { return BitOperation(name, at(0, c), k == Int) })
	case "dot4I8Packed", "dot4U8Packed":
		return []uint32{DotPacked(at(0, 0), at(1, 0), name == "dot4I8Packed")}
	case "pack4xI8", "pack4xU8", "pack4xI8Clamp", "pack4xU8Clamp", "pack4x8unorm", "pack4x8snorm":
		var word uint32
		for i, v := range a.V {
			word |= PackByte(name, v) << (8 * i)
		}
		return []uint32{word}
	case "unpack4xI8", "unpack4xU8", "unpack4x8unorm", "unpack4x8snorm":
		return each(func(c int) uint32 { return UnpackByte(name, at(0, 0), c) })
	case "packSnorm2x16", "packUnorm2x16", "packHalf2x16":
		return []uint32{Pack2x16(name, f(0, 0), f(0, 1))}
	case "unpackSnorm2x16", "unpackUnorm2x16", "unpackHalf2x16":
		x, y := Unpack2x16(name, a.V[0])
		return []uint32{fbits(x), fbits(y)}
	case "length":
		return []uint32{fbits(sqrt32(dot(0, 0)))}
	case "distance":
		s := float32(0)
		for c := range a.V {
			d := f(0, c) - f(1, c)
			s += d * d
		}
		return []uint32{fbits(sqrt32(s))}
	case "dot":
		if k == Int || k == Uint {
			var sum uint32
			for c, x := range a.V {
				sum += x * at(1, c)
			}
			return []uint32{sum}
		}
		return []uint32{fbits(dot(0, 1))}
	case "cross":
		return eachF(func(c int) float32 {
			i, j := (c+1)%3, (c+2)%3
			return f(0, i)*f(1, j) - f(0, j)*f(1, i)
		})
	case "normalize":
		l := sqrt32(dot(0, 0))
		return eachF(func(c int) float32 { return f(0, c) / l })
	case "faceforward":
		d := dot(2, 1)
		return eachF(func(c int) float32 {
			if d < 0 {
				return f(0, c)
			}
			return -f(0, c)
		})
	case "reflect":
		d := dot(1, 0)
		return eachF(func(c int) float32 { return f(0, c) - 2*d*f(1, c) })
	case "refract":
		d, eta := dot(1, 0), f(2, 0)
		q := 1 - eta*eta*(1-d*d)
		return eachF(func(c int) float32 {
			if q < 0 {
				return 0
			}
			return eta*f(0, c) - (eta*d+sqrt32(q))*f(1, c)
		})
	case "determinant":
		m := make([]float32, a.T.size)
		for c := range m {
			m[c] = f(0, c)
		}
		return []uint32{fbits(determinant(a.T.Cols, m))}
	case "matrixCompMult":
		return eachF(func(c int) float32 { return f(0, c) * f(1, c) })
	case "outerProduct":
		return eachF(func(c int) float32 { return f(0, c%t.Rows) * f(1, c/t.Rows) })
	case "transpose":
		return each(func(c int) uint32 { return a.V[c%t.Rows*a.T.Rows+c/t.Rows] })
	case "lessThan", "lessThanEqual", "greaterThan", "greaterThanEqual":
		op := map[string]Op{"lessThan": Less, "lessThanEqual": LessEqual, "greaterThan": Greater, "greaterThanEqual": GreaterEqual}[name]
		return each(func(c int) uint32 { return foldScalar(op, k, k, at(0, c), at(1, c)) })
	case "equal", "notEqual":
		return each(func(c int) uint32 {
			same := at(0, c) == at(1, c)
			if k == Float {
				same = f(0, c) == f(1, c)
			}
			return b2u(same == (name == "equal"))
		})
	case "any", "all":
		n := 0
		for _, x := range a.V {
			n += bits.OnesCount32(x)
		}
		return []uint32{b2u(n > 0 && name == "any" || n == len(a.V))}
	case "not":
		return each(func(c int) uint32 { return at(0, c) ^ 1 })
	case "dFdx", "dFdy", "fwidth":
		return make([]uint32, t.size)
	}
	return nil // inverse, modf: the driver's
}

// determinant is that of an n by n matrix.
func determinant(n int, m []float32) (d float32) {
	if n == 1 {
		return m[0]
	}
	sign := float32(1)
	for c := range n {
		var minor []float32
		for i := range n * n {
			if i/n != c && i%n != 0 {
				minor = append(minor, m[i])
			}
		}
		d += sign * m[c*n] * determinant(n-1, minor)
		sign = -sign
	}
	return d
}

func sqrt32(x float32) float32 { return float32(math.Sqrt(float64(x))) }

// Pack2x16 computes packSnorm2x16, packUnorm2x16 or packHalf2x16.
func Pack2x16(name string, x, y float32) uint32 {
	one := func(v float32) uint32 {
		switch name[4] {
		case 'S':
			return uint32(uint16(int16(roundEven(float64(min(max(v, -1), 1) * 32767)))))
		case 'U':
			return uint32(roundEven(float64(min(max(v, 0), 1) * 65535)))
		}
		return uint32(HalfFromFloat(v))
	}
	if x != x && name[4] != 'H' {
		x = 0
	}
	if y != y && name[4] != 'H' {
		y = 0
	}
	return one(x) | one(y)<<16
}

// Unpack2x16 computes unpackSnorm2x16, unpackUnorm2x16 or unpackHalf2x16.
func Unpack2x16(name string, v uint32) (x, y float32) {
	one := func(v uint16) float32 {
		switch name[6] {
		case 'S':
			return max(float32(int16(v))/32767, -1)
		case 'U':
			return float32(v) / 65535
		}
		return FloatFromHalf(v)
	}
	return one(uint16(v)), one(uint16(v >> 16))
}

// HalfFromFloat converts to a 16-bit float, rounding to the nearest.
func HalfFromFloat(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b >> 16 & 0x8000)
	exp, man := int(b>>23&0xff), b&0x7fffff
	switch {
	case exp == 0xff:
		if man != 0 {
			return sign | 0x7e00
		}
		return sign | 0x7c00
	case exp > 142:
		return sign | 0x7c00
	case exp < 102:
		return sign
	case exp < 113: // a denormal
		man |= 0x800000
		shift := uint(126 - exp)
		h := man >> shift
		rest, half := man&(1<<shift-1), uint32(1)<<(shift-1)
		if rest > half || rest == half && h&1 == 1 {
			h++
		}
		return sign | uint16(h)
	}
	h := uint32(exp-112)<<10 | man>>13
	if rest := man & 0x1fff; rest > 0x1000 || rest == 0x1000 && h&1 == 1 {
		h++
	}
	return sign | uint16(h)
}

// FloatFromHalf converts a 16-bit float.
func FloatFromHalf(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	exp, man := uint32(h>>10&31), uint32(h&0x3ff)
	switch {
	case exp == 31:
		return math.Float32frombits(sign | 0x7f800000 | man<<13)
	case exp > 0:
		return math.Float32frombits(sign | (exp+112)<<23 | man<<13)
	}
	f := float32(man) * (1.0 / (1 << 24))
	if sign != 0 {
		f = -f
	}
	return f
}
