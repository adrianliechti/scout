package webgl

import (
	"math"

	"github.com/adrianliechti/scout/webgl/gl"
)

// drawingBuffer is the framebuffer a canvas shows.
type drawingBuffer struct {
	c       *Context
	w, h    int
	f       *texFormat
	samples int
	color   Texture
	depth   Texture
	single  Texture // the color without its samples; the color itself if it has none
	target  Target
	noColor Target

	off, noRead bool // drawBuffers and readBuffer with NONE
	resolved    bool // single is up to date
	changed     bool // since EndFrame
	shown       bool // by EndFrame: cleared before it is used again
	dirty       bool // changed since Present
}

func (s *drawingBuffer) init(c *Context, w, h int) {
	most := c.info.Limits.Viewport
	*s = drawingBuffer{c: c, w: min(max(w, 1), most), h: min(max(h, 1), most), f: sized[gl.RGBA8], samples: 1, off: s.off, noRead: s.noRead}
	if !c.Attrs.Alpha {
		s.f = sized[gl.RGB8]
	}
	if c.Attrs.Antialias {
		if s.samples = c.info.Limits.Samples; s.samples < 2 {
			s.samples, c.Attrs.Antialias = 1, false
		}
	}
	c.Attrs.AntialiasSamples = s.samples
	make := func(f Format, n int) Texture {
		t, err := c.drv.NewTexture(TextureDesc{Kind: Texture2D, Format: f, W: s.w, H: s.h, D: 1, Levels: 1, Samples: n, Swizzle: NoSwizzle, Target: true})
		if err != nil {
			return nil
		}
		return t
	}
	s.color = make(RGBA8, s.samples)
	s.single = s.color
	if s.samples > 1 {
		s.single = make(RGBA8, 1)
	}
	s.target = Target{Colors: []Surface{{Texture: s.color}}, W: s.w, H: s.h}
	if c.Attrs.Depth || c.Attrs.Stencil {
		f := Depth24
		if c.Attrs.Stencil {
			f = Depth24Stencil8
		}
		s.depth = make(f, s.samples)
		if c.Attrs.Depth {
			s.target.Depth = Surface{Texture: s.depth}
		}
		if c.Attrs.Stencil {
			s.target.Stencil = Surface{Texture: s.depth}
		}
	}
	s.noColor = s.target
	s.noColor.Colors = []Surface{{}}
	s.erase()
}

func (s *drawingBuffer) erase() {
	k := Clear{Target: &s.target, Scissor: Rect{W: s.w, H: s.h}, Color: []bool{true}, Write: [4]bool{true, true, true, true}, StencilMask: 0xff}
	if !s.c.Attrs.Alpha {
		k.Value[3] = math.Float32bits(1)
	}
	if s.target.Depth.Texture != nil {
		k.Depth, k.DepthValue = true, 1
	}
	k.Stencil = s.target.Stencil.Texture != nil
	s.c.drv.Clear(&k)
	s.resolved = false
}

// fresh clears what was shown, before it is drawn to or read again.
func (s *drawingBuffer) fresh() {
	if s.shown {
		if s.dirty && s.c.Keep != nil {
			s.c.Keep()
		}
		s.shown = false
		s.erase()
	}
}

func (s *drawingBuffer) touch() {
	s.resolved, s.dirty = false, true
	if !s.changed {
		s.changed = true
		if s.c.Changed != nil {
			s.c.Changed()
		}
	}
}

func (s *drawingBuffer) resolve() {
	if s.samples > 1 && !s.resolved {
		r := Rect{W: s.w, H: s.h}
		s.c.drv.Blit(&Blit{From: &s.target, To: &Target{Colors: []Surface{{Texture: s.single}}, W: s.w, H: s.h}, Src: r, Dst: r, Scissor: r, Color: true})
	}
	s.resolved = true
}

func (s *drawingBuffer) source() *readFrom {
	s.fresh()
	s.resolve()
	return &readFrom{Surface{Texture: s.single}, s.f, s.w, s.h}
}

// Size is the drawing buffer's.
func (c *Context) Size() (w, h int) { return c.screen.w, c.screen.h }

// Resize gives the drawing buffer another size, and clears it.
func (c *Context) Resize(w, h int) {
	c.last = lastDraw{}
	for _, t := range []Texture{c.screen.color, c.screen.depth} {
		if t != nil {
			t.Free()
		}
	}
	if c.screen.samples > 1 {
		c.screen.single.Free()
	}
	c.screen.init(c, w, h)
	c.screen.touch()
}

// EndFrame shows the drawing buffer as it is: what is drawn from now on
// belongs to the next frame, which starts empty unless the context
// preserves its drawing buffer.
func (c *Context) EndFrame() {
	c.last = lastDraw{} // (the next one clears the drawing buffer first)
	c.screen.changed = false
	c.screen.shown = !c.Attrs.PreserveDrawingBuffer
}

// Start has the GPU draw what was asked for, so that Present waits less. (In
// software that would only draw frames that nobody looks at.)
func (c *Context) Start() {
	if !c.info.Software {
		c.drv.Flush()
	}
}

// TakeFrame is EndFrame for one who keeps the frame: the next starts empty
// in any case.
func (c *Context) TakeFrame() {
	c.EndFrame()
	c.screen.shown = true
}

// Unchanged has Changed told about the next change without a new frame, for
// a canvas nobody sees.
func (c *Context) Unchanged() { c.screen.changed = false }

// Dirty tells whether the drawing buffer changed since Present.
func (c *Context) Dirty() bool { return c.screen.dirty }

// Present reads what the canvas shows into pix, four bytes a pixel and rows
// from the top.
func (c *Context) Present(pix []byte) {
	c.screen.dirty = false
	c.screen.resolve()
	c.read(pix)
}

// PresentLater is Present for those who can wait for the GPU on another
// goroutine: there the function that it returns, which is to be called once,
// sets pix. It returns nil if the driver can't do that.
func (c *Context) PresentLater() func(pix []byte) error {
	d, ok := c.drv.(LaterReader)
	if !ok {
		return nil
	}
	s := &c.screen
	s.resolve()
	w, h := s.w, s.h
	wait := d.ReadLater(Surface{Texture: s.single}, Rect{W: w, H: h})
	if wait == nil {
		return nil
	}
	s.dirty = false
	return func(pix []byte) error {
		return wait(func(from []byte) {
			n := 4 * w
			for y := range h {
				copy(pix[y*n:(y+1)*n], from[(h-1-y)*n:])
			}
		})
	}
}

// Pixels reads the drawing buffer as a page finds it: empty after EndFrame.
func (c *Context) Pixels(pix []byte) {
	c.screen.source()
	c.read(pix)
}

func (c *Context) read(pix []byte) {
	s := &c.screen
	c.drv.Read(Surface{Texture: s.single}, Rect{W: s.w, H: s.h}, pix)
	n := 4 * s.w
	row := make([]byte, n)
	for y := range s.h / 2 {
		a, b := pix[y*n:(y+1)*n], pix[(s.h-1-y)*n:(s.h-y)*n]
		copy(row, a)
		copy(a, b)
		copy(b, row)
	}
}
