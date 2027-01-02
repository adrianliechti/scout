package paint

import (
	"image"
	"image/color"
	"math"
	"strings"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// radii are corner radii in device pixels: top-left, top-right,
// bottom-right, bottom-left, each horizontal and vertical.
type radii [4][2]float64

func (r *radii) zero() bool {
	for _, c := range r {
		if c[0] > 0 && c[1] > 0 {
			return false
		}
	}
	return true
}

// shrink returns the radii of an inner edge inset by t, rt, b, l.
func (r radii) shrink(t, rt, b, l float64) radii {
	sub := func(v, d float64) float64 { return math.Max(0, v-d) }
	return radii{
		{sub(r[0][0], l), sub(r[0][1], t)},
		{sub(r[1][0], rt), sub(r[1][1], t)},
		{sub(r[2][0], rt), sub(r[2][1], b)},
		{sub(r[3][0], l), sub(r[3][1], b)},
	}
}

// sides are the edges a fragment of an inline box has (in the order of
// layout.Top and so on): the first has its start edge, the last its end.
type sides [4]bool

var allSides = sides{true, true, true, true}

// fragSides returns the edges of a fragment of an inline box.
func fragSides(st *layout.Style, f *layout.Frag) sides {
	has := allSides
	start, end := layout.Left, layout.Right
	if st.WritingMode.Vertical() {
		start, end = layout.Top, layout.Bottom
	}
	if st.RTL {
		start, end = end, start
	}
	has[start], has[end] = f.First, f.Last
	return has
}

// boxRadii resolves a style's border radii for a border box of w×h CSS
// px, scaled down where they overlap (CSS Backgrounds §5.5), in device
// pixels; inline fragments lose the corners of a missing edge.
func (p *painter) boxRadii(st *layout.Style, w, h float64, has sides) radii {
	var r radii
	any := false
	for i, c := range st.Radius {
		rx, ry := res(c.X, w), res(c.Y, h)
		if c.Y.Px == 0 && c.Y.Pct == 0 && c.Y.Calc == nil {
			ry = res(c.X, h) // a single value
		}
		if rx <= 0 || ry <= 0 {
			continue
		}
		r[i] = [2]float64{rx, ry}
		any = true
	}
	if !any {
		return r
	}
	for i, s := range [...]int{layout.Left, layout.Right, layout.Right, layout.Left} {
		if !has[s] || i < 2 && !has[layout.Top] || i > 1 && !has[layout.Bottom] {
			r[i] = [2]float64{}
		}
	}
	f := 1.0
	ratio := func(l, s float64) {
		if s > 0 && l/s < f {
			f = l / s
		}
	}
	ratio(w, r[0][0]+r[1][0])
	ratio(w, r[3][0]+r[2][0])
	ratio(h, r[0][1]+r[3][1])
	ratio(h, r[1][1]+r[2][1])
	for i := range r {
		r[i][0] *= f * p.s
		r[i][1] *= f * p.s
	}
	return r
}

// decorations paints a box's (or inline fragment's) background and
// borders; bg false paints only the borders (the background went to the
// canvas).
//
// f is the index of the fragment of an inline box, or -1.
func (p *painter) decorations(dst *image.RGBA, b *layout.Box, r layout.Rect, f int, bg bool) {
	st := b.Style
	if r.W <= 0 && r.H <= 0 {
		return
	}
	if b.TablePart() {
		bg = false // (partBackgrounds)
	}
	border := HasBorder(b)
	hasShadow := len(st.BoxShadow) > 0
	if !border && (!bg || !hasBackground(st)) && !hasShadow {
		return
	}
	native := nativeControl(b)
	if native && selfPainted(b.Node) {
		return // the native control is all the replaced content
	}
	o := p.frect(b, r)
	// snap the border box to device pixels
	sr := o.snap()
	o = frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)}
	if len(st.MaskLayers) > 0 && !p.masking && b.MasksDecorations() {
		p.maskedDecorations(dst, b, r, sr, f, bg)
		return
	}
	has := allSides
	if f >= 0 {
		has = fragSides(st, &b.Frags[f])
	}
	rad := p.boxRadii(st, r.W, r.H, has)
	bw := p.borderWidths(b, has)
	if native {
		for i := range bw {
			if bw[i] > 0 {
				bw[i] = math.Max(1, math.Round(p.s))
			}
		}
		if rad.zero() {
			rv := 2 * p.s
			rad = radii{{rv, rv}, {rv, rv}, {rv, rv}, {rv, rv}}
		}
	}
	if hasShadow {
		p.boxShadows(dst, b, o, rad, bw, false)
	}
	var own color.NRGBA
	filled := false
	if native && bg {
		own, filled = nativeFill(b)
	}
	if filled {
		p.fillRounded(dst, o, rad, p.col(own))
	} else if bg && hasBackground(st) {
		p.background(dst, b, p.bgArea(b, o, rad, bw, f))
	}
	if hasShadow {
		p.boxShadows(dst, b, o, rad, bw, true)
	}
	if border {
		if lg := p.legend; lg != nil {
			outside(dst, lg.gap, func(dst *image.RGBA) { p.borders(dst, b, o, rad, bw, native) })
		} else {
			p.borders(dst, b, o, rad, bw, native)
		}
	}
}

// legendPaint is what the decorations of a fieldset with a rendered
// legend, or of a table with a caption, paint differently: its border not
// in gap (device pixels), its image layers in the box less the inset (in).
type legendPaint struct {
	gap image.Rectangle
	in  layout.Rect
}

// legendDecorations paints the decorations of a fieldset's box r with a
// rendered legend, as Chrome does: its background, shadows and border
// in r less inset, its border not behind gap (layout.Box.LegendGap).
func (p *painter) legendDecorations(dst *image.RGBA, b *layout.Box, r layout.Rect, inset [4]float64, gap layout.Rect, bg bool) {
	cr := layout.Rect{X: r.X + inset[layout.Left], Y: r.Y + inset[layout.Top],
		W: math.Max(0, r.W-inset[layout.Left]-inset[layout.Right]), H: math.Max(0, r.H-inset[layout.Top]-inset[layout.Bottom])}
	p.legend = &legendPaint{gap: p.boxRect(b, gap), in: cr}
	defer func() { p.legend = nil }()
	p.decorations(dst, b, cr, -1, bg)
}

// outside calls paint with the parts of dst outside the rectangle gap.
func outside(dst *image.RGBA, gap image.Rectangle, paint func(dst *image.RGBA)) {
	d := dst.Bounds()
	g := gap.Intersect(d)
	if g.Empty() {
		paint(dst)
		return
	}
	for _, r := range [...]image.Rectangle{
		image.Rect(d.Min.X, d.Min.Y, g.Min.X, d.Max.Y), // left of it
		image.Rect(g.Max.X, d.Min.Y, d.Max.X, d.Max.Y), // right of it
		image.Rect(g.Min.X, d.Min.Y, g.Max.X, g.Min.Y), // above it
		image.Rect(g.Min.X, g.Max.Y, g.Max.X, d.Max.Y), // below it
	} {
		if !r.Empty() {
			paint(dst.SubImage(r).(*image.RGBA))
		}
	}
}

// borderWidths returns the used border widths in device pixels, snapped
// like Chrome (at least one device pixel when non-zero).
func (p *painter) borderWidths(b *layout.Box, has sides) [4]float64 {
	var w [4]float64
	for i := range 4 {
		v := b.Border[i]
		if v <= 0 || !has[i] || b.Style.BorderSt[i] <= layout.BorderHidden {
			continue
		}
		d := math.Floor(v * p.s)
		if d < 1 {
			d = 1
		}
		w[i] = d
	}
	return w
}

// nativeControl reports whether a box is a form control painted in
// Chrome's native look (its UA border drawn as a 1px gray line with a
// small radius) rather than by its CSS (layout.Style.NativeAppearance).
func nativeControl(b *layout.Box) bool {
	n := b.Node
	return b.Style.NativeAppearance && n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data != "iframe" &&
		!strings.HasPrefix(b.Pseudo, "-webkit-") // (partLook)
}

// nativeBorder returns the color of a native control's border: Chrome's
// gray, which in the dark color scheme is lighter for text fields and
// menu lists and the button face's for buttons.
func nativeBorder(b *layout.Box) color.NRGBA {
	if nativeButton(b.Node) {
		return controls(b.Style).button
	}
	return controls(b.Style).border
}

// nativeButton reports whether a native control looks like a button.
func nativeButton(n *html.Node) bool {
	switch n.Data {
	case "button":
		return true
	case "input":
		t, _ := attr(n, "type")
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "button", "submit", "reset", "color", "file", "image":
			return true
		}
	}
	return false
}

// nativeFill returns the color the native look of a control fills its box
// with, and false when that is its background.
func nativeFill(b *layout.Box) (color.NRGBA, bool) {
	cc := controls(b.Style)
	switch {
	case b.Node.Data == "select":
		// (whatever the background-color of a menu list)
		return cc.fill, b.IsReplaced()
	case nativeButton(b.Node):
		return cc.buttonFace, true
	}
	return cc.fill, b.Style.Control.State&layout.ControlDisabled != 0
}

// selfPainted reports whether a native control draws its whole look in
// its content box (checkboxes, sliders, progress bars), so that its CSS
// background and border are not painted.
func selfPainted(n *html.Node) bool {
	if n == nil || n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "progress", "meter":
		return true
	case "input":
		t, _ := attr(n, "type")
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "checkbox", "radio", "range":
			return true
		}
	}
	return false
}

// background paints background-color and background-image layers.
func (p *painter) background(dst *image.RGBA, b *layout.Box, bg *bgArea) {
	st := b.Style
	for _, l := range st.BgLayers {
		if l.Blend != layout.BlendNormal {
			p.blendedBackground(dst, b, bg)
			return
		}
	}
	p.backgroundColor(dst, b, bg)
	p.imageLayers(dst, b, st.BgLayers, bg, nil)
}

func (p *painter) backgroundColor(dst *image.RGBA, b *layout.Box, bg *bgArea) {
	c, clip := b.Style.BgColor, b.Style.BgClip
	if c.A == 0 {
		return
	}
	if clip >= layout.AreaText {
		p.clippedTo(dst, b, clip, bg, layout.BlendNormal, func(dst *image.RGBA) { p.fillRounded(dst, bg.o, bg.rad, p.col(c)) })
		return
	}
	area, ar := bg.clip(clip)
	p.fillRounded(dst, area, ar, p.col(c))
}

// blendedBackground paints a background whose image layers blend
// (background-blend-mode) with those and the color below them: into a
// layer of their own, an isolated group (Compositing and Blending 1
// §6.2), drawn at the group opacity.
func (p *painter) blendedBackground(dst *image.RGBA, b *layout.Box, bg *bgArea) {
	r := bg.o.snap().Inset(-1).Intersect(dst.Bounds())
	if r.Empty() {
		return
	}
	layer := image.NewRGBA(r)
	a := p.alpha
	p.alpha = 1
	p.backgroundColor(layer, b, bg)
	p.imageLayers(layer, b, b.Style.BgLayers, bg, nil)
	p.alpha = a
	composite(dst, r, layer, a, nil, layout.BlendNormal)
}

// bgArea is where the background of a box or of a fragment of an inline
// box paints, in device pixels: the border box o with its radii, border and
// padding, and the border box its images are positioned in (at, with its
// border and padding), which is that of all fragments in a row for an inline
// box (box-decoration-break: slice).
type bgArea struct {
	o       frect
	rad     radii
	bw, pad [4]float64
	at      frect
	atBw    [4]float64
	atPad   [4]float64
	masks   [2]*image.Alpha // of AreaText and AreaBorderLines
}

// bgArea returns where the background of box b paints: of its fragment f,
// unless that is negative, whose border box is o.
func (p *painter) bgArea(b *layout.Box, o frect, rad radii, bw [4]float64, f int) *bgArea {
	a := &bgArea{o: o, rad: rad, bw: bw, at: o, atBw: bw}
	for i := range 4 {
		a.pad[i] = b.Padding[i] * p.s
	}
	a.atPad = a.pad
	if f < 0 || len(b.Frags) == 1 {
		return a
	}
	has := fragSides(b.Style, &b.Frags[f])
	for i := range 4 {
		if !has[i] {
			a.pad[i] = 0
		}
	}
	a.atBw = p.borderWidths(b, allSides)
	before, all := 0.0, 0.0
	vertical := b.Style.WritingMode.Vertical()
	for i := range b.Frags {
		l := b.Frags[i].W
		if vertical {
			l = b.Frags[i].H
		}
		all += l * p.s
		if i < f != b.Style.RTL && i != f {
			before += l * p.s
		}
	}
	if vertical {
		a.at.y0 -= before
		a.at.y1 = a.at.y0 + all
	} else {
		a.at.x0 -= before
		a.at.x1 = a.at.x0 + all
	}
	return a
}

// position returns the area images are positioned in.
func (a *bgArea) position(which uint8) frect {
	return boxArea(a.at, a.atBw, a.atPad, which)
}

// clip returns the border, padding or content box with its radii.
func (a *bgArea) clip(which uint8) (frect, radii) {
	in := boxArea(a.o, a.bw, a.pad, which)
	return in, a.rad.shrink(in.y0-a.o.y0, a.o.x1-in.x1, a.o.y1-in.y1, in.x0-a.o.x0)
}

func boxArea(o frect, bw, pad [4]float64, which uint8) frect {
	switch which {
	case layout.AreaPadding:
		return o.inset(bw[0], bw[1], bw[2], bw[3])
	case layout.AreaContent:
		return o.inset(bw[0]+pad[0], bw[1]+pad[1], bw[2]+pad[2], bw[3]+pad[3])
	}
	return o
}

// clippedTo paints a background that shows in the glyphs of the box's text,
// or where its borders are (background-clip: text, border-area).
func (p *painter) clippedTo(dst *image.RGBA, b *layout.Box, clip uint8, bg *bgArea, blend layout.BlendMode, paint func(dst *image.RGBA)) {
	r := bg.o.snap().Intersect(dst.Bounds())
	if r.Empty() {
		return
	}
	var m *image.Alpha
	for i, k := range [...]uint8{layout.AreaText, layout.AreaBorderLines} {
		if clip != k && clip != layout.AreaTextAndLines {
			continue
		}
		if bg.masks[i] == nil || bg.masks[i].Rect != r {
			bg.masks[i] = p.clipMask(b, k, bg, r)
		}
		if m == nil {
			m = bg.masks[i]
			continue
		}
		both := image.NewAlpha(r)
		for j, v := range bg.masks[i].Pix {
			both.Pix[j] = max(v, m.Pix[j])
		}
		m = both
	}
	layer := image.NewRGBA(r)
	a := p.alpha
	p.alpha = 1
	paint(layer)
	p.alpha = a
	composite(dst, r, layer, a, m, blend)
}

// clipMask draws the glyphs of a box's text, or its borders, in black.
func (p *painter) clipMask(b *layout.Box, clip uint8, bg *bgArea, r image.Rectangle) *image.Alpha {
	im := image.NewRGBA(r)
	black := color.NRGBA{A: 255}
	a, clipping := p.alpha, p.clipping
	p.alpha, p.clipping = 1, true
	if clip == layout.AreaText {
		b.FlowText(func(t *layout.Box, i int) {
			it := layout.DisplayItem{Kind: layout.ItemText, Box: t, Frag: i}
			if t.Style.Visibility == layout.Visible && p.visible(t, p.extent(&it), im) {
				p.text(im, t, &t.Frags[i], &black)
			}
		})
	} else {
		st := *b.Style
		st.BorderCol = [4]color.NRGBA{black, black, black, black}
		cp := *b
		cp.Style = &st
		p.borders(im, &cp, bg.o, bg.rad, bg.bw, false)
	}
	p.alpha, p.clipping = a, clipping
	m := image.NewAlpha(r)
	for i := range m.Pix {
		m.Pix[i] = im.Pix[4*i+3]
	}
	return m
}

// maskedDecorations paints a box that shows nothing but its decorations
// (layout.Box.MasksDecorations) through its mask-image layers: into a layer
// of its border box (the mask clips what is outside), whose alpha the mask
// scales. Other boxes are masked as effect groups (popEffect).
func (p *painter) maskedDecorations(dst *image.RGBA, b *layout.Box, r layout.Rect, sr image.Rectangle, f int, bg bool) {
	ar := sr.Intersect(dst.Bounds())
	if ar.Empty() {
		return
	}
	layer := image.NewRGBA(ar)
	p.masking = true
	p.decorations(layer, b, r, f, bg)
	p.masking = false
	a := p.alpha
	p.alpha = 1
	mulAlpha(layer, p.maskOf(ar, b.Style.MaskLayers, func(m *image.RGBA, ls []layout.BackgroundLayer) {
		p.maskImages(m, b, ls, r, f)
	}))
	p.alpha = a
	draw.Draw(dst, ar, layer, ar.Min, draw.Over)
}

// layerSize resolves background-size or mask-size in device pixels. An
// SVG's viewBox gives it a ratio, but its rendering bounds are not its
// natural dimensions. With only a ratio, auto fits as contain does.
func (p *painter) layerSize(l *layout.BackgroundLayer, img image.Image, pos frect) (w, h float64) {
	var ratio float64
	if svg, ok := img.(*SVG); ok {
		w, h, ratio = svg.NaturalSize()
		// A viewBox that stretches to its viewport imposes no ratio
		// on a background whose dimensions are missing.
		if (w == 0 || h == 0) && svg.preserveAspectRatio(svg.Root) == "none" {
			ratio = 0
		}
	} else if img != nil {
		w, h = float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
		ratio = w / h
	}
	if l.SizeKind == layout.SizeCover || l.SizeKind == layout.SizeContain || l.SizeKind == layout.SizeAuto && w == 0 && h == 0 {
		if ratio == 0 {
			return pos.w(), pos.h()
		}
		if (pos.w() > pos.h()*ratio) == (l.SizeKind == layout.SizeCover) {
			return pos.w(), pos.w() / ratio
		}
		return pos.h() * ratio, pos.h()
	}
	scale := p.s
	if l.Density > 0 {
		scale /= l.Density
	}
	w, h = w*scale, h*scale
	// One specified side sizes its auto counterpart from the ratio,
	// else that side keeps its natural dimension or fills the area.
	autoW := l.SizeKind == layout.SizeAuto || l.W.IsAuto()
	autoH := l.SizeKind == layout.SizeAuto || l.H.IsAuto()
	if !autoW {
		w = res(l.W, pos.w()/p.s) * p.s
	}
	if !autoH {
		h = res(l.H, pos.h()/p.s) * p.s
	}
	if autoW && ratio > 0 && (w == 0 || !autoH) {
		w = h * ratio
	} else if autoW && w == 0 {
		w = pos.w()
	}
	if autoH && ratio > 0 && (h == 0 || !autoW) {
		h = w / ratio
	} else if autoH && h == 0 {
		h = pos.h()
	}
	return w, h
}

// imageLayers paints image layers (background or mask) of a box, bottom
// layer first; over canvas, if not nil, rather than in the box.
func (p *painter) imageLayers(dst *image.RGBA, b *layout.Box, layers []layout.BackgroundLayer, bg *bgArea, canvas *image.Rectangle) {
	for i := len(layers) - 1; i >= 0; i-- {
		l := &layers[i]
		if l.Clip >= layout.AreaText && canvas == nil {
			own := *l
			own.Clip, own.Blend = layout.AreaBorder, layout.BlendNormal
			p.clippedTo(dst, b, l.Clip, bg, l.Blend, func(dst *image.RGBA) {
				p.imageLayers(dst, b, []layout.BackgroundLayer{own}, bg, nil)
			})
			continue
		}
		var img image.Image
		if l.Gradient == nil {
			if l.URL == "" || p.opt.URLImage == nil {
				continue
			}
			img = p.opt.URLImage(l.URL)
			if img == nil || img.Bounds().Empty() {
				continue
			}
		}
		pos := bg.position(l.Origin)
		if l.Fixed && b.FixedBackground() {
			// Only the positioning area changes. The element's clip,
			// including its rounded corners, scrolls with the document.
			pos = p.frect(nil, p.tree.Scrollport().Translate(p.opt.ScrollX, p.opt.ScrollY))
		}
		clip, crad := bg.clip(l.Clip)
		if l.Clip == layout.AreaNone {
			d := dst.Bounds()
			clip, crad = frect{float64(d.Min.X), float64(d.Min.Y), float64(d.Max.X), float64(d.Max.Y)}, radii{}
		}
		if canvas != nil {
			clip = frect{float64(canvas.Min.X), float64(canvas.Min.Y), float64(canvas.Max.X), float64(canvas.Max.Y)}
			crad = radii{}
		}
		if pos.empty() || clip.empty() {
			continue
		}
		tw, th := p.layerSize(l, img, pos)
		if tw < 0.5 || th < 0.5 {
			continue
		}
		// a rounded image's other side keeps its ratio, if it is auto
		autoW := l.SizeKind == layout.SizeAuto || l.SizeKind == layout.SizeExplicit && l.W.IsAuto()
		autoH := l.SizeKind == layout.SizeAuto || l.SizeKind == layout.SizeExplicit && l.H.IsAuto()
		if l.RepeatX == layout.RepeatRound {
			w := pos.w() / math.Max(1, math.Round(pos.w()/tw))
			if autoH && l.RepeatY != layout.RepeatRound {
				th *= w / tw
			}
			tw = w
		}
		if l.RepeatY == layout.RepeatRound {
			h := pos.h() / math.Max(1, math.Round(pos.h()/th))
			if autoW && l.RepeatX != layout.RepeatRound {
				tw *= h / th
			}
			th = h
		}
		repeatX, repeatY := l.RepeatX != layout.RepeatNone, l.RepeatY != layout.RepeatNone
		x0 := pos.x0 + offset(l.X, (pos.w()-tw)/p.s)*p.s
		y0 := pos.y0 + offset(l.Y, (pos.h()-th)/p.s)*p.s
		stepX, stepY := tw, th // from one tile to the next
		if l.RepeatX == layout.RepeatSpace {
			if n := math.Floor(pos.w()/tw + 1e-6); n > 1 {
				x0, stepX = pos.x0, (pos.w()-tw)/(n-1)
			} else {
				repeatX = false
			}
		}
		if l.RepeatY == layout.RepeatSpace {
			if n := math.Floor(pos.h()/th + 1e-6); n > 1 {
				y0, stepY = pos.y0, (pos.h()-th)/(n-1)
			} else {
				repeatY = false
			}
		}
		// the area painted
		area := frect{x0, y0, x0 + tw, y0 + th}
		if repeatX {
			area.x0, area.x1 = clip.x0, clip.x1
		}
		if repeatY {
			area.y0, area.y1 = clip.y0, clip.y1
		}
		area = frect{math.Max(area.x0, clip.x0), math.Max(area.y0, clip.y0), math.Min(area.x1, clip.x1), math.Min(area.y1, clip.y1)}
		ar := area.snap().Intersect(dst.Bounds())
		if ar.Empty() {
			continue
		}
		// the tile, scaled
		itw, ith := max(1, int(math.Round(tw))), max(1, int(math.Round(th)))
		tx := tiling{at: x0, size: tw, step: stepX, repeat: repeatX}
		ty := tiling{at: y0, size: th, step: stepY, repeat: repeatY}
		ix0, iy0 := int(math.Round(x0)), int(math.Round(y0))
		single := ar.In(image.Rect(ix0, iy0, ix0+itw, iy0+ith))
		mk := func() *image.RGBA {
			if img == nil {
				return gradientImage(l.Gradient, itw, ith, p.s, image.Rect(0, 0, itw, ith))
			}
			if itw <= img.Bounds().Dx() && ith <= img.Bounds().Dy() && (itw*2 < img.Bounds().Dx() || ith*2 < img.Bounds().Dy()) {
				return downscale(img, itw, ith)
			}
			tile := image.NewRGBA(image.Rect(0, 0, itw, ith))
			scaleBilinear(tile, tile.Rect, tile.Rect, img, 255, true)
			return tile
		}
		var tile, layer, own *image.RGBA // (own: a layer of the pool)
		svg, isSVG := img.(*SVG)
		switch {
		case itw > 4096*4096/ith:
			if img == nil || isSVG {
				continue
			}
			// A page background at device scale can be too big to scale
			// whole. Sample just the visible part of each repetition.
			// Paint straight onto the destination unless the layer
			// needs a mask or a blend operation below.
			direct := crad.zero() && p.alpha == 1 && l.Blend == layout.BlendNormal
			if direct {
				layer = dst
			} else {
				own = takeLayer(ar)
				layer = own
			}
			ty.each(ar.Min.Y, ar.Max.Y, func(y0, y1 int) {
				tx.each(ar.Min.X, ar.Max.X, func(x0, x1 int) {
					scaleBilinear(layer, ar, image.Rect(x0, y0, x1, y1), img, 255, !direct)
				})
			})
			if direct {
				continue
			}
		case isSVG:
			tile = p.svgImage(svg, itw, ith, true) // vector: sharp at any size
		case img != nil:
			if k, ok := imageKey(img, itw, ith); ok {
				tile = p.cache(true).get(k, nil, mk)
			} else {
				tile = mk()
			}
		case single && (p.opt.Cache == nil || itw*ith > repaintLimit || !p.opt.Cache.known(gradientKey(l.Gradient, itw, ith, p.s))):
			// Only what is painted of a gradient over a long page, or of
			// one that is new: an animation has another in each frame.
			own = takeLayer(ar.Sub(image.Pt(ix0, iy0)))
			drawGradient(own, l.Gradient, itw, ith, p.s)
			own.Rect = ar
			layer = own
		default:
			tile = p.cache(true).get(gradientKey(l.Gradient, itw, ith, p.s), nil, mk)
		}
		if layer == nil && single && tile.Rect.Dx() == itw && tile.Rect.Dy() == ith {
			layer = tile.SubImage(ar.Sub(image.Pt(ix0, iy0))).(*image.RGBA)
			layer.Rect = ar // (the tile where it is painted: it is only read)
		}
		if layer == nil {
			if tx.whole(ar.Min.X, ar.Max.X) && ty.whole(ar.Min.Y, ar.Max.Y) {
				layer = p.tiled(tile, ar, itw, ith, ix0, iy0, repeatX, repeatY)
			} else {
				layer = tiledBetween(tile, ar, tx, ty)
			}
		}
		var mask image.Image
		var round *image.Alpha
		if !crad.zero() {
			round = p.roundMask(takeMask(ar), clip, crad)
			mask = round
		}
		if p.alpha < 1 {
			if mask == nil {
				mask = image.NewUniform(color.Alpha{A: uint8(math.Round(p.alpha * 255))})
			} else {
				scaleAlpha(mask.(*image.Alpha), p.alpha)
			}
		}
		switch m, _ := mask.(*image.Alpha); {
		case l.Blend != layout.BlendNormal && (mask == nil || m != nil):
			composite(dst, ar, layer, 1, m, l.Blend)
		case mask != nil:
			draw.DrawMask(dst, ar, layer, ar.Min, mask, ar.Min, draw.Over)
		default:
			draw.Draw(dst, ar, layer, ar.Min, draw.Over)
		}
		giveMask(round)
		if own != nil {
			giveLayer(own)
		}
	}
}

// tiled repeats a background tile of w×h device pixels over ar; one of the
// tiles is at (x0, y0).
func (p *painter) tiled(tile *image.RGBA, ar image.Rectangle, w, h, x0, y0 int, repeatX, repeatY bool) *image.RGBA {
	layer := image.NewRGBA(ar)
	startX, startY := x0, y0
	if repeatX {
		startX = x0 - ((x0-ar.Min.X)/w+1)*w
	}
	if repeatY {
		startY = y0 - ((y0-ar.Min.Y)/h+1)*h
	}
	for ty := startY; ty < ar.Max.Y; ty += h {
		for tx := startX; tx < ar.Max.X; tx += w {
			tr := image.Rect(tx, ty, tx+w, ty+h).Intersect(ar)
			if !tr.Empty() {
				draw.Draw(layer, tr, tile, image.Pt(tr.Min.X-tx, tr.Min.Y-ty), draw.Src)
			}
			if !repeatX {
				break
			}
		}
		if !repeatY {
			break
		}
	}
	return layer
}

// tiling is how a tile repeats in one direction (device pixels).
type tiling struct {
	at, size float64 // of one of the tiles
	step     float64 // from one tile to the next
	repeat   bool
}

// each gives the full bounds of the tiles intersecting [lo, hi). Snap
// each edge from the original position so adjacent paint regions agree.
func (t tiling) each(lo, hi int, paint func(int, int)) {
	first, end := 0.0, 1.0
	if t.repeat {
		first = math.Floor((float64(lo) - t.at) / t.step)
		end = math.Ceil((float64(hi) - t.at) / t.step)
	}
	for i := range int(end - first) {
		x := t.at + (first+float64(i))*t.step
		paint(SnapPixel(x), SnapPixel(x+t.size))
	}
}

// whole reports whether the tiles between lo and hi begin and end at whole
// pixels, without gaps between them (or almost: within a quarter pixel).
func (t tiling) whole(lo, hi int) bool {
	if !t.repeat {
		return true // (one tile is put at whole pixels)
	}
	off := math.Abs(t.at-math.Round(t.at)) + math.Abs(t.step-t.size)
	n := math.Max(t.at-float64(lo), float64(hi)-t.at) / t.step
	return off+math.Abs(t.size-math.Round(t.size))*math.Max(1, n) < 0.25
}

// tap is what a pixel shows of a tile: pixel at (-1: nothing) and the one
// after it, that by the weight w of 256.
type tap struct {
	at, next int32
	w        uint32
}

// taps returns what the pixels from lo to hi show of n pixels of a tile.
func (t tiling) taps(lo, hi, n int) []tap {
	out := make([]tap, hi-lo)
	gap := t.repeat && t.step > t.size+1e-3
	at, size, step := t.at, t.size, t.step
	if !t.repeat {
		at, size = math.Round(at), float64(n)
	}
	for i := range out {
		u := float64(lo+i) + 0.5 - at
		if t.repeat {
			u -= math.Floor(u/step) * step
			if gap && u > step-0.5 {
				u -= step // the start of the next tile reaches into it
			}
		}
		s := u*float64(n)/size - 0.5
		k := math.Floor(s)
		o := tap{int32(k), int32(k) + 1, uint32(math.Round((s - k) * 256))}
		for _, v := range []*int32{&o.at, &o.next} {
			switch {
			case *v >= 0 && *v < int32(n):
			case t.repeat && !gap:
				*v = (*v%int32(n) + int32(n)) % int32(n)
			default:
				*v = -1
			}
		}
		out[i] = o
	}
	return out
}

// tiledBetween repeats a tile over ar where the tiles don't begin at whole
// pixels: these then show parts of both, as in Chrome.
func tiledBetween(tile *image.RGBA, ar image.Rectangle, tx, ty tiling) *image.RGBA {
	layer := image.NewRGBA(ar)
	tb := tile.Bounds()
	w, h := tb.Dx(), tb.Dy()
	if w == 0 || h == 0 {
		return layer
	}
	cols, rows := tx.taps(ar.Min.X, ar.Max.X, w), ty.taps(ar.Min.Y, ar.Max.Y, h)
	// rows of the tile, repeated across: the last two
	var have [2]int32
	var buf [2][]uint8
	have[0], have[1] = -1, -1
	buf[0], buf[1] = make([]uint8, 4*len(cols)), make([]uint8, 4*len(cols))
	row := func(k int32, keep int32) []uint8 {
		for i := range have {
			if have[i] == k {
				return buf[i]
			}
		}
		i := 0
		if have[0] == keep {
			i = 1
		}
		have[i] = k
		src := tile.Pix[tile.PixOffset(tb.Min.X, tb.Min.Y+int(k)):][:4*w]
		out := buf[i]
		for x, c := range cols {
			for j := range int32(4) {
				var a, b uint32
				if c.at >= 0 {
					a = uint32(src[4*c.at+j])
				}
				if c.next >= 0 {
					b = uint32(src[4*c.next+j])
				}
				out[4*x+int(j)] = uint8((a*(256-c.w) + b*c.w + 128) >> 8)
			}
		}
		return out
	}
	for y, r := range rows {
		dst := layer.Pix[y*layer.Stride:][:4*len(cols)]
		var a, b []uint8
		if r.at >= 0 && r.w < 256 {
			a = row(r.at, r.next)
		}
		if r.next >= 0 && r.w > 0 {
			b = row(r.next, r.at)
		}
		switch {
		case a != nil && b != nil:
			for i := range dst {
				dst[i] = uint8((uint32(a[i])*(256-r.w) + uint32(b[i])*r.w + 128) >> 8)
			}
		case a != nil:
			for i := range dst {
				dst[i] = uint8((uint32(a[i])*(256-r.w) + 128) >> 8)
			}
		case b != nil:
			for i := range dst {
				dst[i] = uint8((uint32(b[i])*r.w + 128) >> 8)
			}
		}
	}
	return layer
}

func scaleAlpha(m *image.Alpha, a float64) {
	for i, v := range m.Pix {
		m.Pix[i] = uint8(float64(v)*a + 0.5)
	}
}

// fillRounded fills a rectangle with rounded corners.
func (p *painter) fillRounded(dst *image.RGBA, r frect, rad radii, c color.NRGBA) {
	if r.empty() || c.A == 0 {
		return
	}
	if rad.zero() {
		fillRect(dst, r.snap(), c)
		return
	}
	pa := path{ops: p.roundOps}
	pa.roundRect(r, rad, false)
	cs, rest, ok := roundParts(r, rad, dst.Bounds())
	if !ok {
		p.fillPath(dst, &pa, c)
		return
	}
	p.fillRoundParts(dst, &pa, c, cs, rest[:])
}

// All parts already lie within dst. Share one color and rasterize the
// corners directly into their destination rectangles.
func (p *painter) fillRoundParts(dst *image.RGBA, pa *path, c color.NRGBA, corners [4]image.Rectangle, edges []image.Rectangle) {
	src := image.NewUniform(c)
	op := draw.Over
	if c.A == 255 {
		op = draw.Src
	}
	for _, a := range edges {
		if !a.Empty() {
			draw.Draw(dst, a, src, image.Point{}, op)
		}
	}
	p.fillCurves(dst, pa, c, corners[:])
}

// roundParts splits what of a rounded rectangle is within clip into its
// corners, whose edges are antialiased, and the rectangles between them.
// Use the same split for every clip: a translucent edge must be blended
// the same way in a partial repaint as in a full one.
func roundParts(r frect, rad radii, clip image.Rectangle) (corners [4]image.Rectangle, rest [3]image.Rectangle, ok bool) {
	x0, y0, x1, y1 := int(r.x0), int(r.y0), int(r.x1), int(r.y1)
	if float64(x0) != r.x0 || float64(y0) != r.y0 || float64(x1) != r.x1 || float64(y1) != r.y1 {
		return corners, rest, false
	}
	up := func(v float64) int { return int(math.Ceil(v)) }
	// the rows of the top corners and of the bottom ones, and those between
	top, bottom := y0+up(max(rad[0][1], rad[1][1])), y1-up(max(rad[2][1], rad[3][1]))
	tl, tr := x0+up(rad[0][0]), x1-up(rad[1][0])
	bl, br := x0+up(rad[3][0]), x1-up(rad[2][0])
	if top > bottom || tl > tr || bl > br {
		return corners, rest, false // (they meet within a pixel)
	}
	corners = [4]image.Rectangle{image.Rect(x0, y0, tl, top), image.Rect(tr, y0, x1, top), image.Rect(br, bottom, x1, y1), image.Rect(x0, bottom, bl, y1)}
	rest = [3]image.Rectangle{image.Rect(tl, y0, tr, top), image.Rect(x0, top, x1, bottom), image.Rect(bl, bottom, br, y1)}
	for i, a := range corners {
		corners[i] = a.Intersect(clip)
	}
	for i, a := range rest {
		rest[i] = a.Intersect(clip)
	}
	return corners, rest, true
}

// roundedMask rasterizes a rounded rectangle into an alpha mask covering
// bounds.
func (p *painter) roundedMask(bounds image.Rectangle, r frect, rad radii) *image.Alpha {
	return p.roundMask(image.NewAlpha(bounds), r, rad)
}

// roundMask is roundedMask into m, a transparent mask of the bounds. It
// may return another one.
func (p *painter) roundMask(m *image.Alpha, r frect, rad radii) *image.Alpha {
	bounds := m.Rect
	pa := path{ops: p.roundOps}
	pa.roundRect(r, rad, false)
	cs, rest, ok := roundParts(r, rad, bounds)
	if !ok {
		return p.maskPath(bounds, &pa)
	}
	for _, a := range rest {
		if a.Empty() {
			continue
		}
		row := m.Pix[m.PixOffset(a.Min.X, a.Min.Y):][:a.Dx()]
		for i := range row {
			row[i] = 255
		}
		for y := a.Min.Y + 1; y < a.Max.Y; y++ {
			copy(m.Pix[m.PixOffset(a.Min.X, y):], row)
		}
	}
	p.maskCurves(m, &pa, cs[:])
	return m
}

// roundBorder paints a solid rounded border. The inner and outer
// curves end at the same point along each straight edge, unless the
// border is wider than the radius. Include that width in the corners.
// This keeps the rasterizer off the transparent interior of large cards.
func (p *painter) roundBorder(dst *image.RGBA, o, in frect, rad, inRad radii, c color.NRGBA) {
	if c.A == 0 {
		return
	}
	extent := rad
	left, right := in.x0-o.x0, o.x1-in.x1
	top, bottom := in.y0-o.y0, o.y1-in.y1
	for i := range extent {
		extent[i][0] = max(extent[i][0], [4]float64{left, right, right, left}[i])
		extent[i][1] = max(extent[i][1], [4]float64{top, top, bottom, bottom}[i])
	}
	pa := path{ops: p.roundOps}
	pa.roundRect(o, rad, false)
	pa.roundRect(in, inRad, true)
	corners, rest, ok := roundParts(o, extent, dst.Bounds())
	if !ok || in.empty() || o.w()*o.h() < 4096 {
		p.fillPath(dst, &pa, c)
		return
	}
	// Both the outer and inner edges are snapped to device pixels.
	edge := in.snap()
	rest[0].Max.Y = min(rest[0].Max.Y, edge.Min.Y)
	rest[2].Min.Y = max(rest[2].Min.Y, edge.Max.Y)
	l, r := rest[1], rest[1]
	l.Max.X = min(l.Max.X, edge.Min.X)
	r.Min.X = max(r.Min.X, edge.Max.X)
	p.fillRoundParts(dst, &pa, c, corners, []image.Rectangle{rest[0], rest[2], l, r})
}

// borders paints the border of a box.
func (p *painter) borders(dst *image.RGBA, b *layout.Box, o frect, rad radii, bw [4]float64, native bool) {
	st := b.Style
	if st.BorderImage != nil && p.borderImage(dst, b, o, bw) {
		return
	}
	// cols: each side's color; inner: the inner half's of a groove or
	// ridge
	var cols, inner [4]color.NRGBA
	for i := range 4 {
		cols[i] = p.col(st.BorderCol[i])
		inner[i] = cols[i]
		if native {
			cols[i] = p.col(nativeBorder(b))
			continue
		}
		base := st.BorderCol[i]
		if st.NativeAppearance && b.Node != nil && b.Node.Data == "iframe" {
			base = color.NRGBA{0xee, 0xee, 0xee, base.A} // Chrome's default frame border
		}
		dark, light := insetShades(base)
		dark, light = p.col(dark), p.col(light)
		topLeft := i == layout.Top || i == layout.Left
		switch st.BorderSt[i] {
		case layout.BorderInset:
			cols[i] = pick(topLeft, dark, light)
		case layout.BorderOutset:
			cols[i] = pick(topLeft, light, dark)
		case layout.BorderGroove:
			cols[i], inner[i] = pick(topLeft, dark, light), pick(topLeft, light, dark)
		case layout.BorderRidge:
			cols[i], inner[i] = pick(topLeft, light, dark), pick(topLeft, dark, light)
		}
	}
	in := o.inset(bw[0], bw[1], bw[2], bw[3])
	inRad := rad.shrink(bw[0], bw[1], bw[2], bw[3])
	same := true
	for i := 1; i < 4; i++ {
		if bw[i] > 0 && bw[0] > 0 && cols[i] != cols[0] {
			same = false
		}
	}
	plain := true
	for i := range 4 {
		if bw[i] > 0 && st.BorderSt[i] != layout.BorderSolid && !native {
			plain = false
		}
	}
	if plain && same && !rad.zero() {
		c := cols[0]
		for i := range 4 {
			if bw[i] > 0 {
				c = cols[i]
				break
			}
		}
		p.roundBorder(dst, o, in, rad, inRad, c)
		return
	}
	if rad.zero() && plain {
		// rectangles, with diagonal joins where colors differ
		for i := range 4 {
			if bw[i] <= 0 || cols[i].A == 0 {
				continue
			}
			if same {
				var r image.Rectangle
				switch i {
				case layout.Top:
					r = frect{o.x0, o.y0, o.x1, in.y0}.snap()
				case layout.Bottom:
					r = frect{o.x0, in.y1, o.x1, o.y1}.snap()
				case layout.Left:
					r = frect{o.x0, in.y0, in.x0, in.y1}.snap()
				case layout.Right:
					r = frect{in.x1, in.y0, o.x1, in.y1}.snap()
				}
				fillRect(dst, r, cols[i])
				continue
			}
			var pa path
			sidePoly(&pa, o, in, inRad, i)
			p.fillPath(dst, &pa, cols[i])
		}
		return
	}
	// general case: each side's part of the ring, styled
	dashed := func(i int) bool {
		return !native && (st.BorderSt[i] == layout.BorderDashed || st.BorderSt[i] == layout.BorderDotted)
	}
	if rad.zero() && same && dashed(0) && dashed(1) && dashed(2) && dashed(3) {
		// (without joins)
		p.dashedRect(dst, o, bw, [4]bool{st.BorderSt[0] == layout.BorderDotted, st.BorderSt[1] == layout.BorderDotted,
			st.BorderSt[2] == layout.BorderDotted, st.BorderSt[3] == layout.BorderDotted}, cols[0])
		return
	}
	oneRing := same && dashed(0) && bw[1] == bw[0] && bw[2] == bw[0] && bw[3] == bw[0] &&
		st.BorderSt[1] == st.BorderSt[0] && st.BorderSt[2] == st.BorderSt[0] && st.BorderSt[3] == st.BorderSt[0]
	for i := range 4 {
		if bw[i] <= 0 || cols[i].A == 0 {
			continue
		}
		var ring path
		ring.roundRect(o, rad, false)
		ring.roundRect(in, inRad, true)
		bounds := o.snap().Intersect(dst.Bounds())
		if bounds.Empty() {
			return
		}
		m := p.maskPath(bounds, &ring)
		var sm *image.Alpha
		if !oneRing {
			var side path
			sidePoly(&side, o, in, inRad, i)
			sm = p.maskPath(bounds, &side)
			mulMask(m, sm)
		}
		bs := st.BorderSt[i]
		if native {
			bs = layout.BorderSolid
		}
		switch bs {
		case layout.BorderDashed, layout.BorderDotted:
			var pa path
			if rad.zero() {
				pa.dashedLine(borderStrip(o, bw, i), i == layout.Top || i == layout.Bottom, bs == layout.BorderDotted, bounds)
			} else {
				hb := [4]float64{bw[0] / 2, bw[1] / 2, bw[2] / 2, bw[3] / 2}
				pa.dashedRing(o.inset(hb[0], hb[1], hb[2], hb[3]), rad.shrink(hb[0], hb[1], hb[2], hb[3]), bw[i], bs == layout.BorderDotted, true, bounds)
			}
			mulMask(m, p.maskPath(bounds, &pa))
			if oneRing {
				draw.DrawMask(dst, bounds, image.NewUniform(cols[i]), image.Point{}, m, bounds.Min, draw.Over)
				return
			}
		case layout.BorderGroove, layout.BorderRidge:
			// the inner half in its own color
			hb := [4]float64{bw[0] / 2, bw[1] / 2, bw[2] / 2, bw[3] / 2}
			var half path
			half.roundRect(o.inset(hb[0], hb[1], hb[2], hb[3]), rad.shrink(hb[0], hb[1], hb[2], hb[3]), false)
			half.roundRect(in, inRad, true)
			hm := p.maskPath(bounds, &half)
			mulMask(hm, sm)
			subMask(m, hm)
			draw.DrawMask(dst, bounds, image.NewUniform(inner[i]), image.Point{}, hm, bounds.Min, draw.Over)
		case layout.BorderDouble:
			if bw[i] >= 3 {
				third := bw[i] / 3
				var mid path
				oo := o.inset(third, third, third, third)
				ii := o.inset(bw[0]-third, bw[1]-third, bw[2]-third, bw[3]-third)
				mid.roundRect(oo, rad.shrink(third, third, third, third), false)
				mid.roundRect(ii, rad.shrink(bw[0]-third, bw[1]-third, bw[2]-third, bw[3]-third), true)
				mm := p.maskPath(bounds, &mid)
				subMask(m, mm)
			}
		}
		draw.DrawMask(dst, bounds, image.NewUniform(cols[i]), image.Point{}, m, bounds.Min, draw.Over)
	}
}

// borderStrip returns the rectangle of a side of a border, the corners
// included.
func borderStrip(o frect, bw [4]float64, side int) frect {
	switch side {
	case layout.Top:
		o.y1 = o.y0 + bw[side]
	case layout.Bottom:
		o.y0 = o.y1 - bw[side]
	case layout.Left:
		o.x1 = o.x0 + bw[side]
	case layout.Right:
		o.x0 = o.x1 - bw[side]
	}
	return o
}

// sidePoly adds the trapezoid of a border side between the outer and
// inner rectangles. At a rounded inner corner its ends go on along the
// joins, to the line that cuts the corner off (Blink's
// ClipBorderSidePolygon).
func sidePoly(pa *path, o, in frect, rad radii, side int) {
	tl, tr := miterEnd(o.x0, o.y0, in.x0, in.y0, rad[0], 1, 1), miterEnd(o.x1, o.y0, in.x1, in.y0, rad[1], -1, 1)
	br, bl := miterEnd(o.x1, o.y1, in.x1, in.y1, rad[2], -1, -1), miterEnd(o.x0, o.y1, in.x0, in.y1, rad[3], 1, -1)
	switch side {
	case layout.Top:
		pa.moveTo(o.x0, o.y0)
		pa.lineTo(o.x1, o.y0)
		pa.lineTo(tr[0], tr[1])
		pa.lineTo(tl[0], tl[1])
	case layout.Right:
		pa.moveTo(o.x1, o.y0)
		pa.lineTo(o.x1, o.y1)
		pa.lineTo(br[0], br[1])
		pa.lineTo(tr[0], tr[1])
	case layout.Bottom:
		pa.moveTo(o.x1, o.y1)
		pa.lineTo(o.x0, o.y1)
		pa.lineTo(bl[0], bl[1])
		pa.lineTo(br[0], br[1])
	case layout.Left:
		pa.moveTo(o.x0, o.y1)
		pa.lineTo(o.x0, o.y0)
		pa.lineTo(tl[0], tl[1])
		pa.lineTo(bl[0], bl[1])
	}
	pa.close()
}

// miterEnd returns where the join of two sides, from the outer corner
// (ox, oy) through the inner one (ix, iy), ends: at the line between the
// ends of the inner corner's curve, which goes sx and sy ways from it.
func miterEnd(ox, oy, ix, iy float64, r [2]float64, sx, sy float64) [2]float64 {
	if r[0] <= 0 || r[1] <= 0 {
		return [2]float64{ix, iy}
	}
	// (ix, iy) + t (dx, dy) on x/rx + y/ry = 1
	dx, dy := (ix-ox)*sx, (iy-oy)*sy
	k := dx/r[0] + dy/r[1]
	if k <= 0 {
		return [2]float64{ix, iy}
	}
	return [2]float64{ix + sx*dx/k, iy + sy*dy/k}
}

func mulMask(a, b *image.Alpha) {
	for i := range a.Pix {
		a.Pix[i] = uint8((uint32(a.Pix[i])*uint32(b.Pix[i]) + 127) / 255)
	}
}

func subMask(a, b *image.Alpha) {
	for i := range a.Pix {
		v := int(a.Pix[i]) - int(b.Pix[i])
		a.Pix[i] = uint8(max(v, 0))
	}
}

// darken returns the darker shade of a 3D border style.
func pick(cond bool, a, b color.NRGBA) color.NRGBA {
	if cond {
		return a
	}
	return b
}

// insetShades returns the colors of the dark and light sides of an
// inset, outset, groove or ridge border of color c, as Chrome paints
// them: Blink's Color::Dark of c, and its Color::Light unless c is
// lighter than #ebebeb; for a color as dark as #202020 or darker, its
// Light, and that one's Light.
func insetShades(c color.NRGBA) (dark, light color.NRGBA) {
	y := luminance(c)
	if y <= luminance(color.NRGBA{0x20, 0x20, 0x20, 0xff}) {
		d := blinkLight(c)
		return d, blinkLight(d)
	}
	if y > luminance(color.NRGBA{0xeb, 0xeb, 0xeb, 0xff}) {
		return blinkDark(c), c
	}
	return blinkDark(c), blinkLight(c)
}

// luminance returns the relative luminance of an sRGB color.
func luminance(c color.NRGBA) float64 {
	lin := func(x uint8) float64 {
		v := float64(x) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// blinkScale scales channels like Blink's Color (by nextafterf(256, 0)).
func blinkScale(c color.NRGBA, m float64) color.NRGBA {
	const k = 255.99998
	ch := func(x uint8) uint8 { return uint8(math.Min(255, float64(x)/255*m*k)) }
	return color.NRGBA{ch(c.R), ch(c.G), ch(c.B), c.A}
}

func blinkDark(c color.NRGBA) color.NRGBA {
	v := float64(max(c.R, c.G, c.B)) / 255
	if v == 0 {
		return c
	}
	return blinkScale(c, math.Max(0, (v-0.33)/v))
}

func blinkLight(c color.NRGBA) color.NRGBA {
	v := float64(max(c.R, c.G, c.B)) / 255
	if v == 0 {
		return color.NRGBA{0x54, 0x54, 0x54, c.A}
	}
	return blinkScale(c, math.Min(1, v+0.33)/v)
}

// gradientImage renders the part r of a gradient over w×h pixels; scale is
// the device scale factor (px lengths are CSS px).
func gradientImage(g *layout.Gradient, w, h int, scale float64, r image.Rectangle) *image.RGBA {
	img := image.NewRGBA(r)
	drawGradient(img, g, w, h, scale)
	return img
}

// drawGradient is gradientImage into img, a transparent image of the part.
func drawGradient(img *image.RGBA, g *layout.Gradient, w, h int, scale float64) {
	r := img.Rect
	if len(g.Stops) == 0 || r.Empty() {
		return
	}
	fw, fh := float64(w), float64(h)
	cx, cy := fw/2, fh/2
	if g.HasCenter {
		cx, cy = res(g.Center[0], fw/scale)*scale, res(g.Center[1], fh/scale)*scale
	}
	var dx, dy, length float64 // linear: direction and gradient line length
	var rx, ry float64         // radial: the ending shape's radii
	switch {
	case g.Radial:
		rx, ry = radialRadii(g, fw, fh, cx, cy, scale)
		length = rx
	case g.Conic:
		length = 1
	default:
		a := g.Angle * math.Pi / 180
		if g.ToX != 0 && g.ToY != 0 {
			// toward a corner: perpendicular to the diagonal through the
			// two neighboring corners
			a = math.Atan2(float64(g.ToX)*fh, -float64(g.ToY)*fw)
		}
		dx, dy = math.Sin(a), -math.Cos(a)
		length = math.Abs(fw*dx) + math.Abs(fh*dy)
		if length <= 0 {
			length = 1
		}
	}
	stops := resolveStops(g.Stops, length/scale)
	if g.Radial && (rx <= 0 || ry <= 0) {
		// a degenerate ending shape: the last color everywhere
		draw.Draw(img, img.Bounds(), image.NewUniform(premul(stops[len(stops)-1].Color)), image.Point{}, draw.Src)
		return
	}
	// a lookup table of 1024 colors along the gradient line
	const n = 1024
	lo, hi := math.Min(0, stops[0].Pos), math.Max(1, stops[len(stops)-1].Pos)
	var lut [n + 1]color.RGBA
	for i := 0; i <= n; i++ {
		lut[i] = stopColor(stops, g.Colors, lo+(hi-lo)*float64(i)/n)
	}
	repeatLen := 1.0
	if g.Repeating && len(stops) > 1 {
		first, last := stops[0].Pos, stops[len(stops)-1].Pos
		if last-first > 0.001 {
			repeatLen = last - first
		}
	}
	// index is the color of the point t along the gradient line
	repeat, first := g.Repeating && len(stops) > 1, stops[0].Pos
	index := func(t float64) int {
		if repeat {
			t = first + math.Mod(t-first, repeatLen)
			if t < first {
				t += repeatLen
			}
		}
		t = (t - lo) / (hi - lo)
		if !(t > 0) { // (or NaN)
			return 0
		}
		if t >= 1 {
			return n
		}
		return int(t*n + 0.5)
	}
	put := func(p []uint8, c *color.RGBA) {
		_ = p[3]
		p[0], p[1], p[2], p[3] = c.R, c.G, c.B, c.A
	}
	rw := 4 * r.Dx()
	from := g.Angle * math.Pi / 180
	linear := !g.Radial && !g.Conic
	kx, ky := dx/length, dy/length // the gradient line's progress per pixel
	for y := r.Min.Y; y < r.Max.Y; y++ {
		py := float64(y) + 0.5 - cy
		row := img.Pix[(y-r.Min.Y)*img.Stride:][:rw]
		switch {
		case linear && math.Abs(kx)*fw < 1e-9:
			// down or up the box: each row has one color
			put(row, &lut[index(py*ky+0.5)])
			for done := 4; done < rw; done *= 2 {
				copy(row[done:], row[:done])
			}
		case linear && math.Abs(ky)*fh < 1e-9 && y > r.Min.Y:
			copy(row, img.Pix[:rw]) // across it: all rows are the same
		case linear:
			t0 := py*ky + 0.5
			for x := range r.Dx() {
				put(row[4*x:4*x+4], &lut[index((float64(r.Min.X+x)+0.5-cx)*kx+t0)])
			}
		case g.Radial:
			v := py / ry
			v *= v
			for x := range r.Dx() {
				u := (float64(r.Min.X+x) + 0.5 - cx) / rx
				put(row[4*x:4*x+4], &lut[index(math.Sqrt(u*u+v))])
			}
		default:
			for x := range r.Dx() {
				a := math.Atan2(float64(r.Min.X+x)+0.5-cx, -py) - from
				t := a/(2*math.Pi) + 2
				if t >= 0 {
					t -= math.Floor(t) // (math.Mod is slow)
				} else {
					t = math.Mod(t, 1)
				}
				put(row[4*x:4*x+4], &lut[index(t)])
			}
		}
	}
}

// radialRadii returns the radii of a radial gradient's ending shape
// (CSS Images 3 §3.2.2) for a box of fw×fh device px centered at (cx, cy).
func radialRadii(g *layout.Gradient, fw, fh, cx, cy, scale float64) (rx, ry float64) {
	if g.Size == layout.ExplicitSize {
		rx = res(g.RX, fw/scale) * scale
		ry = res(g.RY, fh/scale) * scale
		if g.Circle {
			ry = rx
		}
		return rx, ry
	}
	l, r, t, b := math.Abs(cx), math.Abs(fw-cx), math.Abs(cy), math.Abs(fh-cy)
	sideX, sideY := math.Min(l, r), math.Min(t, b) // closest sides
	farX, farY := math.Max(l, r), math.Max(t, b)
	switch g.Size {
	case layout.ClosestSide:
		if g.Circle {
			v := math.Min(sideX, sideY)
			return v, v
		}
		return sideX, sideY
	case layout.FarthestSide:
		if g.Circle {
			v := math.Max(farX, farY)
			return v, v
		}
		return farX, farY
	case layout.ClosestCorner:
		if g.Circle {
			v := math.Hypot(sideX, sideY)
			return v, v
		}
		return cornerEllipse(sideX, sideY, sideX, sideY)
	}
	// farthest-corner
	if g.Circle {
		v := math.Hypot(farX, farY)
		return v, v
	}
	return cornerEllipse(farX, farY, farX, farY)
}

// cornerEllipse returns the radii of the ellipse with the aspect ratio of
// sx:sy that passes through the corner at (dx, dy) from its center.
func cornerEllipse(sx, sy, dx, dy float64) (float64, float64) {
	if sx <= 0 || sy <= 0 {
		return 0, 0
	}
	q := sx / sy
	ry := math.Sqrt(dx*dx/(q*q) + dy*dy)
	return q * ry, ry
}

// resolveStops resolves lengths against the gradient line in CSS px,
// then fills in unspecified stop positions (CSS Images §3.5.3).
func resolveStops(in []layout.GradientStop, length float64) []layout.GradientStop {
	if len(in) == 0 {
		return nil
	}
	s := append([]layout.GradientStop(nil), in...)
	for i := range s {
		if s[i].IsPx && length > 0 {
			if s[i].Calc != nil {
				s[i].Pos = s[i].Calc.Eval(length) / length
			} else {
				s[i].Pos += s[i].Px / length
			}
		}
	}
	// An explicit length can resolve to a negative position.
	auto := func(i int) bool { return !s[i].IsPx && s[i].Pos < 0 }
	if auto(0) {
		s[0].Pos = 0
	}
	if n := len(s) - 1; auto(n) {
		s[n].Pos = 1
	}
	maxPos := s[0].Pos
	for i := range s {
		if !auto(i) {
			if s[i].Pos < maxPos {
				s[i].Pos = maxPos
			}
			maxPos = s[i].Pos
		}
	}
	for i := 1; i < len(s); i++ {
		if !auto(i) {
			continue
		}
		j := i
		for auto(j) {
			j++
		}
		a, b := s[i-1].Pos, s[j].Pos
		for k := i; k < j; k++ {
			s[k].Pos = a + (b-a)*float64(k-i+1)/float64(j-i+1)
		}
	}
	return s
}

func stopColor(s []layout.GradientStop, colors layout.GradientColors, t float64) color.RGBA {
	if t <= s[0].Pos {
		return premul(s[0].Color)
	}
	for i := 1; i < len(s); i++ {
		if t <= s[i].Pos {
			a, b := s[i-1], s[i]
			f := 0.0
			if b.Pos > a.Pos {
				f = (t - a.Pos) / (b.Pos - a.Pos)
			}
			if colors != nil {
				return premul(colors.At(i-1, f))
			}
			// interpolate in premultiplied space
			ca, cb := premul(a.Color), premul(b.Color)
			mix := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*(1-f) + float64(y)*f)) }
			return color.RGBA{mix(ca.R, cb.R), mix(ca.G, cb.G), mix(ca.B, cb.B), mix(ca.A, cb.A)}
		}
	}
	return premul(s[len(s)-1].Color)
}

func premul(c color.NRGBA) color.RGBA {
	r, g, b, a := c.RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
}

// res resolves a length against a base, 0 when it cannot.
func res(l layout.Length, base float64) float64 {
	v, ok := l.Resolve(base)
	if !ok {
		return 0
	}
	return v
}

// offset resolves a background or object position offset against base CSS
// px, the room left in the area; base is negative when the image is larger.
func offset(l layout.Length, base float64) float64 {
	if l.Calc != nil {
		return l.Calc.Eval(base)
	}
	return l.Px + l.Pct*base/100
}
