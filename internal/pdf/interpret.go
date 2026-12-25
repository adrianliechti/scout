package pdf

import (
	"image/color"
	"math"

	"github.com/adrianliechti/scout/layout"
)

// PDF saves text parameters with the graphics state but not the current
// path or the two text matrices.
type graphics struct {
	ctm                    layout.Xform
	clip                   *Clip
	mask                   *SoftMask
	pattern                object
	fill                   color.NRGBA
	stroke                 Stroke
	fillSpace, strokeSpace name
	textState
}

func initialState(m layout.Xform) graphics {
	black := color.NRGBA{A: 255}
	return graphics{ctm: m, fill: black, stroke: Stroke{Color: black, Width: 1, Miter: 10},
		textState: textState{size: 12, scale: 1}}
}

type interpreter struct {
	*decoder
	page            *Page
	res             dict
	faces           map[name]*typeface
	state           graphics
	base            layout.Xform // default space of this page, form or pattern
	stack           []graphics
	path            []Segment
	clip            string // W or W* takes effect when the path ends
	tm, lm          layout.Xform
	line            textLine
	marked, replace int
	actual          string
}

func matrix(a []object) layout.Xform {
	if len(a) != 6 {
		return layout.Identity
	}
	var v [6]float64
	for i, x := range a {
		n, ok := numeric(x)
		if !ok {
			return layout.Identity
		}
		v[i] = n
	}
	return layout.Xform{A: v[0], B: v[1], C: v[2], D: v[3], E: v[4], F: v[5]}
}

func translate(x, y float64) layout.Xform { return layout.Xform{A: 1, D: 1, E: x, F: y} }

func (in *interpreter) execute(op operation) error {
	in.ops++
	if in.ops > 4*maxOperations {
		return ErrLimit
	}
	if in.ops%256 == 0 {
		if err := in.ctx.Err(); err != nil {
			return err
		}
	}
	if in.err != nil {
		return in.err
	}
	s := &in.state
	a := op.args
	var v [6]float64
	for i, o := range a[:min(6, len(a))] {
		v[i], _ = numeric(o)
	}
	var key name
	if len(a) > 0 {
		key, _ = a[0].(name)
	}
	switch op.op {
	case "q":
		if len(in.stack) >= 512 {
			return ErrLimit
		}
		in.stack = append(in.stack, *s)
	case "Q":
		if i := len(in.stack) - 1; i >= 0 {
			*s = in.stack[i]
			in.stack = in.stack[:i]
		}
	case "cm":
		s.ctm = matrix(a).Then(s.ctm)
	case "w":
		s.stroke.Width = math.Abs(v[0])
	case "J":
		s.stroke.Cap = uint8(v[0])
	case "j":
		s.stroke.Join = uint8(v[0])
	case "M":
		s.stroke.Miter = min(100, max(1, v[0]))
	case "d":
		if len(a) == 2 {
			dashes, _ := a[0].(array)
			s.stroke.Dash = nil
			s.stroke.Offset = v[1]
			for _, o := range dashes[:min(256, len(dashes))] {
				if n, ok := numeric(o); ok {
					s.stroke.Dash = append(s.stroke.Dash, n)
				}
			}
		}
	case "gs":
		d := in.dict(in.dict(in.res["ExtGState"])[key])
		if mask, ok := d["SMask"]; ok {
			s.mask = in.softMask(mask)
		}
		if n, ok := numeric(in.resolve(d["ca"])); ok {
			s.fill.A = channel(n)
		}
		if n, ok := numeric(in.resolve(d["CA"])); ok {
			s.stroke.Color.A = channel(n)
		}
		if n, ok := numeric(in.resolve(d["LW"])); ok {
			s.stroke.Width = math.Abs(n)
		}
	case "cs":
		s.fillSpace, s.pattern = key, nil
	case "CS":
		s.strokeSpace = key
	case "g", "rg", "k", "sc", "scn":
		s.pattern = nil
		if op.op == "scn" && len(a) > 0 {
			if k, ok := a[len(a)-1].(name); ok {
				s.pattern = in.dict(in.res["Pattern"])[k]
				break
			}
		}
		s.fill = in.paintColor(op.op, s.fillSpace, v, len(a), s.fill.A)
	case "G", "RG", "K", "SC", "SCN":
		s.stroke.Color = in.paintColor(op.op, s.strokeSpace, v, len(a), s.stroke.Color.A)
	case "m", "l", "c", "h":
		in.segment(op.op[0], v)
	case "v":
		if i := len(in.path) - 1; i >= 0 {
			last := in.path[i]
			j := 0
			if last.Op == 'c' {
				j = 4
			}
			in.segment('c', [6]float64{last.P[j], last.P[j+1], v[0], v[1], v[2], v[3]})
		}
	case "y":
		v[4], v[5] = v[2], v[3]
		in.segment('c', v)
	case "re":
		in.rect(v[0], v[1], v[2], v[3])
	case "W", "W*":
		in.clip = op.op
	case "S", "s", "f", "F", "f*", "B", "B*", "b", "b*", "n":
		in.endPath(op.op)
	case "sh":
		if g := in.shading(in.dict(in.res["Shading"])[key], s.ctm); g != nil {
			in.add(Item{Bounds: in.visible(), Transform: layout.Identity, Rectangle: true, Shading: g, Fill: s.fill})
		}
	case "Do":
		x, _ := in.resolve(in.dict(in.res["XObject"])[key]).(*stream)
		if x != nil {
			switch x.dict["Subtype"] {
			case name("Form"):
				return in.form(x)
			case name("Image"):
				in.drawImage(x)
			}
		}
	case "BI":
		in.drawImage(a[0].(*stream))
	case "BT":
		in.tm, in.lm = layout.Identity, layout.Identity
	case "Tf":
		if len(a) == 2 {
			s.face = in.getFont(key)
			s.size = v[1]
		}
	case "Tc":
		s.spacing = v[0]
	case "Tw":
		s.word = v[0]
	case "Tz":
		s.scale = v[0] / 100
	case "TL":
		s.leading = v[0]
	case "Ts":
		s.rise = v[0]
	case "Tr":
		s.mode = int(v[0])
	case "Tm":
		in.tm = matrix(a)
		in.lm = in.tm
	case "Td", "TD":
		if op.op == "TD" {
			s.leading = -v[1]
		}
		in.moveText(v[0], v[1])
	case "T*":
		in.moveText(0, -s.leading)
	case "'", "\"", "Tj", "TJ":
		if op.op == "\"" {
			s.word, s.spacing = v[0], v[1]
		}
		if op.op == "'" || op.op == "\"" {
			in.moveText(0, -s.leading)
		}
		if len(a) > 0 {
			return in.show(a[len(a)-1])
		}
	case "BMC", "BDC":
		in.marked++
		if len(a) > 1 && in.replace == 0 {
			d := in.dict(a[1])
			if k, ok := a[1].(name); ok {
				d = in.dict(in.dict(in.res["Properties"])[k])
			}
			if raw, ok := in.resolve(d["ActualText"]).(pdfString); ok && len(raw) < 64<<10 {
				in.actual, in.replace = documentString(raw), in.marked
			}
		}
	case "EMC":
		if in.marked == in.replace {
			in.replace = 0
			in.actual = ""
		}
		in.marked = max(0, in.marked-1)
	}
	return in.err
}

func channel(v float64) uint8 { return uint8(math.Round(max(0, min(1, v)) * 255)) }

func (in *interpreter) paintColor(op string, space name, v [6]float64, count int, alpha uint8) color.NRGBA {
	switch op {
	case "g", "G":
		count = 1
	case "rg", "RG":
		count = 3
	case "k", "K":
		count = 4
	default:
		if d := in.array(in.dict(in.res["ColorSpace"])[space]); len(d) >= 2 && d[0] == name("ICCBased") {
			count = in.number(in.dict(d[1])["N"])
		}
	}
	return deviceColor(v, count, alpha)
}

func deviceColor(v [6]float64, count int, alpha uint8) color.NRGBA {
	switch count {
	case 4:
		return color.NRGBA{channel(1 - v[0] - v[3]), channel(1 - v[1] - v[3]), channel(1 - v[2] - v[3]), alpha}
	case 3:
		return color.NRGBA{channel(v[0]), channel(v[1]), channel(v[2]), alpha}
	}
	c := channel(v[0])
	return color.NRGBA{c, c, c, alpha}
}

func (in *interpreter) segment(op byte, p [6]float64) {
	in.segments++
	if in.segments > maxSegments {
		in.err = ErrLimit
		return
	}
	in.path = append(in.path, Segment{op, p})
}

func (in *interpreter) rect(x, y, w, h float64) {
	in.segment('m', [6]float64{x, y})
	in.segment('l', [6]float64{x + w, y})
	in.segment('l', [6]float64{x + w, y + h})
	in.segment('l', [6]float64{x, y + h})
	in.segment('h', [6]float64{})
}

// Bound a curve by its control polygon. Only strokes need any extra
// room outside this box. Also recognize the common rectangular clip.
func pathBox(path []Segment, m layout.Xform) (layout.Rect, bool) {
	x0, y0 := math.Inf(1), math.Inf(1)
	x1, y1 := -x0, -y0
	for _, seg := range path {
		if seg.Op == 'h' {
			continue
		}
		n := 2
		if seg.Op == 'c' {
			n = 6
		}
		for i := 0; i < n; i += 2 {
			x, y := m.Point(seg.P[i], seg.P[i+1])
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
		}
	}
	rect := len(path) == 5 && path[0].Op == 'm' && path[1].Op == 'l' && path[2].Op == 'l' && path[3].Op == 'l' && path[4].Op == 'h' &&
		path[0].P[1] == path[1].P[1] && path[1].P[0] == path[2].P[0] && path[2].P[1] == path[3].P[1] && path[3].P[0] == path[0].P[0] &&
		(m.B == 0 && m.C == 0 || m.A == 0 && m.D == 0)
	return layout.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, rect
}

func (in *interpreter) endPath(op string) {
	if op == "s" || op == "b" || op == "b*" {
		in.segment('h', [6]float64{})
	}
	s := &in.state
	r, rect := pathBox(in.path, s.ctm)
	if !(math.Abs(r.X) <= 1e7 && math.Abs(r.Y) <= 1e7 && r.W <= 1e7 && r.H <= 1e7) {
		// Invalid coordinates cannot be used to build a clipping mask.
		r, rect, in.path = layout.Rect{}, true, nil
	}
	if op != "n" && len(in.path) > 0 {
		item := Item{Path: in.path, Transform: s.ctm, Bounds: r, EvenOdd: op == "f*" || op == "B*" || op == "b*"}
		if op != "s" && op != "S" {
			item.Fill = s.fill
		}
		switch op {
		case "s", "S", "B", "B*", "b", "b*":
			stroke := s.stroke
			item.Stroke = &stroke
			k := max(math.Hypot(s.ctm.A, s.ctm.B), math.Hypot(s.ctm.C, s.ctm.D))
			grow := max(1, k*stroke.Width*stroke.Miter/2)
			item.Bounds = layout.Rect{X: r.X - grow, Y: r.Y - grow, W: r.W + 2*grow, H: r.H + 2*grow}
		}
		if s.pattern != nil && item.Fill.A != 0 {
			in.patternFill(&item)
		}
		item.Rectangle = rect && item.Stroke == nil
		if item.Fill.A != 0 || item.Stroke != nil {
			in.add(item)
		}
	}
	if in.clip != "" {
		c := &Clip{Bounds: r.Intersect(in.visible()), Parent: s.clip}
		if c.Parent != nil && c.Parent.Path == nil {
			c.Parent = c.Parent.Parent
		}
		if !rect {
			c.Path, c.Transform, c.EvenOdd = in.path, s.ctm, in.clip == "W*"
			depth := 0
			for cur := c; cur != nil; cur = cur.Parent {
				depth++
				if depth > 64 {
					in.err = ErrLimit
					break
				}
			}
		}
		s.clip = c
	}
	in.path, in.clip = nil, ""
}

func (in *interpreter) visible() layout.Rect {
	if c := in.state.clip; c != nil {
		return c.Bounds
	}
	return in.page.bounds()
}

func (in *interpreter) add(item Item) {
	b := item.Bounds
	if !(math.Abs(b.X) <= 1e7 && math.Abs(b.Y) <= 1e7 && b.W <= 1e7 && b.H <= 1e7) {
		return
	}
	item.Bounds = b.Intersect(in.visible())
	if item.Bounds.Empty() {
		return
	}
	in.items++
	if in.items > maxItems {
		in.err = ErrLimit
		return
	}
	item.Clip = in.state.clip
	item.Mask = in.state.mask
	in.page.Items = append(in.page.Items, item)
}

func (in *interpreter) softMask(o object) *SoftMask {
	d := in.dict(o)
	group, _ := in.resolve(d["G"]).(*stream)
	if group == nil || in.active[group] {
		return nil // includes /None
	}
	page := &Page{Width: in.page.Width, Height: in.page.Height}
	mask := interpreter{decoder: in.decoder, page: page, state: initialState(in.state.ctm), res: in.res}
	if err := mask.form(group); err != nil {
		in.err = err
		return nil
	}
	m := &SoftMask{Items: page.Items, Luminosity: in.name(d["S"]) == "Luminosity"}
	if tr := d["TR"]; tr != nil {
		if f := in.function(tr, 1, 0); f != nil {
			var table [256]uint8
			for i := range table {
				c, ok := f(float64(i) / 255)
				if !ok {
					return m
				}
				table[i] = channel(c[0])
			}
			m.Transfer = &table
		}
	}
	return m
}

// A form runs in its own graphics state, clipped to its bounding box.
// Recursive references are ignored. A shared form may still be drawn
// several times in one page or in different pages.
func (in *interpreter) form(x *stream) error {
	if in.active[x] || len(in.active) >= 16 {
		return nil
	}
	data, err := in.streamBytes(x)
	if err != nil {
		return in.err
	}
	child := interpreter{decoder: in.decoder, page: in.page, state: in.state, res: in.res}
	// A transparency group starts with normal opacity and no soft mask.
	// Apply the caller's alpha and mask once, after its objects overlap.
	layer := false
	if in.name(in.dict(x.dict["Group"])["S"]) == "Transparency" {
		child.state.fill.A, child.state.stroke.Color.A = 255, 255
		child.state.mask = nil
		layer = in.state.fill.A != 255 || in.state.mask != nil
		if layer {
			child.state.clip = nil
			child.page = &Page{Width: in.page.Width, Height: in.page.Height}
		}
	}
	if res := in.dict(x.dict["Resources"]); res != nil {
		child.res = res
	}
	child.state.ctm = matrix(in.array(x.dict["Matrix"])).Then(in.state.ctm)
	child.base = child.state.ctm
	if b := in.rectangle(x.dict["BBox"]); b != nil {
		r := box(*b)
		child.rect(r.X, r.Y, r.W, r.H)
		child.clip = "W"
		child.endPath("n")
	}
	if child.visible().Empty() {
		return nil
	}
	in.finishLine()
	in.active[x] = true
	err = in.walk(data, child.execute)
	delete(in.active, x)
	child.finishLine()
	if layer {
		in.page.Text = append(in.page.Text, child.page.Text...)
		in.page.Unreadable = in.page.Unreadable || child.page.Unreadable
		if len(child.page.Items) != 0 && in.state.fill.A != 0 {
			bounds := child.page.Items[0].Bounds
			for _, it := range child.page.Items[1:] {
				bounds = bounds.Union(it.Bounds)
			}
			in.add(Item{Group: child.page.Items, Bounds: bounds, Fill: in.state.fill})
		}
	}
	return err
}
