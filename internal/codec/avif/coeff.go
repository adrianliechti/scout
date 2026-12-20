package avif

const (
	dct = iota
	adstDCT
	dctADST
	adstADST
	identity
	vertical
	horizontal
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
	i := log2(min(w, h)) - 2
	if f.reducedTx || i == 2 {
		return [...]int{identity, dct, adstADST, adstDCT, dctADST}[f.symbol(f.m.intraTxTypeSet2[i][mode][:])]
	}
	return [...]int{identity, dct, vertical, horizontal, adstADST, adstDCT, dctADST}[f.symbol(f.m.intraTxTypeSet1[i][mode][:])]
}

// Default scans run along diagonals. Only square transforms alternate
// direction. One-dimensional transforms use row or column order.
var scans [4][4][3][]int

func init() {
	for i := range scans {
		for j := range scans[i] {
			w, h := 4<<i, 4<<j
			s := &scans[i][j]
			for d := 0; d < w+h-1; d++ {
				lo, hi := max(0, d-w+1), min(h-1, d)
				for k := lo; k <= hi; k++ {
					y := k
					if w > h || w == h && d%2 == 0 {
						y = lo + hi - k
					}
					s[0] = append(s[0], y*w+d-y)
				}
			}
			for k := 0; k < w*h; k++ {
				s[1] = append(s[1], k%h*w+k/h)
				s[2] = append(s[2], k)
			}
		}
	}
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

// Neighbor magnitudes use the coefficients to the right and below, which
// have already been decoded in reverse scan order (AV1 §8.3.2).
func coeffContext(q []int, i, w, h, class int) (base, br int) {
	x, y := i%w, i/w
	at := func(dx, dy int) int {
		if x+dx < w && y+dy < h {
			return q[i+dx+dy*w]
		}
		return 0
	}
	a, b := at(1, 0), at(0, 1)
	c, d, e := at(1, 1), at(2, 0), at(0, 2)
	offset, near := 0, x < 2 && y < 2
	if class != 0 {
		dx, dy := btoi(class == 1), btoi(class == 2)
		c, d, e = at(2*dx, 2*dy), at(3*dx, 3*dy), at(4*dx, 4*dy)
		pos := dx*x + dy*y
		offset, near = 26+5*min(2, pos), pos == 0
	} else {
		switch {
		case i == 0:
		case w < h && y < 2:
			offset = 11
		case w > h && x < 2:
			offset = 16
		case x+y < 2:
			offset = 1
		case x+y < 4:
			offset = 6
		default:
			offset = 21
		}
	}
	if offset != 0 {
		base = offset + min(4, (min(a, 3)+min(b, 3)+min(c, 3)+min(d, 3)+min(e, 3)+1)/2)
	}
	br = min(6, (a+b+c+1)/2)
	if i != 0 {
		br += 7 + 7*btoi(!near)
	}
	return
}

func (f *frame) coefficients(q []int, typ, p, w, h, ctx, sign int) context {
	class := 0
	if typ == horizontal {
		class = 1
	} else if typ == vertical {
		class = 2
	}
	w, h = min(w, 32), min(h, 32)
	scan := scans[log2(w)-2][log2(h)-2][class]
	plane := min(1, p)
	n := f.eob(log2(w*h), plane, class, ctx)
	for j := n - 1; j >= 0; j-- {
		i := scan[j]
		base, br := coeffContext(q, i, w, h, class)
		v := 0
		if j == n-1 {
			c := btoi(j != 0) + btoi(j > w*h/8) + btoi(j > w*h/4)
			v = 1 + f.symbol(f.c.coeffBaseEob[ctx][plane][c][:])
		} else {
			v = f.symbol(f.c.coeffBase[ctx][plane][base][:])
		}
		if v == 3 {
			for range 4 {
				inc := f.symbol(f.c.coeffBr[min(ctx, 3)][plane][br][:])
				v += inc
				if inc < 3 {
					break
				}
			}
		}
		q[i] = v
	}
	var c context
	for _, i := range scan[:n] {
		v := q[i]
		if v == 0 {
			continue
		}
		var neg int
		if i == 0 {
			neg = f.symbol(f.c.dcSign[plane][btoi(sign < 0)+2*btoi(sign > 0)][:])
			c.sign = 1 - 2*neg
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
		c.level = min(63, c.level+v)
		q[i] = v * (1 - 2*neg)
	}
	return c
}

func (f *frame) transform(b *block, p, x, y, w, h, bw, bh int) {
	pl := &f.planes[p]
	top, left := pl.top[x/4:(x+w)/4], pl.left[y/4:(y+h)/4]
	var c context
	if len(b.palette[p]) == 0 {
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
			typ := f.txType(b, p, w, h)
			var q [1024]int
			c = f.coefficients(q[:], typ, p, w, h, ctx, sign)
			f.reconstruct(q[:], typ, p, x, y, w, h)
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
	info := txInfo{uint8(w), uint8(h), uint8(b.mode[min(1, p)]), b.skip}
	for j := y; j < min(y+h, pl.h); j += 4 {
		for i := x; i < min(x+w, pl.w); i += 4 {
			pl.blocks[j/4*(pl.w/4)+i/4] = info
		}
	}
}
