package paint

import (
	"image"
	"image/color"
	"math"

	"github.com/adrianliechti/scout/layout"
)

// resizer paints the corner that resizes a box as Blink does: two dark
// lines across it, 1px wide and with hard edges, and a light one below each.
func (p *painter) resizer(dst *image.RGBA, b *layout.Box) {
	box, _, _, ok := b.Resizer()
	if !ok {
		return
	}
	r := p.frect(b, box)
	s, left := p.s, b.ResizerAtLeft()
	wide := math.Max(s, 1) / 2
	// a line from (12.5, to-12.5) in the corner to its mirror image at the
	// bottom: along x+y = to
	line := func(to, down float64, c color.NRGBA) {
		c = p.col(c)
		area := r.snap().Intersect(dst.Bounds())
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				u, v := float64(x)+0.5-r.x0, float64(y)+0.5-r.y0-down
				if left {
					u = r.w() - u
				}
				if math.Abs(u+v-to*s) <= wide*math.Sqrt2 && math.Abs(v-u) <= (25.75-to)*s && v+down <= 13*s {
					fillRect(dst, image.Rect(x, y, x+1, y+1), c)
				}
			}
		}
	}
	dark, light := color.NRGBA{A: 153}, color.NRGBA{255, 255, 255, 153}
	line(19, 0, dark)
	line(23, 0, dark)
	line(19, math.Ceil(s), light)
	line(23, math.Ceil(s), light)
}
