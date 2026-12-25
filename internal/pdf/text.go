package pdf

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

type textState struct {
	face                                      *typeface
	size, scale, spacing, word, leading, rise float64
	mode                                      int
}

func (in *interpreter) moveText(x, y float64) {
	in.lm = translate(x, y).Then(in.lm)
	in.tm = in.lm
}

func (in *interpreter) show(o object) error {
	s := &in.state
	if s.size == 0 || s.scale == 0 {
		return nil
	}
	if s.face == nil {
		s.face = in.getFont("")
	}
	if in.err != nil {
		return in.err
	}
	// A text matrix maps text space to user space. Position the glyphs
	// in ems, flipping y once for Scout's top-down font outlines.
	m := layout.Xform{A: s.size * s.scale, D: -s.size, F: s.rise}.Then(in.tm).Then(s.ctm)
	size := math.Hypot(m.C, m.D)
	scale := math.Hypot(m.A, m.B)
	if !(size > 0 && size <= maxSide && scale > 0 && scale <= maxSide) {
		return nil
	}
	item := Item{Transform: m}
	if s.mode&3 == 0 || s.mode&3 == 2 {
		item.Fill = s.fill
	}
	var pad float64
	if s.mode&3 == 1 || s.mode&3 == 2 {
		// Line widths are in user space, not text space. Producers may
		// set a 1-point font and put the entire size in the text matrix.
		em := math.Abs(s.size) * math.Hypot(in.tm.C, in.tm.D)
		stroke := s.stroke
		stroke.Width /= em
		stroke.Offset /= em
		stroke.Dash = slices.Clone(stroke.Dash)
		for i := range stroke.Dash {
			stroke.Dash[i] /= em
		}
		pad = stroke.Width * max(scale, size) / 2
		item.Stroke = &stroke
	}
	a, ok := o.(array)
	if !ok {
		a = array{o}
	}
	t := s.face
	var x, y float64
	for _, part := range a {
		if n, ok := numeric(part); ok {
			if t.vertical {
				y += n / 1000
			} else {
				x -= n / 1000
			}
			continue
		}
		b, _ := part.(pdfString)
		for len(b) > 0 {
			in.glyphs++
			if in.glyphs > maxGlyphs {
				return ErrLimit
			}
			if in.glyphs%1024 == 0 {
				if err := in.ctx.Err(); err != nil {
					return err
				}
			}
			c, cid, text := t.decode(b)
			b = b[c.n:]
			w := t.advance(cid, text)
			spacing := s.spacing
			if c.n == 1 && c.value == 32 {
				spacing += s.word
			}
			gx, gy := x, y
			if t.vertical {
				gx -= w / 2
				gy += 0.88
				y += 1 - spacing/s.size
			} else {
				x += w + spacing/s.size
			}
			bounds := m.Rect(layout.Rect{X: gx - 0.4, Y: gy - 1.2, W: max(0.5, w) + 0.8, H: 1.65})
			var outline *Outline
			if t.type3 != nil && s.mode&3 != 3 {
				outline = in.outline(t.type3, byte(cid))
				if in.err != nil {
					return in.err
				}
				if outline != nil && !outline.Bounds.Empty() {
					bounds = bounds.Union(m.Rect(outline.Bounds.Translate(gx, gy)))
				}
			}
			if pad > 0 {
				bounds = layout.Rect{X: bounds.X - pad, Y: bounds.Y - pad, W: bounds.W + 2*pad, H: bounds.H + 2*pad}
			}
			if bounds.Intersect(in.visible()).Empty() {
				continue
			}
			if s.mode&3 != 3 {
				if item.Bounds.Empty() {
					item.Bounds = bounds
				} else {
					item.Bounds = item.Bounds.Union(bounds)
				}
				if outline == nil {
					item.Glyphs = in.appendGlyphs(item.Glyphs, t, cid, text, gx, gy, w)
				} else if !outline.Bounds.Empty() {
					in.outlineSegments += len(outline.Path)
					if in.outlineSegments > 8*maxSegments {
						return ErrLimit
					}
					item.Glyphs = append(item.Glyphs, Glyph{Outline: outline, X: gx, Y: gy})
				}
			}
			if in.replace != 0 {
				if in.actual == "" {
					// ActualText replaces the entire marked sequence. Keep
					// the remaining glyphs in the selection's extent.
					in.line.extend(m.Point(gx+w, gy))
					continue
				}
				text, in.actual = in.actual, ""
			}
			if len(text) == 0 {
				continue
			}
			in.text += len(text)
			if in.text > maxText {
				return ErrLimit
			}
			px, py := m.Point(gx, gy)
			in.addText(text, px, py, max(w*scale, 0), size, math.Atan2(m.B, m.A))
			if in.err != nil {
				return in.err
			}
		}
	}
	if len(item.Glyphs) > 0 {
		in.add(item)
	}
	in.tm = translate(x*s.size*s.scale, -y*s.size).Then(in.tm)
	return in.err
}

func (in *interpreter) appendGlyphs(out []Glyph, t *typeface, cid uint16, text string, x, y, w float64) []Glyph {
	if g := t.glyph(cid, text); g.Face != nil {
		g.X, g.Y = x, y
		return append(out, g)
	}
	// A single code can represent several characters, e.g. a ligature.
	// Fit the substitute glyphs to its declared advance.
	count := 0
	advance := 0.0
	for _, r := range text {
		count++
		advance += t.fallback.Advance(r, 1)
	}
	if count > 1 {
		in.glyphs += count - 1
		if in.glyphs > maxGlyphs {
			in.err = ErrLimit
			return out
		}
	}
	for _, r := range text {
		if !unicode.IsSpace(r) && !unicode.IsControl(r) {
			f := t.fallback
			if !f.HasGlyph(r) {
				if alt := font.FallbackFace(r); alt != nil {
					f = alt
				}
			}
			out = append(out, Glyph{Face: f, ID: uint16(f.Glyph(r)), X: x, Y: y})
		}
		if count > 1 && advance > 0 {
			x += t.fallback.Advance(r, 1) * w / advance
		}
	}
	return out
}

// Producers often split one word across several strings and individual
// positioned glyphs. Reconstruct lines using the distance along and
// across the baseline, retaining explicit spaces and wide word gaps.
type textLine struct {
	Line
	buf    strings.Builder
	dx, dy float64
	space  bool
}

func (l *textLine) extend(x, y float64) {
	u, v := x-l.X, y-l.Y
	if end := u*l.dx + v*l.dy; l.buf.Len() > 0 && math.Abs(v*l.dx-u*l.dy) <= 0.25*l.Size && end < 1e7 {
		l.Width = max(l.Width, end)
	}
}

func (in *interpreter) addText(text string, x, y, w, size, angle float64) {
	if !(math.Abs(x) < 1e7 && math.Abs(y) < 1e7 && w < 1e7) {
		return
	}
	l := &in.line
	start := 0.0
	if l.buf.Len() > 0 {
		u, v := x-l.X, y-l.Y
		start = u*l.dx + v*l.dy
		gap := start - l.Width
		em := max(l.Size, size)
		if math.Abs(v*l.dx-u*l.dy) > 0.25*em || math.Abs(angle-l.Angle) > 0.03 ||
			gap < -0.45*em || gap > 2.0*em || math.Abs(l.Size-size) > 0.3*em {
			in.finishLine()
			start = 0
		} else if gap > 0.13*em {
			l.space = true
		}
	}
	for _, r := range text {
		if unicode.IsSpace(r) {
			l.space = true
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if l.buf.Len() == 0 {
			l.X, l.Y, l.Size, l.Angle = x, y, size, angle
			l.dy, l.dx = math.Sincos(angle)
		} else if l.space {
			l.buf.WriteByte(' ')
		}
		l.space = false
		switch r {
		case 'ﬀ', 'ﬁ', 'ﬂ', 'ﬃ', 'ﬄ':
			l.buf.WriteString([]string{"ff", "fi", "fl", "ffi", "ffl"}[r-'ﬀ'])
		default:
			l.buf.WriteRune(r)
		}
		l.Width = max(l.Width, start+w)
	}
}

func (in *interpreter) finishLine() {
	l := &in.line
	if l.buf.Len() > 0 {
		in.lines++
		if in.lines > maxLines {
			in.err = ErrLimit
			return
		}
		l.Text = l.buf.String()
		in.page.Text = append(in.page.Text, l.Line)
	}
	in.line = textLine{}
}

// Content order is paint order. Tables in particular often draw their
// headers last. Sort horizontal lines into rows, then by position in
// each row, without changing the order of the ink. Keep the producer's
// ordering for vertical and rotated text.
func (p *Page) readingOrder() {
	lines := p.Text
	for _, l := range lines {
		if math.Abs(l.Angle) > 0.03 {
			return
		}
	}
	slices.SortStableFunc(lines, func(a, b Line) int { return cmp.Compare(a.Y, b.Y) })
	for len(lines) > 0 {
		i := 1
		for i < len(lines) && lines[i].Y-lines[0].Y < 0.28*min(lines[0].Size, lines[i].Size) {
			i++
		}
		slices.SortStableFunc(lines[:i], func(a, b Line) int { return cmp.Compare(a.X, b.X) })
		lines = lines[i:]
	}
	// Some producers simulate bold by printing the same text twice.
	p.Text = slices.CompactFunc(p.Text, func(a, b Line) bool {
		return math.Abs(a.X-b.X) < 0.5 && math.Abs(a.Y-b.Y) < 0.5 && a.Text == b.Text
	})
	p.orderColumns()
}

// A large vertical gap can separate a chart, title or footer from the
// columns below it. Never move one of its labels into the body text.
func (p *Page) orderColumns() {
	lines := p.Text
	for len(lines) > 0 {
		end := 1
		for end < len(lines) {
			a, b := lines[end-1], lines[end]
			if b.Y-a.Y > max(36, 3*min(a.Size, b.Size)) {
				break
			}
			end++
		}
		if end >= 6 {
			p.orderBlock(lines[:end])
		}
		lines = lines[end:]
	}
}

// Prefer a central gutter. In an asymmetric layout the longest line
// of prose crosses the center. Look for the gutter just outside that
// column instead, so a sidebar doesn't interleave with the article.
func (p *Page) orderBlock(lines []Line) {
	mid := p.Width / 2
	var longest Line
	for _, l := range lines {
		if l.Width > longest.Width && strings.Count(l.Text, " ") >= 4 {
			longest = l
		}
	}
	if x, end := longest.X, longest.X+longest.Width; longest.Width >= p.Width/3 && x < mid && end > mid {
		if x > p.Width/4 {
			mid = x - p.Width/64
		} else if end < 3*p.Width/4 {
			mid = end + p.Width/64
		}
	}
	for len(lines) > 0 {
		n, left, right := 0, 0, 0
		for _, l := range lines {
			if l.X < mid+0.25*l.Size && l.X+l.Width > mid-0.25*l.Size {
				break
			}
			n++
			// A sidebar can have shorter lines. Short table cells on
			// both sides should still be read in row order.
			width, words := p.Width/4, 4
			if l.X < mid && mid < p.Width/2 || l.X >= mid && mid > p.Width/2 {
				width, words = p.Width/6, 1
			}
			if l.Width >= width && strings.Count(l.Text, " ") >= words {
				if l.X < mid {
					left++
				} else {
					right++
				}
			}
		}
		if left >= 3 && right >= 3 {
			slices.SortStableFunc(lines[:n], func(a, b Line) int {
				if (a.X < mid) == (b.X < mid) {
					return 0
				}
				return cmp.Compare(a.X, b.X)
			})
		}
		lines = lines[min(n+1, len(lines)):]
	}
}
