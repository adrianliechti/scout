package layout

import (
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// ControlLook is what the look of a form control depends on besides its
// box.
type ControlLook struct {
	State  ControlState
	Accent color.NRGBA // accent-color, opaque; its A is 0 for auto
	// Parts are the parts of a slider, progress bar or meter that a page's
	// styles draw, nil in the native look.
	Parts *ControlParts
}

// ControlState are states of a form control that its native look shows.
type ControlState uint8

const (
	ControlHovered ControlState = 1 << iota
	ControlPressed
	ControlDisabled
	ControlMixed // a checkbox that is indeterminate
	ControlUp    // the arrow of a number hovered or pressed is the upper one
)

// ControlParts are the styles of the parts of a control: a slider's
// ::-webkit-slider-runnable-track and ::-webkit-slider-thumb, a progress
// bar's ::-webkit-progress-bar and -value, a meter's ::-webkit-meter-bar
// and the value it shows. A part that is not displayed is nil.
type ControlParts struct {
	Track, Value *Style
	NativeThumb  bool // the thumb keeps its native look and size
}

// Checkboxes and radio buttons lay out ::before and ::after in their own
// formatting context. Only the native look gives them an intrinsic size.
const tickBoxSize = 13

func tickBox(b *Box) bool {
	if !b.Style.NativeAppearance || b.Pseudo != "" || b.anonymous || !isTag(b.Node, "input") {
		return false
	}
	t := InputType(b.Node)
	return t == "checkbox" || t == "radio"
}

// sliderThumb is the size of a slider's native thumb.
const sliderThumb = 16

// partFrame maps the logical coordinates in a control's content box to
// document coordinates.
type partFrame struct {
	cb                     Rect
	il, bl                 float64 // the content box's inline and block sizes
	iS, iE, bS, bE         int     // the sides at the starts and ends
	vertical, iback, bback bool    // the axes run up or left, against the coordinates
}

func (b *Box) partFrame() partFrame {
	cb, wm, rtl := b.ContentBox(), b.Style.WritingMode, b.Style.RTL
	f := partFrame{cb: cb, il: cb.W, bl: cb.H, iS: Left, iE: Right, bS: Top, bE: Bottom, iback: rtl}
	if wm.Vertical() {
		f = partFrame{cb: cb, il: cb.H, bl: cb.W, iS: Top, iE: Bottom, bS: Left, bE: Right, vertical: true,
			iback: (wm == SidewaysLR) != rtl, bback: wm.FlowRL()}
	}
	if f.iback {
		f.iS, f.iE = f.iE, f.iS
	}
	if f.bback {
		f.bS, f.bE = f.bE, f.bS
	}
	return f
}

// part makes the box of a part of b, x, y, w and h being its border box.
func (f *partFrame) part(b *Box, st *Style, x, y, w, h float64) *Box {
	if f.iback {
		x = f.il - x - w
	}
	if f.bback {
		y = f.bl - y - h
	}
	if f.vertical {
		x, y, w, h = y, x, h, w
	}
	p := &Box{Style: st, Parent: b, kind: kBlock, fixed: b.fixed, W: w, H: h, ax: f.cb.X + x, ay: f.cb.Y + y, Border: st.Border}
	for i, l := range st.Padding {
		p.Padding[i] = l.Or(f.il, 0)
	}
	if t := st.Transform; t != nil && t.B == 0 && t.C == 0 && t.A > 0 && t.D > 0 {
		// moved and scaled (a part isn't turned)
		ox, oy := w/2, h/2
		if t.Origin != [2]Length{} {
			ox, oy = t.Origin[0].Or(w, ox), t.Origin[1].Or(h, oy)
		}
		p.ax += ox*(1-t.A) + t.E + t.PctX*w/100
		p.ay += oy*(1-t.D) + t.F + t.PctY*h/100
		p.W, p.H = w*t.A, h*t.D
		p.Border[Left], p.Border[Right] = p.Border[Left]*t.A, p.Border[Right]*t.A
		p.Border[Top], p.Border[Bottom] = p.Border[Top]*t.D, p.Border[Bottom]*t.D
	}
	return p
}

// sizes returns the lengths of st along an axis: the inline one or the
// block one.
func (f *partFrame) sizes(st *Style, inline bool) (size, lo, hi Length) {
	if inline != f.vertical {
		return st.Width, st.MinWidth, st.MaxWidth
	}
	return st.Height, st.MinHeight, st.MaxHeight
}

// edges returns the border and padding of st at both ends of an axis.
func (f *partFrame) edges(st *Style, inline bool) (start, end float64) {
	a, z := f.bS, f.bE
	if inline {
		a, z = f.iS, f.iE
	}
	return st.Border[a] + st.Padding[a].Or(f.il, 0), st.Border[z] + st.Padding[z].Or(f.il, 0)
}

// size returns the border box size of a part along an axis, of its own
// or auto, its percentages being of base.
func (f *partFrame) size(st *Style, inline bool, base, auto float64) float64 {
	size, lo, hi := f.sizes(st, inline)
	a, z := f.edges(st, inline)
	box := func(v float64) float64 {
		if st.BoxSizing != BorderBox {
			v += a + z
		}
		return math.Max(v, a+z)
	}
	v := math.Max(auto, a+z)
	if s, ok := size.Resolve(base); ok {
		v = box(s)
	}
	if s, ok := hi.Resolve(base); ok {
		v = math.Min(v, box(s))
	}
	if s, ok := lo.Resolve(base); ok {
		v = math.Max(v, box(s))
	}
	return v
}

func (f *partFrame) margins(st *Style, inline bool) (start, end float64) {
	if inline {
		return st.Margin[f.iS].Or(f.il, 0), st.Margin[f.iE].Or(f.il, 0)
	}
	return st.Margin[f.bS].Or(f.il, 0), st.Margin[f.bE].Or(f.il, 0)
}

// ControlExtent returns the area the look of a control takes: its border
// box, and a slider's track and thumb, which may be larger.
func (b *Box) ControlExtent() Rect {
	r := b.BorderBox()
	st := b.Style
	if ps := st.Control.Parts; ps != nil {
		track, value := b.ControlParts()
		for _, p := range [...]*Box{track, value} {
			if p == nil {
				continue
			}
			pr := p.BorderBox()
			r = r.Union(pr)
			for _, s := range p.Style.BoxShadow {
				if g := s.Spread + 1.5*s.Blur + 1; !s.Inset {
					r = r.Union(Rect{pr.X + s.X - g, pr.Y + s.Y - g, pr.W + 2*g, pr.H + 2*g})
				}
			}
		}
	} else if isTag(b.Node, "input") && strings.EqualFold(strings.TrimSpace(attr(b.Node, "type")), "range") {
		// (the native thumb)
		cb, z := b.ContentBox(), sliderThumb*st.zoom()
		if !st.WritingMode.Vertical() && cb.H < z {
			r = r.Union(Rect{cb.X, cb.Y + (cb.H-z)/2, cb.W, z})
		} else if st.WritingMode.Vertical() && cb.W < z {
			r = r.Union(Rect{cb.X + (cb.W-z)/2, cb.Y, z, cb.H})
		}
	}
	return r
}

// ControlParts returns the boxes of the parts of a slider, progress bar
// or meter whose look is the page's (Style.Control.Parts): the track, and
// in it the thumb or the value; nil for one that is not displayed.
func (b *Box) ControlParts() (track, value *Box) {
	ps := b.Style.Control.Parts
	if ps == nil || b.Node == nil {
		return nil, nil
	}
	f := b.partFrame()
	switch b.Node.Data {
	case "input":
		return b.sliderParts(&f, ps)
	case "progress":
		frac, _ := ProgressValue(b.Node)
		return b.barParts(&f, ps, 0, f.bl, frac)
	case "meter":
		frac, _ := MeterValue(b.Node)
		// centered in the middle row of three
		m0, m1 := 0.0, 0.0
		h := f.bl / 2
		if st := ps.Track; st != nil {
			m0, m1 = f.margins(st, false)
			h = f.size(st, false, h, 0)
		}
		return b.barParts(&f, ps, (f.bl-h-m0-m1)/2, f.bl/2, frac)
	}
	return nil, nil
}

func (b *Box) barParts(f *partFrame, ps *ControlParts, top, height, frac float64) (track, value *Box) {
	st := ps.Track
	if st == nil {
		return nil, nil
	}
	mi, _ := f.margins(st, true)
	mb, _ := f.margins(st, false)
	w, h := f.size(st, true, f.il, f.il), f.size(st, false, height, 0)
	track = f.part(b, st, mi, top+mb, w, h)
	if ps.Value == nil {
		return track, nil
	}
	i0, i1 := f.edges(st, true)
	b0, b1 := f.edges(st, false)
	cw, ch := math.Max(0, w-i0-i1), math.Max(0, h-b0-b1)
	vs := *ps.Value
	if f.vertical {
		vs.Height = Length{Kind: LengthFixed, Px: cw * frac}
	} else {
		vs.Width = Length{Kind: LengthFixed, Px: cw * frac}
	}
	vi, _ := f.margins(&vs, true)
	vb, _ := f.margins(&vs, false)
	value = f.part(b, &vs, mi+i0+vi, top+mb+b0+vb, f.size(&vs, true, cw, 0), f.size(&vs, false, ch, 0))
	return track, value
}

// sliderSizes returns the block size of a slider's track with its
// margins, and the inline and block size of its thumb.
func (f *partFrame) sliderSizes(ps *ControlParts, z float64) (track, outer, ti, tb float64) {
	ts := ps.Track
	mi0, mi1 := f.margins(ts, true)
	i0, i1 := f.edges(ts, true)
	b0, b1 := f.edges(ts, false)
	content := b0 + b1
	inner := -1.0 // the track's own height
	if size, _, _ := f.sizes(ts, false); size.Fixed() && (f.bl >= 0 || !size.HasPct()) {
		inner = f.size(ts, false, f.bl, 0) - content
	}
	if th := ps.Value; th != nil {
		if ps.NativeThumb {
			ti, tb = sliderThumb*z, sliderThumb*z
		} else {
			cw := math.Max(0, f.il-mi0-mi1-i0-i1)
			ti, tb = f.size(th, true, cw, cw), f.size(th, false, inner, 0)
		}
		m0, m1 := f.margins(th, false)
		content += math.Max(0, m0+tb+m1)
	}
	track = f.size(ts, false, f.bl, content)
	m0, m1 := f.margins(ts, false)
	return track, track + m0 + m1, ti, tb
}

// sliderParts places a slider's track in the middle of the control and
// its thumb at its value.
func (b *Box) sliderParts(f *partFrame, ps *ControlParts) (track, thumb *Box) {
	st := ps.Track
	if st == nil {
		return nil, nil
	}
	h, outer, tw, th := f.sliderSizes(ps, b.Style.zoom())
	mi0, mi1 := f.margins(st, true)
	mb0, _ := f.margins(st, false)
	w := math.Max(0, f.il-mi0-mi1) // (flex: 1)
	if _, _, hi := f.sizes(st, true); hi.Fixed() {
		w = math.Min(w, hi.Or(f.il, w))
	}
	y := (f.bl-outer)/2 + mb0
	track = f.part(b, st, mi0, y, w, h)
	if ps.Value == nil {
		return track, nil
	}
	i0, i1 := f.edges(st, true)
	b0, _ := f.edges(st, false)
	ti, _ := f.margins(ps.Value, true)
	tb, _ := f.margins(ps.Value, false)
	x := mi0 + i0 + ti + RangeFraction(b.Node, b.Style)*(w-i0-i1-tw)
	return track, f.part(b, ps.Value, x, y+b0+tb, tw, th)
}

// sliderHeight returns the block size of a slider's content, of which the
// inline size is not known yet.
func sliderHeight(st *Style) float64 {
	ps := st.Control.Parts
	if ps == nil || ps.Track == nil || st.WritingMode.Vertical() {
		return sliderThumb * st.zoom()
	}
	f := partFrame{bl: -1, iS: Left, iE: Right, bS: Top, bE: Bottom}
	_, outer, _, _ := f.sliderSizes(ps, st.zoom())
	return math.Max(0, outer)
}

// RangeFraction returns where a range input's value is between its
// minimum and maximum (0 to 1): its current value, which the style
// carries, else its value attribute.
func RangeFraction(n *html.Node, st *Style) float64 {
	lo, hi := floatAttr(n, "min", 0), floatAttr(n, "max", 100)
	v := floatAttr(n, "value", lo+(hi-lo)/2)
	if st.ControlText != "" {
		if f, err := strconv.ParseFloat(st.ControlText, 64); err == nil {
			v = f // its current value
		}
	}
	if hi <= lo {
		return 0.5
	}
	return math.Max(0, math.Min(1, (v-lo)/(hi-lo)))
}

// ProgressValue returns how full a progress bar is (0 to 1), and false
// for an indeterminate one.
func ProgressValue(n *html.Node) (float64, bool) {
	if !hasAttr(n, "value") {
		return 0, false
	}
	hi := floatAttr(n, "max", 1)
	if hi <= 0 {
		hi = 1
	}
	return math.Max(0, math.Min(1, floatAttr(n, "value", 0)/hi)), true
}

// MeterValue returns how full a meter is (0 to 1), and how good that is:
// 0 in the optimum's region, 1 beside it, 2 beyond (HTML's meter).
func MeterValue(n *html.Node) (float64, int) {
	lo := floatAttr(n, "min", 0)
	hi := math.Max(lo, floatAttr(n, "max", math.Max(1, lo)))
	in := func(v float64) float64 { return math.Max(lo, math.Min(hi, v)) }
	v := in(floatAttr(n, "value", 0))
	low := in(floatAttr(n, "low", lo))
	high := math.Max(low, in(floatAttr(n, "high", hi)))
	opt := in(floatAttr(n, "optimum", (lo+hi)/2))
	if hi <= lo {
		return 0, 0
	}
	region := func(x float64) int {
		switch {
		case x < low:
			return 0
		case x > high:
			return 2
		}
		return 1
	}
	level := 0
	switch a, b := region(opt), region(v); {
	case a == b:
	case a == 1 || b == 1:
		level = 1
	default:
		level = 2
	}
	return (v - lo) / (hi - lo), level
}

// floatAttr returns a number attribute, or def.
func floatAttr(n *html.Node, name string, def float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(attr(n, name)), 64); err == nil && !math.IsInf(v, 0) && !math.IsNaN(v) {
		return v
	}
	return def
}
