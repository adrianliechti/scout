package fdlibm

import "math"

// powBase has 1 and 1.5, each with its logarithm to the base 2 in two parts.
var powBase = [2][3]float64{{1, 0, 0}, {1.5, 5.84962487220764160156e-01, 1.35003920212974897128e-08}}

// Pow returns x**y, as ECMA-262 has it: NaN if y is NaN, or if x is 1 or -1
// and y an infinity.
func Pow(x, y float64) float64 {
	const (
		l1     = 5.99999999999994648725e-01
		l2     = 4.28571428578550184252e-01
		l3     = 3.33333329818377432918e-01
		l4     = 2.72728123808534006489e-01
		l5     = 2.30660745775561754067e-01
		l6     = 2.06975017800338417784e-01
		ln2    = 6.93147180559945286227e-01
		ln2H   = 6.93147182464599609375e-01
		ln2L   = -1.90465429995776804525e-09
		ovt    = 8.0085662595372944372e-17  // -(1024-log2(ovfl+.5ulp))
		cp     = 9.61796693925975554329e-01 // 2/(3ln2)
		cpH    = 9.61796700954437255859e-01
		cpL    = -7.02846165095275826516e-09
		ivln2  = 1.44269504088896338700e+00 // 1/ln2
		ivln2H = 1.44269502162933349609e+00
		ivln2L = 1.92596299112661746887e-08
	)
	if y == 0 {
		return 1
	}
	if x != x || y != y {
		return math.NaN()
	}
	hx, lx := words(x)
	hy, ly := words(y)
	ix, iy := hx&0x7fffffff, hy&0x7fffffff

	const (
		notInt = iota
		odd
		even
	)
	yInt := notInt // for a negative x
	if hx < 0 {
		if iy >= 0x43400000 {
			yInt = even
		} else if iy >= 0x3ff00000 {
			if k := iy>>20 - 0x3ff; k > 20 {
				if j := ly >> (52 - k); j<<(52-k) == ly {
					yInt = even - int(j&1)
				}
			} else if ly == 0 {
				if j := iy >> (20 - k); j<<(20-k) == iy {
					yInt = even - int(j&1)
				}
			}
		}
	}

	if ly == 0 {
		switch {
		case iy == 0x7ff00000: // y is an infinity
			switch {
			case uint32(ix-0x3ff00000)|lx == 0:
				return math.NaN()
			case (ix >= 0x3ff00000) == (hy >= 0):
				return math.Inf(1)
			}
			return 0
		case hy == 0x3ff00000:
			return x
		case iy == 0x3ff00000:
			return 1 / x
		case hy == 0x40000000:
			return float64(x * x)
		case hy == 0x3fe00000 && hx >= 0:
			return math.Sqrt(x)
		}
	}

	ax := math.Abs(x)
	if lx == 0 && (ix == 0x7ff00000 || ix == 0 || ix == 0x3ff00000) { // 0, infinity or 1
		z := ax
		if hy < 0 {
			z = 1 / z
		}
		if hx < 0 {
			if ix == 0x3ff00000 && yInt == notInt {
				return math.NaN()
			}
			if yInt == odd {
				z = -z
			}
		}
		return z
	}

	s := 1.0 // the result's sign
	if hx < 0 {
		if yInt == notInt {
			return math.NaN()
		}
		if yInt == odd {
			s = -1
		}
	}

	// Compute log2(ax) as t1+t2.
	var t1, t2 float64
	if iy > 0x41e00000 { // |y| > 2**31
		// The result is 0 or an infinity unless x is close to 1. (Beyond
		// 2**64, y is even, so that the sign does not matter.)
		if ix < 0x3fefffff || iy > 0x43f00000 && ix <= 0x3fefffff {
			if hy < 0 {
				return float64(s * math.Inf(1))
			}
			return math.Copysign(0, s)
		}
		if ix > 0x3ff00000 || iy > 0x43f00000 {
			if hy > 0 {
				return float64(s * math.Inf(1))
			}
			return math.Copysign(0, s)
		}
		// |1-x| <= 2**-20: x-x**2/2+x**3/3-x**4/4 is enough for log(x).
		t := ax - 1
		w := float64((t * t) * (0.5 - float64(t*(0.3333333333333333333333-float64(t*0.25)))))
		u := float64(ivln2H * t)
		v := float64(t*ivln2L) - float64(w*ivln2)
		t1 = clearLow(u + v)
		t2 = v - (t1 - u)
	} else {
		var n int32
		if ix < 0x00100000 { // subnormal
			ax = float64(ax * 0x1p53)
			n = -53
			ix = high(ax)
		}
		n += ix>>20 - 0x3ff
		j := ix & 0x000fffff
		ix = j | 0x3ff00000
		k := uint32(0)
		if uint32(j-0x3988f) < 0xbb67a-0x3988f { // sqrt(3/2) <= |x| < sqrt(3)
			k = 1
		}
		bp, dph, dpl := powBase[k&1][0], powBase[k&1][1], powBase[k&1][2]
		if j >= 0xbb67a { // |x| >= sqrt(3)
			n++
			ix -= 0x00100000
		}
		ax = setHigh(ax, ix)

		// ss = sH+sL = (x-1)/(x+1) or (x-1.5)/(x+1.5)
		u := ax - bp
		v := 1 / (ax + bp)
		ss := float64(u * v)
		sH := clearLow(ss)
		tH := fromHigh(ix>>1 | 0x20000000 + 0x00080000 + int32(k)<<18)
		tL := ax - (tH - bp)
		sL := float64(v * ((u - float64(sH*tH)) - float64(sH*tL)))
		// log(ax)
		s2 := float64(ss * ss)
		r := float64(s2 * s2 * (l1 + float64(s2*(l2+float64(s2*(l3+float64(s2*(l4+float64(s2*(l5+float64(s2*l6)))))))))))
		r += float64(sL * (sH + ss))
		s2 = float64(sH * sH)
		tH = clearLow(3 + s2 + r)
		tL = r - ((tH - 3) - s2)
		// u+v = ss*(1+...)
		u = float64(sH * tH)
		v = float64(sL*tH) + float64(tL*ss)
		// 2/(3ln2) * (ss+...)
		pH := clearLow(u + v)
		pL := v - (pH - u)
		zH := float64(cpH * pH)
		zL := float64(cpL*pH) + float64(pL*cp) + dpl
		// log2(ax) = (ss+...)*2/(3ln2) = n + dph + zH + zL
		t := float64(n)
		t1 = clearLow(((zH + zL) + dph) + t)
		t2 = zL - (((t1 - t) - dph) - zH)
	}

	// Split y into y1+y2 and compute (y1+y2)*(t1+t2).
	y1 := clearLow(y)
	pL := float64((y-y1)*t1) + float64(y*t2)
	pH := float64(y1 * t1)
	z := pL + pH
	j, i := words(z)
	if j >= 0x40900000 { // z >= 1024
		if uint32(j-0x40900000)|i != 0 || pL+ovt > z-pH {
			return float64(s * math.Inf(1))
		}
	} else if j&0x7fffffff >= 0x4090cc00 { // z <= -1075
		if uint32(j)-0xc090cc00|i != 0 || pL <= z-pH {
			return math.Copysign(0, s)
		}
	}

	// Compute 2**(pH+pL).
	var n int32
	if i := j & 0x7fffffff; i > 0x3fe00000 { // |z| > 0.5: n = [z+0.5]
		k := i>>20 - 0x3ff
		n = j + 0x00100000>>(k+1)
		k = n&0x7fffffff>>20 - 0x3ff
		t := fromHigh(n &^ (0x000fffff >> k))
		n = (n&0x000fffff | 0x00100000) >> (20 - k)
		if j < 0 {
			n = -n
		}
		pH -= t
	}
	t := clearLow(pL + pH)
	u := float64(t * ln2H)
	v := float64((pL-(t-pH))*ln2) + float64(t*ln2L)
	z = u + v
	w := v - (z - u)
	c := expR(z, float64(z*z))
	// fdlibm subtracts w+z*w from the quotient. V8 has it in the divisor, and
	// so another last digit for one result in 40 or so.
	r := z * c / ((c - 2) - (w + float64(z*w)))
	z = 1 - (r - z)
	if j = high(z) + n<<20; j>>20 <= 0 { // the result is subnormal
		z = float64(z * exp2(n+1000) * twom1000)
	} else {
		z = setHigh(z, j)
	}
	return float64(s * z)
}

// Cbrt returns the cube root of x.
func Cbrt(x float64) float64 {
	const (
		b1 = 715094163 // (1023-1023/3-0.03306235651)*2**20
		b2 = 696219795 // (1023-1023/3-54/3-0.03306235651)*2**20

		p0 = 1.87595182427177009643
		p1 = -1.88497979543377169875
		p2 = 1.621429720105354466140
		p3 = -0.758397934778766047437
		p4 = 0.145996192886612446982
	)
	hx, lx := words(x)
	sign := uint32(hx) & 0x80000000
	hx &= 0x7fffffff
	if hx >= 0x7ff00000 || uint32(hx)|lx == 0 { // not finite, or 0
		return x
	}

	// A root to 5 bits.
	h := uint32(hx)/3 + b1
	if hx < 0x00100000 { // subnormal
		h = uint32(high(float64(x*0x1p54))&0x7fffffff)/3 + b2
	}
	t := fromHigh(int32(sign | h))

	// To 23 bits, rounded away from zero.
	r := float64((t * t) * (t / x))
	t = float64(t * ((p0 + float64(r*(p1+float64(r*p2)))) + float64(((r*r)*r)*(p3+float64(r*p4)))))
	t = math.Float64frombits((math.Float64bits(t) + 0x80000000) & 0xffffffffc0000000)

	// One step of Newton's method, to 53 bits.
	s := float64(t * t)
	r = x / s
	w := t + t
	r = (r - t) / (w + r)
	return t + float64(t*r)
}
