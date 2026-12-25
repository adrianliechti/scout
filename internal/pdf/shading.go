package pdf

import (
	"image/color"
	"math"

	"github.com/adrianliechti/scout/layout"
)

// Shading describes a gradient in its own coordinate system. Matrix
// takes it to the page, independently of the path that uses it.
type Shading struct {
	Matrix layout.Xform
	Coords [6]float64
	Radial bool
	Colors [257]color.NRGBA
	Extend [2]bool
}

func (in *interpreter) shading(o object, m layout.Xform) *Shading {
	d := in.dict(o)
	n := in.components(d["ColorSpace"])
	if n == 0 || !in.reserveMappings(257) {
		return nil
	}
	g := &Shading{Matrix: m}
	domain := in.numbers(d["Domain"], 2)
	if domain == nil {
		domain = []float64{0, 1}
	}
	switch in.number(d["ShadingType"]) {
	case 1: // a function-based shading that varies along one axis
		domain = in.numbers(d["Domain"], 4)
		if domain == nil {
			domain = []float64{0, 1, 0, 1}
		}
		if domain[1] <= domain[0] || domain[3] <= domain[2] {
			return nil
		}
		g.Matrix = matrix(in.array(d["Matrix"])).Then(m)
		g.Coords[0], g.Coords[2] = domain[0], domain[1]
	case 2:
		coords := in.numbers(d["Coords"], 4)
		if coords == nil || coords[0] == coords[2] && coords[1] == coords[3] {
			return nil
		}
		copy(g.Coords[:], coords)
	case 3:
		coords := in.numbers(d["Coords"], 6)
		if coords == nil || coords[2] < 0 || coords[5] < 0 {
			return nil
		}
		g.Radial = true
		copy(g.Coords[:], coords)
	default:
		return nil
	}
	f := in.function(d["Function"], n, 0)
	if f == nil {
		return nil
	}
	extend := in.array(d["Extend"])
	if len(extend) == 2 {
		g.Extend = [2]bool{extend[0] == true, extend[1] == true}
	}
	for i := range g.Colors {
		t := float64(i) / 256
		v, ok := f(domain[0] + t*(domain[1]-domain[0]))
		if !ok {
			return nil
		}
		g.Colors[i] = deviceColor([6]float64{v[0], v[1], v[2], v[3]}, n, 255)
	}
	return g
}

// A pattern's matrix is relative to the enclosing stream's initial
// coordinate system, not the current path's transform.
func (in *interpreter) patternFill(it *Item) {
	src := in.resolve(in.state.pattern)
	d := in.dict(src)
	m := matrix(in.array(d["Matrix"])).Then(in.base)
	switch in.number(d["PatternType"]) {
	case 2:
		if it.Shading = in.shading(d["Shading"], m); it.Shading != nil {
			return
		}
	case 1:
		if x, ok := src.(*stream); ok && in.number(d["PaintType"]) == 1 {
			in.tiles(it, x, m)
		}
	}
	// Unsupported patterns should not cover the page with solid black.
	it.Fill.A = 0
}

// Colored tiling patterns also wrap single gradients with a soft mask.
// Clip the repeated content to the filled path. Limit expansion before
// looping, in addition to the ordinary form and operator limits.
func (in *interpreter) tiles(it *Item, x *stream, m layout.Xform) {
	b := in.rectangle(x.dict["BBox"])
	dx, _ := numeric(in.resolve(x.dict["XStep"]))
	dy, _ := numeric(in.resolve(x.dict["YStep"]))
	dx, dy = math.Abs(dx), math.Abs(dy)
	inv, ok := m.Invert()
	if !ok || b == nil || dx == 0 || dy == 0 || in.active[x] {
		return
	}
	bounds, rect := pathBox(it.Path, it.Transform)
	bounds = bounds.Intersect(in.visible())
	if bounds.Empty() {
		return
	}
	r, cell := inv.Rect(bounds), box(*b)
	x0 := math.Floor((r.X-cell.Right())/dx) + 1
	y0 := math.Floor((r.Y-cell.Bottom())/dy) + 1
	nx, ny := math.Ceil((r.Right()-cell.X)/dx)-x0, math.Ceil((r.Bottom()-cell.Y)/dy)-y0
	if !(nx >= 1 && ny >= 1 && nx*ny <= 1024) {
		return
	}
	clip := &Clip{Bounds: bounds}
	if !rect {
		clip.Path, clip.Transform, clip.EvenOdd = it.Path, it.Transform, it.EvenOdd
	}
	page := &Page{Width: in.page.Width, Height: in.page.Height}
	tile := interpreter{decoder: in.decoder, page: page, res: in.res, state: initialState(in.base)}
	tile.state.clip = clip
	for j := range int(ny) {
		for i := range int(nx) {
			u, v := (x0+float64(i))*dx, (y0+float64(j))*dy
			tile.state.ctm = in.base.Then(translate(u*m.A+v*m.C, u*m.B+v*m.D))
			if err := tile.form(x); err != nil {
				in.err = err
				return
			}
		}
	}
	if len(page.Items) > 0 {
		in.add(Item{Bounds: bounds, Group: page.Items, Fill: it.Fill})
	}
}
