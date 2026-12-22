package avif

import "slices"

// AV1 §5.11, palette colors are drawn from the two neighboring blocks
// and a delta-coded list. The two chroma planes share an index map.
func (f *frame) readPalette(b *block, a, l neighbor, y, w, h int, chroma bool) {
	k := log2(w*h) - 6
	for p := 0; p <= btoi(chroma); p++ {
		if b.mode[p] != 0 {
			continue
		}
		var n int
		if p == 0 {
			ctx := btoi(len(a.palette[0]) != 0) + btoi(len(l.palette[0]) != 0)
			if f.symbol(f.m.paletteYMode[k][ctx][:]) == 0 {
				continue
			}
			n = 2 + f.symbol(f.m.paletteYSize[k][:])
		} else {
			if f.symbol(f.m.paletteUvMode[btoi(len(b.palette[0]) > 0)][:]) == 0 {
				continue
			}
			n = 2 + f.symbol(f.m.paletteUvSize[k][:])
		}
		cache := slices.Clone(l.palette[p])
		if y%64 != 0 {
			cache = append(cache, a.palette[p]...)
		}
		slices.Sort(cache)
		colors := make([]sample, 0, n)
		for _, v := range slices.Compact(cache) {
			if len(colors) == n {
				break
			}
			if f.bit() != 0 {
				colors = append(colors, v)
			}
		}
		if len(colors) < n {
			colors = append(colors, sample(f.literal(f.depth)))
		}
		if len(colors) < n {
			bits := f.depth - 3 + f.literal(2)
			for len(colors) < n {
				v := clipSample(int(colors[len(colors)-1])+1-p+f.literal(bits), f.depth)
				colors = append(colors, v)
				bits = min(bits, log2(max(0, (1<<f.depth)-2+p-int(v)))+1)
			}
		}
		slices.Sort(colors)
		b.palette[p] = colors
		if p == 1 {
			v := make([]sample, n)
			if f.bit() == 0 {
				for i := range v {
					v[i] = sample(f.literal(f.depth))
				}
			} else {
				bits := f.depth - 4 + f.literal(2)
				v[0] = sample(f.literal(f.depth))
				for i := 1; i < n; i++ {
					d := f.literal(bits)
					if d != 0 && f.bit() != 0 {
						d = -d
					}
					v[i] = (v[i-1] + sample(d)) & ((1 << f.depth) - 1)
				}
			}
			b.palette[2] = v
		}
	}
}

func (f *frame) palettePixels(b *block, p, x, y, w, h int) {
	sx, sy := f.subsampling(p)
	x, y = (x>>sx)&^3, (y>>sy)&^3
	w, h = max(4, w>>sx), max(4, h>>sy)
	width, height := min(w, f.planes[p].w-x), min(h, f.planes[p].h-y)
	n := len(b.palette[p])
	var indices [4096]byte
	k := log2(n)
	m := 2<<k - n
	first := f.literal(k)
	if first >= m {
		first = first*2 - m + f.bit()
	}
	indices[0] = byte(first)
	for d := 1; d < width+height-1; d++ {
		for i := min(d, width-1); i >= max(0, d-height+1); i-- {
			j := d - i
			pos := j*w + i
			var scores [8]int
			if i > 0 {
				scores[indices[pos-1]] += 2
			}
			if j > 0 {
				scores[indices[pos-w]] += 2
			}
			if i > 0 && j > 0 {
				scores[indices[pos-w-1]]++
			}
			order := [8]byte{0, 1, 2, 3, 4, 5, 6, 7}
			for a := 1; a < n; a++ {
				for z := a; z > 0 && scores[order[z]] > scores[order[z-1]]; z-- {
					order[z], order[z-1] = order[z-1], order[z]
				}
			}
			hash := scores[order[0]] + 2*(scores[order[1]]+scores[order[2]])
			ctx := [...]int{0, 0, 0, 0, 0, 4, 3, 2, 1}[hash]
			indices[pos] = order[f.symbol(f.m.paletteColor[p][n-2][ctx][:n+1])]
		}
	}
	for c := p; c <= 2*p; c++ {
		pl := &f.planes[c]
		for j := range h {
			for i := range w {
				pl.pix[(y+j)*pl.stride+x+i] = b.palette[c][indices[min(j, height-1)*w+min(i, width-1)]]
			}
		}
	}
}
