package avif

// Neighbors are kept in 4-pixel units along the two edges of the decoded
// region. Block/transform sizes and coordinates themselves are in pixels.
type neighbor struct {
	size, tx, mode, skip int
	copied               bool
	palette              [2][]sample
}

type context struct{ level, sign int }

type txInfo struct {
	w, h, mode uint8
	segment    uint8
	level      [2]uint8 // the deblocking of its vertical and its horizontal edges
	skip       bool
}

// Samples retain their coded precision until RGB conversion.
type sample uint16

func clipSample(x, depth int) sample { return sample(max(0, min((1<<depth)-1, x))) }

// planeEdge is how many samples CDEF reads beside a block.
const planeEdge = 2

type plane struct {
	depth        int
	w, h, stride int
	pix          []sample // with room for blocks that end outside the picture
	all          []sample // pix from planeEdge samples above and left on
	top, left    []context
	blocks       []txInfo
}

type block struct {
	smooth      [2]bool
	palette     [3][]sample
	mode, angle [2]int
	filter      int
	alpha       [3]int
	segment     int
	level       [3][2]uint8
	skip        bool
	copied      bool
	x, y        int
}

func (f *frame) partition(x, y, n int) {
	if x >= f.planes[0].w || y >= f.planes[0].h {
		return
	}
	half := n / 2
	kind := 0
	if n >= 8 {
		a, l := f.top[x/4], f.left[y/4]
		ctx := btoi(y > 0 && a.size < n) + 2*btoi(x > 0 && l.size < n)
		var c []uint16
		switch n {
		case 8:
			c = f.m.partitionW8[ctx][:]
		case 16:
			c = f.m.partitionW16[ctx][:]
		case 32:
			c = f.m.partitionW32[ctx][:]
		case 64:
			c = f.m.partitionW64[ctx][:]
		case 128:
			c = f.m.partitionW128[ctx][:]
		}
		rows, cols := y+half < f.planes[0].h, x+half < f.planes[0].w
		switch {
		case rows && cols:
			kind = f.symbol(c)
		case !rows && !cols:
			kind = 3
		default:
			// At an edge, collapse the unavailable partitions into SPLIT.
			prob := func(i int) int {
				if i >= len(c)-1 {
					return 0
				}
				return int(c[i] - c[i-1])
			}
			kind = 1
			split := prob(2) + prob(3) + prob(4) + prob(6) + prob(7) + prob(9)
			if rows {
				kind = 2
				split = prob(1) + prob(3) + prob(4) + prob(5) + prob(6) + prob(8)
			}
			if f.symbol([]uint16{uint16(32768 - split), 32768, 0}) != 0 {
				kind = 3
			}
		}
	}
	x2, y2 := x+half, y+half
	switch kind {
	case 0:
		f.block(x, y, n, n)
	case 1, 8:
		h := half
		if kind == 8 {
			h /= 2
		}
		for j := y; j < y+n && j < f.planes[0].h; j += h {
			f.block(x, j, n, h)
		}
	case 2, 9:
		w := half
		if kind == 9 {
			w /= 2
		}
		for i := x; i < x+n && i < f.planes[0].w; i += w {
			f.block(i, y, w, n)
		}
	case 3:
		f.partition(x, y, half)
		f.partition(x2, y, half)
		f.partition(x, y2, half)
		f.partition(x2, y2, half)
	case 4:
		f.block(x, y, half, half)
		f.block(x2, y, half, half)
		f.block(x, y2, n, half)
	case 5:
		f.block(x, y, n, half)
		f.block(x, y2, half, half)
		f.block(x2, y2, half, half)
	case 6:
		f.block(x, y, half, half)
		f.block(x, y2, half, half)
		f.block(x2, y, half, n)
	case 7:
		f.block(x, y, half, n)
		f.block(x2, y, half, half)
		f.block(x2, y2, half, half)
	}
}

func blockIndex(w, h int) int {
	switch {
	case w == h:
		return 3 * (log2(w) - 2)
	case w*4 == h || h*4 == w:
		return 16 + 2*(log2(min(w, h))-2) + btoi(w > h)
	default:
		return 1 + 3*(log2(min(w, h))-2) + btoi(w > h)
	}
}

func (f *frame) block(x, y, w, h int) {
	a, l := f.top[x/4], f.left[y/4]
	idx := blockIndex(w, h)
	chroma := !f.mono && (f.subX == 0 || w > 4 || x&4 != 0) && (f.subY == 0 || h > 4 || y&4 != 0)
	b := block{x: x, y: y}
	for p := 0; p <= btoi(chroma); p++ {
		sx, sy := f.subsampling(p)
		pl := &f.planes[p]
		i, j := (x>>sx)&^3, (y>>sy)&^3
		b.smooth[p] = smooth(pl.atBlock(i-1, j).mode) || smooth(pl.atBlock(i, j-1).mode)
	}
	if f.segmentFirst {
		b.segment = f.segmentOf(x, y, false)
	}
	skip := 1
	if !f.segments[b.segment].on[segSkip] {
		skip = f.symbol(f.m.skip[a.skip+l.skip][:])
	}
	b.skip = skip != 0
	if !f.segmentFirst {
		b.segment = f.segmentOf(x, y, b.skip)
	}
	if !b.skip && f.damping != 0 {
		stride := (f.width + 63) / 64
		i := y/64*stride + x/64
		if f.cdefIndex[i] < 0 {
			v := f.literal(f.cdefBits)
			for j := y; j < y+h && j < f.height; j += 64 {
				for k := x; k < x+w && k < f.width; k += 64 {
					f.cdefIndex[j/64*stride+k/64] = v
				}
			}
		}
	}
	if !b.skip || w != f.sb || h != f.sb {
		f.blockDeltas()
	}
	if f.segmented || f.deltaQ {
		f.quantizer(b.segment)
	}
	for p := range f.channels() {
		b.level[p] = [2]uint8{f.filterLevel(p, 0, b.segment), f.filterLevel(p, 1, b.segment)}
	}
	if f.intrabc {
		var c copied
		if b.copied = f.symbol(f.m.intrabc[:]) != 0; b.copied {
			dx, dy := f.copyVector(x, y, w, h)
			c.on, c.dx, c.dy = true, int16(dx), int16(dy)
		}
		c.w, c.h = uint8(w), uint8(h)
		stride := f.planes[0].w / 4
		for j := y / 4; j < min(y+h, f.planes[0].h)/4; j++ {
			for i := x / 4; i < min(x+w, f.planes[0].w)/4; i++ {
				f.copies[j*stride+i] = c
			}
		}
		if b.copied {
			f.copied(&b, w, h, chroma, int(c.dx), int(c.dy))
			return
		}
	}
	ctx := [...]int{0, 1, 2, 3, 4, 4, 4, 4, 3, 0, 1, 2, 0}
	b.mode[0] = f.symbol(f.m.intraFrameYMode[ctx[a.mode]][ctx[l.mode]][:])
	angle := func(mode int) int {
		if idx >= 3 && mode >= 1 && mode <= 8 {
			return 3 * (f.symbol(f.m.angleDelta[mode-1][:]) - 3)
		}
		return 0
	}
	b.angle[0] = angle(b.mode[0])
	if chroma {
		if (!f.lossless && max(w, h) <= 32) || (f.lossless && w <= 4<<f.subX && h <= 4<<f.subY) {
			b.mode[1] = f.symbol(f.m.uvModeCflAllowed[b.mode[0]][:])
		} else {
			b.mode[1] = f.symbol(f.m.uvModeCflNotAllowed[b.mode[0]][:])
		}
		if b.mode[1] == 13 {
			signs := f.symbol(f.m.cflSign[:]) + 1
			for p := 1; p <= 2; p++ {
				s, t := signs/3, signs%3
				if p == 2 {
					s, t = t, s
				}
				if s != 0 {
					b.alpha[p] = (2*s - 3) * (1 + f.symbol(f.m.cflAlpha[(s-1)*3+t][:]))
				}
			}
		}
		b.angle[1] = angle(b.mode[1])
	}
	if f.screen && idx >= 3 && max(w, h) <= 64 {
		f.readPalette(&b, a, l, y, w, h, chroma)
	}
	if f.filter && b.mode[0] == 0 && len(b.palette[0]) == 0 && max(w, h) <= 32 && f.symbol(f.m.filterIntra[idx][:]) != 0 {
		b.filter = 1 + f.symbol(f.m.filterIntraMode[:])
	}
	for p := range 2 {
		if len(b.palette[p]) > 0 {
			f.palettePixels(&b, p, x, y, w, h)
		}
	}
	tw, th := min(w, 64), min(h, 64)
	if f.lossless {
		tw, th = 4, 4
	} else if f.selectTx && idx > 0 {
		above, left := a.tx, l.tx
		if a.copied {
			above = a.size
		}
		if l.copied {
			left = l.size
		}
		ctx := btoi(above >= tw) + btoi(left >= th)
		depth := 0
		switch max(tw, th) {
		case 8:
			depth = f.symbol(f.m.tx8x8[ctx][:])
		case 16:
			depth = f.symbol(f.m.tx16x16[ctx][:])
		case 32:
			depth = f.symbol(f.m.tx32x32[ctx][:])
		case 64:
			depth = f.symbol(f.m.tx64x64[ctx][:])
		}
		for range depth {
			if tw == th {
				tw /= 2
				th /= 2
			} else if tw > th {
				tw /= 2
			} else {
				th /= 2
			}
		}
	}
	for i := x / 4; i < (x+w)/4; i++ {
		f.top[i] = neighbor{w, tw, b.mode[0], skip, false, [2][]sample{b.palette[0], b.palette[1]}}
	}
	for i := y / 4; i < (y+h)/4; i++ {
		f.left[i] = neighbor{h, th, b.mode[0], skip, false, [2][]sample{b.palette[0], b.palette[1]}}
	}
	f.residual(&b, w, h, tw, th, chroma)
}

// copied decodes the rest of a block that copies its samples from dx, dy.
func (f *frame) copied(b *block, w, h int, chroma bool, dx, dy int) {
	x, y := b.x, b.y
	f.setTypes(x, y, w, h, dct)
	tw, th := min(w, 64), min(h, 64)
	f.txBlocks = f.txBlocks[:0]
	if f.lossless {
		tw, th = 4, 4
	} else if f.selectTx && !b.skip && max(w, h) > 4 {
		for j := y; j < y+h; j += th {
			for i := x; i < x+w; i += tw {
				f.splitTransforms(x, y, max(tw, th), i, j, tw, th, 0)
			}
		}
	}
	edge := func(n []neighbor, size, tx int) {
		for i := range n {
			if b.skip {
				tx = size
			} else if len(f.txBlocks) > 0 {
				tx = n[i].tx
			}
			n[i] = neighbor{size: size, tx: tx, skip: btoi(b.skip), copied: true}
		}
	}
	edge(f.top[x/4:(x+w)/4], w, tw)
	edge(f.left[y/4:(y+h)/4], h, th)
	for p := 0; p <= 2*btoi(chroma); p++ {
		sx, sy := f.subsampling(p)
		f.copyBlock(p, (x>>sx)&^3, (y>>sy)&^3, max(4, w>>sx), max(4, h>>sy), dx, dy)
	}
	f.residual(b, w, h, tw, th, chroma)
}

// residual decodes the transforms of a block, of tw by th luma samples or
// f.txBlocks.
func (f *frame) residual(b *block, w, h, tw, th int, chroma bool) {
	x, y := b.x, b.y
	// Residuals are interleaved by 64x64 luma region, then by plane.
	for cy := y; cy < y+h; cy += 64 {
		for cx := x; cx < x+w; cx += 64 {
			for p := 0; p <= 2*btoi(chroma); p++ {
				if p == 0 && b.copied && len(f.txBlocks) > 0 {
					for _, t := range f.txBlocks {
						if t.x >= cx && t.x < cx+64 && t.y >= cy && t.y < cy+64 {
							f.decodeTransform(b, 0, t.x, t.y, t.w, t.h, w, h)
						}
					}
					continue
				}
				sx, sy := f.subsampling(p)
				px, py := (cx>>sx)&^3, (cy>>sy)&^3
				bw, bh := max(4, w>>sx), max(4, h>>sy)
				tx, ty := tw, th
				if p > 0 && !f.lossless {
					tx, ty = min(32, bw), min(32, bh)
				}
				for j := py; j < py+min(bh, 64>>sy) && j < f.planes[p].h; j += ty {
					for i := px; i < px+min(bw, 64>>sx) && i < f.planes[p].w; i += tx {
						f.decodeTransform(b, p, i, j, tx, ty, bw, bh)
					}
				}
			}
		}
	}
}
