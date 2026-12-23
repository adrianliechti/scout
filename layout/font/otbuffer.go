package font

// The buffer of glyphs being shaped (HarfBuzz's hb_buffer_t): the input
// glyphs, and, while a lookup is applied, the output it writes them to
// (substitutions may change the number of glyphs); clusters (the byte
// offset in the text of the characters a glyph stands for) are merged as
// glyphs are reordered and joined, as HarfBuzz merges them.

// otGlyph is a glyph being shaped (hb_glyph_info_t and the variables
// HarfBuzz's shapers keep in it).
type otGlyph struct {
	cp      rune   // the character it was mapped from
	gid     uint16 // the glyph
	props   uint16 // glyph properties (gp*)
	cluster int32
	mask    uint32
	uprops  uint16 // general category, flags (up*), modified combining class << 8
	lig     uint8  // ligature id << 5 | is-ligature 0x10 | component
	syl     uint8  // syllable serial << 4 | syllable type
	cat     uint8  // the shaper's category of the character
	pos     uint8  // the shaper's position (Indic) or other auxiliary value
}

// otPos is a glyph's position (hb_glyph_position_t), in font units.
type otPos struct {
	xAdv, yAdv, xOff, yOff int32
	chain                  int16 // the attachment's distance to its parent
	attach                 uint8 // attachCursive or attachMark
}

const (
	attachMark    = 1
	attachCursive = 2
)

// Unicode properties (HarfBuzz's UPROPS_MASK_*).
const (
	upGenCat       = 0x1f
	upIgnorable    = 0x20
	upHidden       = 0x40
	upContinuation = 0x80
	upZWJ          = 0x100 // (format characters: high byte)
	upZWNJ         = 0x200
)

// General categories in HarfBuzz's order (hb_unicode_general_category_t).
const (
	gcControl = iota
	gcFormat
	gcUnassigned
	gcPrivateUse
	gcSurrogate
	gcLowercaseLetter
	gcModifierLetter
	gcOtherLetter
	gcTitlecaseLetter
	gcUppercaseLetter
	gcSpacingMark
	gcEnclosingMark
	gcNonSpacingMark
	gcDecimalNumber
	gcLetterNumber
	gcOtherNumber
	gcConnectPunct
	gcDashPunct
	gcClosePunct
	gcFinalPunct
	gcInitialPunct
	gcOtherPunct
	gcOpenPunct
	gcCurrencySymbol
	gcModifierSymbol
	gcMathSymbol
	gcOtherSymbol
	gcLineSeparator
	gcParagraphSeparator
	gcSpaceSeparator
)

func (g *otGlyph) genCat() int { return int(g.uprops & upGenCat) }

func (g *otGlyph) isUnicodeMark() bool {
	gc := g.genCat()
	return gc == gcSpacingMark || gc == gcEnclosingMark || gc == gcNonSpacingMark
}

// ccc returns the glyph's modified combining class (marks only).
func (g *otGlyph) ccc() uint8 {
	if !g.isUnicodeMark() {
		return 0
	}
	return uint8(g.uprops >> 8)
}

func (g *otGlyph) setGenCat(gc int) {
	g.uprops = uint16(gc) | g.uprops&(0xff&^upGenCat)
}

// isDefaultIgnorable reports a default ignorable no substitution
// touched.
func (g *otGlyph) isDefaultIgnorable() bool {
	return g.uprops&upIgnorable != 0 && g.props&gpSubstituted == 0
}
func (g *otGlyph) isZWJ() bool {
	return g.genCat() == gcFormat && g.uprops&upZWJ != 0
}
func (g *otGlyph) isZWNJ() bool {
	return g.genCat() == gcFormat && g.uprops&upZWNJ != 0
}
func (g *otGlyph) isHidden() bool { return g.uprops&upHidden != 0 }

func (g *otGlyph) isMark() bool     { return g.props&gpMark != 0 }
func (g *otGlyph) isBase() bool     { return g.props&gpBase != 0 }
func (g *otGlyph) isLigature() bool { return g.props&gpLigature != 0 }

func (g *otGlyph) substituted() bool { return g.props&gpSubstituted != 0 }
func (g *otGlyph) ligated() bool     { return g.props&gpLigated != 0 }
func (g *otGlyph) multiplied() bool  { return g.props&gpMultiplied != 0 }
func (g *otGlyph) ligatedAndDidntMultiply() bool {
	return g.ligated() && !g.multiplied()
}

// Ligature properties (HarfBuzz's lig_props).
const isLigBase = 0x10

func (g *otGlyph) setLigPropsForLigature(id, numComps int) {
	g.lig = uint8(id<<5) | isLigBase | uint8(numComps&0x0f)
}
func (g *otGlyph) setLigPropsForMark(id, comp int)  { g.lig = uint8(id<<5) | uint8(comp&0x0f) }
func (g *otGlyph) setLigPropsForComponent(comp int) { g.setLigPropsForMark(0, comp) }
func (g *otGlyph) ligID() int                       { return int(g.lig >> 5) }
func (g *otGlyph) ligatedInternal() bool            { return g.lig&isLigBase != 0 }
func (g *otGlyph) ligComp() int {
	if g.ligatedInternal() {
		return 0
	}
	return int(g.lig & 0x0f)
}
func (g *otGlyph) ligNumComps() int {
	if g.props&gpLigature != 0 && g.ligatedInternal() {
		return int(g.lig & 0x0f)
	}
	return 1
}

// ligNumCompsInLigation is the components a glyph adds to a ligature it
// becomes part of: none for the pieces of a multiple substitution after
// the first, which belong to the first's component (as marks attach to
// the first only).
func (g *otGlyph) ligNumCompsInLigation() int {
	if g.multiplied() && g.ligComp() != 0 {
		return 0
	}
	return g.ligNumComps()
}

// otBuffer is the buffer of glyphs being shaped.
type otBuffer struct {
	info       []otGlyph
	out        []otGlyph // the output of a lookup (haveOutput)
	pos        []otPos
	idx        int
	haveOutput bool
	successful bool
	maxOps     int
	maxLen     int // the most glyphs substitutions may make (HarfBuzz's max_len)
	serial     uint32
	// scratch flags
	hasBroken, hasIgnorables, hasCGJ, hasAttachment, hasContinuations bool
	// context: the character before the text shaped (0: none)
	pre rune
	// joining scripts: the joining types of what is before and after the
	// text; rtl: it is set right to left
	preJoin, postJoin uint8
	rtl               bool
}

func (b *otBuffer) reset() {
	b.info, b.out, b.pos = b.info[:0], b.out[:0], b.pos[:0]
	b.idx, b.haveOutput, b.successful = 0, false, true
	b.serial = 0
	b.hasBroken, b.hasIgnorables, b.hasCGJ, b.hasAttachment, b.hasContinuations = false, false, false, false, false
	b.pre = 0
	b.preJoin, b.postJoin, b.rtl = joinU, joinU, false
}

func (b *otBuffer) cur() *otGlyph { return &b.info[b.idx] }

// prev returns the last glyph of the output.
func (b *otBuffer) prev() *otGlyph { return &b.out[len(b.out)-1] }

func (b *otBuffer) clearOutput() {
	b.haveOutput = true
	b.out = b.out[:0]
}

// sync makes the output the buffer.
func (b *otBuffer) sync() {
	if !b.haveOutput {
		return
	}
	b.out = append(b.out, b.info[b.idx:]...)
	b.info, b.out = b.out, b.info[:0]
	b.haveOutput = false
	b.idx = 0
}

func (b *otBuffer) nextGlyph() {
	if b.haveOutput {
		b.out = append(b.out, b.info[b.idx])
	}
	b.idx++
}

func (b *otBuffer) nextGlyphs(n int) {
	if b.haveOutput {
		b.out = append(b.out, b.info[b.idx:b.idx+n]...)
	}
	b.idx += n
}

func (b *otBuffer) skipGlyph() { b.idx++ }

func (b *otBuffer) replaceGlyph(g uint16) {
	if b.haveOutput {
		o := b.info[b.idx]
		o.gid = g
		b.out = append(b.out, o)
	} else {
		b.info[b.idx].gid = g
	}
	b.idx++
}

// outputGlyph appends a copy of the current glyph (or of the last output
// one at the end) as glyph g, without consuming the current one.
func (b *otBuffer) outputGlyph(g uint16) *otGlyph {
	var o otGlyph
	if len(b.out) >= b.maxLen {
		b.successful = false
		return &otGlyph{}
	}
	switch {
	case b.idx < len(b.info):
		o = b.info[b.idx]
	case len(b.out) > 0:
		o = b.out[len(b.out)-1]
	default:
		b.successful = false
		return &otGlyph{}
	}
	o.gid = g
	b.out = append(b.out, o)
	return &b.out[len(b.out)-1]
}

func (b *otBuffer) outputInfo(g otGlyph) {
	if len(b.out) >= b.maxLen {
		b.successful = false
		return
	}
	b.out = append(b.out, g)
}

// backtrackLen is the number of glyphs before the current one (in the
// output, if any).
func (b *otBuffer) backtrackLen() int {
	if b.haveOutput {
		return len(b.out)
	}
	return b.idx
}

func (b *otBuffer) lookaheadLen() int { return len(b.info) - b.idx }

// outAt returns glyph i of what precedes the current glyph.
func (b *otBuffer) outAt(i int) *otGlyph {
	if b.haveOutput {
		return &b.out[i]
	}
	return &b.info[i]
}

// moveTo moves the current position to i, counted in the output.
func (b *otBuffer) moveTo(i int) bool {
	if !b.haveOutput {
		b.idx = i
		return true
	}
	if !b.successful {
		return false
	}
	switch {
	case len(b.out) < i:
		n := i - len(b.out)
		if b.idx+n > len(b.info) {
			b.successful = false
			return false
		}
		b.out = append(b.out, b.info[b.idx:b.idx+n]...)
		b.idx += n
	case len(b.out) > i:
		n := len(b.out) - i
		if b.idx < n {
			// room before idx: shift the input forward
			grow := n - b.idx
			b.info = append(b.info, make([]otGlyph, grow)...)
			copy(b.info[b.idx+grow:], b.info[b.idx:len(b.info)-grow])
			b.idx += grow
		}
		b.idx -= n
		copy(b.info[b.idx:], b.out[i:])
		b.out = b.out[:i]
	}
	return true
}

// mergeClusters gives glyphs start to end of the input the smallest of
// their clusters, extended over the glyphs sharing their clusters.
func (b *otBuffer) mergeClusters(start, end int) {
	if end-start < 2 || !b.successful {
		return
	}
	info := b.info
	cluster := info[start].cluster
	for i := start + 1; i < end; i++ {
		cluster = min(cluster, info[i].cluster)
	}
	if cluster != info[end-1].cluster {
		for end < len(info) && info[end-1].cluster == info[end].cluster {
			end++
		}
	}
	if cluster != info[start].cluster {
		for b.idx < start && info[start-1].cluster == info[start].cluster {
			start--
		}
	}
	if b.idx == start && info[start].cluster != cluster && b.haveOutput {
		for j := len(b.out); j > 0 && b.out[j-1].cluster == info[start].cluster; j-- {
			b.out[j-1].cluster = cluster
		}
	}
	for i := start; i < end; i++ {
		info[i].cluster = cluster
	}
}

// mergeOutClusters is mergeClusters over the output.
func (b *otBuffer) mergeOutClusters(start, end int) {
	if end-start < 2 {
		return
	}
	out := b.out
	cluster := out[start].cluster
	for i := start + 1; i < end; i++ {
		cluster = min(cluster, out[i].cluster)
	}
	for start > 0 && out[start-1].cluster == out[start].cluster {
		start--
	}
	for end < len(out) && out[end-1].cluster == out[end].cluster {
		end++
	}
	if end == len(out) {
		for i := b.idx; i < len(b.info) && b.info[i].cluster == out[end-1].cluster; i++ {
			b.info[i].cluster = cluster
		}
	}
	for i := start; i < end; i++ {
		out[i].cluster = cluster
	}
}

// deleteGlyph removes the current glyph, merging its cluster into a
// neighbor's when no other glyph keeps it.
func (b *otBuffer) deleteGlyph() {
	cluster := b.info[b.idx].cluster
	switch {
	case b.idx+1 < len(b.info) && cluster == b.info[b.idx+1].cluster,
		len(b.out) > 0 && cluster == b.out[len(b.out)-1].cluster:
		// the cluster survives
	case len(b.out) > 0:
		if old := b.out[len(b.out)-1].cluster; cluster < old {
			for i := len(b.out); i > 0 && b.out[i-1].cluster == old; i-- {
				b.out[i-1].cluster = cluster
			}
		}
	case b.idx+1 < len(b.info):
		b.mergeClusters(b.idx, b.idx+2)
	}
	b.skipGlyph()
}

// deleteGlyphsInplace removes the glyphs filter accepts, merging their
// clusters (with positions: no output).
func (b *otBuffer) deleteGlyphsInplace(filter func(*otGlyph) bool) {
	j := 0
	info := b.info
	for i := range info {
		if filter(&info[i]) {
			cluster := info[i].cluster
			if i+1 < len(info) && cluster == info[i+1].cluster {
				continue
			}
			if j > 0 {
				if old := info[j-1].cluster; cluster < old {
					for k := j; k > 0 && info[k-1].cluster == old; k-- {
						info[k-1].cluster = cluster
					}
				}
				continue
			}
			if i+1 < len(info) {
				b.mergeClusters(i, i+2)
			}
			continue
		}
		if j != i {
			info[j] = info[i]
			b.pos[j] = b.pos[i]
		}
		j++
	}
	b.info = info[:j]
	b.pos = b.pos[:j]
}

// sort sorts glyphs start to end stably by less, merging the clusters of
// the glyphs moved (hb_buffer_t::sort, an insertion sort).
func (b *otBuffer) sort(start, end int, cmp func(a, b *otGlyph) int) {
	info := b.info
	for i := start + 1; i < end; i++ {
		j := i
		for j > start && cmp(&info[j-1], &info[i]) > 0 {
			j--
		}
		if i == j {
			continue
		}
		b.mergeClusters(j, i+1)
		t := info[i]
		copy(info[j+1:i+1], info[j:i])
		info[j] = t
	}
}

// reverseRange reverses glyphs start to end (and their positions).
func (b *otBuffer) reverseRange(start, end int) {
	for i, j := start, end-1; i < j; i, j = i+1, j-1 {
		b.info[i], b.info[j] = b.info[j], b.info[i]
	}
	if len(b.pos) == len(b.info) {
		for i, j := start, end-1; i < j; i, j = i+1, j-1 {
			b.pos[i], b.pos[j] = b.pos[j], b.pos[i]
		}
	}
}

// allocateLigID returns a new ligature id (1 to 7, cycling).
func (b *otBuffer) allocateLigID() int {
	for {
		b.serial++
		if id := int(b.serial & 7); id != 0 {
			return id
		}
	}
}
