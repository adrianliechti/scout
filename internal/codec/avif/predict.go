package avif

// Prediction edges start at index 2, leaving room for the corner and
// for a second sample at negative coordinates after upsampling.
type edge [132]int32

func (p *plane) atBlock(x, y int) txInfo {
	if x < 0 || x >= p.w || y < 0 || y >= p.h {
		return txInfo{}
	}
	return p.blocks[(y/4)*(p.w/4)+x/4]
}

func smooth(mode uint8) bool { return mode >= 9 && mode <= 11 }

var weights = [...][]int{smooth4[:], smooth8[:], smooth16[:], smooth32[:], smooth64[:]}

func (f *frame) predict(b *block, p, x, y, w, h int) {
	pl := &f.planes[p]
	stride := pl.stride
	dst := pl.pix[y*stride+x:]
	top, left := &f.edges[0], &f.edges[1]
	mid := int32(1) << (f.depth - 1)
	corner, a, l := mid, mid-1, mid+1
	if x > 0 {
		a = int32(pl.pix[y*stride+x-1])
		corner = a
	}
	if y > 0 {
		l = int32(pl.pix[(y-1)*stride+x])
		corner = l
	}
	if x > 0 && y > 0 {
		corner = int32(pl.pix[(y-1)*stride+x-1])
	}
	top[1], left[1] = corner, corner
	mode := b.mode[min(1, p)]
	angle := 0
	if mode >= 1 && mode <= 8 {
		angle = [...]int{0, 90, 180, 45, 135, 113, 157, 203, 67}[mode] + b.angle[min(1, p)]
	}
	// The samples along the edges, and beyond them for steep angles.
	n := w
	if angle != 0 && angle < 90 {
		n += h
	}
	i := 0
	if y > 0 {
		have := w
		if n > w && pl.atBlock(x+w, y-1).w != 0 {
			have = 2 * w
		}
		for _, v := range pl.pix[(y-1)*stride+x:][:min(n, have, pl.w-x)] {
			top[i+2] = int32(v)
			i++
		}
		a = top[i+1]
	}
	for ; i < n; i++ {
		top[i+2] = a
	}
	n = h
	if angle > 180 {
		n += w
	}
	i = 0
	if x > 0 {
		have := h
		if n > h && pl.atBlock(x-1, y+h).w != 0 {
			have = 2 * h
		}
		at := y*stride + x - 1
		for range min(n, have, pl.h-y) {
			left[i+2] = int32(pl.pix[at])
			at += stride
			i++
		}
		l = left[i+1]
	}
	for ; i < n; i++ {
		left[i+2] = l
	}
	if p == 0 && b.filter != 0 {
		f.recursive(dst, stride, w, h, b.filter-1, top, left)
		return
	}
	if angle != 0 {
		pl.directional(dst, x, y, w, h, angle, top, left, f.edge, b.smooth[min(1, p)])
		return
	}
	above, before := top[2:2+w], left[2:2+h]
	switch mode {
	case 0, 13:
		sum, n := int32(0), int32(0)
		if x > 0 {
			n += int32(h)
			for _, v := range before {
				sum += v
			}
		}
		if y > 0 {
			n += int32(w)
			for _, v := range above {
				sum += v
			}
		}
		dc := mid
		if n > 0 {
			dc = (sum + n/2) / n
		}
		if mode == 13 && b.alpha[p] != 0 {
			f.cfl(stride, dst, x, y, w, h, int(dc), b.alpha[p])
			return
		}
		for j := range h {
			row := dst[j*stride:][:w]
			for i := range row {
				row[i] = sample(dc)
			}
		}
	case 9, 10, 11:
		wx, wy := weights[log2(w)-2][:w], weights[log2(h)-2]
		right, below := above[w-1], before[h-1]
		for j, l := range before {
			row := dst[j*stride:][:len(above)]
			vy, end := int32(wy[j]), int32(256-wy[j])*below
			for i, a := range above {
				vert := vy*a + end
				horiz := int32(wx[i])*l + int32(256-wx[i])*right
				switch mode {
				case 9:
					row[i] = sample((vert + horiz + 256) >> 9)
				case 10:
					row[i] = sample((vert + 128) >> 8)
				default:
					row[i] = sample((horiz + 128) >> 8)
				}
			}
		}
	case 12:
		for j, l := range before {
			row := dst[j*stride:][:len(above)]
			dt := max(l-corner, corner-l)
			for i, a := range above {
				dl, dc := max(a-corner, corner-a), a+l-2*corner
				dc = max(dc, -dc)
				v := corner
				if dl <= dt && dl <= dc {
					v = l
				} else if dt <= dc {
					v = a
				}
				row[i] = sample(v)
			}
		}
	}
}

func (f *frame) recursive(dst []sample, stride, w, h, mode int, top, left *edge) {
	sample := func(i, j int) int {
		if j < 0 {
			return int(top[i+2])
		}
		if i < 0 {
			return int(left[j+2])
		}
		return int(dst[j*stride+i])
	}
	for j := 0; j < h; j += 2 {
		for i := 0; i < w; i += 4 {
			var v [7]int
			for k := range 5 {
				v[k] = sample(i+k-1, j-1)
			}
			v[5], v[6] = sample(i-1, j), sample(i-1, j+1)
			for k, taps := range filterTaps[mode] {
				sum := 0
				for m, t := range taps {
					sum += v[m] * t
				}
				dst[(j+k/4)*stride+i+k%4] = clipSample((sum+8)>>4, f.depth)
			}
		}
	}
}

func (f *frame) cfl(stride int, dst []sample, x, y, w, h, dc, alpha int) {
	luma := f.output[:w*h]
	sum := int32(0)
	pl := &f.planes[0]
	sx, sy := f.subX, f.subY
	// (luma ends at the picture's edge)
	have := min(w, (f.lumaW-x<<sx)>>sx)
	for j := range h {
		src := pl.pix[min((y+j)<<sy, f.lumaH-1<<sy)*pl.stride+x<<sx:]
		row := luma[j*w:][:w]
		switch {
		case sx == 0:
			for i, v := range src[:have] {
				row[i] = int32(v) << 3
			}
		case sy == 0:
			src = src[:2*have]
			for i := range have {
				row[i] = (int32(src[2*i]) + int32(src[2*i+1])) << 2
			}
		default:
			next := src[pl.stride:][:2*have]
			src = src[:2*have]
			for i := range have {
				row[i] = (int32(src[2*i]) + int32(src[2*i+1]) + int32(next[2*i]) + int32(next[2*i+1])) << 1
			}
		}
		for i := have; i < w; i++ {
			row[i] = row[have-1]
		}
		for _, v := range row {
			sum += v
		}
	}
	avg := (sum + int32(w*h/2)) >> log2(w*h)
	limit := int32(1)<<f.depth - 1
	for j := range h {
		row := dst[j*stride:][:w]
		for i, v := range luma[j*w:][:w] {
			v = (v - avg) * int32(alpha)
			row[i] = sample(max(0, min(limit, int32(dc)+(v+32+v>>31)>>6)))
		}
	}
}

func strength(n, d int, smooth bool) int {
	if smooth {
		switch {
		case n <= 8:
			return btoi(d >= 40) + btoi(d >= 64)
		case n <= 16:
			return btoi(d >= 20) + btoi(d >= 48)
		case n <= 24:
			return 3 * btoi(d >= 4)
		default:
			return 3
		}
	}
	switch {
	case n <= 8:
		return btoi(d >= 56)
	case n <= 16:
		return btoi(d >= 40)
	case n <= 24:
		return btoi(d >= 8) + btoi(d >= 16) + btoi(d >= 32)
	case n <= 32:
		return 1 + btoi(d >= 4) + btoi(d >= 32)
	default:
		return 3
	}
}

// prepare smooths the size samples of an edge for a direction d away from
// it (limit is how many the picture has), and gives 1 if it doubled them.
func (e *edge) prepare(depth, d, n, size, limit int, available, smooth bool) int {
	var orig edge
	if available {
		if s := strength(n, d, smooth); s != 0 {
			copy(orig[:limit+2], e[:])
			kernel := [3][3]int32{{0, 4, 8}, {0, 5, 6}, {2, 4, 4}}[s-1]
			for i := 2; i < 2+limit; i++ {
				at := func(j int) int32 { return orig[min(limit+1, max(1, j))] }
				e[i] = (kernel[0]*(at(i-2)+at(i+2)) + kernel[1]*(at(i-1)+at(i+1)) + kernel[2]*orig[i] + 8) >> 4
			}
		}
	}
	if d == 0 || d >= 40 || n > 16 || smooth && n > 8 {
		return 0
	}
	copy(orig[:size+2], e[:])
	orig[0], orig[size+2] = orig[1], orig[size+1]
	e[0] = orig[1]
	for i := range size {
		e[2*i+1] = int32(clipSample(int((9*(orig[i+1]+orig[i+2])-orig[i]-orig[i+3]+8)>>4), depth))
		e[2*i+2] = orig[i+2]
	}
	return 1
}

// interpolate gives the samples at pos and those that follow it, in 1/64ths
// of a sample; up is what prepare gave. n is how many samples there are.
func (e *edge) interpolate(row []sample, pos, up, n int) {
	last := (n - 1) * 64
	t := int32(pos<<up>>1) & 31
	for i := range row {
		if pos >= last {
			v := sample(e[(2+(n-1)<<up)&127])
			for i := range row[i:] {
				row[len(row)-1-i] = v
			}
			return
		}
		k := (2 + pos<<up>>6) & 127
		row[i] = sample((e[k]*(32-t) + e[k+1]*t + 16) >> 5)
		pos += 64
	}
}

func (pl *plane) directional(dst []sample, x, y, w, h, angle int, top, left *edge, filter, smooth bool) {
	stride := pl.stride
	switch angle {
	case 90:
		for i, v := range top[2 : 2+w] {
			dst[i] = sample(v)
		}
		for j := 1; j < h; j++ {
			copy(dst[j*stride:][:w], dst)
		}
		return
	case 180:
		for j, v := range left[2 : 2+h] {
			row := dst[j*stride:][:w]
			for i := range row {
				row[i] = sample(v)
			}
		}
		return
	}
	tu, lu := 0, 0
	n := w + h
	if filter {
		if angle > 90 && angle < 180 && n >= 24 {
			c := (5*(left[2]+top[2]) + 6*top[1] + 8) >> 4
			top[1], left[1] = c, c
		}
		right, below := h*btoi(angle < 90), w*btoi(angle > 180)
		if angle < 180 {
			tu = top.prepare(pl.depth, abs(angle-90), n, w+right, min(w, pl.w-x)+right, y > 0, smooth)
		}
		if angle > 90 {
			lu = left.prepare(pl.depth, abs(angle-180), n, h+below, min(h, pl.h-y)+below, x > 0, smooth)
		}
	}
	if angle < 90 {
		for j := range h {
			top.interpolate(dst[j*stride:][:w], (j+1)*derivative[angle], tu, n)
		}
		return
	}
	// The left edge gives columns from top to bottom, but for those that the
	// top edge gives.
	var col [64]sample
	first := 0
	for i := range w {
		pos := 0
		if angle > 180 {
			pos = (i + 1) * derivative[270-angle]
		} else {
			// from the first row whose position on the top edge is less than -1
			for first < h && i*64-(first+1)*derivative[180-angle] >= -64 {
				first++
			}
			pos = first*64 - (i+1)*derivative[angle-90]
		}
		left.interpolate(col[first:h], pos, lu, n)
		for j := first; j < h; j++ {
			dst[j*stride+i] = col[j]
		}
	}
	if angle > 180 {
		return
	}
	for j := range h {
		d := (j + 1) * derivative[180-angle]
		i := max(0, (d-1)>>6)
		if i < w {
			top.interpolate(dst[j*stride+i:][:w-i], i*64-d, tu, n)
		}
	}
}
