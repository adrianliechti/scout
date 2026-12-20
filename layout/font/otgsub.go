package font

import "math/bits"

// GSUB subtables (OpenType: "GSUB — Glyph Substitution Table"), applied
// at the buffer's current glyph as HarfBuzz applies them: single (1),
// multiple (2), alternate (3), ligature (4), contextual (5), chaining
// contextual (6) and reverse chaining single (8) substitutions;
// extensions (7) are resolved when the table is read.

func (c *otApply) applyGSUB(sub *otSubtable) bool {
	st := sub.r
	b := c.b
	g := b.cur().gid
	switch sub.typ {
	case 1:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 {
			return false
		}
		switch st.u16(0) {
		case 1:
			c.replaceGlyph(uint16(int(g) + int(st.i16(4))))
			return true
		case 2:
			if i >= st.u16(4) {
				return false
			}
			c.replaceGlyph(uint16(st.u16(6 + 2*i)))
			return true
		}
	case 2:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || st.u16(0) != 1 || i >= st.u16(4) {
			return false
		}
		seq := st.sub(st.u16(6 + 2*i))
		n := count(seq, 0, 2)
		switch n {
		case 1:
			// in place, not a multiplication
			c.replaceGlyph(uint16(seq.u16(2)))
			return true
		case 0:
			// (the specification disallows it; Uniscribe deletes the glyph)
			b.deleteGlyph()
			return true
		}
		var klass uint16
		if b.cur().isLigature() {
			klass = gpBase
		}
		ligID := b.cur().ligID()
		for j := range n {
			// a glyph attached to a ligature stays so
			if ligID == 0 {
				b.cur().setLigPropsForComponent(j)
			}
			c.outputGlyphForComponent(uint16(seq.u16(2+2*j)), klass)
		}
		b.skipGlyph()
		return true
	case 3:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || st.u16(0) != 1 || i >= st.u16(4) {
			return false
		}
		set := st.sub(st.u16(6 + 2*i))
		n := set.u16(0)
		if n == 0 || c.lookupMask == 0 {
			return false
		}
		// the alternate the feature's value selects (1: the first)
		shift := bits.TrailingZeros32(c.lookupMask)
		alt := int((c.lookupMask & b.cur().mask) >> shift)
		if alt == 0 || alt > n {
			return false
		}
		c.replaceGlyph(uint16(set.u16(2 + 2*(alt-1))))
		return true
	case 4:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || st.u16(0) != 1 || i >= st.u16(4) {
			return false
		}
		set := st.sub(st.u16(6 + 2*i))
		for j, n := 0, count(set, 0, 2); j < n; j++ {
			lg := set.sub(set.u16(2 + 2*j))
			if c.applyLigature(lg) {
				return true
			}
		}
		return false
	case 5:
		return c.applyContext(st)
	case 6:
		return c.applyChainContext(st)
	case 8:
		return c.applyReverseChain(st)
	}
	return false
}

// applyLigature forms ligature lg if its components follow.
func (c *otApply) applyLigature(lg reader) bool {
	count := lg.u16(2)
	if count == 0 {
		return false
	}
	lig := uint16(lg.u16(0))
	if count == 1 {
		// in place, not a ligation
		c.replaceGlyph(lig)
		return true
	}
	if count > maxContext {
		return false
	}
	ok, end, total := c.matchInput(count, values{lg, 4}, matchFn{kind: mkGlyph})
	if !ok {
		return false
	}
	c.ligateInput(count, end, lig, total)
	return true
}

// applyReverseChain applies a reverse chaining single substitution at
// the current glyph (in place: the lookup runs from the end).
func (c *otApply) applyReverseChain(st reader) bool {
	if c.nestingLeft != maxNesting || st.u16(0) != 1 {
		return false // (not from a contextual lookup)
	}
	b := c.b
	i := coverageIndex(st.sub(st.u16(2)), b.cur().gid)
	if i < 0 {
		return false
	}
	nb := st.u16(4)
	o := 6 + 2*nb
	nl := st.u16(o)
	o2 := o + 2 + 2*nl
	if i >= st.u16(o2) {
		return false
	}
	fn := matchFn{kind: mkCoverage, base: st}
	if !c.matchBacktrack(nb, values{st, 6}, fn) || !c.matchLookahead(nl, values{st, o + 2}, fn, b.idx+1) {
		return false
	}
	c.replaceGlyphInplace(uint16(st.u16(o2 + 2 + 2*i)))
	return true
}
