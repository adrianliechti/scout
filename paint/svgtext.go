package paint

import (
	"image"
	"math"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/bidi"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// svgFont are the inherited properties of text.
type svgFont struct {
	families     []string
	size         float64
	weight       int
	italic       bool
	letter, word float64
	look         *layout.Style // as Look gives it, its lengths not zoomed
	anchor       uint8         // text-anchor: 0 start, 1 middle, 2 end
	baseline     string        // dominant-baseline
}

func (f *svgFont) style() *layout.Style {
	if f.look != nil {
		return f.look
	}
	st := layout.NewStyle()
	st.FontFamily, st.FontWeight, st.Italic = f.families, f.weight, f.italic
	st.FontSize, st.LetterSpacing, st.WordSpacing = f.size, f.letter, f.word
	return st
}

func (f *svgFont) xHeight() float64 {
	face, _ := f.style().Font()
	if face == nil {
		return f.size / 2
	}
	return face.Metrics(f.size).XHeight
}

// fontStyle applies an element's text properties to the state.
func (b *svgBuild) fontStyle(n *html.Node, d *svgDecls, st *svgState) {
	f := &st.font
	if b.s.Look != nil {
		size := d.get("font-size") != ""
		switch n.Data {
		case "text", "tspan", "textPath", "a":
			if l := b.s.Look(n); l != nil {
				c := *l
				z := styleZoom(l)
				c.Zoom, c.FontSize, c.LetterSpacing, c.WordSpacing = 1, l.FontSize/z, l.LetterSpacing/z, l.WordSpacing/z
				f.look, f.size, size = &c, c.FontSize, false
			}
		}
		if size {
			if l := b.s.Look(n); l != nil {
				f.size = l.FontSize / styleZoom(l)
				if f.look != nil {
					c := *f.look
					c.FontSize = f.size
					f.look = &c
				}
			}
		}
	} else {
		if v := d.get("font"); v != "" {
			b.fontShorthand(n, v, st)
		}
		if v := d.get("font-size"); v != "" {
			b.fontSize(n, v, st)
		}
		if v := d.get("font-family"); v != "" {
			f.families = svgFamilies(v)
		}
		if v := d.get("font-weight"); v != "" {
			f.weight = svgWeight(v, f.weight)
		}
		if v := d.get("font-style"); v != "" {
			f.italic = v == "italic" || strings.HasPrefix(v, "oblique")
		}
		space := func(name string, p *float64) {
			if v := d.get(name); v == "normal" {
				*p = 0
			} else if v != "" {
				if l, ok := b.length(n, st, v, f.size); ok {
					*p = l
				}
			}
		}
		space("letter-spacing", &f.letter)
		space("word-spacing", &f.word)
	}
	switch d.get("text-anchor") {
	case "start":
		f.anchor = 0
	case "middle":
		f.anchor = 1
	case "end":
		f.anchor = 2
	}
	if v := d.get("dominant-baseline"); v != "" {
		f.baseline = v
	}
	if v := d.get("direction"); v != "" {
		st.rtl = v == "rtl"
	}
	switch v := d.get("white-space"); v {
	case "":
	case "pre", "pre-wrap", "break-spaces":
		st.preserve = true
	default:
		st.preserve = false
	}
	if v := d.get("white-space-collapse"); v != "" {
		st.preserve = strings.HasPrefix(v, "preserve")
	}
	for _, a := range n.Attr {
		if a.Key == "space" && a.Namespace != "" || a.Key == "xml:space" {
			st.preserve = a.Val == "preserve"
		}
	}
}

func (b *svgBuild) fontSize(n *html.Node, v string, st *svgState) {
	if k, ok := map[string]float64{"xx-small": 9, "x-small": 10, "small": 13, "medium": 16, "large": 18, "x-large": 24, "xx-large": 32, "xxx-large": 48}[v]; ok {
		st.font.size = k
	} else if v == "larger" {
		st.font.size *= 1.2
	} else if v == "smaller" {
		st.font.size /= 1.2
	} else if s, ok := b.length(n, st, v, st.font.size); ok && s >= 0 {
		st.font.size = s
	}
}

func (b *svgBuild) fontShorthand(n *html.Node, v string, st *svgState) {
	f := strings.Fields(v)
	for i, w := range f {
		w, _, _ = strings.Cut(w, "/")
		if numberEnd(w, 0) > 0 && len(w) > numberEnd(w, 0) {
			b.fontSize(n, w, st)
			st.font.families = svgFamilies(strings.Join(f[i+1:], " "))
			return
		}
		switch w {
		case "italic", "oblique":
			st.font.italic = true
		default:
			st.font.weight = svgWeight(w, st.font.weight)
		}
	}
}

func svgWeight(v string, cur int) int {
	switch v {
	case "normal":
		return 400
	case "bold":
		return 700
	case "bolder":
		return min(900, max(400, cur+300))
	case "lighter":
		return max(100, cur-300)
	}
	if f, ok := svgNumber(v); ok && f >= 1 && f <= 1000 {
		return int(f)
	}
	return cur
}

func svgFamilies(v string) []string {
	var out []string
	for f := range strings.SplitSeq(v, ",") {
		if f = strings.Trim(strings.TrimSpace(f), `"'`); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// svgSpan is an element with characters of a text.
type svgSpan struct {
	n     *html.Node
	d     *svgDecls
	st    svgState
	shift float64 // of its baseline, down
	up    int     // the span it is in, -1 for the <text>
	from  int     // its characters
	to    int
	track *svgTrack
	deco  string
}

// svgTrack is the path of a <textPath>.
type svgTrack struct {
	m      *pathMeasure
	length float64
	start  float64
}

// svgChar is a character of a text as it is placed: a cluster of more is
// at its first.
type svgChar struct {
	r     rune
	span  int
	units int // UTF-16 code units
	// x and y are where its baseline starts, adv is how far it goes on,
	// angle its rotation (radians)
	x, y, adv, angle float64
	natural          float64 // adv before textLength
	glyphs           []font.Glyph
	size             float64
	stretch          float64 // lengthAdjust: spacingAndGlyphs
	first            bool    // of a chunk
	fixed            bool    // has a place or a shift of its own
	joined           bool    // drawn with the character before
	hidden           bool    // beyond its path
	level            uint8
}

type svgTextLayout struct {
	spans []svgSpan
	chars []svgChar
}

// text gives out the glyphs of a <text>.
func (b *svgBuild) text(out *svgNode, n *html.Node, st svgState) bool {
	t := b.layText(n, st)
	if t == nil {
		return b.measure
	}
	box, ok := t.box(0, len(t.chars))
	if !ok {
		return b.measure
	}
	out.box, out.hasBox = box, 1
	if b.measure {
		return true
	}
	if b.hits && !b.clipping {
		out.text = t
		return true
	}
	var line func(i int) string // the text-decoration lines of a span and those it is in
	line = func(i int) string {
		if i < 0 {
			return ""
		}
		return t.spans[i].deco + " " + line(t.spans[i].up)
	}
	var buf sfnt.Buffer
	for i := 0; i < len(t.chars); {
		k := t.chars[i].span
		j := i
		for j < len(t.chars) && t.chars[j].span == k {
			j++
		}
		sp := &t.spans[k]
		if !sp.st.hidden {
			deco := line(k)
			if strings.Contains(deco, "underline") {
				b.textLine(out, t, i, j, "underline")
			}
			if strings.Contains(deco, "overline") {
				b.textLine(out, t, i, j, "overline")
			}
			b.glyphs(out, t, i, j, &buf)
			if strings.Contains(deco, "line-through") {
				b.textLine(out, t, i, j, "line-through")
			}
		}
		i = j
	}
	if b.clipping {
		for _, k := range out.kids {
			k.look = svgLook{fill: svgPaint{c: k.look.fill.c}}
			k.look.fill.c.R, k.look.fill.c.G, k.look.fill.c.B, k.look.fill.c.A = 0, 0, 0, 255
		}
	}
	return len(out.kids) > 0
}

// glyphs gives out the glyphs of the characters from i to j, of a span.
func (b *svgBuild) glyphs(out *svgNode, t *svgTextLayout, i, j int, buf *sfnt.Buffer) {
	// (each baseline apart: base)
	for k := i + 1; k < j; k++ {
		if a, c := &t.chars[k-1], &t.chars[k]; !c.joined && (c.y != a.y && c.angle == 0 && a.angle == 0 || (c.angle == 0) != (a.angle == 0)) {
			b.glyphs(out, t, i, k, buf)
			i = k
		}
	}
	sp := &t.spans[t.chars[i].span]
	var pa, bold path
	thick := 0.0
	for _, c := range t.chars[i:j] {
		if c.hidden {
			continue
		}
		sin, cos := math.Sincos(c.angle)
		for _, g := range c.glyphs {
			if g.ID == 0 {
				continue
			}
			m := svgMatrix{cos, sin, -sin, cos, c.x, c.y}
			if c.stretch != 1 {
				m = m.mul(svgMatrix{c.stretch, 0, 0, 1, 0, 0})
			}
			m = m.mul(svgMatrix{1, 0, 0, 1, g.X, g.Y})
			size := g.At(c.size)
			if g.Font.IsColor() {
				if k := colorNode(g, size, m, sp); k != nil {
					*b.n++
					out.kids = append(out.kids, k)
					continue
				}
			}
			o, ok := glyphOutline(buf, g.Font, g.ID)
			if !ok {
				continue
			}
			k := size / g.Font.UnitsPerEm()
			slant := 0.0
			if g.Oblique {
				slant = -obliqueSlant * k
			}
			m = m.mul(svgMatrix{k, 0, slant, k, 0, 0})
			if pa.ops == nil {
				pa.ops = make([]pathOp, 0, min(j-i, 16)*len(o.ops))
			}
			pa.addMapped(o, m.apply)
			if g.Bold {
				bold.addMapped(o, m.apply)
				thick = fakeBold(size)
			}
		}
	}
	if len(pa.ops) == 0 {
		return
	}
	k := b.node(sp.n)
	k.path, k.in = &pa, &out.box
	if c := &t.chars[i]; c.angle == 0 {
		k.base = &[2]float64{c.x, c.y}
	}
	b.look(k, sp.n, sp.d, &sp.st)
	k.marks = nil
	if len(bold.ops) > 0 && !k.look.fill.none() {
		o := b.node(sp.n)
		o.path, o.in, o.base = &bold, &out.box, k.base
		o.look.stroke, o.look.line = k.look.fill, strokeStyle{width: thick, miter: 4}
		out.kids = append(out.kids, o)
	}
	out.kids = append(out.kids, k)
}

// outlines keeps the outlines of glyphs, in font units.
var outlines struct {
	sync.Mutex
	m map[outlineKey]*path
}

type outlineKey struct {
	f *sfnt.Font
	g uint16
}

func glyphOutline(buf *sfnt.Buffer, f *font.Font, g uint16) (pa *path, ok bool) {
	sf := f.SFNT()
	if sf == nil {
		return nil, false
	}
	key := outlineKey{sf, g}
	outlines.Lock()
	pa, ok = outlines.m[key]
	outlines.Unlock()
	if ok {
		return pa, pa != nil
	}
	defer func() {
		// (web fonts are untrusted: a malformed glyph draws nothing)
		if recover() != nil {
			pa, ok = nil, false
		}
		outlines.Lock()
		if outlines.m == nil || len(outlines.m) > 1<<13 {
			outlines.m = map[outlineKey]*path{}
		}
		outlines.m[key] = pa
		outlines.Unlock()
	}()
	segs, err := sf.LoadGlyph(buf, sfnt.GlyphIndex(g), fixed.Int26_6(sf.UnitsPerEm())<<6, nil)
	if err != nil {
		return nil, false
	}
	p := glyphPath(segs, func(x, y float64) (float64, float64) { return x, y })
	return &p, true
}

// colorNode is the node of a color glyph (emoji), nil if it has none.
func colorNode(g font.Glyph, size float64, m svgMatrix, sp *svgSpan) *svgNode {
	px := min(max(size*3, 48), 160)
	cg, ok := g.Font.ColorGlyph(g.ID, px, 0, sp.st.color, g.Oblique)
	if !ok || cg.Img == nil || cg.Img.Rect.Empty() {
		return nil
	}
	k := size / px
	b := cg.Img.Rect
	r := frect{float64(cg.Off.X) * k, float64(cg.Off.Y) * k, float64(cg.Off.X+b.Dx()) * k, float64(cg.Off.Y+b.Dy()) * k}
	node := &svgNode{src: sp.n, m: m, img: image.Image(cg.Img), imgBox: r}
	if sp.st.fillOp < 1 {
		node.fx = &svgFX{opacity: sp.st.fillOp}
	}
	return node
}

// textLine gives out a line of text-decoration along the characters from i
// to j, of a span.
func (b *svgBuild) textLine(out *svgNode, t *svgTextLayout, i, j int, kind string) {
	sp := &t.spans[t.chars[i].span]
	fs := sp.st.font.style()
	face, _ := fs.Font()
	if face == nil {
		return
	}
	size := sp.st.font.size
	// (as decoration, under and decorate have them for HTML)
	thick := math.Max(1, size/10)
	ascent := face.Metrics(size).Ascent
	y := math.Max(1, math.Ceil(thick/2))
	switch kind {
	case "overline":
		y = -ascent - math.Floor(thick)
	case "line-through":
		y = -ascent/3 - thick/2
	}
	var p pen
	for ; i < j; i++ {
		c := t.chars[i]
		if c.hidden {
			continue
		}
		x0, x1 := 0.0, c.adv
		for i+1 < j && t.chars[i+1].angle == c.angle && c.angle == 0 && t.chars[i+1].y == c.y && math.Abs(t.chars[i+1].x-c.x-x1) < 1e-3 {
			i++
			x1 += t.chars[i].adv
		}
		if x1 <= x0 {
			continue
		}
		sin, cos := math.Sincos(c.angle)
		m := svgMatrix{cos, sin, -sin, cos, c.x, c.y}
		var q pen
		q.svgRect(x0, y, x1-x0, thick, 0, 0)
		p.addMapped(&q.path, m.apply)
	}
	if len(p.ops) == 0 {
		return
	}
	k := b.node(sp.n)
	k.path, k.in = &p.path, &out.box
	b.look(k, sp.n, sp.d, &sp.st)
	k.marks = nil
	out.kids = append(out.kids, k)
}

// box returns the bounding box of the characters from i to j: of their
// cells, from the font's ascent to its descent.
func (t *svgTextLayout) box(i, j int) (r frect, ok bool) {
	last := -1
	var m font.Metrics
	for _, c := range t.chars[i:j] {
		if c.joined {
			continue
		}
		if c.span != last {
			last = c.span
			m = t.spans[last].metrics()
		}
		sin, cos := math.Sincos(c.angle)
		q := svgMatrix{cos, sin, -sin, cos, c.x, c.y}.box(frect{0, -m.Ascent, c.adv, m.Descent})
		if c.hidden { // (Blink leaves them where a path would start)
			q = frect{-c.adv / 2, -m.Ascent, c.adv / 2, m.Descent}
		}
		if ok {
			q = r.union(q)
		}
		r, ok = q, true
	}
	return r, ok
}

// metrics are those of its font.
func (sp *svgSpan) metrics() (m font.Metrics) {
	f := &sp.st.font
	if face, _ := f.style().Font(); face != nil {
		m = face.Metrics(f.size)
	}
	return m
}

// layText places the characters of a <text> (SVG 2 §11.5); nil: it has
// none.
func (b *svgBuild) layText(n *html.Node, st svgState) *svgTextLayout {
	t := &svgTextLayout{}
	type place struct{ x, y, dx, dy, angle float64 }
	const hasX, hasY, hasAngle = 1, 2, 4
	places := map[int]*place{}
	set := map[int]uint8{}
	at := func(i int) *place {
		p := places[i]
		if p == nil {
			p = &place{}
			places[i] = p
		}
		return p
	}
	space := true // the character before was one: another collapses
	var walk func(n *html.Node, d *svgDecls, st svgState, up int, shift float64, track *svgTrack)
	walk = func(n *html.Node, d *svgDecls, st svgState, up int, shift float64, track *svgTrack) {
		me := len(t.spans)
		deco := d.get("text-decoration-line") + " " + d.get("text-decoration")
		t.spans = append(t.spans, svgSpan{n: n, d: d, st: st, shift: shift, up: up, from: len(t.chars), track: track, deco: deco})
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				look := st.font.style()
				tr := uni.Transform{Case: look.TextTransform, Lang: look.Lang}
				if k := len(t.chars); k > 0 {
					tr.Prev = t.chars[k-1].r
				}
				for i, r := range c.Data {
					if r == '\n' || r == '\r' || r == '\t' {
						r = ' '
					}
					if r == ' ' && !st.preserve {
						if space {
							continue
						}
						space = true
					} else {
						space = false
					}
					u := 1
					if r > 0xffff {
						u = 2
					}
					if tr.Case == uni.NoCase || r == ' ' {
						tr.Prev2, tr.Prev = tr.Prev, r
						t.chars = append(t.chars, svgChar{r: r, span: me, units: u, stretch: 1})
						continue
					}
					shown, _ := tr.Next(c.Data, i, nil)
					for _, r := range shown {
						t.chars = append(t.chars, svgChar{r: r, span: me, units: utf16.RuneLen(r), stretch: 1})
					}
				}
			case html.ElementNode:
				if c.Data != "tspan" && c.Data != "textPath" && c.Data != "a" || !svgPasses(c) {
					continue
				}
				if c.Data == "textPath" && n.Data == "textPath" {
					continue
				}
				cd := b.decls(c)
				if cd.value(c, "display") == "none" {
					continue
				}
				cst := st
				b.style(c, cd, &cst)
				ct := track
				if c.Data == "textPath" {
					if ct = b.track(c, &cst); ct == nil {
						continue
					}
				}
				walk(c, cd, cst, me, shift+b.baselineShift(c, cd, &cst), ct)
			}
		}
		t.spans[me].to = len(t.chars)
	}
	walk(n, b.decls(n), st, -1, 0, nil)
	if !st.preserve && len(t.chars) > 0 && t.chars[len(t.chars)-1].r == ' ' && space {
		t.chars = t.chars[:len(t.chars)-1]
		for i := range t.spans {
			t.spans[i].to = min(t.spans[i].to, len(t.chars))
			t.spans[i].from = min(t.spans[i].from, len(t.chars))
		}
	}
	if len(t.chars) == 0 {
		return nil
	}
	// the places the elements give their characters, inner ones last
	for i := range t.spans {
		sp := &t.spans[i]
		if sp.n.Data != "text" && sp.n.Data != "tspan" {
			continue
		}
		list := func(name string, full float64) (out []float64) {
			for _, v := range svgList(svgAttr(sp.n, name)) {
				l, ok := b.length(sp.n, &sp.st, v, full)
				if !ok {
					return nil
				}
				out = append(out, l)
			}
			return out
		}
		for k, v := range list("x", b.vw) {
			if j := sp.from + k; j < sp.to {
				at(j).x = v
				set[j] |= hasX
			}
		}
		for k, v := range list("y", b.vh) {
			if j := sp.from + k; j < sp.to {
				at(j).y = v
				set[j] |= hasY
			}
		}
		for k, v := range list("dx", b.vw) {
			if j := sp.from + k; j < sp.to {
				at(j).dx = v
			}
		}
		for k, v := range list("dy", b.vh) {
			if j := sp.from + k; j < sp.to {
				at(j).dy = v
			}
		}
		if rot := svgNumbers(svgAttr(sp.n, "rotate")); len(rot) > 0 {
			for j := sp.from; j < sp.to; j++ {
				at(j).angle = rot[min(j-sp.from, len(rot)-1)] * math.Pi / 180
				set[j] |= hasAngle
			}
		}
	}
	b.shapeText(t, st, func(i int) bool {
		p := places[i]
		return p != nil && (*p != place{} || set[i]&^hasAngle != 0)
	})
	for i := range t.chars {
		t.chars[i].natural = t.chars[i].adv
	}
	for i := range t.spans {
		b.textLength(t, &t.spans[i])
	}
	// place the characters: in their visual order within what isn't placed
	// apart
	x, y := 0.0, 0.0
	for i := 0; i < len(t.chars); {
		j := i + 1
		for j < len(t.chars) && !t.chars[j].fixed {
			j++
		}
		if p := places[i]; p != nil {
			if set[i]&hasX != 0 {
				x = p.x
				t.chars[i].first = true
			}
			if set[i]&hasY != 0 {
				y = p.y
				t.chars[i].first = true
			}
			x, y = x+p.dx, y+p.dy
		}
		order := visualOrder(t.chars[i:j], st.rtl)
		for _, k := range order {
			c := &t.chars[i+k]
			c.x, c.y = x, y
			x += c.adv
			if p := places[i+k]; p != nil && set[i+k]&hasAngle != 0 {
				c.angle = p.angle
			}
		}
		i = j
	}
	t.chars[0].first = true
	// text-anchor: the chunks shift
	for i := 0; i < len(t.chars); {
		j := i + 1
		for j < len(t.chars) && !t.chars[j].first {
			j++
		}
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, c := range t.chars[i:j] {
			if !c.joined {
				lo, hi = min(lo, c.x, c.x+c.adv), max(hi, c.x, c.x+c.adv)
			}
		}
		if lo <= hi {
			f := &t.spans[t.chars[i].span].st
			start := t.chars[i].x
			if f.rtl {
				start = lo // (visual order starts at the left)
			}
			d := start - lo
			switch a := f.font.anchor; {
			case a == 1:
				d += -(hi - lo) / 2
			case a == 2 && !f.rtl, a == 0 && f.rtl:
				d -= hi - lo
			}
			for k := i; k < j; k++ {
				t.chars[k].x += d
			}
		}
		i = j
	}
	for i := range t.chars {
		c := &t.chars[i]
		sp := &t.spans[c.span]
		if sp.track != nil {
			sp.track.place(c)
		}
		shift := sp.shift + baselineOf(&sp.st)
		if shift != 0 {
			sin, cos := 0.0, 1.0
			if sp.track != nil {
				sin, cos = math.Sincos(c.angle)
			}
			c.x, c.y = c.x-sin*shift, c.y+cos*shift
		}
	}
	return t
}

// shapeText gives the characters their glyphs and advances. fixed tells
// which characters have places of their own.
func (b *svgBuild) shapeText(t *svgTextLayout, st svgState, fixed func(i int) bool) {
	for i := range t.chars {
		t.chars[i].fixed = i == 0 || fixed(i)
	}
	for i := 0; i < len(t.chars); {
		k := t.chars[i].span
		j := i + 1
		for j < len(t.chars) && t.chars[j].span == k && !t.chars[j].fixed {
			j++
		}
		sp := &t.spans[k]
		fs := sp.st.font.style()
		face, _ := fs.Font()
		if face == nil || !(sp.st.font.size > 0) {
			i = j
			continue
		}
		run := fs.NewRun(face, sp.st.font.size)
		var sb strings.Builder
		for _, c := range t.chars[i:j] {
			sb.WriteRune(c.r)
		}
		s := sb.String()
		at := i
		for o := 0; o < len(s); {
			glyphs := run.Glyphs
			if sp.st.rtl {
				glyphs = run.GlyphsRTL
			}
			gs, n, kern, adv := glyphs(s[o:], nil)
			if n <= 0 {
				break
			}
			c := &t.chars[at]
			c.size, c.adv = sp.st.font.size, adv
			if at > i {
				t.chars[at-1].adv += kern
			}
			r, _ := utf8.DecodeRuneInString(s[o:])
			if !unicode.IsSpace(r) {
				c.glyphs = gs
			}
			m := utf8.RuneCountInString(s[o : o+n])
			for q := 1; q < m && at+q < j; q++ {
				t.chars[at+q].joined = true
			}
			at += m
			o += n
		}
		i = j
	}
}

// visualOrder returns the order in which characters show from left to
// right.
func visualOrder(cs []svgChar, rtl bool) []int {
	out := make([]int, len(cs))
	for i := range out {
		out[i] = i
	}
	base := uint8(0)
	if rtl {
		base = 1
	}
	some := rtl
	for _, c := range cs {
		some = some || c.r >= 0x590 && isRTL(c.r)
	}
	if !some {
		return out
	}
	// strong characters and numbers have levels, others between two of the
	// same have theirs
	level := make([]uint8, len(cs))
	last, from := base, 0
	for i, c := range cs {
		p, _ := bidi.LookupRune(c.r)
		l := base
		switch p.Class() {
		case bidi.L:
			if l = 0; rtl {
				l = 2
			}
		case bidi.R, bidi.AL:
			l = 1
		case bidi.EN, bidi.AN:
			if l = 0; last == 1 || rtl {
				l = 2
			}
		default:
			if !c.joined && p.Class() != bidi.NSM {
				continue
			}
			l = last
		}
		for k := from; k < i; k++ {
			if level[k] = base; l == last {
				level[k] = l
			}
		}
		level[i], last, from = l, l, i+1
	}
	for k := from; k < len(cs); k++ {
		level[k] = base
	}
	for l := uint8(2); l >= 1; l-- {
		for i := 0; i < len(out); i++ {
			if level[out[i]] < l {
				continue
			}
			j := i
			for j < len(out) && level[out[j]] >= l {
				j++
			}
			for a, z := i, j-1; a < z; a, z = a+1, z-1 {
				out[a], out[z] = out[z], out[a]
			}
			i = j
		}
	}
	return out
}

func isRTL(r rune) bool {
	p, _ := bidi.LookupRune(r)
	return p.Class() == bidi.R || p.Class() == bidi.AL
}

// textLength fits the characters of a span into its textLength.
func (b *svgBuild) textLength(t *svgTextLayout, sp *svgSpan) {
	v := svgAttr(sp.n, "textLength")
	if v == "" || sp.to <= sp.from {
		return
	}
	want, ok := b.length(sp.n, &sp.st, v, b.vw)
	if !ok || want < 0 {
		return
	}
	sum, n := 0.0, 0
	last := -1
	for i := sp.from; i < sp.to; i++ {
		if !t.chars[i].joined {
			sum += t.chars[i].adv
			n++
			last = i
		}
	}
	if svgAttr(sp.n, "lengthAdjust") == "spacingAndGlyphs" {
		if sum > 0 {
			for i := sp.from; i < sp.to; i++ {
				t.chars[i].adv *= want / sum
				t.chars[i].stretch *= want / sum
			}
		}
		return
	}
	if n > 1 {
		for i := sp.from; i < sp.to; i++ {
			if !t.chars[i].joined && i != last {
				t.chars[i].adv += (want - sum) / float64(n-1)
			}
		}
	}
}

// baselineOf returns how far down text goes for its dominant-baseline to
// be where the alphabetic one would.
func baselineOf(st *svgState) float64 {
	v := st.font.baseline
	switch v {
	case "", "auto", "alphabetic", "use-script", "no-change", "reset-size":
		return 0
	}
	face, _ := st.font.style().Font()
	if face == nil {
		return 0
	}
	m := face.Metrics(st.font.size)
	return baselineAt(v, m)
}

func baselineAt(v string, m font.Metrics) float64 {
	switch v {
	case "middle":
		return m.XHeight / 2
	case "central":
		return (m.Ascent - m.Descent) / 2
	case "hanging":
		return m.Ascent * 8 / 10
	case "mathematical":
		return m.Ascent / 2
	case "text-before-edge", "before-edge", "text-top":
		return m.Ascent
	case "text-after-edge", "after-edge", "ideographic", "text-bottom":
		return -m.Descent
	}
	return 0
}

// baselineShift returns how far down an element of a text shifts.
func (b *svgBuild) baselineShift(n *html.Node, d *svgDecls, st *svgState) float64 {
	shift := 0.0
	switch v := d.get("baseline-shift"); v {
	case "", "baseline":
	case "sub", "super":
		if face, _ := st.font.style().Font(); face != nil {
			m := face.Metrics(st.font.size)
			if shift = (m.Ascent + m.Descent) / 2; v == "super" {
				shift = -shift
			}
		}
	default:
		if l, ok := b.length(n, st, v, st.font.size); ok {
			shift = -l
		}
	}
	if v := d.get("alignment-baseline"); v != "" && v != "auto" && v != "baseline" && v != "alphabetic" {
		if face, _ := st.font.style().Font(); face != nil {
			shift += baselineAt(v, face.Metrics(st.font.size)) - baselineOf(st)
		}
	}
	return shift
}

// track resolves the path of a <textPath>, nil if it has none.
func (b *svgBuild) track(n *html.Node, st *svgState) *svgTrack {
	var pa *path
	if v := svgAttr(n, "path"); v != "" {
		p := parsePathData(v)
		pa = &p
	} else {
		id, ok := strings.CutPrefix(svgHref(n), "#")
		if !ok {
			return nil
		}
		e := b.byID(id)
		if e == nil {
			return nil
		}
		d := b.decls(e)
		if pa = b.shape(e, d, st); pa == nil {
			return nil
		}
		k := &svgNode{src: e, path: pa}
		if m := b.transform(k, e, d); m != svgIdentity {
			q := pa.mapped(m.apply)
			pa = &q
		}
	}
	t := &svgTrack{m: pa.measure()}
	t.length = t.m.length()
	if t.length == 0 {
		return nil
	}
	v := strings.TrimSpace(svgAttr(n, "startOffset"))
	full := t.length
	if v != "" {
		t.start, _ = b.length(n, st, v, full)
		if l, ok := svgNumber(svgAttr(n, "pathLength")); ok && l > 0 && !strings.HasSuffix(v, "%") {
			t.start *= full / l
		}
	}
	return t
}

// place moves a character from the line onto the path, at its middle.
func (t *svgTrack) place(c *svgChar) {
	at := t.start + c.x + c.adv/2
	if at < 0 || at > t.length {
		c.hidden = true
		return
	}
	x, y, angle := t.m.at(at)
	sin, cos := math.Sincos(angle)
	c.angle += angle
	c.x, c.y = x-cos*c.adv/2-sin*c.y, y-sin*c.adv/2+cos*c.y
}
