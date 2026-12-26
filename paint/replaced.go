package paint

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

var (
	controlBlue = color.NRGBA{0x00, 0x75, 0xff, 0xff}
	white       = color.NRGBA{0xff, 0xff, 0xff, 0xff}
)

func attr(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

// replaced paints the content of a replaced element, a slice of it if it is
// a drawing with HTML.
func (p *painter) replaced(dst *image.RGBA, b *layout.Box, slice int) {
	// Generated images inside ::before and ::after have no DOM node.
	n := b.Node
	cb := b.ContentBox()
	cr := p.frect(b, cb)
	if n != nil && (n.Data == "video" || n.Data == "audio") && n.Namespace == "" && p.opt.MediaControls != nil {
		// the controls, over what it shows
		defer func() {
			if mc := p.opt.MediaControls(n); mc != nil {
				p.mediaControls(dst, b, cr, mc)
			}
		}()
	}
	var img image.Image
	still := true // (another image is another value: Options.Cache)
	switch {
	case b.Style.ContentImage == layout.BrokenImage:
		img = brokenIcon()
	case b.Style.ContentImage != "" && p.opt.URLImage != nil:
		img = p.opt.URLImage(b.Style.ContentImage)
	case n != nil && p.opt.Image != nil:
		img = p.opt.Image(n)
		still = n.Namespace == "" && n.Data == "img"
	}
	if sv, ok := img.(*SVG); ok && len(b.Children) > 0 {
		if slice > len(sv.Over) {
			return
		}
		if sv = sv.Slice(slice); sv.Blank() {
			return
		}
		img = sv
	}
	if img != nil && !img.Bounds().Empty() {
		p.drawFitted(dst, img, cr, b.Style, still)
		return
	}
	if n == nil {
		return
	}
	if b.Field != nil {
		p.textField(dst, b, p.frect(b, b.FieldBox()))
		return
	}
	if b.Style.WritingMode.Vertical() && p.verticalControl(dst, b, cr) {
		return
	}
	switch n.Data {
	case "input":
		p.input(dst, b, cr)
	case "select":
		p.selectBox(dst, b, cr)
	case "progress", "meter":
		p.gauge(dst, b, newHframe(b.Style, cr))
	case "img":
		switch b.Style.AltImage {
		case layout.AltBlocked:
			p.textBlock(dst, b, cr, b.Style.ControlText)
		case layout.AltMissing:
			if r := p.frect(b, b.PaddingBox()); r.w() > 2*p.s && r.h() > 2*p.s {
				p.strokeRounded(dst, r, radii{}, color.NRGBA{0xc0, 0xc0, 0xc0, 0xff}, max(1, math.Floor(p.s)))
			}
		}
	}
}

// drawFitted draws a replaced element's image in its content box as
// object-fit and object-position say.
func (p *painter) drawFitted(dst *image.RGBA, img image.Image, r frect, st *layout.Style, still bool) {
	ib := img.Bounds()
	iw, ih := float64(ib.Dx()), float64(ib.Dy())
	if sv, ok := img.(*SVG); ok {
		iw, ih = sv.IntrinsicSize()
	}
	iw, ih = iw*p.s, ih*p.s
	if st.ObjectFit == layout.ObjectFill || iw <= 0 || ih <= 0 || r.empty() {
		p.drawImage(dst, img, r, still)
		return
	}
	w, h := iw, ih
	sx, sy := r.w()/iw, r.h()/ih
	switch st.ObjectFit {
	case layout.ObjectContain:
		f := math.Min(sx, sy)
		w, h = iw*f, ih*f
	case layout.ObjectCover:
		f := math.Max(sx, sy)
		w, h = iw*f, ih*f
	case layout.ObjectScaleDown:
		if f := math.Min(sx, sy); f < 1 {
			w, h = iw*f, ih*f
		}
	}
	px, py := st.ObjectPosition[0], st.ObjectPosition[1]
	x := r.x0 + offset(px, (r.w()-w)/p.s)*p.s
	y := r.y0 + offset(py, (r.h()-h)/p.s)*p.s
	clip := r.snap().Intersect(dst.Bounds())
	if clip.Empty() {
		return
	}
	p.drawImage(dst.SubImage(clip).(*image.RGBA), img, frect{x, y, x + w, y + h}, still)
}

// drawImage draws an image scaled to fill a rectangle. A still image never
// changes: what is derived from it can be kept (Options.Cache).
func (p *painter) drawImage(dst *image.RGBA, img image.Image, r frect, still bool) {
	dr := r.snap()
	if dr.Empty() {
		return
	}
	if sv, ok := img.(*SVG); ok {
		w, h := dr.Dx(), dr.Dy()
		bounds := sv.RasterBounds(w, h)
		if !bounds.Add(dr.Min).Overlaps(dst.Bounds()) {
			return
		}
		var im *image.RGBA
		if !still && sv.Props != nil && sv.Raster == nil && p.opt.Cache == nil && p.opt.Parallel <= 1 && bounds.Dx() <= repaintLimit/bounds.Dy() {
			// A single painter in an embedded document draws an inline
			// SVG once. It needs no image shared across tiles or frames.
			im = layerImage(bounds.Dx(), bounds.Dy())
			defer layerImages.Put(im)
			im.Rect = bounds
			iw, ih := sv.IntrinsicSize()
			sv.renderInto(im, w, h, iw, ih)
		} else {
			im = p.svgImage(sv, w, h, still)
			if im == nil {
				return // (a blank slice)
			}
		}
		if sv.Overflow != (layout.Rect{}) {
			dr = im.Bounds().Add(dr.Min)
		}
		img = im
	} else if !dr.Overlaps(dst.Bounds()) {
		return
	} else if page, ok := img.(*pdfPage); ok {
		p.drawPDF(dst, dr, page.Page)
		return
	}
	if g, ok := img.(Glow); ok {
		p.glow(dst, g.RGBA, dr)
		return
	}
	sb := img.Bounds()
	var opts *draw.Options
	if p.alpha < 1 {
		opts = &draw.Options{DstMask: image.NewUniform(color.Alpha{A: uint8(math.Round(p.alpha * 255))})}
	}
	if dr.Dx() == sb.Dx() && dr.Dy() == sb.Dy() {
		if opts != nil {
			draw.DrawMask(dst, dr, img, sb.Min, opts.DstMask, image.Point{}, draw.Over)
		} else if src, ok := img.(*image.RGBA); ok && !still && src != dst {
			drawFrameOver(dst, dr, src)
		} else {
			draw.Draw(dst, dr, img, sb.Min, draw.Over)
		}
		return
	}
	vis := dr.Intersect(dst.Bounds())
	fx := float64(sb.Dx()) / float64(dr.Dx())
	fy := float64(sb.Dy()) / float64(dr.Dy())
	bilinear := fx <= 2 && fy <= 2
	if im := p.scaledImage(img, dr.Dx(), dr.Dy(), still, bilinear); im != nil {
		if !bilinear {
			p.drawImage(dst, im, r, still)
			return
		}
		// Match scaleBilinear's rounded source-over, including opacity,
		// when a cached image is used on just part of a page.
		part := im.SubImage(vis.Sub(dr.Min)).(*image.RGBA)
		part.Rect = vis
		if p.alpha == 1 && part.Opaque() {
			draw.Draw(dst, vis, part, vis.Min, draw.Src)
		} else {
			composite(dst, vis, part, p.alpha, nil, layout.BlendNormal)
		}
		return
	}
	if bilinear {
		// the whole image mapped onto dr, of which only the visible
		// pixels are computed: the same pixels whatever part is painted
		scaleBilinear(dst, vis, dr, img, uint32(math.Round(p.alpha*255)), false)
		return
	}
	// downscaling: scale only the visible part
	sr := image.Rect(
		sb.Min.X+int(math.Floor(float64(vis.Min.X-dr.Min.X)*fx)),
		sb.Min.Y+int(math.Floor(float64(vis.Min.Y-dr.Min.Y)*fy)),
		sb.Min.X+int(math.Ceil(float64(vis.Max.X-dr.Min.X)*fx)),
		sb.Min.Y+int(math.Ceil(float64(vis.Max.Y-dr.Min.Y)*fy)))
	sr = sr.Intersect(sb)
	// map sr back to destination pixels
	tr := image.Rect(
		dr.Min.X+int(math.Round(float64(sr.Min.X-sb.Min.X)/fx)),
		dr.Min.Y+int(math.Round(float64(sr.Min.Y-sb.Min.Y)/fy)),
		dr.Min.X+int(math.Round(float64(sr.Max.X-sb.Min.X)/fx)),
		dr.Min.Y+int(math.Round(float64(sr.Max.Y-sb.Min.Y)/fy)))
	if tr.Empty() || sr.Empty() {
		return
	}
	draw.CatmullRom.Scale(dst, tr, img, sr, draw.Over, opts) // smoother
}

// drawFrameOver draws an unscaled bitmap over a tile. Canvas drawings and
// embedded documents have long runs of transparent or opaque pixels, so
// test four at a time before doing any blending.
func drawFrameOver(dst *image.RGBA, dr image.Rectangle, src *image.RGBA) {
	r := dr.Intersect(dst.Bounds())
	off := src.Rect.Min.Sub(dr.Min)
	const alpha = 0xff000000ff000000
	for y := r.Min.Y; y < r.Max.Y; y++ {
		s := src.Pix[src.PixOffset(r.Min.X+off.X, y+off.Y):][:4*r.Dx()]
		d := dst.Pix[dst.PixOffset(r.Min.X, y):][:len(s)]
		for len(s) >= 16 {
			a, b := binary.LittleEndian.Uint64(s), binary.LittleEndian.Uint64(s[8:])
			switch {
			case a|b == 0:
			case a&b&alpha == alpha:
				copy(d[:16], s[:16])
			default:
				blendFramePixels(d[:16], s[:16])
			}
			s, d = s[16:], d[16:]
		}
		blendFramePixels(d, s)
	}
}

func blendFramePixels(dst, src []byte) {
	for i := 0; i < len(src); i += 4 {
		s, d := src[i:i+4], dst[i:i+4]
		switch {
		case s[3] == 255:
			copy(d, s)
		case binary.LittleEndian.Uint32(s) != 0:
			// Match image/draw's 16-bit source-over rounding.
			k := uint32(255-s[3]) * 0x101
			for j := range 4 {
				d[j] = uint8((uint32(d[j])*k/255 + uint32(s[j])*0x101) >> 8)
			}
		}
	}
}

// Glow is an image with colors greater than their alpha, as a WebGL canvas
// may have: they add to what is behind them.
type Glow struct{ *image.RGBA }

// glow draws a Glow to fill r. Package draw's colors would overflow.
func (p *painter) glow(dst, img *image.RGBA, r image.Rectangle) {
	vis := r.Intersect(dst.Bounds())
	at := img.Rect.Min.Add(vis.Min.Sub(r.Min))
	if r.Size() != img.Rect.Size() {
		im := image.NewRGBA(vis)
		scaleBilinear(im, vis, r, img, 255, true)
		img, at = im, vis.Min
	}
	alpha := uint32(math.Round(p.alpha * 255))
	for y := range vis.Dy() {
		s := img.Pix[img.PixOffset(at.X, at.Y+y):][:4*vis.Dx()]
		d := dst.Pix[dst.PixOffset(vis.Min.X, vis.Min.Y+y):][:len(s)]
		for ; len(s) >= 4 && len(d) >= 4; s, d = s[4:], d[4:] {
			k := 255 - div255(uint32(s[3])*alpha)
			a := 255 - k + div255(uint32(d[3])*k)
			for i := range 3 {
				d[i] = uint8(min(div255(uint32(s[i])*alpha)+div255(uint32(d[i])*k), a))
			}
			d[3] = uint8(a)
		}
	}
}

// scaledImage returns an image scaled to w×h device pixels, or nil for
// one that is not kept. Bilinear scaling can paint a slice directly, so
// keep it only for still images in a cache shared between frames.
func (p *painter) scaledImage(img image.Image, w, h int, still, bilinear bool) *image.RGBA {
	if bilinear && (!still || p.opt.Cache == nil || w > repaintLimit/h) {
		return nil
	}
	k, ok := imageKey(img, w, h)
	if !ok || w > scaledLimit/h {
		return nil
	}
	return p.cache(still).get(k, nil, func() *image.RGBA {
		if bilinear {
			tile := image.NewRGBA(image.Rect(0, 0, w, h))
			scaleBilinear(tile, tile.Rect, tile.Rect, img, 255, true)
			return tile
		}
		return downscale(img, w, h)
	})
}

// scaledLimit is the size of the largest image scaled whole: of a larger
// one only the part painted is.
const scaledLimit = 4 << 20

// svgImage renders an SVG image at a size in device pixels, once per
// image painted, or once for all of them if it is still and has a Cache.
// Callbacks read the page's styles, so painters render the images that
// have them one at a time.
func (p *painter) svgImage(sv *SVG, w, h int, still bool) *image.RGBA {
	return p.cache(still || sv.Sig != 0).get(svgKey(sv, w, h), sv.SigOf, func() *image.RGBA {
		if sv.Props != nil {
			p.sh.svg.Lock()
			defer p.sh.svg.Unlock()
		}
		return sv.Render(w, h)
	})
}

// controlFont returns the font and size (device px) of a control's text.
func (p *painter) controlFont(st *layout.Style) (*font.Font, bool, float64) {
	f, obl := st.Font()
	return f, obl, st.FontSize * p.s
}

// centeredBaseline returns the baseline that centers a line of text
// vertically in r.
func (p *painter) centeredBaseline(f *font.Font, size float64, r frect) float64 {
	m := f.Metrics(size)
	return r.y0 + math.Round((r.h()-(m.Ascent+m.Descent))/2) + m.Ascent
}

func (p *painter) input(dst *image.RGBA, b *layout.Box, r frect) {
	n := b.Node
	typ, _ := attr(n, "type")
	typ = strings.ToLower(strings.TrimSpace(typ))
	st := b.Style
	switch typ {
	case "hidden", "color": // (a color's swatch is a box)
		return
	case "checkbox", "radio":
		checked := false
		if p.opt.Checked != nil {
			checked = p.opt.Checked(n)
		} else {
			_, checked = attr(n, "checked")
		}
		if st.NativeAppearance {
			p.checkbox(dst, r, typ == "radio", checked, st)
		}
		return
	case "range":
		p.slider(dst, b, newHframe(st, r))
		return
	case "image":
		if alt, ok := attr(n, "alt"); ok {
			p.textBlock(dst, b, r, alt)
		}
		return
	}
	if st.Date != nil {
		p.dateField(dst, b, r)
		return
	}
	text := st.ShownText()
	if text == "" {
		return
	}
	f, obl, size := p.controlFont(st)
	c := st.TextColor()
	if st.ControlPlaceholder {
		c = st.PlaceholderColor
	}
	y := p.centeredBaseline(f, size, r)
	x := r.x0
	switch typ {
	case "submit", "reset", "button":
		w := measure(f, size, text)
		x = r.x0 + math.Max(0, (r.w()-w)/2)
	}
	clip := dst.SubImage(r.inset(0, -1, 0, -1).snap()).(*image.RGBA)
	p.drawString(clip, text, f, obl, size, st, x, y, 0, p.col(c))
}

func measure(f *font.Font, size float64, s string) float64 {
	return f.Measure(s, size)
}

func uniformRadii(v float64) radii { return radii{{v, v}, {v, v}, {v, v}, {v, v}} }

// strokeRounded draws the outline of a rounded rectangle.
func (p *painter) strokeRounded(dst *image.RGBA, r frect, rad radii, c color.NRGBA, w float64) {
	var pa path
	pa.roundRect(r, rad, false)
	pa.roundRect(r.inset(w, w, w, w), rad.shrink(w, w, w, w), true)
	p.fillPath(dst, &pa, c)
}

// hflip mirrors a rectangle laid out left to right in a horizontal
// control's content box r when the control is right to left, as Chrome
// mirrors a slider, a meter, a menu list's chevron or a file input's
// button.
func hflip(st *layout.Style, r, f frect) frect {
	if st.RTL {
		f.x0, f.x1 = r.x0+r.x1-f.x1, r.x0+r.x1-f.x0
	}
	return f
}

func (p *painter) selectBox(dst *image.RGBA, b *layout.Box, r frect) {
	st := b.Style
	f, obl, size := p.controlFont(st)
	text := st.ShownText()
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	y := p.centeredBaseline(f, size, r)
	if !st.MenuList {
		// appearance: none: just the text, from the content box's start
		if text != "" {
			x := r.x0
			if st.RTL {
				x = r.x1 - measure(f, size, text)
			}
			p.drawString(clip, text, f, obl, size, st, x, y, 0, p.col(st.TextColor()))
		}
		return
	}
	// Chrome's menu list (Mac): the text 4px in, a chevron in the 12px
	// after it (mirrored, right to left)
	textR := hflip(st, r, frect{r.x0, r.y0, r.x1 - 12*p.zs(st), r.y1})
	if text != "" && !textR.empty() {
		clip := dst.SubImage(textR.snap()).(*image.RGBA)
		x := r.x0 + 4*p.zs(st)
		if st.RTL {
			x = r.x1 - 4*p.zs(st) - measure(f, size, text)
		}
		p.drawString(clip, text, f, obl, size, st, x, y, 0, p.col(st.TextColor()))
	}
	// the chevron: 45° arms 3.6px wide, a 2px stroke, its apex 6.5px
	// before the content box's end and 1.3px below the middle
	w, k := 3.6*p.zs(st), p.zs(st) // half width, half stroke
	cx, cy := r.x1-6.5*p.zs(st), (r.y0+r.y1)/2
	if st.RTL {
		cx = r.x0 + 6.5*p.zs(st)
	}
	ty := cy - 2.3*p.zs(st)
	d := k / math.Sqrt2
	var pa path
	pa.moveTo(cx-w+d, ty-d)
	pa.lineTo(cx, ty+w-k*math.Sqrt2)
	pa.lineTo(cx+w-d, ty-d)
	pa.lineTo(cx+w+d, ty+d)
	pa.lineTo(cx, ty+w+k*math.Sqrt2)
	pa.lineTo(cx-w-d, ty+d)
	pa.close()
	p.fillPath(dst, &pa, p.col(st.Color))
}

// textField paints the same lines used by hit testing, including the
// empty line after a final newline. Selection offsets refer to the value,
// so a placeholder always has its caret at offset zero.
func (p *painter) textField(dst *image.RGBA, b *layout.Box, r frect) {
	st, field := b.Style, b.Field
	if r.empty() || field.LineHeight <= 0 {
		return
	}
	if st.WritingMode.Vertical() {
		p.vTextField(dst, b, r)
		return
	}
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	f, obl, size := p.controlFont(st)
	m := f.Metrics(size)
	lh := field.LineHeight * p.s
	sx, sy := b.ScrollOffset()
	x, y := r.x0-sx*p.s, r.y0-sy*p.s
	if b.Node.Data == "input" {
		y += (r.h() - lh) / 2
	}
	col := st.TextColor()
	if st.ControlPlaceholder {
		col = st.PlaceholderColor
	}
	sel := p.opt.Selection
	focused := sel.Node == b.Node
	caret := field.LineAt(sel.End)
	for i, line := range field.Lines {
		top := y + float64(i)*lh
		if top >= r.y1 {
			break
		}
		if top+lh <= r.y0 {
			continue
		}
		at := func(offset int) float64 { return x + line.XAt(offset)*p.s }
		runs := line.Runs()
		if focused && sel.Start < sel.End && sel.End > line.Start && sel.Start <= line.End {
			brk := sel.End > line.End && i+1 < len(field.Lines) && field.Lines[i+1].Start > line.End
			if runs == nil {
				end := at(sel.End)
				if brk {
					end += size / 3 // the selected line break
				}
				fillRect(clip, frect{at(sel.Start), top, end, top + lh}.snap(), p.col(color.NRGBA{64, 145, 255, 112}))
			} else {
				spans := line.Spans(sel.Start, sel.End)
				if brk {
					// at the paragraph's end: the left in right to left
					e := fieldBreakSpan(line, runs, st.RTL, st.FontSize/3)
					spans = append(spans, e)
				}
				for _, sp := range spans {
					fillRect(clip, frect{x + sp[0]*p.s, top, x + sp[1]*p.s, top + lh}.snap(), p.col(color.NRGBA{64, 145, 255, 112}))
				}
			}
		}
		ascent := math.Floor((lh - m.Ascent - m.Descent) / 2)
		if runs == nil {
			p.drawString(clip, line.Text, f, obl, size, st, at(line.Start), top+ascent+m.Ascent, 0, p.col(col))
		}
		for _, run := range runs {
			// a bidirectional line's runs, from its left end
			if run.RTL {
				p.drawTextRTL(clip, run.Text, 0, f, obl, size, st, x+run.X*p.s, top+ascent+m.Ascent, run.W*p.s, 0, p.col(col))
			} else {
				p.drawString(clip, run.Text, f, obl, size, st, x+run.X*p.s, top+ascent+m.Ascent, 0, p.col(col))
			}
		}
		if focused && sel.Start == sel.End && i == caret {
			w := math.Max(1, math.Round(p.zs(st)))
			left := math.Min(at(sel.End), r.x1-w)
			fillRect(clip, frect{left, top + ascent, left + w, top + ascent + m.Ascent + m.Descent}.snap(), p.col(st.CaretColor))
		}
	}
}

// fieldBreakSpan returns where a bidirectional field line shows its
// selected line break, w CSS px at the paragraph's end: after its
// right end, or before its left end when right to left.
func fieldBreakSpan(line layout.FieldLine, runs []layout.FieldRun, rtl bool, w float64) [2]float64 {
	if rtl {
		x := line.XAt(line.End)
		if len(runs) > 0 {
			x = runs[0].X
		}
		return [2]float64{x - w, x}
	}
	x := line.XAt(line.End)
	if n := len(runs); n > 0 {
		x = runs[n-1].X + runs[n-1].W
	}
	return [2]float64{x, x + w}
}

// textBlock draws wrapped alt text in a rectangle.
func (p *painter) textBlock(dst *image.RGBA, b *layout.Box, r frect, text string) {
	st := b.Style
	if text == "" || r.empty() {
		return
	}
	f, obl, size := p.controlFont(st)
	c := st.TextColor()
	m := f.Metrics(size)
	lh := m.LineHeight
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	y := r.y0 + m.Ascent + math.Floor((lh-(m.Ascent+m.Descent))/2)
	for _, para := range strings.Split(text, "\n") {
		words := strings.Fields(para)
		line := ""
		flush := func() {
			p.drawString(clip, line, f, obl, size, st, r.x0, y, 0, p.col(c))
			y += lh
			line = ""
		}
		if len(words) == 0 {
			y += lh
		}
		for _, w := range words {
			try := w
			if line != "" {
				try = line + " " + w
			}
			if line != "" && measure(f, size, try) > r.w() {
				flush()
				try = w
			}
			line = try
		}
		if line != "" {
			flush()
		}
		if y-m.Ascent > r.y1 {
			break
		}
	}
}

// marker paints a list item's outside marker.
func (p *painter) marker(dst *image.RGBA, b *layout.Box) {
	mk := b.Marker
	if mk == nil {
		return
	}
	st := mk.Style
	if st == nil {
		st = b.Style
	}
	if st.Visibility != layout.Visible {
		return
	}
	c := p.col(st.Color)
	if mk.Image {
		if p.opt.URLImage != nil {
			if img := p.opt.URLImage(st.ListStyleImage); img != nil && !img.Bounds().Empty() {
				p.drawImage(dst, img, p.frect(b, mk.BulletR), true)
			}
		}
		return
	}
	if mk.Bullet != 0 {
		r := p.frect(b, mk.BulletR)
		switch mk.Bullet {
		case '▸', '▾':
			p.disclosure(dst, r, mk, c)
		case '▪':
			fillRect(dst, r.snap(), c)
		case '◦':
			var pa path
			lw := math.Max(1, p.zs(st))
			h := lw / 2 // (the line is centered on the disc's edge)
			pa.ellipse(r.inset(-h, -h, -h, -h), false)
			pa.ellipse(r.inset(h, h, h, h), true)
			p.fillPath(dst, &pa, c)
		default:
			var pa path
			pa.ellipse(r, false)
			p.fillPath(dst, &pa, c)
		}
		return
	}
	if mk.Text == "" || mk.Font == nil {
		return
	}
	if mk.Vertical {
		p.drawVertical(dst, mk.Text, mk.Font, mk.Oblique, mk.Size*p.s, st, p.fx(b, mk.X), p.fy(b, mk.Y), 0, 0, c)
		return
	}
	p.drawString(dst, mk.Text, mk.Font, mk.Oblique, mk.Size*p.s, nil, p.fx(b, mk.X), p.fy(b, mk.Y), 0, c)
}

// disclosure draws the triangle of a <summary>'s marker in r: down when
// open, else to where the line runs.
func (p *painter) disclosure(dst *image.RGBA, r frect, mk *layout.Marker, c color.NRGBA) {
	st := mk.Style
	down, back := mk.Bullet == '▾', false
	if st.WritingMode.Vertical() {
		down = !down
		if down {
			back = st.RTL != (st.WritingMode == layout.SidewaysLR) // up
		} else {
			back = st.WritingMode == layout.VerticalRL || st.WritingMode == layout.SidewaysRL // left
		}
	} else if !down {
		back = st.RTL
	}
	const a, b = 0.07, 0.93
	pts := [3][2]float64{{0, 0}, {0.86, 0.5}, {0, 1}}
	if down {
		pts = [3][2]float64{{0, a}, {0.5, b}, {1, a}}
	}
	var pa path
	for i, v := range pts {
		if back && down {
			v[1] = 1 - v[1]
		} else if back {
			v[0] = 1 - v[0]
		}
		x, y := r.x0+v[0]*r.w(), r.y0+v[1]*r.h()
		if i == 0 {
			pa.moveTo(x, y)
		} else {
			pa.lineTo(x, y)
		}
	}
	pa.close()
	p.fillPath(dst, &pa, c)
}

// parseHex parses #rrggbb (the value of a color input).
func parseHex(s string) color.NRGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return color.NRGBA{A: 0xff}
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.NRGBA{A: 0xff}
	}
	return color.NRGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xff}
}

// dateField draws a date or time input as Chrome does: its fields, the one
// with the focus highlighted, and the icon of the picker's button.
func (p *painter) dateField(dst *image.RGBA, b *layout.Box, r frect) {
	st := b.Style
	d, at := st.Date, b.DateField()
	if at == nil {
		return
	}
	f, obl, size := p.controlFont(st)
	x := func(v float64) float64 { return r.x0 + v*p.s }
	y := func(v float64) float64 { return r.y0 + v*p.s }
	dev := func(v layout.Rect) frect { return frect{x(v.X), y(v.Y), x(v.Right()), y(v.Bottom())} }
	clip := dst.SubImage(frect{x(at.Edit.X), r.y0, x(at.Edit.Right()), r.y1}.snap()).(*image.RGBA)
	fillRect(clip, dev(at.Edit).snap(), p.col(d.Edit.BgColor))
	fillRect(clip, dev(at.Inner).snap(), p.col(d.Inner.BgColor))
	base := math.Round(y(at.Baseline))
	for i, part := range d.Parts {
		c, box := part.Color, dev(at.Part(d, i))
		fillRect(clip, box.snap(), p.col(part.BgColor))
		if i == d.At {
			c = d.MarkText
			fillRect(clip, box.snap(), p.col(d.Mark))
		}
		if d.All {
			fillRect(clip, box.snap(), p.col(DefaultHighlight))
		}
		p.drawString(clip, part.Text, f, obl, size, st, box.x0+part.Padding[layout.Left]*p.s, base, 0, p.col(c))
	}
	if bt := at.Button; d.Button && bt.W > 0 && d.At == len(d.Parts) {
		box := frect{x(bt.X), y(bt.Y), x(bt.X + bt.W), y(bt.Y + bt.H)}
		ring := color.NRGBA{16, 16, 16, 255}
		if st.DarkScheme {
			ring = color.NRGBA{255, 255, 255, 255}
		}
		p.strokeRounded(dst, frect{box.x0 - p.zs(st), box.y0 - p.zs(st), box.x1 + p.zs(st), box.y1 + p.zs(st)}, uniformRadii(p.zs(st)), p.col(ring), 2*math.Max(1, math.Round(p.zs(st)/2)))
	}
}

// dateIcon draws the icon of a date picker's button, a calendar, or a time
// picker's, a clock (Chrome's, 24 units to size), as large as fits in r.
func (p *painter) dateIcon(dst *image.RGBA, r frect, clock bool, st *layout.Style) {
	c := color.NRGBA{A: 255}
	if st.DarkScheme {
		c = color.NRGBA{255, 255, 255, 255}
	}
	var pa path
	// (a background image of whole pixels, the calendar 16 wide and 15 high)
	x, y := math.Round(r.x0), math.Round(r.y0)
	w, h := math.Round(r.x1)-x, math.Round(r.y1)-y
	size := math.Min(w, h)
	if !clock {
		size = math.Min(math.Round(w*15/16), h)
		x += (math.Round(size*16/15) - size) / 2
	}
	k := size / 24
	poly := func(xy ...float64) {
		pa.moveTo(x+xy[0]*k, y+xy[1]*k)
		for i := 2; i < len(xy); i += 2 {
			pa.lineTo(x+xy[i]*k, y+xy[i+1]*k)
		}
		pa.close()
	}
	box := func(x0, y0, x1, y1 float64) frect { return frect{x + x0*k, y + y0*k, x + x1*k, y + y1*k} }
	if clock {
		pa.ellipse(box(2, 2, 22, 22), false)
		pa.ellipse(box(4, 4, 20, 20), true)
		p.fillPath(dst, &pa, p.col(c))
		pa = path{}
		poly(12.5, 7, 11, 7, 11, 13, 16.25, 16.15, 17, 14.92, 12.5, 12.25)
	} else {
		pa.roundRect(box(2, 3, 22, 23), uniformRadii(2*k), false)
		pa.roundRect(box(4, 8, 20, 21), uniformRadii(0), true)
		p.fillPath(dst, &pa, p.col(c))
		pa = path{}
		poly(5, 1, 7, 1, 7, 4, 5, 4)
		poly(17, 1, 19, 1, 19, 4, 17, 4)
	}
	p.fillPath(dst, &pa, p.col(c))
}
