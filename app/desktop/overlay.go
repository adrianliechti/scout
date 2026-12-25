package main

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"sync"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/devtools"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Link previews and the element picker sit above the page pixels. Keep
// these in the app, alongside the equivalent DOM overlays in canvas mode.
type overlays struct {
	link          string
	exitNotice    bool
	highlight     *devtools.Highlight
	status, label caption
	boxes         [4]bool
}

type caption struct {
	text  string
	ratio float64
	width int
	size  image.Point
}

var captionFont = sync.OnceValue(func() *opentype.Font {
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	return f
})

func (n *nativePage) caption(c *caption, id uint64, text string, width int) shell.Layer {
	// Bound shaping work even for a very long data URL.
	if len(text) > 2048 {
		text = text[:2048]
	}
	layer := shell.Layer{ID: id}
	if c.text != text || c.ratio != n.ratio || c.width != width {
		face, _ := opentype.NewFace(captionFont(), &opentype.FaceOptions{Size: 12 * n.ratio, DPI: 72})
		defer face.Close()
		pad := n.pixel(8)
		w := min(width, 2*pad+font.MeasureString(face, text).Ceil())
		h := n.pixel(24)
		img := image.NewRGBA(image.Rect(0, 0, max(1, w), max(1, h)))
		draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{38, 40, 44, 255}), image.Point{}, draw.Src)
		d := font.Drawer{Dst: img, Src: image.White, Face: face, Dot: fixed.P(pad, n.pixel(16))}
		d.DrawString(text)
		*c = caption{text, n.ratio, width, img.Rect.Size()}
		layer.Updates = []*image.RGBA{img}
	}
	layer.Bounds = image.Rectangle{Max: c.size}
	return layer
}

func (n *nativePage) appendOverlays(order []shell.Layer) []shell.Layer {
	w, h := n.bounds.Dx(), n.bounds.Dy()
	if n.exitNotice {
		l := n.caption(&n.status, math.MaxUint64, "Press Esc to exit fullscreen", w)
		l.Bounds = l.Bounds.Add(image.Pt((w-l.Bounds.Dx())/2, n.pixel(24)))
		order = append(order, l)
	} else if n.link != "" {
		l := n.caption(&n.status, math.MaxUint64, n.link, w*65/100)
		l.Bounds = l.Bounds.Add(image.Pt(n.pixel(6), h-l.Bounds.Dy()-n.pixel(6)))
		order = append(order, l)
	} else {
		n.status = caption{}
	}
	if n.highlight == nil {
		n.label = caption{}
		n.boxes = [4]bool{}
		return order
	}
	hl := n.highlight
	// Stretch a solid pixel per box. Clipping happens in the surface, even
	// for highlighted elements many viewports tall.
	for i, box := range []struct {
		rect devtools.Rect
		rgb  uint32
	}{
		{hl.Margin, 0xf6b26b}, {hl.Border, 0xffe599}, {hl.Padding, 0x93c47d}, {hl.Content, 0x6fa8dc},
	} {
		b := box.rect
		x, y := b.X-n.x-n.vx, b.Y-n.y-n.vy
		r := image.Rect(n.device(x), n.device(y), n.device(x+b.W), n.device(y+b.H)).Intersect(image.Rect(0, 0, w, h))
		if r.Empty() {
			n.boxes[i] = false
			continue
		}
		layer := shell.Layer{ID: math.MaxUint64 - 2 - uint64(i), Bounds: r, Size: image.Pt(1, 1)}
		if !n.boxes[i] {
			p := image.NewRGBA(image.Rect(0, 0, 1, 1))
			p.Set(0, 0, color.NRGBA{uint8(box.rgb >> 16), uint8(box.rgb >> 8), uint8(box.rgb), 110})
			layer.Updates = []*image.RGBA{p}
			n.boxes[i] = true
		}
		order = append(order, layer)
	}
	l := n.caption(&n.label, math.MaxUint64-1, hl.Label, w)
	x := max(0, min(w-l.Bounds.Dx(), n.device(hl.Border.X-n.x-n.vx)))
	y := max(0, n.device(hl.Border.Y-n.y-n.vy)-n.pixel(26))
	l.Bounds = l.Bounds.Add(image.Pt(x, y))
	return append(order, l)
}
