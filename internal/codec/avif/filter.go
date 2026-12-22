package avif

// Deblock vertical edges first, then horizontal ones (AV1 §7.14).
func (f *frame) filterFrame() {
	if f.level[0]+f.level[1] == 0 {
		return
	}
	var levels [64]edgeLimits
	for i := range levels {
		inner := i
		if f.sharpness > 0 {
			inner = max(1, min(9-f.sharpness, i>>(1+btoi(f.sharpness > 4))))
		}
		levels[i] = edgeLimits{outer: int32(2*(i+2)+inner) << (f.depth - 8), inner: int32(inner) << (f.depth - 8),
			steep: int32(i>>4) << (f.depth - 8), unit: 1 << (f.depth - 8), mid: 1 << (f.depth - 1)}
	}
	for p := range f.channels() {
		if p > 0 && f.level[p+1] == 0 {
			continue
		}
		pl := &f.planes[p]
		sx, sy := f.subsampling(p)
		cols, rows := ((f.width+sx)>>sx+3)/4, ((f.height+sy)>>sy+3)/4
		stride := pl.w / 4
		for pass := range 2 {
			step, along, back := 1, pl.stride, 1
			if pass == 1 {
				step, along, back = pl.stride, 1, stride
			}
			for y := pass; y < rows; y++ {
				for x := 1 - pass; x < cols; x++ {
					i := y*stride + x
					b := &pl.blocks[i]
					before := &pl.blocks[i-back]
					pos, cur, prev := x, int(b.w)/4, int(before.w)/4
					if pass == 1 {
						pos, cur, prev = y, int(b.h)/4, int(before.h)/4
					}
					if pos&(cur-1) != 0 { // (inside a transform)
						continue
					}
					level := b.level[pass]
					if level == 0 {
						if level = before.level[pass]; level == 0 {
							continue
						}
					}
					radius := 1
					if n := min(cur, prev); n >= 2 {
						radius = 3
						if p != 0 {
							radius = 2
						} else if n >= 4 {
							radius = 6
						}
					}
					levels[level].deblock(pl.pix, 4*(y*pl.stride+x), step, along, radius)
				}
			}
		}
	}
}

// edgeLimits are how much samples on both sides of an edge of a certain
// level may differ to be filtered.
type edgeLimits struct {
	outer, inner int32 // across it, and from one sample to the next
	steep        int32 // above this only the two samples at the edge change
	unit, mid    int32 // the steps and the middle of the samples' range
}

func differ(a, b, limit int32) bool { return a-b > limit || b-a > limit }

// deblock filters four rows across an edge, step apart, from off, which is
// right after the edge; along leads to the next row.
func (l *edgeLimits) deblock(pix []sample, off, step, along, radius int) {
	limit := 2*l.mid - 1
	for range 4 {
		o := off
		off += along
		a, b := int32(pix[o-2*step]), int32(pix[o-step])
		c, d := int32(pix[o]), int32(pix[o+step])
		if max(b-c, c-b)*2+max(a-d, d-a)>>1 > l.outer || differ(a, b, l.inner) || differ(c, d, l.inner) {
			continue
		}
		flat := radius > 1 && !differ(a, b, l.unit) && !differ(c, d, l.unit)
		if radius > 1 {
			x, y := int32(pix[o-3*step]), int32(pix[o+2*step])
			if differ(x, a, l.inner) || differ(y, d, l.inner) {
				continue
			}
			flat = flat && !differ(x, b, l.unit) && !differ(y, c, l.unit)
			if radius > 2 {
				u, v := int32(pix[o-4*step]), int32(pix[o+3*step])
				if differ(u, x, l.inner) || differ(v, y, l.inner) {
					continue
				}
				flat = flat && !differ(u, b, l.unit) && !differ(v, c, l.unit)
			}
		}
		if !flat {
			steep := differ(a, b, l.steep) || differ(c, d, l.steep)
			delta := 3 * (c - b)
			if steep {
				delta += max(-l.mid, min(l.mid-1, a-d))
			}
			delta = max(-l.mid, min(l.mid-1, delta))
			adjust := min(l.mid-1, delta+4) >> 3
			pix[o] = sample(max(0, min(limit, c-adjust)))
			pix[o-step] = sample(max(0, min(limit, b+min(l.mid-1, delta+3)>>3)))
			if !steep {
				half := (adjust + 1) >> 1
				pix[o-2*step] = sample(max(0, min(limit, a+half)))
				pix[o+step] = sample(max(0, min(limit, d-half)))
			}
			continue
		}
		r := radius
		if r == 6 {
			for i := 4; i <= 6; i++ {
				if differ(int32(pix[o+i*step]), c, l.unit) || differ(int32(pix[o-(i+1)*step]), b, l.unit) {
					r = 3
					break
				}
			}
		}
		// The samples from r+1 before the edge to r after it. Each becomes
		// the mean of the 2r+1 around it, with those in the middle twice.
		var s [14]int32
		n := 2*r + 2
		for i := range n {
			s[i] = int32(pix[o+(i-r-1)*step])
		}
		sum := int32(r) * s[0]
		for i := range r + 1 {
			sum += s[i+1]
		}
		shift := 3 + btoi(r == 6)
		for i := 1; i < n-1; i++ {
			v := sum + s[i]
			if r != 3 {
				v += s[i-1] + s[i+1]
			}
			pix[o+(i-r-1)*step] = sample((v + 1<<(shift-1)) >> shift)
			sum += s[min(n-1, i+r+1)] - s[max(0, i-r)]
		}
	}
}
