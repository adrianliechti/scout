package layout

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout/font"
)

// Markers of list items (css-lists-3 §3): an inline box at the start of the
// item's content for an inside marker, painting data for an outside one. The
// bullets are drawn, in the sizes and at the places of Chrome's
// (ListMarker::RelativeSymbolMarkerRect, InlineMarginsForInside,
// InlineMarginsForOutside).

// Marker is what the marker of a list item paints.
type Marker struct {
	Text    string  // with its suffix, in visual order; "" for a bullet
	X, Y    float64 // document position of the text's baseline start
	Font    *font.Font
	Oblique bool
	Size    float64
	Bullet  rune   // a drawn bullet ('•', '◦', '▪', '▸' or '▾'), 0 for text
	Image   bool   // the item's list-style-image
	BulletR Rect   // where the bullet or image is
	Style   *Style // the marker's own
	// Vertical: the item's lines are vertical; X is the first line's
	// baseline and Y where the marker's text starts above it
	Vertical bool
}

// marker adds a list item's marker.
func (bd *builder) marker(b *Box, n *html.Node, st *Style) {
	m := bd.markerSource(n, st)
	b.mkText, b.mkStyle = m.text, m.st
	img, bullet := markerLook(st, m.st)
	if m.st != nil && m.st.Display == DisplayNone || m.text == "" && !img {
		return
	}
	if st.ListStylePosition == ListInside {
		ib := &Box{Node: n, Style: insideMarkerStyle(st, m.st), Pseudo: "marker", kind: kInline, inlineLevel: true}
		switch {
		case img:
			ib.add(&Box{Style: anonymousStyle(ib.Style, kReplaced), kind: kReplaced, inlineLevel: true, anonymous: true})
		case bullet != 0:
			ib.Marker = &Marker{Bullet: bullet, Style: ib.Style}
		default:
			ib.add(&Box{Style: ib.Style, kind: kText, inlineLevel: true, text: &textData{generated: m.text}})
		}
		b.add(ib)
		return
	}
	b.Marker = &Marker{Text: m.text, Image: img, Bullet: bullet, Style: markerStyle(st, m.st)}
	if img || bullet != 0 {
		b.Marker.Text = ""
	} else if st.RTL {
		b.Marker.Text = visualText(m.text)
	}
}

// markerSource returns what a list item's marker is made from: the
// content of its ::marker, else its list-style-type's text, which counts
// the item in its list (ordinal). An item counts once per layout: a
// reuse check that built nothing leaves the source for marker.
func (bd *builder) markerSource(n *html.Node, st *Style) markerSrc {
	if m, ok := bd.pending[n]; ok {
		delete(bd.pending, n)
		return m
	}
	text := markerText(st.ListStyleType, bd.ordinal(n))
	var ms *Style
	if bd.ps != nil {
		if ms = bd.ps.PseudoStyle(n, "marker"); ms != nil && ms.Content != "" {
			text = ms.Content
		}
	}
	return markerSrc{text, ms}
}

func markerText(typ string, ordinal int) string {
	if strings.HasPrefix(typ, "\"") || strings.HasPrefix(typ, "'") {
		return strings.Trim(typ, "\"'")
	}
	text := CounterText(typ, ordinal)
	if text == "" || bulletOf(typ) != 0 {
		return text
	}
	return text + counterSuffix(typ)
}

// counterSuffix returns what follows the number in a list item's marker.
func counterSuffix(style string) string {
	switch {
	case style == "cjk-decimal", strings.HasPrefix(style, "hiragana"), strings.HasPrefix(style, "katakana"):
		return "、"
	}
	return ". "
}

// markerLook returns whether the marker of an item is its image, else the
// bullet it is drawn as: 0 for text.
func markerLook(st, ms *Style) (img bool, bullet rune) {
	switch {
	case ms != nil && ms.Content != "":
		return false, 0
	case st.ListStyleSize[0] > 0 && st.ListStyleSize[1] > 0:
		return true, 0
	}
	return false, bulletOf(st.ListStyleType)
}

// sameMarker reports whether two styles of an item's ::marker (nil: no
// rules set any) give it the same content.
func sameMarker(a, b *Style) bool {
	content := func(s *Style) (string, bool) {
		if s == nil {
			return "", true
		}
		return s.Content, s.Display != DisplayNone
	}
	at, as := content(a)
	bt, bs := content(b)
	return at == bt && as == bs
}

func bulletOf(typ string) rune {
	switch typ {
	case "disc", "":
		return '•'
	case "circle":
		return '◦'
	case "square":
		return '▪'
	case "disclosure-closed":
		return '▸'
	case "disclosure-open":
		return '▾'
	}
	return 0
}

// markerStyle returns the style of the marker of an item with the style
// item: what ::marker inherits and sets (ms, nil when no rule matches it),
// and Chrome's UA rule for it.
func markerStyle(item, ms *Style) *Style {
	base := item
	if ms != nil {
		base = ms
	}
	st := Inherit(base)
	st.TextIndent, st.WhiteSpace = Length{}, WhiteSpacePre
	if ms == nil {
		st.TextTransform = uni.NoCase
	}
	st.Zoom = item.Zoom
	st.ListStyleType, st.ListStylePosition = item.ListStyleType, item.ListStylePosition
	st.ListStyleImage, st.ListStyleSize = item.ListStyleImage, item.ListStyleSize
	return st
}

// markerGap is the space between an image and the item's content.
const markerGap = 7

// insideMarkerStyle is markerStyle for the inline box of an inside marker;
// that of a bullet is as wide as it by its padding.
func insideMarkerStyle(item, ms *Style) *Style {
	st := markerStyle(item, ms)
	img, bullet := markerLook(item, ms)
	if !img && bullet == 0 {
		return st
	}
	start, end := Left, Right
	if st.WritingMode.Vertical() {
		start, end = Top, Bottom
		if st.WritingMode == SidewaysLR {
			start, end = end, start
		}
	}
	if st.RTL {
		start, end = end, start
	}
	if img {
		st.Margin[end] = Px(markerGap)
		st.ContentImage = st.ListStyleImage
		w, h := st.ListStyleSize[0], st.ListStyleSize[1]
		st.HasNatural, st.NaturalW, st.NaturalH, st.NaturalRatio = true, w, h, w/h
		return st
	}
	w, _ := bulletBox(st, bullet)
	st.Padding[start] = Px(w)
	if disclosure(bullet) {
		st.Margin[end] = Px(0.4 * st.FontSize)
	} else {
		st.Margin[start], st.Margin[end] = Px(-1), Px(st.FontSize)
	}
	return st
}

func disclosure(bullet rune) bool { return bullet == '▸' || bullet == '▾' }

// bulletBox returns the inline size of the marker box of a bullet, and
// where it is drawn: relative to the start of the box and the top of the
// font's ascent, X along the line and Y across it.
func bulletBox(st *Style, bullet rune) (w float64, r Rect) {
	f, _ := st.Font()
	ascent := f.Metrics(st.FontSize).Ascent
	if disclosure(bullet) {
		d := 0.66 * st.FontSize
		return d, Rect{0, ascent - d, d, d}
	}
	a := int(ascent)
	d := float64((a*2/3 + 1) / 2)
	return d + 2, Rect{1, float64(3 * (a - a*2/3) / 2), d, d}
}

// placeInsideMarker positions the bullet of an inside marker, in the
// fragment of its box.
func (b *Box) placeInsideMarker() {
	if len(b.Frags) == 0 {
		return
	}
	f, mk, st := b.Frags[0].Rect, b.Marker, b.Style
	_, r := bulletBox(st, mk.Bullet)
	if st.WritingMode.Vertical() {
		x, y := f.X+f.W-r.Y-r.H, f.Y+r.X
		if st.WritingMode == SidewaysLR {
			x = f.X + r.Y
		}
		if st.RTL != (st.WritingMode == SidewaysLR) {
			y = f.Y + f.H - r.X - r.W
		}
		mk.BulletR = Rect{x, y, r.H, r.W}
		return
	}
	mk.BulletR = Rect{f.X + r.X, f.Y + r.Y, r.W, r.H}
	if st.RTL {
		mk.BulletR.X = f.X + f.W - r.X - r.W
	}
}

// markerAscent returns how far the line of an item's outside marker reaches
// above the baseline: the first line of the item makes room for it.
func (lc *lctx) markerAscent(b *Box) float64 {
	a, _ := lc.metrics(b.Marker.Style).leading()
	if b.Marker.Image {
		a = max(a, b.Marker.Style.ListStyleSize[1])
	}
	return a
}

// markerRoom makes room for the outside marker of an item whose content is
// laid out, contentH high, and returns the new content height: the marker
// pushes down content whose first baseline is too high for it, and gives an
// item without a line one (its inline content's first line has room already:
// finishLine).
func (lc *lctx) markerRoom(b *Box, contentH float64) float64 {
	if len(b.Lines) > 0 {
		return contentH
	}
	top := b.Border[Top] + b.Padding[Top]
	asc := lc.markerAscent(b)
	empty := true
	for i, ch := range b.Children {
		if ch.IsInline() || !ch.inFlow() {
			continue
		}
		empty = false
		bl, ok := firstBaseline(ch)
		if !ok {
			continue
		}
		push := asc - bl
		if push <= 0 {
			return contentH
		}
		for _, x := range b.Children[i:] {
			if !x.IsInline() {
				x.y += push
				x.static.y += push
			}
		}
		b.baseline += push
		b.firstBL += push
		return contentH + push
	}
	m := lc.metrics(b.Marker.Style)
	_, desc := m.leading()
	if empty {
		a, d := lc.metrics(b.Style).leading()
		asc, desc = max(asc, a), d
	}
	b.baseline, b.hasBaseline = top+asc, true
	return max(contentH, asc+desc)
}

// placeMarker positions a list item's outside marker before its first
// line; (ox, oy) is the item's border-box origin.
func (lc *lctx) placeMarker(b *Box, ox, oy float64) {
	mk := b.Marker
	st := mk.Style
	m := lc.metrics(st)
	mk.Font, mk.Oblique, mk.Size = m.f, m.oblique, m.size
	// where the bullet or text starts before the content (margin is the
	// marker box's at its start, of which the end is at the content's edge)
	var r Rect
	size, before := 0.0, 0.0
	switch {
	case mk.Image:
		w, h := st.ListStyleSize[0], st.ListStyleSize[1]
		size, r = w, Rect{0, m.asc - h, w, h}
		before = size + markerGap
	case mk.Bullet == 0:
		size = lc.measureText(mk.Text, st)
		before = size
	case disclosure(mk.Bullet):
		size, r = bulletBox(st, mk.Bullet)
		before = size + markerGap + 1
	default:
		size, r = bulletBox(st, mk.Bullet)
		before = float64(int(m.asc)*2/3) + markerGap + 1
	}
	mk.Vertical = b.Style.WritingMode.Vertical()
	in0, in1 := b.Border[Left]+b.Padding[Left], b.Border[Right]+b.Padding[Right]
	if mk.Vertical {
		// before the first line, at its inline start: above it, on its
		// (central) baseline
		bx, ok := firstLineBaselineX(b)
		if !ok {
			bx = b.W / 2
		}
		mk.X = ox + bx
		mk.Y = oy + b.Border[Top] + b.Padding[Top] - before
		if b.Style.RTL != (b.Style.WritingMode == SidewaysLR) {
			mk.Y = oy + b.H - b.Border[Bottom] - b.Padding[Bottom] + before - size
			r.X = size - r.X - r.W
		}
		if mk.Image || mk.Bullet != 0 {
			over := (m.asc + m.desc) / 2 // the line's over edge
			x := mk.X + over - r.Y - r.H
			if b.Style.WritingMode == SidewaysLR {
				x = mk.X - m.asc + r.Y
			} else if !st.CentralBaseline() {
				x = mk.X + m.asc - r.Y - r.H
			}
			mk.BulletR = Rect{x, mk.Y + r.X, r.H, r.W}
		}
		return
	}
	bl, ok := firstBaseline(b)
	if !ok {
		a, _ := m.leading()
		bl = b.Border[Top] + b.Padding[Top] + a
	}
	mk.X = ox + in0 - before
	if b.Style.RTL {
		mk.X = ox + b.W - in1 + before - size
		r.X = size - r.X - r.W
	}
	mk.Y = oy + bl
	mk.BulletR = Rect{}
	if mk.Image || mk.Bullet != 0 {
		mk.BulletR = Rect{mk.X + r.X, mk.Y - m.asc + r.Y, r.W, r.H}
	}
}

// visualText returns a text of a right-to-left line in visual order, its
// brackets mirrored.
func visualText(s string) string {
	rs := []rune(s)
	levels := bidiLevels(rs, 1)
	out := make([]rune, 0, len(rs))
	for _, i := range visualOrder(levels) {
		r := rs[i]
		if levels[i]&1 == 1 {
			if k := strings.IndexRune("()[]{}<>", r); k >= 0 {
				r = rune("()[]{}<>"[k^1])
			}
		}
		out = append(out, r)
	}
	return string(out)
}
