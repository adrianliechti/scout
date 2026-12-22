package avif

import (
	"math"
	"math/bits"
	"slices"
	"sync"
)

// AV1 §7.13. Transforms run on several columns (or rows) at once. t is an
// array of vectors, stride apart, one for each frequency or sample; lanes
// is how many of each vector's numbers to transform.

// transform is one of a block's in one plane, whose nonzero coefficients
// are in its first rows and cols.
type transform struct {
	plane, w, h, typ int
	rows, cols       int
	single           bool // only the first one is
}

const (
	kindDCT = iota
	kindADST
	kindFlip // an ADST whose output runs backwards
	kindIdentity
)

// kinds are the transforms of a type's columns and rows.
var kinds = [16][2]int{
	{kindDCT, kindDCT}, {kindADST, kindDCT}, {kindDCT, kindADST}, {kindADST, kindADST},
	{kindFlip, kindDCT}, {kindDCT, kindFlip}, {kindFlip, kindFlip}, {kindADST, kindFlip}, {kindFlip, kindADST},
	{kindIdentity, kindIdentity}, {kindDCT, kindIdentity}, {kindIdentity, kindDCT}, {kindADST, kindIdentity},
	{kindIdentity, kindADST}, {kindFlip, kindIdentity}, {kindIdentity, kindFlip},
}

// A program is a transform of a certain size as a list of rotations and
// butterflies. Each rounds independently, so combining rotations changes
// the decoded image.
type program struct {
	once    sync.Once
	n, kind int
	ops     []op
	out     []uint8 // the vector that has each sample
	negate  uint64  // the samples that change their sign
}

// An op works on the vectors a and b: with x and y the numbers in them, it
// is a rotation (p*x + q*y, r*x + s*y), or a butterfly (x + y, x - y) if
// these are 0.
type op struct {
	a, b       uint8
	p, q, r, s int16
}

var programs [4][5]program

// programOf gives the transform of n numbers.
func programOf(kind, n int) *program {
	p := &programs[kind][log2(n)-2]
	p.once.Do(func() {
		p.n, p.kind = n, kind
		p.out = make([]uint8, n)
		for i := range p.out {
			p.out[i] = uint8(i)
		}
		// The steps expect the frequencies in another order. Name the
		// vectors after the frequency that is in them at first instead.
		name := slices.Clone(p.out)
		switch {
		case kind == kindDCT:
			for i := range name {
				name[i] = uint8(reverse(i, n))
			}
			p.dct()
		case kind != kindIdentity && n > 4:
			for i := 0; i < n; i += 2 {
				name[i], name[i+1] = uint8(n-1-i), uint8(i)
			}
			p.adst()
		}
		for i := range p.ops {
			o := &p.ops[i]
			o.a, o.b = name[o.a], name[o.b]
		}
		for i, v := range p.out {
			p.out[i] = name[v]
		}
		if kind == kindFlip {
			slices.Reverse(p.out)
			p.negate = bits.Reverse64(p.negate) >> (64 - n)
		}
	})
	return p
}

// rotate turns the vectors a and b by angle, in 1/256ths of a circle, and
// swaps them with flip.
func (p *program) rotate(a, b, angle int, flip bool) {
	cosine := func(i int) int16 { return int16(math.Round(4096 * math.Cos(float64(i)*math.Pi/128))) }
	c, s := cosine(angle), cosine(angle-64)
	o := op{uint8(a), uint8(b), c, -s, s, c}
	if flip {
		o.p, o.q, o.r, o.s = o.r, o.s, o.p, o.q
	}
	p.ops = append(p.ops, o)
}

func (p *program) butterfly(a, b int) {
	p.ops = append(p.ops, op{a: uint8(a), b: uint8(b)})
}

func reverse(x, n int) int { return int(bits.Reverse8(byte(x))) >> (8 - log2(n)) }

func (p *program) dct() {
	p.rotate(0, 1, 32, true)
	// Each doubling transforms the odd frequencies and then combines
	// them with the already transformed even half.
	for n := 4; n <= p.n; n *= 2 {
		for i := range n / 4 {
			p.rotate(n/2+i, n-1-i, 64-(1+4*reverse(i, n/4))*64/n, false)
		}
		for k := 2; k <= n/4; k *= 2 {
			for i := range n / (2 * k) {
				for j := range k / 2 {
					a, b := n/2+i*k+j, n/2+(i+1)*k-1-j
					if i%2 != 0 {
						a, b = b, a
					}
					p.butterfly(a, b)
				}
			}
			for i := range max(1, n/(8*k)) {
				start := n/2 + k/2 + 2*k*i
				angle := 32
				if k < n/4 {
					angle = 64 - (1+4*reverse(i, n/(8*k)))*128*k/n
				}
				for j := range min(k, n/8) {
					p.rotate(n-1-(start-n/2)-j, start+j, angle+64*(j/(k/2)), true)
				}
			}
		}
		for i := range n / 2 {
			p.butterfly(i, n-1-i)
		}
	}
}

func (p *program) adst() {
	n := p.n
	for i := 0; i < n; i += 2 {
		p.rotate(i, i+1, 64-(1+2*i)*32/n, true)
	}
	if n == 16 {
		for i := range 8 {
			p.butterfly(i, i+8)
		}
		for i := range 2 {
			p.rotate(8+2*i, 9+2*i, 56-32*i, true)
			p.rotate(13+2*i, 12+2*i, 8+32*i, true)
		}
	}
	for j := 0; j < n; j += 8 {
		for i := range 4 {
			p.butterfly(j+i, j+i+4)
		}
		p.rotate(j+4, j+5, 48, true)
		p.rotate(j+7, j+6, 16, true)
	}
	for j := 0; j < n; j += 4 {
		p.butterfly(j, j+2)
		p.butterfly(j+1, j+3)
		p.rotate(j+2, j+3, 32, true)
	}
	for i := range n {
		p.out[i] = uint8(reverse(i^(i>>1), n))
		p.negate |= uint64(i&1) << i
	}
}

// run transforms the vectors, whose numbers it keeps within limit.
func (p *program) run(t []int32, stride, lanes int, limit int32) {
	if len(p.ops) == 0 {
		if p.kind == kindIdentity {
			scale := int([...]int32{5793, 8192, 11586, 16384}[log2(p.n)-2])
			for i := range p.n {
				v := t[i*stride:][:lanes]
				for j, x := range v {
					v[j] = int32((scale*int(x) + 2048) >> 12)
				}
			}
			return
		}
		v0, v1, v2, v3 := t[:lanes], t[stride:][:lanes], t[2*stride:][:lanes], t[3*stride:][:lanes]
		for i := range v0 {
			a, b, c, d := int(v0[i]), int(v1[i]), int(v2[i]), int(v3[i])
			x, y, z := 1321*a+3803*c+2482*d, 2482*a-1321*c-3803*d, 3344*b
			v0[i], v1[i] = int32((x+z+2048)>>12), int32((y+z+2048)>>12)
			v2[i], v3[i] = int32((3344*(a-c+d)+2048)>>12), int32((x+y-z+2048)>>12)
		}
		return
	}
	for i := range p.ops {
		o := &p.ops[i]
		a := t[int(o.a)*stride:][:lanes]
		b := t[int(o.b)*stride:][:len(a)]
		if o.p|o.q == 0 {
			for j, x := range a {
				y := b[j]
				a[j], b[j] = max(-limit, min(limit-1, x+y)), max(-limit, min(limit-1, x-y))
			}
			continue
		}
		p, q, r, s := int(o.p), int(o.q), int(o.r), int(o.s)
		for j, x := range a {
			x, y := int(x), int(b[j])
			a[j], b[j] = int32((p*x+q*y+2048)>>12), int32((r*x+s*y+2048)>>12)
		}
	}
}

// hadamard is the transform of lossless blocks.
func hadamard(t []int32, stride int) {
	for i := range 4 {
		v0, v1, v2, v3 := t[i], t[stride+i], t[2*stride+i], t[3*stride+i]
		a, d := v0+v1, v2-v3
		e := (a - d) >> 1
		b, c := e-v3, e-v1
		t[i], t[stride+i], t[2*stride+i], t[3*stride+i] = a-b, b, c, d+c
	}
}

// reconstruct adds the transform of f.coeff, which has a column after the
// other, to the samples at x, y.
func (f *frame) reconstruct(t *transform, x, y int) {
	w, h := t.w, t.h
	pl := &f.planes[t.plane]
	limit := int32(1)<<f.depth - 1
	rowShift, colShift := min(2, log2(min(w, h))-2), 4
	if max(w, h) == 4*min(w, h) {
		rowShift = min(2, rowShift+1)
	}
	if min(w, h) >= 16 && max(w, h) == 2*min(w, h) {
		rowShift = 1
	}
	round := int32(1) << rowShift >> 1
	if t.typ == dct && t.single && !f.lossless { // (all samples change the same)
		v := int(f.coeff[0])*2896 + 2048
		v = max(-32768, min(32767, (v>>12+int(round))>>rowShift))
		d := int32((v*2896+2048)>>12+8) >> 4
		if d == 0 {
			return
		}
		for j := range h {
			row := pl.pix[(y+j)*pl.stride+x:][:w]
			for i, v := range row {
				row[i] = sample(max(0, min(limit, int32(v)+d)))
			}
		}
		return
	}
	in, stride, out := f.coeff[:], min(h, 32), f.output[:w*h]
	clear(out)
	if f.lossless {
		for i := range in[:16] {
			in[i] >>= 2
		}
		hadamard(in, 4)
		for i := range 16 {
			out[i&3*4+i>>2] = in[i]
		}
		hadamard(out, 4)
		for j := range 4 {
			row := pl.pix[(y+j)*pl.stride+x:][:4]
			for i, v := range row {
				row[i] = sample(max(0, min(limit, int32(v)+out[j*4+i])))
			}
		}
		return
	}
	cols, rows := programOf(kinds[t.typ][0], h), programOf(kinds[t.typ][1], w)
	n, limit16 := t.rows, int32(1)<<15
	rows.run(in, stride, n, 1<<(7+f.depth))
	for i, k := range rows.out {
		v, neg := in[int(k)*stride:][:n], int32(rows.negate>>i&1)
		for j, v := range v {
			out[j*w+i] = max(-limit16, min(limit16-1, ((v^-neg)+neg+round)>>rowShift))
		}
	}
	cols.run(out, w, w, limit16)
	round = 1 << colShift >> 1
	for j, k := range cols.out {
		v, neg := out[int(k)*w:][:w], int32(cols.negate>>j&1)
		row := pl.pix[(y+j)*pl.stride+x:][:len(v)]
		for i, v := range v {
			row[i] = sample(max(0, min(limit, int32(row[i])+((v^-neg)+neg+round)>>colShift)))
		}
	}
}
