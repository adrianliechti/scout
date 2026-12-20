package avif

// Deblock vertical edges first, then horizontal ones (AV1 §7.14).
func (f *frame) filterFrame() {
	for p := range f.channels() {
		pl := &f.planes[p]
		sub := min(1, p) * f.sub
		for pass := range 2 {
			level := f.level[pass]
			if p > 0 {
				level = f.level[p+1]
			}
			if level == 0 {
				continue
			}
			level = max(0, min(63, level+(f.refDelta<<(level>>5))))
			if level == 0 {
				continue
			}
			limit := level
			if f.sharpness > 0 {
				limit = max(1, min(9-f.sharpness, level>>(1+btoi(f.sharpness > 4))))
			}
			for y := 0; y < (f.height+sub)>>sub; y += 4 {
				for x := 0; x < (f.width+sub)>>sub; x += 4 {
					b := pl.atBlock(x, y)
					cur, prev := int(b.w), int(pl.atBlock(x-1, y).w)
					pos, step, along := x, 1, pl.stride
					if pass == 1 {
						cur, prev = int(b.h), int(pl.atBlock(x, y-1).h)
						pos, step, along = y, pl.stride, 1
					}
					if pos == 0 || cur == 0 || pos%cur != 0 {
						continue
					}
					radius := 1
					if min(cur, prev) >= 8 {
						radius = 3
						if p != 0 {
							radius = 2
						} else if min(cur, prev) >= 16 {
							radius = 6
						}
					}
					for i := range 4 {
						deblock(pl.pix, y*pl.stride+x+i*along, step, radius, level, limit, f.depth)
					}
				}
			}
		}
	}
}

func deblock(pix []sample, off, step, radius, level, limit, depth int) {
	unit := 1 << (depth - 8)
	mid := 1 << (depth - 1)
	clip := func(v int) sample { return clipSample(v, depth) }
	at := func(i int) int { return int(pix[off+i*step]) }
	a, b, c, d := at(-2), at(-1), at(0), at(1)
	if abs(b-c)*2+abs(a-d)/2 > (2*(level+2)+limit)*unit {
		return
	}
	flat := radius > 1
	for i := 1; i <= min(3, radius); i++ {
		if abs(at(i)-at(i-1)) > limit*unit || abs(at(-i)-at(-i-1)) > limit*unit {
			return
		}
		if abs(at(i)-c) > unit || abs(at(-i-1)-b) > unit {
			flat = false
		}
	}
	if !flat {
		hev := max(abs(a-b), abs(c-d)) > (level>>4)*unit
		clamp := func(i int) int { return min(mid-1, max(-mid, i)) }
		delta := clamp(3*(c-b) + btoi(hev)*clamp(a-d))
		adjust := clamp(delta+4) >> 3
		pix[off] = clip(c - adjust)
		pix[off-step] = clip(b + (clamp(delta+3) >> 3))
		if !hev {
			half := (adjust + 1) >> 1
			pix[off-2*step], pix[off+step] = clip(a+half), clip(d-half)
		}
		return
	}
	if radius == 6 {
		for i := 4; i <= 6; i++ {
			if abs(at(i)-c) > unit || abs(at(-i-1)-b) > unit {
				radius = 3
				break
			}
		}
	}
	var result [12]sample
	shift := 3 + btoi(radius == 6)
	for i := -radius; i < radius; i++ {
		sum := at(i)
		if radius != 3 {
			sum += at(i-1) + at(i+1)
		}
		for j := -radius; j <= radius; j++ {
			sum += at(max(-radius-1, min(radius, i+j)))
		}
		result[i+radius] = sample((sum + (1 << (shift - 1))) >> shift)
	}
	for i := -radius; i < radius; i++ {
		pix[off+i*step] = result[i+radius]
	}
}
