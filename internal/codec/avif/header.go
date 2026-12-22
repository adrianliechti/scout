package avif

// The sequence and frame headers (AV1 §§5.5, 5.9), of still pictures and
// of the key frame that starts a sequence.

// sequence is what a sequence header says of the frame headers after it.
type sequence struct {
	reduced       bool // the frame headers leave out what a still picture has no use for
	idBits        int  // of the frame id (0: none)
	orderBits     int  // of the order hint
	screen, mv    int  // allow_screen_content_tools and force_integer_mv (2: each frame says)
	widthBits     int
	heightBits    int
	grain         bool // the frame headers have film grain parameters
	timing, equal bool // a decoder model, and equal_picture_interval
	removalBits   int
	presentBits   int
	points        []operatingPoint
}

type operatingPoint struct {
	layers int
	model  bool
}

const eachFrame = 2 // SELECT_SCREEN_CONTENT_TOOLS, SELECT_INTEGER_MV

func (f *frame) sequence(r *reader) {
	s := &f.seq
	profile := r.read(3)
	if profile > 2 {
		panic(invalid)
	}
	r.flag() // still_picture
	s.reduced = r.flag()
	s.screen, s.mv = eachFrame, eachFrame
	if s.reduced {
		r.read(5)
	} else {
		f.operatingPoints(r)
	}
	s.widthBits, s.heightBits = r.read(4)+1, r.read(4)+1
	if w, h := r.read(s.widthBits)+1, r.read(s.heightBits)+1; w != f.width || h != f.height {
		panic(invalid)
	}
	if !s.reduced && r.flag() {
		n := r.read(4) + 2
		s.idBits = n + r.read(3) + 1
	}
	f.sb = 64 << r.read(1)
	f.filter, f.edge = r.flag(), r.flag()
	if !s.reduced {
		r.read(4) // tools between frames
		if order := r.flag(); order {
			r.read(2)
			s.orderBits = 1
		}
		if !r.flag() {
			s.screen = r.read(1)
		}
		if s.screen > 0 && !r.flag() {
			s.mv = r.read(1)
		}
		if s.orderBits > 0 {
			s.orderBits = r.read(3) + 1
		}
	}
	f.superres, f.cdef, f.restoration = r.flag(), r.flag(), r.flag()
	f.color(r, profile)
	s.grain = r.flag()
	if !r.flag() {
		panic(invalid)
	}
}

// operatingPoints reads the timing and decoder models and the operating
// points.
func (f *frame) operatingPoints(r *reader) {
	s := &f.seq
	delayBits := 0
	if r.flag() { // timing_info
		r.read(32)
		r.read(32)
		if s.equal = r.flag(); s.equal {
			zeros := 0 // uvlc
			for !r.flag() {
				zeros++
			}
			if zeros < 32 {
				r.read(zeros)
			}
		}
		if s.timing = r.flag(); s.timing {
			delayBits = r.read(5) + 1
			r.read(32)
			s.removalBits, s.presentBits = r.read(5)+1, r.read(5)+1
		}
	}
	initial := r.flag()
	for range r.read(5) + 1 {
		p := operatingPoint{layers: r.read(12)}
		if r.read(5) > 7 {
			r.flag()
		}
		if s.timing {
			if p.model = r.flag(); p.model {
				r.read(delayBits)
				r.read(delayBits)
				r.flag()
			}
		}
		if initial && r.flag() {
			r.read(4)
		}
		s.points = append(s.points, p)
	}
}

// color reads color_config.
func (f *frame) color(r *reader, profile int) {
	f.depth = 8 + 2*r.read(1)
	if profile == 2 && f.depth == 10 && r.flag() {
		panic(unsupported) // 12 bits
	}
	f.mono = profile != 1 && r.flag()
	prim, tr := 2, 2
	f.matrix = 2
	if r.flag() {
		prim, tr, f.matrix = r.read(8), r.read(8), r.read(8)
	}
	switch {
	case f.mono:
		f.full = r.flag()
		return
	case prim == 1 && tr == 13 && f.matrix == 0:
		f.full = true
	default:
		f.full = r.flag()
		f.subX, f.subY = btoi(profile != 1), btoi(profile == 0)
		if f.subY != 0 {
			r.read(2)
		}
	}
	f.separateUV = r.flag()
}

// frameHeader reads the header of a key frame.
func (f *frame) frameHeader(r *reader) {
	s := &f.seq
	shown := true
	if !s.reduced {
		if r.flag() || r.read(2) != 0 { // show_existing_frame, another frame type
			panic(unsupported)
		}
		if shown = r.flag(); shown {
			if s.timing && !s.equal {
				r.read(s.presentBits)
			}
		} else {
			r.flag()
			r.flag()
		}
	}
	f.frozen = r.flag()
	f.screen = s.screen == 1 || s.screen == eachFrame && r.flag()
	if f.screen && s.mv == eachFrame {
		r.flag()
	}
	resized := false
	if !s.reduced {
		r.read(s.idBits)
		resized = r.flag()
		r.read(s.orderBits)
		if s.timing && r.flag() {
			for _, p := range s.points {
				if p.model && (p.layers == 0 || p.layers&1 != 0 && p.layers&(1<<8) != 0) {
					r.read(s.removalBits)
				}
			}
		}
		if !shown {
			if all := r.read(8) == 0xff; !all && s.orderBits > 0 {
				panic(unsupported)
			}
		}
	}
	if resized && (r.read(s.widthBits)+1 != f.width || r.read(s.heightBits)+1 != f.height) {
		panic(unsupported)
	}
	if f.superres && r.flag() {
		panic(unsupported)
	}
	if r.flag() { // render_size
		r.read(16)
		r.read(16)
	}
	f.intrabc = f.screen && r.flag()
	if !s.reduced && !f.frozen {
		r.flag() // disable_frame_end_update_cdf
	}
	f.tileInfo(r)
	f.quantization(r)
	if !f.allLossless && !f.intrabc {
		f.loopFilter(r)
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
			f.restorationInfo(r)
		}
	}
	f.selectTx = !f.allLossless && r.flag()
	f.reducedTx = r.flag()
	if s.grain && r.flag() {
		f.filmGrain(r)
	}
}

// loopFilter reads the levels of the deblocking filter.
func (f *frame) loopFilter(r *reader) {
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
}

// filmGrain reads the parameters of the film grain that a decoder may add
// (AV1 §5.9.30), and adds none: the tiles come after them.
func (f *frame) filmGrain(r *reader) {
	r.read(16)
	points := func(limit int) int {
		n := r.read(4)
		if n > limit {
			panic(invalid)
		}
		for range n {
			r.read(16)
		}
		return n
	}
	luma, cb, cr := points(14), 0, 0
	fromLuma := !f.mono && r.flag()
	if !f.mono && !fromLuma && !(f.subX == 1 && f.subY == 1 && luma == 0) {
		cb, cr = points(10), points(10)
	}
	r.read(2)
	lag := r.read(2)
	n := 2 * lag * (lag + 1)
	if luma > 0 {
		r.read(8 * n)
		n++
	}
	for _, c := range [...]int{cb, cr} {
		if fromLuma || c > 0 {
			for range n {
				r.read(8)
			}
		}
	}
	r.read(4)
	for _, c := range [...]int{cb, cr} {
		if c > 0 {
			r.read(25)
		}
	}
	r.read(2)
}
