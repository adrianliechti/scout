package fdlibm

import "math"

const (
	ln2Hi  = 6.93147180369123816490e-01
	ln2Lo  = 1.90821492927058770002e-10
	invLn2 = 1.44269504088896338700e+00

	expOverflow  = 7.09782712893383973096e+02
	expUnderflow = -7.45133219101941108420e+02
	coshOverflow = 710.4758600739439 // sinh's too

	twom1000 = 9.33263618503218878990e-302 // 2**-1000
)

// expR returns the approximation of x - x*(exp(x)-1)/(exp(x)+1) that Exp and
// Pow use, for t = x**2.
func expR(x, t float64) float64 {
	const (
		p1 = 1.66666666666666019037e-01
		p2 = -2.77777777770155933842e-03
		p3 = 6.61375632143793436117e-05
		p4 = -1.65339022054652515390e-06
		p5 = 4.13813679705723846039e-08
	)
	return x - float64(t*(p1+float64(t*(p2+float64(t*(p3+float64(t*(p4+float64(t*p5)))))))))
}

// Exp returns e**x.
func Exp(x float64) float64 {
	hx := high(x)
	neg := hx < 0
	hx &= 0x7fffffff
	if hx >= 0x40862e42 { // |x| >= 709.78...
		switch {
		case x != x:
			return math.NaN()
		case x > expOverflow:
			return math.Inf(1)
		case x < expUnderflow:
			return 0
		}
	}

	var hi, lo float64
	var k int32
	if hx > 0x3fd62e42 { // |x| > 0.5 ln2
		if hx < 0x3ff0a2b2 { // |x| < 1.5 ln2
			if x == 1 { // the computation gets the last bit wrong
				return math.E
			}
			if neg {
				hi, lo, k = x+ln2Hi, -ln2Lo, -1
			} else {
				hi, lo, k = x-ln2Hi, ln2Lo, 1
			}
		} else {
			k = int32(float64(invLn2*x) + math.Copysign(0.5, x))
			t := float64(k)
			hi = x - float64(t*ln2Hi)
			lo = float64(t * ln2Lo)
		}
		x = hi - lo
	} else if hx < 0x3e300000 { // |x| < 2**-28
		return 1 + x
	}

	c := expR(x, float64(x*x))
	if k == 0 {
		return 1 - (x*c/(c-2) - x)
	}
	y := 1 - ((lo - x*c/(2-c)) - hi)
	switch {
	case k == 1024:
		return float64(y * 2 * 0x1p1023)
	case k >= -1021:
		return float64(y * exp2(k))
	}
	return float64(y * exp2(k+1000) * twom1000)
}

// Expm1 returns e**x - 1, also accurate for an x near 0.
func Expm1(x float64) float64 {
	const (
		q1 = -3.33333333333331316428e-02
		q2 = 1.58730158725481460165e-03
		q3 = -7.93650757867487942473e-05
		q4 = 4.00821782732936239552e-06
		q5 = -2.01099218183624371326e-07
	)
	hx := high(x)
	neg := hx < 0
	hx &= 0x7fffffff
	if hx >= 0x4043687a { // |x| >= 56*ln2
		switch {
		case x != x:
			return math.NaN()
		case x > expOverflow:
			return math.Inf(1)
		case neg:
			return -1
		}
	}

	var c float64
	var k int32
	if hx > 0x3fd62e42 { // |x| > 0.5 ln2
		var hi, lo float64
		if hx < 0x3ff0a2b2 { // |x| < 1.5 ln2
			if neg {
				hi, lo, k = x+ln2Hi, -ln2Lo, -1
			} else {
				hi, lo, k = x-ln2Hi, ln2Lo, 1
			}
		} else {
			k = int32(float64(invLn2*x) + math.Copysign(0.5, x))
			t := float64(k)
			hi = x - float64(t*ln2Hi)
			lo = float64(t * ln2Lo)
		}
		x = hi - lo
		c = (hi - x) - lo
	} else if hx < 0x3c900000 { // |x| < 2**-54
		return x
	}

	hfx := float64(0.5 * x)
	hxs := float64(x * hfx)
	r1 := 1 + float64(hxs*(q1+float64(hxs*(q2+float64(hxs*(q3+float64(hxs*(q4+float64(hxs*q5)))))))))
	t := 3 - float64(r1*hfx)
	e := float64(hxs * ((r1 - t) / (6 - float64(x*t))))
	if k == 0 {
		return x - (float64(x*e) - hxs)
	}
	e = float64(x*(e-c)) - c
	e -= hxs
	switch {
	case k == -1:
		return float64(0.5*(x-e)) - 0.5
	case k == 1:
		if x < -0.25 {
			return float64(-2 * (e - (x + 0.5)))
		}
		return 1 + float64(2*(x-e))
	case k == 1024:
		return float64((1-(e-x))*2*8.98846567431158e+307) - 1 // (V8's constant is not quite 2**1023)
	case k <= -2 || k > 56:
		return float64((1-(e-x))*exp2(k)) - 1
	case k < 20:
		t = fromHigh(0x3ff00000 - 0x200000>>k) // 1 - 2**-k
		return float64((t - (e - x)) * exp2(k))
	}
	return float64((x - (e + exp2(-k)) + 1) * exp2(k))
}

// Cosh returns the hyperbolic cosine of x.
func Cosh(x float64) float64 {
	ix := high(x) & 0x7fffffff
	x = math.Abs(x)
	switch {
	case ix < 0x3fd62e43: // |x| < 0.5 ln2
		t := Expm1(x)
		w := 1 + t
		if ix < 0x3c800000 { // |x| < 2**-55
			return w
		}
		return 1 + t*t/(w+w)
	case ix < 0x40360000: // |x| < 22
		t := Exp(x)
		return float64(0.5*t) + 0.5/t
	case ix < 0x40862e42: // |x| < ln(max)
		return float64(0.5 * Exp(x))
	case x <= coshOverflow:
		w := Exp(float64(0.5 * x))
		return float64(0.5 * w * w)
	case x != x:
		return math.NaN()
	}
	return math.Inf(1)
}

// Sinh returns the hyperbolic sine of x.
func Sinh(x float64) float64 {
	h := math.Copysign(0.5, x)
	ax := math.Abs(x)
	switch {
	case ax < 0x1p-28:
		return x
	case ax < 1:
		t := Expm1(ax)
		return float64(h * (float64(2*t) - t*t/(t+1)))
	case ax < 22:
		t := Expm1(ax)
		return float64(h * (t + t/(t+1)))
	case ax < 709.7822265625: // ln(max)
		return float64(h * Exp(ax))
	case ax <= coshOverflow:
		w := Exp(float64(0.5 * ax))
		return float64(h * w * w)
	}
	return float64(x * 1e307) // an infinity, or NaN
}

// Tanh returns the hyperbolic tangent of x.
func Tanh(x float64) float64 {
	ix := high(x) & 0x7fffffff
	z := 1.0
	switch {
	case x != x:
		return math.NaN()
	case ix < 0x3e300000: // |x| < 2**-28
		return x
	case ix < 0x3ff00000: // |x| < 1
		t := Expm1(float64(-2 * math.Abs(x)))
		z = -t / (t + 2)
	case ix < 0x40360000: // |x| < 22
		t := Expm1(float64(2 * math.Abs(x)))
		z = 1 - 2/(t+2)
	}
	return math.Copysign(z, x)
}
