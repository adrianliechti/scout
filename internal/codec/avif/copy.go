package avif

import "slices"

// Intra block copy (AV1 §§5.11.7, 7.10.2, 7.11.3): pictures of text and
// user interfaces predict blocks from others above and to the left. Such a
// block codes its residual as one of a video's inter frames does.

// copied is where a block, w by h, copies its samples from.
type copied struct {
	w, h   uint8
	on     bool
	dx, dy int16 // whole samples
}

type vector struct{ dx, dy, weight int }

// txBlock is a transform of a copied block.
type txBlock struct{ x, y, w, h int }

// copyVector reads where the block copies from, relative to a vector that
// the blocks around it suggest.
func (f *frame) copyVector(x, y, w, h int) (dx, dy int) {
	for _, v := range f.nearVectors(x/4, y/4, w/4, h/4) {
		dx, dy = v.dx, v.dy
		if dx != 0 || dy != 0 {
			break
		}
	}
	if dx == 0 && dy == 0 {
		if y < f.sb {
			dx = -f.sb - 256
		} else {
			dy = -f.sb
		}
	}
	joint := f.symbol(f.x.vector.joint[:])
	if joint >= 2 {
		dy += f.x.vector.axis[0].read(f)
	}
	if joint&1 != 0 {
		dx += f.x.vector.axis[1].read(f)
	}
	if x+dx < 0 || y+dy < 0 || x+dx+w > f.planes[0].w || y+dy+h > f.planes[0].h {
		panic(invalid)
	}
	return dx, dy
}

func (c *axisCDF) read(f *frame) int {
	neg := f.symbol(c.sign[:]) != 0
	class := f.symbol(c.class[:])
	v := 0
	if class == 0 {
		v = 1 + f.symbol(c.first[:])
	} else {
		for i := range class {
			v |= f.symbol(c.bits[i][:]) << i
		}
		v += 1<<class + 1
	}
	if neg {
		return -v
	}
	return v
}

// nearVectors gives the two likeliest vectors of the block at col, row, of
// cols by rows (all in units of 4 samples), from those of its neighbors.
func (f *frame) nearVectors(col, row, cols, rows int) []vector {
	var stack []vector
	stride, height := f.planes[0].w/4, f.planes[0].h/4
	add := func(c *copied, weight int) {
		if !c.on {
			return
		}
		for i := range stack {
			if v := &stack[i]; v.dx == int(c.dx) && v.dy == int(c.dy) {
				v.weight += weight
				return
			}
		}
		if len(stack) < 8 {
			stack = append(stack, vector{int(c.dx), int(c.dy), weight})
		}
	}
	point := func(col, row int) {
		if col >= 0 && row >= 0 && col < stride {
			if c := &f.copies[row*stride+col]; c.w != 0 {
				add(c, 4)
			}
		}
	}
	// scan reads the row of blocks (or the column, down) that is off above
	// (or left of) the block; reach is the farthest it looks. It gives how
	// far the blocks it found extend.
	scan := func(down bool, off, reach int) (done int) {
		n, at, end := cols, col, stride
		if down {
			n, at, end = rows, row, height
		}
		start := 0
		if off < -1 && !(at&1 != 0 && n < 2) {
			start = 1
		}
		for i := 0; i < min(n, end-at, 16); {
			c := (*copied)(nil)
			if down {
				c = &f.copies[(row+start+i)*stride+col+off]
			} else {
				c = &f.copies[(row+off)*stride+col+start+i]
			}
			size, depth := int(c.w/4), int(c.h/4)
			if down {
				size, depth = depth, size
			}
			step := min(n, size)
			if n >= 16 {
				step = max(4, step)
			} else if off < -1 {
				step = max(2, step)
			}
			weight := 2
			if n >= 2 && n <= size {
				inc := min(-reach+off+1, depth)
				weight = max(weight, inc)
				done = inc - off - 1
			}
			add(c, step*weight)
			i += step
		}
		return done
	}
	// the farthest rows and columns: 3 pairs, or 2 beside a block of 4 samples
	limit := func(n, at int) (reach, adjust int) {
		reach = -6
		if n < 2 {
			adjust = at & 1
			reach = -4 + adjust
		}
		return max(reach, -at), adjust
	}
	reachRow, adjustRow := limit(rows, row)
	reachCol, adjustCol := limit(cols, col)
	doneRows, doneCols := 0, 0
	if reachRow < 0 {
		doneRows = scan(false, -1, reachRow)
	}
	if reachCol < 0 {
		doneCols = scan(true, -1, reachCol)
	}
	if max(cols, rows) <= 16 {
		point(col+cols, row-1)
	}
	nearest := len(stack)
	point(col-1, row-1)
	for off := -3; off >= -5; off -= 2 {
		if o := off + adjustRow; -o <= -reachRow && -o > doneRows {
			doneRows = max(doneRows, scan(false, o, reachRow))
		}
		if o := off + adjustCol; -o <= -reachCol && -o > doneCols {
			doneCols = max(doneCols, scan(true, o, reachCol))
		}
	}
	for _, s := range [][]vector{stack[:nearest], stack[nearest:]} {
		slices.SortStableFunc(s, func(a, b vector) int { return b.weight - a.weight })
	}
	stack = stack[:min(2, len(stack))]
	const border = 16
	x, y, w, h := col*4+f.tileX, row*4+f.tileY, cols*4, rows*4
	for i := range stack {
		v := &stack[i]
		v.dx = max(-x-w-border, min(f.wholeW-x+border, v.dx))
		v.dy = max(-y-h-border, min(f.wholeH-y+border, v.dy))
	}
	return stack
}

// copyBlock predicts the block's samples in plane p, bw by bh at x, y.
func (f *frame) copyBlock(p, x, y, bw, bh, dx, dy int) {
	pl := &f.planes[p]
	sx, sy := f.subsampling(p)
	halfX, halfY := dx&sx, dy&sy
	dx, dy = dx>>sx, dy>>sy
	bw, bh = min(bw, pl.w-x), min(bh, pl.h-y)
	row := func(y int) []sample {
		y = max(0, min(pl.h-1, y))
		return pl.pix[y*pl.stride:][:pl.w]
	}
	for j := range bh {
		dst := pl.pix[(y+j)*pl.stride+x:][:bw]
		a := row(y + j + dy)
		if halfX|halfY == 0 && x+dx >= 0 && x+dx+bw <= pl.w {
			copy(dst, a[x+dx:])
			continue
		}
		b := row(y + j + dy + halfY)
		for i := range dst {
			i0 := max(0, min(pl.w-1, x+dx+i))
			i1 := max(0, min(pl.w-1, x+dx+i+halfX))
			dst[i] = (a[i0] + a[i1] + b[i0] + b[i1] + 2) >> 2
		}
	}
}

// splitTransforms reads the transforms of a copied block at x0, y0 whose
// longer side is size, or 64 (read_var_tx_size), into f.txBlocks.
func (f *frame) splitTransforms(x0, y0, size, x, y, w, h, depth int) {
	if x >= f.planes[0].w || y >= f.planes[0].h {
		return
	}
	if depth < 2 && max(w, h) > 4 {
		above, left := f.top[x/4].tx, f.left[y/4].tx
		if y == 0 && y0 == 0 {
			above = 64
		}
		if x == 0 && x0 == 0 {
			left = 64
		}
		ctx := 3*btoi(max(w, h) != size) + 6*(6-log2(size)) + btoi(above < w) + btoi(left < h)
		if f.symbol(f.x.split[ctx][:]) != 0 {
			sw, sh := w, h
			if w >= h {
				sw /= 2
			}
			if h >= w {
				sh /= 2
			}
			for j := 0; j < h; j += sh {
				for i := 0; i < w; i += sw {
					f.splitTransforms(x0, y0, size, x+i, y+j, sw, sh, depth+1)
				}
			}
			return
		}
	}
	for i := range w / 4 {
		f.top[x/4+i].tx = w
	}
	for i := range h / 4 {
		f.left[y/4+i].tx = h
	}
	f.txBlocks = append(f.txBlocks, txBlock{x, y, w, h})
}

// The sets of transform types of copied blocks, by their number.
var copyTypes = [...][]int{
	{identity, vertical, horizontal, verticalADST, horizontalADST, verticalFlip, horizontalFlip, dct,
		adstDCT, dctADST, flipDCT, dctFlip, adstADST, flipFlip, adstFlip, flipADST},
	{identity, vertical, horizontal, dct, adstDCT, dctADST, flipDCT, dctFlip, adstADST, flipFlip, adstFlip, flipADST},
	{identity, dct},
}

// copyTxType gives the transform type of a copied block's transform of w by
// h at x, y of plane p: luma's is read, chroma takes it from there.
func (f *frame) copyTxType(b *block, p, x, y, w, h int) int {
	if f.lossless || max(w, h) > 32 {
		return dct
	}
	set := 0
	if f.reducedTx || max(w, h) == 32 {
		set = 2
	} else if min(w, h) == 16 {
		set = 1
	}
	if p != 0 {
		sx, sy := f.subsampling(p)
		typ := int(f.types[max(b.y, y<<sy)/4*(f.planes[0].w/4)+max(b.x, x<<sx)/4])
		if !slices.Contains(copyTypes[set], typ) {
			return dct
		}
		return typ
	}
	if f.segments[b.segment].index == 0 {
		return dct
	}
	i := log2(min(w, h)) - 2
	c := &f.x.copyTypes
	switch set {
	case 0:
		return copyTypes[0][f.symbol(c.all[i][:])]
	case 1:
		return copyTypes[1][f.symbol(c.most[:])]
	}
	return copyTypes[2][f.symbol(c.two[i][:])]
}

type axisCDF struct {
	class [12]uint16
	sign  [3]uint16
	first [3]uint16
	bits  [10][3]uint16
}

type vectorCDF struct {
	joint [5]uint16
	axis  [2]axisCDF // rows, columns
}

type copyTypeCDF struct {
	all  [2][17]uint16
	most [13]uint16
	two  [4][3]uint16
}

var defaultAxis = axisCDF{
	class: [12]uint16{28672, 30976, 31858, 32320, 32551, 32656, 32740, 32757, 32762, 32767, 32768, 0},
	sign:  [3]uint16{16384, 32768, 0},
	first: [3]uint16{27648, 32768, 0},
	bits: [10][3]uint16{{17408, 32768, 0}, {17920, 32768, 0}, {18944, 32768, 0}, {20480, 32768, 0}, {22528, 32768, 0},
		{24576, 32768, 0}, {28672, 32768, 0}, {29952, 32768, 0}, {29952, 32768, 0}, {30720, 32768, 0}},
}

var defaultVector = vectorCDF{
	joint: [5]uint16{4096, 11264, 19328, 32768, 0},
	axis:  [2]axisCDF{defaultAxis, defaultAxis},
}

var defaultCopyTypes = copyTypeCDF{
	all: [2][17]uint16{
		{4458, 5560, 7695, 9709, 13330, 14789, 17537, 20266, 21504, 22848, 23934, 25474, 27727, 28915, 30631, 32768, 0},
		{1645, 2573, 4778, 5711, 7807, 8622, 10522, 15357, 17674, 20408, 22517, 25010, 27116, 28856, 30749, 32768, 0},
	},
	most: [13]uint16{770, 2421, 5225, 12907, 15819, 18927, 21561, 24089, 26595, 28526, 30529, 32768, 0},
	two:  [4][3]uint16{{16384, 32768, 0}, {4167, 32768, 0}, {1998, 32768, 0}, {748, 32768, 0}},
}

var defaultSplit = [21][3]uint16{
	{28581, 32768, 0}, {23846, 32768, 0}, {20847, 32768, 0}, {24315, 32768, 0}, {18196, 32768, 0}, {12133, 32768, 0},
	{18791, 32768, 0}, {10887, 32768, 0}, {11005, 32768, 0}, {27179, 32768, 0}, {20004, 32768, 0}, {11281, 32768, 0},
	{26549, 32768, 0}, {19308, 32768, 0}, {14224, 32768, 0}, {28015, 32768, 0}, {21546, 32768, 0}, {14400, 32768, 0},
	{28165, 32768, 0}, {22401, 32768, 0}, {16088, 32768, 0},
}
