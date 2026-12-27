package font

import (
	"math/bits"
	"slices"
)

// Pair kerning from the GPOS table's "kern" feature (lookup type 2, also
// wrapped in type 9 extensions), per the OpenType specification: that of
// the script of the letters, else from an old 'kern' table. Coverage
// and class tables are expanded to dense per-glyph arrays at load, so a
// lookup is a few array reads.

type kernTable struct {
	any    bool // some glyphs kern
	legacy bool // 'kern' pairs share the adjustment between both advances
	// subs are the subtables of Latin text's lookups, and of any text
	// whose script has no others; other those of the scripts that have,
	// script the script of each glyph (0: none of these)
	subs   []kernSub
	other  [][]kernSub
	script []uint8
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
	if !k.any {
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
	lookup int     // the lookup it is of
	cov    []int32 // glyph → coverage index, -1: not covered
	// format 1
	sets [][]kernPair
	// format 2
	class1, class2 []uint16
	n1, n2         int
	vals           []int16
}

type kernPair struct {
	second uint16
	adv    int16
}

// lookup returns the advance adjustment between glyphs a and b: that of
// each lookup's first subtable that has the pair, added up.
func (k *kernTable) lookup(a, b uint16) (sum int16) {
	subs := k.subs
	if k.script != nil && int(a) < len(k.script) && int(b) < len(k.script) {
		if s := max(k.script[a], k.script[b]); s != 0 {
			subs = k.other[s-1]
		}
	}
	for i := 0; i < len(subs); i++ {
		s := &subs[i]
		v, ok := s.pair(a, b)
		if !ok {
			continue
		}
		sum += v
		for i+1 < len(subs) && subs[i+1].lookup == s.lookup {
			i++
		}
	}
	return sum
}

// pair returns the adjustment a subtable has for a pair.
func (s *kernSub) pair(a, b uint16) (int16, bool) {
	if int(a) >= len(s.cov) {
		return 0, false
	}
	ci := s.cov[a]
	if ci < 0 {
		return 0, false
	}
	if s.vals == nil { // format 1
		if int(ci) >= len(s.sets) {
			return 0, false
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
			return set[lo].adv, true
		}
		return 0, false
	}
	c1, c2 := 0, 0
	if int(a) < len(s.class1) {
		c1 = int(s.class1[a])
	}
	if int(b) < len(s.class2) {
		c2 = int(s.class2[b])
	}
	if c1 >= s.n1 || c2 >= s.n2 {
		return 0, false
	}
	return s.vals[c1*s.n2+c2], true
}

// kernOf returns the kerning of a face whose cmap is read: that of its
// GPOS table, else of its 'kern' table.
func (f *Font) kernOf(old []byte) kernTable {
	n := f.sf.NumGlyphs()
	// the glyphs of letters in scripts that have kerning of their own
	byTag := map[uint32]uint8{}
	var tags []uint32
	script := func(add func(tag uint32) bool) []uint8 {
		var out []uint8
		for r := rune(0x370); r < denseRunes; r++ {
			if f.dense[r].g == 0 {
				continue
			}
			sc, _ := simpleScript(r)
			tg := uint32(0)
			switch {
			case r >= 0x590 && r < 0x600:
				tg = tag("hebr")
			case sc == nil || sc == scriptLatin:
				continue
			default:
				tg = sc.tags[0]
			}
			id, ok := byTag[tg]
			if !ok {
				if add(tg) {
					tags = append(tags, tg)
					id = uint8(len(tags))
				}
				byTag[tg] = id
			}
			if id != 0 && int(f.dense[r].g) < n {
				if out == nil {
					out = make([]uint8, n)
				}
				out[f.dense[r].g] = id
			}
		}
		return out
	}
	return parseKern(&f.ot().gpos, old, n, script)
}

// parseKern reads the pair kerning of a GPOS table by script: scripts
// calls add with the tags of the scripts a font has letters of, and
// returns for the glyphs of those add takes which one's they are.
func parseKern(gpos *otTable, old []byte, numGlyphs int, scripts func(add func(tag uint32) bool) []uint8) kernTable {
	var k kernTable
	kernTag := tag("kern")
	if gpos.findFeatureAnywhere(kernTag) < 0 {
		k.subs = parseOldKern(old, numGlyphs)
		k.any = len(k.subs) > 0
		k.legacy = k.any
		k.fill(numGlyphs)
		return k
	}
	lookupsOf := func(tg uint32) []int {
		s, _, _ := gpos.findScript([]uint32{tg})
		feats, _ := gpos.featureIndices(langSys(s, nil))
		fi, ok := feats[kernTag]
		if !ok {
			return nil
		}
		ls := gpos.featureLookups(fi)
		slices.Sort(ls)
		return slices.Compact(ls)
	}
	parsed := map[int][]kernSub{}
	budget := maxSubtables
	read := func(ls []int) (subs []kernSub) {
		for _, li := range ls {
			ps, ok := parsed[li]
			if !ok {
				for _, st := range gpos.lookups[li].subs {
					if st.typ != 2 || budget == 0 {
						continue
					}
					if s, ok := parsePairPos(st.r, numGlyphs); ok {
						budget--
						s.lookup = li
						ps = append(ps, s)
					}
				}
				parsed[li] = ps
			}
			subs = append(subs, ps...)
		}
		return subs
	}
	latin := lookupsOf(taglatn)
	k.subs = read(latin)
	k.any = len(k.subs) > 0
	if scripts != nil {
		k.script = scripts(func(tg uint32) bool {
			ls := lookupsOf(tg)
			if slices.Equal(ls, latin) || len(k.other) == 250 {
				return false
			}
			k.other = append(k.other, read(ls))
			k.any = k.any || len(k.other[len(k.other)-1]) > 0
			return true
		})
	}
	k.fill(numGlyphs)
	return k
}

// parseOldKern reads the horizontal pairs (format 0) of a 'kern' table, in
// Microsoft's version or Apple's.
func parseOldKern(b []byte, numGlyphs int) (subs []kernSub) {
	if len(b) < 4 {
		return nil
	}
	t := reader{b}
	n, o := t.u16(2), 4
	apple := t.u16(0) == 1
	if apple {
		n, o = t.u32(4), 8
	} else if t.u16(0) != 0 {
		return nil
	}
	for range min(n, 32) {
		var size, head, format int
		horizontal := false
		if apple {
			size, head = t.u32(o), 8
			c := t.u16(o + 4)
			format, horizontal = c&0xff, c&0xe000 == 0
		} else {
			size, head = t.u16(o+2), 6
			c := t.u16(o + 4)
			format, horizontal = c>>8, c&7 == 1
		}
		st := t.sub(o + head)
		if st.b == nil {
			break
		}
		pairs := min(st.u16(0), max(len(st.b)-8, 0)/6)
		if n == 1 {
			// (a table's length is cut to 16 bits: a single one goes on)
			size = len(b) - o
		}
		if format == 0 && horizontal {
			s := kernSub{lookup: len(subs), cov: make([]int32, numGlyphs)}
			for i := range s.cov {
				s.cov[i] = -1
			}
			for i := range pairs {
				p := 8 + 6*i
				l := st.u16(p)
				if l >= numGlyphs {
					continue
				}
				if s.cov[l] < 0 {
					s.cov[l] = int32(len(s.sets))
					s.sets = append(s.sets, nil)
				}
				set := &s.sets[s.cov[l]]
				*set = append(*set, kernPair{second: uint16(st.u16(p + 2)), adv: st.i16(p + 4)})
			}
			for _, set := range s.sets {
				slices.SortStableFunc(set, func(a, b kernPair) int { return int(a.second) - int(b.second) })
			}
			if len(s.sets) > 0 {
				subs = append(subs, s)
			}
		}
		if size <= 0 {
			break
		}
		o += size
	}
	return subs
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
		s.n1, s.n2 = n1, n2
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
