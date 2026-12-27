package layout

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/internal/linebreak"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout/font"
)

// Text processing for inline layout (css-text-3): white space collapsing
// and transformation, text-transform, segmentation at soft wrap
// opportunities, and measurement.

type textData struct {
	generated string // the text of generated content

	// the text processed and measured (prepared), for the layouts of its
	// container after the first in a pass (intrinsic sizes, then the
	// final layout); it depends on the source text, the style and the
	// text before it
	src           string
	st            *Style
	before, after textBefore
	out           string
	segs          []seg
	breaks        bool // a line may break before the text
	m             *fmetrics
	end           float64 // the unrounded end of the last segment, less its rounded one
}

// textBefore is what the text of an inline formatting context up to a
// position means for the text after it.
type textBefore struct {
	space bool // it ends with a collapsible space (or a line starts there)
	lines linebreak.Breaker
	mode  linebreak.Mode // of its last text, which decides about the break after it
	// its last characters as shown, which tell where a word starts
	// (text-transform: capitalize)
	prev, prev2 rune
	// marked is how much of what processText returned shows for the text
	// before byte mark of its source
	mark, marked int
}

// lineStart is the start of a line.
var lineStart = textBefore{space: true}

// object adds an atomic inline to the text and reports whether a line may
// break before it. A ruby column counts as the text of its base.
func (t *textBefore) object(b *Box) bool {
	if b.kind != kRubyCol {
		t.prev, t.prev2 = '\ufffc', t.prev
		return t.lines.Next(linebreak.Object, "", t.mode)
	}
	breaks, first := false, true
	b.Children[0].Walk(func(x *Box) bool {
		if x.kind == kText {
			for _, r := range x.textString() {
				if unicode.IsSpace(r) {
					continue
				}
				if brk := t.lines.Next(r, "", t.mode); first {
					breaks, first = brk, false
				}
			}
			t.mode = x.Style.breakMode()
		}
		return true
	})
	return breaks
}

// prepared returns the processed and measured text of a text box, the one
// of its last layout while its source, style and the text before it, which
// it is added to, hold.
func (d *ifcData) prepared(lc *lctx, b *Box, before *textBefore) *textData {
	src := b.textString()
	td := b.text
	if td == nil {
		td = &textData{}
		b.text = td
	}
	if td.m != nil && td.st == b.Style && td.before == *before && td.src == src {
		*before = td.after
		return td
	}
	td.src, td.st, td.before = src, b.Style, *before
	td.out, td.segs, td.breaks = processText(src, b.Style, before, d.segs)
	// Keep only the finished segments on the box. Clones may still be
	// using them when we next prepare this text. For long runs transfer
	// the whole buffer instead of copying it or keeping it in the pool.
	if cap(td.segs) <= 256 {
		d.segs = td.segs[:0]
		td.segs = slices.Clone(td.segs)
	} else {
		d.segs = nil
	}
	td.after = *before
	td.m = lc.metrics(b.Style)
	if len(td.segs) > 0 {
		td.end = d.measureSegs(td.out, td.segs, td.m, b.Style, 0)
	}
	return td
}

// fmetrics are the font metrics of a style.
type fmetrics struct {
	f       *font.Font
	oblique bool
	size    float64
	asc     float64 // rounded ascent and descent: the content area
	desc    float64
	lh      float64 // line-height in px
	normal  float64 // that of line-height: normal
	xh      float64
	space   float64 // advance of a space
}

// leading returns the ascent and descent of the box's line-height box
// (CSS 2.1 §10.8.1: half the leading above, half below).
func (m *fmetrics) leading() (a, d float64) {
	l := m.lh - (m.asc + m.desc)
	a = m.asc + math.Floor(l/2)
	return a, m.lh - a
}

func (lc *lctx) metrics(st *Style) *fmetrics {
	if lc.fm == nil {
		lc.fm = map[*Style]*fmetrics{}
	}
	if m, ok := lc.fm[st]; ok {
		return m
	}
	f, obl := st.Font()
	size := st.FontSize
	if size < 0 {
		size = 0
	}
	fm := f.Metrics(size)
	m := &fmetrics{f: f, oblique: obl, size: size, asc: fm.Ascent, desc: fm.Descent, xh: fm.XHeight}
	switch {
	case st.LineHeight > 0:
		m.lh = snap(st.LineHeight)
	case st.LineHeightNum > 0:
		m.lh = float64(float32(snap(size)) * (float32(st.LineHeightNum) * 100) / 100)
	case st.LineHeightZero:
		m.lh = 0
	default:
		m.lh = fm.LineHeight
	}
	unit := func(v float64) float64 { return math.Floor(float64(float32(v))*64) / 64 } // (a float, then a LayoutUnit)
	m.lh, m.normal = unit(m.lh), unit(fm.LineHeight)
	if st.LineHeightMin {
		// The input's editor uses normal to avoid clipping text in a
		// short line. Blink also resets it for a percentage block size
		// (even when indefinite) or a fixed one taller than the line.
		line := math.Floor(m.lh)
		height := st.Height
		if line <= math.Round(size) || height.HasPct() || height.Fixed() && height.Px > line {
			m.lh = m.normal
		}
	}
	m.space = f.Advance(' ', size) + st.WordSpacing + st.LetterSpacing
	if st.CentralBaseline() {
		// vertical text aligns on the central baseline, halfway through
		// the font's height, the odd pixel above it (Blink's
		// FontMetrics::Ascent(kCentralBaseline))
		h := m.asc + m.desc
		m.desc = math.Floor(h / 2)
		m.asc = h - m.desc
	}
	lc.fm[st] = m
	return m
}

// seg is a unit of text between soft wrap opportunities: a word and the
// spaces after it.
type seg struct {
	start, wordEnd, end     int // byte offsets in the item's text
	src, srcWordEnd, srcEnd int
	w, sw                   float64 // widths of the word and of the trailing spaces
	fa, fd                  float64 // the fallback fonts' ascent and descent (line-height normal), 0: none
	spaces                  int     // trailing space count (for justification)
	brk                     bool    // a soft wrap opportunity after the segment
	forced                  bool    // a forced break (preserved newline) after it
	tabs                    bool    // its spaces are tabs (tabs.go)
	kern                    float32 // the part of w that kerns the word with the text before it
	tail                    float32 // and with the space after it
}

// processText collapses and transforms the white space of src for style st
// and splits it into segments. before is the text before it, to which it
// is added. breaks reports whether a line may break between the two.
func processText(src string, st *Style, before *textBefore, buf []seg) (text string, segs []seg, breaks bool) {
	segs = buf[:0]
	if st.TextSecurity != 0 && src != "" {
		// (spaces and line breaks are characters to hide, too)
		mode := st.breakMode()
		out := MaskText(src, st.TextSecurity)
		if before.mode != mode {
			b := before.lines
			breaks = b.Next(st.TextSecurity, "", before.mode)
		}
		for i, r := range out {
			brk := before.lines.Next(r, out[i+utf8.RuneLen(r):], mode)
			if i == 0 && before.mode == mode {
				breaks = brk
			}
		}
		before.mode, before.space = mode, false
		before.marked = len(MaskText(src[:min(before.mark, len(src))], st.TextSecurity))
		return out, append(segs, seg{end: len(out), wordEnd: len(out), srcEnd: len(src), srcWordEnd: len(src)}), breaks
	}
	ws := st.WhiteSpace
	collapse := ws.collapsesSpaces()
	keepNL := ws.preservesNewlines()
	wrap := ws.wraps()
	var out strings.Builder
	out.Grow(len(src))
	cur := seg{start: 0, src: 0}
	inSpaces := false // the current segment has trailing spaces
	hasWord := false
	lb, prevSpace := &before.lines, &before.space
	mode := st.breakMode()
	tr := uni.Transform{Case: st.TextTransform, Lang: st.Lang, Prev: before.prev, Prev2: before.prev2}
	mark := before.mark
	shy := false // the last character is a soft hyphen, not to break at
	closeSeg := func(srcAt int, brk, forced bool) {
		if !inSpaces {
			cur.wordEnd = out.Len()
			cur.srcWordEnd = srcAt
		}
		cur.end = out.Len()
		cur.srcEnd = srcAt
		cur.brk = brk
		cur.forced = forced
		segs = append(segs, cur)
		cur = seg{start: out.Len(), src: srcAt}
		inSpaces = false
		hasWord = false
	}
	for i := 0; i < len(src); {
		if i >= mark {
			before.marked, mark = out.Len(), len(src)+1
		}
		r, n := utf8.DecodeRuneInString(src[i:])
		isNL := r == '\n' || r == '\r' && !keepNL
		if r == '\r' && keepNL {
			// CR LF counts as one newline
			if i+1 < len(src) && src[i+1] == '\n' {
				i++
				continue
			}
			isNL = true
		}
		isSpace := r == ' ' || r == '\t' || r == '\f' && collapse || isNL && !keepNL
		switch {
		case isNL && keepNL:
			// (pre-line: the spaces before the newline hang at the line end)
			closeSeg(i, false, true)
			cur.src = i + n
			*prevSpace = true
			*lb = linebreak.Breaker{}
			tr.Prev = ' '
		case isSpace && collapse:
			if *prevSpace {
				if out.Len() == cur.start {
					cur.src = i + n // (the text starts after the space)
				}
				break
			}
			if !inSpaces {
				cur.wordEnd = out.Len()
				cur.srcWordEnd = i
				inSpaces = true
			}
			out.WriteByte(' ')
			lb.Next(' ', "", mode)
			cur.spaces++
			*prevSpace = true
			tr.Prev = ' '
		case isSpace: // preserved
			if ws == WhiteSpaceBreakSpaces { // a line may end after each space
				if inSpaces {
					closeSeg(i, true, false)
				} else if i == 0 {
					breaks = before.prev == ' ' || before.prev == '\t'
				}
			}
			if tab := r == '\t'; tab != cur.tabs {
				if out.Len() > cur.start {
					closeSeg(i, false, false)
				}
				cur.tabs = tab
			}
			if !inSpaces {
				cur.wordEnd = out.Len()
				cur.srcWordEnd = i
				inSpaces = true
			}
			lb.Next(' ', "", mode)
			if r == '\t' {
				out.WriteByte('\t')
			} else {
				out.WriteByte(' ')
			}
			cur.spaces++
			*prevSpace = false
			tr.Prev = ' '
		default:
			switch {
			case out.Len() == 0 && len(segs) == 0:
				if before.mode != mode {
					b := *lb
					breaks = b.Next(r, src[i+n:], before.mode)
					lb.Next(r, src[i+n:], mode)
				} else {
					breaks = lb.Next(r, src[i+n:], mode)
				}
			case inSpaces:
				closeSeg(i, wrap, false)
				lb.Next(r, src[i+n:], mode)
			case lb.Next(r, src[i+n:], mode) && hasWord && wrap && !shy:
				closeSeg(i, true, false)
			}
			shy = r == '\u00ad' && st.NoHyphens
			if tr.Case == uni.NoCase {
				out.WriteRune(r)
			} else {
				var buf [8]rune
				shown, _ := tr.Next(src, i, buf[:0])
				for _, r := range shown {
					out.WriteRune(r)
				}
			}
			hasWord = true
			*prevSpace = false
		}
		i += n
	}
	if mark <= len(src) {
		before.marked = out.Len()
	}
	if s := out.String(); s != "" {
		var n int
		before.prev, n = utf8.DecodeLastRuneInString(s)
		before.prev2, _ = utf8.DecodeLastRuneInString(s[:len(s)-n])
	}
	if out.Len() > cur.start || len(segs) == 0 && out.Len() > 0 {
		closeSeg(len(src), wrap && inSpaces, false)
	} else if len(segs) > 0 && inSpaces {
		segs[len(segs)-1].brk = wrap
	}
	before.mode = mode
	return out.String(), segs, breaks
}

// MaskText returns s with every character (grapheme cluster) shown as mask.
func MaskText(s string, mask rune) string {
	n := 0
	for i := 0; i < len(s); i += grapheme.Next(s[i:]) {
		n++
	}
	return strings.Repeat(string(mask), n)
}

// IconLigatures reports whether text s of style st is set as an icon
// font's ligatures, which scout cannot form: each word 1em wide, painted
// blank. The text of an icon font whose loaded faces have all its
// characters, none an ASCII letter or digit (private-use code points, as
// Font Awesome's), is set as ordinary text.
func IconLigatures(st *Style, s string) bool {
	if !st.IconFont {
		return false
	}
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == 0xa0 || font.IsZeroWidth(r):
			// Icon elements often have a zero-width placeholder beside
			// the actual icon in ::before. It never names a ligature.
		case st.Face == nil:
			return true
		case r < 0x80 && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-'):
			return true
		case !st.Face.Covers(r):
			return true
		}
	}
	return false
}

// IconWidth returns the width of a word of icon font text set as a
// ligature: its glyph's advance, or 1em when the font forms none.
func IconWidth(f *font.Font, word string, size float64) float64 {
	if _, adv, ok := f.Ligature(word, size); ok {
		return adv
	}
	return size
}

// measureSegs sets the widths of the segments of text, which is in context
// ctx. It returns the end
// of the last before it is rounded, less the rounded one.
func (d *ifcData) measureSegs(text string, segs []seg, m *fmetrics, st *Style, ctx font.Context) (end float64) {
	if IconLigatures(st, text) {
		// an icon font's ligature: a glyph per word (1em while the font
		// is not loaded)
		for i := range segs {
			s := &segs[i]
			s.w, s.sw = 0, 0
			if s.wordEnd > s.start {
				s.w = snap(IconWidth(m.f, text[s.start:s.wordEnd], m.size))
			}
			for _, r := range text[s.wordEnd:s.end] {
				if r == '\t' {
					s.sw += st.TabWidth(m.f, 0, 1)
				} else {
					s.sw += m.space
				}
			}
			s.sw = snap(s.sw)
		}
		return 0
	}
	if combined(st) {
		// text-combine-upright: all: the text is set horizontally in
		// one 1em of its vertical line (css-writing-modes-4 §9.1)
		for i := range segs {
			segs[i].w, segs[i].sw = 0, 0
			segs[i].brk = segs[i].brk && i == len(segs)-1
		}
		segs[0].w = m.size
		return 0
	}
	// a ligature joins characters only within a segment's word: never
	// across a soft wrap opportunity (Style.ShapeEnd)
	d.run = st.NewRun(m.f, m.size)
	run := &d.run
	run.SetContext(ctx, text)
	vert := uprightText(st)
	// with line-height normal, the fallback fonts text uses extend the
	// line box by their ascent and descent
	track := st.LineHeight <= 0 && st.LineHeightNum <= 0 && !st.LineHeightZero
	if track {
		run.TrackFaces()
	}
	x := 0.0
	pos := 0
	advance := func(end int) float64 {
		run.SetRest(text[end:])
		for pos < end {
			var n int
			var w float64
			if vert {
				n, w = verticalCluster(run, st, text[pos:end])
			} else {
				n, w = run.Cluster(text[pos:end])
			}
			x += w
			pos += n
		}
		return x
	}
	for i := range segs {
		s := &segs[i]
		if i > 0 && segs[i-1].forced {
			run.Break()
		}
		if s.tabs {
			// (the line it is on places it: this is its widest)
			s.w, s.kern, s.tail, s.fa, s.fd = 0, 0, 0, 0, 0
			s.sw = snapWidth(st.TabWidth(m.f, 0, s.spaces))
			run.Break()
			pos, x, end = s.end, 0, 0
			continue
		}
		x0 := snapWidth(advance(s.start))
		s.kern = 0
		if s.start > 0 && s.wordEnd > s.start && !vert {
			c, _ := utf8.DecodeRuneInString(text[s.start:])
			s.kern = float32(run.KernOf(c))
		}
		x1 := advance(s.wordEnd)
		s.tail = 0
		if s.end > s.wordEnd && !vert {
			// the space's kerning is the word's: of two glyphs that kern,
			// the first one's advance changes
			c, _ := utf8.DecodeRuneInString(text[s.wordEnd:])
			k := run.KernOf(c)
			s.tail = float32(k)
			x1 += k
		}
		x1 = snapWidth(x1)
		x2 := snapWidth(advance(s.end))
		end = x - x2
		s.w = x1 - x0
		s.sw = x2 - x1
		s.fa, s.fd = 0, 0
		if track {
			for _, f := range run.UsedFaces() {
				a, d := usedFontHeight(f, m.size, st.CentralBaseline())
				s.fa, s.fd = math.Max(s.fa, a), math.Max(s.fd, d)
			}
		}
	}
	return end
}

// kernAcross returns by how much the text of item a ends earlier (< 0) or
// later because its last glyph kerns with the first of the text of item b
// right after it. As in Chrome, texts of different elements are set as one
// when their fonts and spacing are the same.
func (d *ifcData) kernAcross(a, b *item) float64 {
	st, bs := a.box.Style, b.box.Style
	if st != bs && !st.sameFont(bs) || uprightText(st) || combined(st) || st.IconFont {
		return 0
	}
	text := a.text
	c, n := utf8.DecodeLastRuneInString(text)
	for font.IsZeroWidth(c) && n < len(text) {
		text = text[:len(text)-n]
		c, n = utf8.DecodeLastRuneInString(text)
	}
	next, _ := utf8.DecodeRuneInString(b.text)
	if c == '\t' || c == '\n' || strongRTL(c) || strongRTL(next) {
		return 0
	}
	d.run = st.NewRun(a.m.f, a.m.size)
	if !d.run.Kerns() {
		return 0
	}
	d.run.Cluster(a.text[len(text)-n:])
	return d.run.KernOf(next)
}

// sameFont reports whether text of the two styles is set the same.
func (s *Style) sameFont(o *Style) bool {
	return s.FontSize == o.FontSize && s.Face == o.Face && s.FontWeight == o.FontWeight && s.Italic == o.Italic &&
		s.LetterSpacing == o.LetterSpacing && s.WordSpacing == o.WordSpacing && s.Lang == o.Lang && s.RTL == o.RTL &&
		s.LigaturesOff == o.LigaturesOff && s.LigaturesOn == o.LigaturesOn && s.EmojiVariant == o.EmojiVariant &&
		slices.Equal(s.FontFamily, o.FontFamily)
}

// usedFontHeight returns the ascent and descent a fallback font text uses
// gives a line box of line-height normal: its rounded ascent and descent
// with its line gap as leading, the half above floored (Chrome's
// InlineBoxState::AccumulateUsedFonts); on the central baseline of
// vertical text, its height split there (metrics).
func usedFontHeight(f *font.Font, size float64, central bool) (a, d float64) {
	m := f.Metrics(size)
	asc, desc := m.Ascent, m.Descent
	if central {
		desc = math.Floor((asc + desc) / 2)
		asc = m.Ascent + m.Descent - desc
	}
	half := math.Floor(m.LineGap / 2)
	return asc + half, desc + m.LineGap - half
}

// snap rounds to Chrome's layout unit, 1/64 px.
func snap(x float64) float64 { return math.Round(x*64) / 64 }

// snapWidth rounds a text advance up to the layout unit, as Chrome takes
// a shaped text's width (ShapeResult::SnappedWidth, LayoutUnit's
// FromFloatCeil); a hair under a unit is that unit (the sums of float
// advances).
func snapWidth(x float64) float64 { return math.Ceil(x*64-1e-4) / 64 }

// measureText returns the width of s in style st.
func (lc *lctx) measureText(s string, st *Style) float64 {
	return lc.measureTo(s, st, len(s), 0)
}

// measureTo returns the x of byte offset at in s, set in style st: a
// ligature's advance is split evenly over its characters, as Chrome
// places carets in it. Ligatures join characters between soft wrap
// opportunities, as layout measures segments.
func (lc *lctx) measureTo(s string, st *Style, at int, ctx font.Context) float64 {
	w, inside := lc.offsetIn(s, st, at, ctx)
	if inside {
		return snap(w)
	}
	return snapWidth(w)
}

// offsetIn is measureTo before it is rounded; inside reports whether the
// offset is in a ligature.
func (lc *lctx) offsetIn(s string, st *Style, at int, ctx font.Context) (w float64, inside bool) {
	m := lc.metrics(st)
	if IconLigatures(st, s) {
		for _, word := range strings.Fields(s[:at]) {
			w += IconWidth(m.f, word, m.size)
		}
		return w + float64(strings.Count(s[:at], " "))*m.space, false
	}
	if combined(st) {
		if at > 0 {
			return m.size, false // (one unit)
		}
		return 0, false
	}
	run := st.NewRun(m.f, m.size)
	run.SetContext(ctx, s)
	vert := uprightText(st)
	lim := len(s) // where the piece ligatures may join in ends
	if run.Ligating() {
		lim = 0
	}
	for pos := 0; pos < at; {
		if s[pos] == '\t' {
			w += st.TabWidth(m.f, w, 1)
			run.Break()
			pos++
			continue
		}
		if pos >= lim {
			lim = st.ShapeEnd(s, pos)
			run.SetRest(s[lim:])
		}
		var n int
		var cw float64
		if vert {
			n, cw = verticalCluster(&run, st, s[pos:lim])
		} else {
			n, cw = run.Cluster(s[pos:lim])
		}
		if pos+n > at { // inside a ligature
			inside = true
			cw *= float64(graphemes(s[pos:at])) / float64(graphemes(s[pos:pos+n]))
		}
		w += cw
		pos += n
		if pos == at && at < len(s) && !vert {
			c, _ := utf8.DecodeRuneInString(s[at:])
			w += run.KernOf(c)
		}
	}
	return w, inside
}

// graphemes returns the number of characters of s, marks counted with
// their base.
func graphemes(s string) int {
	n := 0
	for i := 0; i < len(s); i += grapheme.Next(s[i:]) {
		n++
	}
	return n
}

// breakMode returns how the style has text broken into lines.
func (s *Style) breakMode() linebreak.Mode {
	var m linebreak.Mode
	switch s.WordBreak {
	case WordBreakBreakAll:
		m |= linebreak.BreakAll
	case WordBreakKeepAll:
		m |= linebreak.KeepAll
	}
	lang, _, _ := strings.Cut(s.Lang, "-")
	zh := strings.EqualFold(lang, "zh")
	switch s.LineBreak {
	case LineBreakLoose:
		m |= linebreak.Loose
	case LineBreakStrict:
		m |= linebreak.Strict
	case LineBreakAnywhere:
		m |= linebreak.Anywhere
	}
	if zh || strings.EqualFold(lang, "ja") && (s.LineBreak == LineBreakNormal || s.LineBreak == LineBreakLoose) {
		m |= linebreak.Chinese
	}
	return m
}

// ShapeEnd returns where the text from byte i of s, set in the style,
// stops being measured as one piece: at its next soft wrap opportunity
// inside a word, where text wraps. Ligatures don't cross it (spaces end
// them anyway), so painting joins the characters layout measured joined.
func (s *Style) ShapeEnd(text string, i int) int {
	if !s.WhiteSpace.wraps() {
		return len(text)
	}
	var lb linebreak.Breaker
	mode := s.breakMode()
	for j := strings.LastIndexByte(text[:i], ' ') + 1; j < len(text); {
		r, n := utf8.DecodeRuneInString(text[j:])
		if lb.Next(r, text[j+n:], mode) && j > i {
			return j
		}
		j += n
	}
	return len(text)
}

// MeasureText returns the width of s in a style's font (for canvas
// measureText and the like).
func MeasureText(s string, st *Style) float64 {
	lc := &lctx{}
	return lc.measureText(s, st)
}

func utf8DecodeRune(s string) (rune, int) { return utf8.DecodeRuneInString(s) }
