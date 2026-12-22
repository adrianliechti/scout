package avif

import "errors"

var (
	invalid     = errors.New("avif: invalid bitstream")
	unsupported = errors.New("avif: unsupported coding tool")
)

type frame struct {
	seq           sequence
	depth         int
	width, height int // of the frame, or the tile
	tileX, tileY  int // where the tile is in the frame
	wholeW        int // the frame's size, to a multiple of 8
	wholeH        int
	sb            int // the superblocks' size
	subX, subY    int // the chroma planes have half the samples (1) or all (0)
	matrix        int
	full, mono    bool
	separateUV    bool
	tiles         tileLayout

	filter, edge, cdef, restoration, superres bool // the sequence may use them
	screen, intrabc, selectTx, reducedTx      bool

	// the quantizer (quant.go)
	base             int // the frame's index
	dcDelta, acDelta [3]int
	qm               [3]int
	segmented        bool
	segmentFirst     bool // blocks have their segment before their skip flag
	lastSegment      int
	segments         [8]segment
	deltaQ, deltaLF  bool // superblocks change the index, and the deblocking levels
	deltaLFMulti     bool
	deltaQShift      int
	deltaLFShift     int
	allLossless      bool

	// the deblocking filter, CDEF and loop restoration
	level     [4]int
	sharpness int
	refDelta  int
	cdefBits  int
	strengths [8][2]int
	damping   int
	restore   [3]restoration

	// a tile's state
	entropy
	m          modeCDF
	c          coeffCDF
	x          extraCDF
	readDeltas bool
	current    int // the superblock's quantizer index
	levelDelta [4]int
	steps      int // the index dc and ac are of
	dc, ac     [3]int
	lossless   bool // the block's segment
	lastUnit   [3]restorationUnit
	lumaW      int
	lumaH      int

	// scratch space of the transforms and of prediction
	levels [levelStride * (32 + 4)]uint8 // all 0 between transforms
	coeff  [64 * 32]int32
	output [64 * 64]int32
	edges  [2]edge

	planes    [3]plane
	top, left []neighbor
	cdefIndex []int

	// with intra block copy, by units of 4 samples
	copies   []copied
	types    []uint8 // of the luma transforms
	txBlocks []txBlock
}

func (f *frame) channels() int {
	if f.mono {
		return 1
	}
	return 3
}

// subsampling gives the shifts from the frame's samples to those of plane p.
func (f *frame) subsampling(p int) (x, y int) {
	if p == 0 {
		return 0, 0
	}
	return f.subX, f.subY
}

func (f *frame) allocate() {
	w, h := (f.width+7)&^7, (f.height+7)&^7
	f.top = make([]neighbor, w/4+32)
	f.left = make([]neighbor, h/4+32)
	f.cdefIndex = make([]int, ((w+63)/64)*((h+63)/64))
	for i := range f.cdefIndex {
		f.cdefIndex[i] = -1
	}
	if f.intrabc {
		f.copies, f.types = make([]copied, w/4*(h/4)), make([]uint8, w/4*(h/4))
		f.txBlocks = nil
	}
	for i := range f.channels() {
		sx, sy := f.subsampling(i)
		p := &f.planes[i]
		p.depth = f.depth
		p.w, p.h = w>>sx, h>>sy
		p.stride = p.w + 64
		p.all = make([]sample, p.stride*(planeEdge+p.h+64))
		p.pix = p.all[planeEdge*(p.stride+1):]
		p.top = make([]context, p.w/4+16)
		p.left = make([]context, p.h/4+16)
		p.blocks = make([]txInfo, (p.w/4)*(p.h/4))
	}
}

func (f *frame) decodeTile(data []byte) {
	w, h := f.planes[0].w, f.planes[0].h
	f.start(data)
	f.current, f.levelDelta = f.base, [4]int{}
	for i := range f.lastUnit {
		f.lastUnit[i] = restorationUnit{wiener: [2][3]int{{3, -7, 15}, {3, -7, 15}}, guided: [2]int{-32, 31}}
	}
	for y := 0; y < h; y += f.sb {
		clear(f.left[y/4 : y/4+f.sb/4])
		for i := range f.channels() {
			clear(f.planes[i].left)
		}
		for x := 0; x < w; x += f.sb {
			f.readDeltas = f.deltaQ
			f.readRestoration(x, y)
			f.partition(x, y, f.sb)
		}
	}
	f.finish()
}

func (f *frame) postprocess() {
	f.filterFrame()
	var before [3][]sample
	for i := range before {
		before[i] = f.planes[i].pix
	}
	if f.damping != 0 {
		f.enhance()
	}
	f.restoreFrame(before)
}
