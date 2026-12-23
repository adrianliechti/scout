package browser

// WebGL contexts: package webgl has their objects, state and rules, and a
// driver that draws. This file connects them to scripts (webgl_calls.go has
// the functions) and to the canvases that show them. gpu.js makes the
// interfaces.

import (
	"fmt"
	"image"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"
	"weak"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/soft"
)

// glState is what a realm has of WebGL.
type glState struct {
	protos map[string]*js.Object // of the interfaces, by name (gpu.js)
	exts   map[string]*js.Object // of the extensions' objects
	source callable              // the pixels of an image (canvas.js)
	fire   callable              // fires an event at a canvas (canvas.js)
	// drawn are the contexts of canvas elements with something new to show
	// at the end of the frame
	drawn []*glContext
	bound bool // the document's contexts end with it
}

// glAgent is what the documents of a page, or a worker, have together.
type glAgent struct {
	live  []weak.Pointer[glContext]
	clock int64
}

// As in Chrome.
const maxGLContexts = 16

func (c *Context) glAgent() *glAgent {
	if c.worker != nil {
		return &c.worker.gl
	}
	return &c.page.gl
}

// each calls f with the contexts that aren't lost.
func (a *glAgent) each(f func(g *glContext)) {
	a.live = slices.DeleteFunc(a.live, func(p weak.Pointer[glContext]) bool {
		g := p.Value()
		return g == nil || g.Lost()
	})
	for _, p := range slices.Clone(a.live) {
		if g := p.Value(); g != nil {
			f(g)
		}
	}
}

// add counts a new context, and takes the one not used for the longest time
// from the page if there are too many.
func (a *glAgent) add(g *glContext) {
	n := 0
	var old *glContext
	a.each(func(x *glContext) {
		if n++; old == nil || x.used < old.used {
			old = x
		}
	})
	if n >= maxGLContexts {
		old.Report("WARNING: Too many active WebGL contexts. Oldest context will be lost.")
		old.Lose()
		old.Close()
		old.surface.changed()
		old.lostNow(false)
	}
	a.live = append(a.live, weak.Make(g))
	g.use()
}

// use notes that the context is in use.
func (g *glContext) use() {
	a := g.c.glAgent()
	a.clock++
	g.used = a.clock
}

// The instances of WebGL's interfaces: contexts, extensions, and the
// objects, whose host values are package webgl's.
var (
	glContextClass   = js.NewClass(js.ClassSpec{Name: "WebGLContext", NoToStringTag: true})
	glExtensionClass = js.NewClass(js.ClassSpec{Name: "WebGLExtension", NoToStringTag: true})
	glObjectClass    = js.NewClass(js.ClassSpec{Name: "WebGLObject", NoToStringTag: true})
)

// glContext is a WebGLRenderingContext or WebGL2RenderingContext.
type glContext struct {
	*webgl.Context
	c       *Context
	name    string // of its interface
	canvas  js.Value
	surface *cvSurface
	exts    map[string]*js.Object
	// the color spaces of the drawing buffer and of images as they are
	// uploaded
	space, unpackSpace string
	calls              [4]glCall // one for each call in progress, usually one
	depth              int
	watched            bool // something paints the canvas
	// reading is what the canvas shows, until surface.img has it; lent is the
	// image that a window has from the last one
	reading    *glReading
	lent       *image.RGBA
	images     []*image.RGBA
	restorable bool  // lost by loseContext()
	broken     bool  // the driver failed
	used       int64 // when it was used last, by the agent's clock
}

type glExtension struct {
	gl   *glContext
	name string // of its interface
}

// glCall is a call of a function of a context, or of an extension's.
type glCall struct {
	*glContext
	call  *js.Call
	fn    string
	iface string
}

func (c *Context) installWebGL(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// glMembers(interface): an object with the functions and accessors
	// ("get canvas") of its members.
	def("glMembers", func(call *js.Call) js.Value { return c.glMembers(call.String(0)) })
	// glSetup(constructors): the interfaces, by name.
	def("glSetup", func(call *js.Call) js.Value {
		c.gl.protos = map[string]*js.Object{}
		cls := call.Object(0)
		keys, _ := cls.Keys()
		for _, k := range keys {
			c.gl.protos[k] = jsGet(jsGet(cls, k).Object(), "prototype").Object()
		}
		return js.Undefined
	})
	// glNew(canvas, surface, webgl2, attributes, source, fire): a context,
	// or null. source and fire are functions of canvas.js.
	def("glNew", func(call *js.Call) js.Value {
		s, a := c.cvSurfaceArg(call.Arg(1)), call.Object(3)
		if s == nil || a == nil {
			return js.Null
		}
		c.gl.source, _ = assertFunction(call.Arg(4))
		c.gl.fire, _ = assertFunction(call.Arg(5))
		is := func(k string) bool { return jsGet(a, k).Truthy() }
		g := c.newGL(call.Arg(0), s, call.Bool(2), webgl.Attributes{
			Alpha: is("alpha"), Antialias: is("antialias"), Depth: is("depth"), Stencil: is("stencil"), Desynchronized: is("desynchronized"),
			FailIfMajorPerformanceCaveat: is("failIfMajorPerformanceCaveat"), PowerPreference: toStr(jsGet(a, "powerPreference")),
			PremultipliedAlpha: is("premultipliedAlpha"), PreserveDrawingBuffer: is("preserveDrawingBuffer"), XRCompatible: is("xrCompatible"),
		})
		if g == nil {
			return js.Null
		}
		o := vm.NewInstance(glContextClass, g)
		_ = o.SetPrototype(c.gl.protos[g.name])
		return o.Value()
	})
}

// newGL makes a context that draws to a canvas; nil when it can't.
func (c *Context) newGL(canvas js.Value, s *cvSurface, v2 bool, a webgl.Attributes) *glContext {
	var d webgl.Driver
	if f := c.page.b.opts.WebGL; f != nil {
		var err error
		if d, err = f(); err != nil {
			return nil
		}
	}
	if d == nil {
		d = soft.New()
	}
	if a.FailIfMajorPerformanceCaveat && d.Info().Software {
		d.Close()
		return nil
	}
	g := &glContext{Context: webgl.New(d, v2, a, s.w, s.h), c: c, name: "WebGLRenderingContext", canvas: canvas, surface: s, space: "srgb", unpackSpace: "srgb"}
	if v2 {
		g.name = "WebGL2RenderingContext"
	}
	g.Report = func(text string) {
		c.page.emit(ConsoleEvent{Context: c, Level: "warning", Args: []js.Value{js.Str(text)}, Text: text, Time: time.Now()})
	}
	g.Later = func(f func()) { c.queueTask(0, f) }
	g.Hung = func() { g.lostNow(true) }
	if s.node != nil {
		g.Changed = func() {
			g.use()
			c.gl.drawn = append(c.gl.drawn, g)
			c.queueFrame(time.Time{})
		}
		g.Keep = func() {
			if g.watched {
				g.show()
			}
		}
	}
	s.gl = g
	s.img, s.f, s.float, s.opaque, s.glow = nil, nil, false, !a.Alpha, a.Alpha && a.PremultipliedAlpha
	s.changed()
	c.glAgent().add(g)
	runtime.AddCleanup(g, webgl.Driver.Close, d)
	if !c.gl.bound {
		c.gl.bound = true
		c.onDispose = append(c.onDispose, func() {
			c.glAgent().each(func(g *glContext) {
				if g.c == c {
					g.settle()
					g.Close()
				}
			})
		})
	}
	return g
}

// guard is deferred where the driver works. When that fails, which is a
// mistake in it, the page loses the context as if the GPU was gone.
func (g *glContext) guard() {
	if r := recover(); r != nil {
		g.failed(r)
	}
}

func (g *glContext) failed(r any) {
	if g.broken {
		return
	}
	g.broken = true
	text := fmt.Sprintf("WebGL: CONTEXT_LOST_WEBGL: %s: internal error: %v", g.Call, r)
	g.c.page.emit(ConsoleEvent{Context: g.c, Level: "error", Args: []js.Value{js.Str(text)}, Text: text, Time: time.Now()})
	if !g.Lost() {
		g.Lose()
		g.lostNow(false)
	}
}

// endGLFrame shows what the page drew into its canvases, at the end of a
// frame.
func (c *Context) endGLFrame() {
	list := c.gl.drawn
	c.gl.drawn = nil
	for _, g := range list {
		if !g.Lost() {
			g.endFrame()
		}
	}
}

func (g *glContext) endFrame() {
	defer g.guard()
	g.surface.changed()
	if n := g.surface.node; g.c.isConnected(n) { // (others aren't shown, and keep what they have)
		g.EndFrame()
		if g.watched {
			g.Start()
		}
	} else {
		g.Unchanged()
	}
}

// show returns what the canvas shows, read from the drawing buffer when it
// changed.
func (g *glContext) show() (img *image.RGBA) {
	s := g.surface
	g.watched = true
	g.settle()
	if s.img == nil || g.Dirty() {
		defer func() {
			if r := recover(); r != nil {
				g.failed(r)
				img = s.img
			}
		}()
		if w, h := g.Size(); s.img == nil || s.img == g.lent || s.img.Rect.Dx() != w || s.img.Rect.Dy() != h {
			s.img = g.spare()
		}
		g.Present(s.img.Pix)
		if g.unmultiplied() {
			toPremultiplied(s.img)
		}
	}
	return s.img
}

// A glReading is what a canvas shows on its way from the GPU. Whoever needs
// it finishes it, on any goroutine.
type glReading struct {
	img         *image.RGBA
	once        sync.Once
	wait        func(pix []byte) error
	premultiply bool
}

func (r *glReading) finish() {
	r.once.Do(func() {
		// (the driver tells the page about a failure, as it waits for the
		// same later)
		if r.wait(r.img.Pix) == nil && r.premultiply {
			toPremultiplied(r.img)
		}
		r.wait = nil
	})
}

// showLater is show for the painter of a window, which waits for the GPU in
// the page's stead. It has the image until the next reading. nil: the driver
// can't do that, or there is nothing new to read.
func (g *glContext) showLater() (r *glReading) {
	g.watched = true
	defer func() {
		if e := recover(); e != nil {
			g.failed(e)
			r = nil
		}
	}()
	g.settle()
	if !g.Dirty() {
		return nil
	}
	wait := g.PresentLater()
	if wait == nil {
		return nil
	}
	r = &glReading{img: g.spare(), wait: wait, premultiply: g.unmultiplied()}
	g.reading, g.lent = r, r.img
	return r
}

// settle waits for the reading there is.
func (g *glContext) settle() {
	if r := g.reading; r != nil {
		g.reading = nil
		r.finish()
		g.surface.img = r.img
	}
}

// spare returns an image for what the canvas shows, other than the one it
// has and the one that a window may be taking.
func (g *glContext) spare() *image.RGBA {
	w, h := g.Size()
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

// glows tells whether colors are greater than their alpha.
func glows(p []byte) bool {
	for ; len(p) >= 4; p = p[4:] {
		if a := p[3]; a != 255 && (p[0] > a || p[1] > a || p[2] > a) {
			return true
		}
	}
	return false
}

// read returns a copy of the drawing buffer as a script finds it.
func (g *glContext) read() *image.RGBA {
	w, h := g.Size()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	func() {
		defer g.guard()
		g.Pixels(img.Pix)
	}()
	if g.unmultiplied() {
		toPremultiplied(img)
	}
	return img
}

// unmultiplied tells whether the context's colors aren't multiplied with
// alpha, as those of canvases are.
func (g *glContext) unmultiplied() bool { return !g.Attrs.PremultipliedAlpha && g.Attrs.Alpha }

func toPremultiplied(img *image.RGBA) {
	for p := img.Pix; len(p) >= 4; p = p[4:] {
		if a := uint32(p[3]); a != 255 {
			p[0] = uint8((uint32(p[0])*a + 127) / 255)
			p[1] = uint8((uint32(p[1])*a + 127) / 255)
			p[2] = uint8((uint32(p[2])*a + 127) / 255)
		}
	}
}

// lostNow tells the page that the context is gone. Unless the page did it,
// a new one comes right after if the page wants it.
func (g *glContext) lostNow(back bool) {
	g.restorable = false
	g.glFire("webglcontextlost", func(prevented bool) {
		if g.restorable = prevented; prevented && back {
			g.restore()
		}
	})
}

func (g *glContext) restore() {
	g.restorable = false
	g.c.queueTask(0, func() {
		g.exts = nil
		g.Restore()
		g.surface.changed()
	})
	g.glFire("webglcontextrestored", nil)
}

// glFire fires an event at the canvas in a task of its own, and tells
// whether a listener prevented its default.
func (g *glContext) glFire(name string, then func(prevented bool)) {
	g.c.queueTask(0, func() {
		if g.c.gl.fire == nil {
			return
		}
		v, err := g.c.gl.fire(js.Undefined, g.canvas, js.Str(name), js.Str(""))
		if err != nil {
			throwErr(err)
		}
		if then != nil {
			then(v.Truthy())
		}
	})
}

// ---------------------------------------------------------------------------
// Members

// glMembers makes the functions of an interface's members.
func (c *Context) glMembers(iface string) js.Value {
	vm := c.realm()
	out := vm.NewObject()
	attr := func(name string, get, set js.Func) {
		_ = out.Set("get "+name, newFn(vm, "get "+name, get))
		if set != nil {
			_ = out.Set("set "+name, vm.NewFunction("set "+name, 1, set).Value())
		}
	}
	switch iface {
	case "WebGLRenderingContext", "WebGL2RenderingContext":
		this := func(call *js.Call) (*glContext, error) {
			g, err := js.This[*glContext](call, glContextClass)
			if err == nil && g.name != iface {
				err = js.TypeError("Illegal invocation")
			}
			return g, err
		}
		for name, f := range glFunctions() {
			fn := vm.NewFunction(name, f.args, func(call *js.Call) (js.Value, error) {
				g, err := this(call)
				if err != nil {
					return js.Undefined, err
				}
				return g.run(call, name, iface, &f)
			})
			if fast := glFastFunction(name); fast != nil {
				fn.SetFast(func(this js.Value, args []js.Value) bool {
					g, ok := js.HostOf[*glContext](this, glContextClass)
					return ok && g.name == iface && len(args) == f.args && fast(g, args)
				})
			}
			_ = out.Set(name, fn.Value())
		}
		get := func(name string, f func(g *glContext) js.Value) js.Func {
			return func(call *js.Call) (js.Value, error) {
				g, err := this(call)
				if err != nil {
					return js.Undefined, err
				}
				return f(g), nil
			}
		}
		attr("canvas", get("canvas", func(g *glContext) js.Value { return g.canvas }), nil)
		attr("drawingBufferWidth", get("drawingBufferWidth", func(g *glContext) js.Value {
			if g.Lost() {
				return js.Int(0)
			}
			w, _ := g.Size()
			return js.Int(int64(w))
		}), nil)
		attr("drawingBufferHeight", get("drawingBufferHeight", func(g *glContext) js.Value {
			if g.Lost() {
				return js.Int(0)
			}
			_, h := g.Size()
			return js.Int(int64(h))
		}), nil)
		attr("drawingBufferFormat", get("drawingBufferFormat", func(g *glContext) js.Value {
			switch {
			case g.Lost():
				return js.Int(0)
			case !g.Attrs.Alpha:
				return js.Int(gl.RGB8)
			}
			return js.Int(gl.RGBA8)
		}), nil)
		space := func(name string, at func(g *glContext) *string, then func(g *glContext)) {
			attr(name, get(name, func(g *glContext) js.Value { return js.Str(*at(g)) }), func(call *js.Call) (js.Value, error) {
				g, err := this(call)
				if err != nil {
					return js.Undefined, err
				}
				v := call.String(0)
				if v != "srgb" && v != "display-p3" {
					text := "The provided value '" + v + "' is not a valid enum value of type PredefinedColorSpace."
					c.page.emit(ConsoleEvent{Context: c, Level: "warning", Args: []js.Value{js.Str(text)}, Text: text, Time: time.Now()})
					return js.Undefined, nil
				}
				*at(g) = v
				then(g)
				return js.Undefined, nil
			})
		}
		space("drawingBufferColorSpace", func(g *glContext) *string { return &g.space }, func(g *glContext) {
			g.surface.cs = predefinedColorSpace(g.space)
			g.surface.changed()
		})
		space("unpackColorSpace", func(g *glContext) *string { return &g.unpackSpace }, func(*glContext) {})
	case "WebGLActiveInfo":
		info := func(name string, f func(i *webgl.ActiveInfo) js.Value) {
			attr(name, func(call *js.Call) (js.Value, error) {
				i, err := js.This[*webgl.ActiveInfo](call, glObjectClass)
				if err != nil {
					return js.Undefined, err
				}
				return f(i), nil
			}, nil)
		}
		info("size", func(i *webgl.ActiveInfo) js.Value { return js.Int(int64(i.Size)) })
		info("type", func(i *webgl.ActiveInfo) js.Value { return js.Int(int64(i.Type)) })
		info("name", func(i *webgl.ActiveInfo) js.Value { return js.Str(i.Name) })
	case "WebGLShaderPrecisionFormat":
		info := func(name string, f func(p *webgl.Precision) int) {
			attr(name, func(call *js.Call) (js.Value, error) {
				p, err := js.This[*webgl.Precision](call, glObjectClass)
				if err != nil {
					return js.Undefined, err
				}
				return js.Int(int64(f(p))), nil
			}, nil)
		}
		info("rangeMin", func(p *webgl.Precision) int { return int(p.Min) })
		info("rangeMax", func(p *webgl.Precision) int { return int(p.Max) })
		info("precision", func(p *webgl.Precision) int { return int(p.Bits) })
	}
	return out.Value()
}

// glFastFunction returns the usual case of the functions that pages call for
// every object they draw (nil: it has none): with arguments that need no
// conversion, which could call back into script, and without anything to
// complain about. They return whether it is that, see js.FastFunc.
func glFastFunction(name string) func(g *glContext, args []js.Value) bool {
	floats := func(n int) func(g *glContext, args []js.Value) bool {
		return func(g *glContext, args []js.Value) bool {
			l, ok := js.HostOf[*webgl.UniformLocation](args[0], glObjectClass)
			if !ok {
				return false
			}
			var bits [4]uint32
			for i, x := range args[1:] {
				if !x.IsNumber() {
					return false
				}
				bits[i&3] = math.Float32bits(float32(x.Float()))
			}
			return g.SetFloats(l, 1, n, bits[:n])
		}
	}
	list := func(cols, rows int) func(g *glContext, args []js.Value) bool {
		return func(g *glContext, args []js.Value) bool {
			l, ok := js.HostOf[*webgl.UniformLocation](args[0], glObjectClass)
			o := args[len(args)-1].Object()
			if !ok || o == nil || len(args) == 3 && (!args[1].IsBool() || args[1].Truthy()) { // (transpose)
				return false
			}
			v, ok := o.Float32Bits()
			return ok && g.SetFloats(l, cols, rows, v)
		}
	}
	draw := func(elements bool) func(g *glContext, args []js.Value) bool {
		return func(g *glContext, args []js.Value) bool {
			var a [4]float64
			for i, x := range args {
				if !x.IsNumber() {
					return false
				}
				a[i&3] = x.Float()
			}
			return g.drawAgain(elements, a)
		}
	}
	switch name {
	case "uniform1f":
		return floats(1)
	case "uniform2f":
		return floats(2)
	case "uniform3f":
		return floats(3)
	case "uniform4f":
		return floats(4)
	case "uniform1fv":
		return list(1, 1)
	case "uniform2fv":
		return list(1, 2)
	case "uniform3fv":
		return list(1, 3)
	case "uniform4fv":
		return list(1, 4)
	case "uniformMatrix2fv":
		return list(2, 2)
	case "uniformMatrix3fv":
		return list(3, 3)
	case "uniformMatrix4fv":
		return list(4, 4)
	case "drawElements":
		return draw(true)
	case "drawArrays":
		return draw(false)
	}
	return nil
}

func (g *glContext) drawAgain(elements bool, args [4]float64) bool {
	defer g.guard()
	return g.DrawAgain(elements, args)
}

// run calls a function of the context.
func (g *glContext) run(call *js.Call, name, iface string, f *glFunction) (v js.Value, err error) {
	if n := call.Len(); n < f.args {
		s := "s"
		if f.args == 1 {
			s = ""
		}
		return js.Undefined, js.TypeError("Failed to execute '%s' on '%s': %d argument%s required, but only %d present.", name, iface, f.args, s, n)
	}
	var k *glCall
	if g.depth < len(g.calls) { // (arguments' conversions can call back)
		k = &g.calls[g.depth]
	} else {
		k = &glCall{}
	}
	g.depth++
	*k = glCall{g, call, name, iface}
	g.Begin(name)
	defer k.done(&err)
	if r := f.run(k); r != nil {
		return g.value(r), nil
	}
	return js.Undefined, nil
}

func (k *glCall) done(err *error) {
	k.End()
	k.depth--
	k.call = nil
	switch r := recover().(type) {
	case nil:
	case *hostThrow:
		*err = r.Unwrap()
	case *js.Exception, *js.InterruptedError, *js.GoPanic: // from an argument's conversion
		panic(r)
	default:
		k.failed(r)
	}
}

// glNull is what functions return for null.
type glNull struct{}

// value converts what package webgl returns.
func (g *glContext) value(v any) js.Value {
	vm := g.c.realm()
	typed := func(name string, p unsafe.Pointer, n int) js.Value {
		return vm.NewTypedArray(name, append([]byte(nil), unsafe.Slice((*byte)(p), n)...)).Value()
	}
	list := func(n int, at func(i int) js.Value) js.Value {
		l := make([]js.Value, n)
		for i := range l {
			l[i] = at(i)
		}
		return vm.NewArrayOf(l).Value()
	}
	switch v := v.(type) {
	case js.Value:
		return v
	case nil, glNull:
		return js.Null
	case bool:
		return js.Bool(v)
	case int64:
		return js.Int(v)
	case uint32:
		return js.Int(int64(v))
	case float64:
		return js.Number(v)
	case string:
		return js.Str(v)
	case []float32:
		return typed("Float32Array", unsafe.Pointer(unsafe.SliceData(v)), 4*len(v))
	case []int32:
		return typed("Int32Array", unsafe.Pointer(unsafe.SliceData(v)), 4*len(v))
	case []uint32:
		return typed("Uint32Array", unsafe.Pointer(unsafe.SliceData(v)), 4*len(v))
	case []bool:
		return list(len(v), func(i int) js.Value { return js.Bool(v[i]) })
	case []int64:
		return list(len(v), func(i int) js.Value { return js.Int(v[i]) })
	case []string:
		return list(len(v), func(i int) js.Value { return js.Str(v[i]) })
	case []*webgl.ShaderObject:
		return list(len(v), func(i int) js.Value { return g.value(v[i]) })
	case *webgl.BufferObject:
		if v != nil {
			return g.wrap("WebGLBuffer", v, &v.JS)
		}
	case *webgl.TextureObject:
		if v != nil {
			return g.wrap("WebGLTexture", v, &v.JS)
		}
	case *webgl.SamplerObject:
		if v != nil {
			return g.wrap("WebGLSampler", v, &v.JS)
		}
	case *webgl.Renderbuffer:
		if v != nil {
			return g.wrap("WebGLRenderbuffer", v, &v.JS)
		}
	case *webgl.Framebuffer:
		if v != nil {
			return g.wrap("WebGLFramebuffer", v, &v.JS)
		}
	case *webgl.ShaderObject:
		if v != nil {
			return g.wrap("WebGLShader", v, &v.JS)
		}
	case *webgl.ProgramObject:
		if v != nil {
			return g.wrap("WebGLProgram", v, &v.JS)
		}
	case *webgl.VertexArray:
		if v != nil {
			return g.wrap(g.vertexArrays(), v, &v.JS)
		}
	case *webgl.TransformFeedback:
		if v != nil {
			return g.wrap("WebGLTransformFeedback", v, &v.JS)
		}
	case *webgl.Query:
		if v != nil {
			return g.wrap("WebGLQuery", v, &v.JS)
		}
	case *webgl.Sync:
		if v != nil {
			return g.wrap("WebGLSync", v, &v.JS)
		}
	case *webgl.UniformLocation:
		if v != nil {
			return g.wrap("WebGLUniformLocation", v, &v.JS)
		}
	case *webgl.ActiveInfo:
		if v != nil {
			var o any
			return g.wrap("WebGLActiveInfo", v, &o)
		}
	case *webgl.Precision:
		if v != nil {
			var o any
			return g.wrap("WebGLShaderPrecisionFormat", v, &o)
		}
	}
	return js.Null
}

// vertexArrays is the interface of vertex array objects.
func (g *glContext) vertexArrays() string {
	if g.V2 {
		return "WebGLVertexArrayObject"
	}
	return "WebGLVertexArrayObjectOES"
}

// wrap returns the script object of an object of the context.
func (g *glContext) wrap(iface string, host any, at *any) js.Value {
	if v, ok := (*at).(js.Value); ok {
		return v
	}
	proto := g.c.gl.protos[iface]
	if proto == nil && iface == "WebGLVertexArrayObjectOES" { // (one without an interface object)
		proto = g.c.glPrototype(iface, g.c.gl.protos["WebGLObject"])
	}
	o := g.c.realm().NewInstance(glObjectClass, host)
	_ = o.SetPrototype(proto)
	*at = o.Value()
	return o.Value()
}

// glPrototype makes a prototype of an interface scripts see no constructor
// of.
func (c *Context) glPrototype(iface string, parent *js.Object) *js.Object {
	if o := c.gl.exts[iface]; o != nil {
		return o
	}
	o := c.realm().NewObject()
	if parent != nil {
		_ = o.SetPrototype(parent)
	}
	_ = o.DefineValue(js.SymbolToStringTag, js.Str(iface), js.Configurable)
	if c.gl.exts == nil {
		c.gl.exts = map[string]*js.Object{}
	}
	c.gl.exts[iface] = o
	return o
}

// ---------------------------------------------------------------------------
// Arguments

func (k *glCall) u(i int) uint32    { return k.call.Uint32(i) }
func (k *glCall) i(i int) int32     { return k.call.Int32(i) }
func (k *glCall) b(i int) bool      { return k.call.Bool(i) }
func (k *glCall) s(i int) string    { return k.call.String(i) }
func (k *glCall) f(i int) float32   { return float32(k.call.Float(i)) }
func (k *glCall) bits(i int) uint32 { return math.Float32bits(k.f(i)) }

// n is a GLintptr or GLsizeiptr.
func (k *glCall) n(i int) int64 {
	if k.call.Arg(i).IsUndefined() {
		return 0
	}
	return int64(k.call.Int(i))
}

func (k *glCall) throw(format string, args ...any) {
	k.c.throwType("Failed to execute '%s' on '%s': "+format, append([]any{k.fn, k.iface}, args...)...)
}

func (k *glCall) notOf(i int, iface string) {
	k.throw("parameter %d is not of type '%s'.", i+1, iface)
}

// glArg is argument i, an object of the context's or another's.
func glArg[T any](k *glCall, i int, iface string) T {
	o, ok := js.HostOf[T](k.call.Arg(i), glObjectClass)
	if !ok {
		k.notOf(i, iface)
	}
	return o
}

// glOpt is argument i, which may be null or undefined.
func glOpt[T any](k *glCall, i int, iface string) T {
	if isNullish(k.call.Arg(i)) {
		var none T
		return none
	}
	return glArg[T](k, i, iface)
}

func (k *glCall) buffer(i int) *webgl.BufferObject {
	return glOpt[*webgl.BufferObject](k, i, "WebGLBuffer")
}
func (k *glCall) texture(i int) *webgl.TextureObject {
	return glOpt[*webgl.TextureObject](k, i, "WebGLTexture")
}
func (k *glCall) shader(i int) *webgl.ShaderObject {
	return glArg[*webgl.ShaderObject](k, i, "WebGLShader")
}
func (k *glCall) program(i int) *webgl.ProgramObject {
	return glArg[*webgl.ProgramObject](k, i, "WebGLProgram")
}
func (k *glCall) location(i int) *webgl.UniformLocation {
	return glOpt[*webgl.UniformLocation](k, i, "WebGLUniformLocation")
}
func (k *glCall) sampler(i int) *webgl.SamplerObject {
	return glArg[*webgl.SamplerObject](k, i, "WebGLSampler")
}

// view is argument i, an ArrayBufferView. With offset and length arguments
// it is the part they say, in elements.
func (k *glCall) view(i int) *js.Object {
	o := k.call.Object(i)
	if o == nil || !o.IsArrayBufferView() {
		k.notOf(i, "ArrayBufferView")
	}
	return o
}

// part returns the bytes of a view from an element on: n of them, or all
// with 0; !ok when it hasn't as many.
func part(o *js.Object, at, n uint32) (b []byte, ok bool) {
	b, _ = o.Bytes()
	size := uint64(elementSize(o))
	from, to := uint64(at)*size, uint64(at)*size+uint64(n)*size
	if from > uint64(len(b)) || to > uint64(len(b)) {
		return nil, false
	}
	if n == 0 {
		return b[from:], true
	}
	return b[from:to], true
}

func elementSize(o *js.Object) int {
	switch o.TypedArrayName() {
	case "Int16Array", "Uint16Array", "Float16Array":
		return 2
	case "Int32Array", "Uint32Array", "Float32Array":
		return 4
	case "Float64Array", "BigInt64Array", "BigUint64Array":
		return 8
	}
	return 1
}

// viewKind is the type a view's elements have for WebGL; 1 for none.
func viewKind(o *js.Object) uint32 {
	switch o.TypedArrayName() {
	case "Int8Array":
		return gl.BYTE
	case "Uint8Array", "Uint8ClampedArray":
		return gl.UNSIGNED_BYTE
	case "Int16Array":
		return gl.SHORT
	case "Uint16Array":
		return gl.UNSIGNED_SHORT
	case "Int32Array":
		return gl.INT
	case "Uint32Array":
		return gl.UNSIGNED_INT
	case "Float32Array":
		return gl.FLOAT
	}
	return 1
}

// The kinds of lists, and the typed arrays that are one as they are.
var glListKinds = map[uint32]string{gl.FLOAT: "Float32Array", gl.INT: "Int32Array", gl.UNSIGNED_INT: "Uint32Array"}

// glTypedList returns the words of a matching typed array without a copy.
func glTypedList(o *js.Object, name string) ([]uint32, bool) {
	if o == nil || name == "" || o.TypedArrayName() != name {
		return nil, false
	}
	b, _ := o.Bytes()
	if len(b) == 0 {
		return nil, true
	}
	p := unsafe.Pointer(&b[0])
	if uintptr(p)%4 != 0 {
		return nil, false
	}
	return unsafe.Slice((*uint32)(p), len(b)/4), true
}

// list is argument i, a sequence of numbers, as the bits of a kind. What it
// returns may be the page's memory.
func (k *glCall) list(i int, kind uint32) []uint32 {
	o := k.call.Object(i)
	if o == nil {
		k.throw("The provided value cannot be converted to a sequence.")
	}
	if v, ok := glTypedList(o, glListKinds[kind]); ok {
		return v
	}
	var items []js.Value
	if o.IsArray() || o.IsTypedArray() {
		items, _ = o.Elements()
	} else {
		var ok bool
		if items, ok = k.c.iterableToArray(o.Value()); !ok {
			k.throw("The object must have a callable @@iterator property.")
		}
	}
	out := make([]uint32, len(items))
	for j, v := range items {
		f := v.Float()
		if !v.IsNumber() {
			f = toNum(v)
		}
		switch {
		case kind == gl.FLOAT:
			out[j] = math.Float32bits(float32(f))
		case f == float64(int32(f)):
			out[j] = uint32(int32(f))
		default:
			out[j] = toUint32(js.Number(f))
		}
	}
	return out
}

// sub is the part of a list that WebGL 2's offset and length arguments
// say, from argument i on.
func (k *glCall) sub(v []uint32, i int) ([]uint32, bool) {
	if !k.V2 || k.call.Len() <= i {
		return v, true
	}
	at, n := k.u(i), k.u(i+1)
	if uint64(at) > uint64(len(v)) || uint64(at)+uint64(n) > uint64(len(v)) {
		k.Fail(gl.INVALID_VALUE, "invalid srcOffset or srcLength")
		return nil, false
	}
	if n == 0 {
		return v[at:], true
	}
	return v[at : at+n], true
}

// strings is argument i, a sequence of strings.
func (k *glCall) strings(i int) []string {
	v := k.call.Arg(i)
	if v.Object() == nil {
		k.throw("The provided value cannot be converted to a sequence.")
	}
	items, ok := k.c.iterableToArray(v)
	if !ok {
		k.throw("The object must have a callable @@iterator property.")
	}
	out := make([]string, len(items))
	for j, x := range items {
		out[j] = toStr(x)
	}
	return out
}

// image is the picture argument i shows; found is false when it is not an
// image, and im nil when it has none.
func (k *glCall) image(i int) (im *webgl.Image, found bool) {
	v := k.call.Arg(i)
	if v.Object() == nil || k.c.gl.source == nil {
		return nil, false
	}
	r, err := k.c.gl.source(js.Undefined, v)
	if err != nil {
		throwErr(err)
	}
	o := r.Object()
	if o == nil {
		return nil, false
	}
	if k.V2 && k.Bound(gl.PIXEL_UNPACK_BUFFER) {
		k.Fail(gl.INVALID_OPERATION, "a buffer is bound to PIXEL_UNPACK_BUFFER")
		return nil, true
	}
	if kind := jsGet(o, "0"); kind.IsString() {
		switch s := toStr(kind); s {
		case "tainted":
			k.c.throwDOM("SecurityError", "Failed to execute '"+k.fn+"' on '"+k.iface+"': "+toStr(jsGet(o, "1")))
		case "data": // an ImageData: [kind, data, width, height, color space, float16]
			w, h := int(toInt(jsGet(o, "2"))), int(toInt(jsGet(o, "3")))
			b := bytesOf(jsGet(o, "1"))
			cs := predefinedColorSpace(toStr(jsGet(o, "4")))
			float := jsGet(o, "5").Truthy()
			if float || !sameSpace(cs, k.unpack()) {
				if t := k.straighten(b, w, h, cs, float); t != nil {
					b = t
				}
			}
			if len(b) < 4*w*h {
				k.Fail(gl.INVALID_VALUE, "The source data has been detached.")
				return nil, true
			}
			return &webgl.Image{W: w, H: h, Pix: b, Stride: 4 * w}, true
		default:
			k.Fail(gl.INVALID_VALUE, s)
			return nil, true
		}
	}
	bitmap := jsGet(o, "1").Truthy()
	src, ci, ok := k.c.cvSource(jsGet(o, "0"))
	if !ok || src.w <= 0 || src.h <= 0 {
		k.Fail(gl.INVALID_VALUE, "no image")
		return nil, true
	}
	cs := k.unpack()
	if k.RawColors() {
		cs = src.cs
	}
	if ci != nil && (ci.unmultiplied || !bitmap) {
		if pix := ci.straight(cs); pix != nil {
			return &webgl.Image{W: src.w, H: src.h, Pix: pix, Stride: 4 * src.w, AsIs: bitmap}, true
		}
	}
	src = srcIn(src, ci, cs, false)
	img := src.img
	switch {
	case src.f != nil:
		img = floatTo8(src.f, src.w, src.h)
	case img == nil:
		img = image.NewRGBA(image.Rect(0, 0, src.w, src.h))
	}
	return &webgl.Image{W: src.w, H: src.h, Pix: img.Pix, Stride: img.Stride, Premultiplied: true, Opaque: img.Opaque(), AsIs: bitmap}, true
}

func (g *glContext) unpack() *colorSpace { return predefinedColorSpace(g.unpackSpace) }

// straighten converts an ImageData's pixels to bytes in the color space
// images are uploaded in.
func (g *glContext) straighten(b []byte, w, h int, cs *colorSpace, float bool) []byte {
	s := &cvSurface{w: w, h: h, cs: cs, float: true}
	size := 4
	if float {
		size = 8
	}
	if len(b) < w*h*size || !s.alloc() {
		return nil
	}
	r := image.Rect(0, 0, w, h)
	s.writePixels(b, w, r, 0, 0, cs, float)
	out := make([]byte, 4*w*h)
	s.readPixels(out, r, g.unpack(), false)
	return out
}

// constantsOf parses "NAME:value" lists.
func constantsOf(list string, each func(name string, value string)) {
	for f := range strings.FieldsSeq(list) {
		name, value, _ := strings.Cut(f, ":")
		each(name, value)
	}
}
