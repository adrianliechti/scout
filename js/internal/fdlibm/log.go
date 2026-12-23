package fdlibm

import "math"

const (
	lg1 = 6.666666666666735130e-01
	lg2 = 3.999999999940941908e-01
	lg3 = 2.857142874366239149e-01
	lg4 = 2.222219843214978396e-01
	lg5 = 1.818357216161805012e-01
	lg6 = 1.531383769920937332e-01
	lg7 = 1.479819860511658591e-01
)

// logSpecial returns the logarithm of a zero, a negative number, an infinity
// or NaN.
func logSpecial(x float64) float64 {
	switch {
	case x == 0:
		return math.Inf(-1)
	case x > 0:
		return x
	}
	return math.NaN()
}

// Log returns the natural logarithm of x. (V8 leaves out the terms with k if it
// is 0, here and in Log1p. The results are the same.)
func Log(x float64) float64 {
	if !(x > 0 && x <= math.MaxFloat64) {
		return logSpecial(x)
	}
	var k int32
	hx := high(x)
	if hx < 0x00100000 { // subnormal
		k = -54
		x = float64(x * 0x1p54)
		hx = high(x)
	}
	k += hx>>20 - 1023
	hx &= 0x000fffff
	i := (hx + 0x95f64) & 0x100000
	x = setHigh(x, hx|(i^0x3ff00000)) // x or x/2
	k += i >> 20
	dk := float64(k)
	f := x - 1
	if 0x000fffff&(2+hx) < 3 { // -2**-20 <= f < 2**-20
		if f == 0 {
			return float64(dk*ln2Hi) + float64(dk*ln2Lo)
		}
		r := float64(f * f * (0.5 - float64(0.33333333333333333*f)))
		return float64(dk*ln2Hi) - ((r - float64(dk*ln2Lo)) - f)
	}
	s := f / (2 + f)
	z := float64(s * s)
	w := float64(z * z)
	t1 := float64(w * (lg2 + float64(w*(lg4+float64(w*lg6)))))
	t2 := float64(z * (lg1 + float64(w*(lg3+float64(w*(lg5+float64(w*lg7)))))))
	r := t2 + t1
	if (hx-0x6147a)|(0x6b851-hx) > 0 {
		hfsq := float64(0.5 * f * f)
		return float64(dk*ln2Hi) - ((hfsq - (float64(s*(hfsq+r)) + float64(dk*ln2Lo))) - f)
	}
	return float64(dk*ln2Hi) - ((float64(s*(f-r)) - float64(dk*ln2Lo)) - f)
}

// Log1p returns the natural logarithm of 1+x, also accurate for an x near 0.
func Log1p(x float64) float64 {
	hx := high(x)
	ax := hx & 0x7fffffff
	var f, c, dk float64
	hu, k := int32(1), int32(1)
	if hx < 0x3fda827a { // 1+x < sqrt(2)
		if ax >= 0x3ff00000 { // x <= -1
			return logSpecial(x + 1)
		}
		if ax < 0x3e200000 { // |x| < 2**-29
			if ax < 0x3c900000 { // |x| < 2**-54
				return x
			}
			return x - float64(x*x*0.5)
		}
		if hx > 0 || hx <= 0xbfd2bec4-1<<32 { // sqrt(2)/2 <= 1+x
			k = 0
			f = x
		}
	}
	if hx >= 0x7ff00000 {
		return logSpecial(x)
	}
	if k != 0 {
		u := x
		if hx < 0x43400000 {
			u = 1 + x
			hu = high(u)
			k = hu>>20 - 1023
			// c corrects the rounding of u.
			if k > 0 {
				c = 1 - (u - x)
			} else {
				c = x - (u - 1)
			}
			c /= u
		} else {
			hu = high(u)
			k = hu>>20 - 1023
		}
		hu &= 0x000fffff
		if hu < 0x6a09e { // u < sqrt(2)
			u = setHigh(u, hu|0x3ff00000)
		} else {
			k++
			u = setHigh(u, hu|0x3fe00000) // u/2
			hu = (0x00100000 - hu) >> 2
		}
		f = u - 1
		dk = float64(k)
	}
	hfsq := float64(0.5 * f * f)
	if hu == 0 { // |f| < 2**-20 (and k is not 0)
		if f == 0 {
			c += float64(dk * ln2Lo)
			return float64(dk*ln2Hi) + c
		}
		r := float64(hfsq * (1 - float64(0.66666666666666666*f)))
		return float64(dk*ln2Hi) - ((r - (float64(dk*ln2Lo) + c)) - f)
	}
	s := f / (2 + f)
	z := float64(s * s)
	r := float64(z * (lg1 + float64(z*(lg2+float64(z*(lg3+float64(z*(lg4+float64(z*(lg5+float64(z*(lg6+float64(z*lg7)))))))))))))
	return float64(dk*ln2Hi) - ((hfsq - (float64(s*(hfsq+r)) + (float64(dk*ln2Lo) + c))) - f)
}

// Log2 returns the logarithm of x to the base 2.
func Log2(x float64) float64 {
	const (
		ivln2hi = 1.44269504072144627571e+00
		ivln2lo = 1.67517131648865118353e-10
	)
	if !(x > 0 && x <= math.MaxFloat64) {
		return logSpecial(x)
	}
	if x == 1 {
		return 0
	}
	var k int32
	hx := high(x)
	if hx < 0x00100000 { // subnormal
		k = -54
		x = float64(x * 0x1p54)
		hx = high(x)
	}
	k += hx>>20 - 1023
	hx &= 0x000fffff
	i := (hx + 0x95f64) & 0x100000
	x = setHigh(x, hx|(i^0x3ff00000)) // x or x/2
	k += i >> 20
	y := float64(k)
	f := x - 1
	hfsq := float64(0.5 * f * f)

	// log(1+f) - f + hfsq
	s := f / (2 + f)
	z := float64(s * s)
	w := float64(z * z)
	t1 := float64(w * (lg2 + float64(w*(lg4+float64(w*lg6)))))
	t2 := float64(z * (lg1 + float64(w*(lg3+float64(w*(lg5+float64(w*lg7)))))))
	r := float64(s * (hfsq + (t2 + t1)))

	hi := clearLow(f - hfsq)
	lo := (f - hi) - hfsq + r
	valHi := float64(hi * ivln2hi)
	valLo := float64((lo+hi)*ivln2lo) + float64(lo*ivln2hi)
	w = y + valHi
	valLo += (y - w) + valHi
	return valLo + w
}

// Log10 returns the logarithm of x to the base 10.
func Log10(x float64) float64 {
	const (
		ivln10  = 4.34294481903251816668e-01
		log2Hi  = 3.01029995663611771306e-01 // log10(2)
		log2Lo  = 3.69423907715893078616e-13
		oneBits = 0x3ff
	)
	if !(x > 0 && x <= math.MaxFloat64) {
		return logSpecial(x)
	}
	if x == 1 {
		return 0
	}
	var k int32
	hx := high(x)
	if hx < 0x00100000 { // subnormal
		k = -54
		x = float64(x * 0x1p54)
		hx = high(x)
	}
	k += hx>>20 - 1023
	i := int32(uint32(k) >> 31)
	y := float64(k + i)
	x = setHigh(x, hx&0x000fffff|(oneBits-i)<<20)
	z := float64(y*log2Lo) + float64(ivln10*Log(x))
	return z + float64(y*log2Hi)
}

// Acosh returns the inverse hyperbolic cosine of x.
func Acosh(x float64) float64 {
	hx := high(x)
	switch {
	case !(x >= 1):
		return math.NaN()
	case hx >= 0x41b00000: // x >= 2**28
		if hx >= 0x7ff00000 {
			return x
		}
		return Log(x) + math.Ln2
	case x == 1:
		return 0
	case hx > 0x40000000: // x > 2
		t := float64(x * x)
		return Log(float64(2*x) - 1/(x+math.Sqrt(t-1)))
	}
	t := x - 1
	return Log1p(t + math.Sqrt(float64(2*t)+float64(t*t)))
}

// Asinh returns the inverse hyperbolic sine of x.
func Asinh(x float64) float64 {
	ix := high(x) & 0x7fffffff
	if ix >= 0x7ff00000 || ix < 0x3e300000 { // not finite, or |x| < 2**-28
		return x
	}
	var w float64
	t := math.Abs(x)
	switch {
	case ix > 0x41b00000: // |x| > 2**28
		w = Log(t) + math.Ln2
	case ix > 0x40000000: // |x| > 2
		w = Log(float64(2*t) + 1/(math.Sqrt(float64(x*x)+1)+t))
	default:
		s := float64(x * x)
		w = Log1p(t + s/(1+math.Sqrt(1+s)))
	}
	return math.Copysign(w, x)
}

// Atanh returns the inverse hyperbolic tangent of x.
func Atanh(x float64) float64 {
	a := math.Abs(x)
	var t float64
	switch {
	case !(a <= 1):
		return math.NaN()
	case a == 1:
		return math.Copysign(math.Inf(1), x)
	case a < 0x1p-28:
		return x
	case a < 0.5:
		t = a + a
		t = float64(0.5 * Log1p(t+t*a/(1-a)))
	default:
		t = float64(0.5 * Log1p((a+a)/(1-a)))
	}
	return math.Copysign(t, x)
}
