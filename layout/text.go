package layout

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/layout/font"
)

// Text processing for inline layout (css-text-3): white space collapsing
// and transformation, text-transform, segmentation at soft wrap
// opportunities, and measurement.

type textData struct {
	generated string // the text of generated content

	// the text processed and measured (prepared), for the layouts of its
	// container after the first in a pass (intrinsic sizes, then the
	// final layout); it depends on the source text, the style and whether
	// white space precedes it
	src             string
	st              *Style
	prevIn, prevOut bool
	out             string
	segs            []seg
	m               *fmetrics
}

// prepared returns the processed and measured text of a text box, the one
// of its last layout while its source, style and the white space before
// it hold; prevSpace is whether white space precedes it and becomes
// whether white space ends it.
func (lc *lctx) prepared(b *Box, prevSpace *bool) *textData {
	src := b.textString()
	td := b.text
	if td == nil {
		td = &textData{}
		b.text = td
	}
	if td.m != nil && td.st == b.Style && td.prevIn == *prevSpace && td.src == src {
		*prevSpace = td.prevOut
		return td
	}
	td.src, td.st, td.prevIn = src, b.Style, *prevSpace
	td.out, td.segs = processText(src, b.Style, prevSpace)
	td.prevOut = *prevSpace
	td.m = lc.metrics(b.Style)
	if len(td.segs) > 0 {
		measureSegs(td.out, td.segs, td.m, b.Style)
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
		m.lh = st.LineHeight
	case st.LineHeightNum > 0:
		m.lh = st.LineHeightNum * size
	case st.LineHeightZero:
		m.lh = 0
	default:
		m.lh = fm.LineHeight
	}
	m.lh = math.Floor(float64(float32(m.lh))*64) / 64 // (a float, then a LayoutUnit)
	if st.LineHeightMin {
		m.lh = math.Max(m.lh, fm.LineHeight)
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
}

// processText collapses and transforms the white space of src for style st
// and splits it into segments. prevSpace carries whether the text before
// ended with a collapsible space (or a line start).
func processText(src string, st *Style, prevSpace *bool) (string, []seg) {
	ws := st.WhiteSpace
	collapse := ws.collapsesSpaces()
	keepNL := ws.preservesNewlines()
	wrap := ws.wraps()
	var out strings.Builder
	out.Grow(len(src))
	var segs []seg
	cur := seg{start: 0, src: 0}
	inSpaces := false // the current segment has trailing spaces
	hasWord := false
	var prev rune = -1
	var prev2 rune = -1
	capNext := true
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
			prev, prev2 = -1, -1
			capNext = true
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
			cur.spaces++
			*prevSpace = true
			prev2, prev = prev, ' '
			capNext = true
		case isSpace: // preserved
			if inSpaces && ws == WhiteSpaceBreakSpaces {
				closeSeg(i, true, false) // (a line may end after each space)
			}
			if !inSpaces {
				cur.wordEnd = out.Len()
				cur.srcWordEnd = i
				inSpaces = true
			}
			if r == '\t' {
				out.WriteByte('\t')
			} else {
				out.WriteByte(' ')
			}
			cur.spaces++
			*prevSpace = false
			prev2, prev = prev, ' '
			capNext = true
		default:
			if inSpaces {
				closeSeg(i, wrap, false)
			} else if hasWord && wrap && breakBetween(prev2, prev, r, st.WordBreak) {
				closeSeg(i, true, false)
			}
			switch st.TextTransform {
			case TextTransformUppercase:
				r = unicode.ToUpper(r)
			case TextTransformLowercase:
				r = unicode.ToLower(r)
			case TextTransformCapitalize:
				if capNext && unicode.IsLetter(r) {
					r = unicode.ToTitle(r)
				}
			}
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				capNext = false
			}
			out.WriteRune(r)
			hasWord = true
			*prevSpace = false
			prev2, prev = prev, r
			if r == 0x200b && wrap { // zero width space
				closeSeg(i+n, true, false)
			}
		}
		i += n
	}
	if out.Len() > cur.start || len(segs) == 0 && out.Len() > 0 {
		closeSeg(len(src), wrap && inSpaces, false)
	} else if len(segs) > 0 && inSpaces {
		segs[len(segs)-1].brk = wrap
	}
	return out.String(), segs
}

// breakBetween reports a soft wrap opportunity between two characters of a
// word (UAX #14, roughly): around ideographs and emoji, after hyphens and
// slashes before letters, anywhere with word-break: break-all; never
// inside an emoji sequence.
func breakBetween(p2, p, c rune, wb WordBreak) bool {
	if p < 0 {
		return false
	}
	// an emoji sequence holds together (LB8a, LB9, LB30a, LB30b): no break
	// after a joiner, before what joins the emoji before, between
	// regional indicators
	if p == 0x200d || font.JoinsPrevious(c) || isRegional(p) && isRegional(c) {
		return false
	}
	if wb == WordBreakBreakAll && (unicode.IsLetter(p) || unicode.IsDigit(p)) && (unicode.IsLetter(c) || unicode.IsDigit(c)) {
		return true
	}
	if (font.IsCJK(p) || font.IsCJK(c)) && wb != WordBreakKeepAll {
		return !noBreakBefore(c) && !noBreakAfter(p)
	}
	// emoji break as ideographs (class ID, EB, EM); a variation selector or
	// modifier ends the emoji before it
	if font.JoinsPrevious(p) && p2 >= 0 && p != 0x20e3 {
		p = p2
	}
	if (font.IsPictograph(p) || isModifier(p) || isRegional(p) || font.IsPictograph(c) || isRegional(c)) && wb != WordBreakKeepAll {
		return !noBreakBefore(c) && !noBreakAfter(p)
	}
	switch p {
	case '-', 0x2010, 0x2013:
		return unicode.IsLetter(c) && p2 >= 0 && (unicode.IsLetter(p2) || unicode.IsDigit(p2))
	case '/':
		return unicode.IsLetter(c) && p2 >= 0 && p2 != '/' && p2 != ':'
	case 0x2014: // em dash
		return true
	case '?', '!':
		return unicode.IsLetter(c)
	}
	return false
}

func isRegional(c rune) bool { return c >= 0x1f1e6 && c <= 0x1f1ff }
func isModifier(c rune) bool { return c >= 0x1f3fb && c <= 0x1f3ff }

func noBreakBefore(c rune) bool {
	return strings.ContainsRune("、。，．：；？！）」』】〉》〕｝〗〙〛ー・ぁぃぅぇぉっゃゅょゎァィゥェォッャュョヮヵヶ)]}.,;:!?%’”", c)
}

func noBreakAfter(c rune) bool {
	return strings.ContainsRune("「『（【〈《〔｛〖〘〚([{‘“$", c)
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
	if st.Face == nil {
		return true
	}
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == 0xa0:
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

// measureSegs sets the widths of the segments of text.
func measureSegs(text string, segs []seg, m *fmetrics, st *Style) {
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
					s.sw += m.space * st.TabSize
				} else {
					s.sw += m.space
				}
			}
			s.sw = snap(s.sw)
		}
		return
	}
	if combined(st) {
		// text-combine-upright: all: the text is set horizontally in
		// one 1em of its vertical line (css-writing-modes-4 §9.1)
		for i := range segs {
			segs[i].w, segs[i].sw = 0, 0
			segs[i].brk = segs[i].brk && i == len(segs)-1
		}
		segs[0].w = m.size
		return
	}
	// a ligature joins characters only within a segment's word: never
	// across a soft wrap opportunity (Style.ShapeEnd)
	run := st.NewRun(m.f, m.size)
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
		for pos < end {
			if text[pos] == '\t' {
				x += m.space * st.TabSize
				run.Break()
				pos++
				continue
			}
			var n int
			var w float64
			if vert {
				n, w = verticalCluster(&run, st, text[pos:end])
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
		x0 := snapWidth(advance(s.start))
		x1 := snapWidth(advance(s.wordEnd))
		x2 := snapWidth(advance(s.end))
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
	return lc.measureTo(s, st, len(s))
}

// measureTo returns the x of byte offset at in s, set in style st: a
// ligature's advance is split evenly over its characters, as Chrome
// places carets in it. Ligatures join characters between soft wrap
// opportunities, as layout measures segments.
func (lc *lctx) measureTo(s string, st *Style, at int) float64 {
	m := lc.metrics(st)
	if IconLigatures(st, s) {
		w := 0.0
		for _, word := range strings.Fields(s[:at]) {
			w += IconWidth(m.f, word, m.size)
		}
		return snapWidth(w + float64(strings.Count(s[:at], " "))*m.space)
	}
	if combined(st) {
		if at > 0 {
			return m.size // (one unit)
		}
		return 0
	}
	run := st.NewRun(m.f, m.size)
	vert := uprightText(st)
	lim := len(s) // where the piece ligatures may join in ends
	if run.Ligating() {
		lim = 0
	}
	w := 0.0
	for pos := 0; pos < at; {
		if s[pos] == '\t' {
			w += m.space * st.TabSize
			pos++
			continue
		}
		if pos >= lim {
			lim = st.ShapeEnd(s, pos)
		}
		var n int
		var cw float64
		if vert {
			n, cw = verticalCluster(&run, st, s[pos:lim])
		} else {
			n, cw = run.Cluster(s[pos:lim])
		}
		if pos+n > at { // inside a ligature
			cw *= float64(utf8.RuneCountInString(s[pos:at])) / float64(utf8.RuneCountInString(s[pos:pos+n]))
		}
		w += cw
		pos += n
	}
	if at == len(s) {
		return snapWidth(w)
	}
	return snap(w)
}

// ligating reports whether text in style st may have ligatures.
func (lc *lctx) ligating(st *Style) bool {
	if st.IconFont {
		return false
	}
	m := lc.metrics(st)
	run := st.NewRun(m.f, m.size)
	return run.Ligating()
}

// ShapeEnd returns where the text from byte i of s, set in the style,
// stops being measured as one piece: at its next soft wrap opportunity
// inside a word, where text wraps. Ligatures don't cross it (spaces end
// them anyway), so painting joins the characters layout measured joined.
func (s *Style) ShapeEnd(text string, i int) int {
	if !s.WhiteSpace.wraps() {
		return len(text)
	}
	prev2, prev := rune(-1), rune(-1)
	if i > 0 {
		prev, _ = utf8.DecodeLastRuneInString(text[:i])
		if i > 1 {
			prev2, _ = utf8.DecodeLastRuneInString(text[:i-utf8.RuneLen(prev)])
		}
	}
	for j := i; j < len(text); {
		r, n := utf8.DecodeRuneInString(text[j:])
		if j > i && (prev == 0x200b || breakBetween(prev2, prev, r, s.WordBreak)) {
			return j
		}
		prev2, prev = prev, r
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
