package avif

// AV1 §§5.9.15, 5.11. Each start list includes the end of its last tile.
type tileLayout struct {
	cols, rows            []int
	bits, sizeBytes, next int
}

func ceilLog(n int) int { return log2(n-1) + 1 }

// ns(n) reads a symbol from a non-power-of-two alphabet.
func (r *reader) ns(n int) int {
	if n <= 1 {
		return 0
	}
	w := ceilLog(n)
	m := 1<<w - n
	x := r.read(w - 1)
	if x < m {
		return x
	}
	return (x << 1) - m + r.read(1)
}

func (f *frame) tileInfo(r *reader) {
	sb := f.sb
	cols, rows := (f.width+sb-1)/sb, (f.height+sb-1)/sb
	maxW, maxArea := 4096/sb, 4096*2304/(sb*sb)
	minCols := max(0, ceilLog(cols)-log2(maxW))
	minTiles := minCols
	for maxArea<<minTiles < cols*rows {
		minTiles++
	}
	uniform := r.flag()
	axis := func(total, pixels, minLog, limit int) ([]int, int, int) {
		var starts []int
		widest, step := 0, 0
		if uniform {
			for minLog < ceilLog(min(total, 64)) && r.flag() {
				minLog++
			}
			step = 1 + (total-1)>>minLog
		}
		for start := 0; start < total; {
			if len(starts) >= 64 {
				panic(invalid)
			}
			starts = append(starts, start*sb)
			if !uniform {
				step = 1 + r.ns(min(limit, total-start))
			}
			widest = max(widest, step)
			start += step
		}
		return append(starts, pixels), ceilLog(len(starts)), widest
	}
	t := &f.tiles
	var xbits, ybits, widest int
	t.cols, xbits, widest = axis(cols, f.width, minCols, maxW)
	area := cols * rows
	if minTiles > 0 {
		area >>= minTiles + 1
	}
	t.rows, ybits, _ = axis(rows, f.height, max(0, minTiles-xbits), max(1, area/widest))
	count := (len(t.cols) - 1) * (len(t.rows) - 1)
	if count > 512 {
		panic(unsupported)
	}
	t.bits = xbits + ybits
	if t.bits != 0 {
		if r.read(t.bits) >= count {
			panic(invalid)
		}
		t.sizeBytes = r.read(2) + 1
	}
}

func (f *frame) tileGroup(data cursor) bool {
	t := &f.tiles
	cols := len(t.cols) - 1
	count := cols * (len(t.rows) - 1)
	start, end := 0, count-1
	if count > 1 {
		r := reader{data: data}
		if r.flag() {
			start, end = r.read(t.bits), r.read(t.bits)
		}
		if r.read((-r.pos)&7) != 0 {
			panic(invalid)
		}
		data.take(r.pos / 8)
	}
	if start != t.next || end < start || end >= count {
		panic(invalid)
	}
	if start == 0 {
		f.wholeW, f.wholeH = (f.width+7)&^7, (f.height+7)&^7
		f.allocate()
	}
	for i := start; i <= end; i++ {
		n := len(data)
		if i < end {
			var size uint64
			for j, b := range data.take(t.sizeBytes) {
				size |= uint64(b) << (j * 8)
			}
			if size >= uint64(len(data)) {
				panic(invalid)
			}
			n = int(size) + 1
		}
		if n == 0 {
			panic(invalid)
		}
		buf := data.take(n)
		if count == 1 {
			f.decodeTile(buf)
			break
		}
		// Decode in tile-local coordinates with fresh entropy and prediction
		// contexts. Deblocking and CDEF run across the assembled frame.
		col, row := i%cols, i/cols
		x, y := t.cols[col], t.rows[row]
		tile := *f
		tile.tileX, tile.tileY = x, y
		tile.width, tile.height = t.cols[col+1]-x, t.rows[row+1]-y
		tile.allocate()
		tile.decodeTile(buf)
		f.placeTile(&tile, x, y)
	}
	t.next = end + 1
	return t.next == count
}

func (f *frame) placeTile(t *frame, x, y int) {
	for i := range f.channels() {
		sx, sy := f.subsampling(i)
		dst, src := &f.planes[i], &t.planes[i]
		ox, oy := x>>sx, y>>sy
		for j := range src.h {
			copy(dst.pix[(oy+j)*dst.stride+ox:], src.pix[j*src.stride:j*src.stride+src.w])
		}
		for j := range src.h / 4 {
			copy(dst.blocks[(oy/4+j)*(dst.w/4)+ox/4:], src.blocks[j*(src.w/4):(j+1)*(src.w/4)])
		}
	}
	stride, tw := (f.width+63)/64, (t.width+63)/64
	for j := range (t.height + 63) / 64 {
		copy(f.cdefIndex[(y/64+j)*stride+x/64:], t.cdefIndex[j*tw:(j+1)*tw])
	}
}
