package paint

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"golang.org/x/image/vector"
)

// Rounded rectangles filled, masked and clipped to by their corners are as
// those rasterized whole.
func TestRoundParts(t *testing.T) {
	p := &painter{rz: new(vector.Rasterizer), alpha: 1, s: 1, sh: &shared{}}
	near := func(what string, got, want []uint8) {
		t.Helper()
		for i := range got {
			if d := int(got[i]) - int(want[i]); d < -1 || d > 1 {
				t.Errorf("%s: %d at %d, want %d", what, got[i], i, want[i])
				return
			}
		}
	}
	backdrop := func(r image.Rectangle) *image.RGBA {
		im := image.NewRGBA(r)
		for i := range im.Pix {
			im.Pix[i] = uint8(i * 7 % 200)
			if i%4 == 3 {
				im.Pix[i] = 200 + uint8(i%56)
			}
		}
		return im
	}
	for _, rad := range []radii{uniformRadii(8), uniformRadii(33.4), {{40, 10}, {5, 30}, {0, 0}, {12.5, 60}}} {
		for _, r := range []frect{{10, 12, 210, 180}, {10, 12, 90, 300}, {-50, -20, 140, 150}, {10, 12, 60, 40}, {10.5, 12, 200, 180}} {
			for _, clip := range []image.Rectangle{image.Rect(0, 0, 256, 256), image.Rect(64, 100, 200, 400), image.Rect(50, 0, 60, 20)} {
				var pa path
				pa.roundRect(r, rad, false)
				near("mask", p.roundedMask(clip, r, rad).Pix, p.maskPath(clip, &pa).Pix)
				for _, c := range []color.NRGBA{{200, 30, 90, 255}, {200, 30, 90, 100}} {
					got, want := backdrop(clip), backdrop(clip)
					p.fillRounded(got, r, rad, c)
					p.fillPath(want, &pa, c)
					near("fill", got.Pix, want.Pix)

					content := func(dst *image.RGBA) {
						dst = dst.SubImage(r.snap()).(*image.RGBA) // (as items are clipped)
						fillRect(dst, image.Rect(-20, -20, 170, 170), c)
						fillRect(dst, image.Rect(20, 20, 400, 150), color.NRGBA{10, 250, 90, 60})
					}
					got, want = backdrop(clip), backdrop(clip)
					p.roundClipped(got, clip, r, rad, content)
					layer := image.NewRGBA(r.snap().Intersect(clip))
					content(layer)
					draw.DrawMask(want, layer.Rect, layer, layer.Rect.Min, p.maskPath(clip, &pa), layer.Rect.Min, draw.Over)
					for i := range got.Pix {
						if d := int(got.Pix[i]) - int(want.Pix[i]); d < -3 || d > 3 { // (rounded once more)
							t.Errorf("clip %v %v %v %v: %d at %d, want %d", rad, r, clip, c, got.Pix[i], i, want.Pix[i])
							break
						}
					}
				}
			}
		}
	}
}
