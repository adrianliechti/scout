package browser

import (
	"image"
	"sync"
)

// WebGL and WebGPU can hand a frame to the window while the GPU still
// works. JS snapshots and the compositor share that frame's single read.
type canvasBuffers struct {
	surface *cvSurface
	// reading is what the canvas shows, until surface.img has it; lent is the
	// image that a window has from the last one
	reading *canvasReading
	lent    *image.RGBA
	images  []*image.RGBA
}

func opaquePixels(pix []byte) {
	for i := 3; i < len(pix); i += 4 {
		pix[i] = 255
	}
}

// A canvasReading is what a canvas shows on its way from the GPU. Whoever needs
// it finishes it, on any goroutine.
type canvasReading struct {
	img         *image.RGBA
	once        sync.Once
	wait        func(pix []byte) error
	premultiply bool
	opaque      bool
}

func (r *canvasReading) finish() {
	r.once.Do(func() {
		// (the driver tells the page about a failure, as it waits for the
		// same later)
		if r.wait(r.img.Pix) == nil {
			if r.premultiply {
				toPremultiplied(r.img)
			}
			if r.opaque {
				opaquePixels(r.img.Pix)
			}
		}
		r.wait = nil
	})
}

// settle waits for the reading there is.
func (g *canvasBuffers) settle() {
	if r := g.reading; r != nil {
		g.reading = nil
		r.finish()
		g.surface.img = r.img
	}
}

// spare returns an image for what the canvas shows, other than the one it
// has and the one that a window may be taking.
func (g *canvasBuffers) spare(w, h int) *image.RGBA {
	keep := g.images[:0]
	var out *image.RGBA
	for _, im := range g.images {
		if im.Rect.Dx() != w || im.Rect.Dy() != h {
			continue
		}
		keep = append(keep, im)
		if im != g.surface.img && im != g.lent {
			out = im
		}
	}
	clear(g.images[len(keep):])
	g.images = keep
	if out == nil {
		out = image.NewRGBA(image.Rect(0, 0, w, h))
		g.images = append(g.images, out)
	}
	return out
}
