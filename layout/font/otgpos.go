package font

// GPOS subtables (OpenType: "GPOS — Glyph Positioning Table"), applied at
// the buffer's current glyph as HarfBuzz applies them: single (1) and
// pair (2) adjustment, cursive attachment (3), mark-to-base (4),
// mark-to-ligature (5) and mark-to-mark (6) attachment, contextual (7)
// and chaining contextual (8) positioning; extensions (9) are resolved
// when the table is read. Positions are in font units, for horizontal
// text; device tables are not read, variations were applied when the
// instance was made (variation_gpos.go).

func (c *otApply) applyGPOS(sub *otSubtable) bool {
	st := sub.r
	b := c.b
	g := b.cur().gid
	switch sub.typ {
	case 1:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 {
			return false
		}
		vf := st.u16(4)
		switch st.u16(0) {
		case 1:
			applyValue(st, 6, vf, &b.pos[b.idx])
		case 2:
			if i >= st.u16(6) {
				return false
			}
			applyValue(st, 8+i*valueSize(vf), vf, &b.pos[b.idx])
		default:
			return false
		}
		b.idx++
		return true
	case 2:
		return c.applyPair(st)
	case 3:
		return c.applyCursive(st)
	case 4:
		return c.applyMarkBase(st)
	case 5:
		return c.applyMarkLig(st)
	case 6:
		return c.applyMarkMark(st)
	case 7:
		return c.applyContext(st)
	case 8:
		return c.applyChainContext(st)
	}
	return false
}

// applyValue adds a value record at off to p; it reports whether any of
// its values is not zero.
func applyValue(r reader, off, format int, p *otPos) bool {
	any := false
	if format&1 != 0 {
		v := r.i16(off)
		p.xOff += int32(v)
		any = any || v != 0
		off += 2
	}
	if format&2 != 0 {
		v := r.i16(off)
		p.yOff += int32(v)
		any = any || v != 0
		off += 2
	}
	if format&4 != 0 {
		v := r.i16(off)
		p.xAdv += int32(v)
		any = any || v != 0
		off += 2
	}
	if format&8 != 0 {
		// (y advances are for vertical text)
		any = any || r.i16(off) != 0
	}
	return any
}

func (c *otApply) applyPair(st reader) bool {
	b := c.b
	i := coverageIndex(st.sub(st.u16(2)), b.cur().gid)
	if i < 0 {
		return false
	}
	it := &c.iterInput
	it.resetFast(b.idx)
	it.fn = matchFn{}
	if !it.next(0) {
		return false
	}
	pos := it.idx
	vf1, vf2 := st.u16(4), st.u16(6)
	len1, len2 := valueSize(vf1), valueSize(vf2)
	second := b.info[pos].gid
	switch st.u16(0) {
	case 1:
		if i >= st.u16(8) {
			return false
		}
		ps := st.sub(st.u16(10 + 2*i))
		rec := 2 + len1 + len2
		lo, hi := 0, ps.u16(0)
		for lo < hi {
			m := int(uint(lo+hi) >> 1)
			o := 2 + m*rec
			switch v := ps.u16(o); {
			case v < int(second):
				lo = m + 1
			case v > int(second):
				hi = m
			default:
				applyValue(ps, o+2, vf1, &b.pos[b.idx])
				applyValue(ps, o+2+len1, vf2, &b.pos[pos])
				if len2 != 0 {
					pos++
				}
				b.idx = pos
				return true
			}
		}
		return false
	case 2:
		k1 := classOf(st.sub(st.u16(8)), b.cur().gid)
		k2 := classOf(st.sub(st.u16(10)), second)
		n1, n2 := st.u16(12), st.u16(14)
		if k1 >= n1 || k2 >= n2 {
			return false
		}
		o := 16 + (k1*n2+k2)*(len1+len2)
		if len1 != 0 {
			applyValue(st, o, vf1, &b.pos[b.idx])
		}
		if len2 != 0 {
			applyValue(st, o+len1, vf2, &b.pos[pos])
			pos++
		}
		b.idx = pos
		return true
	}
	return false
}

// anchor returns the coordinates of an anchor table in font units (a
// contour point anchor's own coordinates, as HarfBuzz without a ppem).
func anchor(a reader) (x, y float64) {
	return float64(a.i16(2)), float64(a.i16(4))
}

func (c *otApply) applyCursive(st reader) bool {
	b := c.b
	if st.u16(0) != 1 {
		return false
	}
	cov := st.sub(st.u16(2))
	i := coverageIndex(cov, b.cur().gid)
	if i < 0 || i >= st.u16(4) {
		return false
	}
	entry := st.u16(6 + 4*i)
	if entry == 0 {
		return false
	}
	it := &c.iterInput
	it.resetFast(b.idx)
	it.fn = matchFn{}
	if !it.prev(0) {
		return false
	}
	pi := coverageIndex(cov, b.info[it.idx].gid)
	if pi < 0 || pi >= st.u16(4) {
		return false
	}
	exit := st.u16(6 + 4*pi + 2)
	if exit == 0 {
		return false
	}
	i0, j := it.idx, b.idx
	exitX, exitY := anchor(st.sub(exit))
	entryX, entryY := anchor(st.sub(entry))
	pos := b.pos
	// main direction
	if b.rtl {
		d := int32(exitX) + pos[i0].xOff
		pos[i0].xAdv -= d
		pos[i0].xOff -= d
		pos[j].xAdv = int32(entryX) + pos[j].xOff
	} else {
		pos[i0].xAdv = int32(exitX) + pos[i0].xOff
		d := int32(entryX) + pos[j].xOff
		pos[j].xAdv -= d
		pos[j].xOff -= d
	}
	// cross direction: the child attaches to its parent
	child, parent := i0, j
	yOff := int32(entryY - exitY)
	if c.lookupProps&lfRightToLeft == 0 {
		child, parent = parent, child
		yOff = -yOff
	}
	reverseCursiveMinorOffset(pos, child, parent, 0)
	pos[child].chain = int16(parent - child)
	pos[child].attach = attachCursive
	b.hasAttachment = true
	pos[child].yOff = yOff
	if pos[parent].chain == -pos[child].chain {
		pos[parent].chain = 0
		pos[parent].yOff = 0
	}
	b.idx++
	return true
}

func reverseCursiveMinorOffset(pos []otPos, i, newParent, depth int) {
	if depth > maxNesting {
		return
	}
	chain, typ := pos[i].chain, pos[i].attach
	if chain == 0 || typ&attachCursive == 0 {
		return
	}
	pos[i].chain = 0
	j := i + int(chain)
	if j < 0 || j >= len(pos) || j == newParent {
		return
	}
	reverseCursiveMinorOffset(pos, j, newParent, depth+1)
	pos[j].yOff = -pos[i].yOff
	pos[j].chain = -chain
	pos[j].attach = typ
}

// markBase returns the glyph before the current mark that marks attach
// to (skipping marks, and the components of a multiple substitution
// after its first), -1 for none; cov covers the glyphs it may be.
func (c *otApply) markBase(cov reader) int {
	b := c.b
	it := &c.iterInput
	it.props = lfIgnoreMarks
	it.fn = matchFn{}
	for j := b.idx; j > 0; j-- {
		m := it.match(&b.info[j-1], 0)
		if m == mMatch && !acceptBase(b.info, j-1) && coverageIndex(cov, b.info[j-1].gid) < 0 {
			m = mSkip
		}
		if m != mSkip {
			if m == mMatch {
				return j - 1
			}
			return -1
		}
	}
	return -1
}

// acceptBase reports whether glyph i may take marks: only the first of
// a multiple substitution's glyphs does, unless a mark is among them.
func acceptBase(info []otGlyph, i int) bool {
	g := &info[i]
	return !g.multiplied() || g.ligComp() == 0 || i == 0 || info[i-1].isMark() || !info[i-1].multiplied() ||
		g.ligID() != info[i-1].ligID() || g.ligComp() != info[i-1].ligComp()+1
}

func (c *otApply) applyMarkBase(st reader) bool {
	b := c.b
	if st.u16(0) != 1 {
		return false
	}
	mi := coverageIndex(st.sub(st.u16(2)), b.cur().gid)
	if mi < 0 {
		return false
	}
	baseCov := st.sub(st.u16(4))
	idx := c.markBase(baseCov)
	c.iterInput.props = c.lookupProps
	if idx < 0 {
		return false
	}
	bi := coverageIndex(baseCov, b.info[idx].gid)
	if bi < 0 {
		return false
	}
	classes := st.u16(6)
	ba := st.sub(st.u16(10))
	return c.markAttach(st.sub(st.u16(8)), mi, ba, 2+2*classes*bi, classes, idx)
}

// markAttach attaches the current mark (record mi of the mark array ma)
// to glyph idx, by the anchor of the mark's class in the anchor record at
// rec of anchors; false when that anchor is null.
func (c *otApply) markAttach(ma reader, mi int, anchors reader, rec, classes, idx int) bool {
	b := c.b
	if mi >= ma.u16(0) {
		return false
	}
	class := ma.u16(2 + 4*mi)
	if class >= classes {
		return false
	}
	off := anchors.u16(rec + 2*class)
	if off == 0 {
		return false
	}
	markX, markY := anchor(ma.sub(ma.u16(2 + 4*mi + 2)))
	baseX, baseY := anchor(anchors.sub(off))
	// the base's offset across the line, with its cursive parents'
	// (HarfBuzz's resolve_cross_offset)
	pos := b.pos
	cross := pos[idx].yOff
	for k, n := idx, 0; n+1 < len(pos) && pos[k].attach&attachCursive != 0 && pos[k].chain != 0; n++ {
		k += int(pos[k].chain)
		if k < 0 || k >= len(pos) {
			break
		}
		cross += pos[k].yOff
	}
	p := &pos[b.idx]
	p.chain = int16(idx - b.idx)
	p.attach = attachMark
	p.xOff = int32(baseX - markX)
	p.yOff = int32(baseY-markY) + cross
	b.hasAttachment = true
	b.idx++
	return true
}

func (c *otApply) applyMarkLig(st reader) bool {
	b := c.b
	if st.u16(0) != 1 {
		return false
	}
	mi := coverageIndex(st.sub(st.u16(2)), b.cur().gid)
	if mi < 0 {
		return false
	}
	ligCov := st.sub(st.u16(4))
	idx := c.markBase(ligCov)
	c.iterInput.props = c.lookupProps
	if idx < 0 {
		return false
	}
	li := coverageIndex(ligCov, b.info[idx].gid)
	if li < 0 {
		return false
	}
	la := st.sub(st.u16(10))
	if li >= la.u16(0) {
		return false
	}
	att := la.sub(la.u16(2 + 2*li))
	comps := att.u16(0)
	if comps == 0 {
		return false
	}
	// the component the mark belongs to, else the last
	comp := comps - 1
	ligID := b.info[idx].ligID()
	if markID, markComp := b.cur().ligID(), b.cur().ligComp(); ligID != 0 && ligID == markID && markComp > 0 {
		comp = min(comps, markComp) - 1
	}
	classes := st.u16(6)
	return c.markAttach(st.sub(st.u16(8)), mi, att, 2+2*classes*comp, classes, idx)
}

func (c *otApply) applyMarkMark(st reader) bool {
	b := c.b
	if st.u16(0) != 1 {
		return false
	}
	mi := coverageIndex(st.sub(st.u16(2)), b.cur().gid)
	if mi < 0 {
		return false
	}
	// the previous glyph this lookup doesn't skip, which must be a mark
	it := &c.iterInput
	it.resetFast(b.idx)
	it.props = c.lookupProps &^ lfIgnoreFlags
	it.fn = matchFn{}
	ok := it.prev(0)
	it.props = c.lookupProps
	if !ok || !b.info[it.idx].isMark() {
		return false
	}
	j := it.idx
	id1, id2 := b.cur().ligID(), b.info[j].ligID()
	comp1, comp2 := b.cur().ligComp(), b.info[j].ligComp()
	good := false
	if id1 == id2 {
		// marks of the same base, or of the same ligature component
		good = id1 == 0 || comp1 == comp2
	} else {
		// one of the marks may itself be a ligature
		good = id1 > 0 && comp1 == 0 || id2 > 0 && comp2 == 0
	}
	if !good {
		return false
	}
	m2 := coverageIndex(st.sub(st.u16(4)), b.info[j].gid)
	if m2 < 0 {
		return false
	}
	classes := st.u16(6)
	return c.markAttach(st.sub(st.u16(8)), mi, st.sub(st.u16(10)), 2+2*classes*m2, classes, j)
}

// propagateAttachments adds to attached glyphs the offsets of the glyphs
// they attach to (HarfBuzz's propagate_attachment_offsets).
func propagateAttachments(pos []otPos, rtl bool) {
	for i := range pos {
		if pos[i].chain != 0 {
			propagateAttachment(pos, i, maxNesting, rtl)
		}
	}
}

func propagateAttachment(pos []otPos, i, depth int, rtl bool) {
	chain, typ := pos[i].chain, pos[i].attach
	pos[i].chain = 0
	j := i + int(chain)
	if j < 0 || j >= len(pos) || depth == 0 {
		return
	}
	if pos[j].chain != 0 {
		propagateAttachment(pos, j, depth-1, rtl)
	}
	if typ&attachCursive != 0 {
		pos[i].yOff += pos[j].yOff
		return
	}
	pos[i].xOff += pos[j].xOff
	switch {
	case rtl && j < i:
		for k := j + 1; k <= i; k++ {
			pos[i].xOff += pos[k].xAdv
			pos[i].yOff += pos[k].yAdv
		}
	case rtl:
		for k := i + 1; k <= j; k++ {
			pos[i].xOff -= pos[k].xAdv
			pos[i].yOff -= pos[k].yAdv
		}
	case j < i:
		for k := j; k < i; k++ {
			pos[i].xOff -= pos[k].xAdv
			pos[i].yOff -= pos[k].yAdv
		}
	default:
		for k := i; k < j; k++ {
			pos[i].xOff += pos[k].xAdv
			pos[i].yOff += pos[k].yAdv
		}
	}
}
