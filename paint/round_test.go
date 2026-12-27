package paint

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"golang.org/x/image/vector"
)

// Repainting part of a corner, for example after a color change below
// it, must leave both its fill and its clip mask unchanged.
func TestRoundPartialRepaint(t *testing.T) {
	p := &painter{rz: new(vector.Rasterizer)}
	all := image.Rect(0, 0, 128, 128)
	rad := radii{{112.5, 112.5}}
	for _, r := range []frect{{1.40625, 2.5, 318.59375, 1255}, {0, 0, 320, 1256}, {-40, -22, 650, 740}} {
		for _, c := range []color.NRGBA{{0, 128, 128, 255}, {200, 30, 90, 100}} {
			render := func(clip image.Rectangle) (*image.RGBA, *image.Alpha) {
				dst := image.NewRGBA(clip)
				fillRect(dst, clip, color.NRGBA{44, 200, 80, 255})
				p.fillRounded(dst, r, rad, c)
				return dst, p.roundedMask(clip, r, rad)
			}
			full, mask := render(all)
			for _, clip := range []image.Rectangle{image.Rect(0, 37, 128, 119), image.Rect(23, 7, 96, 88), image.Rect(0, 0, 49, 121)} {
				part, m := render(clip)
				for y := clip.Min.Y; y < clip.Max.Y; y++ {
					for x := clip.Min.X; x < clip.Max.X; x++ {
						if part.RGBAAt(x, y) != full.RGBAAt(x, y) || m.AlphaAt(x, y) != mask.AlphaAt(x, y) {
							t.Fatalf("box %v, color %v, clip %v differs at (%d, %d)", r, c, clip, x, y)
						}
					}
				}
			}
		}
	}
}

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

// Compare with the complete outer-minus-inner path, including clipped
// corners, empty interiors, translucent colors and unequal side widths.
func TestRoundBorder(t *testing.T) {
	var scratch rasterBuffers
	p := &painter{rz: &scratch.rz, roundOps: scratch.round[:0]}
	for _, o := range []frect{{0, 0, 1024, 800}, {-30, 5, 130, 144}, {-3, -151, 80, 9}, {1, 1, 20, 21}} {
		for _, rad := range []radii{uniformRadii(8), uniformRadii(3.6), {{8, 5}, {4, 1}, {1, 1}, {0, 0}}} {
			for _, bw := range [][4]float64{{1, 1, 1, 1}, {2, 0, 7, 4}, {15, 9, 4, 9}, {0, 8, 4, 6}} {
				in := o.inset(bw[0], bw[1], bw[2], bw[3])
				inner := rad.shrink(bw[0], bw[1], bw[2], bw[3])
				for _, clip := range []image.Rectangle{o.snap(), image.Rect(20, -6, 91, 100), image.Rect(128, 128, 512, 512), image.Rect(-3, -3, 80, 9)} {
					if clip.Intersect(o.snap()).Empty() {
						continue
					}
					for _, c := range []color.NRGBA{{44, 77, 199, 255}, {28, 199, 180, 103}} {
						got, want := image.NewRGBA(clip), image.NewRGBA(clip)
						fillRect(got, clip, color.NRGBA{104, 180, 116, 200})
						copy(want.Pix, got.Pix)
						p.roundBorder(got, o, in, rad, inner, c)
						var pa path
						pa.roundRect(o, rad, false)
						pa.roundRect(in, inner, true)
						p.fillPath(want, &pa, c)
						for i, v := range got.Pix {
							if d := int(v) - int(want.Pix[i]); d < -1 || d > 1 {
								t.Fatalf("box %v radii %v widths %v clip %v color %v: channel %d at %d,%d got %d, want %d", o, rad, bw, clip, c, i%4, clip.Min.X+i/4%clip.Dx(), clip.Min.Y+i/4/clip.Dx(), v, want.Pix[i])
							}
						}
					}
				}
			}
		}
	}
}

func BenchmarkRoundBorder(b *testing.B) {
	o := frect{0, 0, 1024, 624}
	rad := uniformRadii(16)
	in, inner := o.inset(2, 2, 2, 2), rad.shrink(2, 2, 2, 2)
	c := color.NRGBA{47, 51, 57, 255}
	for _, name := range []string{"path", "edges"} {
		b.Run(name, func(b *testing.B) {
			var scratch rasterBuffers
			p := &painter{rz: &scratch.rz, roundOps: scratch.round[:0]}
			dst := image.NewRGBA(o.snap())
			b.ReportAllocs()
			for b.Loop() {
				if name == "edges" {
					p.roundBorder(dst, o, in, rad, inner, c)
				} else {
					var pa path
					pa.roundRect(o, rad, false)
					pa.roundRect(in, inner, true)
					p.fillPath(dst, &pa, c)
				}
			}
		})
	}
}
