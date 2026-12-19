package font

import "math/bits"

// Pair kerning from the GPOS table's "kern" feature (lookup type 2, also
// wrapped in type 9 extensions), per the OpenType specification. Coverage
// and class tables are expanded to dense per-glyph arrays at load, so a
// lookup is a few array reads.

type kernTable struct {
	subs []kernSub
	// dense has the pairs of the first kernDense glyphs (text in the
	// basic Latin letters takes them), nil without kerning
	dense *[kernDense * kernDense]int16
}

const kernDense = 128 // (a power of two: kern)

// kern returns the advance adjustment between glyphs a and b in font
// units.
func (k *kernTable) kern(a, b uint16) int16 {
	if a|b < kernDense && k.dense != nil { // (inlined)
		return k.dense[(a<<7|b)&(kernDense*kernDense-1)]
	}
	return k.lookup(a, b)
}

// fill precomputes dense.
func (k *kernTable) fill(numGlyphs int) {
	if len(k.subs) == 0 {
		return
	}
	n := min(numGlyphs, kernDense)
	k.dense = new([kernDense * kernDense]int16)
	for a := range n {
		for b := range n {
			k.dense[a*kernDense+b] = k.lookup(uint16(a), uint16(b))
		}
	}
}

type kernSub struct {
	cov []int32 // glyph → coverage index, -1: not covered
	// format 1
	sets [][]kernPair
	// format 2
	class1, class2 []uint16
	n2             int
	vals           []int16
}

type kernPair struct {
	second uint16
	adv    int16
}

// lookup returns the advance adjustment between glyphs a and b.
func (k *kernTable) lookup(a, b uint16) int16 {
	for i := range k.subs {
		s := &k.subs[i]
		if int(a) >= len(s.cov) {
			continue
		}
		ci := s.cov[a]
		if ci < 0 {
			continue
		}
		if s.vals == nil { // format 1
			if int(ci) >= len(s.sets) {
				continue
			}
			set := s.sets[ci]
			lo, hi := 0, len(set)
			for lo < hi {
				m := (lo + hi) >> 1
				if set[m].second < b {
					lo = m + 1
				} else {
					hi = m
				}
			}
			if lo < len(set) && set[lo].second == b {
				return set[lo].adv
			}
			continue
		}
		c1, c2 := 0, 0
		if int(a) < len(s.class1) {
			c1 = int(s.class1[a])
		}
		if int(b) < len(s.class2) {
			c2 = int(s.class2[b])
		}
		if j := c1*s.n2 + c2; j < len(s.vals) {
			return s.vals[j]
		}
		return 0
	}
	return 0
}

type reader struct{ b []byte }

func (r reader) u16(i int) int {
	if i < 0 || i+2 > len(r.b) {
		return 0
	}
	return int(u16(r.b, i))
}

func (r reader) i16(i int) int16 { return int16(r.u16(i)) }

func (r reader) u32(i int) int {
	if i < 0 || i+4 > len(r.b) {
		return 0
	}
	return int(u32(r.b, i))
}

func (r reader) sub(off int) reader {
	if off <= 0 || off > len(r.b) {
		return reader{}
	}
	return reader{r.b[off:]}
}

func parseGPOSKern(gpos []byte, numGlyphs int) kernTable {
	var k kernTable
	if len(gpos) < 10 {
		return k
	}
	g := reader{gpos}
	features := g.sub(g.u16(6))
	lookups := g.sub(g.u16(8))
	want := map[int]bool{}
	for i, n := 0, features.u16(0); i < n; i++ {
		rec := 2 + 6*i
		if rec+6 > len(features.b) {
			break
		}
		if string(features.b[rec:rec+4]) != "kern" {
			continue
		}
		ft := features.sub(features.u16(rec + 4))
		for j, m := 0, ft.u16(2); j < m; j++ {
			want[ft.u16(4+2*j)] = true
		}
	}
	nLookups := lookups.u16(0)
	for li := 0; li < nLookups; li++ {
		if !want[li] {
			continue
		}
		lk := lookups.sub(lookups.u16(2 + 2*li))
		typ := lk.u16(0)
		for si, n := 0, lk.u16(4); si < n && len(k.subs) < maxSubtables; si++ {
			st := lk.sub(lk.u16(6 + 2*si))
			t := typ
			if t == 9 && st.u16(0) == 1 {
				t = st.u16(2)
				st = st.sub(st.u32(4))
			}
			if t != 2 {
				continue
			}
			if s, ok := parsePairPos(st, numGlyphs); ok {
				k.subs = append(k.subs, s)
			}
		}
	}
	k.fill(numGlyphs)
	return k
}

// maxSubtables bounds the subtables read from a font's GPOS or GSUB
// table (each expands its coverage to an array of the font's glyphs).
const maxSubtables = 256

// maxRangeGlyphs bounds the glyphs the ranges of a coverage or class
// table count (a malformed table's ranges may overlap many times).
const maxRangeGlyphs = 1 << 17

func valueSize(format int) int { return 2 * bits.OnesCount(uint(format&0xff)) }

// xAdvance returns the XAdvance of a value record at off, 0 if absent.
func xAdvance(r reader, off, format int) int16 {
	if format&0x4 == 0 {
		return 0
	}
	return r.i16(off + 2*bits.OnesCount(uint(format&0x3)))
}

func parsePairPos(st reader, numGlyphs int) (kernSub, bool) {
	var s kernSub
	format := st.u16(0)
	vf1, vf2 := st.u16(4), st.u16(6)
	if vf1&0x4 == 0 {
		return s, false // no advance adjustment on the first glyph
	}
	s.cov = parseCoverage(st.sub(st.u16(2)), numGlyphs)
	sz1, sz2 := valueSize(vf1), valueSize(vf2)
	switch format {
	case 1:
		// (counts are bounded by the data they describe: a malformed font
		// cannot make large allocations)
		n := min(st.u16(8), max(len(st.b)-10, 0)/2)
		s.sets = make([][]kernPair, n)
		for i := 0; i < n; i++ {
			ps := st.sub(st.u16(10 + 2*i))
			rec := 2 + sz1 + sz2
			cnt := min(ps.u16(0), max(len(ps.b)-2, 0)/rec)
			set := make([]kernPair, 0, cnt)
			for j := 0; j < cnt; j++ {
				o := 2 + j*rec
				set = append(set, kernPair{second: uint16(ps.u16(o)), adv: xAdvance(ps, o+2, vf1)})
			}
			s.sets[i] = set
		}
		return s, true
	case 2:
		s.class1 = parseClassDef(st.sub(st.u16(8)), numGlyphs)
		s.class2 = parseClassDef(st.sub(st.u16(10)), numGlyphs)
		n1, n2 := st.u16(12), st.u16(14)
		rec := sz1 + sz2
		if n2 == 0 || rec == 0 || n1*n2*rec > len(st.b) {
			return s, false
		}
		s.n2 = n2
		s.vals = make([]int16, n1*n2)
		for i := 0; i < n1; i++ {
			for j := 0; j < n2; j++ {
				s.vals[i*n2+j] = xAdvance(st, 16+(i*n2+j)*rec, vf1)
			}
		}
		return s, true
	}
	return s, false
}

func parseCoverage(c reader, numGlyphs int) []int32 {
	cov := make([]int32, numGlyphs)
	for i := range cov {
		cov[i] = -1
	}
	switch c.u16(0) {
	case 1:
		for i, n := 0, c.u16(2); i < n; i++ {
			if g := c.u16(4 + 2*i); g < numGlyphs {
				cov[g] = int32(i)
			}
		}
	case 2:
		budget := maxRangeGlyphs
		for i, n := 0, c.u16(2); i < n; i++ {
			o := 4 + 6*i
			start, end, idx := c.u16(o), c.u16(o+2), c.u16(o+4)
			for g := start; g <= end && g < numGlyphs && budget > 0; g++ {
				cov[g] = int32(idx + g - start)
				budget--
			}
		}
	}
	return cov
}

func parseClassDef(c reader, numGlyphs int) []uint16 {
	cls := make([]uint16, numGlyphs)
	switch c.u16(0) {
	case 1:
		start := c.u16(2)
		for i, n := 0, c.u16(4); i < n; i++ {
			if g := start + i; g < numGlyphs {
				cls[g] = uint16(c.u16(6 + 2*i))
			}
		}
	case 2:
		budget := maxRangeGlyphs
		for i, n := 0, c.u16(2); i < n; i++ {
			o := 4 + 6*i
			start, end, v := c.u16(o), c.u16(o+2), c.u16(o+4)
			for g := start; g <= end && g < numGlyphs && budget > 0; g++ {
				cls[g] = uint16(v)
				budget--
			}
		}
	}
	return cls
}
