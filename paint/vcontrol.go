package paint

import (
	"image"
	"image/color"
	"math"
	"strings"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// Form controls in vertical writing modes, as Chrome paints them: their
// content runs along the inline axis, down (up in sideways-lr, and from
// the bottom when right to left), with the block axis across it from
// the right (vertical-rl, sideways-rl) or the left. Text is set as in
// vertical lines; a slider, meter or progress bar runs from the inline
// start, a menu list's chevron sits at the inline end pointing to the
// block end, and the date and time pickers' icons stay upright.
// Checkboxes, radio buttons and color swatches look the same in any
// writing mode.

// cframe maps the logical coordinates of a vertical control's content
// box, x along the inline axis from the inline-start edge and y along
// the block axis from the block-start edge, to device pixels.
type cframe struct {
	r      frect
	il, bl float64 // the inline and block lengths
	ibot   bool    // the inline start is at the bottom
	bright bool    // the block start is at the right
	llbot  bool    // the line-left end of lines is at the bottom (sideways-lr)
}

func newCframe(st *layout.Style, r frect) cframe {
	wm := st.WritingMode
	llbot := wm == layout.SidewaysLR
	return cframe{r: r, il: r.h(), bl: r.w(), ibot: llbot != st.RTL, bright: wm.FlowRL(), llbot: llbot}
}

func (f cframe) pt(x, y float64) (float64, float64) {
	px, py := f.r.x0+y, f.r.y0+x
	if f.bright {
		px = f.r.x1 - y
	}
	if f.ibot {
		py = f.r.y1 - x
	}
	return px, py
}

// rect maps the logical rectangle from (x0, y0) to (x1, y1).
func (f cframe) rect(x0, y0, x1, y1 float64) frect {
	ax, ay := f.pt(x0, y0)
	bx, by := f.pt(x1, y1)
	return frect{math.Min(ax, bx), math.Min(ay, by), math.Max(ax, bx), math.Max(ay, by)}
}

// lineBaseline returns where, across a line lh device px thick, the
// text of st in font f at size sits: its central baseline (vertical
// lines' dominant baseline), the odd pixel towards the block start as
// layout puts it, or in sideways text its alphabetic baseline below
// its half-leading.
func lineBaseline(st *layout.Style, f *font.Font, size, lh float64) float64 {
	m := f.Metrics(size)
	h := m.Ascent + m.Descent
	if st.CentralBaseline() {
		return math.Floor((lh-h)/2) + h - math.Floor(h/2)
	}
	return math.Floor((lh-h)/2) + m.Ascent
}

// vmeasure returns the length of s on a vertical line of a control in
// style st, in device px.
func (p *painter) vmeasure(f *font.Font, size float64, st *layout.Style, s string) float64 {
	return layout.LineLength(st, f, size/p.s, s) * p.s
}

// vtext draws s, w device px long, from inline offset x on the line
// whose block extent is top to top+lh.
func (p *painter) vtext(dst *image.RGBA, fr cframe, s string, f *font.Font, obl bool, size float64, st *layout.Style,
	x, w, top, lh float64, c color.NRGBA) {
	// the run reads from its line-left end
	ll := x
	if fr.ibot != fr.llbot {
		ll = fr.il - x - w
	}
	y := fr.r.y0 + ll
	if fr.llbot {
		y = fr.r.y1 - ll - w
	}
	base, _ := fr.pt(0, top+lineBaseline(st, f, size, lh))
	p.drawVertical(dst, s, f, obl, size, st, base, y, w, 0, c)
}

// verticalControl paints the content of a form control in a vertical
// writing mode; false for those that look the same in any.
func (p *painter) verticalControl(dst *image.RGBA, b *layout.Box, r frect) bool {
	n := b.Node
	fr := newCframe(b.Style, r)
	switch n.Data {
	case "select":
		p.vSelect(dst, b, fr)
		return true
	case "progress", "meter":
		p.vBar(dst, b, fr)
		return true
	case "input":
	default:
		return false
	}
	typ, _ := attr(n, "type")
	typ = strings.ToLower(strings.TrimSpace(typ))
	st := b.Style
	switch typ {
	case "hidden":
		return true
	case "checkbox", "radio", "color", "image":
		return false
	case "range":
		p.vRange(dst, b, fr)
		return true
	case "file":
		p.vFile(dst, b, fr)
		return true
	}
	if format, _ := layout.DateFieldFormat(typ); format != "" {
		p.vDate(dst, b, fr, dateDisplay(typ, st.ControlText, format), typ == "time")
		return true
	}
	text := st.ControlText
	if text == "" {
		return true
	}
	f, obl, size := p.controlFont(st)
	c := st.Color
	if st.ControlPlaceholder {
		c = st.PlaceholderColor
	}
	w := p.vmeasure(f, size, st, text)
	x := 0.0
	switch typ {
	case "submit", "reset", "button":
		x = math.Max(0, (fr.il-w)/2)
	}
	clip := dst.SubImage(r.inset(-1, 0, -1, 0).snap()).(*image.RGBA)
	p.vtext(clip, fr, text, f, obl, size, st, x, w, 0, fr.bl, p.col(c))
	return true
}

// vTextField paints a text field's lines in a vertical writing mode:
// textField's, mapped by the box's FieldRect.
func (p *painter) vTextField(dst *image.RGBA, b *layout.Box, r frect) {
	st, field := b.Style, b.Field
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	f, obl, size := p.controlFont(st)
	m := f.Metrics(size)
	lh := field.LineHeight
	sx, sy := b.ScrollOffset()
	top0 := 0.0
	if b.Node.Data == "input" {
		top0 = (b.ContentBox().W - lh) / 2 // the line centered across the field
	}
	// dev maps a rectangle of the field (CSS px) to device pixels
	dev := func(x, y, w, h float64) frect {
		fr := b.FieldRect(x, y, w, h)
		x0, y0 := r.x0+(fr.X-sx)*p.s, r.y0+(fr.Y-sy)*p.s
		return frect{x0, y0, x0 + fr.W*p.s, y0 + fr.H*p.s}
	}
	col := st.Color
	if st.ControlPlaceholder {
		col = st.PlaceholderColor
	}
	sel := p.opt.Selection
	focused := sel.Node == b.Node
	caret := field.LineAt(sel.End)
	lhd := lh * p.s
	base := lineBaseline(st, f, size, lhd) / p.s
	em := m.Ascent + m.Descent
	half := math.Floor((lhd - em) / 2) // the half-leading, device px
	for i, line := range field.Lines {
		top := top0 + float64(i)*lh
		if lr := dev(0, top, 0, lh); lr.x1 <= r.x0 || lr.x0 >= r.x1 {
			continue // (across the field: the lines are columns)
		}
		runs := line.Runs()
		if focused && sel.Start < sel.End && sel.End > line.Start && sel.Start <= line.End {
			brk := sel.End > line.End && i+1 < len(field.Lines) && field.Lines[i+1].Start > line.End
			if runs == nil {
				x0, x1 := line.XAt(sel.Start), line.XAt(sel.End)
				if brk {
					x1 += st.FontSize / 3 // the selected line break
				}
				fillRect(clip, dev(x0, top, x1-x0, lh).snap(), p.col(color.NRGBA{64, 145, 255, 112}))
			} else {
				spans := line.Spans(sel.Start, sel.End)
				if brk {
					spans = append(spans, fieldBreakSpan(line, runs, st.RTL, st.FontSize/3))
				}
				for _, sp := range spans {
					fillRect(clip, dev(sp[0], top, sp[1]-sp[0], lh).snap(), p.col(color.NRGBA{64, 145, 255, 112}))
				}
			}
		}
		bx := dev(0, top+base, 0, 0).x0
		if runs == nil {
			x0, x1 := line.XAt(line.Start), line.XAt(line.End)
			tr := dev(x0, top, x1-x0, lh)
			p.drawVertical(clip, line.Text, f, obl, size, st, bx, tr.y0, tr.h(), 0, p.col(col))
		}
		for _, run := range runs {
			// a bidirectional line's runs; a right-to-left one's
			// characters one by one from its line-right end
			if !run.RTL {
				tr := dev(run.X, top, run.W, lh)
				p.drawVertical(clip, run.Text, f, obl, size, st, bx, tr.y0, tr.h(), 0, p.col(col))
				continue
			}
			x := run.X + run.W
			for j := 0; j < len(run.Text); {
				g := run.Text[j : j+grapheme.Next(run.Text[j:])]
				w := p.vmeasure(f, size, st, g) / p.s
				x -= w
				tr := dev(x, top, w, lh)
				p.drawVertical(clip, g, f, obl, size, st, bx, tr.y0, tr.h(), 0, p.col(col))
				j += len(g)
			}
		}
		if focused && sel.Start == sel.End && i == caret {
			w := math.Max(1, math.Round(p.s))
			cr := dev(line.XAt(sel.End), top+half/p.s, w/p.s, em/p.s)
			// (a caret at the content box's end stays inside it)
			if d := cr.y1 - r.y1; d > 0 {
				cr.y0, cr.y1 = cr.y0-d, cr.y1-d
			}
			if d := r.y0 - cr.y0; d > 0 {
				cr.y0, cr.y1 = cr.y0+d, cr.y1+d
			}
			fillRect(clip, cr.snap(), p.col(st.CaretColor))
		}
	}
}

// vRange paints a slider along the inline axis: its minimum at the
// inline start.
func (p *painter) vRange(dst *image.RGBA, b *layout.Box, fr cframe) {
	frac := rangeFraction(b.Node, b.Style)
	th := 4 * p.s
	thumb := 16 * p.s
	bc := fr.bl / 2
	tx := thumb/2 + frac*(fr.il-thumb)
	cc := controls(b.Style)
	p.fillRounded(dst, fr.rect(0, bc-th/2, tx, bc+th/2), uniformRadii(th/2), p.col(cc.accent))
	rest := fr.rect(tx, bc-th/2, fr.il, bc+th/2)
	p.fillRounded(dst, rest, uniformRadii(th/2), p.col(cc.track))
	p.strokeRounded(dst, rest, uniformRadii(th/2), p.col(cc.trackBorder), math.Max(1, p.s))
	p.fillRounded(dst, fr.rect(tx-thumb/2, bc-thumb/2, tx+thumb/2, bc+thumb/2), uniformRadii(thumb/2), p.col(cc.accent))
}

// vBar paints a meter or progress bar filling from the inline start.
func (p *painter) vBar(dst *image.RGBA, b *layout.Box, fr cframe) {
	n := b.Node
	frac, determinate := barFraction(n)
	r := fr.r
	rad := uniformRadii(math.Min(r.w()/2, 5*p.s))
	cc := controls(b.Style)
	fill := cc.accent
	if n.Data == "meter" {
		fill = cc.meter
		rad = uniformRadii(math.Min(r.w()/2, 2*p.s))
	}
	p.fillRounded(dst, r, rad, p.col(cc.track))
	p.strokeRounded(dst, r, rad, p.col(cc.trackBorder), math.Max(1, p.s))
	if determinate && frac > 0 {
		p.fillRounded(dst, fr.rect(0, 0, fr.il*frac, fr.bl), rad, p.col(fill))
	}
}

// vSelect paints a select: a list box's options are lines one after
// the other in the block direction; a menu list shows its text and the
// chevron at its inline end, pointing to the block end.
func (p *painter) vSelect(dst *image.RGBA, b *layout.Box, fr cframe) {
	st := b.Style
	f, obl, size := p.controlFont(st)
	text := st.ControlText
	r := fr.r
	clip := dst.SubImage(r.snap()).(*image.RGBA)
	if listBox(b.Node) {
		m := f.Metrics(size)
		em := m.Ascent + m.Descent
		row := math.Max(m.LineHeight, 1.2*size) + p.s
		for i, o := range options(b.Node) {
			top := float64(i) * row
			if top > fr.bl {
				break
			}
			p.vtext(clip, fr, o, f, obl, size, st, 2*p.s, p.vmeasure(f, size, st, o), top, em, p.col(st.Color))
		}
		return
	}
	if !st.MenuList {
		if text != "" {
			p.vtext(clip, fr, text, f, obl, size, st, 0, p.vmeasure(f, size, st, text), 0, fr.bl, p.col(st.Color))
		}
		return
	}
	textR := fr.rect(0, 0, fr.il-12*p.s, fr.bl)
	if text != "" && !textR.empty() {
		clip := dst.SubImage(textR.snap()).(*image.RGBA)
		p.vtext(clip, fr, text, f, obl, size, st, 4*p.s, p.vmeasure(f, size, st, text), 0, fr.bl, p.col(st.Color))
	}
	// the chevron of selectBox, turned
	w, k := 3.6*p.s, p.s
	cx, cy := fr.il-6.5*p.s, fr.bl/2
	ty := cy - 2.3*p.s
	d := k / math.Sqrt2
	var pa path
	for i, q := range [][2]float64{{cx - w + d, ty - d}, {cx, ty + w - k*math.Sqrt2}, {cx + w - d, ty - d},
		{cx + w + d, ty + d}, {cx, ty + w + k*math.Sqrt2}, {cx - w - d, ty + d}} {
		x, y := fr.pt(q[0], q[1])
		if i == 0 {
			pa.moveTo(x, y)
		} else {
			pa.lineTo(x, y)
		}
	}
	pa.close()
	p.fillPath(dst, &pa, p.col(st.Color))
}

// vFile paints a file input: its button, then the file's name.
func (p *painter) vFile(dst *image.RGBA, b *layout.Box, fr cframe) {
	st := b.Style
	f, obl, size := p.controlFont(st)
	btn := "Choose File"
	tw := p.vmeasure(f, size, st, btn)
	bw := tw + 12*p.s
	bh := math.Min(fr.bl, size*1.4)
	br := fr.rect(0, (fr.bl-bh)/2, bw, (fr.bl+bh)/2)
	cc := controls(st)
	p.fillRounded(dst, br, uniformRadii(2*p.s), p.col(cc.buttonFace))
	p.strokeRounded(dst, br, uniformRadii(2*p.s), p.col(cc.button), math.Max(1, p.s))
	p.vtext(dst, fr, btn, f, obl, size, st, 6*p.s, tw, 0, fr.bl, p.col(st.Color))
	text := st.ControlText
	if text == "" {
		text = "No file chosen"
	}
	clip := dst.SubImage(fr.r.snap()).(*image.RGBA)
	p.vtext(clip, fr, text, f, obl, size, st, bw+4*p.s, p.vmeasure(f, size, st, text), 0, fr.bl, p.col(st.Color))
}

// vDate paints a date or time input: its fields, then the picker's
// icon, upright, at the inline end. Chrome sets them in the locale's
// direction, left to right.
func (p *painter) vDate(dst *image.RGBA, b *layout.Box, fr cframe, text string, clock bool) {
	st := b.Style
	fr.ibot = fr.llbot
	f, obl, size := p.controlFont(st)
	clip := dst.SubImage(fr.r.snap()).(*image.RGBA)
	p.vtext(clip, fr, text, f, obl, size, st, p.s, p.vmeasure(f, size, st, text), 0, fr.bl, p.col(st.Color))
	cx, cy := fr.pt(fr.il-7.5*p.s, fr.bl/2)
	p.dateIcon(dst, frect{cx - 5.5*p.s, cy - 6*p.s, cx + 5.5*p.s, cy + 6*p.s}, cy, clock, p.col(st.Color))
}
