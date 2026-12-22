package avif

import _ "embed"

// AV1 §9.5.3 Quantizer_Matrix[15][2][3344], one byte per entry in
// specification order (level, luma/chroma, transform, coefficient).
//
//go:embed quant.bin
var quantMatrices string

// segment is a segment of the blocks: features that replace or change the
// frame's quantizer and deblocking levels.
type segment struct {
	on       [8]bool
	value    [8]int
	index    int // the quantizer index, without the blocks' own changes
	lossless bool
}

// The features of a segment: 1 to 4 are the levels of the deblocking filter.
const (
	segQuantizer = 0
	segSkip      = 6
)

// quantization reads the quantizer, the segments and what blocks may
// change (AV1 §§5.9.12-5.9.18).
func (f *frame) quantization(r *reader) {
	f.base = r.read(8)
	f.dcDelta[0] = r.delta()
	if !f.mono {
		diff := f.separateUV && r.flag()
		f.dcDelta[1], f.acDelta[1] = r.delta(), r.delta()
		f.dcDelta[2], f.acDelta[2] = f.dcDelta[1], f.acDelta[1]
		if diff {
			f.dcDelta[2], f.acDelta[2] = r.delta(), r.delta()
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
	if f.segmented = r.flag(); f.segmented {
		f.readSegments(r)
	}
	if f.base > 0 {
		f.deltaQ = r.flag()
	}
	if f.deltaQ {
		f.deltaQShift = r.read(2)
		if !f.intrabc {
			f.deltaLF = r.flag()
		}
		if f.deltaLF {
			f.deltaLFShift = r.read(2)
			f.deltaLFMulti = r.flag()
		}
	}
	f.allLossless = true
	for i := range f.segments {
		s := &f.segments[i]
		s.index = f.base
		if s.on[segQuantizer] {
			s.index = max(0, min(255, f.base+s.value[segQuantizer]))
		}
		s.lossless = s.index == 0 && f.dcDelta == [3]int{} && f.acDelta == [3]int{}
		if i == 0 || f.segmented {
			f.allLossless = f.allLossless && s.lossless
		}
	}
	f.m, f.x = defaultMode, defaultExtra
	f.c = defaultCoeff[btoi(f.base > 20)+btoi(f.base > 60)+btoi(f.base > 120)]
	f.current, f.steps = f.base, -1
	f.quantizer(0)
}

func (f *frame) readSegments(r *reader) {
	for i := range f.segments {
		s := &f.segments[i]
		for j, bits := range [...]int{8, 6, 6, 6, 6, 3, 0, 0} {
			if s.on[j] = r.flag(); !s.on[j] {
				continue
			}
			limit := [...]int{255, 63, 63, 63, 63, 7, 0, 0}[j]
			v := 0
			if j < 5 {
				if v = r.read(bits + 1); v>>bits != 0 {
					v -= 2 << bits
				}
			} else {
				v = r.read(bits)
				f.segmentFirst = true
			}
			s.value[j] = max(-limit, min(limit, v))
			f.lastSegment = i
		}
	}
}

// quantizer selects the steps of a block of segment seg.
func (f *frame) quantizer(seg int) {
	s := &f.segments[seg]
	f.lossless = s.lossless
	q := s.index
	if f.deltaQ {
		q = f.current
		if s.on[segQuantizer] {
			q = max(0, min(255, q+s.value[segQuantizer]))
		}
	}
	if q == f.steps {
		return
	}
	f.steps = q
	dc, ac := &dcQuant, &acQuant
	if f.depth == 10 {
		dc, ac = &dcQuant10, &acQuant10
	}
	for p := range 3 {
		f.dc[p] = dc[max(0, min(255, q+f.dcDelta[p]))]
		f.ac[p] = ac[max(0, min(255, q+f.acDelta[p]))]
	}
}

// segmentOf reads the segment of the block at x, y, which the segments of
// the blocks around it predict (AV1 §5.11.9).
func (f *frame) segmentOf(x, y int, skip bool) int {
	if !f.segmented {
		return 0
	}
	at := func(x, y int) int {
		if x < 0 || y < 0 {
			return -1
		}
		return int(f.planes[0].atBlock(x, y).segment)
	}
	corner, above, left := at(x-1, y-1), at(x, y-1), at(x-1, y)
	pred := left
	switch {
	case above < 0:
		pred = max(0, left)
	case left < 0 || corner == above:
		pred = above
	}
	if skip {
		return pred
	}
	ctx := 0
	switch {
	case corner < 0:
	case corner == above && corner == left:
		ctx = 2
	case corner == above || corner == left || above == left:
		ctx = 1
	}
	d, n := f.symbol(f.x.segment[ctx][:]), f.lastSegment+1
	near := pred + (d+1)>>1 // the segments around pred alternate
	if d&1 == 0 {
		near = pred - d>>1
	}
	v := d
	switch {
	case pred == 0:
	case pred >= n-1:
		v = n - d - 1
	case 2*pred < n:
		if d <= 2*pred {
			v = near
		}
	case d <= 2*(n-pred-1):
		v = near
	default:
		v = n - (d + 1)
	}
	return max(0, min(f.lastSegment, v))
}

// blockDelta reads a change of the quantizer or of a deblocking level.
func (f *frame) blockDelta(cdf []uint16) int {
	v := f.symbol(cdf)
	if v == 3 {
		n := f.literal(3) + 1
		v = f.literal(n) + 1<<n + 1
	}
	if v != 0 && f.literal(1) != 0 {
		v = -v
	}
	return v
}

// blockDeltas reads the changes that the first block of a superblock makes
// to the quantizer and to the deblocking levels.
func (f *frame) blockDeltas() {
	if !f.readDeltas {
		return
	}
	f.readDeltas = false
	if d := f.blockDelta(f.x.deltaQ[:]); d != 0 {
		f.current = max(1, min(255, f.current+d<<f.deltaQShift))
	}
	if !f.deltaLF {
		return
	}
	n := 1
	if f.deltaLFMulti {
		n = 4
		if f.mono {
			n = 2
		}
	}
	for i := range n {
		cdf := f.x.deltaLF[:]
		if f.deltaLFMulti {
			cdf = f.x.deltaLFMulti[i][:]
		}
		f.levelDelta[i] = max(-63, min(63, f.levelDelta[i]+f.blockDelta(cdf)<<f.deltaLFShift))
	}
}

// filterLevel is the deblocking level of a block of segment seg for the
// vertical (0) or horizontal (1) edges of plane p (AV1 §7.14.4).
func (f *frame) filterLevel(p, pass, seg int) uint8 {
	i := pass
	if p > 0 {
		i = p + 1
	}
	level := f.level[i]
	if p == 0 && f.level[0]+f.level[1] == 0 || p > 0 && level == 0 {
		return 0
	}
	if f.deltaLF {
		level = max(0, min(63, level+f.levelDelta[i*btoi(f.deltaLFMulti)]))
	}
	if s := &f.segments[seg]; s.on[1+i] {
		level = max(0, min(63, level+s.value[1+i]))
	}
	return uint8(max(0, min(63, level+f.refDelta<<(level>>5))))
}

// Qm_Offset by log2(width)-2 and log2(height)-2. A 64-point axis
// transmits only the first 32 frequencies.
func (f *frame) quantMatrix(typ, p, w, h int) string {
	level := f.qm[p]
	if level == 15 || typ >= identity || f.lossless {
		return ""
	}
	offsets := [4][4]int{
		{0, 1360, 2704, 0},
		{1392, 16, 1424, 2832},
		{2768, 1552, 80, 1680},
		{0, 3088, 2192, 336},
	}
	w, h = min(w, 32), min(h, 32)
	start := (level*2+min(p, 1))*3344 + offsets[log2(w)-2][log2(h)-2]
	return quantMatrices[start : start+w*h]
}

// extraCDF are the probabilities of what few pictures use.
type extraCDF struct {
	segment         [3][9]uint16
	deltaQ, deltaLF [5]uint16
	deltaLFMulti    [4][5]uint16
	wiener, guided  [3]uint16
	restoration     [4]uint16
	vector          vectorCDF
	split           [21][3]uint16
	copyTypes       copyTypeCDF
}

var defaultExtra = extraCDF{
	segment: [3][9]uint16{
		{5622, 7893, 16093, 18233, 27809, 28373, 32533, 32768, 0},
		{14274, 18230, 22557, 24935, 29980, 30851, 32344, 32768, 0},
		{27527, 28487, 28723, 28890, 32397, 32647, 32679, 32768, 0},
	},
	deltaQ:  [5]uint16{28160, 32120, 32677, 32768, 0},
	deltaLF: [5]uint16{28160, 32120, 32677, 32768, 0},
	deltaLFMulti: [4][5]uint16{
		{28160, 32120, 32677, 32768, 0}, {28160, 32120, 32677, 32768, 0},
		{28160, 32120, 32677, 32768, 0}, {28160, 32120, 32677, 32768, 0},
	},
	wiener:      [3]uint16{11570, 32768, 0},
	guided:      [3]uint16{16855, 32768, 0},
	restoration: [4]uint16{9413, 22581, 32768, 0},
	vector:      defaultVector,
	split:       defaultSplit,
	copyTypes:   defaultCopyTypes,
}
