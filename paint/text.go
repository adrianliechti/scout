package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"sync"
	"unicode/utf8"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// Glyphs are rasterized once per font, size (1/64 px), horizontal
// subpixel position (quarter pixels) and slant, and cached.

type glyphKey struct {
	f    *font.Font
	g    uint16
	size int32 // 26.6
	sub  uint8 // quarter pixel x offset
	obl  bool
	bold bool
	// stroke is the width of the outline drawn, 26.6, 0 for the filled
	// glyph
	stroke int32
}

type glyphImg struct {
	mask *image.Alpha // nil for an empty glyph
	off  image.Point  // the mask's position relative to the pen
}

var glyphCache struct {
	sync.Mutex
	m map[glyphKey]glyphImg
}

const maxCachedGlyphs = 1 << 14

// obliqueSlant is the shear of synthesized italics (about 12°).
const obliqueSlant = 0.2

// glyph returns the rasterized glyph g of f at size px with the pen at
// subpixel offset sub/4, slanted (obl) or emboldened (bold) when the
// face lacks the style.
func (p *painter) glyph(f *font.Font, g uint16, size float64, sub uint8, obl, bold bool) glyphImg {
	k := glyphKey{f, g, int32(math.Round(size * 64)), sub, obl, bold, int32(math.Round(p.strokeW * 64))}
	glyphCache.Lock()
	gi, ok := glyphCache.m[k]
	glyphCache.Unlock()
	if ok {
		return gi
	}
	gi = rasterGlyph(&p.buf, f.SFNT(), g, size, float64(sub)/4, obl, bold, p.strokeW)
	glyphCache.Lock()
	if glyphCache.m == nil || len(glyphCache.m) >= maxCachedGlyphs {
		glyphCache.m = map[glyphKey]glyphImg{}
	}
	glyphCache.m[k] = gi
	glyphCache.Unlock()
	return gi
}

// fakeBold returns how far a synthesized bold glyph's outline is spread
// at size px, as Skia's fake bold strokes it: 1/24 em at 9 px and
// below, 1/32 em at 36 px and above, interpolated between.
func fakeBold(size float64) float64 {
	t := min(max((size-9)/(36-9), 0), 1)
	return size * (1.0/24 + t*(1.0/32-1.0/24))
}

func rasterGlyph(buf *sfnt.Buffer, sf *sfnt.Font, g uint16, size, dx float64, obl, bold bool, stroke float64) (gi glyphImg) {
	if sf == nil || size <= 0 || size > 2000 {
		return glyphImg{}
	}
	defer func() {
		// (web fonts are untrusted: a malformed glyph draws nothing)
		if recover() != nil {
			gi = glyphImg{}
		}
	}()
	segs, err := sf.LoadGlyph(buf, sfnt.GlyphIndex(g), fixed.Int26_6(math.Round(size*64)), nil)
	if err != nil || len(segs) == 0 {
		return glyphImg{}
	}
	if stroke > 0 {
		if bold {
			stroke += fakeBold(size)
		}
		return glyphStroke(segs, stroke, func(x, y float64) (float64, float64) {
			if obl {
				x -= y * obliqueSlant
			}
			return x + dx, y
		})
	}
	// a synthesized bold glyph is its outline drawn at offsets that
	// spread it by the stroke's width, half on each side
	spread := []fixed.Point26_6{{}}
	if bold {
		h := fakeBold(size) / 2
		spread = nil
		for _, o := range [][2]float64{{-h, -h}, {h, -h}, {-h, h}, {h, h}, {0, -h}, {0, h}, {-h, 0}, {h, 0}} {
			spread = append(spread, fixed.Point26_6{X: fixed.Int26_6(math.Round(o[0] * 64)), Y: fixed.Int26_6(math.Round(o[1] * 64))})
		}
	}
	tr := func(p fixed.Point26_6) (float64, float64) {
		x, y := float64(p.X)/64, float64(p.Y)/64
		if obl {
			x -= y * obliqueSlant
		}
		return x + dx, y
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range segs {
		n := 1
		switch s.Op {
		case sfnt.SegmentOpQuadTo:
			n = 2
		case sfnt.SegmentOpCubeTo:
			n = 3
		}
		for i := 0; i < n; i++ {
			for _, o := range spread {
				x, y := tr(s.Args[i].Add(o))
				minX, minY = math.Min(minX, x), math.Min(minY, y)
				maxX, maxY = math.Max(maxX, x), math.Max(maxY, y)
			}
		}
	}
	x0, y0 := int(math.Floor(minX)), int(math.Floor(minY))
	x1, y1 := int(math.Ceil(maxX)), int(math.Ceil(maxY))
	if x1 <= x0 || y1 <= y0 {
		return glyphImg{}
	}
	var z vector.Rasterizer
	z.Reset(x1-x0, y1-y0)
	var off fixed.Point26_6
	at := func(p fixed.Point26_6) (float32, float32) {
		x, y := tr(p.Add(off))
		return float32(x - float64(x0)), float32(y - float64(y0))
	}
	// (the rasterizer sums the coverage of the copies: their union)
	for _, off = range spread {
		for _, s := range segs {
			switch s.Op {
			case sfnt.SegmentOpMoveTo:
				z.MoveTo(at(s.Args[0]))
			case sfnt.SegmentOpLineTo:
				z.LineTo(at(s.Args[0]))
			case sfnt.SegmentOpQuadTo:
				bx, by := at(s.Args[0])
				cx, cy := at(s.Args[1])
				z.QuadTo(bx, by, cx, cy)
			case sfnt.SegmentOpCubeTo:
				bx, by := at(s.Args[0])
				cx, cy := at(s.Args[1])
				dx, dy := at(s.Args[2])
				z.CubeTo(bx, by, cx, cy, dx, dy)
			}
		}
	}
	m := image.NewAlpha(image.Rect(0, 0, x1-x0, y1-y0))
	z.DrawOp = draw.Src
	z.Draw(m, m.Bounds(), image.Opaque, image.Point{})
	return glyphImg{mask: m, off: image.Pt(x0, y0)}
}

// drawString draws text with its baseline starting at device (x, y);
// wordGap (device px) is added after every space. It returns the advance.
// Characters join into the font's ligatures as st sets them (the
// defaults without a style).
func (p *painter) drawString(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style, x, y float64, wordGap float64, c color.NRGBA) float64 {
	return p.drawText(dst, s, f, obl, size, st, x, y, wordGap, c, false)
}

// drawText is drawString; pieces: s is a text fragment, whose ligatures
// end at its soft wrap opportunities, as layout measured it.
func (p *painter) drawText(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style, x, y float64, wordGap float64, c color.NRGBA, pieces bool) float64 {
	if c.A == 0 && p.ink == nil || size <= 0 {
		return 0
	}
	var run font.Run
	if st != nil {
		run = st.NewRun(f, size/p.s)
	} else {
		run = f.NewRun(size / p.s)
	}
	lim := len(s) // where the piece ligatures may join in ends
	pieces = pieces && st != nil && run.Ligating()
	if pieces {
		lim = 0
	}
	src := image.NewUniform(c)
	pen := 0.0 // CSS px
	bounds := dst.Bounds()
	var gbuf [4]font.Glyph
	for i := 0; i < len(s); {
		if pieces && i >= lim {
			lim = st.ShapeEnd(s, i)
		}
		r, _ := utf8.DecodeRuneInString(s[i:])
		if r == '\t' && st != nil { // (in a text field: elsewhere tabs are fragments of their own)
			pen += st.TabWidth(f, pen, 1)
			run.Break()
			i++
			continue
		}
		gs, n, kern, adv := run.Glyphs(s[i:lim], gbuf[:0])
		g := gs[0]
		i += n
		pen += kern
		if p.ink != nil {
			p.ink.whole = font.IsCJK(r)
		}
		if g.ID != 0 && r != ' ' && r != '\t' && r != 0xa0 {
			for _, g := range gs {
				if g.ID != 0 {
					p.drawGlyph(dst, g, x+(pen+g.X)*p.s, y+g.Y*p.s, size, obl, src, c, bounds)
				}
			}
		} else if g.ID == 0 && !font.IsZeroWidth(r) && r > ' ' && r != 0xa0 {
			// a character the fonts lack: an outlined box
			w := adv * p.s
			gx := x + pen*p.s
			h := size * 0.7
			if w > 2 && h > 2 && p.ink == nil {
				box := image.Rect(int(gx+w*0.1), int(y-h), int(gx+w*0.9), int(y))
				outline(dst, box, c)
			}
		}
		pen += adv
		if r == ' ' || r == 0xa0 {
			pen += wordGap / p.s
		}
		if x+pen*p.s > float64(bounds.Max.X)+size && wordGap == 0 {
			break
		}
	}
	return pen * p.s
}

// drawGlyph draws glyph g of a run with its pen at device (gx, y) in
// color c (src): a color glyph (emoji) in its own colors, modulated by
// c's alpha (as Skia draws color glyphs with the paint's alpha), or as a
// mask of c while text shadows paint.
func (p *painter) drawGlyph(dst *image.RGBA, g font.Glyph, gx, y, size float64, obl bool, src *image.Uniform, c color.NRGBA, bounds image.Rectangle) {
	size = g.At(size)
	if p.ink != nil {
		p.ink.add(g, gx, y, size, obl || g.Oblique)
		return
	}
	ix := math.Floor(gx)
	sub := uint8(math.Floor((gx - ix) * 4))
	by := int(math.Round(y))
	if g.Font.IsColor() && p.strokeW == 0 {
		// (Skia places a glyph at the nearest quarter pixel)
		cx := math.Floor(gx*4+0.5) / 4
		cix := math.Floor(cx)
		if cg, ok := g.Font.ColorGlyph(g.ID, size, uint8((cx-cix)*4), c, obl || g.Oblique); ok {
			r := cg.Img.Bounds().Add(image.Pt(int(cix)+cg.Off.X, by+cg.Off.Y))
			if !r.Overlaps(bounds) {
				return
			}
			if p.glyphMasks {
				draw.DrawMask(dst, r, src, image.Point{}, cg.Img, image.Point{}, draw.Over)
			} else if c.A == 255 {
				draw.Draw(dst, r, cg.Img, image.Point{}, draw.Over)
			} else {
				draw.DrawMask(dst, r, cg.Img, image.Point{}, image.NewUniform(color.Alpha{c.A}), image.Point{}, draw.Over)
			}
			return
		}
	}
	gi := p.glyph(g.Font, g.ID, size, sub, obl || g.Oblique, g.Bold)
	if gi.mask != nil {
		r := gi.mask.Bounds().Add(image.Pt(int(ix)+gi.off.X, by+gi.off.Y))
		if r.Overlaps(bounds) {
			draw.DrawMask(dst, r, src, image.Point{}, gi.mask, image.Point{}, draw.Over)
		}
	}
}

// mirrored are the characters right-to-left text shows mirrored (the
// Bidi_Mirroring_Glyph pairs of ASCII and common brackets).
var mirrored = map[rune]rune{'(': ')', ')': '(', '[': ']', ']': '[', '{': '}', '}': '{', '<': '>', '>': '<',
	'«': '»', '»': '«', '‹': '›', '›': '‹'}

// drawTextRTL draws a right-to-left text fragment width px wide: its
// clusters, shaped in logical order (Arabic letters joined), are placed
// from the right edge leftwards. A mark (no advance) is centered over its
// base.
func (p *painter) drawTextRTL(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style, x, y, width, wordGap float64, c color.NRGBA) {
	if c.A == 0 && p.ink == nil || size <= 0 {
		return
	}
	run := st.NewRun(f, size/p.s)
	type cluster struct {
		g    font.Glyph
		more []font.Glyph
		r    rune
		w    float64 // CSS px
		adv  float64
		void bool // a space or a character the fonts lack
	}
	var cls []cluster
	lim := 0
	for i := 0; i < len(s); {
		if i >= lim {
			lim = st.ShapeEnd(s, i)
		}
		r, _ := utf8.DecodeRuneInString(s[i:])
		var g font.Glyph
		var n int
		var kern, adv float64
		var more []font.Glyph // a cluster's glyphs after the first
		if m, ok := mirrored[r]; ok {
			g, kern, adv = run.Glyph(m)
			n = utf8.RuneLen(r)
		} else {
			var gs []font.Glyph
			gs, n, kern, adv = run.Glyphs(s[i:lim], nil)
			g, more = gs[0], gs[1:]
		}
		i += n
		w := kern + adv
		if r == ' ' || r == 0xa0 {
			w += wordGap / p.s
		}
		cls = append(cls, cluster{g: g, more: more, r: r, w: w, adv: adv, void: g.ID == 0 || r == ' ' || r == '\t' || r == 0xa0})
	}
	src := image.NewUniform(c)
	bounds := dst.Bounds()
	right := x + width // device px
	baseLeft, baseW := right, 0.0
	for _, cl := range cls {
		right -= cl.w * p.s
		if cl.void {
			if cl.g.ID == 0 && !font.IsZeroWidth(cl.r) && cl.r > ' ' && cl.r != 0xa0 {
				w, h := cl.w*p.s, size*0.7
				if w > 2 && h > 2 && p.ink == nil {
					outline(dst, image.Rect(int(right+w*0.1), int(y-h), int(right+w*0.9), int(y)), c)
				}
			}
			continue
		}
		if p.ink != nil {
			p.ink.whole = font.IsCJK(cl.r)
		}
		gx := right
		if cl.adv == 0 {
			// a mark: centered over its base (fonts place marks with GPOS
			// anchors, which aren't read)
			gx = baseLeft + baseW
			if x0, _, x1, _, ok := cl.g.Font.GlyphBounds(cl.g.ID, cl.g.At(size)); ok {
				gx = baseLeft + baseW/2 - (x0+x1)/2
			}
		} else {
			baseLeft, baseW = right, cl.adv*p.s
		}
		p.drawGlyph(dst, cl.g, gx+cl.g.X*p.s, y+cl.g.Y*p.s, size, obl, src, c, bounds)
		for _, g := range cl.more {
			if g.ID != 0 {
				p.drawGlyph(dst, g, gx+g.X*p.s, y+g.Y*p.s, size, obl, src, c, bounds)
			}
		}
	}
}

// drawIcons draws icon font text: each word as the ligature glyph that
// sets it, a word the font forms none of as 1em of blank, as layout
// measures them (layout.IconWidth).
func (p *painter) drawIcons(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style, x, y float64, wordGap float64, c color.NRGBA) {
	if c.A == 0 || size <= 0 {
		return
	}
	cssSize := size / p.s
	space := f.Advance(' ', cssSize) + st.WordSpacing + st.LetterSpacing
	src := image.NewUniform(c)
	pen := 0.0 // device px
	for i := 0; i < len(s); {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\n' {
			pen += space*p.s + wordGap
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] != ' ' && s[j] != '\t' && s[j] != '\n' {
			j++
		}
		word := s[i:j]
		i = j
		g, adv, ok := f.Ligature(word, cssSize)
		if !ok {
			pen += size
			continue
		}
		gx := x + pen
		ix := math.Floor(gx)
		gi := p.glyph(g.Font, g.ID, size, uint8(math.Floor((gx-ix)*4)), obl || g.Oblique, g.Bold)
		if gi.mask != nil {
			r := gi.mask.Bounds().Add(image.Pt(int(ix)+gi.off.X, int(math.Round(y))+gi.off.Y))
			draw.DrawMask(dst, r, src, image.Point{}, gi.mask, image.Point{}, draw.Over)
		}
		pen += adv * p.s
	}
}

func outline(dst *image.RGBA, r image.Rectangle, c color.NRGBA) {
	fillRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1), c)
	fillRect(dst, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), c)
	fillRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y), c)
	fillRect(dst, image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y), c)
}

// text paints a text fragment with its shadows and decorations, cut by
// text-overflow.
func (p *painter) text(dst *image.RGBA, b *layout.Box, fr *layout.Frag, over *color.NRGBA) {
	st := b.Style
	if st.FontSize <= 0 {
		return
	}
	if r, ok := b.HyphenRect(fr); ok && !fr.Trunc {
		// (as a text of its own, with its shadows and decorations)
		p.text(dst, b, &layout.Frag{Rect: r, Line: fr.Line, Baseline: fr.Baseline, Text: st.Hyphen(), Start: fr.End, End: fr.End,
			RTL: fr.RTL, Vertical: fr.Vertical}, over)
	}
	if fr.Vertical {
		p.verticalText(dst, b, fr, over) // (vtext.go)
		return
	}
	if e := fr.Ellipsis; e != nil {
		defer p.ellipsis(dst, b, fr, e)
	}
	if fr.Text == "" || fr.Text[0] == '\t' { // (tabs aren't underlined either)
		return
	}
	icons := layout.IconLigatures(st, fr.Text)
	text, w := fr.Text, fr.W
	if fr.Trunc {
		text, w = fr.Text[:fr.TruncN], fr.TruncW
	}
	if text == "" {
		return
	}
	f, obl := st.Font()
	size := st.FontSize * p.s
	x := p.fx(b, fr.X)
	y := p.fy(b, fr.Baseline)
	tc, ec := st.TextColor(), st.EmphasisColor
	var dc *color.NRGBA // (its own)
	if over != nil {
		o := p.col(*over)
		tc, ec, dc = *over, *over, &o
	}
	run := func(dst *image.RGBA, dx, dy float64, c, em color.NRGBA, deco *color.NRGBA) {
		if icons {
			p.inked(st, c, deco, func(c color.NRGBA) { p.drawIcons(dst, text, f, obl, size, st, x+dx, y+dy, fr.WordGap*p.s, c) })
			return
		}
		// underlines and overlines paint under the text, line-throughs
		// over it (css-text-decor-3 §2.5): under a color emoji, Chrome's
		draw := func(c color.NRGBA) {
			if fr.RTL {
				p.drawTextRTL(dst, text, f, obl, size, st, x+dx, y+dy, w*p.s, fr.WordGap*p.s, c)
			} else {
				p.drawText(dst, text, f, obl, size, st, x+dx, y+dy, fr.WordGap*p.s, c, true)
			}
		}
		glyphs := func() { p.inked(st, c, deco, draw) }
		if len(st.Decorations) > 0 {
			p.decorate(dst, b, fr, x+dx, dy, w*p.s, false, deco, glyphs)
		}
		glyphs()
		if st.Emphasis != "" && !icons {
			p.emphasis(dst, b, f, obl, text, x+dx, y+dy, fr.Baseline, w*p.s, fr.WordGap*p.s, fr.RTL, em)
		}
		if len(st.Decorations) > 0 {
			p.decorate(dst, b, fr, x+dx, dy, w*p.s, true, deco, nil)
		}
	}
	if len(st.TextShadow) > 0 && !p.clipping {
		pad := size / 2
		if k := st.TextStroke; k != nil {
			pad += k.Width * p.s
		}
		if st.Emphasis != "" {
			pad = size // (the marks beside the text)
		}
		ext := p.boxRect(b, layout.Rect{X: fr.X, Y: fr.Y, W: w, H: fr.H}).Inset(-int(math.Ceil(pad)))
		p.glyphMasks = true
		p.textShadows(dst, st, ext, func(dst *image.RGBA, dx, dy float64, c color.NRGBA) { run(dst, dx, dy, c, c, &c) })
		p.glyphMasks = false
	}
	run(dst, 0, 0, p.col(tc), p.col(ec), dc)
}

// ellipsis draws the text-overflow marker of a line in its block
// container's style.
func (p *painter) ellipsis(dst *image.RGBA, b *layout.Box, fr *layout.Frag, e *layout.Ellipsis) {
	st := e.Style
	if st == nil || st.FontSize <= 0 || st.Visibility != layout.Visible {
		return
	}
	f, obl := st.Font()
	p.drawString(dst, e.Text, f, obl, st.FontSize*p.s, st, p.fx(b, e.X), p.fy(b, fr.Baseline), 0, p.col(st.TextColor()))
}
