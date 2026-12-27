package js

import (
	"math"
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js/internal/fdlibm"
	"github.com/adrianliechti/scout/js/internal/intl"
	"github.com/adrianliechti/scout/js/parser"
)

// Number (§21.1), Math (§21.3) and BigInt (§21.2).

func (r *Runtime) thisNumberValue(v Value, method string) float64 {
	if v.IsNumber() {
		return v.num()
	}
	if v.IsObject() && v.obj().class == classNumber {
		return v.obj().internal().(Value).num()
	}
	panic(r.newTypeError("Number.prototype.%s requires that 'this' be a Number", method))
}

func (r *Runtime) initNumber() {
	proto := r.newObjectProto(r.objectProto, classNumber)
	proto.extend().internal = Number(0)
	r.numberProto = proto
	ctor := r.newNativeCtor("Number", 1, func(r *Runtime, this Value, args []Value) Value {
		if len(args) == 0 {
			return Number(0)
		}
		return Number(r.toNumberFromNumeric(args[0]))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		n := 0.0
		if len(args) > 0 {
			n = r.toNumberFromNumeric(args[0])
		}
		o := r.ordinaryCreateFromConstructor(nt, r.numberProto, classNumber)
		o.extend().internal = Number(n)
		return objVal(o)
	}, proto)
	r.setOwn(r.global, atomNumber, objVal(ctor), propHidden)
	r.setOwn(ctor, r.atoms.internGo("MAX_VALUE"), Number(math.MaxFloat64), 0)
	r.setOwn(ctor, r.atoms.internGo("MIN_VALUE"), Number(5e-324), 0)
	r.setOwn(ctor, r.atoms.internGo("NaN"), nanValue, 0)
	r.setOwn(ctor, r.atoms.internGo("NEGATIVE_INFINITY"), Number(negInf), 0)
	r.setOwn(ctor, r.atoms.internGo("POSITIVE_INFINITY"), Number(posInf), 0)
	r.setOwn(ctor, r.atoms.internGo("MAX_SAFE_INTEGER"), Number(9007199254740991), 0)
	r.setOwn(ctor, r.atoms.internGo("MIN_SAFE_INTEGER"), Number(-9007199254740991), 0)
	r.setOwn(ctor, r.atoms.internGo("EPSILON"), Number(math.Pow(2, -52)), 0)
	intrinsicFunc(r.defineFunc(ctor, "isFinite", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.IsNumber() && !math.IsNaN(v.num()) && !math.IsInf(v.num(), 0))
	}), intrIsFinite)
	intrinsicFunc(r.defineFunc(ctor, "isNaN", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.IsNumber() && math.IsNaN(v.num()))
	}), intrIsNaN)
	r.defineFunc(ctor, "isInteger", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.IsNumber() && isIntegralNumber(v.num()))
	})
	r.defineFunc(ctor, "isSafeInteger", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.IsNumber() && isIntegralNumber(v.num()) && math.Abs(v.num()) <= 9007199254740991)
	})
	r.setOwn(ctor, r.atoms.internGo("parseFloat"), r.get(r.global, r.atoms.internGo("parseFloat"), Undefined), propHidden)
	r.setOwn(ctor, r.atoms.internGo("parseInt"), r.get(r.global, r.atoms.internGo("parseInt"), Undefined), propHidden)

	r.defineFunc(proto, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
		return Number(r.thisNumberValue(this, "valueOf"))
	})
	r.defineFunc(proto, "toString", 1, func(r *Runtime, this Value, args []Value) Value {
		x := r.thisNumberValue(this, "toString")
		radix := 10.0
		if a := arg(args, 0); !a.IsUndefined() {
			radix = r.toIntegerOrInfinity(a)
		}
		if radix < 2 || radix > 36 {
			panic(r.newRangeError("toString() radix argument must be between 2 and 36"))
		}
		if radix == 10 {
			return strVal(r.numberToString(x))
		}
		return StringValue(numberToRadixString(x, int(radix)))
	})
	r.defineFunc(proto, "toLocaleString", 0, func(r *Runtime, this Value, args []Value) Value {
		x := r.thisNumberValue(this, "toLocaleString")
		return r.numberToLocaleString(intl.FromFloat(x), arg(args, 0), arg(args, 1))
	})
	r.defineFunc(proto, "toFixed", 1, func(r *Runtime, this Value, args []Value) Value {
		x := r.thisNumberValue(this, "toFixed")
		f := r.toIntegerOrInfinity(arg(args, 0))
		if math.IsInf(f, 0) || f < 0 || f > 100 {
			panic(r.newRangeError("toFixed() digits argument must be between 0 and 100"))
		}
		if math.IsNaN(x) {
			return StringValue("NaN")
		}
		if math.Abs(x) >= 1e21 || math.IsInf(x, 0) {
			return strVal(r.numberToString(x))
		}
		return strVal(toFixedString(x, int(f)))
	})
	r.defineFunc(proto, "toExponential", 1, func(r *Runtime, this Value, args []Value) Value {
		x := r.thisNumberValue(this, "toExponential")
		fv := arg(args, 0)
		f := r.toIntegerOrInfinity(fv)
		if math.IsNaN(x) {
			return StringValue("NaN")
		}
		if math.IsInf(x, 0) {
			return strVal(r.numberToString(x))
		}
		if math.IsInf(f, 0) || f < 0 || f > 100 {
			panic(r.newRangeError("toExponential() argument must be between 0 and 100"))
		}
		if fv.IsUndefined() {
			f = -1
		}
		return strVal(exponentialDigits(x, int(f), false))
	})
	r.defineFunc(proto, "toPrecision", 1, func(r *Runtime, this Value, args []Value) Value {
		x := r.thisNumberValue(this, "toPrecision")
		pv := arg(args, 0)
		if pv.IsUndefined() {
			return strVal(r.numberToString(x))
		}
		p := r.toIntegerOrInfinity(pv)
		if math.IsNaN(x) {
			return StringValue("NaN")
		}
		if math.IsInf(x, 0) {
			return strVal(r.numberToString(x))
		}
		if math.IsInf(p, 0) || p < 1 || p > 100 {
			panic(r.newRangeError("toPrecision() argument must be between 1 and 100"))
		}
		return strVal(exponentialDigits(x, int(p)-1, true))
	})
}

func (r *Runtime) toNumberFromNumeric(v Value) float64 {
	p := r.toNumeric(v)
	if p.IsBigInt() {
		f, _ := new(big.Float).SetInt(p.big()).Float64()
		return f
	}
	return p.num()
}

// numberToRadixString implements Number::toString(x, radix) for radix != 10
// (algorithm of V8's DoubleToRadixCString).
func numberToRadixString(value float64, radix int) string {
	if math.IsNaN(value) {
		return "NaN"
	}
	if math.IsInf(value, 1) {
		return "Infinity"
	}
	if math.IsInf(value, -1) {
		return "-Infinity"
	}
	if value == 0 {
		return "0"
	}
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	negative := value < 0
	if negative {
		value = -value
	}
	integer := math.Floor(value)
	fraction := value - integer
	delta := 0.5 * (nextDouble(value) - value)
	delta = math.Max(nextDouble(0.0), delta)
	var frac []byte
	if fraction >= delta {
		for {
			// (float64 rounds: Go would do the subtraction below in one step
			// with this on ARM64, and get other digits than V8)
			fraction = float64(fraction * float64(radix))
			delta = float64(delta * float64(radix))
			digit := int(fraction)
			frac = append(frac, chars[digit])
			fraction -= float64(digit)
			if fraction > 0.5 || (fraction == 0.5 && (digit&1) != 0) {
				if fraction+delta > 1 {
					// round up and propagate carry
					for {
						i := len(frac) - 1
						if i < 0 {
							integer++
							break
						}
						c := frac[i]
						d := strings.IndexByte(chars, c)
						if d+1 < radix {
							frac[i] = chars[d+1]
							break
						}
						frac = frac[:i]
					}
					break
				}
			}
			if fraction < delta {
				break
			}
		}
	}
	// the integer part: V8 has zeros for the digits beyond the precision
	var ip []byte
	for integer/float64(radix) >= 1<<53 {
		integer /= float64(radix)
		ip = append(ip, '0')
	}
	for {
		digit := math.Mod(integer, float64(radix))
		ip = append(ip, chars[int(digit)])
		if integer = (integer - digit) / float64(radix); integer <= 0 {
			break
		}
	}
	slices.Reverse(ip)
	s := string(ip)
	if len(frac) > 0 {
		s += "." + string(frac)
	}
	if negative {
		s = "-" + s
	}
	return s
}

func nextDouble(x float64) float64 {
	return math.Nextafter(x, math.Inf(1))
}

// strconv rounds halfway values to even. ECMAScript rounds the magnitude
// up instead. We only need to adjust the final digit if the exact scaled
// value is an even integer plus 1/2. That digit is even, so it cannot carry.
func roundDecimal(digits []byte, x float64, scale int) {
	if x == 0 || digits[len(digits)-1]&1 != 0 {
		return
	}
	// Write |x| as odd m * 2^e. After scaling by 10^scale we need
	// exactly one factor of two in the denominator and a numerator
	// congruent to 1 mod 4. Multiplying by 5 does not change that residue.
	f, e := math.Frexp(math.Abs(x))
	m := uint64(f * (1 << 53))
	zeros := bits.TrailingZeros64(m)
	m >>= zeros
	if e-53+zeros+scale != -1 || m&3 != 1 {
		return
	}
	// For a negative scale the numerator must also supply all the
	// factors of five. At most 22 can divide a 53-bit significand.
	for ; scale < 0; scale++ {
		if m%5 != 0 {
			return
		}
		m /= 5
	}
	digits[len(digits)-1]++
}

// toFixedString is called only for finite |x| < 1e21 and f <= 100.
func toFixedString(x float64, f int) *String {
	if x == 0 {
		x = 0
	} // discard the sign of -0
	var buf [128]byte
	b := strconv.AppendFloat(buf[:0], x, 'f', f, 64)
	roundDecimal(b, x, f)
	return copyASCII(b)
}

// exponentialDigits implements toExponential and toPrecision. f is the
// number of digits after the first significant digit, or -1 for shortest.
// Use the decimal exponent after rounding, including a carry across a
// power of ten. Estimating it with log10 loses precision at the boundary.
func exponentialDigits(x float64, f int, precision bool) *String {
	if x == 0 {
		x = 0
	}
	var buf [128]byte
	b := strconv.AppendFloat(buf[:0], x, 'e', f, 64)
	i := len(b) - 4 // "e+00" or "e+000"
	if b[i] != 'e' {
		i--
	}
	e := 0
	for _, d := range b[i+2:] {
		e = e*10 + int(d-'0')
	}
	if b[i+1] == '-' {
		e = -e
	}
	if f >= 0 {
		roundDecimal(b[:i], x, f-e)
	}
	if !precision || e < -6 || e > f {
		// ECMAScript exponents have no leading zero.
		if b[i+2] == '0' {
			b[i+2] = b[i+3]
			b = b[:i+3]
		}
		return copyASCII(b)
	}
	// toPrecision uses ordinary decimal notation for -6 <= e < p.
	// Remove the point, then place it relative to the significant digits.
	var fixed [112]byte
	out := fixed[:0]
	digits := b[:i]
	if x < 0 {
		out = append(out, '-')
		digits = digits[1:]
	}
	if f > 0 {
		digits[1] = digits[0]
		digits = digits[1:]
	}
	switch {
	case e < 0:
		out = append(out, '0', '.')
		for ; e < -1; e++ {
			out = append(out, '0')
		}
		out = append(out, digits...)
	case e == f:
		out = append(out, digits...)
	default:
		out = append(out, digits[:e+1]...)
		out = append(out, '.')
		out = append(out, digits[e+1:]...)
	}
	return copyASCII(out)
}

// ---------------------------------------------------------------------------
// Math

// mathFuncs are the functions of Math that take one number and do nothing but
// compute, in the order of its properties.
var mathFuncs = []struct {
	name string
	fn   func(x float64) float64
}{
	{"abs", math.Abs},
	{"acos", fdlibm.Acos},
	{"acosh", fdlibm.Acosh},
	{"asin", fdlibm.Asin},
	{"asinh", fdlibm.Asinh},
	{"atan", fdlibm.Atan},
	{"atanh", fdlibm.Atanh},
	{"cbrt", fdlibm.Cbrt},
	{"ceil", math.Ceil},
	{"cos", fdlibm.Cos},
	{"cosh", fdlibm.Cosh},
	{"exp", fdlibm.Exp},
	{"expm1", fdlibm.Expm1},
	{"floor", math.Floor},
	{"fround", func(x float64) float64 { return float64(float32(x)) }},
	{"f16round", func(x float64) float64 { return float16ToFloat64(float64ToFloat16(x)) }},
	{"log", fdlibm.Log},
	{"log1p", fdlibm.Log1p},
	{"log10", fdlibm.Log10},
	{"log2", fdlibm.Log2},
	{"round", func(x float64) float64 {
		if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
			return x
		}
		if x > 0 && x < 0.5 {
			return 0
		}
		if x < 0 && x >= -0.5 {
			return math.Copysign(0, -1)
		}
		f := math.Floor(x)
		if x-f >= 0.5 {
			return f + 1
		}
		return f
	}},
	{"sign", func(x float64) float64 {
		switch {
		case x > 0:
			return 1
		case x < 0:
			return -1
		}
		return x
	}},
	{"sin", fdlibm.Sin},
	{"sinh", fdlibm.Sinh},
	{"sqrt", math.Sqrt},
	{"tan", fdlibm.Tan},
	{"tanh", fdlibm.Tanh},
	{"trunc", math.Trunc},
	{"clz32", func(x float64) float64 { return float64(bits.LeadingZeros32(toUint32f(x))) }},
}

func (r *Runtime) initMath() {
	m := r.newObjectProto(r.objectProto, classObject)
	r.defineGlobalBuiltin(r.atoms.internGo("Math"), objVal(m))
	r.setOwn(m, symToStringTag, StringValue("Math"), propConfigurable)
	consts := map[string]float64{"E": math.E, "LN10": math.Ln10, "LN2": math.Ln2, "LOG10E": math.Log10E, "LOG2E": math.Log2E,
		"PI": math.Pi, "SQRT1_2": math.Sqrt2 / 2, "SQRT2": math.Sqrt2}
	for _, k := range []string{"E", "LN10", "LN2", "LOG10E", "LOG2E", "PI", "SQRT1_2", "SQRT2"} {
		r.setOwn(m, r.atoms.internGo(k), Number(consts[k]), 0)
	}
	for i, f := range mathFuncs {
		fn := f.fn
		intrinsicFunc(r.defineFunc(m, f.name, 1, func(r *Runtime, this Value, args []Value) Value {
			v := arg(args, 0)
			if v.IsNumber() {
				return Number(fn(v.num()))
			}
			return Number(fn(r.toNumber(v)))
		}), intrMath+intrinsic(i))
	}
	intrinsicFunc(r.defineFunc(m, "atan2", 2, func(r *Runtime, this Value, args []Value) Value {
		y := r.toNumber(arg(args, 0))
		x := r.toNumber(arg(args, 1))
		return Number(fdlibm.Atan2(y, x))
	}), intrAtan2)
	intrinsicFunc(r.defineFunc(m, "pow", 2, func(r *Runtime, this Value, args []Value) Value {
		x := r.toNumber(arg(args, 0))
		y := r.toNumber(arg(args, 1))
		return Number(jsPow(x, y))
	}), intrPow)
	r.defineFunc(m, "imul", 2, func(r *Runtime, this Value, args []Value) Value {
		a := r.toInt32(arg(args, 0))
		b := r.toInt32(arg(args, 1))
		return Number(float64(a * b))
	})
	intrinsicFunc(r.defineFunc(m, "max", 2, func(r *Runtime, this Value, args []Value) Value {
		res := negInf
		nan := false
		for _, a := range args {
			x := r.toNumber(a)
			if math.IsNaN(x) {
				nan = true
			}
			if x > res || (x == 0 && res == 0 && !math.Signbit(x)) {
				res = x
			}
		}
		if nan {
			return nanValue
		}
		return Number(res)
	}), intrMax)
	intrinsicFunc(r.defineFunc(m, "min", 2, func(r *Runtime, this Value, args []Value) Value {
		res := posInf
		nan := false
		for _, a := range args {
			x := r.toNumber(a)
			if math.IsNaN(x) {
				nan = true
			}
			if x < res || (x == 0 && res == 0 && math.Signbit(x)) {
				res = x
			}
		}
		if nan {
			return nanValue
		}
		return Number(res)
	}), intrMin)
	r.defineFunc(m, "hypot", 2, func(r *Runtime, this Value, args []Value) Value {
		var vals []float64
		for _, a := range args {
			vals = append(vals, r.toNumber(a))
		}
		inf, nan := false, false
		for _, x := range vals {
			if math.IsInf(x, 0) {
				inf = true
			}
			if math.IsNaN(x) {
				nan = true
			}
		}
		if inf {
			return Number(posInf)
		}
		if nan {
			return nanValue
		}
		maxv := 0.0
		for _, x := range vals {
			maxv = math.Max(maxv, math.Abs(x))
		}
		if maxv == 0 {
			return Number(0)
		}
		sum, comp := 0.0, 0.0
		for _, x := range vals {
			v := x / maxv
			s := float64(v*v) - comp // (not fused on ARM64)
			t := sum + s
			comp = (t - sum) - s
			sum = t
		}
		return Number(math.Sqrt(sum) * maxv)
	})
	r.defineFunc(m, "random", 0, func(r *Runtime, this Value, args []Value) Value {
		return Number(r.random())
	})
	r.defineFunc(m, "sumPrecise", 1, func(r *Runtime, this Value, args []Value) Value {
		items := arg(args, 0)
		r.requireObjectCoercible(items)
		var vals []float64
		it := r.getIterator(items, false)
		r.forEachIter(it, func(v Value) {
			if !v.IsNumber() {
				panic(r.newTypeError("Math.sumPrecise: value is not a number"))
			}
			vals = append(vals, v.num())
		})
		return Number(sumPrecise(vals))
	})
}

// sumPrecise computes the correctly rounded sum (Shewchuk / fsum).
func sumPrecise(vals []float64) float64 {
	var partials []float64
	posInfs, negInfs, nan := false, false, false
	allNegZero := true
	for _, x := range vals {
		if math.IsNaN(x) {
			nan = true
			continue
		}
		if math.IsInf(x, 1) {
			posInfs = true
			continue
		}
		if math.IsInf(x, -1) {
			negInfs = true
			continue
		}
		if !(x == 0 && math.Signbit(x)) {
			allNegZero = false
		}
		i := 0
		for _, y := range partials {
			if math.Abs(x) < math.Abs(y) {
				x, y = y, x
			}
			hi := x + y
			if math.IsInf(hi, 0) {
				// overflow: fall back to scaled summation
				return overflowSum(vals)
			}
			lo := y - (hi - x)
			if lo != 0 {
				partials[i] = lo
				i++
			}
			x = hi
		}
		partials = append(partials[:i], x)
	}
	if nan || (posInfs && negInfs) {
		return math.NaN()
	}
	if posInfs {
		return posInf
	}
	if negInfs {
		return negInf
	}
	if allNegZero {
		return math.Copysign(0, -1)
	}
	n := len(partials)
	if n == 0 {
		return 0
	}
	hi := partials[n-1]
	n--
	lo := 0.0
	for n > 0 {
		x := hi
		y := partials[n-1]
		n--
		hi = x + y
		yr := hi - x
		lo = y - yr
		if lo != 0 {
			break
		}
	}
	if n > 0 && ((lo < 0 && partials[n-1] < 0) || (lo > 0 && partials[n-1] > 0)) {
		y := lo * 2
		x := hi + y
		yr := x - hi
		if y == yr {
			hi = x
		}
	}
	return hi
}

func overflowSum(vals []float64) float64 {
	f := new(big.Float).SetPrec(2200)
	for _, v := range vals {
		f.Add(f, new(big.Float).SetPrec(2200).SetFloat64(v))
	}
	res, _ := f.Float64()
	return res
}

// float16 conversion (round to nearest, ties to even).
func float64ToFloat16(x float64) uint16 {
	b := math.Float64bits(x)
	sign := uint16(b>>48) & 0x8000
	if math.IsNaN(x) {
		return 0x7e00
	}
	ax := math.Abs(x)
	if math.IsInf(x, 0) || ax >= 65520 {
		return sign | 0x7c00
	}
	if ax < math.Ldexp(1, -25) {
		if ax > math.Ldexp(1, -25) {
			return sign | 1
		}
		return sign
	}
	// scale to the half-precision grid
	exp := math.Ilogb(ax)
	if exp < -14 {
		exp = -14
	}
	q := ax / math.Ldexp(1, exp-10) // value in units of the last place
	n := math.RoundToEven(q)
	m := uint32(n)
	e := exp + 15
	if m >= 2048 {
		m >>= 1
		e++
	}
	if m < 1024 {
		// subnormal
		return sign | uint16(m)
	}
	if e >= 31 {
		return sign | 0x7c00
	}
	return sign | uint16(e)<<10 | uint16(m&0x3ff)
}

func float16ToFloat64(h uint16) float64 {
	sign := 1.0
	if h&0x8000 != 0 {
		sign = -1
	}
	e := int(h>>10) & 0x1f
	m := float64(h & 0x3ff)
	switch e {
	case 0:
		return sign * math.Ldexp(m, -24)
	case 31:
		if m != 0 {
			return math.NaN()
		}
		return sign * math.Inf(1)
	}
	return sign * math.Ldexp(1024+m, e-25)
}

// ---------------------------------------------------------------------------
// BigInt

func bigNot(b *big.Int) *big.Int { return new(big.Int).Not(b) }
func bigNeg(b *big.Int) *big.Int { return new(big.Int).Neg(b) }
func bigAddInt(b *big.Int, d int) *big.Int {
	return new(big.Int).Add(b, big.NewInt(int64(d)))
}

func (r *Runtime) thisBigIntValue(v Value) *big.Int {
	if v.IsBigInt() {
		return v.big()
	}
	if v.IsObject() && v.obj().class == classBigInt {
		return v.obj().internal().(Value).big()
	}
	panic(r.newTypeError("not a BigInt"))
}

// toBigInt implements §7.1.13 ToBigInt.
func (r *Runtime) toBigInt(v Value) *big.Int {
	p := r.toPrimitive(v, hintNumber)
	switch p.Kind() {
	case KindBigInt:
		return p.big()
	case KindBool:
		if p.n == kindTrue {
			return big.NewInt(1)
		}
		return big.NewInt(0)
	case KindString:
		b, ok := stringToBigInt(p.str())
		if !ok {
			panic(r.newSyntaxError("Cannot convert %s to a BigInt", p.str().String()))
		}
		return b
	case KindNumber:
		panic(r.newTypeError("Cannot convert %s to a BigInt", r.noSideEffectsToString(p)))
	}
	panic(r.newTypeError("Cannot convert %s to a BigInt", r.noSideEffectsToString(p)))
}

func (r *Runtime) initBigInt() {
	proto := r.newObjectProto(r.objectProto, classObject)
	r.bigintProto = proto
	ctor := r.newNativeCtor("BigInt", 1, func(r *Runtime, this Value, args []Value) Value {
		v := r.toPrimitive(arg(args, 0), hintNumber)
		if v.IsNumber() {
			if !isIntegralNumber(v.num()) {
				panic(r.newRangeError("The number %s cannot be converted to a BigInt because it is not an integer", r.noSideEffectsToString(v)))
			}
			bf := new(big.Float).SetFloat64(v.num())
			bi, _ := bf.Int(nil)
			return bigVal(bi)
		}
		return bigVal(r.toBigInt(v))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		panic(r.newTypeError("BigInt is not a constructor"))
	}, proto)
	r.setOwn(r.global, atomBigInt, objVal(ctor), propHidden)
	r.setOwn(proto, symToStringTag, StringValue("BigInt"), propConfigurable)
	r.defineFunc(ctor, "asIntN", 2, func(r *Runtime, this Value, args []Value) Value {
		bitsN := r.toIndex(arg(args, 0))
		b := r.toBigInt(arg(args, 1))
		if bitsN == 0 {
			return bigVal(big.NewInt(0))
		}
		if int64(b.BitLen()) < bitsN {
			return bigVal(b) // fits: -2^(n-1) <= b < 2^(n-1)
		}
		mod := new(big.Int).Lsh(big.NewInt(1), uint(bitsN))
		m := new(big.Int).Mod(b, mod)
		half := new(big.Int).Lsh(big.NewInt(1), uint(bitsN-1))
		if m.Cmp(half) >= 0 {
			m.Sub(m, mod)
		}
		return bigVal(m)
	})
	r.defineFunc(ctor, "asUintN", 2, func(r *Runtime, this Value, args []Value) Value {
		bitsN := r.toIndex(arg(args, 0))
		b := r.toBigInt(arg(args, 1))
		if b.Sign() >= 0 && int64(b.BitLen()) <= bitsN {
			return bigVal(b)
		}
		if bitsN > 1<<30 {
			panic(r.newRangeError("maximum BigInt size exceeded"))
		}
		mod := new(big.Int).Lsh(big.NewInt(1), uint(bitsN))
		return bigVal(new(big.Int).Mod(b, mod))
	})
	r.defineFunc(proto, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		b := r.thisBigIntValue(this)
		radix := 10.0
		if a := arg(args, 0); !a.IsUndefined() {
			radix = r.toIntegerOrInfinity(a)
		}
		if radix < 2 || radix > 36 {
			panic(r.newRangeError("toString() radix argument must be between 2 and 36"))
		}
		return StringValue(b.Text(int(radix)))
	})
	r.defineFunc(proto, "toLocaleString", 0, func(r *Runtime, this Value, args []Value) Value {
		b := r.thisBigIntValue(this)
		return r.numberToLocaleString(intl.FromInt(b.String()), arg(args, 0), arg(args, 1))
	})
	r.defineFunc(proto, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
		return bigVal(r.thisBigIntValue(this))
	})
}

var _ = parser.NumberToString
