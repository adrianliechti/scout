package paint

import (
	"image"
	"image/color"
	"math"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// Emphasis marks (css-text-decor-4 §3), painted as Chrome 158 paints
// them (TextPainter::SetEmphasisMark, ShapeResultBloberizer): the first
// glyph of the mark's string, from the text's font or a fallback, at
// half the font size (rounded), its ink centered on each grapheme of the
// text that takes one (layout.EmphasisTakes), a cluster's advance shared
// by its graphemes; its em box touching the text's em box on the line's
// over or under side.

// emphasisMark is a style's mark glyph at its size (CSS px), with what
// placing it reads.
type emphasisMark struct {
	g         font.Glyph
	r         rune
	size      float64 // CSS px
	cx, cy    float64 // the ink's center from the glyph origin (y down), CSS px
	emA, emD  float64 // the em box's ascent and descent at size
	asc, desc float64 // the font's ascent and descent at size, rounded
	ok        bool
}

// markOf returns the emphasis mark of style st (font f): the first glyph
// the mark's string shapes to, in st's font or a fallback.
func markOf(st *layout.Style, f *font.Font) emphasisMark {
	m := emphasisMark{size: layout.EmphasisSize(st.FontSize)}
	if st.Emphasis == "" || m.size <= 0 {
		return m
	}
	run := st.NewRun(f, st.FontSize)
	var buf [4]font.Glyph
	gs, _, _, _ := run.Glyphs(st.Emphasis, buf[:0])
	if len(gs) == 0 || gs[0].ID == 0 || gs[0].Font == nil {
		return m
	}
	m.r, _ = utf8.DecodeRuneInString(st.Emphasis)
	m.g = gs[0]
	m.g.X, m.g.Y, m.g.Scale = 0, 0, 0
	m.emA, m.emD = m.g.Font.EmBox(m.size)
	fm := m.g.Font.Metrics(m.size)
	m.asc, m.desc = fm.Ascent, fm.Descent
	m.cx, m.cy = glyphCenter(m.g.Font, m.g.ID, m.size)
	m.ok = true
	return m
}

// glyphCenter returns the center of the ink bounds of glyph g at size.
func glyphCenter(f *font.Font, g uint16, size float64) (float64, float64) {
	if x0, y0, x1, y1, ok := f.GlyphBounds(g, size); ok {
		return (x0 + x1) / 2, (y0 + y1) / 2
	}
	if x0, y0, x1, y1, ok := f.ColorBounds(g, size); ok {
		return (x0 + x1) / 2, (y0 + y1) / 2
	}
	return 0, 0
}

// offset returns where the marks of text in style st (font f) sit: their
// baseline's distance from the text's alphabetic baseline toward the
// line's under side (CSS px), as Chrome's TextPainter::SetEmphasisMark
// places it: the mark's em box beyond an edge, on whole pixels. The edge
// is edge px from the over edge of the text's content area toward its
// under side; without one (!hasEdge), that of the text's em box
// (layout.EmphasisEm).
func (m *emphasisMark) offset(st *layout.Style, f *font.Font, text string, edge float64, hasEdge bool) float64 {
	fm := f.Metrics(st.FontSize)
	if !hasEdge {
		eo, eu := layout.EmphasisEm(st, text)
		edge = eo
		if st.EmphasisUnder {
			edge = fm.Ascent + fm.Descent - eu
		}
	}
	if st.EmphasisUnder {
		return math.Ceil(layout64(edge - fm.Ascent + m.emA))
	}
	return math.Floor(layout64(edge - fm.Ascent - m.emD))
}

// rubyEdge returns the edge of the ruby annotation the marks of text box
// b go beyond, if any (layout.Box.EmphasisRuby), as offset reads it: from
// the over edge of the text's content area, over at document
// coordinate (y, or x in vertical lines) over, toward the under side
// (sgn: the direction of the under side; vertical: on the x axis).
func rubyEdge(b *layout.Box, over, sgn float64, vertical bool) (float64, bool) {
	r, ok := b.EmphasisRuby()
	if !ok {
		return 0, false
	}
	lo, hi := r.Y, r.Y+r.H
	if vertical {
		lo, hi = r.X, r.X+r.W
	}
	e := lo
	if b.Style.EmphasisUnder == (sgn > 0) {
		e = hi
	}
	return (e - over) * sgn, true
}

// layout64 rounds to Chrome's layout precision, 1/64 px.
func layout64(x float64) float64 { return math.Round(x*64) / 64 }

// emphasisCenters calls at with the center (CSS px from the start of the
// text, along it) of each grapheme of text (shaped by run, wordGap after
// each space; vertical, in st's vertical line) that takes a mark: a
// cluster's graphemes share its advance, less the letter spacing after it.
func emphasisCenters(run font.Run, st *layout.Style, text string, wordGap float64, vertical bool, at func(c float64)) {
	pen := 0.0
	var buf [4]font.Glyph
	lim := 0
	for i := 0; i < len(text); {
		if i >= lim {
			lim = st.ShapeEnd(text, i)
		}
		r, _ := utf8.DecodeRuneInString(text[i:])
		var n int
		var kern, adv float64
		upright := false
		if vertical {
			before := run
			g, gn, _, _ := run.GlyphCluster(text[i:lim])
			if upright = g.ID != 0 && layout.Upright(st, r, g.Font, g.ID); upright {
				run.Break()
				n, adv = gn, g.Font.VerticalAdvance(g.Font.VerticalGlyph(r, g.ID), run.Size())+run.LetterSpacing
			} else {
				run = before
				n, adv = run.Cluster(text[i:lim])
			}
		} else {
			_, n, kern, adv = run.Glyphs(text[i:lim], buf[:0])
		}
		n = max(n, 1)
		pen += kern
		if adv > 0 && layout.EmphasisTakes(r) {
			k := 0
			for j := i; j < i+n; j += max(grapheme.Next(text[j:i+n]), 1) {
				k++
			}
			w := adv / float64(k)
			for j := 0; j < k; j++ {
				at(pen + w*float64(j) + w/2 - run.LetterSpacing/2)
			}
		}
		pen += adv
		if (r == ' ' || r == 0xa0) && !upright {
			pen += wordGap
		}
		i += n
	}
}

// emphasis paints the emphasis marks of a horizontal text fragment of b
// (text, from device x, its baseline at device y and document by, w
// wide), in color c.
func (p *painter) emphasis(dst *image.RGBA, b *layout.Box, f *font.Font, obl bool, text string, x, y, by, w, wordGap float64, rtl bool, c color.NRGBA) {
	st := b.Style
	m := markOf(st, f)
	if !m.ok || c.A == 0 {
		return
	}
	edge, ok := rubyEdge(b, by-f.Metrics(st.FontSize).Ascent, 1, false)
	my := y + m.offset(st, f, text, edge, ok)*p.s
	src := image.NewUniform(c)
	bounds := dst.Bounds()
	emphasisCenters(st.NewRun(f, st.FontSize), st, text, wordGap/p.s, false, func(cx float64) {
		if rtl {
			// (right-to-left text is set from its right edge)
			cx = w/p.s - cx
		}
		gx := x + (cx-m.cx)*p.s
		p.drawGlyph(dst, m.g, gx, my, m.size*p.s, obl, src, c, bounds)
	})
}

// verticalEmphasis paints the emphasis marks of a vertical text fragment
// (text, its baseline at device x base: the central one where characters
// are upright; spanning device y from y to y+length), in color c. As
// Chrome sets them in the line's rotated frame: the marks' baseline is
// offset from the text's alphabetic baseline, which is the font's ascent
// from the over edge of its content area; a mark the line sets upright
// (as its characters) is centered at its font's central baseline there,
// others are turned with the line.
//
// Text set by text-combine-upright takes one mark, as if it were あ, its
// baseline offset from the content area's edge as for text whose em box
// is that area (Chrome's TextCombinePainter).
func (p *painter) verticalEmphasis(dst *image.RGBA, b *layout.Box, f *font.Font, obl bool, text string, base, by, y, length, wordGap float64, c color.NRGBA) {
	st := b.Style
	m := markOf(st, f)
	if !m.ok || c.A == 0 {
		return
	}
	fm := f.Metrics(st.FontSize)
	// the line's over side is the right, but the left in sideways-lr
	sgn := 1.0
	up := st.WritingMode == layout.SidewaysLR
	if up {
		sgn = -1
	}
	// the over edge of the content area, from the baseline
	over := sgn * fm.Ascent
	if st.CentralBaseline() {
		over = sgn * (fm.Ascent + fm.Descent) / 2
	}
	edge, ok := rubyEdge(b, by+over, -sgn, true)
	if st.Combined() {
		edge, ok = 0, true
		if st.EmphasisUnder {
			edge = fm.Ascent + fm.Descent
		}
	}
	// the marks' baseline, device x
	mb := base + (over-sgn*(fm.Ascent+m.offset(st, f, text, edge, ok)))*p.s
	upright := layout.Upright(st, m.r, m.g.Font, m.g.ID)
	g := m.g
	if upright {
		g.ID = g.Font.VerticalGlyph(m.r, g.ID)
	}
	gcx, gcy := glyphCenter(g.Font, g.ID, m.size)
	src := image.NewUniform(c)
	bounds := dst.Bounds()
	var buf [8]byte
	mark := string(utf8.AppendRune(buf[:0], m.r))
	at := func(mid float64) {
		if upright {
			// its ink centered on the mark font's central baseline
			ix := mb + sgn*(m.asc-m.desc)/2*p.s
			p.drawGlyph(dst, g, ix-gcx*p.s, y+(mid-gcy)*p.s, m.size*p.s, obl, src, c, bounds)
			return
		}
		p.drawSideways(dst, mark, f, obl, m.size*p.s, st, mb, y, (mid-m.cx)*p.s, length, up, 0, c)
	}
	if st.Combined() {
		at(length / p.s / 2)
		return
	}
	emphasisCenters(st.NewRun(f, st.FontSize), st, text, wordGap/p.s, true, at)
}
