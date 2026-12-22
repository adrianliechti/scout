package avif

import (
	"cmp"
	"sync"
)

// The transform types, by the transform of the columns and that of the
// rows; the last seven leave one or both as they are.
const (
	dct = iota
	adstDCT
	dctADST
	adstADST
	flipDCT
	dctFlip
	flipFlip
	adstFlip
	flipADST
	identity
	vertical
	horizontal
	verticalADST
	horizontalADST
	verticalFlip
	horizontalFlip
)

func (f *frame) txType(b *block, p, w, h int) int {
	if f.lossless || max(w, h) >= 32 {
		return dct
	}
	if p != 0 {
		return [...]int{dct, adstDCT, dctADST, dct, adstADST, adstDCT, dctADST, dctADST, adstDCT, adstADST, adstDCT, dctADST, adstADST, dct}[b.mode[1]]
	}
	mode := b.mode[0]
	if b.filter > 0 {
		mode = [...]int{0, 1, 2, 6, 0}[b.filter-1]
	}
	if f.segments[b.segment].index == 0 {
		return dct
	}
	i := log2(min(w, h)) - 2
	if f.reducedTx || i == 2 {
		return [...]int{identity, dct, adstADST, adstDCT, dctADST}[f.symbol(f.m.intraTxTypeSet2[i][mode][:])]
	}
	return [...]int{identity, dct, vertical, horizontal, adstADST, adstDCT, dctADST}[f.symbol(f.m.intraTxTypeSet1[i][mode][:])]
}

// A step is one coefficient of a scan: where it is and what its position
// says about its context (AV1 §8.3.2).
type step struct {
	x, y     uint8
	at       uint16 // its index in frame.levels
	base, br uint8
}

const levelStride = 32 + 4 // (contexts read up to four coefficients further)

// scan is the order of a transform's coefficients, by its size and class.
type scan struct {
	once  sync.Once
	steps []step
}

var scans [5][5][3]scan

// scanOf gives the coefficients of a transform of w by h. Default scans run
// along diagonals, and only those of square transforms alternate direction.
// One-dimensional transforms use row or column order.
func scanOf(w, h, class int) []step {
	s := &scans[log2(w)-2][log2(h)-2][class]
	s.once.Do(func() {
		shape := cmp.Compare(w, h)
		w, h := min(w, 32), min(h, 32)
		s.steps = make([]step, 0, w*h)
		add := func(x, y int) {
			c := step{x: uint8(x), y: uint8(y), at: uint16(y*levelStride + x)}
			near := x < 2 && y < 2
			switch {
			case class != 0:
				pos := x
				if class == 2 {
					pos = y
				}
				c.base, near = uint8(26+5*min(2, pos)), pos == 0
			case x+y == 0:
			case shape < 0 && y < 2:
				c.base = 11
			case shape > 0 && x < 2:
				c.base = 16
			case x+y < 2:
				c.base = 1
			case x+y < 4:
				c.base = 6
			default:
				c.base = 21
			}
			if x+y != 0 {
				c.br = uint8(7 + 7*btoi(!near))
			}
			s.steps = append(s.steps, c)
		}
		switch class {
		case 0:
			for d := range w + h - 1 {
				lo, hi := max(0, d-w+1), min(h-1, d)
				for k := lo; k <= hi; k++ {
					y := k
					if w > h || w == h && d%2 == 0 {
						y = lo + hi - k
					}
					add(d-y, y)
				}
			}
		case 1:
			for k := range w * h {
				add(k/h, k%h)
			}
		case 2:
			for k := range w * h {
				add(k%w, k/w)
			}
		}
	})
	return s.steps
}

func (f *frame) eob(size, plane, class, ctx int) int {
	var c []uint16
	u := min(class, 1)
	switch size {
	case 4:
		c = f.c.eobPt16[plane][u][:]
	case 5:
		c = f.c.eobPt32[plane][u][:]
	case 6:
		c = f.c.eobPt64[plane][u][:]
	case 7:
		c = f.c.eobPt128[plane][u][:]
	case 8:
		c = f.c.eobPt256[plane][u][:]
	case 9:
		c = f.c.eobPt512[plane][:]
	case 10:
		c = f.c.eobPt1024[plane][:]
	}
	pt := f.symbol(c)
	if pt < 2 {
		return pt + 1
	}
	n := pt - 2
	msb := f.symbol(f.c.eobExtra[ctx][plane][n][:])
	return 1 + ((2 + msb) << n) + f.literal(n)
}

func skipContext(luma, single bool, a, l int) int {
	if !luma {
		return 7 + 3*btoi(!single) + btoi(a > 0) + btoi(l > 0)
	}
	switch {
	case single:
		return 0
	case a+l == 0:
		return 1
	case min(a, l) == 0:
		return 2 + btoi(max(a, l) > 3)
	default:
		return 4 + btoi(a > 3) + btoi(l > 3)
	}
}

// coefficients reads those of a transform into t, scaled. Each depends on
// the magnitudes of those to its right and below, which come first in the
// reverse scan order.
func (f *frame) coefficients(t *transform, ctx, sign int) context {
	class := 0
	if t.typ > identity {
		class = 2 - t.typ&1
	}
	scan := scanOf(t.w, t.h, class)
	size, plane := len(scan), min(1, t.plane)
	n := f.eob(log2(size), plane, class, ctx)
	levels := f.levels[:]
	// The three neighbors that the contexts use besides the next ones.
	c, d, e := levelStride+1, 2, 2*levelStride
	switch class {
	case 1:
		c, d, e = 2, 3, 4
	case 2:
		c, d, e = 2*levelStride, 3*levelStride, 4*levelStride
	}
	base, br := &f.c.coeffBase[ctx][plane], &f.c.coeffBr[min(ctx, 3)][plane]
	v := 1 + f.symbol(f.c.coeffBaseEob[ctx][plane][btoi(n > 1)+btoi(n-1 > size/8)+btoi(n-1 > size/4)][:])
	for j := n - 1; ; {
		s := &scan[j]
		near := levels[s.at:][:4*levelStride+1]
		near1, near2, near3 := int(near[1]), int(near[levelStride]), int(near[c])
		if j != n-1 {
			i := int(s.base)
			if i != 0 {
				i += min(4, (min(near1, 3)+min(near2, 3)+min(near3, 3)+min(int(near[d]), 3)+min(int(near[e]), 3)+1)>>1)
			}
			v = f.symbol(base[i][:])
		}
		if v == 3 {
			cdf := br[min(6, (near1+near2+near3+1)>>1)+int(s.br)][:]
			for range 4 {
				inc := f.symbol(cdf)
				v += inc
				if inc < 3 {
					break
				}
			}
		}
		near[0] = uint8(v)
		if j--; j < 0 {
			break
		}
	}

	var out context
	ac, dc := f.ac[t.plane], f.dc[t.plane]
	limit := 1 << (7 + f.depth)
	matrix := f.quantMatrix(t.typ, t.plane, t.w, t.h)
	// Transforms with a 64-point axis code only its first 32 frequencies.
	shift := btoi(t.w*t.h > 256) + btoi(t.w*t.h > 1024)
	oblong := max(t.w, t.h) == 2*min(t.w, t.h)
	w, h := min(t.w, 32), min(t.h, 32)
	area := f.coeff[:t.w*h]
	clear(area)
	t.single = n == 1
	for j := range scan[:n] {
		s := &scan[j]
		v := int(levels[s.at])
		if v == 0 {
			continue
		}
		levels[s.at] = 0
		scale, neg := ac, 0
		if s.x|s.y == 0 {
			scale = dc
			neg = f.symbol(f.c.dcSign[plane][btoi(sign < 0)+2*btoi(sign > 0)][:])
			out.sign = 1 - 2*neg
		} else {
			neg = f.bit()
		}
		if v == 15 {
			k := 0
			for f.bit() == 0 {
				k++
				if k > 20 {
					panic(invalid)
				}
			}
			v = (14 + (1 << k) + f.literal(k)) & 0xfffff
		}
		out.level = min(63, out.level+v)
		if matrix != "" {
			scale = (scale*int(matrix[int(s.y)*w+int(s.x)]) + 16) >> 5
		}
		v = (v * scale & 0xffffff) >> shift
		if v = min(v, limit-1+neg); neg != 0 {
			v = -v
		}
		if oblong {
			v = (2896*v + 2048) >> 12
		}
		t.cols, t.rows = max(t.cols, int(s.x)+1), max(t.rows, int(s.y)+1)
		area[int(s.x)*h+int(s.y)] = int32(v)
	}
	return out
}

func (f *frame) setTypes(x, y, w, h, typ int) {
	stride := f.planes[0].w / 4
	for j := y / 4; j < min(y+h, f.planes[0].h)/4; j++ {
		for i := x / 4; i < min(x+w, f.planes[0].w)/4; i++ {
			f.types[j*stride+i] = uint8(typ)
		}
	}
}

func (f *frame) decodeTransform(b *block, p, x, y, w, h, bw, bh int) {
	pl := &f.planes[p]
	top, left := pl.top[x/4:(x+w)/4], pl.left[y/4:(y+h)/4]
	var c context
	if len(b.palette[p]) == 0 && !b.copied {
		f.predict(b, p, x, y, w, h)
	}
	if !b.skip {
		a, l, sign := 0, 0, 0
		for _, v := range top[:min(len(top), (pl.w-x)/4)] {
			a = max(a, v.level)
			sign += v.sign
		}
		for _, v := range left[:min(len(left), (pl.h-y)/4)] {
			l = max(l, v.level)
			sign += v.sign
		}
		ctx := (log2(w*h) - 3) / 2
		sc := skipContext(p == 0, w == bw && h == bh, a, l)
		if f.symbol(f.c.txbSkip[ctx][sc][:]) == 0 {
			typ := dct
			if b.copied {
				if typ = f.copyTxType(b, p, x, y, w, h); p == 0 && typ != dct {
					f.setTypes(x, y, w, h, typ)
				}
			} else {
				typ = f.txType(b, p, w, h)
			}
			t := transform{plane: p, w: w, h: h, typ: typ}
			c = f.coefficients(&t, ctx, sign)
			f.reconstruct(&t, x, y)
		}
	}
	for i := range top {
		top[i] = c
	}
	for i := range left {
		left[i] = c
	}
	if p == 0 {
		f.lumaW, f.lumaH = x+w, y+h
	}
	info := txInfo{uint8(w), uint8(h), uint8(b.mode[min(1, p)]), uint8(b.segment), b.level[p], b.skip}
	for j := y; j < min(y+h, pl.h); j += 4 {
		for i := x; i < min(x+w, pl.w); i += 4 {
			pl.blocks[j/4*(pl.w/4)+i/4] = info
		}
	}
}
