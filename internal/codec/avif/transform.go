package avif

import (
	"math"
	"math/bits"
)

// AV1 §7.13. All rotations use the same Q12 cosine table. Each stage
// rounds independently, so combining rotations changes the decoded image.
var cosine [256]int

func init() {
	for i := range cosine {
		cosine[i] = int(math.Round(4096 * math.Cos(float64(i)*math.Pi/128)))
	}
}

func rotate(t []int, a, b, angle int, flip bool) {
	c, s := cosine[angle&255], cosine[(angle-64)&255]
	x, y := t[a], t[b]
	if flip {
		a, b = b, a
	}
	t[a], t[b] = (c*x-s*y+2048)>>12, (s*x+c*y+2048)>>12
}

func clampSigned(x, limit int) int { return min(limit-1, max(-limit, x)) }

func butterfly(t []int, limit, a, b int) {
	t[a], t[b] = clampSigned(t[a]+t[b], limit), clampSigned(t[a]-t[b], limit)
}

func reverse(x, n int) int { return int(bits.Reverse8(byte(x))) >> (8 - log2(n)) }

func inverseDCT(t []int, limit int) {
	for i := range t {
		j := reverse(i, len(t))
		if i < j {
			t[i], t[j] = t[j], t[i]
		}
	}
	rotate(t, 0, 1, 32, true)
	// Each doubling transforms the odd frequencies and then combines
	// them with the already transformed even half.
	for n := 4; n <= len(t); n *= 2 {
		for i := range n / 4 {
			rotate(t, n/2+i, n-1-i, 64-(1+4*reverse(i, n/4))*64/n, false)
		}
		for k := 2; k <= n/4; k *= 2 {
			for i := range n / (2 * k) {
				for j := range k / 2 {
					a, b := n/2+i*k+j, n/2+(i+1)*k-1-j
					if i%2 != 0 {
						a, b = b, a
					}
					butterfly(t, limit, a, b)
				}
			}
			for i := range max(1, n/(8*k)) {
				start := n/2 + k/2 + 2*k*i
				angle := 32
				if k < n/4 {
					angle = 64 - (1+4*reverse(i, n/(8*k)))*128*k/n
				}
				for j := range min(k, n/8) {
					rotate(t, n-1-(start-n/2)-j, start+j, angle+64*(j/(k/2)), true)
				}
			}
		}
		for i := range n / 2 {
			butterfly(t, limit, i, n-1-i)
		}
	}
}

func inverseADST(t []int, limit int) {
	n := len(t)
	if n == 4 {
		a, b, c, d := t[0], t[1], t[2], t[3]
		x, y, z := 1321*a+3803*c+2482*d, 2482*a-1321*c-3803*d, 3344*b
		t[0], t[1] = (x+z+2048)>>12, (y+z+2048)>>12
		t[2], t[3] = (3344*(a-c+d)+2048)>>12, (x+y-z+2048)>>12
		return
	}
	var tmp [16]int
	copy(tmp[:], t)
	for i := 0; i < n; i += 2 {
		t[i], t[i+1] = tmp[n-1-i], tmp[i]
		rotate(t, i, i+1, 64-(1+2*i)*32/n, true)
	}
	if n == 16 {
		for i := range 8 {
			butterfly(t, limit, i, i+8)
		}
		for i := range 2 {
			rotate(t, 8+2*i, 9+2*i, 56-32*i, true)
			rotate(t, 13+2*i, 12+2*i, 8+32*i, true)
		}
	}
	for j := 0; j < n; j += 8 {
		for i := range 4 {
			butterfly(t, limit, j+i, j+i+4)
		}
		rotate(t, j+4, j+5, 48, true)
		rotate(t, j+7, j+6, 16, true)
	}
	for j := 0; j < n; j += 4 {
		butterfly(t, limit, j, j+2)
		butterfly(t, limit, j+1, j+3)
		rotate(t, j+2, j+3, 32, true)
	}
	copy(tmp[:], t)
	for i := range t {
		t[i] = tmp[reverse(i^(i>>1), n)]
		if i%2 != 0 {
			t[i] = -t[i]
		}
	}
}

func inverse(t []int, typ, limit int, row, lossless bool) {
	if lossless {
		if row {
			for i := range t {
				t[i] >>= 2
			}
		}
		a, d := t[0]+t[1], t[2]-t[3]
		e := (a - d) >> 1
		b, c := e-t[3], e-t[1]
		t[0], t[1], t[2], t[3] = a-b, b, c, d+c
	} else if typ == identity || row && typ == vertical || !row && typ == horizontal {
		scale := [...]int{5793, 8192, 11586, 16384}[log2(len(t))-2]
		for i := range t {
			t[i] = (scale*t[i] + 2048) >> 12
		}
	} else if typ == adstADST || row && typ == dctADST || !row && typ == adstDCT {
		inverseADST(t, limit)
	} else {
		inverseDCT(t, limit)
	}
}

func (f *frame) reconstruct(q []int, typ, p, x, y, w, h int) {
	var coeff [64 * 64]int
	rowLimit := 1 << (7 + f.depth)
	matrix := f.quantMatrix(typ, p, w, h)
	// Transforms with a 64-point axis code only its first 32 frequencies.
	shift := btoi(w*h > 256) + btoi(w*h > 1024)
	rowShift, colShift := min(2, log2(min(w, h))-2), 4
	if max(w, h) == 4*min(w, h) {
		rowShift = 2
	}
	if min(w, h) >= 16 && max(w, h) == 2*min(w, h) {
		rowShift = 1
	}
	if f.lossless {
		rowShift, colShift = 0, 0
	}
	for j := range min(32, h) {
		row := coeff[j*w : (j+1)*w]
		for i := range min(32, w) {
			idx := j*min(w, 32) + i
			v := q[idx]
			if v == 0 {
				continue
			}
			scale := f.ac[p]
			if idx == 0 {
				scale = f.dc[p]
			}
			if matrix != "" {
				scale = (scale*int(matrix[idx]) + 16) >> 5
			}
			u := int(((uint64(abs(v)) * uint64(scale)) & 0xffffff) >> shift)
			if v < 0 {
				u = -u
			}
			u = clampSigned(u, rowLimit)
			if max(w, h) == 2*min(w, h) {
				u = (2896*u + 2048) >> 12
			}
			row[i] = u
		}
		inverse(row, typ, rowLimit, true, f.lossless)
		for i, v := range row {
			row[i] = clampSigned((v+((1<<rowShift)>>1))>>rowShift, 32768)
		}
	}
	pl := &f.planes[p]
	var col [64]int
	for i := range w {
		for j := range h {
			col[j] = coeff[j*w+i]
		}
		inverse(col[:h], typ, 32768, false, f.lossless)
		for j := range h {
			k := (y+j)*pl.stride + x + i
			pl.pix[k] = clipSample(int(pl.pix[k])+((col[j]+((1<<colShift)>>1))>>colShift), f.depth)
		}
	}
}
