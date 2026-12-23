package soft

import "math"

// The functions shaders call most, for 32-bit floats: accurate to about
// their last bit or two, as those of GPUs are, and several times faster
// than package math's.

// exp2 is 2 to the x: 2^i · 2^f by a polynomial for f in [-0.5, 0.5].
func exp2(x float32) float32 {
	if !(x > -126) {
		if x != x {
			return x
		}
		return 0 // (denormals are flushed)
	}
	if x >= 128 {
		return float32(math.Inf(1))
	}
	i := int32(x + 127.5) // rounds x+127, as it is positive
	f := x - float32(i-127)
	p := float32(1.5403530e-4)
	p = p*f + 1.3333558e-3
	p = p*f + 9.6181291e-3
	p = p*f + 5.5504109e-2
	p = p*f + 2.4022651e-1
	p = p*f + 6.9314718e-1
	p = p*f + 1
	if i <= 0 { // rounded below the smallest exponent
		return p * math.Float32frombits(1<<23) * 0.5
	}
	if i >= 255 {
		return p * math.Float32frombits(254<<23) * 2
	}
	return p * math.Float32frombits(uint32(i)<<23)
}

// log2 splits x into 2^e · m, m near 1, and takes log2(m) from the series
// of atanh.
func log2(x float32) float32 {
	b := math.Float32bits(x)
	if b-0x00800000 >= 0x7f000000 { // 0, a denormal, negative, infinite or NaN
		switch {
		case x != x || x < 0:
			return float32(math.NaN())
		case b<<1 < 0x01000000:
			return float32(math.Inf(-1))
		}
		return x
	}
	e := int32(b-0x3f3504f3) >> 23 // m is in [sqrt(1/2), sqrt(2))
	m := math.Float32frombits(b - uint32(e)<<23)
	s := (m - 1) / (m + 1)
	q := s * s
	p := float32(0.32508614)
	p = p*q + 0.41127193
	p = p*q + 0.57709641
	p = p*q + 0.96179659
	p = p*q + 2.8853900
	return p*s + float32(e)
}

func pow(x, y float32) float32 {
	switch {
	case y == 0:
		return 1
	case x == 0:
		if y > 0 {
			return 0
		}
		return float32(math.Inf(1))
	case x < 0:
		return float32(math.NaN()) // undefined in the language; what GPUs give
	}
	return exp2(log2(x) * y)
}

const (
	twoOverPi = 2 / math.Pi
	piHi      = 1.5703125 // π/2 in three parts
	piMid     = 4.83751296997e-4
	piLo      = 7.54978995489e-8
)

// sin and cos reduce to [-π/4, π/4] and a quadrant.
func reduce(x float32) (r float32, q int32) {
	k := x * twoOverPi
	if k >= 0 {
		q = int32(k + 0.5)
	} else {
		q = int32(k - 0.5)
	}
	n := float32(q)
	return x - n*piHi - n*piMid - n*piLo, q
}

func sinPoly(r float32) float32 {
	z := r * r
	return ((-1.9515295891e-4*z+8.3321608736e-3)*z-1.6666654611e-1)*z*r + r
}

func cosPoly(r float32) float32 {
	z := r * r
	return ((2.443315711809948e-5*z-1.388731625493765e-3)*z+4.166664568298827e-2)*z*z - 0.5*z + 1
}

func sin(x float32) float32 {
	if !(x > -8192 && x < 8192) {
		return float32(math.Sin(float64(x)))
	}
	r, q := reduce(x)
	var v float32
	if q&1 == 0 {
		v = sinPoly(r)
	} else {
		v = cosPoly(r)
	}
	if q&2 != 0 {
		return -v
	}
	return v
}

func cos(x float32) float32 {
	if !(x > -8192 && x < 8192) {
		return float32(math.Cos(float64(x)))
	}
	r, q := reduce(x)
	var v float32
	if q&1 == 0 {
		v = cosPoly(r)
	} else {
		v = sinPoly(r)
	}
	if (q+1)&2 != 0 {
		return -v
	}
	return v
}
