package layout

import (
	"math"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/internal/linebreak"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout/font"
)

// TextField lays out a control's value or placeholder. Painting, hit
// testing and editing use the same visual lines and insertion points.
type TextField struct {
	Lines             []FieldLine
	LineHeight, Width float64
}

// FieldLine is a visual line without its terminating newline. Offsets
// count UTF-16 units in the original value, as selectionStart does.
type FieldLine struct {
	Text       string
	Start, End int
	stops      []fieldStop
	// a line with bidirectional text (a right-to-left field's, or one
	// with right-to-left characters): its clusters, one per insertion
	// point but the last, and their order from the line-left end
	cl  []fieldCluster
	vis []int
	rtl bool // the paragraph is right to left
}

type fieldStop struct {
	offset int
	x      float64 // CSS px from the content box's left edge: the caret's
}

// fieldCluster is a grapheme cluster of a bidirectional line.
type fieldCluster struct {
	x, w   float64 // its line-left edge and advance
	level  uint8   // its embedding level: odd when right to left
	bs, be int     // its bytes in the line's Text
}

// LineAt puts the caret after a soft wrap at the start of the next line.
func (f *TextField) LineAt(offset int) int {
	return max(0, sort.Search(len(f.Lines), func(i int) bool { return f.Lines[i].Start > offset })-1)
}

func (l FieldLine) stopAt(offset int) int {
	return sort.Search(len(l.stops), func(i int) bool { return l.stops[i].offset >= offset })
}

// XAt returns the position of offset relative to the content box: on a
// bidirectional line, the leading edge of the cluster after it (the
// right one of a right-to-left cluster), or at the line's end the
// trailing edge of the one before, as Chrome places the caret.
func (l FieldLine) XAt(offset int) float64 {
	return l.stops[min(l.stopAt(offset), len(l.stops)-1)].x
}

// OffsetAt returns the nearest insertion point to x in content coordinates.
func (l FieldLine) OffsetAt(x float64) int {
	if l.cl != nil {
		return l.bidiOffsetAt(x)
	}
	i := sort.Search(len(l.stops)-1, func(i int) bool {
		return x < (l.stops[i].x+l.stops[i+1].x)/2
	})
	return l.stops[i].offset
}

// OffsetNear returns the insertion point whose caret is nearest to x,
// where the caret goes to another line (ArrowUp, ArrowDown): on a
// bidirectional line not the one OffsetAt hits at a boundary of runs.
func (l FieldLine) OffsetNear(x float64) int {
	if l.cl == nil {
		return l.OffsetAt(x)
	}
	best, d := l.Start, math.Inf(1)
	for _, s := range l.stops {
		if dd := math.Abs(s.x - x); dd < d-0.001 {
			best, d = s.offset, dd
		}
	}
	return best
}

// bidiOffsetAt returns the insertion point at the boundary between
// clusters (or the line's edge) nearest to x. A boundary between runs of
// two directions is two insertion points, one at each cluster's edge:
// Chrome takes the one of the lower embedding level, where a line's
// edges count as the paragraph's level (the line-left one is the line's
// end in a right-to-left paragraph).
func (l FieldLine) bidiOffsetAt(x float64) int {
	n := len(l.vis)
	if n == 0 {
		return l.Start
	}
	// the boundary: i clusters to its left
	i := sort.Search(n, func(i int) bool {
		c := l.cl[l.vis[i]]
		return x < c.x+c.w/2
	})
	base := uint8(0)
	if l.rtl {
		base = 1
	}
	left, ll := l.End, base // a line's left edge
	if !l.rtl {
		left = l.Start
	}
	if i > 0 {
		k := l.vis[i-1]
		c := l.cl[k]
		left, ll = l.stops[k+1].offset, c.level
		if c.level&1 == 1 {
			left = l.stops[k].offset
		}
	}
	right, rl := l.Start, base // its right edge
	if !l.rtl {
		right = l.End
	}
	if i < n {
		k := l.vis[i]
		c := l.cl[k]
		right, rl = l.stops[k].offset, c.level
		if c.level&1 == 1 {
			right = l.stops[k+1].offset
		}
	}
	if rl < ll {
		return right
	}
	return left
}

// Spans returns the stretches of the line, from its line-left end, that
// show the text from offset start to end: one, unless the line is
// bidirectional.
func (l FieldLine) Spans(start, end int) [][2]float64 {
	if l.cl == nil {
		return [][2]float64{{l.XAt(start), l.XAt(end)}}
	}
	var out [][2]float64
	for _, k := range l.vis {
		if l.stops[k].offset < start || l.stops[k].offset >= end {
			continue
		}
		c := l.cl[k]
		if j := len(out) - 1; j >= 0 && math.Abs(out[j][1]-c.x) < 0.01 {
			out[j][1] = c.x + c.w
		} else {
			out = append(out, [2]float64{c.x, c.x + c.w})
		}
	}
	return out
}

// RTLText reports whether the character after offset (before it, when
// before is set) runs right to left.
func (f *TextField) RTLText(offset int, before bool) bool {
	i := f.LineAt(offset)
	if before && offset > 0 && offset == f.Lines[i].Start && i > 0 {
		i--
	}
	l := f.Lines[i]
	if l.cl == nil {
		return false
	}
	k := l.stopAt(offset)
	if before {
		k--
	}
	k = max(0, min(k, len(l.cl)-1))
	return len(l.cl) > 0 && l.cl[k].level&1 == 1
}

// FieldRun is a run of a line's text in one direction.
type FieldRun struct {
	Text string  // in logical order
	X, W float64 // its line-left edge and length
	RTL  bool
}

// Runs returns the runs of a bidirectional line from its line-left end;
// nil for a line set left to right from XAt(Start).
func (l FieldLine) Runs() []FieldRun {
	if l.cl == nil {
		return nil
	}
	var out []FieldRun
	for i := 0; i < len(l.vis); {
		c := l.cl[l.vis[i]]
		bs, be, w := c.bs, c.be, c.w
		j := i + 1
		for ; j < len(l.vis) && l.cl[l.vis[j]].level == c.level; j++ {
			d := l.cl[l.vis[j]]
			bs, be, w = min(bs, d.bs), max(be, d.be), w+d.w
		}
		out = append(out, FieldRun{Text: l.Text[bs:be], X: c.x, W: w, RTL: c.level&1 == 1})
		i = j
	}
	return out
}

// reorder lays out a line of a bidirectional paragraph whose characters
// have the levels lv (from the line's first one), base its level: its
// clusters in visual order, and the caret positions of its insertion
// points. The stops' x are their logical advances from the line's start.
func (l *FieldLine) reorder(lv []uint8, base uint8, masked bool) {
	n := len(l.stops) - 1
	cl := make([]fieldCluster, n)
	levels := make([]uint8, n)
	bs, ri := 0, 0
	for k := range n {
		be := bs + grapheme.Next(l.Text[bs:])
		c := fieldCluster{w: l.stops[k+1].x - l.stops[k].x, level: base, bs: bs, be: be}
		if !masked && ri < len(lv) {
			c.level = lv[ri]
		}
		ri += utf8.RuneCountInString(l.Text[bs:be])
		cl[k], bs = c, be
	}
	// L1: the line's trailing white space is at the paragraph's level
	for k := n - 1; k >= 0; k-- {
		if t := l.Text[cl[k].bs:cl[k].be]; t != " " && t != "\t" {
			break
		}
		cl[k].level = base
	}
	for k := range cl {
		levels[k] = cl[k].level
	}
	vis := visualOrder(levels)
	x := 0.0
	for _, k := range vis {
		cl[k].x = x
		x += cl[k].w
	}
	for k := range l.stops {
		switch {
		case k < n && cl[k].level&1 == 0:
			l.stops[k].x = cl[k].x
		case k < n:
			l.stops[k].x = cl[k].x + cl[k].w
		case n == 0:
			l.stops[k].x = 0
		case cl[n-1].level&1 == 0:
			l.stops[k].x = cl[n-1].x + cl[n-1].w
		default:
			l.stops[k].x = cl[n-1].x
		}
	}
	l.cl, l.vis, l.rtl = cl, vis, base == 1
}

// Step moves one grapheme or newline in either direction.
func (f *TextField) Step(offset int, forward bool) int {
	i := f.LineAt(offset)
	line := f.Lines[i]
	if !forward {
		if offset == line.Start && i > 0 {
			line = f.Lines[i-1]
		}
		return line.stops[max(0, line.stopAt(offset)-1)].offset
	}
	if offset < line.End {
		return line.stops[line.stopAt(offset+1)].offset
	}
	if i+1 < len(f.Lines) {
		return f.Lines[i+1].Start
	}
	return line.End
}

// charRun hands out the advances of a text's characters one at a time,
// shaping a cluster (a ligature's characters together) as it reaches it
// and splitting a ligature's advance evenly over its characters, as
// carets divide it.
type charRun struct {
	run font.Run
	// upright: the style of vertical text, whose characters set upright
	// advance by their vertical advances, as painting sets them
	upright *Style
	end     int     // where the current cluster ends
	share   float64 // the advance of each of its characters
	st      *Style  // where the tabs of the line go to, which is x wide so far
	x       float64
}

func (c *charRun) reset() {
	c.run.Break()
	c.end, c.x = 0, 0
}

// next returns the character at byte pos of text, its length and its
// advance. Characters are taken in order from the start of text (reset).
func (c *charRun) next(text string, pos int) (rune, int, float64) {
	r, n := utf8.DecodeRuneInString(text[pos:])
	if pos >= c.end {
		var cn int
		var w float64
		if r == '\t' {
			f, _ := c.st.Font()
			cn, w = n, c.st.TabWidth(f, c.x, 1)
			c.run.Break()
		} else if c.upright != nil {
			cn, w = verticalCluster(&c.run, c.upright, text[pos:])
		} else {
			cn, w = c.run.Cluster(text[pos:])
		}
		c.end = pos + cn
		c.share = w
		c.x += w
		if cn > n {
			c.share = w / float64(utf8.RuneCountInString(text[pos:c.end]))
		}
	}
	return r, n, c.share
}

func (lc *lctx) textField(b *Box, width float64) *TextField {
	st, n := b.Style, b.Node
	multi := isTag(n, "textarea")
	mask := st.TextSecurity
	if st.ControlPlaceholder {
		mask = 0
	}
	if !multi {
		if !isTag(n, "input") {
			return nil
		}
		switch InputType(n) {
		case "text", "search", "email", "tel", "url", "number", "password":
		default:
			return nil
		}
	}
	m := lc.metrics(st)
	field := &TextField{LineHeight: m.lh}
	wrap := multi && st.WhiteSpace.wraps() && !strings.EqualFold(attr(n, "wrap"), "off")
	cr := charRun{run: st.NewRun(m.f, m.size), st: st}
	if uprightText(st) {
		cr.upright = st
	}
	text := st.ControlText
	if st.TextTransform != uni.NoCase && mask == 0 {
		text = fieldCase(text, st)
	}
	start := 0
	// a right-to-left field, or one with right-to-left text, lays its
	// lines out by the bidi algorithm
	bidiText, base := st.RTL, uint8(0)
	if st.RTL {
		base = 1
	}
	for _, r := range text {
		if bidiText {
			break
		}
		bidiText = strongRTL(r)
	}
	var paraLv []uint8 // the levels of the paragraph's characters
	paraAt := -1       // the character of the paragraph the line starts at
	// Share backing storage across lines, keeping the initial allocation
	// small for long values with many multi-byte characters.
	stops := make([]fieldStop, 0, min(len(text), 1024)+1)
	mode := st.breakMode()
	for {
		cr.reset()
		stops = append(stops, fieldStop{offset: start})
		if bidiText && paraAt < 0 {
			para := text
			if i := strings.IndexByte(para, '\n'); i >= 0 {
				para = para[:i]
			}
			paraLv, paraAt = bidiLevels([]rune(para), base), 0
		}
		end, split, splitAt := 0, 0, 0
		prev := rune(-1)
		var lb linebreak.Breaker
		for end < len(text) && text[end] != '\n' {
			cluster := text[end : end+grapheme.Next(text[end:])]
			first, _ := utf8.DecodeRuneInString(cluster)
			inLigature := end < cr.end // (no wrap inside one)
			if wrap {
				for p := 0; p < len(cluster); {
					r, n := utf8.DecodeRuneInString(cluster[p:])
					brk := lb.Next(r, text[end+p+n:], mode)
					if p == 0 && !inLigature && end > 0 && (brk || prev == ' ' || prev == '\t') {
						split, splitAt = end, len(stops)
					}
					p += n
				}
			}
			prev = first
			last := stops[len(stops)-1]
			x, offset := last.x, last.offset
			if mask != 0 {
				for _, r := range cluster {
					offset += utf16.RuneLen(r)
				}
				x += cr.run.Next(mask)
			} else {
				for p := end; p < end+len(cluster); {
					r, n, w := cr.next(text, p)
					offset += utf16.RuneLen(r)
					x += w
					p += n
				}
			}
			if wrap && end > 0 && !inLigature && x > width+0.001 && first != ' ' && first != '\t' {
				// Prefer a word boundary. Even an overlong word
				// wraps only between complete grapheme clusters.
				if split > 0 {
					end, stops = split, stops[:splitAt]
				}
				break
			}
			stops = append(stops, fieldStop{offset, x})
			end += len(cluster)
		}
		last := stops[len(stops)-1]
		line := FieldLine{Text: text[:end], Start: start, End: last.offset, stops: stops}
		if mask != 0 {
			line.Text = strings.Repeat(string(mask), len(stops)-1)
		}
		lw := last.x
		if bidiText {
			line.reorder(paraLv[min(paraAt, len(paraLv)):], base, mask != 0)
			paraAt += utf8.RuneCountInString(text[:end])
		}
		field.Width = math.Max(field.Width, lw)
		align := st.align(end == len(text) || text[end] == '\n')
		if st.RTL {
			// a right-to-left field starts at its line-right end
			switch align {
			case TextAlignStart, TextAlignJustify:
				align = TextAlignEnd
			case TextAlignEnd:
				align = TextAlignStart
			}
		}
		if dx := width - lw; dx < 0 && st.RTL || dx > 0 && (align == TextAlignCenter || align == TextAlignRight || align == TextAlignEnd) {
			// (a line too long for the field is aligned at its start,
			// overflowing at its end: the line-left one when right to
			// left, where the field's scroll origin is at line-right)
			if align == TextAlignCenter && dx > 0 {
				dx /= 2
			}
			for i := range stops {
				stops[i].x += dx
			}
			for i := range line.cl {
				line.cl[i].x += dx
			}
		}
		field.Lines = append(field.Lines, line)
		if end == len(text) {
			break
		}
		stops = stops[len(stops):]
		start = line.End
		if text[end] == '\n' {
			end++
			start++
			paraAt = -1
		}
		text = text[end:]
	}
	return field
}

// ShownText returns the text of a form control that isn't edited as it
// shows, with its text-transform.
func (s *Style) ShownText() string { return s.inCase(s.ControlText) }

// inCase returns text with the text-transform of s.
func (s *Style) inCase(text string) string {
	if s.TextTransform == uni.NoCase {
		return text
	}
	tr := uni.Transform{Case: s.TextTransform, Lang: s.Lang}
	out := make([]rune, 0, len(text))
	for i := 0; i < len(text); {
		var n int
		out, n = tr.Next(text, i, out)
		i += n
	}
	return string(out)
}

// fieldCase returns the text of a text field with its text-transform. The
// offsets in it stay those of its value: a character that shows as several
// is left as it is.
func fieldCase(s string, st *Style) string {
	var out strings.Builder
	out.Grow(len(s))
	tr := uni.Transform{Case: st.TextTransform, Lang: st.Lang}
	var buf [8]rune
	for i := 0; i < len(s); {
		shown, n := tr.Next(s, i, buf[:0])
		if r, _ := utf8.DecodeRuneInString(s[i:]); len(shown) == 1 && utf16.RuneLen(shown[0]) == utf16.RuneLen(r) {
			out.WriteRune(shown[0])
		} else {
			out.WriteString(s[i : i+n])
		}
		i += n
	}
	return out.String()
}

// FieldRect maps a rectangle of b's text field, x along its lines from
// their line-left edge and y across them from the field box's
// block-start edge, to coordinates relative to that (FieldBox), before
// scrolling. In vertical writing modes the lines run down (up in
// sideways-lr) and follow one another leftwards (vertical-rl,
// sideways-rl) or rightwards.
func (b *Box) FieldRect(x, y, w, h float64) Rect {
	wm := b.Style.WritingMode
	if !wm.Vertical() {
		return Rect{X: x, Y: y, W: w, H: h}
	}
	cb := b.FieldBox()
	px, py, pw, ph := physRect(wm, x, y, w, h, cb.W, cb.H)
	return Rect{X: px, Y: py, W: pw, H: ph}
}

// FieldPoint maps a point relative to b's field box, before scrolling,
// to its text field's coordinates: FieldRect's inverse.
func (b *Box) FieldPoint(x, y float64) (float64, float64) {
	wm := b.Style.WritingMode
	if !wm.Vertical() {
		return x, y
	}
	cb := b.FieldBox()
	switch wm {
	case VerticalRL, SidewaysRL:
		return y, cb.W - x
	case SidewaysLR:
		return cb.H - y, x
	}
	return y, x
}
