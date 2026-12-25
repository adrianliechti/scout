package layout

import "math"

// Transforms are 2D affine maps (CSS Transforms 1 §6): a transform list
// flattened to matrix(a, b, c, d, e, f) applied around the transform
// origin. 3D transforms are flattened to their 2D part (no perspective).

// Xform is a 2D affine transform: x' = A*x + C*y + E, y' = B*x + D*y + F.
type Xform struct{ A, B, C, D, E, F float64 }

// Identity is the identity transform.
var Identity = Xform{A: 1, D: 1}

// IsIdentity reports whether x changes nothing.
func (x Xform) IsIdentity() bool {
	return x.A == 1 && x.B == 0 && x.C == 0 && x.D == 1 && x.E == 0 && x.F == 0
}

// Uniform returns k when x is a uniform positive scale by k plus a
// translation (axis-aligned, no reflection).
func (x Xform) Uniform() (k float64, ok bool) {
	if x.B != 0 || x.C != 0 || x.A != x.D || !(x.A > 0) {
		return 0, false
	}
	return x.A, true
}

// Det returns the determinant of the linear part.
func (x Xform) Det() float64 { return x.A*x.D - x.B*x.C }

// Then returns the transform applying x, then y.
func (x Xform) Then(y Xform) Xform {
	return Xform{
		A: y.A*x.A + y.C*x.B,
		B: y.B*x.A + y.D*x.B,
		C: y.A*x.C + y.C*x.D,
		D: y.B*x.C + y.D*x.D,
		E: y.A*x.E + y.C*x.F + y.E,
		F: y.B*x.E + y.D*x.F + y.F,
	}
}

// Point maps a point.
func (x Xform) Point(px, py float64) (float64, float64) {
	return x.A*px + x.C*py + x.E, x.B*px + x.D*py + x.F
}

// Inverse maps a point back (ok false for a degenerate transform).
func (x Xform) Inverse(px, py float64) (float64, float64, bool) {
	det := x.Det()
	if math.Abs(det) < 1e-12 || math.IsNaN(det) || math.IsInf(det, 0) {
		return 0, 0, false
	}
	dx, dy := px-x.E, py-x.F
	return (x.D*dx - x.C*dy) / det, (-x.B*dx + x.A*dy) / det, true
}

// Invert returns the inverse transform (ok false when degenerate).
func (x Xform) Invert() (Xform, bool) {
	det := x.Det()
	if math.Abs(det) < 1e-12 || math.IsNaN(det) || math.IsInf(det, 0) {
		return Xform{}, false
	}
	a, b, c, d := x.D/det, -x.B/det, -x.C/det, x.A/det
	return Xform{A: a, B: b, C: c, D: d, E: -(a*x.E + c*x.F), F: -(b*x.E + d*x.F)}, true
}

// Rect maps a rectangle: the axis-aligned bounding box of its corners (as
// getBoundingClientRect reports a transformed box).
func (x Xform) Rect(r Rect) Rect {
	if x.IsIdentity() {
		return r
	}
	if k, ok := x.Uniform(); ok {
		return Rect{k*r.X + x.E, k*r.Y + x.F, k * r.W, k * r.H}
	}
	return x.Quad(r).Bounds()
}

// Quad is a quadrilateral: the corners of a transformed rectangle in the
// order top-left, top-right, bottom-right, bottom-left.
type Quad [4][2]float64

// Quad maps the corners of a rectangle.
func (x Xform) Quad(r Rect) Quad {
	var q Quad
	for i, c := range [4][2]float64{{r.X, r.Y}, {r.Right(), r.Y}, {r.Right(), r.Bottom()}, {r.X, r.Bottom()}} {
		q[i][0], q[i][1] = x.Point(c[0], c[1])
	}
	return q
}

// Bounds returns the axis-aligned bounding box of a quad.
func (q Quad) Bounds() Rect {
	x0, y0, x1, y1 := q[0][0], q[0][1], q[0][0], q[0][1]
	for _, p := range q[1:] {
		x0, x1 = math.Min(x0, p[0]), math.Max(x1, p[0])
		y0, y1 = math.Min(y0, p[1]), math.Max(y1, p[1])
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// ownXform is the transform b's transform property applies, around its
// transform origin: translate(origin) · matrix · translate(-origin).
func (b *Box) ownXform() Xform {
	if !b.transformed() {
		return Identity
	}
	t := b.Style.Transform
	r := b.BorderBox()
	ox, _ := t.Origin[0].Resolve(r.W)
	oy, _ := t.Origin[1].Resolve(r.H)
	if t.Origin == ([2]Length{}) {
		ox, oy = r.W/2, r.H/2
	}
	cx, cy := r.X+ox, r.Y+oy
	// translation percentages are of the border box
	tx := t.E + t.PctX/100*r.W + t.PctYX/100*r.H
	ty := t.F + t.PctY/100*r.H + t.PctXY/100*r.W
	m := Xform{A: t.A, B: t.B, C: t.C, D: t.D}
	for _, v := range [6]float64{m.A, m.B, m.C, m.D, tx, ty} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Identity
		}
	}
	m.E = cx + tx - (m.A*cx + m.C*cy)
	m.F = cy + ty - (m.B*cx + m.D*cy)
	return m
}

// transformed reports whether b has a transform of its own: a text run
// shares its element's style, but not its transform, and inline boxes have
// none (css-transforms-1 §2).
func (b *Box) transformed() bool {
	return !b.IsInline() && b.Style.Transform != nil
}

// Transformed reports whether a transform applies to b itself.
func (b *Box) Transformed() bool { return b.transformed() }

// containsFixed reports whether b is the containing block of its fixed
// positioned descendants, containsAbs of its absolutely positioned ones.
func (b *Box) containsFixed() bool {
	return b.transformed() || b.Style.FixedCB || b.Style.contained()
}

func (b *Box) containsAbs() bool { return b.Style.isPositioned() || b.containsFixed() }

// Contains reports whether b is the containing block of its absolutely
// positioned descendants, or of its fixed positioned ones.
func (b *Box) Contains(fixed bool) bool {
	if fixed {
		return b.containsFixed()
	}
	return b.containsAbs()
}

// Xform returns the accumulated transform of b and its ancestors: the
// mapping from b's layout coordinates to the document.
func (b *Box) Xform() Xform {
	x := Identity
	for p := b; p != nil; p = p.Parent {
		if p.Style != nil && p.transformed() {
			x = x.Then(p.ownXform())
		}
	}
	return x
}

// ownClip returns the clip b's clip or clip-path property applies to b
// and its descendants, in b's layout coordinates.
func (b *Box) ownClip() (Rect, bool) {
	st := b.Style
	if st.ClipKind == ClipNone || b.kind == kText {
		return Rect{}, false
	}
	r := b.BorderBox()
	v := func(i int, base float64) (float64, bool) {
		l := st.ClipBox[i]
		if l.IsAuto() {
			return 0, false
		}
		return l.Resolve(base)
	}
	switch st.ClipKind {
	case ClipRectKind:
		// clip: rect(top, right, bottom, left), offsets from the top left
		// border corner; auto is the border edge
		if !st.isPositioned() || st.Position == PositionRelative || st.Position == PositionSticky {
			return Rect{}, false
		}
		x0, y0, x1, y1 := r.X, r.Y, r.Right(), r.Bottom()
		if t, ok := v(0, r.H); ok {
			y0 = r.Y + t
		}
		if rr, ok := v(1, r.W); ok {
			x1 = r.X + rr
		}
		if bb, ok := v(2, r.H); ok {
			y1 = r.Y + bb
		}
		if l, ok := v(3, r.W); ok {
			x0 = r.X + l
		}
		return Rect{x0, y0, math.Max(0, x1-x0), math.Max(0, y1-y0)}, true
	case ClipInset:
		t, _ := v(0, r.H)
		rr, _ := v(1, r.W)
		bb, _ := v(2, r.H)
		l, _ := v(3, r.W)
		return Rect{r.X + l, r.Y + t, math.Max(0, r.W-l-rr), math.Max(0, r.H-t-bb)}, true
	case ClipShapeKind:
		// the shape's bounding box (painting clips to the shape itself)
		if g, ok := b.ClipPath(); ok && g.Kind != ShapePath {
			return g.Bounds(), true
		}
	}
	return Rect{}, false
}

// Shape is a clip-path basic shape resolved against its reference box, in
// the box's layout coordinates (CSS px).
type Shape struct {
	Kind    ShapeKind
	EvenOdd bool
	// Ref is the reference box.
	Ref Rect
	// circle() and ellipse(): the center and radii. A rounded polygon uses RX.
	CX, CY, RX, RY float64
	// inset(): the rectangle and its corner radii (top-left, top-right,
	// bottom-right, bottom-left; horizontal and vertical), scaled down
	// where they overlap.
	Rect  Rect
	Radii [4][2]float64
	// polygon(): the vertices; path(): the SVG path data, relative to
	// Ref's top left corner.
	Points  [][2]float64
	Path    string
	Outline *ShapeOutline
}

// Bounds returns the box the shape fits in (Ref for a path).
func (g *Shape) Bounds() Rect {
	switch g.Kind {
	case ShapeCircle, ShapeEllipse:
		return Rect{g.CX - g.RX, g.CY - g.RY, 2 * g.RX, 2 * g.RY}
	case ShapeInset:
		return g.Rect
	case ShapePolygon:
		if len(g.Points) == 0 {
			return Rect{}
		}
		x0, y0, x1, y1 := g.Points[0][0], g.Points[0][1], g.Points[0][0], g.Points[0][1]
		for _, p := range g.Points[1:] {
			x0, y0 = math.Min(x0, p[0]), math.Min(y0, p[1])
			x1, y1 = math.Max(x1, p[0]), math.Max(y1, p[1])
		}
		return Rect{x0, y0, x1 - x0, y1 - y0}
	}
	return g.Ref
}

// ClipPath resolves b's clip-path basic shape (CSS Shapes 1 §3.1) against
// its reference box; false if it has none.
func (b *Box) ClipPath() (Shape, bool) {
	cs := b.Style.ClipShape
	if cs == nil || b.kind == kText {
		return Shape{}, false
	}
	return b.shape(cs), true
}

// curve returns the border or padding box of b (AreaBorder, AreaPadding)
// with its rounded corners.
func (b *Box) curve(area uint8) Shape {
	return b.shape(&ClipShape{Kind: ShapeInset, Radius: b.Style.Radius, BoxCorners: true, Box: area})
}

// shape resolves a basic shape against its reference box of b.
func (b *Box) shape(cs *ClipShape) Shape {
	ref := b.BorderBox()
	switch cs.Box {
	case AreaHalfBorder:
		p := b.PaddingBox()
		ref = Rect{(ref.X + p.X) / 2, (ref.Y + p.Y) / 2, (ref.W + p.W) / 2, (ref.H + p.H) / 2}
	case AreaPadding:
		ref = b.PaddingBox()
	case AreaContent:
		ref = b.ContentBox()
	case AreaMargin:
		ref = b.MarginBox()
	}
	rw, rh := ref.W, ref.H
	if cs.BoxCorners {
		// the border radii, of the border box, to the reference box
		bb := b.BorderBox()
		rw, rh = bb.W, bb.H
	}
	g := cs.in(ref, rw, rh)
	if cs.BoxCorners && cs.Box != AreaBorder {
		// the inner (outer) edges' curves (CSS Backgrounds 3 §5.2)
		var d [4]float64 // top, right, bottom, left
		for i := range d {
			switch cs.Box {
			case AreaHalfBorder:
				d[i] = b.Border[i] / 2
			case AreaPadding:
				d[i] = b.Border[i]
			case AreaContent:
				d[i] = b.Border[i] + b.Padding[i]
			case AreaMargin:
				d[i] = -b.Margin[i]
			}
		}
		adj := func(v, by float64) float64 {
			if v <= 0 {
				return 0
			}
			return math.Max(0, v-by)
		}
		g.Radii = [4][2]float64{
			{adj(g.Radii[0][0], d[Left]), adj(g.Radii[0][1], d[Top])},
			{adj(g.Radii[1][0], d[Right]), adj(g.Radii[1][1], d[Top])},
			{adj(g.Radii[2][0], d[Right]), adj(g.Radii[2][1], d[Bottom])},
			{adj(g.Radii[3][0], d[Left]), adj(g.Radii[3][1], d[Bottom])},
		}
	}
	return g
}

// PolygonCorner returns the tangent points and arc at vertex i (CSS
// Shapes §3.1). Clamp each corner to half of either adjoining edge.
// A radius of zero keeps the original vertex, including duplicate and
// collinear points. Painting and hit testing use the same construction.
func (g *Shape) PolygonCorner(i int) (from, to [2]float64, radius float64, clockwise bool) {
	n := len(g.Points)
	a, o, b := g.Points[(i+n-1)%n], g.Points[i], g.Points[(i+1)%n]
	ax, ay, bx, by := a[0]-o[0], a[1]-o[1], b[0]-o[0], b[1]-o[1]
	la, lb := math.Hypot(ax, ay), math.Hypot(bx, by)
	if !(la > 0 && lb > 0 && g.RX > 0) {
		return o, o, 0, false
	}
	ax, ay, bx, by = ax/la, ay/la, bx/lb, by/lb
	cross := ax*by - ay*bx
	if math.Abs(cross) < 1e-12 {
		return o, o, 0, false
	}
	// tan(angle/2) from the unit directions of the two edges.
	tan := math.Abs(cross) / (1 + ax*bx + ay*by)
	d := math.Min(g.RX/tan, math.Min(la, lb)/2)
	r := d * tan
	if !(d > 0 && r > 0) {
		return o, o, 0, false
	}
	return [2]float64{o[0] + d*ax, o[1] + d*ay}, [2]float64{o[0] + d*bx, o[1] + d*by}, r, cross < 0
}

// Rounding replaces the tip of the corner by an arc. Only points
// inside the tangent triangle but outside its circle change winding.
func (g *Shape) cornerWinding(i int, x, y float64) int {
	a, b, r, cw := g.PolygonCorner(i)
	if r == 0 {
		return 0
	}
	o := g.Points[i]
	ax, ay, bx, by := a[0]-o[0], a[1]-o[1], b[0]-o[0], b[1]-o[1]
	x, y = x-o[0], y-o[1]
	det := ax*by - ay*bx
	if det == 0 {
		return 0
	}
	u, v := (x*by-y*bx)/det, (ax*y-ay*x)/det
	if u < 0 || v < 0 || u+v > 1 {
		return 0
	}
	s := r / math.Hypot(ax, ay)
	if !cw {
		s = -s
	}
	if math.Hypot(x-ax-ay*s, y-ay+ax*s) <= r {
		return 0
	}
	if cw {
		return -1
	}
	return 1
}

// contains reports whether a point is in the shape (true for a path, whose
// commands only painting reads).
func (g *Shape) contains(x, y float64) bool {
	switch g.Kind {
	case ShapeCircle, ShapeEllipse:
		if !(g.RX > 0) || !(g.RY > 0) {
			return false
		}
		dx, dy := (x-g.CX)/g.RX, (y-g.CY)/g.RY
		return dx*dx+dy*dy <= 1
	case ShapeInset:
		return g.touches(Rect{x, y, 0, 0})
	case ShapePolygon:
		wind := 0
		for i, a := range g.Points {
			if g.RX > 0 {
				wind += g.cornerWinding(i, x, y)
			}
			b := g.Points[(i+1)%len(g.Points)]
			if a[1] <= y == (b[1] <= y) {
				continue
			}
			if x < a[0]+(y-a[1])/(b[1]-a[1])*(b[0]-a[0]) {
				if b[1] > a[1] {
					wind++
				} else {
					wind--
				}
			}
		}
		if g.EvenOdd {
			return wind%2 != 0
		}
		return wind != 0
	}
	return true
}

// touches reports whether r touches the rounded rectangle of an inset().
func (g *Shape) touches(r Rect) bool {
	o := g.Rect
	if r.Right() < o.X || r.X > o.Right() || r.Bottom() < o.Y || r.Y > o.Bottom() {
		return false
	}
	for i, rad := range g.Radii {
		rx, ry := rad[0], rad[1]
		if rx <= 0 || ry <= 0 {
			continue
		}
		// the point of r nearest to the center of the corner's ellipse, if
		// all of r is in that corner
		var dx, dy float64
		if i == 0 || i == 3 {
			dx = o.X + rx - r.Right()
		} else {
			dx = r.X - (o.Right() - rx)
		}
		if i < 2 {
			dy = o.Y + ry - r.Bottom()
		} else {
			dy = r.Y - (o.Bottom() - ry)
		}
		if dx > 0 && dy > 0 && (dx/rx)*(dx/rx)+(dy/ry)*(dy/ry) > 1 {
			return false
		}
	}
	return true
}

// In resolves a basic shape in its reference box.
func (cs *ClipShape) In(ref Rect) Shape { return cs.in(ref, ref.W, ref.H) }

// in resolves a basic shape in its reference box; percentages of its radii
// are of a box of rw by rh.
func (cs *ClipShape) in(ref Rect, rw, rh float64) Shape {
	g := Shape{Kind: cs.Kind, Ref: ref, Path: cs.Path, Outline: cs.Outline, EvenOdd: cs.EvenOdd}
	w, h := ref.W, ref.H
	res := func(l Length, base float64) float64 { return l.Or(base, 0) }
	switch cs.Kind {
	case ShapeCircle, ShapeEllipse:
		cx, cy := res(cs.Center[0], w), res(cs.Center[1], h)
		g.CX, g.CY = ref.X+cx, ref.Y+cy
		// the distances to the sides and corners
		dx0, dx1, dy0, dy1 := math.Abs(cx), math.Abs(w-cx), math.Abs(cy), math.Abs(h-cy)
		radius := func(kind RadialSize, l Length, base float64, near, far float64) float64 {
			switch kind {
			case ExplicitSize:
				return math.Max(0, res(l, base))
			case FarthestSide:
				return far
			case ClosestCorner:
				return math.Hypot(math.Min(dx0, dx1), math.Min(dy0, dy1))
			case FarthestCorner:
				return math.Hypot(math.Max(dx0, dx1), math.Max(dy0, dy1))
			}
			return near
		}
		if cs.Kind == ShapeCircle {
			// percentages of the normalized diagonal
			d := math.Hypot(w, h) / math.Sqrt2
			r := radius(cs.RXKind, cs.RX, d, math.Min(math.Min(dx0, dx1), math.Min(dy0, dy1)), math.Max(math.Max(dx0, dx1), math.Max(dy0, dy1)))
			g.RX, g.RY = r, r
		} else {
			g.RX = radius(cs.RXKind, cs.RX, w, math.Min(dx0, dx1), math.Max(dx0, dx1))
			g.RY = radius(cs.RYKind, cs.RY, h, math.Min(dy0, dy1), math.Max(dy0, dy1))
		}
	case ShapeInset:
		t, r := res(cs.Inset[0], h), res(cs.Inset[1], w)
		bt, l := res(cs.Inset[2], h), res(cs.Inset[3], w)
		if l+r > w { // (CSS Shapes 1: insets past each other scale down)
			l, r = l*w/(l+r), r*w/(l+r)
		}
		if t+bt > h {
			t, bt = t*h/(t+bt), bt*h/(t+bt)
		}
		g.Rect = Rect{ref.X + l, ref.Y + t, math.Max(0, w-l-r), math.Max(0, h-t-bt)}
		if !cs.BoxCorners {
			rw, rh = g.Rect.W, g.Rect.H
		}
		f := 1.0
		for i, c := range cs.Radius {
			rx, ry := math.Max(0, res(c.X, rw)), math.Max(0, res(c.Y, rh))
			if c.Y.Px == 0 && c.Y.Pct == 0 && c.Y.Calc == nil {
				ry = math.Max(0, res(c.X, rh)) // a single value
			}
			if rx > 0 && ry > 0 {
				g.Radii[i] = [2]float64{rx, ry}
			}
		}
		// overlapping radii scale down (CSS Backgrounds 3 §5.5)
		for _, s := range [][3]float64{
			{rw, g.Radii[0][0] + g.Radii[1][0]}, {rw, g.Radii[3][0] + g.Radii[2][0]},
			{rh, g.Radii[0][1] + g.Radii[3][1]}, {rh, g.Radii[1][1] + g.Radii[2][1]},
		} {
			if s[1] > 0 && s[0]/s[1] < f {
				f = s[0] / s[1]
			}
		}
		for i := range g.Radii {
			g.Radii[i][0] *= f
			g.Radii[i][1] *= f
		}
	case ShapePolygon:
		g.RX = res(cs.RX, 0)
		g.Points = make([][2]float64, len(cs.Points))
		for i, p := range cs.Points {
			g.Points[i] = [2]float64{ref.X + res(p[0], w), ref.Y + res(p[1], h)}
		}
	}
	return g
}

// ContainerBox is the next box up b's containing block chain: b's parent,
// or for an absolutely or fixed positioned box the nearest ancestor it is
// positioned in. nil: the viewport.
func (b *Box) ContainerBox() *Box {
	p := b.Parent
	if p == nil || b.Style == nil || b.kind == kText {
		return p
	}
	switch b.Style.Position {
	case PositionAbsolute:
		for p.Parent != nil && !p.containsAbs() {
			p = p.Parent
		}
	case PositionFixed:
		for p.Parent != nil && !p.containsFixed() {
			p = p.Parent
		}
		if p.Parent == nil {
			return nil // the root box never contains fixed boxes
		}
	}
	return p
}

// OverflowClip returns the rectangle b clips its contents to, transformed;
// ok is false for a box that shows what overflows it. grow, if set, gives
// the edges by which a scroll container's rectangle of the given size is
// enlarged (top, right, bottom, left).
func (b *Box) OverflowClip(grow func(w, h float64) [4]float64) (r Rect, ok bool) {
	if b.Style == nil || b.IsInline() || b.kind == kReplaced {
		return Rect{}, false
	}
	cx, cy := b.Style.clipsAxes()
	if !cx && !cy {
		return Rect{}, false
	}
	r = b.clipArea()
	if grow != nil && b.IsScrollContainer() {
		g := grow(r.W, r.H)
		r = Rect{r.X - g[Left], r.Y - g[Top], r.W + g[Left] + g[Right], r.H + g[Top] + g[Bottom]}
	}
	if !cx {
		r.X, r.W = -1e9, 2e9
	}
	if !cy {
		r.Y, r.H = -1e9, 2e9
	}
	return b.Xform().Rect(r), true
}

// OwnClip returns the bounds of the clip or clip-path that applies to b
// and its contents, transformed; ok is false without one.
func (b *Box) OwnClip() (r Rect, ok bool) {
	if b.Style == nil {
		return Rect{}, false
	}
	if r, ok = b.ownClip(); ok {
		r = b.Xform().Rect(r)
	}
	return r, ok
}
