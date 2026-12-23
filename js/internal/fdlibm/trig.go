package fdlibm

import "math"

// Sin returns the sine of x.
func Sin(x float64) float64 {
	ix := high(x) & 0x7fffffff
	if ix <= 0x3fe921fb { // |x| ~< pi/4
		return kernelSin(x, 0, false)
	}
	if ix >= 0x7ff00000 {
		return math.NaN()
	}
	n, y0, y1 := remPio2(x)
	switch n & 3 {
	case 0:
		return kernelSin(y0, y1, true)
	case 1:
		return kernelCos(y0, y1)
	case 2:
		return -kernelSin(y0, y1, true)
	}
	return -kernelCos(y0, y1)
}

// Cos returns the cosine of x.
func Cos(x float64) float64 {
	ix := high(x) & 0x7fffffff
	if ix <= 0x3fe921fb { // |x| ~< pi/4
		return kernelCos(x, 0)
	}
	if ix >= 0x7ff00000 {
		return math.NaN()
	}
	n, y0, y1 := remPio2(x)
	switch n & 3 {
	case 0:
		return kernelCos(y0, y1)
	case 1:
		return -kernelSin(y0, y1, true)
	case 2:
		return -kernelCos(y0, y1)
	}
	return kernelSin(y0, y1, true)
}

// Tan returns the tangent of x.
func Tan(x float64) float64 {
	ix := high(x) & 0x7fffffff
	if ix <= 0x3fe921fb { // |x| ~< pi/4
		return kernelTan(x, 0, 1)
	}
	if ix >= 0x7ff00000 {
		return math.NaN()
	}
	n, y0, y1 := remPio2(x)
	return kernelTan(y0, y1, 1-(n&1)<<1)
}

// kernelSin returns sin(x+y) for |x| <= pi/4 and a tail y, if hasTail.
func kernelSin(x, y float64, hasTail bool) float64 {
	const (
		s1 = -1.66666666666666324348e-01
		s2 = 8.33333333332248946124e-03
		s3 = -1.98412698298579493134e-04
		s4 = 2.75573137070700676789e-06
		s5 = -2.50507602534068634195e-08
		s6 = 1.58969099521155010221e-10
	)
	if high(x)&0x7fffffff < 0x3e400000 { // |x| < 2**-27
		return x
	}
	z := float64(x * x)
	v := float64(z * x)
	r := s2 + float64(z*(s3+float64(z*(s4+float64(z*(s5+float64(z*s6)))))))
	if !hasTail {
		return x + float64(v*(s1+float64(z*r)))
	}
	return x - ((float64(z*(float64(0.5*y)-float64(v*r))) - y) - float64(v*s1))
}

// kernelCos returns cos(x+y) for |x| <= pi/4 and a tail y.
func kernelCos(x, y float64) float64 {
	const (
		c1 = 4.16666666666666019037e-02
		c2 = -1.38888888888741095749e-03
		c3 = 2.48015872894767294178e-05
		c4 = -2.75573143513906633035e-07
		c5 = 2.08757232129817482790e-09
		c6 = -1.13596475577881948265e-11
	)
	ix := high(x) & 0x7fffffff
	if ix < 0x3e400000 { // |x| < 2**-27
		return 1
	}
	z := float64(x * x)
	r := float64(z * (c1 + float64(z*(c2+float64(z*(c3+float64(z*(c4+float64(z*(c5+float64(z*c6)))))))))))
	if ix < 0x3fd33333 { // |x| < 0.3
		return 1 - (float64(0.5*z) - (float64(z*r) - float64(x*y)))
	}
	qx := 0.28125
	if ix <= 0x3fe90000 { // |x| <= 0.78125
		qx = fromHigh(ix - 0x00200000) // x/4
	}
	iz := float64(0.5*z) - qx
	a := 1 - qx
	return a - (iz - (float64(z*r) - float64(x*y)))
}

var tanT = [...]float64{
	3.33333333333334091986e-01, 1.33333333333201242699e-01, 5.39682539762260521377e-02,
	2.18694882948595424599e-02, 8.86323982359930005737e-03, 3.59207910759131235356e-03,
	1.45620945432529025516e-03, 5.88041240820264096874e-04, 2.46463134818469906812e-04,
	7.81794442939557092300e-05, 7.14072491382608190305e-05, -1.85586374855275456654e-05,
	2.59073051863633712884e-05,
}

// kernelTan returns tan(x+y) for |x| <= pi/4 and a tail y if iy is 1, and
// -1/tan(x+y) if it is -1.
func kernelTan(x, y float64, iy int32) float64 {
	const (
		pio4   = 7.85398163397448278999e-01
		pio4lo = 3.06161699786838301793e-17
	)
	hx := high(x)
	ix := hx & 0x7fffffff
	if ix < 0x3e300000 { // |x| < 2**-28
		if iy == 1 {
			return x
		}
		// -1 / (x+y), carefully
		w := x + y
		z := clearLow(w)
		v := y - (z - x)
		a := -1 / w
		t := clearLow(a)
		s := 1 + float64(t*z)
		return t + float64(a*(s+float64(t*v)))
	}
	if ix >= 0x3fe59428 { // |x| >= 0.6744
		if hx < 0 {
			x, y = -x, -y
		}
		z := pio4 - x
		w := pio4lo - y
		x, y = z+w, 0
	}
	t := &tanT
	z := float64(x * x)
	w := float64(z * z)
	r := t[1] + float64(w*(t[3]+float64(w*(t[5]+float64(w*(t[7]+float64(w*(t[9]+float64(w*t[11])))))))))
	v := float64(z * (t[2] + float64(w*(t[4]+float64(w*(t[6]+float64(w*(t[8]+float64(w*(t[10]+float64(w*t[12])))))))))))
	s := float64(z * x)
	r = y + float64(z*(float64(s*(r+v))+y))
	r += float64(t[0] * s)
	w = x + r
	if ix >= 0x3fe59428 {
		v = float64(iy)
		return float64(float64(1-(hx>>30)&2) * (v - float64(2*(x-(w*w/(w+v)-r)))))
	}
	if iy == 1 {
		return w
	}
	// -1 / (x+r), accurately
	z = clearLow(w)
	v = r - (z - x)
	a := -1 / w
	u := clearLow(a)
	s = 1 + float64(u*z)
	return u + float64(a*(s+float64(u*v)))
}

// npio2 has the high halves of n*pi/2.
var npio2 = [...]int32{
	0x3ff921fb, 0x400921fb, 0x4012d97c, 0x401921fb, 0x401f6a7a, 0x4022d97c, 0x4025fdbb, 0x402921fb,
	0x402c463a, 0x402f6a7a, 0x4031475c, 0x4032d97c, 0x40346b9c, 0x4035fdbb, 0x40378fdb, 0x403921fb,
	0x403ab41b, 0x403c463a, 0x403dd85a, 0x403f6a7a, 0x40407e4c, 0x4041475c, 0x4042106c, 0x4042d97c,
	0x4043a28c, 0x40446b9c, 0x404534ac, 0x4045fdbb, 0x4046c6cb, 0x40478fdb, 0x404858eb, 0x404921fb,
}

// remPio2 returns the remainder of a finite x and pi/2, |x| > pi/4, as
// y0+y1, and the last bits of the quotient.
func remPio2(x float64) (n int32, y0, y1 float64) {
	const (
		invpio2 = 6.36619772367581382433e-01 // 53 bits of 2/pi
		pio2_1  = 1.57079632673412561417e+00 // first 33 bits of pi/2
		pio2_1t = 6.07710050650619224932e-11 // pi/2 - pio2_1
		pio2_2  = 6.07710050630396597660e-11 // second 33 bits
		pio2_2t = 2.02226624879595063154e-21 // pi/2 - (pio2_1+pio2_2)
		pio2_3  = 2.02226624871116645580e-21 // third 33 bits
		pio2_3t = 8.47842766036889956997e-32 // pi/2 - (pio2_1+pio2_2+pio2_3)
	)
	hx, lx := words(x)
	ix := hx & 0x7fffffff
	if ix < 0x4002d97c { // |x| < 3pi/4: n is 1 or -1
		if hx > 0 {
			z := x - pio2_1
			if ix != 0x3ff921fb { // 33+53 bits of pi are enough
				y0 = z - pio2_1t
				return 1, y0, (z - y0) - pio2_1t
			}
			z -= pio2_2 // near pi/2, use 33+33+53 bits
			y0 = z - pio2_2t
			return 1, y0, (z - y0) - pio2_2t
		}
		z := x + pio2_1
		if ix != 0x3ff921fb {
			y0 = z + pio2_1t
			return -1, y0, (z - y0) + pio2_1t
		}
		z += pio2_2
		y0 = z + pio2_2t
		return -1, y0, (z - y0) + pio2_2t
	}
	if ix <= 0x413921fb { // |x| ~<= 2**19*(pi/2)
		t := math.Abs(x)
		n = int32(float64(t*invpio2) + 0.5)
		fn := float64(n)
		r := t - float64(fn*pio2_1)
		w := float64(fn * pio2_1t) // good to 85 bits
		y0 = r - w
		if n >= 32 || ix == npio2[n-1] { // there may be cancellation
			j := ix >> 20
			if j-high(y0)>>20&0x7ff > 16 { // good to 118 bits
				t = r
				w = float64(fn * pio2_2)
				r = t - w
				w = float64(fn*pio2_2t) - ((t - r) - w)
				y0 = r - w
				if j-high(y0)>>20&0x7ff > 49 { // 151 bits, enough for all
					t = r
					w = float64(fn * pio2_3)
					r = t - w
					w = float64(fn*pio2_3t) - ((t - r) - w)
					y0 = r - w
				}
			}
		}
		y1 = (r - y0) - w
	} else {
		// z = scalbn(|x|, ilogb(x)-23), in three pieces of 24 bits
		var tx [3]float64
		e0 := ix>>20 - 1046
		z := math.Float64frombits(uint64(uint32(ix-e0<<20))<<32 | uint64(lx))
		for i := range 2 {
			tx[i] = float64(int32(z))
			z = float64((z - tx[i]) * (1 << 24))
		}
		tx[2] = z
		nx := 3
		for tx[nx-1] == 0 {
			nx--
		}
		n, y0, y1 = kernelRemPio2(&tx, int(e0), nx)
	}
	if hx < 0 {
		return -n, -y0, -y1
	}
	return n, y0, y1
}

// twoOverPi has the bits of 2/pi, 24 in each.
var twoOverPi = [...]int32{
	0xa2f983, 0x6e4e44, 0x1529fc, 0x2757d1, 0xf534dd, 0xc0db62, 0x95993c, 0x439041, 0xfe5163, 0xabdebb, 0xc561b7,
	0x246e3a, 0x424dd2, 0xe00649, 0x2eea09, 0xd1921c, 0xfe1deb, 0x1cb129, 0xa73ee8, 0x8235f5, 0x2ebb44, 0x84e99c,
	0x7026b4, 0x5f7e41, 0x3991d6, 0x398353, 0x39f49c, 0x845f8b, 0xbdf928, 0x3b1ff8, 0x97ffde, 0x05980f, 0xef2f11,
	0x8b5a0a, 0x6d1f6d, 0x367ecf, 0x27cb09, 0xb74f46, 0x3f669e, 0x5fea2d, 0x7527ba, 0xc7ebe5, 0xf17b3d, 0x0739f7,
	0x8a5292, 0xea6bfb, 0x5fb11f, 0x8d5d08, 0x560330, 0x46fc7b, 0x6babf0, 0xcfbc20, 0x9af436, 0x1da9e3, 0x91615e,
	0xe61b08, 0x659985, 0x5f14a0, 0x68408d, 0xffd880, 0x4d7327, 0x310606, 0x1556ca, 0x73a8c9, 0x60e27b, 0xc08c6b,
}

// pio2Chunks is pi/2 in pieces of 24 bits.
var pio2Chunks = [...]float64{
	1.57079625129699707031e+00, 7.54978941586159635335e-08, 5.39030252995776476554e-15, 3.28200341580791294123e-22,
	1.27065575308067607349e-29, 1.22933308981111328932e-36, 2.73370053816464559624e-44, 2.16741683877804819444e-51,
}

// kernelRemPio2 is remPio2 for the positive number of the first nx pieces of
// x, whose exponent is e0. (It is __kernel_rem_pio2 with a prec of 2.)
func kernelRemPio2(x *[3]float64, e0, nx int) (n int32, y0, y1 float64) {
	const (
		jk     = 4 // the terms of 2/pi to begin with, less one
		two24  = 1 << 24
		twon24 = 1.0 / (1 << 24)
	)
	var (
		iq       [20]int32
		f, fq, q [20]float64
	)
	jx := nx - 1
	jv := max((e0-3)/24, 0)
	q0 := e0 - 24*(jv+1) // the exponent of q[0]

	for i := 0; i <= jx+jk; i++ {
		if j := jv - jx + i; j >= 0 {
			f[i] = float64(twoOverPi[j])
		}
	}
	for i := 0; i <= jk; i++ {
		fw := 0.0
		for j := 0; j <= jx; j++ {
			fw += float64(x[j] * f[jx+i-j])
		}
		q[i] = fw
	}

	jz := jk
	var z float64
	var ih int32 // > 0 if q is >= 0.5
	for {
		// Distill q into iq, in reverse.
		z = q[jz]
		for i, j := 0, jz; j > 0; i, j = i+1, j-1 {
			fw := float64(int32(twon24 * z))
			iq[i] = int32(z - float64(two24*fw))
			z = q[j-1] + fw
		}

		// Compute n.
		z = float64(z * exp2(int32(q0)))
		z -= float64(8 * math.Floor(float64(z*0.125)))
		n = int32(z)
		z -= float64(n)
		ih = 0
		if q0 > 0 { // iq[jz-1] has bits of n
			i := iq[jz-1] >> (24 - q0)
			n += i
			iq[jz-1] -= i << (24 - q0)
			ih = iq[jz-1] >> (23 - q0)
		} else if q0 == 0 {
			ih = iq[jz-1] >> 23
		} else if z >= 0.5 {
			ih = 2
		}

		if ih > 0 { // q > 0.5: compute 1-q
			n++
			carry := false
			for i := 0; i < jz; i++ {
				if carry {
					iq[i] = 0xffffff - iq[i]
				} else if iq[i] != 0 {
					carry = true
					iq[i] = 0x1000000 - iq[i]
				}
			}
			switch q0 {
			case 1:
				iq[jz-1] &= 0x7fffff
			case 2:
				iq[jz-1] &= 0x3fffff
			}
			if ih == 2 {
				z = 1 - z
				if carry {
					z -= exp2(int32(q0))
				}
			}
		}

		// Go on with more terms if all bits have cancelled.
		if z != 0 {
			break
		}
		var j int32
		for i := jz - 1; i >= jk; i-- {
			j |= iq[i]
		}
		if j != 0 {
			break
		}
		k := 1
		for jk >= k && iq[jk-k] == 0 {
			k++
		}
		for i := jz + 1; i <= jz+k; i++ {
			f[jx+i] = float64(twoOverPi[jv+i])
			fw := 0.0
			for j := 0; j <= jx; j++ {
				fw += float64(x[j] * f[jx+i-j])
			}
			q[i] = fw
		}
		jz += k
	}

	if z == 0 { // chop off terms that are zero
		jz--
		q0 -= 24
		for iq[jz] == 0 {
			jz--
			q0 -= 24
		}
	} else { // break z into 24 bits if necessary
		z = float64(z * exp2(int32(-q0)))
		if z >= two24 {
			fw := float64(int32(twon24 * z))
			iq[jz] = int32(z - float64(two24*fw))
			jz++
			q0 += 24
			iq[jz] = int32(fw)
		} else {
			iq[jz] = int32(z)
		}
	}

	// Convert the integer pieces to floating point.
	fw := exp2(int32(q0))
	for i := jz; i >= 0; i-- {
		q[i] = float64(fw * float64(iq[i]))
		fw = float64(fw * twon24)
	}

	// Multiply by pi/2, and add up the products.
	for i := jz; i >= 0; i-- {
		fw := 0.0
		for k := 0; k <= jk && k <= jz-i; k++ {
			fw += float64(pio2Chunks[k] * q[i+k])
		}
		fq[jz-i] = fw
	}
	for i := jz; i >= 0; i-- {
		y0 += fq[i]
	}
	y1 = fq[0] - y0
	for i := 1; i <= jz; i++ {
		y1 += fq[i]
	}
	if ih != 0 {
		y0, y1 = -y0, -y1
	}
	return n & 7, y0, y1
}
