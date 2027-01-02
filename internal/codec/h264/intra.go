package h264

// Intra prediction (8.3).

// intra4 predicts a 4x4 block: b is its place in decoding order, at where
// its macroblock starts.
func (p *painter[P]) intra4(pl []P, at, stride int, m *macroblock, b, mode int) {
	bx, by := blockX[b], blockY[b]
	at += 4 * (by*stride + bx)
	left := bx > 0 || m.near&hasLeft != 0
	top := by > 0 || m.near&hasTop != 0
	// The samples around it: e[0:4] those to the left, from below, e[4] the
	// corner, e[5:] those above.
	var e [13]int32
	if left {
		for i := range 4 {
			e[3-i] = int32(pl[at+i*stride-1])
		}
	}
	if top {
		more := m.near&hasTopRight != 0
		if by > 0 {
			more = bx < 3 && blockAt[by*4-4+bx+1] < b
		} else if bx < 3 {
			more = true
		}
		row := pl[at-stride:]
		for i := range 4 {
			e[5+i] = int32(row[i])
		}
		if more {
			for i := 4; i < 8; i++ {
				e[5+i] = int32(row[i])
			}
		} else {
			e[9], e[10], e[11], e[12] = e[8], e[8], e[8], e[8]
		}
	}
	if mode >= 4 && mode <= 6 && at > stride {
		e[4] = int32(pl[at-stride-1])
	}
	rows := [4][]P{pl[at:][:4], pl[at+stride:][:4], pl[at+2*stride:][:4], pl[at+3*stride:][:4]}
	f3 := func(i int) P { return P((e[i-1] + 2*e[i] + e[i+1] + 2) >> 2) }
	f2 := func(i int) P { return P((e[i] + e[i+1] + 1) >> 1) }
	switch mode {
	case 0: // vertical
		for _, r := range rows {
			for x := range r {
				r[x] = P(e[5+x])
			}
		}
	case 1: // horizontal
		for y, r := range rows {
			for x := range r {
				r[x] = P(e[3-y])
			}
		}
	case 2: // DC
		v := int32(1) << (p.bits() - 1)
		l, t := e[0]+e[1]+e[2]+e[3], e[5]+e[6]+e[7]+e[8]
		switch {
		case left && top:
			v = (l + t + 4) >> 3
		case left:
			v = (l + 2) >> 2
		case top:
			v = (t + 2) >> 2
		}
		for _, r := range rows {
			for x := range r {
				r[x] = P(v)
			}
		}
	case 3: // diagonal down left
		for i := range 7 {
			v := P((e[11] + 3*e[12] + 2) >> 2)
			if i < 6 {
				v = f3(6 + i)
			}
			for y := max(0, i-3); y <= min(3, i); y++ {
				rows[y][i-y] = v
			}
		}
	case 4: // diagonal down right
		for i := range 7 {
			v := f3(1 + i)
			for y := range 4 {
				if x := i - 3 + y; x >= 0 && x < 4 {
					rows[y][x] = v
				}
			}
		}
	case 5: // vertical right
		for x := range 4 {
			rows[0][x] = f2(4 + x)
			rows[1][x] = f3(4 + x)
		}
		rows[2][0], rows[3][0] = f3(3), f3(2)
		copy(rows[2][1:], rows[0][:3])
		copy(rows[3][1:], rows[1][:3])
	case 6: // horizontal down
		for y := range 4 {
			rows[y][0] = f2(3 - y)
			rows[y][1] = f3(4 - y)
		}
		rows[0][2], rows[0][3] = f3(5), f3(6)
		for y := 1; y < 4; y++ {
			rows[y][2], rows[y][3] = rows[y-1][0], rows[y-1][1]
		}
	case 7: // vertical left
		for x := range 4 {
			rows[0][x] = f2(5 + x)
			rows[1][x] = f3(6 + x)
			rows[2][x] = f2(6 + x)
			rows[3][x] = f3(7 + x)
		}
	case 8: // horizontal up
		var z [10]P
		for i := range 3 {
			z[2*i] = P((e[3-i] + e[2-i] + 1) >> 1)
			if i < 2 {
				z[2*i+1] = P((e[3-i] + 2*e[2-i] + e[1-i] + 2) >> 2)
			}
		}
		z[5] = P((e[1] + 3*e[0] + 2) >> 2)
		z[6], z[7], z[8], z[9] = P(e[0]), P(e[0]), P(e[0]), P(e[0])
		for y, r := range rows {
			copy(r, z[2*y:])
		}
	}
}

func (p *painter[P]) bits() int {
	if p.most > 255 {
		return p.d.cur.frame.Depth
	}
	return 8
}

// intra8 predicts an 8x8 block, from samples around it that are filtered
// first.
func (p *painter[P]) intra8(pl []P, at, stride int, m *macroblock, b, mode int) {
	bx, by := b&1, b>>1
	at += 8 * (by*stride + bx)
	left := bx > 0 || m.near&hasLeft != 0
	top := by > 0 || m.near&hasTop != 0
	corner := bx > 0 && by > 0 || bx > 0 && by == 0 && top || bx == 0 && by > 0 && left || bx == 0 && by == 0 && m.near&hasTopLeft != 0
	// As for 4x4: o[0:8] to the left, o[8] the corner, o[9:] above.
	var o, e [25]int32
	if left {
		for i := range 8 {
			o[7-i] = int32(pl[at+i*stride-1])
		}
	}
	if corner {
		o[8] = int32(pl[at-stride-1])
	}
	if top {
		more := b == 2 || b == 0 || b == 1 && m.near&hasTopRight != 0
		row := pl[at-stride:]
		for i := range 8 {
			o[9+i] = int32(row[i])
		}
		for i := 8; i < 16; i++ {
			if more {
				o[9+i] = int32(row[i])
			} else {
				o[9+i] = o[16]
			}
		}
		for i := 10; i < 24; i++ {
			e[i] = (o[i-1] + 2*o[i] + o[i+1] + 2) >> 2
		}
		e[24] = (o[23] + 3*o[24] + 2) >> 2
		if corner {
			e[9] = (o[8] + 2*o[9] + o[10] + 2) >> 2
		} else {
			e[9] = (3*o[9] + o[10] + 2) >> 2
		}
	}
	if left {
		for i := 1; i < 7; i++ {
			e[i] = (o[i-1] + 2*o[i] + o[i+1] + 2) >> 2
		}
		e[0] = (o[1] + 3*o[0] + 2) >> 2
		if corner {
			e[7] = (o[8] + 2*o[7] + o[6] + 2) >> 2
		} else {
			e[7] = (3*o[7] + o[6] + 2) >> 2
		}
	}
	if corner {
		switch {
		case left && top:
			e[8] = (o[7] + 2*o[8] + o[9] + 2) >> 2
		case top:
			e[8] = (3*o[8] + o[9] + 2) >> 2
		case left:
			e[8] = (3*o[8] + o[7] + 2) >> 2
		default:
			e[8] = o[8]
		}
	}
	var rows [8][]P
	for y := range rows {
		rows[y] = pl[at+y*stride:][:8]
	}
	f3 := func(i int) P { return P((e[i-1] + 2*e[i] + e[i+1] + 2) >> 2) }
	f2 := func(i int) P { return P((e[i] + e[i+1] + 1) >> 1) }
	switch mode {
	case 0:
		for _, r := range rows {
			for x := range r {
				r[x] = P(e[9+x])
			}
		}
	case 1:
		for y, r := range rows {
			for x := range r {
				r[x] = P(e[7-y])
			}
		}
	case 2:
		v := int32(1) << (p.bits() - 1)
		var l, t int32
		for i := range 8 {
			l += e[i]
			t += e[9+i]
		}
		switch {
		case left && top:
			v = (l + t + 8) >> 4
		case left:
			v = (l + 4) >> 3
		case top:
			v = (t + 4) >> 3
		}
		for _, r := range rows {
			for x := range r {
				r[x] = P(v)
			}
		}
	case 3:
		for i := range 15 {
			v := P((e[23] + 3*e[24] + 2) >> 2)
			if i < 14 {
				v = f3(10 + i)
			}
			for y := max(0, i-7); y <= min(7, i); y++ {
				rows[y][i-y] = v
			}
		}
	case 4:
		for i := range 15 {
			v := f3(1 + i)
			for y := max(0, 7-i); y < min(8, 15-i); y++ {
				rows[y][i-7+y] = v
			}
		}
	case 5:
		for x := range 8 {
			rows[0][x] = f2(8 + x)
			rows[1][x] = f3(8 + x)
		}
		for y := 2; y < 8; y++ {
			rows[y][0] = f3(9 - y)
			copy(rows[y][1:], rows[y-2][:7])
		}
	case 6:
		for y := range 8 {
			rows[y][0] = f2(7 - y)
			rows[y][1] = f3(8 - y)
		}
		for x := 2; x < 8; x++ {
			rows[0][x] = f3(7 + x)
		}
		for y := 1; y < 8; y++ {
			copy(rows[y][2:], rows[y-1][:6])
		}
	case 7:
		for y, r := range rows {
			for x := range r {
				if i := 9 + x + y>>1; y&1 == 0 {
					r[x] = f2(i)
				} else {
					r[x] = f3(i + 1)
				}
			}
		}
	case 8:
		var z [22]P
		for i := range 7 {
			z[2*i] = P((e[7-i] + e[6-i] + 1) >> 1)
			if i < 6 {
				z[2*i+1] = P((e[7-i] + 2*e[6-i] + e[5-i] + 2) >> 2)
			}
		}
		z[13] = P((e[1] + 3*e[0] + 2) >> 2)
		for i := 14; i < 22; i++ {
			z[i] = P(e[0])
		}
		for y, r := range rows {
			copy(r, z[2*y:])
		}
	}
}

// intra16 predicts a macroblock's luma, which starts at at.
func (p *painter[P]) intra16(pl []P, at, stride int, m *macroblock) {
	p.square(pl, at, stride, 16, int(m.mode), m.near)
}

// square predicts a square of n samples a side: 0 vertical, 1 horizontal, 2
// DC, 3 plane.
func (p *painter[P]) square(pl []P, at, stride, n, mode int, near uint8) {
	left, top := near&hasLeft != 0, near&hasTop != 0
	fill := func(at int, w, h int, v P) {
		for y := range h {
			row := pl[at+y*stride:][:w]
			for x := range row {
				row[x] = v
			}
		}
	}
	switch mode {
	case 0:
		if at < stride {
			return
		}
		row := pl[at-stride:][:n]
		for y := range n {
			copy(pl[at+y*stride:], row)
		}
	case 1:
		if at < 1 {
			return
		}
		for y := range n {
			fill(at+y*stride, n, 1, pl[at+y*stride-1])
		}
	case 2:
		sum := func(from, step, n int) (v int32) {
			for range n {
				v += int32(pl[from])
				from += step
			}
			return v
		}
		if n == 16 {
			v := int32(1) << (p.bits() - 1)
			switch {
			case left && top:
				v = (sum(at-1, stride, 16) + sum(at-stride, 1, 16) + 16) >> 5
			case left:
				v = (sum(at-1, stride, 16) + 8) >> 4
			case top:
				v = (sum(at-stride, 1, 16) + 8) >> 4
			}
			fill(at, 16, 16, P(v))
			return
		}
		// Chroma: each 4x4 block has its own.
		for b := range 4 {
			x, y := b&1*4, b>>1*4
			v := int32(1) << (p.bits() - 1)
			l, t := left, top
			if b == 1 && top {
				l = false
			}
			if b == 2 && left {
				t = false
			}
			switch {
			case l && t:
				v = (sum(at-1+y*stride, stride, 4) + sum(at-stride+x, 1, 4) + 4) >> 3
			case l:
				v = (sum(at-1+y*stride, stride, 4) + 2) >> 2
			case t:
				v = (sum(at-stride+x, 1, 4) + 2) >> 2
			}
			fill(at+y*stride+x, 4, 4, P(v))
		}
	case 3:
		if at < stride+1 {
			return
		}
		half := n / 2
		var h, v int32
		for i := 1; i <= half; i++ {
			h += int32(i) * (int32(pl[at-stride+half-1+i]) - int32(pl[at-stride+half-1-i]))
			v += int32(i) * (int32(pl[at-1+(half-1+i)*stride]) - int32(pl[at-1+(half-1-i)*stride]))
		}
		b, c := (5*h+32)>>6, (5*v+32)>>6
		if n == 8 {
			b, c = (34*h+32)>>6, (34*v+32)>>6
		}
		a := 16 * (int32(pl[at-1+(n-1)*stride]) + int32(pl[at-stride+n-1]))
		for y := range n {
			row := pl[at+y*stride:][:n]
			k := a + b*int32(1-half) + c*int32(y+1-half) + 16
			for x := range row {
				row[x] = p.clip(k >> 5)
				k += b
			}
		}
	}
}

// intraC predicts a macroblock of a plane of chroma.
func (p *painter[P]) intraC(pl []P, at, stride int, m *macroblock) {
	p.square(pl, at, stride, 8, int([4]int{2, 1, 0, 3}[m.modeC]), m.near)
}
