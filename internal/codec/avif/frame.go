package avif

import "errors"

var (
	invalid     = errors.New("avif: invalid bitstream")
	unsupported = errors.New("avif: unsupported coding tool")
)

type frame struct {
	depth                                          int
	qm                                             [3]int
	tiles                                          tileLayout
	lumaW, lumaH                                   int
	width, height, sb, sub, matrix                 int
	full, mono, separateUV                         bool
	filter, edge, cdef, restoration, superres      bool
	screen, intrabc, selectTx, reducedTx, lossless bool
	dc, ac                                         [3]int
	level                                          [4]int
	sharpness, refDelta                            int
	cdefBits                                       int
	strengths                                      [8][2]int
	damping                                        int

	entropy
	m         modeCDF
	c         coeffCDF
	planes    [3]plane
	top, left []neighbor
	cdefIndex []int
}

func (f *frame) sequence(r *reader) {
	profile := r.read(3)
	if profile > 1 || !r.flag() || !r.flag() { // reduced still picture
		panic(unsupported)
	}
	r.read(5)
	wb, hb := r.read(4)+1, r.read(4)+1
	if w, h := r.read(wb)+1, r.read(hb)+1; w != f.width || h != f.height {
		panic(invalid)
	}
	f.sb = 64 << r.read(1)
	f.filter, f.edge = r.flag(), r.flag()
	f.superres, f.cdef, f.restoration = r.flag(), r.flag(), r.flag()
	f.depth = 8 + 2*r.read(1)
	f.mono = profile == 0 && r.flag()
	prim, tr := 2, 2
	f.matrix = 2
	if r.flag() {
		prim, tr, f.matrix = r.read(8), r.read(8), r.read(8)
	}
	switch {
	case f.mono:
		f.full = r.flag()
	case prim == 1 && tr == 13 && f.matrix == 0:
		f.full = true
	default:
		f.full = r.flag()
		if profile == 0 {
			f.sub = 1
			r.read(2)
		}
	}
	f.separateUV = !f.mono && r.flag()
	if r.flag() { // film grain
		panic(unsupported)
	}
	if !r.flag() {
		panic(invalid)
	}
}

// frameHeader reads an intra frame with no inter-frame tools.
func (f *frame) frameHeader(r *reader) {
	f.frozen = r.flag()
	f.screen = r.flag()
	if f.screen { // force_integer_mv
		r.flag()
	}
	if f.superres && r.flag() {
		panic(unsupported)
	}
	if r.flag() {
		r.read(16)
		r.read(16)
	}
	f.intrabc = f.screen && r.flag()
	f.tileInfo(r)
	q := r.read(8)
	f.dc[0] = r.delta()
	if !f.mono {
		diff := f.separateUV && r.flag()
		f.dc[1], f.ac[1] = r.delta(), r.delta()
		f.dc[2], f.ac[2] = f.dc[1], f.ac[1]
		if diff {
			f.dc[2], f.ac[2] = r.delta(), r.delta()
		}
	}
	f.qm = [3]int{15, 15, 15}
	if r.flag() {
		f.qm[0], f.qm[1] = r.read(4), r.read(4)
		f.qm[2] = f.qm[1]
		if f.separateUV {
			f.qm[2] = r.read(4)
		}
	}
	if r.flag() || q > 0 && r.flag() { // segmentation, delta q
		panic(unsupported)
	}
	f.lossless = q == 0 && f.dc == [3]int{} && f.ac == [3]int{}
	dc, ac := &dcQuant, &acQuant
	if f.depth == 10 {
		dc, ac = &dcQuant10, &acQuant10
	}
	for p := range 3 {
		f.dc[p] = dc[max(0, min(255, q+f.dc[p]))]
		f.ac[p] = ac[max(0, min(255, q+f.ac[p]))]
	}
	if !f.lossless && !f.intrabc {
		f.level[0], f.level[1] = r.read(6), r.read(6)
		if !f.mono && f.level[0]+f.level[1] != 0 {
			f.level[2], f.level[3] = r.read(6), r.read(6)
		}
		f.sharpness = r.read(3)
		if r.flag() {
			f.refDelta = 1
			if r.flag() {
				for i := range 10 {
					if r.flag() {
						d := int(int8(r.read(7)<<1)) >> 1
						if i == 0 {
							f.refDelta = d
						}
					}
				}
			}
		}
		if f.cdef {
			f.damping = 3 + r.read(2)
			f.cdefBits = r.read(2)
			for i := range 1 << f.cdefBits {
				f.strengths[i][0] = r.read(6)
				if !f.mono {
					f.strengths[i][1] = r.read(6)
				}
			}
		}
		if f.restoration {
			for range f.channels() {
				if r.read(2) != 0 {
					panic(unsupported)
				}
			}
		}
	}
	f.selectTx = !f.lossless && r.flag()
	f.reducedTx = r.flag()
	f.m = defaultMode
	f.c = defaultCoeff[btoi(q > 20)+btoi(q > 60)+btoi(q > 120)]
}

func (f *frame) channels() int {
	if f.mono {
		return 1
	}
	return 3
}

func (f *frame) allocate() {
	w, h := (f.width+7)&^7, (f.height+7)&^7
	f.top = make([]neighbor, w/4+32)
	f.left = make([]neighbor, h/4+32)
	f.cdefIndex = make([]int, ((w+63)/64)*((h+63)/64))
	for i := range f.cdefIndex {
		f.cdefIndex[i] = -1
	}
	for i := range f.channels() {
		s := min(1, i) * f.sub
		p := &f.planes[i]
		p.depth = f.depth
		p.w, p.h = w>>s, h>>s
		p.stride = p.w + 64
		p.pix = make([]sample, p.stride*(p.h+64))
		p.top = make([]context, p.w/4+16)
		p.left = make([]context, p.h/4+16)
		p.blocks = make([]txInfo, (p.w/4)*(p.h/4))
	}
}

func (f *frame) decodeTile(data []byte) {
	w, h := f.planes[0].w, f.planes[0].h
	f.start(data)
	for y := 0; y < h; y += f.sb {
		clear(f.left[y/4 : y/4+f.sb/4])
		for i := range f.channels() {
			clear(f.planes[i].left)
		}
		for x := 0; x < w; x += f.sb {
			f.partition(x, y, f.sb)
		}
	}
	f.finish()
}

func (f *frame) postprocess() {
	f.filterFrame()
	if f.damping != 0 {
		f.enhance()
	}
}
