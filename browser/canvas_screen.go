package browser

import (
	"image"
	"sync"
)

// transferControlToOffscreen() gives the surface of a canvas element to an
// OffscreenCanvas. On the element's loop they have it together. A worker's
// draws on a surface of its own, and at the end of a frame sends the element
// what it shows.

// A cvMoved is the surface of an OffscreenCanvas on its way to another realm.
// It has no context yet, and so no pixels.
type cvMoved struct {
	w, h   int
	screen *cvScreen // nil: it shows nowhere
}

// A cvScreen takes the frames of a worker's canvas to the element.
type cvScreen struct {
	to    *cvSurface // on the loop of owner
	owner *Context

	mu      sync.Mutex
	next    *cvFrame    // that the element has not taken yet
	spare   *image.RGBA // for a frame to come
	copying chan struct{}
}

type cvFrame struct {
	img                   *image.RGBA // nil: nothing was drawn
	w, h                  int
	opaque, glow, tainted bool
}

// move takes a surface from its realm.
func (s *cvSurface) move() *cvMoved {
	m := &cvMoved{w: s.w, h: s.h, screen: s.screen}
	if s.placeholder {
		m.screen = &cvScreen{to: s, owner: s.owner}
	}
	return m
}

// arrive returns the surface for c's realm.
func (m *cvMoved) arrive(c *Context) *cvSurface {
	if m.screen == nil {
		return &cvSurface{w: m.w, h: m.h}
	}
	if m.screen.owner.page == c.page {
		return m.screen.to
	}
	return &cvSurface{w: m.w, h: m.h, screen: m.screen, owner: c}
}

// presentCanvases sends the frames of the canvases that c drew on to their
// elements.
func (c *Context) presentCanvases() {
	list := c.rendering.canvases
	c.rendering.canvases = nil
	for _, s := range list {
		s.presents = false
		s.screen.present(s)
	}
}

func (sc *cvScreen) present(s *cvSurface) {
	if sc.copying != nil { // (the surface may use the image again)
		<-sc.copying
		sc.copying = nil
	}
	f := &cvFrame{w: s.w, h: s.h, opaque: s.opaque, glow: s.glow, tainted: s.tainted}
	if r := s.displayLater(); r != nil {
		done := make(chan struct{})
		sc.copying = done
		go func() { // the worker goes on while the GPU draws
			defer close(done)
			r.finish()
			sc.show(f, r.img)
		}()
		return
	}
	sc.show(f, s.display())
}

// show sends the element a frame with a copy of img.
func (sc *cvScreen) show(f *cvFrame, img *image.RGBA) {
	sc.mu.Lock()
	if img != nil && !img.Rect.Empty() {
		f.img = sc.spare
		sc.spare = nil
		if f.img == nil || f.img.Rect != img.Rect {
			f.img = image.NewRGBA(img.Rect)
		}
		copy(f.img.Pix, img.Pix)
	}
	late := sc.next
	if late != nil { // the element's loop is busy: it skips one
		sc.spare = late.img
	}
	sc.next = f
	sc.mu.Unlock()
	if late == nil {
		sc.owner.post(sc.take)
	}
}

// take has the element show the last frame, on its loop.
func (sc *cvScreen) take() {
	s := sc.to
	sc.mu.Lock()
	f := sc.next
	sc.next = nil
	if s.img != nil {
		sc.spare = s.img
	}
	sc.mu.Unlock()
	s.w, s.h, s.img, s.opaque, s.glow, s.tainted = f.w, f.h, f.img, f.opaque, f.glow, f.tainted
	s.cs, s.float, s.f = nil, false, nil // (display is 8-bit sRGB)
	s.changed()
}
