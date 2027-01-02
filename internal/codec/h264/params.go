package h264

import (
	"errors"
	"fmt"
)

// errCorrupt is for streams that don't make sense.
var errCorrupt = errors.New("corrupt H.264 stream")

type unsupported string

func (u unsupported) Error() string { return "unsupported H.264 stream: " + string(u) }

// sps is a sequence parameter set (7.3.2.1.1).
type sps struct {
	profile       int
	chroma        bool // 4:2:0, and not monochrome
	depthY        int
	depthC        int
	lists         scalingLists
	frameNumBits  int
	pocType       int
	pocBits       int
	pocDeltaZero  bool // delta_pic_order_always_zero_flag
	pocNonRef     int  // offset_for_non_ref_pic
	pocBottom     int  // offset_for_top_to_bottom_field
	pocCycle      []int
	refFrames     int
	gaps          bool
	mbW, mbH      int
	framesOnly    bool
	adaptive      bool // mb_adaptive_frame_field_flag
	direct8x8     bool
	crop          [4]int // left, right, top, bottom, in luma samples
	maxDecFrames  int
	unsupportedBy error
}

// pps is a picture parameter set (7.3.2.2).
type pps struct {
	sps            int
	cabac          bool
	pocPresent     bool // bottom_field_pic_order_in_frame_present_flag
	groups         int
	refs           [2]int
	weightedP      bool
	weightedB      int
	qp             int
	qpC            [2]int
	deblockControl bool
	constrained    bool // constrained_intra_pred_flag
	redundant      bool
	transform8x8   bool
	lists          scalingLists
	levels         *levelScale // for the SPS it was last used with
	levelsOf       *sps
}

// scalingLists are the scaling matrices a parameter set gives: 6 of 4x4, for
// Y, Cb and Cr in intra and in inter macroblocks, and 2 of 8x8, for Y. They
// are in scan order; nil ones fall back.
type scalingLists struct {
	present bool
	given   [8][]uint8
}

var (
	defaultIntra4 = []uint8{6, 13, 13, 20, 20, 20, 28, 28, 28, 28, 32, 32, 32, 37, 37, 42}
	defaultInter4 = []uint8{10, 14, 14, 20, 20, 20, 24, 24, 24, 24, 27, 27, 27, 30, 30, 34}
	defaultIntra8 = []uint8{6, 10, 10, 13, 11, 13, 16, 16, 16, 16, 18, 18, 18, 18, 18, 23, 23, 23, 23, 23, 23, 25, 25, 25, 25, 25, 25, 25, 27, 27, 27, 27,
		27, 27, 27, 27, 29, 29, 29, 29, 29, 29, 29, 31, 31, 31, 31, 31, 31, 33, 33, 33, 33, 33, 36, 36, 36, 36, 38, 38, 38, 40, 40, 42}
	defaultInter8 = []uint8{9, 13, 13, 15, 13, 15, 17, 17, 17, 17, 19, 19, 19, 19, 19, 21, 21, 21, 21, 21, 21, 22, 22, 22, 22, 22, 22, 22, 24, 24, 24, 24,
		24, 24, 24, 24, 25, 25, 25, 25, 25, 25, 25, 27, 27, 27, 27, 27, 27, 28, 28, 28, 28, 28, 30, 30, 30, 30, 32, 32, 32, 33, 33, 35}
	defaultLists = [8][]uint8{defaultIntra4, defaultIntra4, defaultIntra4, defaultInter4, defaultInter4, defaultInter4, defaultIntra8, defaultInter8}
)

func (r *reader) scaling(n int) (s scalingLists) {
	s.present = true
	for i := range n {
		if !r.flag() {
			continue
		}
		size := 16
		if i >= 6 {
			size = 64
		}
		list := make([]uint8, size)
		last, next := 8, 8
		for j := range list {
			if next != 0 {
				next = (last + r.se() + 256) & 255
				if j == 0 && next == 0 {
					list = defaultLists[i]
					break
				}
			}
			if next != 0 {
				last = next
			}
			list[j] = uint8(last)
		}
		if i < 8 {
			s.given[i] = list
		}
	}
	return s
}

// resolve returns the lists in use, falling back to those of base for the
// first of each kind and to the one before for the others.
func (s *scalingLists) resolve(base [8][]uint8) (out [8][]uint8) {
	for i, list := range s.given {
		switch {
		case list != nil:
			out[i] = list
		case i == 0 || i == 3 || i >= 6:
			out[i] = base[i]
		default:
			out[i] = out[i-1]
		}
	}
	return out
}

func readSPS(r *reader) (id int, s *sps, err error) {
	s = &sps{chroma: true, depthY: 8, depthC: 8}
	s.profile = r.u(8)
	r.u(16)
	id = r.ue()
	switch s.profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		format := r.ue()
		if format == 3 && r.flag() {
			s.unsupportedBy = unsupported("separate color planes")
		}
		if format > 1 {
			s.unsupportedBy = unsupported([]string{"", "", "4:2:2", "4:4:4"}[min(format, 3)])
		}
		s.chroma = format != 0
		s.depthY, s.depthC = 8+r.ue(), 8+r.ue()
		if r.flag() {
			s.unsupportedBy = unsupported("lossless")
		}
		if r.flag() {
			n := 8
			if format == 3 {
				n = 12
			}
			s.lists = r.scaling(n)
		}
	}
	s.frameNumBits = 4 + r.ue()
	switch s.pocType = r.ue(); s.pocType {
	case 0:
		s.pocBits = 4 + r.ue()
	case 1:
		s.pocDeltaZero = r.flag()
		s.pocNonRef, s.pocBottom = r.se(), r.se()
		n := r.ue()
		for i := 0; i < n && n < 256; i++ {
			s.pocCycle = append(s.pocCycle, r.se())
		}
	}
	s.refFrames = r.ue()
	s.gaps = r.flag()
	s.mbW, s.mbH = r.ue()+1, r.ue()+1
	if s.framesOnly = r.flag(); !s.framesOnly {
		s.mbH *= 2
		s.adaptive = r.flag()
	}
	s.direct8x8 = r.flag()
	if r.flag() {
		ux, uy := 2, 2
		if !s.chroma {
			ux, uy = 1, 1
		}
		if !s.framesOnly {
			uy *= 2
		}
		s.crop = [4]int{r.ue() * ux, r.ue() * ux, r.ue() * uy, r.ue() * uy}
	}
	if r.over() || id > 31 || s.frameNumBits > 16 || s.pocBits > 16 || s.pocType > 2 || s.refFrames > 16 ||
		s.mbW > 1<<12 || s.mbH > 1<<12 || s.mbW*s.mbH > 1<<18 ||
		s.crop[0]+s.crop[1] >= s.mbW*16 || s.crop[2]+s.crop[3] >= s.mbH*16 {
		return 0, nil, errCorrupt
	}
	if max(s.depthY, s.depthC) > 10 || s.chroma && s.depthY != s.depthC {
		s.unsupportedBy = unsupported(fmt.Sprint(s.depthY, " and ", s.depthC, " bits"))
	}
	return id, s, nil
}

func readPPS(r *reader) (id int, p *pps, err error) {
	id = r.ue()
	p = &pps{sps: r.ue()}
	p.cabac, p.pocPresent = r.flag(), r.flag()
	if p.groups = r.ue() + 1; p.groups > 1 { // (slices that use it are refused)
		return id, p, nil
	}
	p.refs = [2]int{r.ue() + 1, r.ue() + 1}
	p.weightedP, p.weightedB = r.flag(), r.u(2)
	p.qp = 26 + r.se()
	r.se()
	p.qpC[0] = r.se()
	p.qpC[1] = p.qpC[0]
	p.deblockControl, p.constrained, p.redundant = r.flag(), r.flag(), r.flag()
	if r.more() {
		p.transform8x8 = r.flag()
		if r.flag() {
			n := 6
			if p.transform8x8 {
				n = 8
			}
			p.lists = r.scaling(n)
		}
		p.qpC[1] = r.se()
	}
	if r.over() || id > 255 || p.sps > 31 || p.refs[0] > 32 || p.refs[1] > 32 || p.weightedB > 2 {
		return 0, nil, errCorrupt
	}
	return id, p, nil
}

// levelScale is what coefficients are multiplied with (8.5.9) by list and
// qP, shifted left by qP/6.
type levelScale struct {
	b4 [6][64][16]int32
	b8 [2][64][64]int32
}

var (
	zigzag4 = [16]uint8{0, 1, 4, 8, 5, 2, 3, 6, 9, 12, 13, 10, 7, 11, 14, 15}
	zigzag8 = [64]uint8{
		0, 1, 8, 16, 9, 2, 3, 10, 17, 24, 32, 25, 18, 11, 4, 5, 12, 19, 26, 33, 40, 48, 41, 34, 27, 20, 13, 6, 7, 14, 21, 28,
		35, 42, 49, 56, 57, 50, 43, 36, 29, 22, 15, 23, 30, 37, 44, 51, 58, 59, 52, 45, 38, 31, 39, 46, 53, 60, 61, 54, 47, 55, 62, 63,
	}
	norm4 = [6][3]int32{{10, 16, 13}, {11, 18, 14}, {13, 20, 16}, {14, 23, 18}, {16, 25, 20}, {18, 29, 23}}
	norm8 = [6][6]int32{{20, 18, 32, 19, 25, 24}, {22, 19, 35, 21, 28, 26}, {26, 23, 42, 24, 33, 31},
		{28, 25, 45, 26, 35, 33}, {32, 28, 51, 30, 40, 38}, {36, 32, 58, 34, 46, 43}}
)

// scale returns the levels of a PPS used with an SPS.
func (p *pps) scale(s *sps) *levelScale {
	if p.levels != nil && p.levelsOf == s {
		return p.levels
	}
	var lists [8][]uint8
	flat := make([]uint8, 64)
	for i := range flat {
		flat[i] = 16
	}
	for i := range lists {
		lists[i] = flat
	}
	if s.lists.present {
		lists = s.lists.resolve(defaultLists)
	}
	if p.lists.present {
		base := defaultLists
		if s.lists.present {
			base = lists
		}
		lists = p.lists.resolve(base)
	}
	l := &levelScale{}
	for qp := range 64 {
		for i := range 16 {
			at := zigzag4[i]
			x, y := at&3, at>>2
			k := 2
			if x&1 == 0 && y&1 == 0 {
				k = 0
			} else if x&1 == 1 && y&1 == 1 {
				k = 1
			}
			for n := range l.b4 {
				l.b4[n][qp][at] = int32(lists[n][i]) * norm4[qp%6][k] << (qp / 6)
			}
		}
		for i := range 64 {
			at := zigzag8[i]
			x, y := at&7, at>>3
			k := 5
			switch {
			case x&3 == 0 && y&3 == 0:
				k = 0
			case x&1 == 1 && y&1 == 1:
				k = 1
			case x&3 == 2 && y&3 == 2:
				k = 2
			case x&3 == 0 && y&1 == 1 || x&1 == 1 && y&3 == 0:
				k = 3
			case x&3 == 0 && y&3 == 2 || x&3 == 2 && y&3 == 0:
				k = 4
			}
			for n := range l.b8 {
				l.b8[n][qp][at] = int32(lists[6+n][i]) * norm8[qp%6][k] << (qp / 6)
			}
		}
	}
	p.levels, p.levelsOf = l, s
	return l
}
