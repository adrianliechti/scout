package avif

// Prediction edges start at index 2, leaving room for the corner and
// for a second sample at negative coordinates after upsampling.
type edge [132]int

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
	dst := pl.pix[y*pl.stride+x:]
	var top, left edge
	mid := 1 << (f.depth - 1)
	corner, a, l := mid, mid-1, mid+1
	if x > 0 {
		a = int(pl.pix[y*pl.stride+x-1])
		corner = a
	}
	if y > 0 {
		l = int(pl.pix[(y-1)*pl.stride+x])
		corner = l
	}
	if x > 0 && y > 0 {
		corner = int(pl.pix[(y-1)*pl.stride+x-1])
	}
	top[1], left[1] = corner, corner
	xmax, ymax := x+w-1, y+h-1
	if pl.atBlock(x+w, y-1).w != 0 {
		xmax += w
	}
	if pl.atBlock(x-1, y+h).w != 0 {
		ymax += h
	}
	xmax, ymax = min(xmax, pl.w-1), min(ymax, pl.h-1)
	for i := range w + h {
		if y > 0 {
			a = int(pl.pix[(y-1)*pl.stride+min(x+i, xmax)])
		}
		if x > 0 {
			l = int(pl.pix[min(y+i, ymax)*pl.stride+x-1])
		}
		top[i+2], left[i+2] = a, l
	}
	if p == 0 && b.filter != 0 {
		f.recursive(dst, pl.stride, w, h, b.filter-1, &top, &left)
		return
	}
	mode := b.mode[min(1, p)]
	if mode >= 1 && mode <= 8 {
		angle := [...]int{0, 90, 180, 45, 135, 113, 157, 203, 67}[mode] + b.angle[min(1, p)]
		pl.directional(dst, x, y, w, h, angle, &top, &left, f.edge, b.smooth[min(1, p)])
		return
	}
	dc := mid
	if mode == 0 || mode == 13 {
		sum, n := 0, 0
		if x > 0 {
			n += h
			for _, v := range left[2 : h+2] {
				sum += v
			}
		}
		if y > 0 {
			n += w
			for _, v := range top[2 : w+2] {
				sum += v
			}
		}
		if n > 0 {
			dc = (sum + n/2) / n
		}
	}
	if mode == 13 && b.alpha[p] != 0 {
		f.cfl(pl.stride, dst, x, y, w, h, dc, b.alpha[p])
		return
	}
	wx, wy := weights[log2(w)-2], weights[log2(h)-2]
	for j := range h {
		for i := range w {
			v := dc
			a, l := top[i+2], left[j+2]
			switch mode {
			case 9, 10, 11:
				vert := wy[j]*a + (256-wy[j])*left[h+1]
				horiz := wx[i]*l + (256-wx[i])*top[w+1]
				switch mode {
				case 9:
					v = (vert + horiz + 256) >> 9
				case 10:
					v = (vert + 128) >> 8
				case 11:
					v = (horiz + 128) >> 8
				}
			case 12:
				dl, dt, dc := abs(a-corner), abs(l-corner), abs(a+l-2*corner)
				switch {
				case dl <= dt && dl <= dc:
					v = l
				case dt <= dc:
					v = a
				default:
					v = corner
				}
			}
			dst[j*pl.stride+i] = sample(v)
		}
	}
}

func (f *frame) recursive(dst []sample, stride, w, h, mode int, top, left *edge) {
	sample := func(i, j int) int {
		if j < 0 {
			return top[i+2]
		}
		if i < 0 {
			return left[j+2]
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
	var luma [1024]int
	sum := 0
	pl := &f.planes[0]
	for j := range h {
		for i := range w {
			pos := min((y+j)<<f.sub, f.lumaH-(1<<f.sub))*pl.stride + min((x+i)<<f.sub, f.lumaW-(1<<f.sub))
			v := int(pl.pix[pos]) << 3
			if f.sub != 0 {
				v = (int(pl.pix[pos]) + int(pl.pix[pos+1]) + int(pl.pix[pos+pl.stride]) + int(pl.pix[pos+pl.stride+1])) << 1
			}
			luma[j*w+i] = v
			sum += v
		}
	}
	avg := (sum + w*h/2) / (w * h)
	for j := range h {
		for i := range w {
			v := (luma[j*w+i] - avg) * alpha
			dst[j*stride+i] = clipSample(dc+((v+32-btoi(v < 0))>>6), f.depth)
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

func (e *edge) prepare(depth, d, n, size, limit int, available, smooth bool) int {
	if available {
		s := strength(n, d, smooth)
		if s != 0 {
			orig := *e
			kernel := [3][5]int{{0, 4, 8, 4, 0}, {0, 5, 6, 5, 0}, {2, 4, 4, 4, 2}}[s-1]
			for i := 2; i < 2+limit; i++ {
				sum := 0
				for j, c := range kernel {
					sum += c * orig[min(limit+1, max(1, i+j-2))]
				}
				e[i] = (sum + 8) >> 4
			}
		}
	}
	if d == 0 || d >= 40 || n > 16 || smooth && n > 8 {
		return 0
	}
	orig := *e
	orig[0], orig[size+2] = orig[1], orig[size+1]
	e[0] = orig[1]
	for i := range size {
		e[2*i+1] = int(clipSample((9*(orig[i+1]+orig[i+2])-orig[i]-orig[i+3]+8)>>4, depth))
		e[2*i+2] = orig[i+2]
	}
	return 1
}

func (e *edge) interpolate(pos, up, n int) sample {
	pos = max(-64, min(pos, (n-1)*64)) << up
	i, t := 2+(pos>>6), (pos>>1)&31
	return sample((e[i]*(32-t) + e[i+1]*t + 16) >> 5)
}

func (pl *plane) directional(dst []sample, x, y, w, h, angle int, top, left *edge, filter, smooth bool) {
	tu, lu := 0, 0
	n := w + h
	if filter && angle != 90 && angle != 180 {
		if angle > 90 && angle < 180 && n >= 24 {
			c := (5*(left[2]+top[2]) + 6*top[1] + 8) >> 4
			top[1], left[1] = c, c
		}
		right, below := h*btoi(angle < 90), w*btoi(angle > 180)
		tu = top.prepare(pl.depth, abs(angle-90), n, w+right, min(w, pl.w-x)+right, y > 0, smooth)
		lu = left.prepare(pl.depth, abs(angle-180), n, h+below, min(h, pl.h-y)+below, x > 0, smooth)
	}
	for j := range h {
		for i := range w {
			var v sample
			switch {
			case angle == 90:
				v = sample(top[2+i])
			case angle == 180:
				v = sample(left[2+j])
			case angle < 90:
				v = top.interpolate(i*64+(j+1)*derivative[angle], tu, n)
			case angle > 180:
				v = left.interpolate(j*64+(i+1)*derivative[270-angle], lu, n)
			default:
				pos := i*64 - (j+1)*derivative[180-angle]
				if pos >= -64 {
					v = top.interpolate(pos, tu, n)
				} else {
					v = left.interpolate(j*64-(i+1)*derivative[angle-90], lu, n)
				}
			}
			dst[j*pl.stride+i] = v
		}
	}
}
