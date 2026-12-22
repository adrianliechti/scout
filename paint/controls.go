package paint

import (
	"image"
	"image/color"
	"math"

	"github.com/adrianliechti/scout/layout"
)

// The native look of form controls, as Chrome's NativeThemeBase and
// ThemePainterDefault draw it.

// controlColors are the colors Chrome paints its native form controls
// in, in a color scheme and a state.
type controlColors struct {
	border      color.NRGBA // of text fields, menu lists, checkboxes and radio buttons
	button      color.NRGBA // a button's border
	buttonFace  color.NRGBA // a button's background
	fill        color.NRGBA // of checkboxes, radio buttons and menu lists
	accent      color.NRGBA // checked
	mark        color.NRGBA // the check mark
	track       color.NRGBA // of sliders and progress bars
	trackBorder color.NRGBA // over the track and its value
	value       color.NRGBA // of sliders and progress bars
}

func gray(v uint8) color.NRGBA     { return color.NRGBA{v, v, v, 0xff} }
func grayA(v, a uint8) color.NRGBA { return color.NRGBA{v, v, v, a} }

// Indexed by state: none, hovered, pressed, disabled.
var (
	lightControls = [4]controlColors{
		{border: gray(0x76), button: gray(0x76), buttonFace: gray(0xef), fill: white, accent: controlBlue, mark: white,
			track: gray(0xef), trackBorder: grayA(0x76, 0x80), value: controlBlue},
		{border: gray(0x4f), button: gray(0x4f), buttonFace: gray(0xe5), fill: white, accent: color.NRGBA{0x00, 0x5c, 0xc8, 0xff}, mark: white,
			track: gray(0xe5), trackBorder: grayA(0x4f, 0x80), value: color.NRGBA{0x00, 0x5c, 0xc8, 0xff}},
		{border: gray(0x8d), button: gray(0x8d), buttonFace: gray(0xf5), fill: white, accent: color.NRGBA{0x37, 0x93, 0xff, 0xff}, mark: white,
			track: gray(0xf5), trackBorder: grayA(0x8d, 0x80), value: color.NRGBA{0x37, 0x93, 0xff, 0xff}},
		{border: grayA(0x76, 0x4d), button: grayA(0x76, 0x4d), buttonFace: grayA(0xd8, 0x70), fill: grayA(0xf5, 0xad), accent: grayA(0x76, 0x4d), mark: grayA(0xff, 0x99),
			track: grayA(0xef, 0x4d), trackBorder: grayA(0x76, 0x4d), value: gray(0xcb)},
	}
	darkControls = [4]controlColors{
		{border: gray(0x85), button: gray(0x6b), buttonFace: gray(0x6b), fill: gray(0x3b), accent: color.NRGBA{0x99, 0xc8, 0xff, 0xff}, mark: gray(0x3b),
			track: gray(0x3b), trackBorder: gray(0x85), value: color.NRGBA{0x99, 0xc8, 0xff, 0xff}},
		{border: gray(0xac), button: gray(0x7b), buttonFace: gray(0x7b), fill: gray(0x3b), accent: color.NRGBA{0xd1, 0xe6, 0xff, 0xff}, mark: gray(0x3b),
			track: gray(0x3b), trackBorder: gray(0xac), value: color.NRGBA{0xd1, 0xe6, 0xff, 0xff}},
		{border: gray(0x6e), button: gray(0x61), buttonFace: gray(0x61), fill: gray(0x3b), accent: color.NRGBA{0x61, 0xa9, 0xff, 0xff}, mark: gray(0x3b),
			track: gray(0x3b), trackBorder: gray(0x6e), value: color.NRGBA{0x61, 0xa9, 0xff, 0xff}},
		{border: gray(0x62), button: gray(0x36), buttonFace: gray(0x36), fill: gray(0x3b), accent: gray(0x75), mark: gray(0x3b),
			track: gray(0x36), trackBorder: gray(0x62), value: gray(0x75)},
	}
)

// controlState indexes lightControls and darkControls.
func controlState(s layout.ControlState) int {
	switch {
	case s&layout.ControlDisabled != 0:
		return 3
	case s&layout.ControlPressed != 0:
		return 2
	case s&layout.ControlHovered != 0:
		return 1
	}
	return 0
}

// controls returns the colors of a native control with style st: those of
// its color scheme and state.
func controls(st *layout.Style) *controlColors {
	if st == nil {
		return &lightControls[0]
	}
	if st.DarkScheme {
		return &darkControls[controlState(st.Control.State)]
	}
	return &lightControls[controlState(st.Control.State)]
}

// accented returns the colors of a control that shows its accent color:
// in the color scheme that contrasts with it. against is what the
// accent color is seen on in the light scheme and in the dark one.
func accented(st *layout.Style, against [2]color.NRGBA) controlColors {
	a := st.Control.Accent
	if a.A == 0 || st.Control.State&layout.ControlDisabled != 0 {
		return *controls(st)
	}
	dark := st.DarkScheme
	light, dk := contrast(a, against[0]), contrast(a, against[1])
	if dark && dk < 3 && light > dk {
		dark = false
	} else if !dark && light < 3 && dk > light {
		dark = true
	}
	i := controlState(st.Control.State)
	cc := lightControls[i]
	if dark {
		cc = darkControls[i]
	}
	if i > 0 {
		// lighter or darker by as much as Chrome's own blue
		d := 0.11
		if (i == 1) != dark {
			d = -d
		}
		a = lighter(a, d)
	}
	cc.accent, cc.value = a, a
	return cc
}

// contrast is the WCAG contrast ratio of two opaque colors.
func contrast(a, b color.NRGBA) float64 {
	lum := func(c color.NRGBA) float64 {
		f := func(v uint8) float64 {
			x := float64(v) / 255
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*f(c.R) + 0.7152*f(c.G) + 0.0722*f(c.B)
	}
	x, y := lum(a), lum(b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}

// lighter changes the HSL lightness of a color by d.
func lighter(c color.NRGBA, d float64) color.NRGBA {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := max(r, g, b), min(r, g, b)
	l, chroma := (hi+lo)/2, hi-lo
	s := 0.0
	if chroma > 0 {
		s = chroma / (1 - math.Abs(2*l-1))
	}
	nl := math.Max(0, math.Min(1, l+d))
	nc := s * (1 - math.Abs(2*nl-1))
	f := func(v float64) uint8 {
		if chroma > 0 {
			v = nl + (v-l)/chroma*nc
		} else {
			v = nl
		}
		return uint8(math.Round(math.Max(0, math.Min(1, v)) * 255))
	}
	return color.NRGBA{f(r), f(g), f(b), c.A}
}

// checkbox draws a checkbox or radio button.
func (p *painter) checkbox(dst *image.RGBA, r frect, radio, checked bool, st *layout.Style) {
	sz := math.Min(r.w(), r.h())
	if sz <= 0 {
		return
	}
	box := frect{r.x0 + (r.w()-sz)/2, r.y0 + (r.h()-sz)/2, 0, 0}
	box.x1, box.y1 = box.x0+sz, box.y0+sz
	mixed := !radio && st.Control.State&layout.ControlMixed != 0
	cc, lw := *controls(st), math.Max(1, p.zs(st))
	if checked || mixed {
		cc = accented(st, [2]color.NRGBA{white, gray(0x3b)})
	}
	if sz <= 2*p.zs(st) {
		p.fillRounded(dst, box, radii{}, p.col(cc.border)) // too small for more
		return
	}
	rad := uniformRadii(2 * p.zs(st))
	if radio {
		rad = uniformRadii(sz / 2)
	}
	p.fillRounded(dst, box, rad, p.col(cc.fill))
	switch {
	case mixed || checked && !radio:
		p.fillRounded(dst, box, rad, p.col(cc.accent))
	case checked:
		p.strokeRounded(dst, box, rad, p.col(cc.accent), lw)
	default:
		p.strokeRounded(dst, box, rad, p.col(cc.border), lw)
	}
	switch {
	case mixed:
		p.fillRounded(dst, box.inset(sz*5.5/13, sz*2.5/13, sz*5.5/13, sz*2.5/13), uniformRadii(math.Min(2*p.zs(st), sz/13)), p.col(cc.mark))
	case checked && radio:
		in := box.inset(sz*0.2, sz*0.2, sz*0.2, sz*0.2)
		p.fillRounded(dst, in, uniformRadii(in.w()/2), p.col(cc.accent))
	case checked:
		// a line .16 wide from the left (.2, .5) by (.4, .7) to (.8, .2)
		var pa path
		at := func(x, y float64) (float64, float64) { return box.x0 + x*sz, box.y0 + y*sz }
		strokeLines(&pa, sz*0.16, at, [2]float64{0.2, 0.5}, [2]float64{0.4, 0.7}, [2]float64{0.8, 0.2})
		p.fillPath(dst, &pa, p.col(cc.mark))
	}
}

// strokeLines adds the outline of two joined lines w wide with butt ends
// and a mitered corner.
func strokeLines(pa *path, w float64, at func(x, y float64) (float64, float64), a, b, c [2]float64) {
	ax, ay := at(a[0], a[1])
	bx, by := at(b[0], b[1])
	cx, cy := at(c[0], c[1])
	normal := func(x0, y0, x1, y1 float64) (float64, float64) {
		dx, dy := x1-x0, y1-y0
		l := math.Hypot(dx, dy)
		return -dy / l * w / 2, dx / l * w / 2
	}
	nx, ny := normal(ax, ay, bx, by)
	mx, my := normal(bx, by, cx, cy)
	// the miter: along the sum of the normals
	k := 2 / (1 + (nx*mx+ny*my)/(w*w/4)) / 2
	jx, jy := (nx+mx)*k, (ny+my)*k
	pa.moveTo(ax+nx, ay+ny)
	pa.lineTo(bx+jx, by+jy)
	pa.lineTo(cx+mx, cy+my)
	pa.lineTo(cx-mx, cy-my)
	pa.lineTo(bx-jx, by-jy)
	pa.lineTo(ax-nx, ay-ny)
	pa.close()
}

// track paints a slider's track or a progress bar in r, a rounded bar
// with a value in it.
func (p *painter) track(dst *image.RGBA, r, value frect, cc *controlColors, st *layout.Style) {
	if r.empty() {
		return
	}
	rad := uniformRadii(math.Min(r.w(), r.h()) / 2)
	p.fillRounded(dst, r, rad, p.col(cc.track))
	if !value.empty() {
		ext := image.Rect(int(math.Floor(value.x0)), int(math.Floor(value.y0)), int(math.Ceil(value.x1)), int(math.Ceil(value.y1)))
		p.roundClipped(dst, ext, r, rad, func(dst *image.RGBA) {
			p.fillRounded(dst, value, radii{}, p.col(cc.value))
		})
	}
	p.strokeRounded(dst, r, rad, p.col(cc.trackBorder), math.Max(1, p.zs(st)))
}

// slider paints a range input in the control's frame, its minimum at the
// inline start.
func (p *painter) slider(dst *image.RGBA, b *layout.Box, fr cframe) {
	st := b.Style
	cc := accented(st, [2]color.NRGBA{gray(0xef), gray(0x3b)})
	z := p.zs(st)
	thumb := 16 * z
	parts := st.Control.Parts != nil
	x := layout.RangeFraction(b.Node, st) * (fr.il - thumb)
	bc := fr.bl / 2
	if st.NativeAppearance {
		// a pixel shorter at both ends, for the thumb to cover it
		p.track(dst, fr.rect(z, bc-4*z, fr.il-z, bc+4*z), fr.rect(0, bc-4*z, x+thumb/2, bc+4*z), &cc, st)
	}
	if parts {
		p.controlParts(dst, b)
		return
	}
	p.thumb(dst, fr.rect(x, bc-thumb/2, x+thumb, bc+thumb/2), &cc)
}

// thumb paints a slider's native thumb, half a pixel less all around than
// its box.
func (p *painter) thumb(dst *image.RGBA, r frect, cc *controlColors) {
	d := p.s / 2
	r = r.inset(d, d, d, d)
	p.fillRounded(dst, r, uniformRadii(math.Min(r.w(), r.h())/2), p.col(cc.value))
}

// meterValues are the colors of a meter's value in the light and the dark
// scheme: optimum, suboptimum and even less good.
var meterValues = [2][3]color.NRGBA{
	{{0x10, 0x7c, 0x10, 0xff}, {0xff, 0xb9, 0x00, 0xff}, {0xd8, 0x3b, 0x01, 0xff}},
	{{0x74, 0xb3, 0x74, 0xff}, {0xf2, 0xc8, 0x12, 0xff}, {0xe9, 0x8f, 0x6d, 0xff}},
}

// MeterColors returns the colors of a native meter: its track's, the
// track's border's and its value's, which is good (0), less (1) or not (2).
func MeterColors(dark bool, level int) (track, border, value color.NRGBA) {
	if dark {
		return gray(0x3b), gray(0x85), meterValues[1][level]
	}
	return gray(0xef), gray(0xcb), meterValues[0][level]
}

// gauge paints a progress bar or a meter in the control's frame.
func (p *painter) gauge(dst *image.RGBA, b *layout.Box, fr cframe) {
	n, st := b.Node, b.Style
	if fr.il <= 0 || fr.bl <= 0 {
		return
	}
	if p.controlParts(dst, b) {
		return
	}
	z := p.zs(st)
	bar := func(x0, x1 float64) frect { return fr.rect(x0, fr.bl/4, x1, fr.bl*3/4) }
	if n.Data == "meter" {
		frac, level := layout.MeterValue(n)
		var cc controlColors
		cc.track, cc.trackBorder, cc.value = MeterColors(st.DarkScheme, level)
		p.track(dst, bar(0, fr.il), bar(0, z+(fr.il-2*z)*frac), &cc, st)
		return
	}
	frac, determinate := layout.ProgressValue(n)
	cc := accented(st, [2]color.NRGBA{gray(0xef), gray(0x3b)})
	var value frect
	switch {
	case !determinate:
		// a fifth of the bar, which Chrome moves to and fro
		w := fr.il / 5
		x := (fr.il - w) * 2 * math.Min(p.opt.Progress, 1-p.opt.Progress)
		value = bar(x, x+w)
	case frac > 0:
		value = bar(0, math.Max(fr.il*frac, 2*z))
	}
	p.track(dst, bar(0, fr.il), value, &cc, st)
}

// controlParts paints the parts of a slider, progress bar or meter as the
// page's styles draw them. It reports false for a control in its native
// look.
func (p *painter) controlParts(dst *image.RGBA, b *layout.Box) bool {
	ps := b.Style.Control.Parts
	if ps == nil {
		return false
	}
	track, value := b.ControlParts()
	if track == nil {
		return true
	}
	p.controlPart(dst, track, func(dst *image.RGBA) {
		switch {
		case value == nil:
		case ps.NativeThumb:
			cc := accented(b.Style, [2]color.NRGBA{gray(0xef), gray(0x3b)})
			p.thumb(dst, p.frect(b, value.BorderBox()), &cc)
		default:
			p.controlPart(dst, value, nil)
		}
	})
	return true
}

// controlPart paints the box of a part of a control, and what is in it.
func (p *painter) controlPart(dst *image.RGBA, b *layout.Box, in func(dst *image.RGBA)) {
	st := b.Style
	if st.Opacity < 1 {
		alpha := p.alpha
		p.alpha *= st.Opacity
		defer func() { p.alpha = alpha }()
	}
	r := b.BorderBox()
	if st.Visibility == layout.Visible {
		p.decorations(dst, b, r, true, true, true)
	}
	if in == nil {
		return
	}
	if st.OverflowX == layout.OverflowVisible {
		in(dst)
		return
	}
	// clipped to the padding box
	bw := p.borderWidths(b, true, true)
	pr := p.frect(b, b.PaddingBox())
	p.roundClipped(dst, dst.Rect, pr, p.boxRadii(st, r.W, r.H, true, true).shrink(bw[0], bw[1], bw[2], bw[3]), in)
}
