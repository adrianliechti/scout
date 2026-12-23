package fdlibm

import "math"

const (
	pio2Hi = 1.57079632679489655800e+00
	pio2Lo = 6.12323399573676603587e-17
)

// asinR returns the rational approximation of (asin(x)-x)/x**3 for t = x**2,
// multiplied by t.
func asinR(t float64) float64 {
	const (
		pS0 = 1.66666666666666657415e-01
		pS1 = -3.25565818622400915405e-01
		pS2 = 2.01212532134862925881e-01
		pS3 = -4.00555345006794114027e-02
		pS4 = 7.91534994289814532176e-04
		pS5 = 3.47933107596021167570e-05
		qS1 = -2.40339491173441421878e+00
		qS2 = 2.02094576023350569471e+00
		qS3 = -6.88283971605453293030e-01
		qS4 = 7.70381505559019352791e-02
	)
	p := float64(t * (pS0 + float64(t*(pS1+float64(t*(pS2+float64(t*(pS3+float64(t*(pS4+float64(t*pS5)))))))))))
	q := 1 + float64(t*(qS1+float64(t*(qS2+float64(t*(qS3+float64(t*qS4)))))))
	return p / q
}

// Acos returns the arccosine of x.
func Acos(x float64) float64 {
	hx, lx := words(x)
	ix := hx & 0x7fffffff
	switch {
	case ix >= 0x3ff00000: // |x| >= 1
		if uint32(ix-0x3ff00000)|lx != 0 {
			return math.NaN()
		}
		if hx > 0 {
			return 0
		}
		return math.Pi
	case ix < 0x3fe00000: // |x| < 0.5
		if ix <= 0x3c600000 { // |x| < 2**-57
			return pio2Hi
		}
		return pio2Hi - (x - (pio2Lo - float64(x*asinR(float64(x*x)))))
	case hx < 0: // x <= -0.5
		z := float64((1 + x) * 0.5)
		s := math.Sqrt(z)
		w := float64(asinR(z)*s) - pio2Lo
		return math.Pi - float64(2*(s+w))
	}
	z := float64((1 - x) * 0.5)
	s := math.Sqrt(z)
	df := clearLow(s)
	c := (z - float64(df*df)) / (s + df)
	w := float64(asinR(z)*s) + c
	return float64(2 * (df + w))
}

// Asin returns the arcsine of x.
func Asin(x float64) float64 {
	const pio4Hi = 7.85398163397448278999e-01
	hx, lx := words(x)
	ix := hx & 0x7fffffff
	if ix >= 0x3ff00000 { // |x| >= 1
		if uint32(ix-0x3ff00000)|lx != 0 {
			return math.NaN()
		}
		return float64(x*pio2Hi) + float64(x*pio2Lo)
	}
	if ix < 0x3fe00000 { // |x| < 0.5
		if ix < 0x3e400000 { // |x| < 2**-27
			return x
		}
		return x + float64(x*asinR(float64(x*x)))
	}
	t := float64((1 - math.Abs(x)) * 0.5)
	r := asinR(t)
	s := math.Sqrt(t)
	if ix >= 0x3fef3333 { // |x| > 0.975
		t = pio2Hi - (float64(2*(s+float64(s*r))) - pio2Lo)
	} else {
		w := clearLow(s)
		c := (t - float64(w*w)) / (s + w)
		p := float64(2*s*r) - (pio2Lo - float64(2*c))
		q := pio4Hi - float64(2*w)
		t = pio4Hi - (p - q)
	}
	return math.Copysign(t, x)
}

// atanBase has atan(0.5), atan(1), atan(1.5) and atan(Infinity), each with a
// tail.
var atanBase = [...][2]float64{
	{4.63647609000806093515e-01, 2.26987774529616870924e-17},
	{7.85398163397448278999e-01, 3.06161699786838301793e-17},
	{9.82793723247329054082e-01, 1.39033110312309984516e-17},
	{1.57079632679489655800e+00, 6.12323399573676603587e-17},
}

// Atan returns the arctangent of x.
func Atan(x float64) float64 {
	const (
		aT0  = 3.33333333333329318027e-01
		aT1  = -1.99999999998764832476e-01
		aT2  = 1.42857142725034663711e-01
		aT3  = -1.11111104054623557880e-01
		aT4  = 9.09088713343650656196e-02
		aT5  = -7.69187620504482999495e-02
		aT6  = 6.66107313738753120669e-02
		aT7  = -5.83357013379057348645e-02
		aT8  = 4.97687799461593236017e-02
		aT9  = -3.65315727442169155270e-02
		aT10 = 1.62858201153657823623e-02
	)
	ix := high(x) & 0x7fffffff
	if ix >= 0x44100000 { // |x| >= 2**66
		if x != x {
			return math.NaN()
		}
		return math.Copysign(pio2Hi, x)
	}
	id, sign := -1, x
	if ix < 0x3fdc0000 { // |x| < 0.4375
		if ix < 0x3e400000 { // |x| < 2**-27
			return x
		}
	} else {
		x = math.Abs(x)
		switch {
		case ix < 0x3fe60000: // |x| < 11/16
			id = 0
			x = (float64(2*x) - 1) / (2 + x)
		case ix < 0x3ff30000: // |x| < 19/16
			id = 1
			x = (x - 1) / (x + 1)
		case ix < 0x40038000: // |x| < 2.4375
			id = 2
			x = (x - 1.5) / (1 + float64(1.5*x))
		default:
			id = 3
			x = -1 / x
		}
	}
	z := float64(x * x)
	w := float64(z * z)
	s1 := float64(z * (aT0 + float64(w*(aT2+float64(w*(aT4+float64(w*(aT6+float64(w*(aT8+float64(w*aT10)))))))))))
	s2 := float64(w * (aT1 + float64(w*(aT3+float64(w*(aT5+float64(w*(aT7+float64(w*aT9)))))))))
	if id < 0 {
		return x - float64(x*(s1+s2))
	}
	b := &atanBase[id]
	return math.Copysign(b[0]-((float64(x*(s1+s2))-b[1])-x), sign)
}

// Atan2 returns the arctangent of y/x, in the quadrant of (x, y).
func Atan2(y, x float64) float64 {
	const (
		pio4 = 7.8539816339744827900e-01
		pi34 = 2.356194490192345 // 3*pio4
		pi   = 3.1415926535897931160e+00
		piLo = 1.2246467991473531772e-16
	)
	if x != x || y != y {
		return math.NaN()
	}
	if x == 1 {
		return Atan(y)
	}
	ix, iy := high(x)&0x7fffffff, high(y)&0x7fffffff
	var z float64
	switch k := (iy - ix) >> 20; {
	case y == 0:
		if !math.Signbit(x) {
			return y
		}
		z = pi
	case x == 0 || iy == 0x7ff00000 && ix != 0x7ff00000:
		z = pio2Hi
	case ix == 0x7ff00000:
		switch {
		case iy == 0x7ff00000 && x > 0:
			z = pio4
		case iy == 0x7ff00000:
			z = pi34
		case x < 0:
			z = pi
		}
	case k > 60: // |y/x| > 2**60
		z = pio2Hi
	default:
		if x > 0 || k >= -60 { // (it is 0 otherwise)
			z = Atan(math.Abs(y / x))
		}
		if x < 0 {
			z = pi - (z - piLo)
		}
	}
	return math.Copysign(z, y)
}
