package font

// Applying lookups (HarfBuzz's hb_ot_apply_context_t and
// hb-ot-layout-gsubgpos.hh): the skipping iterator that steps over the
// glyphs a lookup's flags ignore, matching a rule's input, backtrack and
// lookahead, forming ligatures (with the ligature ids and components
// GPOS later attaches marks by), and applying a contextual rule's nested
// lookups.

// maxContext bounds the glyphs a rule matches (HB_MAX_CONTEXT_LENGTH);
// maxNesting the depth of nested lookups (HB_MAX_NESTING_LEVEL).
const (
	maxContext = 64
	maxNesting = 64
)

// otApply is the state of applying a table's lookups to a buffer.
type otApply struct {
	b          *otBuffer
	face       *otFace
	t          *otTable
	gpos       bool
	lookupMask uint32
	// the lookup's flags, its mark filtering set in the high 16 bits
	lookupProps  uint32
	autoZWJ      bool
	autoZWNJ     bool
	perSyllable  bool
	nestingLeft  int
	matchPos     [maxContext]int
	hasClasses   bool
	lookupIndex  int
	iterInput    skippy
	iterContext  skippy
	scale        float64 // font units of anchors (always 1: font units)
	featureValue func(mask uint32) int
}

func (c *otApply) initIters() {
	c.iterInput.init(c, false)
	c.iterContext.init(c, true)
}

func (c *otApply) setLookupProps(p uint32) {
	c.lookupProps = p
	c.initIters()
}

// matchKind says how a rule's values match glyphs.
const (
	mkNone     = iota // any glyph
	mkGlyph           // the value is the glyph
	mkClass           // the value is the glyph's class in cls
	mkCoverage        // the value is the offset from base of a coverage of the glyph
)

type matchFn struct {
	kind uint8
	cls  reader // class definition (mkClass)
	base reader // the subtable (mkCoverage)
}

func (m *matchFn) match(g uint16, v int) bool {
	switch m.kind {
	case mkGlyph:
		return int(g) == v
	case mkClass:
		return classOf(m.cls, g) == v
	case mkCoverage:
		return coverageIndex(m.base.sub(v), g) >= 0
	}
	return true
}

// values is an array of 16-bit values in a table.
type values struct {
	r   reader
	off int
}

func (v values) at(i int) int { return v.r.u16(v.off + 2*i) }

// skippy is HarfBuzz's skipping iterator.
type skippy struct {
	c                                   *otApply
	idx, end                            int
	props                               uint32
	ignoreZWNJ, ignoreZWJ, ignoreHidden bool
	mask                                uint32
	perSyllable                         bool
	syllable                            uint8
	fn                                  matchFn
	vals                                values
}

func (s *skippy) init(c *otApply, contextMatch bool) {
	s.c = c
	s.end = len(c.b.info)
	s.fn = matchFn{}
	s.props = c.lookupProps
	// ZWNJ is ignored when matching GPOS, or GSUB context when asked;
	// ZWJ when matching context, or when asked
	s.ignoreZWNJ = c.gpos || contextMatch && c.autoZWNJ
	s.ignoreZWJ = contextMatch || c.autoZWJ
	s.ignoreHidden = c.gpos
	s.mask = c.lookupMask
	if contextMatch {
		s.mask = ^uint32(0)
	}
	s.perSyllable = !c.gpos && c.perSyllable
	s.syllable = 0
}

func (s *skippy) reset(start int) {
	s.idx = start
	s.end = len(s.c.b.info)
	s.syllable = s.c.b.cur().syl
}

func (s *skippy) resetBack(start int) {
	s.idx = start
	s.syllable = s.c.b.cur().syl
}

func (s *skippy) resetFast(start int) { s.idx = start }

const (
	skipNo = iota
	skipYes
	skipMaybe
)

func (s *skippy) maySkip(g *otGlyph) int {
	if !s.c.checkGlyphProperty(g, s.props) {
		return skipYes
	}
	if g.isDefaultIgnorable() && (s.ignoreZWNJ || !g.isZWNJ()) && (s.ignoreZWJ || !g.isZWJ()) &&
		(s.ignoreHidden || !g.isHidden()) {
		return skipMaybe
	}
	return skipNo
}

const (
	mMatch = iota
	mNotMatch
	mSkip
)

func (s *skippy) match(g *otGlyph, v int) int {
	if s.perSyllable && s.syllable != 0 && s.syllable != g.syl {
		return mNotMatch
	}
	skip := s.maySkip(g)
	if skip == skipYes {
		return mSkip
	}
	// may match: no if the mask doesn't hold, else by the function
	matched := -1 // maybe
	if g.mask&s.mask == 0 {
		matched = 0
	} else if s.fn.kind != mkNone {
		if s.fn.match(g.gid, v) {
			matched = 1
		} else {
			matched = 0
		}
	}
	if matched == 1 || matched == -1 && skip == skipNo {
		return mMatch
	}
	if skip == skipNo {
		return mNotMatch
	}
	return mSkip
}

// next moves to the next glyph that matches value v, false at one that
// doesn't (or at the end).
func (s *skippy) next(v int) bool {
	info := s.c.b.info
	for s.idx < s.end-1 {
		s.idx++
		switch s.match(&info[s.idx], v) {
		case mMatch:
			return true
		case mNotMatch:
			return false
		}
	}
	return false
}

// prev moves to the previous glyph (in the output) that matches v.
func (s *skippy) prev(v int) bool {
	b := s.c.b
	for s.idx > 0 {
		s.idx--
		switch s.match(b.outAt(s.idx), v) {
		case mMatch:
			return true
		case mNotMatch:
			return false
		}
	}
	return false
}

// checkGlyphProperty reports whether a lookup with props applies to (does
// not ignore) glyph g.
func (c *otApply) checkGlyphProperty(g *otGlyph, props uint32) bool {
	gp := uint32(g.props)
	if gp&props&lfIgnoreFlags != 0 {
		return false
	}
	if gp&gpMark != 0 {
		if props&lfUseMarkFilteringSet != 0 {
			return c.face.gdef.markSetCovers(int(props>>16), g.gid)
		}
		if props&lfMarkAttachmentType != 0 {
			return props&lfMarkAttachmentType == gp&lfMarkAttachmentType
		}
	}
	return true
}

// setGlyphClass updates the current glyph's properties for its new
// glyph (HarfBuzz's _set_glyph_class).
func (c *otApply) setGlyphClass(g uint16, classGuess uint16, ligature, component bool) {
	cur := c.b.cur()
	props := cur.props | gpSubstituted
	if ligature {
		props |= gpLigated
		props &^= gpMultiplied
	}
	if component {
		props |= gpMultiplied
	}
	switch {
	case c.hasClasses:
		cur.props = props&gpPreserve | c.face.gdef.props(g)
	case classGuess != 0:
		cur.props = props&gpPreserve | classGuess
	default:
		cur.props = props
	}
}

func (c *otApply) replaceGlyph(g uint16) {
	c.setGlyphClass(g, 0, false, false)
	c.b.replaceGlyph(g)
}

func (c *otApply) replaceGlyphInplace(g uint16) {
	c.setGlyphClass(g, 0, false, false)
	c.b.cur().gid = g
}

func (c *otApply) replaceGlyphWithLigature(g uint16, classGuess uint16) {
	c.setGlyphClass(g, classGuess, true, false)
	c.b.replaceGlyph(g)
}

func (c *otApply) outputGlyphForComponent(g uint16, classGuess uint16) {
	c.setGlyphClass(g, classGuess, false, true)
	c.b.outputGlyph(g)
}

// matchInput matches count glyphs from the current one (the first, not
// matched: the rule was found by it) against vals; it notes their
// positions in matchPos and returns the end of the match and the total
// of their ligature components.
func (c *otApply) matchInput(count int, vals values, fn matchFn) (ok bool, end, totalComps int) {
	b := c.b
	if count == 1 {
		c.matchPos[0] = b.idx
		return true, b.idx + 1, b.cur().ligNumComps()
	}
	if count > maxContext {
		return false, 0, 0
	}
	it := &c.iterInput
	it.reset(b.idx)
	it.fn = fn
	firstID, firstComp := b.cur().ligID(), b.cur().ligComp()
	const (
		notChecked = iota
		mayNotSkip
		maySkip
	)
	ligbase := notChecked
	for i := 1; i < count; i++ {
		if !it.next(vals.at(i - 1)) {
			return false, 0, 0
		}
		c.matchPos[i] = it.idx
		g := &b.info[it.idx]
		thisID, thisComp := g.ligID(), g.ligComp()
		if firstID != 0 && firstComp != 0 {
			// the first was attached to a previous ligature component:
			// all must be attached to the same one, unless it is a base
			// ligature this lookup ignores
			if firstID != thisID || firstComp != thisComp {
				if ligbase == notChecked {
					found := false
					j := len(b.out)
					if b.haveOutput {
						for j > 0 && b.out[j-1].ligID() == firstID {
							if b.out[j-1].ligComp() == 0 {
								j--
								found = true
								break
							}
							j--
						}
					}
					if found && it.maySkip(&b.out[j]) == skipYes {
						ligbase = maySkip
					} else {
						ligbase = mayNotSkip
					}
				}
				if ligbase == mayNotSkip {
					return false, 0, 0
				}
			}
		} else if thisID != 0 && thisComp != 0 && thisID != firstID {
			// none attached to a ligature component but the first's own
			return false, 0, 0
		}
		totalComps += g.ligNumCompsInLigation()
	}
	totalComps += b.cur().ligNumComps()
	c.matchPos[0] = b.idx
	return true, it.idx + 1, totalComps
}

// ligateInput replaces the count glyphs matched (to matchEnd) with the
// ligature glyph lig (HarfBuzz's ligate_input).
func (c *otApply) ligateInput(count, matchEnd int, lig uint16, totalComps int) {
	b := c.b
	b.mergeClusters(b.idx, matchEnd)
	// a base and marks ligate into a base, marks into a mark ligature
	// (which keeps its ligature id); anything else is a ligature
	isBaseLig := b.info[c.matchPos[0]].isBase()
	isMarkLig := b.info[c.matchPos[0]].isMark()
	for i := 1; i < count; i++ {
		if !b.info[c.matchPos[i]].isMark() {
			isBaseLig, isMarkLig = false, false
			break
		}
	}
	isLig := !isBaseLig && !isMarkLig
	var klass uint16
	ligID := 0
	if isLig {
		klass = gpLigature
		ligID = b.allocateLigID()
	}
	lastLigID := b.cur().ligID()
	lastNumComps := b.cur().ligNumComps()
	compsSoFar := lastNumComps
	if isLig {
		b.cur().setLigPropsForLigature(ligID, totalComps)
		if b.cur().genCat() == gcNonSpacingMark {
			b.cur().setGenCat(gcOtherLetter)
		}
	}
	c.replaceGlyphWithLigature(lig, klass)
	for i := 1; i < count; i++ {
		for b.idx < c.matchPos[i] && b.successful {
			if isLig {
				thisComp := b.cur().ligComp()
				if thisComp == 0 {
					thisComp = lastNumComps
				}
				newComp := compsSoFar - lastNumComps + min(thisComp, lastNumComps)
				b.cur().setLigPropsForMark(ligID, newComp)
			}
			b.nextGlyph()
		}
		lastLigID = b.cur().ligID()
		lastNumComps = b.cur().ligNumCompsInLigation()
		compsSoFar += lastNumComps
		b.skipGlyph() // the component
	}
	if !isMarkLig && lastLigID != 0 {
		// marks after the ligature attached to the last component
		for i := b.idx; i < len(b.info); i++ {
			g := &b.info[i]
			if g.ligID() != lastLigID {
				break
			}
			thisComp := g.ligComp()
			if thisComp == 0 {
				break
			}
			g.setLigPropsForMark(ligID, compsSoFar-lastNumComps+min(thisComp, lastNumComps))
		}
	}
}

// matchBacktrack matches the count glyphs before the current one against
// vals (nearest first).
func (c *otApply) matchBacktrack(count int, vals values, fn matchFn) bool {
	if count == 0 {
		return true
	}
	it := &c.iterContext
	it.resetBack(c.b.backtrackLen())
	it.fn = fn
	for i := range count {
		if !it.prev(vals.at(i)) {
			return false
		}
	}
	return true
}

// matchLookahead matches count glyphs from start against vals.
func (c *otApply) matchLookahead(count int, vals values, fn matchFn, start int) bool {
	if count == 0 {
		return true
	}
	it := &c.iterContext
	it.reset(start - 1)
	it.fn = fn
	for i := range count {
		if !it.next(vals.at(i)) {
			return false
		}
	}
	return true
}

// recurse applies lookup li at the current glyph, for a contextual rule.
func (c *otApply) recurse(li int) bool {
	if c.nestingLeft == 0 || li >= len(c.t.lookups) {
		return false
	}
	c.b.maxOps--
	if c.b.maxOps < 0 {
		c.b.successful = false
		return false
	}
	c.nestingLeft--
	savedProps, savedIndex := c.lookupProps, c.lookupIndex
	l := &c.t.lookups[li]
	c.lookupIndex = li
	c.setLookupProps(uint32(l.flag) | uint32(l.markSet)<<16)
	// (the nested lookup matches glyphs of its own)
	savedPos := c.matchPos
	ok := c.applyLookupAt(l)
	c.matchPos = savedPos
	c.lookupIndex = savedIndex
	c.setLookupProps(savedProps)
	c.nestingLeft++
	return ok
}

// applyLookupAt applies the first subtable of l that applies at the
// current glyph.
func (c *otApply) applyLookupAt(l *otLookup) bool {
	for i := range l.subs {
		if c.applySubtable(&l.subs[i]) {
			return true
		}
	}
	return false
}

func (c *otApply) applySubtable(st *otSubtable) bool {
	if c.gpos {
		return c.applyGPOS(st)
	}
	return c.applyGSUB(st)
}

// applyLookupRecords applies a matched rule's lookups (count glyphs
// matched, ending at matchEnd), adjusting the positions of the glyphs
// matched as the nested lookups change their number (HarfBuzz's
// apply_lookup).
func (c *otApply) applyLookupRecords(count int, recs values, nrec int, matchEnd int) {
	b := c.b
	bl := b.backtrackLen()
	end := bl + matchEnd - b.idx
	delta := bl - b.idx
	for j := 0; j < count; j++ {
		c.matchPos[j] += delta
	}
	for i := 0; i < nrec && b.successful; i++ {
		idx := recs.at(2 * i)
		if idx >= count {
			continue
		}
		origLen := b.backtrackLen() + b.lookaheadLen()
		if c.matchPos[idx] >= origLen {
			continue
		}
		if !b.moveTo(c.matchPos[idx]) {
			break
		}
		if b.maxOps <= 0 {
			break
		}
		if !c.recurse(recs.at(2*i + 1)) {
			continue
		}
		newLen := b.backtrackLen() + b.lookaheadLen()
		d := newLen - origLen
		if d == 0 {
			continue
		}
		end += d
		if end < c.matchPos[idx] {
			d += c.matchPos[idx] - end
			end = c.matchPos[idx]
		}
		next := idx + 1
		if d > 0 {
			if d+count > maxContext {
				break
			}
		} else {
			d = max(d, next-count)
			next -= d
		}
		copy(c.matchPos[next+d:count+d], c.matchPos[next:count])
		next += d
		count += d
		for j := idx + 1; j < next; j++ {
			c.matchPos[j] = c.matchPos[j-1] + 1
		}
		for ; next < count; next++ {
			c.matchPos[next] += d
		}
	}
	b.moveTo(end)
}

// applyContextRule applies a rule (inputCount glyphs, the first matched
// already) if its input matches.
func (c *otApply) applyContextRule(inputCount int, input values, fn matchFn, nrec int, recs values) bool {
	ok, end, _ := c.matchInput(inputCount, input, fn)
	if !ok {
		return false
	}
	c.applyLookupRecords(inputCount, recs, nrec, end)
	return true
}

// applyChainRule applies a chaining rule if its backtrack, input and
// lookahead match.
func (c *otApply) applyChainRule(nb int, back values, bfn matchFn, ni int, input values, ifn matchFn,
	nl int, ahead values, lfn matchFn, nrec int, recs values) bool {
	if ni > maxContext {
		return false
	}
	ok, end, _ := c.matchInput(ni, input, ifn)
	if !ok || !c.matchLookahead(nl, ahead, lfn, end) {
		return false
	}
	if !c.matchBacktrack(nb, back, bfn) {
		return false
	}
	c.applyLookupRecords(ni, recs, nrec, end)
	return true
}

// applyContext applies a sequence context subtable (GSUB 5, GPOS 7).
func (c *otApply) applyContext(st reader) bool {
	g := c.b.cur().gid
	switch st.u16(0) {
	case 1:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || i >= st.u16(4) {
			return false
		}
		rs := st.sub(st.u16(6 + 2*i))
		fn := matchFn{kind: mkGlyph}
		return c.applyRuleSet(rs, fn)
	case 2:
		if coverageIndex(st.sub(st.u16(2)), g) < 0 {
			return false
		}
		cls := st.sub(st.u16(4))
		i := classOf(cls, g)
		if i >= st.u16(6) {
			return false
		}
		rs := st.sub(st.u16(8 + 2*i))
		fn := matchFn{kind: mkClass, cls: cls}
		return c.applyRuleSet(rs, fn)
	case 3:
		n, nrec := st.u16(2), st.u16(4)
		if n == 0 || coverageIndex(st.sub(st.u16(6)), g) < 0 {
			return false
		}
		fn := matchFn{kind: mkCoverage, base: st}
		return c.applyContextRule(n, values{st, 8}, fn, nrec, values{st, 6 + 2*n})
	}
	return false
}

// count returns the count at off of an array of size-byte records after
// it, bounded by the data (a malformed font's counts make no long loops).
func count(r reader, off, size int) int {
	return min(r.u16(off), max(len(r.b)-off-2, 0)/size)
}

func (c *otApply) applyRuleSet(rs reader, fn matchFn) bool {
	for i, n := 0, count(rs, 0, 2); i < n; i++ {
		r := rs.sub(rs.u16(2 + 2*i))
		cnt, nrec := r.u16(0), r.u16(2)
		if cnt == 0 {
			continue
		}
		if c.applyContextRule(cnt, values{r, 4}, fn, nrec, values{r, 4 + 2*(cnt-1)}) {
			return true
		}
	}
	return false
}

// applyChainContext applies a chained sequence context subtable (GSUB 6,
// GPOS 8).
func (c *otApply) applyChainContext(st reader) bool {
	g := c.b.cur().gid
	switch st.u16(0) {
	case 1:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || i >= st.u16(4) {
			return false
		}
		fn := matchFn{kind: mkGlyph}
		return c.applyChainRuleSet(st.sub(st.u16(6+2*i)), fn, fn, fn)
	case 2:
		if coverageIndex(st.sub(st.u16(2)), g) < 0 {
			return false
		}
		bfn := matchFn{kind: mkClass, cls: st.sub(st.u16(4))}
		ifn := matchFn{kind: mkClass, cls: st.sub(st.u16(6))}
		lfn := matchFn{kind: mkClass, cls: st.sub(st.u16(8))}
		i := classOf(ifn.cls, g)
		if i >= st.u16(10) {
			return false
		}
		return c.applyChainRuleSet(st.sub(st.u16(12+2*i)), bfn, ifn, lfn)
	case 3:
		nb := st.u16(2)
		o := 4 + 2*nb
		ni := st.u16(o)
		if ni == 0 || coverageIndex(st.sub(st.u16(o+2)), g) < 0 {
			return false
		}
		o2 := o + 2 + 2*ni
		nl := st.u16(o2)
		o3 := o2 + 2 + 2*nl
		fn := matchFn{kind: mkCoverage, base: st}
		return c.applyChainRule(nb, values{st, 4}, fn, ni, values{st, o + 4}, fn, nl, values{st, o2 + 2}, fn,
			st.u16(o3), values{st, o3 + 2})
	}
	return false
}

func (c *otApply) applyChainRuleSet(rs reader, bfn, ifn, lfn matchFn) bool {
	for i, n := 0, count(rs, 0, 2); i < n; i++ {
		r := rs.sub(rs.u16(2 + 2*i))
		nb := r.u16(0)
		o := 2 + 2*nb
		ni := r.u16(o)
		if ni == 0 {
			continue
		}
		o2 := o + 2 + 2*(ni-1)
		nl := r.u16(o2)
		o3 := o2 + 2 + 2*nl
		if c.applyChainRule(nb, values{r, 2}, bfn, ni, values{r, o + 2}, ifn, nl, values{r, o2 + 2}, lfn,
			r.u16(o3), values{r, o3 + 2}) {
			return true
		}
	}
	return false
}

// applyString applies lookup l to the whole buffer: forward, through the
// output, or backward in place for a reverse chaining substitution
// (HarfBuzz's apply_string).
func (c *otApply) applyString(l *otLookup) {
	b := c.b
	if len(b.info) == 0 || c.lookupMask == 0 {
		return
	}
	c.setLookupProps(uint32(l.flag) | uint32(l.markSet)<<16)
	if !l.reverse {
		if !c.gpos {
			b.clearOutput()
		}
		b.idx = 0
		for b.idx < len(b.info) && b.successful {
			g := &b.info[b.idx]
			if l.digest.mayHave(g.gid) && g.mask&c.lookupMask != 0 && c.checkGlyphProperty(g, c.lookupProps) &&
				c.applyLookupAt(l) {
				continue
			}
			b.nextGlyph()
		}
		if !c.gpos {
			b.sync()
		}
		return
	}
	for b.idx = len(b.info) - 1; b.idx >= 0 && b.successful; b.idx-- {
		g := &b.info[b.idx]
		if l.digest.mayHave(g.gid) && g.mask&c.lookupMask != 0 && c.checkGlyphProperty(g, c.lookupProps) {
			c.applyLookupAt(l)
		}
	}
}

// wouldApply reports whether lookup l would substitute exactly the glyph
// sequence gs (HarfBuzz's would_apply, for the Indic shaper's tests of
// what forms a font has); zeroContext rejects rules with context.
func (t *otTable) wouldApply(l *otLookup, gs []uint16, zeroContext bool) bool {
	if len(gs) == 0 {
		return false
	}
	for i := range l.subs {
		if t.wouldApplySubtable(&l.subs[i], gs, zeroContext) {
			return true
		}
	}
	return false
}

func (t *otTable) wouldApplySubtable(sub *otSubtable, gs []uint16, zeroContext bool) bool {
	st := sub.r
	g := gs[0]
	switch sub.typ {
	case 1, 2, 3, 8:
		return len(gs) == 1 && coverageIndex(firstCoverage(st, sub.typ, true), g) >= 0
	case 4:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || i >= st.u16(4) {
			return false
		}
		ls := st.sub(st.u16(6 + 2*i))
	next:
		for j, n := 0, count(ls, 0, 2); j < n; j++ {
			lg := ls.sub(ls.u16(2 + 2*j))
			if lg.u16(2) != len(gs) {
				continue
			}
			for k := 1; k < len(gs); k++ {
				if lg.u16(4+2*(k-1)) != int(gs[k]) {
					continue next
				}
			}
			return true
		}
		return false
	case 5:
		return wouldApplyContext(st, gs)
	case 6:
		return wouldApplyChain(st, gs, zeroContext)
	}
	return false
}

func wouldMatch(gs []uint16, count int, vals values, fn matchFn) bool {
	if count != len(gs) {
		return false
	}
	for i := 1; i < count; i++ {
		if !fn.match(gs[i], vals.at(i-1)) {
			return false
		}
	}
	return true
}

func wouldApplyContext(st reader, gs []uint16) bool {
	g := gs[0]
	ruleSet := func(rs reader, fn matchFn) bool {
		for i, n := 0, count(rs, 0, 2); i < n; i++ {
			r := rs.sub(rs.u16(2 + 2*i))
			if wouldMatch(gs, r.u16(0), values{r, 4}, fn) {
				return true
			}
		}
		return false
	}
	switch st.u16(0) {
	case 1:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || i >= st.u16(4) {
			return false
		}
		return ruleSet(st.sub(st.u16(6+2*i)), matchFn{kind: mkGlyph})
	case 2:
		if coverageIndex(st.sub(st.u16(2)), g) < 0 {
			return false
		}
		cls := st.sub(st.u16(4))
		i := classOf(cls, g)
		if i >= st.u16(6) {
			return false
		}
		return ruleSet(st.sub(st.u16(8+2*i)), matchFn{kind: mkClass, cls: cls})
	case 3:
		n := st.u16(2)
		if n == 0 || coverageIndex(st.sub(st.u16(6)), g) < 0 {
			return false
		}
		return wouldMatch(gs, n, values{st, 8}, matchFn{kind: mkCoverage, base: st})
	}
	return false
}

func wouldApplyChain(st reader, gs []uint16, zeroContext bool) bool {
	g := gs[0]
	ruleSet := func(rs reader, fn matchFn) bool {
		for i, n := 0, count(rs, 0, 2); i < n; i++ {
			r := rs.sub(rs.u16(2 + 2*i))
			nb := r.u16(0)
			o := 2 + 2*nb
			ni := r.u16(o)
			nl := r.u16(o + 2 + 2*max(ni-1, 0))
			if zeroContext && (nb != 0 || nl != 0) {
				continue
			}
			if wouldMatch(gs, ni, values{r, o + 2}, fn) {
				return true
			}
		}
		return false
	}
	switch st.u16(0) {
	case 1:
		i := coverageIndex(st.sub(st.u16(2)), g)
		if i < 0 || i >= st.u16(4) {
			return false
		}
		return ruleSet(st.sub(st.u16(6+2*i)), matchFn{kind: mkGlyph})
	case 2:
		if coverageIndex(st.sub(st.u16(2)), g) < 0 {
			return false
		}
		cls := st.sub(st.u16(6))
		i := classOf(cls, g)
		if i >= st.u16(10) {
			return false
		}
		return ruleSet(st.sub(st.u16(12+2*i)), matchFn{kind: mkClass, cls: cls})
	case 3:
		nb := st.u16(2)
		o := 4 + 2*nb
		ni := st.u16(o)
		if ni == 0 || coverageIndex(st.sub(st.u16(o+2)), g) < 0 {
			return false
		}
		nl := st.u16(o + 2 + 2*ni)
		if zeroContext && (nb != 0 || nl != 0) {
			return false
		}
		return wouldMatch(gs, ni, values{st, o + 4}, matchFn{kind: mkCoverage, base: st})
	}
	return false
}
