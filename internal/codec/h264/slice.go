package h264

const (
	sliceP = iota
	sliceB
	sliceI
)

// slice is a slice's header (7.3.3), and what its macroblocks need of it.
type slice struct {
	kind     int
	idr      bool
	ref      bool // nal_ref_idc isn't 0
	first    int  // its first macroblock
	sps      *sps
	pps      *pps
	levels   *levelScale
	frameNum int
	idrID    int
	poc      [2]int // pic_order_cnt_lsb, delta_pic_order_cnt_bottom; or delta_pic_order_cnt
	spatial  bool   // direct_spatial_mv_pred_flag
	numRef   [2]int
	changes  [2][]listChange
	logWD    [2]uint // of luma and of chroma
	weights  [2][32][3]weight
	marks    []mark
	sliding  bool // adaptive_ref_pic_marking_mode_flag is 0
	longIDR  bool
	table    int // of CABAC's contexts
	qp       int

	noDeblock    bool
	deblockIn    bool // only edges within the slice
	alpha, beta  int
	refs         [2][32]*picture
	ids          [2][33]int32  // the numbers of refs, by index plus 1
	implicit     [32][32]int32 // the weight of list 1, of 64
	weighted     bool          // explicit weights
	weightedBi   bool          // implicit ones
	temporal     [32]int32     // DistScaleFactor by index in list 0
	temporalLong [32]bool      // those without one
	colZero      bool          // the first of list 1 is a short-term reference
}

type listChange struct{ op, value int }

type weight struct{ w, o int32 }

// mark is a memory_management_control_operation.
type mark struct{ op, a, b int }

func readSlice(r *reader, typ, refIdc int, params func(pps int) (*sps, *pps)) (*slice, error) {
	s := &slice{idr: typ == 5, ref: refIdc != 0}
	s.first = r.ue()
	kind := r.ue() % 5
	if kind > sliceI {
		return nil, unsupported("switching slices")
	}
	s.kind = kind
	s.sps, s.pps = params(r.ue())
	if s.pps == nil || s.sps == nil || r.over() {
		return nil, errCorrupt
	}
	sps, pps := s.sps, s.pps
	if sps.unsupportedBy != nil {
		return nil, sps.unsupportedBy
	}
	if pps.groups > 1 {
		return nil, unsupported("slice groups")
	}
	s.levels = pps.scale(sps)
	s.frameNum = r.u(sps.frameNumBits)
	if !sps.framesOnly && (r.flag() || sps.adaptive) {
		return nil, unsupported("interlaced")
	}
	if s.idr {
		s.idrID = r.ue()
	}
	switch {
	case sps.pocType == 0:
		s.poc[0] = r.u(sps.pocBits)
		if pps.pocPresent {
			s.poc[1] = r.se()
		}
	case sps.pocType == 1 && !sps.pocDeltaZero:
		s.poc[0] = r.se()
		if pps.pocPresent {
			s.poc[1] = r.se()
		}
	}
	if pps.redundant && r.ue() > 0 {
		return nil, nil
	}
	if kind == sliceB {
		s.spatial = r.flag()
	}
	if kind != sliceI {
		s.numRef = pps.refs
		if r.flag() {
			s.numRef[0] = r.ue() + 1
			if kind == sliceB {
				s.numRef[1] = r.ue() + 1
			}
		}
		if kind == sliceP {
			s.numRef[1] = 0
		}
		if s.numRef[0] > 32 || s.numRef[1] > 32 {
			return nil, errCorrupt
		}
		for l := range 1 + kind {
			if !r.flag() {
				continue
			}
			for !r.over() {
				op := r.ue()
				if op > 2 {
					break
				}
				s.changes[l] = append(s.changes[l], listChange{op, r.ue()})
			}
		}
	}
	s.weighted = kind == sliceP && pps.weightedP || kind == sliceB && pps.weightedB == 1
	s.weightedBi = kind == sliceB && pps.weightedB == 2
	if s.weighted {
		s.readWeights(r)
	}
	if s.ref {
		if s.idr {
			r.flag()
			s.longIDR = r.flag()
		} else if s.sliding = !r.flag(); !s.sliding {
			for !r.over() {
				m := mark{op: r.ue()}
				if m.op == 0 {
					break
				}
				if m.op != 5 {
					m.a = r.ue()
				}
				if m.op == 3 {
					m.b = r.ue()
				}
				s.marks = append(s.marks, m)
			}
		}
	}
	if pps.cabac && kind != sliceI {
		s.table = 1 + r.ue()
	}
	s.qp = pps.qp + r.se()
	if pps.deblockControl {
		idc := r.ue()
		s.noDeblock, s.deblockIn = idc == 1, idc == 2
		if !s.noDeblock {
			s.alpha, s.beta = r.se()*2, r.se()*2
		}
	}
	if r.over() || s.table > 3 || s.first >= sps.mbW*sps.mbH || s.qp > 51 || s.qp < -6*(sps.depthY-8) ||
		max(s.alpha, -s.alpha, s.beta, -s.beta) > 12 {
		return nil, errCorrupt
	}
	return s, nil
}

// readWeights reads the pred_weight_table().
func (s *slice) readWeights(r *reader) {
	s.logWD[0] = uint(r.ue() & 7)
	if s.sps.chroma {
		s.logWD[1] = uint(r.ue() & 7)
	}
	for l := range 1 + s.kind {
		for i := range s.numRef[l] {
			w := &s.weights[l][i]
			w[0].w, w[1].w, w[2].w = 1<<s.logWD[0], 1<<s.logWD[1], 1<<s.logWD[1]
			if r.flag() {
				w[0] = weight{int32(r.se()), int32(r.se()) << (s.sps.depthY - 8)}
			}
			if s.sps.chroma && r.flag() {
				for k := 1; k < 3; k++ {
					w[k] = weight{int32(r.se()), int32(r.se()) << (s.sps.depthC - 8)}
				}
			}
		}
	}
}

// startsPicture tells whether s is the first slice of another picture than
// that of the slice before it (7.4.1.2.4).
func (s *slice) startsPicture(last *slice) bool {
	return last == nil || s.frameNum != last.frameNum || s.pps.sps != last.pps.sps || s.sps != last.sps ||
		s.ref != last.ref || s.idr != last.idr || s.idrID != last.idrID || s.poc != last.poc
}
