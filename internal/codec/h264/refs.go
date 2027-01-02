package h264

import (
	"cmp"
	"slices"
)

// picture is a decoded picture, with what those that refer to it need.
type picture struct {
	id       int32
	frame    *Frame
	poc      int // the lower of its fields'
	pocs     [2]int
	frameNum int
	wrap     int // FrameNumWrap, as of the current picture
	long     bool
	longIdx  int
	missing  bool // a gap in frame_num: it was never decoded
	motion   *motion
}

// motion is the motion of a picture: vectors by 4x4 blocks, in quarters of
// samples, and references by 8x8 blocks, all in rows of the picture.
type motion struct {
	mv  [2][]vector
	ref [2][]int8  // the index in the slice's list; -1: none
	id  [2][]int32 // the number of that picture; -1: none
}

type vector struct{ x, y int16 }

func (d *Decoder) newMotion(mbs int) *motion {
	m := d.spare
	d.spare = nil
	if m != nil && len(m.mv[0]) == 16*mbs {
		for l := range 2 {
			clear(m.mv[l])
			clear(m.ref[l])
			clear(m.id[l])
		}
		return m
	}
	m = &motion{}
	for l := range 2 {
		m.mv[l] = make([]vector, 16*mbs)
		m.ref[l] = make([]int8, 4*mbs)
		m.id[l] = make([]int32, 4*mbs)
	}
	return m
}

// order computes the picture order count of a slice's picture (8.2.1).
func (d *Decoder) order(s *slice) (poc [2]int) {
	sps := s.sps
	most := 1 << sps.frameNumBits
	if sps.pocType == 0 {
		if s.idr {
			d.pocMsb, d.pocLsb = 0, 0
		}
		half := 1 << (sps.pocBits - 1)
		msb := d.pocMsb
		if s.poc[0] < d.pocLsb && d.pocLsb-s.poc[0] >= half {
			msb += 2 * half
		} else if s.poc[0] > d.pocLsb && s.poc[0]-d.pocLsb > half {
			msb -= 2 * half
		}
		if s.ref {
			d.pocMsb, d.pocLsb = msb, s.poc[0]
		}
		return [2]int{msb + s.poc[0], msb + s.poc[0] + s.poc[1]}
	}
	switch {
	case s.idr:
		d.numOffset = 0
	case d.lastNum > s.frameNum:
		d.numOffset += most
	}
	abs := d.numOffset + s.frameNum
	if sps.pocType == 2 {
		v := 2 * abs
		if !s.ref {
			v--
		}
		return [2]int{v, v}
	}
	n := len(sps.pocCycle)
	if n == 0 {
		abs = 0
	}
	if !s.ref && abs > 0 {
		abs--
	}
	v := 0
	if abs > 0 {
		sum := 0
		for _, o := range sps.pocCycle {
			sum += o
		}
		v = (abs - 1) / n * sum
		for _, o := range sps.pocCycle[:(abs-1)%n+1] {
			v += o
		}
	}
	if !s.ref {
		v += sps.pocNonRef
	}
	v += s.poc[0]
	return [2]int{v, v + sps.pocBottom + s.poc[1]}
}

// wraps computes the FrameNumWrap of the references for a frame_num.
func (d *Decoder) wraps(num, most int) {
	for _, p := range d.refs {
		p.wrap = p.frameNum
		if p.frameNum > num {
			p.wrap -= most
		}
	}
}

// lists makes the reference lists of a slice (8.2.4), and what follows from
// them.
func (d *Decoder) lists(s *slice, cur *picture) error {
	if s.kind == sliceI {
		return nil
	}
	most := 1 << s.sps.frameNumBits
	d.wraps(s.frameNum, most)
	var short, long []*picture
	for _, p := range d.refs {
		if p.long {
			long = append(long, p)
		} else if s.kind == sliceP || !p.missing {
			short = append(short, p)
		}
	}
	slices.SortFunc(long, func(a, b *picture) int { return cmp.Compare(a.longIdx, b.longIdx) })
	var lists [2][]*picture
	if s.kind == sliceP {
		slices.SortFunc(short, func(a, b *picture) int { return cmp.Compare(b.wrap, a.wrap) })
		lists[0] = slices.Concat(short, long)
	} else {
		slices.SortFunc(short, func(a, b *picture) int { return cmp.Compare(a.poc, b.poc) })
		n, _ := slices.BinarySearchFunc(short, cur.poc, func(p *picture, v int) int { return cmp.Compare(p.poc, v) })
		before := slices.Clone(short[:n])
		slices.Reverse(before)
		lists[0] = slices.Concat(before, short[n:], long)
		lists[1] = slices.Concat(short[n:], before, long)
		if len(lists[1]) > 1 && slices.Equal(lists[0], lists[1]) {
			lists[1][0], lists[1][1] = lists[1][1], lists[1][0]
		}
	}
	for l := range 1 + s.kind {
		n := s.numRef[l]
		list := make([]*picture, n+1)
		copy(list[:n], lists[l])
		pred := s.frameNum
		at := 0
		for _, c := range s.changes[l] {
			if at >= n {
				return errCorrupt
			}
			var is func(p *picture) bool
			if c.op < 2 {
				if c.op == 0 {
					pred -= c.value + 1
				} else {
					pred += c.value + 1
				}
				if pred < 0 {
					pred += most
				}
				pred %= most
				num := pred
				if num > s.frameNum {
					num -= most
				}
				is = func(p *picture) bool { return p != nil && !p.long && p.wrap == num }
			} else {
				is = func(p *picture) bool { return p != nil && p.long && p.longIdx == c.value }
			}
			i := slices.IndexFunc(d.refs, is)
			if i < 0 {
				continue // (a lost picture: the list stays as it is)
			}
			copy(list[at+1:], list[at:])
			list[at] = d.refs[i]
			at++
			to := at
			for _, p := range list[at:] {
				if !is(p) {
					list[to] = p
					if to++; to > n {
						break
					}
				}
			}
		}
		for i, p := range list[:n] {
			if p == nil || p.frame == nil {
				// What a lost picture leaves is the nearest there is.
				if p = d.nearest(); p == nil {
					return errCorrupt
				}
			}
			if f := p.frame; f.Width != cur.frame.Width || f.Height != cur.frame.Height || f.Depth != cur.frame.Depth {
				return errCorrupt
			}
			s.refs[l][i], s.ids[l][i+1] = p, p.id
		}
	}
	for l := range 2 {
		s.ids[l][0] = -1
	}
	if s.kind == sliceB {
		s.distances(cur)
	}
	return nil
}

// nearest returns the last picture decoded that is a reference.
func (d *Decoder) nearest() (last *picture) {
	for _, p := range d.refs {
		if p.frame != nil && (last == nil || p.id > last.id) {
			last = p
		}
	}
	return last
}

// distances computes what direct prediction in time and implicit weights
// take from how far the references are (8.4.1.2.3, 8.4.2.3.1).
func (s *slice) distances(cur *picture) {
	clip := func(v, most int) int { return max(-most-1, min(v, most)) }
	for i := range s.numRef[0] {
		a := s.refs[0][i]
		for j := range s.numRef[1] {
			b := s.refs[1][j]
			s.implicit[i][j] = 32
			tb, td := clip(cur.poc-a.poc, 127), clip(b.poc-a.poc, 127)
			scale := 0
			if td != 0 {
				tx := (16384 + max(td/2, -td/2)) / td
				scale = max(-1024, min((tb*tx+32)>>6, 1023))
				if w := scale >> 2; !a.long && !b.long && w >= -64 && w <= 128 {
					s.implicit[i][j] = int32(w)
				}
			}
			if j == 0 {
				s.temporal[i], s.temporalLong[i] = int32(scale), a.long || td == 0
			}
		}
	}
	s.colZero = !s.refs[1][0].long
}

// fillGap adds the pictures that a gap in frame_num stands for (8.2.5.2).
func (d *Decoder) fillGap(s *slice) {
	most := 1 << s.sps.frameNumBits
	if s.idr || s.frameNum == d.lastRefNum || s.frameNum == (d.lastRefNum+1)%most {
		return
	}
	if len(d.refs) == 0 {
		return // (decoding starts here)
	}
	n := (s.frameNum - d.lastRefNum - 1 + most) % most
	num := d.lastRefNum
	if n > s.sps.refFrames { // (only the last ones stay)
		num = (s.frameNum - s.sps.refFrames - 1 + most) % most
	}
	for num = (num + 1) % most; num != s.frameNum; num = (num + 1) % most {
		d.wraps(num, most)
		d.slide(s.sps.refFrames)
		p := &picture{id: d.nextID(), frameNum: num, missing: true}
		// What is predicted from it all the same gets the last picture.
		if last := d.nearest(); last != nil {
			p.frame, p.motion, p.poc = last.frame, last.motion, last.poc
		}
		if s.sps.pocType != 0 {
			pocs := d.order(&slice{sps: s.sps, frameNum: num, ref: true})
			p.poc, p.pocs = min(pocs[0], pocs[1]), pocs
			d.lastNum = num
		}
		d.refs = append(d.refs, p)
		d.lastRefNum = num
	}
}

// slide makes room for a reference: the oldest short-term one goes
// (8.2.5.3).
func (d *Decoder) slide(most int) {
	for len(d.refs) >= max(most, 1) {
		oldest := -1
		for i, p := range d.refs {
			if !p.long && (oldest < 0 || p.wrap < d.refs[oldest].wrap) {
				oldest = i
			}
		}
		oldest = max(oldest, 0)
		m := d.refs[oldest].motion
		d.refs = slices.Delete(d.refs, oldest, oldest+1)
		// A gap in frame_num can leave several references to one motion.
		if m != nil && !slices.ContainsFunc(d.refs, func(p *picture) bool { return p.motion == m }) {
			d.spare = m
		}
	}
}

// mark decides which pictures stay references after one that is
// (8.2.5). It reports whether the order of pictures starts over.
func (d *Decoder) mark(s *slice, cur *picture) (restart bool) {
	if s.idr {
		d.refs = slices.Delete(d.refs, 0, len(d.refs))
		cur.long, cur.longIdx = s.longIDR, 0
		d.refs = append(d.refs, cur)
		return false
	}
	most := 1 << s.sps.frameNumBits
	d.wraps(s.frameNum, most)
	drop := func(is func(p *picture) bool) { d.refs = slices.DeleteFunc(d.refs, is) }
	for _, m := range s.marks {
		num := s.frameNum - m.a - 1
		switch m.op {
		case 1:
			drop(func(p *picture) bool { return !p.long && p.wrap == num })
		case 2:
			drop(func(p *picture) bool { return p.long && p.longIdx == m.a })
		case 3:
			drop(func(p *picture) bool { return p.long && p.longIdx == m.b })
			for _, p := range d.refs {
				if !p.long && p.wrap == num {
					p.long, p.longIdx = true, m.b
				}
			}
		case 4:
			drop(func(p *picture) bool { return p.long && p.longIdx >= m.a })
		case 5:
			d.refs = slices.Delete(d.refs, 0, len(d.refs))
			restart = true
		case 6:
			drop(func(p *picture) bool { return p.long && p.longIdx == m.a })
			cur.long, cur.longIdx = true, m.a
		}
	}
	d.slide(s.sps.refFrames)
	d.refs = append(d.refs, cur)
	return restart
}
