package paint

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/draw"
	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

var (
	controlGray  = color.NRGBA{0x76, 0x76, 0x76, 0xff}
	controlBlue  = color.NRGBA{0x00, 0x75, 0xff, 0xff}
	controlTrack = color.NRGBA{0xef, 0xef, 0xef, 0xff}
	meterGreen   = color.NRGBA{0x10, 0x7c, 0x10, 0xff}
	white        = color.NRGBA{0xff, 0xff, 0xff, 0xff}
)

// controlColors are the colors Chrome paints its native form controls
// in, in a color scheme.
type controlColors struct {
	border      color.NRGBA // of text fields, menu lists, checkboxes and radio buttons
	button      color.NRGBA // a button's border
	buttonFace  color.NRGBA // a file input's button
	fill        color.NRGBA // of checkboxes, radio buttons and menu lists
	accent      color.NRGBA // checked, and the value of sliders and progress bars
	mark        color.NRGBA // the check mark
	track       color.NRGBA // of sliders, progress bars and meters
	trackBorder color.NRGBA
	meter       color.NRGBA // a meter's value
}

var (
	lightControls = controlColors{border: controlGray, button: controlGray, buttonFace: controlTrack, fill: white,
		accent: controlBlue, mark: white, track: controlTrack, trackBorder: color.NRGBA{0xb2, 0xb2, 0xb2, 0xff},
		meter: color.NRGBA{0x10, 0x7c, 0x10, 0xff}}
	darkControls = controlColors{border: color.NRGBA{0x85, 0x85, 0x85, 0xff}, button: color.NRGBA{0x6b, 0x6b, 0x6b, 0xff},
		buttonFace: color.NRGBA{0x6b, 0x6b, 0x6b, 0xff}, fill: color.NRGBA{0x3b, 0x3b, 0x3b, 0xff},
		accent: color.NRGBA{0x99, 0xc8, 0xff, 0xff}, mark: color.NRGBA{0x3b, 0x3b, 0x3b, 0xff},
		track: color.NRGBA{0x3b, 0x3b, 0x3b, 0xff}, trackBorder: color.NRGBA{0x85, 0x85, 0x85, 0xff},
		meter: color.NRGBA{0x74, 0xb3, 0x74, 0xff}}
)

// controls returns the colors of a native control with style st: those of
// its color scheme.
func controls(st *layout.Style) *controlColors {
	if st != nil && st.DarkScheme {
		return &darkControls
	}
	return &lightControls
}

func attr(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

// replaced paints the content of a replaced element.
func (p *painter) replaced(dst *image.RGBA, b *layout.Box) {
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
	case b.Style.ContentImage != "" && p.opt.URLImage != nil:
		img = p.opt.URLImage(b.Style.ContentImage)
	case n != nil && p.opt.Image != nil:
		img = p.opt.Image(n)
		still = n.Namespace == "" && n.Data == "img"
	}
	if img != nil && !img.Bounds().Empty() {
		p.drawFitted(dst, img, cr, b.Style, still)
		return
	}
	if n == nil {
		return
	}
	if b.Field != nil {
		p.textField(dst, b, cr)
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
		p.bar(dst, b, cr)
	case "img":
		if alt, ok := attr(n, "alt"); ok && alt != "" && cb.W > 0 && cb.H > 0 {
			p.textBlock(dst, b, cr, alt)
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
	if dr.Empty() || !dr.Overlaps(dst.Bounds()) {
		return
	}
	if sv, ok := img.(*SVG); ok {
		img = p.svgImage(sv, dr.Dx(), dr.Dy(), still)
	}
	sb := img.Bounds()
	var opts *draw.Options
	if p.alpha < 1 {
		opts = &draw.Options{DstMask: image.NewUniform(color.Alpha{A: uint8(math.Round(p.alpha * 255))})}
	}
	if dr.Dx() == sb.Dx() && dr.Dy() == sb.Dy() {
		if opts != nil {
			draw.DrawMask(dst, dr, img, sb.Min, opts.DstMask, image.Point{}, draw.Over)
		} else {
			draw.Draw(dst, dr, img, sb.Min, draw.Over)
		}
		return
	}
	vis := dr.Intersect(dst.Bounds())
	fx := float64(sb.Dx()) / float64(dr.Dx())
	fy := float64(sb.Dy()) / float64(dr.Dy())
	if fx <= 2 && fy <= 2 {
		// the whole image mapped onto dr, of which only the visible
		// pixels are computed: the same pixels whatever part is painted
		draw.ApproxBiLinear.Scale(dst.SubImage(vis).(*image.RGBA), dr, img, sb, draw.Over, opts)
		return
	}
	if im := p.scaledImage(img, dr.Dx(), dr.Dy(), still); im != nil {
		p.drawImage(dst, im, r, still)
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

// scaledImage returns an image scaled down to w×h device pixels, or nil
// for one that is not kept (see scaledLimit).
func (p *painter) scaledImage(img image.Image, w, h int, still bool) *image.RGBA {
	k, ok := imageKey(img, w, h)
	if !ok || w*h > scaledLimit {
		return nil
	}
	return p.cache(still).get(k, nil, func() *image.RGBA {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Rect, img, img.Bounds(), draw.Src, nil)
		return dst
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
		if sv.Prop != nil {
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
	case "hidden":
		return
	case "checkbox", "radio":
		checked := false
		if p.opt.Checked != nil {
			checked = p.opt.Checked(n)
		} else {
			_, checked = attr(n, "checked")
		}
		p.checkbox(dst, r, typ == "radio", checked, controls(st))
		return
	case "range":
		p.rangeControl(dst, b, r)
		return
	case "color":
		v, _ := attr(n, "value")
		c := parseHex(v)
		// Chrome's swatch: 4px and 2px in, with a 1px gray border
		box := r.inset(4*p.s, 2*p.s, 4*p.s, 2*p.s).snap()
		fillRect(dst, box, p.col(color.NRGBA{0x77, 0x77, 0x77, 0xff}))
		bw := int(math.Max(1, math.Round(p.s)))
		fillRect(dst, box.Inset(bw), p.col(c))
		return
	case "file":
		// the button at the inline start, then the file's name
		f, obl, size := p.controlFont(st)
		y := p.centeredBaseline(f, size, r)
		btn := "Choose File"
		bw := measure(f, size, btn) + 12*p.s
		bh := math.Min(r.h(), size*1.4)
		br := hflip(st, r, frect{r.x0, r.y0 + (r.h()-bh)/2, r.x0 + bw, r.y0 + (r.h()+bh)/2})
		cc := controls(st)
		p.fillRounded(dst, br, uniformRadii(2*p.s), p.col(cc.buttonFace))
		p.strokeRounded(dst, br, uniformRadii(2*p.s), p.col(cc.button), math.Max(1, p.s))
		p.drawString(dst, btn, f, obl, size, nil, br.x0+6*p.s, y, 0, p.col(st.Color))
		text := st.ControlText
		if text == "" {
			text = "No file chosen"
		}
		clip := dst.SubImage(r.snap()).(*image.RGBA)
		x := br.x1 + 4*p.s
		if st.RTL {
			x = br.x0 - 4*p.s - measure(f, size, text)
		}
		p.drawString(clip, text, f, obl, size, nil, x, y, 0, p.col(st.Color))
		return
	case "image":
		if alt, ok := attr(n, "alt"); ok {
			p.textBlock(dst, b, r, alt)
		}
		return
	}
	if format, _ := layout.DateFieldFormat(typ); format != "" {
		p.dateField(dst, b, r, dateDisplay(typ, st.ControlText, format), typ == "time")
		return
	}
	text := st.ControlText
	if text == "" {
		return
	}
	f, obl, size := p.controlFont(st)
	c := st.Color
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

// checkbox draws a checkbox or radio button in Chrome's look.
func (p *painter) checkbox(dst *image.RGBA, r frect, radio, checked bool, cc *controlColors) {
	sz := math.Min(r.w(), r.h())
	if sz <= 0 {
		return
	}
	box := frect{r.x0 + (r.w()-sz)/2, r.y0 + (r.h()-sz)/2, 0, 0}
	box.x1, box.y1 = box.x0+sz, box.y0+sz
	lw := math.Max(1, p.s)
	rad := uniformRadii(2 * p.s)
	if radio {
		rad = uniformRadii(sz / 2)
	}
	if !checked {
		p.fillRounded(dst, box, rad, p.col(cc.fill))
		p.strokeRounded(dst, box, rad, p.col(cc.border), lw)
		return
	}
	if radio {
		p.fillRounded(dst, box, rad, p.col(cc.fill))
		p.strokeRounded(dst, box, rad, p.col(cc.accent), lw)
		in := box.inset(sz*0.25, sz*0.25, sz*0.25, sz*0.25)
		p.fillRounded(dst, in, uniformRadii(in.w()/2), p.col(cc.accent))
		return
	}
	p.fillRounded(dst, box, rad, p.col(cc.accent))
	// the check mark
	var pa path
	w := sz * 0.12
	x0, y0 := box.x0+sz*0.22, box.y0+sz*0.52
	x1, y1 := box.x0+sz*0.42, box.y0+sz*0.72
	x2, y2 := box.x0+sz*0.80, box.y0+sz*0.30
	pa.moveTo(x0-w*0.7, y0+w*0.7)
	pa.lineTo(x0+w*0.7, y0-w*0.7)
	pa.lineTo(x1, y1-w*1.4)
	pa.lineTo(x2-w*0.7, y2-w*0.7)
	pa.lineTo(x2+w*0.7, y2+w*0.7)
	pa.lineTo(x1, y1+w*0.6)
	pa.close()
	p.fillPath(dst, &pa, p.col(cc.mark))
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

// rangeControl paints a slider, its minimum at the inline start.
func (p *painter) rangeControl(dst *image.RGBA, b *layout.Box, r frect) {
	frac := rangeFraction(b.Node, b.Style)
	st := b.Style
	th := 4 * p.s
	cy := (r.y0 + r.y1) / 2
	thumb := 16 * p.s
	track := frect{r.x0, cy - th/2, r.x1, cy + th/2}
	tx := r.x0 + thumb/2 + frac*(r.w()-thumb)
	cc := controls(st)
	p.fillRounded(dst, hflip(st, r, frect{track.x0, track.y0, tx, track.y1}), uniformRadii(th/2), p.col(cc.accent))
	rest := hflip(st, r, frect{tx, track.y0, track.x1, track.y1})
	p.fillRounded(dst, rest, uniformRadii(th/2), p.col(cc.track))
	p.strokeRounded(dst, rest, uniformRadii(th/2), p.col(cc.trackBorder), math.Max(1, p.s))
	tr := hflip(st, r, frect{tx - thumb/2, cy - thumb/2, tx + thumb/2, cy + thumb/2})
	p.fillRounded(dst, tr, uniformRadii(thumb/2), p.col(cc.accent))
}

// rangeFraction returns where a range input's value is between its
// minimum and maximum (0 to 1): its current value, which the style
// carries, else its value attribute.
func rangeFraction(n *html.Node, st *layout.Style) float64 {
	lo, hi, v := 0.0, 100.0, 50.0
	if s, ok := attr(n, "min"); ok {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			lo = f
		}
	}
	if s, ok := attr(n, "max"); ok {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			hi = f
		}
	}
	v = lo + (hi-lo)/2
	s, ok := attr(n, "value")
	if st.ControlText != "" {
		s, ok = st.ControlText, true // its current value
	}
	if ok {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			v = f
		}
	}
	frac := 0.5
	if hi > lo {
		frac = math.Max(0, math.Min(1, (v-lo)/(hi-lo)))
	}
	return frac
}

func (p *painter) bar(dst *image.RGBA, b *layout.Box, r frect) {
	n := b.Node
	frac, determinate := barFraction(n)
	rad := uniformRadii(math.Min(r.h()/2, 5*p.s))
	cc := controls(b.Style)
	fill := cc.accent
	if n.Data == "meter" {
		fill = cc.meter
		rad = uniformRadii(math.Min(r.h()/2, 2*p.s))
	}
	p.fillRounded(dst, r, rad, p.col(cc.track))
	p.strokeRounded(dst, r, rad, p.col(cc.trackBorder), math.Max(1, p.s))
	if !determinate {
		return // indeterminate
	}
	if frac > 0 {
		// filled from the inline start
		fr := r
		fr.x1 = r.x0 + r.w()*frac
		p.fillRounded(dst, hflip(b.Style, r, fr), rad, p.col(fill))
	}
}

// barFraction returns how full a meter or progress bar is (0 to 1), and
// false for an indeterminate progress bar.
func barFraction(n *html.Node) (float64, bool) {
	val, hasVal := attr(n, "value")
	v, _ := strconv.ParseFloat(strings.TrimSpace(val), 64)
	lo, hi := 0.0, 1.0
	if s, ok := attr(n, "min"); ok && n.Data == "meter" {
		lo, _ = strconv.ParseFloat(s, 64)
	}
	if s, ok := attr(n, "max"); ok {
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
			hi = f
		}
	}
	frac := 0.0
	if hi > lo {
		frac = math.Max(0, math.Min(1, (v-lo)/(hi-lo)))
	}
	return frac, n.Data != "progress" || hasVal
}

func (p *painter) selectBox(dst *image.RGBA, b *layout.Box, r frect) {
	st := b.Style
	f, obl, size := p.controlFont(st)
	text := st.ControlText
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	if listBox(b.Node) {
		// a list box: the options, one per line
		m := f.Metrics(size)
		y := r.y0 + m.Ascent
		// a row per option, as layout sizes them: line-height normal, at
		// least 1.2em, and 1px of padding below
		row := math.Max(m.LineHeight, 1.2*size) + p.s
		for _, o := range options(b.Node) {
			// 2px from the inline start
			x := r.x0 + 2*p.s
			if st.RTL {
				x = r.x1 - 2*p.s - measure(f, size, o)
			}
			p.drawString(clip, o, f, obl, size, nil, x, y, 0, p.col(st.Color))
			y += row
			if y-m.Ascent > r.y1 {
				break
			}
		}
		return
	}
	y := p.centeredBaseline(f, size, r)
	if !st.MenuList {
		// appearance: none: just the text, from the content box's start
		if text != "" {
			x := r.x0
			if st.RTL {
				x = r.x1 - measure(f, size, text)
			}
			p.drawString(clip, text, f, obl, size, st, x, y, 0, p.col(st.Color))
		}
		return
	}
	// Chrome's menu list (Mac): the text 4px in, a chevron in the 12px
	// after it (mirrored, right to left)
	textR := hflip(st, r, frect{r.x0, r.y0, r.x1 - 12*p.s, r.y1})
	if text != "" && !textR.empty() {
		clip := dst.SubImage(textR.snap()).(*image.RGBA)
		x := r.x0 + 4*p.s
		if st.RTL {
			x = r.x1 - 4*p.s - measure(f, size, text)
		}
		p.drawString(clip, text, f, obl, size, st, x, y, 0, p.col(st.Color))
	}
	// the chevron: 45° arms 3.6px wide, a 2px stroke, its apex 6.5px
	// before the content box's end and 1.3px below the middle
	w, k := 3.6*p.s, p.s // half width, half stroke
	cx, cy := r.x1-6.5*p.s, (r.y0+r.y1)/2
	if st.RTL {
		cx = r.x0 + 6.5*p.s
	}
	ty := cy - 2.3*p.s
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

// listBox reports whether a select shows its options as a list box.
func listBox(n *html.Node) bool {
	_, multiple := attr(n, "multiple")
	if sz, ok := attr(n, "size"); ok {
		if v, err := strconv.Atoi(sz); err == nil && v > 1 {
			multiple = true
		}
	}
	return multiple
}

func options(n *html.Node) []string {
	var out []string
	var walk func(c *html.Node)
	walk = func(c *html.Node) {
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			if ch.Data == "option" {
				var sb strings.Builder
				for t := ch.FirstChild; t != nil; t = t.NextSibling {
					if t.Type == html.TextNode {
						sb.WriteString(t.Data)
					}
				}
				out = append(out, strings.Join(strings.Fields(sb.String()), " "))
			} else if ch.Data == "optgroup" {
				walk(ch)
			}
		}
	}
	walk(n)
	return out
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
	col := st.Color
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
				p.drawTextRTL(clip, run.Text, f, obl, size, st, x+run.X*p.s, top+ascent+m.Ascent, run.W*p.s, 0, p.col(col))
			} else {
				p.drawString(clip, run.Text, f, obl, size, st, x+run.X*p.s, top+ascent+m.Ascent, 0, p.col(col))
			}
		}
		if focused && sel.Start == sel.End && i == caret {
			w := math.Max(1, math.Round(p.s))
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
	c := st.Color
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
	if st.ListStyleImage != "" && p.opt.URLImage != nil {
		if img := p.opt.URLImage(st.ListStyleImage); img != nil && !img.Bounds().Empty() {
			w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
			x := p.fx(b, mk.X) - (w+8)*p.s
			y := p.fy(b, mk.Y) - h*p.s
			p.drawImage(dst, img, frect{x, y, x + w*p.s, y + h*p.s}, true)
			return
		}
	}
	if mk.Bullet != 0 {
		r := p.frect(b, mk.BulletR)
		switch mk.Bullet {
		case '▪':
			fillRect(dst, r.snap(), c)
		case '◦':
			var pa path
			lw := math.Max(1, p.s)
			pa.ellipse(r, false)
			pa.ellipse(r.inset(lw, lw, lw, lw), true)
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

// dateField draws a date or time input as Chrome does: its fields (the
// value, or the placeholder format) and the picker's icon, a calendar or
// for times a clock.
func (p *painter) dateField(dst *image.RGBA, b *layout.Box, r frect, text string, clock bool) {
	st := b.Style
	f, obl, size := p.controlFont(st)
	y := p.centeredBaseline(f, size, r)
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	p.drawString(clip, text, f, obl, size, st, r.x0+p.s, y, 0, p.col(st.Color))
	// the icon, about 11x12, 2px before the content box's end
	cy := (r.y0 + r.y1) / 2
	p.dateIcon(dst, frect{r.x1 - 13*p.s, cy - 6*p.s, r.x1 - 2*p.s, cy + 6*p.s}, cy, clock, p.col(st.Color))
}

// dateIcon draws a date picker's calendar icon in ic, or a time
// picker's clock, centered on cy.
func (p *painter) dateIcon(dst *image.RGBA, ic frect, cy float64, clock bool, c color.NRGBA) {
	lw := math.Max(1, math.Round(p.s))
	if clock {
		ic = frect{ic.x0, cy - 5.5*p.s, ic.x1, cy + 5.5*p.s}
		p.strokeRounded(dst, ic, uniformRadii(ic.w()/2), c, lw)
		cx := (ic.x0 + ic.x1) / 2
		fillRect(dst, frect{cx - lw/2, cy - 3.5*p.s, cx + lw/2, cy + lw/2}.snap(), c)
		fillRect(dst, frect{cx - lw/2, cy - lw/2, cx + 2.5*p.s, cy + lw/2}.snap(), c)
		return
	}
	p.strokeRounded(dst, ic, uniformRadii(p.s), c, lw)
	fillRect(dst, frect{ic.x0, ic.y0, ic.x1, ic.y0 + 3*p.s}.snap(), c)
}

// dateDisplay returns the text a date or time input shows for its value,
// formatted for en-US like Chrome, or the placeholder format when the
// value is empty or not valid for the type.
func dateDisplay(typ, v, format string) string {
	num := func(s string, lo, hi int) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= lo && n <= hi
	}
	clock := func(s string) (string, bool) {
		if len(s) < 5 || s[2] != ':' {
			return "", false
		}
		h, ok1 := num(s[:2], 0, 23)
		m, ok2 := num(s[3:5], 0, 59)
		if !ok1 || !ok2 {
			return "", false
		}
		ap := "AM"
		if h >= 12 {
			ap = "PM"
		}
		if h = h % 12; h == 0 {
			h = 12
		}
		return fmt.Sprintf("%02d:%02d %s", h, m, ap), true
	}
	day := func(s string) (string, bool) {
		if len(s) != 10 || s[4] != '-' || s[7] != '-' {
			return "", false
		}
		y, ok1 := num(s[:4], 1, 9999)
		mo, ok2 := num(s[5:7], 1, 12)
		d, ok3 := num(s[8:], 1, 31)
		if !ok1 || !ok2 || !ok3 {
			return "", false
		}
		return fmt.Sprintf("%02d/%02d/%04d", mo, d, y), true
	}
	switch typ {
	case "date":
		if s, ok := day(v); ok {
			return s
		}
	case "time":
		if s, ok := clock(v); ok {
			return s
		}
	case "datetime-local":
		if i := strings.IndexAny(v, "T "); i > 0 {
			d, ok1 := day(v[:i])
			t, ok2 := clock(v[i+1:])
			if ok1 && ok2 {
				return d + ", " + t
			}
		}
	case "month":
		if len(v) == 7 && v[4] == '-' {
			if mo, ok := num(v[5:], 1, 12); ok {
				if y, ok := num(v[:4], 1, 9999); ok {
					return fmt.Sprintf("%s %04d", time.Month(mo).String(), y)
				}
			}
		}
	case "week":
		if len(v) == 8 && v[4] == '-' && (v[5] == 'W' || v[5] == 'w') {
			if w, ok := num(v[6:], 1, 53); ok {
				if y, ok := num(v[:4], 1, 9999); ok {
					return fmt.Sprintf("Week %02d, %04d", w, y)
				}
			}
		}
	}
	return format
}
