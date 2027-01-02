package browser

// The 2D canvas rendering engine behind canvas.js. A surface is the bitmap
// of a canvas element or an OffscreenCanvas (premultiplied 8-bit RGBA, as
// in browsers); the context's drawing model runs here: paint (colors,
// gradients, patterns), shadows, global alpha, the composition operators
// and the clipping region. Paths and state live in canvas.js, which passes
// them to the natives below.

import (
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/draw"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgl"
)

// Canvas objects canvas.js holds as opaque handles.
var cvHandleClass = js.NewClass(js.ClassSpec{Name: "CanvasHandle", NoToStringTag: true})

const cvMaxPixels = 1 << 25 // larger bitmaps stay transparent

type cvSurface struct {
	w, h   int
	img    *image.RGBA // 8-bit pixels, allocated on the first drawing (of a float surface, a copy of f)
	f      []float32   // a float16 canvas's pixels, allocated on the first drawing
	cs     *colorSpace // the canvas's color space (nil: srgb)
	float  bool        // colorType float16
	opaque bool        // alpha false: the bitmap stays opaque, over black
	glow   bool        // colors may be greater than their alpha (paint.Glow)
	stale  bool        // img lags f
	// tainted: something of another origin was drawn on it (cvPix)
	tainted     bool
	gpu         *gpuCanvas
	gl          *glContext // the WebGL context whose drawing buffer it is (webgl.go); img is what it showed last
	node        *html.Node // a canvas element's
	owner       *Context
	placeholder bool // a canvas element controlled by an OffscreenCanvas
	// screen: of an OffscreenCanvas of owner that stands for a canvas element
	// on another loop (canvas_screen.go). presents: it drew since the last
	// frame.
	screen   *cvScreen
	presents bool
	// version names what the bitmap shows: it changes whenever the bitmap
	// does (changed), so that a window repaints a canvas only then
	version uint64
}

// cvVersions gives out the surfaces' versions: unique, so that a surface
// that takes another's place differs from it too. (Surfaces are drawn on
// the event loops of different pages and workers.)
var cvVersions atomic.Uint64

// changed records that the bitmap changed.
func (s *cvSurface) changed() {
	s.version = cvVersions.Add(1)
	if s.screen != nil {
		if r := &s.owner.rendering; !s.presents {
			s.presents = true
			r.canvases = append(r.canvases, s)
			s.owner.queueFrame(time.Time{})
		}
		return
	}
	if s.owner != nil {
		s.owner.lyState().canvasDrawn = s.version
		if s.placeholder && !s.owner.disposed {
			s.owner.queueFrame(time.Time{})
		}
	}
}

// canvasVersion returns the version of the bitmap the canvas element n
// shows (cvSurface.version), as paintImage finds it: 0 without one. A
// frame element's is the newest of the canvases in its document.
func (c *Context) canvasVersion(n *html.Node) uint64 {
	if isFrameElement(n) {
		if f := c.frameOf(n); f != nil && f.ctx != nil {
			return f.ctx.canvasDrawn()
		}
		return 0
	}
	if s := c.lyState().cvSurfaces.get(n); s != nil {
		return s.version
	}
	return 0
}

// canvasDrawn is the version of the canvas drawn last in the document and
// its frames.
func (c *Context) canvasDrawn() uint64 {
	if c.disposed {
		return 0
	}
	v := c.lyState().canvasDrawn
	if c.fr != nil {
		for _, f := range c.fr.children {
			if !f.discarded && f.ctx != nil {
				v = max(v, f.ctx.canvasDrawn())
			}
		}
	}
	return v
}

// cvClip is a clipping region of a surface of w×h pixels: its coverage of
// the pixels of r, and nothing outside r. A nil *cvClip doesn't clip.
type cvClip struct {
	w, h int
	r    image.Rectangle
	// rows is where in a the coverage of each row of r starts, -1 for one
	// that is covered whole; nil: they all are. Most regions are rectangles,
	// all of whose rows but the first and the last are the same one.
	rows []int32
	a    []float32
}

// newClip returns the region that a shape and an old region share.
func newClip(w, h int, shape cvShape, evenOdd bool, old *cvClip) *cvClip {
	cl := &cvClip{w: w, h: h, r: old.bound(polysBounds(shape.polys).Intersect(image.Rect(0, 0, w, h)))}
	if cl.r.Empty() || len(shape.polys) == 1 && pixelRect(shape.polys[0]) && old.whole() {
		return cl
	}
	cov := shape.rasterize(evenOdd, cl.r)
	defer cov.release()
	n := cl.r.Dx()
	rows := make([]int32, cl.r.Dy())
	a := make([]float32, 0, 4*n)
	last := int32(-1)
	whole := true
	for i := range rows {
		at := len(a)
		if at+n > cap(a) {
			a = slices.Grow(a, n*(len(rows)-i)) // (another shape)
		}
		a = a[:at+n]
		row := a[at:]
		clear(row)
		y := cl.r.Min.Y + i
		from, lo, _ := cov.row(y)
		copy(row[lo:], from)
		for j, v := range old.row(cl.r.Min.X, y) {
			if j == n {
				break
			}
			row[j] *= v
		}
		switch {
		case !slices.ContainsFunc(row, func(v float32) bool { return v < 1 }):
			a, rows[i] = a[:at], -1
			continue
		case last >= 0 && slices.Equal(row, a[last:][:n]):
			a, rows[i] = a[:at], last
		default:
			last = int32(at)
			rows[i] = last
		}
		whole = false
	}
	if !whole {
		cl.rows, cl.a = rows, a
	}
	return cl
}

// bound returns the part of r the region has pixels in.
func (cl *cvClip) bound(r image.Rectangle) image.Rectangle {
	if cl == nil {
		return r
	}
	return r.Intersect(cl.r)
}

// whole reports whether the region covers the pixels of its bounds whole.
func (cl *cvClip) whole() bool { return cl == nil || cl.rows == nil }

// row returns the coverage of a row of the region's bounds from x on, nil
// where it covers them whole.
func (cl *cvClip) row(x, y int) []float32 {
	if cl.whole() {
		return nil
	}
	at := int(cl.rows[y-cl.r.Min.Y])
	if at < 0 {
		return nil
	}
	return cl.a[at+x-cl.r.Min.X : at+cl.r.Dx()]
}

// cvImage is a snapshot of pixels (a pattern's image, an ImageBitmap, a
// decoded image), with its conversions to the color spaces it is drawn in.
type cvImage struct {
	cvPix
	conv map[cvConvKey]cvPix
	// What it was decoded from, and its pixels before they were multiplied
	// with alpha (straight). unmultiplied: an ImageBitmap to be used so.
	encoded      []byte
	mime         string
	fragment     string
	plain        []byte
	unmultiplied bool
}

type cvDecodeKey struct {
	data     *byte
	fragment string // different SVG views can share the same bytes
}

type cvConvKey struct {
	cs    *colorSpace
	float bool
}

func newCvImage(p cvPix) *cvImage { return &cvImage{cvPix: p} }

// in returns the image's pixels in a color space, converted once.
func (im *cvImage) in(cs *colorSpace, float bool) cvPix {
	if im.empty() || (sameSpace(im.cs, cs) && (im.f != nil || !float)) {
		return im.cvPix
	}
	k := cvConvKey{cs.orSRGB(), float}
	if p, ok := im.conv[k]; ok {
		return p
	}
	p := im.cvPix.in(cs, float)
	if im.conv == nil {
		im.conv = map[cvConvKey]cvPix{}
	}
	if len(im.conv) < 4 {
		im.conv[k] = p
	}
	return p
}

func (c *Context) cvHandle(v any) js.Value { return c.realm().NewInstance(cvHandleClass, v).Value() }

func cvHost(v js.Value) any {
	if o, ok := asObj(v); ok && o.Class() == cvHandleClass {
		return o.Host()
	}
	return nil
}

// alloc allocates the bitmap on the first drawing; false when there is
// none (an empty or too large canvas).
func (s *cvSurface) alloc() bool {
	if s.gl != nil {
		return false
	}
	if s.img != nil && !s.float || s.f != nil {
		return true
	}
	if s.w <= 0 || s.h <= 0 || s.w > cvMaxPixels/s.h {
		return false
	}
	s.changed()
	if s.float {
		s.f = make([]float32, s.w*s.h*4)
		s.stale = true
		if s.opaque {
			for i := 3; i < len(s.f); i += 4 {
				s.f[i] = 1
			}
		}
	} else {
		s.img = image.NewRGBA(image.Rect(0, 0, s.w, s.h))
		if s.opaque {
			for i := 3; i < len(s.img.Pix); i += 4 {
				s.img.Pix[i] = 255
			}
		}
	}
	return true
}

// keepOpaque makes the pixels of r opaque again after drawing (the
// colors are premultiplied, so this is the drawing over black).
func (s *cvSurface) keepOpaque(r image.Rectangle) {
	if !s.opaque {
		return
	}
	r = r.Intersect(s.bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if s.float {
				s.f[(y*s.w+x)*4+3] = 1
			} else {
				s.img.Pix[s.img.PixOffset(x, y)+3] = 255
			}
		}
	}
}

func (s *cvSurface) allocated() bool {
	return s.f != nil || (s.img != nil && !s.float) || s.gl != nil ||
		s.gpu != nil && (s.gpu.front != nil || s.gpu.reading != nil)
}

func (s *cvSurface) resize(w, h int) {
	if s.gpu != nil {
		s.gpu.reset()
	}
	if s.gl != nil {
		if w == s.w && h == s.h {
			return
		}
		s.gl.Resize(w, h)
	}
	s.w, s.h, s.img, s.f, s.stale = max(w, 0), max(h, 0), nil, nil, false
	s.changed()
}

// pix returns the surface's pixels (not copied).
func (s *cvSurface) pix() cvPix {
	if s.gpu != nil {
		s.gpu.show()
	}
	if s.gl != nil {
		return cvPix{w: s.w, h: s.h, img: s.gl.read(), cs: s.cs, glow: s.glow}
	}
	if s.float {
		return cvPix{w: s.w, h: s.h, f: s.f, cs: s.cs, glow: s.glow, tainted: s.tainted}
	}
	return cvPix{w: s.w, h: s.h, img: s.img, cs: s.cs, glow: s.glow, tainted: s.tainted}
}

// displayLater is display for the painter of a window that waits for the GPU
// itself, or nil.
func (s *cvSurface) displayLater() *canvasReading {
	if s.float || !sameSpace(s.cs, spSRGB) {
		return nil
	}
	if s.gpu != nil {
		return s.gpu.showLater()
	}
	if s.gl != nil {
		return s.gl.showLater()
	}
	return nil
}

// display returns the surface's pixels as 8-bit sRGB, for painting.
func (s *cvSurface) display() *image.RGBA {
	if !s.allocated() {
		return nil
	}
	if s.gpu != nil {
		s.gpu.show()
	}
	img := s.img
	if s.gl != nil {
		img = s.gl.show()
	}
	if !s.float && sameSpace(s.cs, spSRGB) {
		return img
	}
	p := s.pix()
	if s.gl != nil {
		p = cvPix{w: s.w, h: s.h, img: img, cs: s.cs}
	}
	p = p.in(spSRGB, false)
	if p.f != nil {
		return floatTo8(p.f, s.w, s.h)
	}
	return p.img
}

// ---------------------------------------------------------------------------
// State

type cvState struct {
	m          mat6
	alpha      float64
	op         int
	shadowX    float64
	shadowY    float64
	shadowBlur float64
	shadow     [4]float64 // unpremultiplied, 0-1
	clip       *cvClip
	smoothing  bool
	stroke     cvStrokeStyle
	cs         *colorSpace // the surface's: colors convert to it
	float      bool        // the surface keeps float values (colors aren't clamped)
}

func jsNums(v js.Value) []float64 {
	return readNumbers(nil, v)
}

func readNumbers(buf []float64, v js.Value) []float64 {
	o, ok := asObj(v)
	if !ok {
		return nil
	}
	if nums, ok := o.AppendNumbers(buf[:0]); ok {
		return nums
	}
	n := int(toInt(jsGet(o, "length")))
	if n < 0 || n > 1<<20 {
		return nil
	}
	out := slices.Grow(buf[:0], n)[:n]
	for i := range out {
		out[i] = toNum(jsGet(o, strconv.Itoa(i)))
	}
	return out
}

func jsMat(v js.Value) mat6 {
	if isNullish(v) {
		return identity6
	}
	var buf mat6
	n := readNumbers(buf[:], v)
	if len(n) < 6 {
		return identity6
	}
	return mat6(n)
}

var cvOps = map[string]int{
	"source-over": 0, "source-in": 1, "source-out": 2, "source-atop": 3, "destination-over": 4,
	"destination-in": 5, "destination-out": 6, "destination-atop": 7, "lighter": 8, "copy": 9, "xor": 10,
	"multiply": 11, "screen": 12, "overlay": 13, "darken": 14, "lighten": 15, "color-dodge": 16,
	"color-burn": 17, "hard-light": 18, "soft-light": 19, "difference": 20, "exclusion": 21,
	"hue": 22, "saturation": 23, "color": 24, "luminosity": 25, "clear": 26,
}

// cvUnbounded reports whether an operator changes the destination where
// the source is transparent (so everywhere within the clipping region).
func cvUnbounded(op int) bool { return op == 1 || op == 2 || op == 5 || op == 7 || op == 9 || op == 26 }

// cvKeys are the names in a state object that cvReadState reads.
type cvKeys struct {
	matrix, globalAlpha, globalCompositeOperation, shadowOffsetX, shadowOffsetY, shadowBlur, shadowColor, clip, imageSmoothingEnabled, lineWidth, lineCap, lineJoin, miterLimit, lineDash, lineDashOffset js.Atom
}

func (c *Context) cvStateKeys() *cvKeys {
	if c.cvKeys == nil {
		a := c.rt.Atom
		c.cvKeys = &cvKeys{
			matrix:                   a("matrix"),
			globalAlpha:              a("globalAlpha"),
			globalCompositeOperation: a("globalCompositeOperation"),
			shadowOffsetX:            a("shadowOffsetX"),
			shadowOffsetY:            a("shadowOffsetY"),
			shadowBlur:               a("shadowBlur"),
			shadowColor:              a("shadowColor"),
			clip:                     a("clip"),
			imageSmoothingEnabled:    a("imageSmoothingEnabled"),
			lineWidth:                a("lineWidth"),
			lineCap:                  a("lineCap"),
			lineJoin:                 a("lineJoin"),
			miterLimit:               a("miterLimit"),
			lineDash:                 a("lineDash"),
			lineDashOffset:           a("lineDashOffset"),
		}
	}
	return c.cvKeys
}

func (c *Context) cvReadState(v js.Value, s *cvSurface) cvState {
	st := cvState{m: identity6, alpha: 1, smoothing: true, stroke: cvStrokeStyle{width: 1, cap: "butt", join: "miter", miterLimit: 10}}
	if s != nil {
		st.cs, st.float = s.cs, s.float
	}
	o, ok := asObj(v)
	if !ok {
		return st
	}
	k := c.cvStateKeys()
	get := func(key js.Atom) js.Value { return must(o.GetAtom(key)) }
	st.m = jsMat(get(k.matrix))
	st.alpha = toNum(get(k.globalAlpha))
	st.op = cvOps[toStr(get(k.globalCompositeOperation))]
	st.shadowX = toNum(get(k.shadowOffsetX))
	st.shadowY = toNum(get(k.shadowOffsetY))
	st.shadowBlur = toNum(get(k.shadowBlur))
	if col, ok := c.cvColor(toStr(get(k.shadowColor)), &st); ok {
		st.shadow = col
	}
	if cl, ok := cvHost(get(k.clip)).(*cvClip); ok && s != nil && cl.w == s.w && cl.h == s.h {
		st.clip = cl
	}
	st.smoothing = get(k.imageSmoothingEnabled).Truthy()
	st.stroke = cvStrokeStyle{
		width:      toNum(get(k.lineWidth)),
		cap:        toStr(get(k.lineCap)),
		join:       toStr(get(k.lineJoin)),
		miterLimit: toNum(get(k.miterLimit)),
		dash:       jsNums(get(k.lineDash)),
		dashOffset: toNum(get(k.lineDashOffset)),
	}
	return st
}

// cvColor parses a canvas color (as canvasColor serializes it) to
// unpremultiplied RGBA in the surface's color space: in 0-1, or for float
// surfaces, unclamped.
func (c *Context) cvColor(s string, st *cvState) ([4]float64, bool) {
	key := cvColorKey{s, st.cs.orSRGB(), st.float}
	if c.cvColors == nil {
		c.cvColors = map[cvColorKey][4]float64{}
	}
	if col, ok := c.cvColors[key]; ok {
		return col, true
	}
	col, ok := cssColorIn(s, key.cs)
	if !ok {
		return [4]float64{}, false
	}
	if !st.float {
		for k := 0; k < 3; k++ {
			col[k] = math.Max(0, math.Min(1, col[k]))
		}
	}
	if len(c.cvColors) < 1024 {
		c.cvColors[key] = col
	}
	return col, true
}

type cvColorKey struct {
	s     string
	cs    *colorSpace
	float bool
}

// ---------------------------------------------------------------------------
// Paint

type cvStop struct {
	off float64
	c   [4]float64
}

type cvPaint struct {
	kind   int // 0 solid, 1 linear, 2 radial, 3 conic, 4 pattern, 5 nothing
	col    [4]float32
	coords []float64
	stops  []cvStop
	inv    mat6 // device to gradient or pattern space
	pat    cvPix
	repX   bool
	repY   bool
	smooth bool
}

func premul(c [4]float64) [4]float32 {
	return [4]float32{float32(c[0] * c[3]), float32(c[1] * c[3]), float32(c[2] * c[3]), float32(c[3])}
}

// cvReadPaint reads a fill or stroke style: a color string, a gradient
// record {type, coords, stops} or a pattern record {image, rep, matrix}.
func (c *Context) cvReadPaint(v js.Value, st *cvState) cvPaint {
	if v.IsString() {
		col, ok := c.cvColor(toStr(v), st)
		if !ok {
			return cvPaint{kind: 5}
		}
		return cvPaint{kind: 0, col: premul(col)}
	}
	o, ok := asObj(v)
	if !ok {
		return cvPaint{kind: 5}
	}
	inv, ok := st.m.invert()
	if !ok {
		return cvPaint{kind: 5}
	}
	if img := jsGet(o, "image"); !isNullish(img) {
		snap, _ := cvHost(img).(*cvImage)
		if snap == nil || snap.empty() {
			return cvPaint{kind: 5}
		}
		pm := jsMat(jsGet(o, "matrix"))
		pinv, ok := st.m.mul(pm).invert()
		if !ok {
			return cvPaint{kind: 5}
		}
		rep := toStr(jsGet(o, "rep"))
		return cvPaint{kind: 4, pat: snap.in(st.cs, st.float), inv: pinv, smooth: st.smoothing,
			repX: rep == "repeat" || rep == "repeat-x", repY: rep == "repeat" || rep == "repeat-y"}
	}
	p := cvPaint{inv: inv, coords: jsNums(jsGet(o, "coords"))}
	switch toStr(jsGet(o, "type")) {
	case "linear":
		p.kind = 1
		if len(p.coords) < 4 || (p.coords[0] == p.coords[2] && p.coords[1] == p.coords[3]) {
			return cvPaint{kind: 5}
		}
	case "radial":
		p.kind = 2
		if len(p.coords) < 6 || (p.coords[0] == p.coords[3] && p.coords[1] == p.coords[4] && p.coords[2] == p.coords[5]) {
			return cvPaint{kind: 5}
		}
	case "conic":
		p.kind = 3
		if len(p.coords) < 3 {
			return cvPaint{kind: 5}
		}
	default:
		return cvPaint{kind: 5}
	}
	if so, ok := asObj(jsGet(o, "stops")); ok {
		n := int(toInt(jsGet(so, "length")))
		for i := 0; i < n; i++ {
			e, ok := asObj(jsGet(so, strconv.Itoa(i)))
			if !ok {
				continue
			}
			if col, ok := c.cvColor(toStr(jsGet(e, "1")), st); ok {
				p.stops = append(p.stops, cvStop{toNum(jsGet(e, "0")), col})
			}
		}
	}
	if len(p.stops) == 0 {
		return cvPaint{kind: 5}
	}
	sort.SliceStable(p.stops, func(i, j int) bool { return p.stops[i].off < p.stops[j].off })
	return p
}

func (p *cvPaint) stopColor(t float64) [4]float32 {
	s := p.stops
	if t <= s[0].off {
		return premul(s[0].c)
	}
	if t >= s[len(s)-1].off {
		return premul(s[len(s)-1].c)
	}
	i := sort.Search(len(s), func(i int) bool { return s[i].off > t }) - 1
	a, b := s[i], s[i+1]
	f := (t - a.off) / (b.off - a.off)
	var c [4]float64
	for k := range c {
		c[k] = a.c[k] + (b.c[k]-a.c[k])*f
	}
	return premul(c)
}

// at returns the premultiplied paint at the center of device pixel (x, y).
func (p *cvPaint) at(x, y int) [4]float32 {
	switch p.kind {
	case 0:
		return p.col
	case 5:
		return [4]float32{}
	}
	u := p.inv.apply(vec{float64(x) + 0.5, float64(y) + 0.5})
	switch p.kind {
	case 1:
		x0, y0, x1, y1 := p.coords[0], p.coords[1], p.coords[2], p.coords[3]
		dx, dy := x1-x0, y1-y0
		return p.stopColor(((u.x-x0)*dx + (u.y-y0)*dy) / (dx*dx + dy*dy))
	case 2:
		x0, y0, r0, x1, y1, r1 := p.coords[0], p.coords[1], p.coords[2], p.coords[3], p.coords[4], p.coords[5]
		cdx, cdy, dr := x1-x0, y1-y0, r1-r0
		pdx, pdy := u.x-x0, u.y-y0
		a := cdx*cdx + cdy*cdy - dr*dr
		b := pdx*cdx + pdy*cdy + r0*dr
		cc := pdx*pdx + pdy*pdy - r0*r0
		var w float64
		if math.Abs(a) < 1e-12 {
			if b == 0 {
				return [4]float32{}
			}
			w = cc / (2 * b)
			if r0+w*dr < 0 {
				return [4]float32{}
			}
		} else {
			disc := b*b - a*cc
			if disc < 0 {
				return [4]float32{}
			}
			sq := math.Sqrt(disc)
			w = (b + sq) / a
			if w2 := (b - sq) / a; w2 > w {
				w = w2
			}
			if r0+w*dr < 0 {
				w2 := (b - sq) / a
				if w2 == w {
					w2 = (b + sq) / a
				}
				if r0+w2*dr < 0 {
					return [4]float32{}
				}
				w = w2
			}
		}
		return p.stopColor(w)
	case 3:
		a := math.Atan2(u.y-p.coords[2], u.x-p.coords[1]) - p.coords[0]
		t := math.Mod(a/(2*math.Pi), 1)
		if t < 0 {
			t++
		}
		return p.stopColor(t)
	case 4:
		return p.patternAt(u)
	}
	return [4]float32{}
}

func (p *cvPaint) patternAt(u vec) [4]float32 {
	w, h := p.pat.w, p.pat.h
	if w == 0 || h == 0 {
		return [4]float32{}
	}
	if (!p.repX && (u.x < 0 || u.x >= float64(w))) || (!p.repY && (u.y < 0 || u.y >= float64(h))) {
		return [4]float32{}
	}
	wrap := func(v, n int, rep bool) int {
		if rep {
			v %= n
			if v < 0 {
				v += n
			}
			return v
		}
		return max(0, min(v, n-1))
	}
	px := func(x, y int) [4]float32 { return p.pat.at(wrap(x, w, p.repX), wrap(y, h, p.repY)) }
	if !p.smooth {
		return px(int(math.Floor(u.x)), int(math.Floor(u.y)))
	}
	return bilinear(u.x-0.5, u.y-0.5, px)
}

func bilinear(x, y float64, px func(x, y int) [4]float32) [4]float32 {
	x0, y0 := math.Floor(x), math.Floor(y)
	fx, fy := float32(x-x0), float32(y-y0)
	ix, iy := int(x0), int(y0)
	a, b, c, d := px(ix, iy), px(ix+1, iy), px(ix, iy+1), px(ix+1, iy+1)
	var out [4]float32
	for k := range out {
		top := a[k] + (b[k]-a[k])*fx
		bot := c[k] + (d[k]-c[k])*fx
		out[k] = top + (bot-top)*fy
	}
	return out
}

// ---------------------------------------------------------------------------
// Layers and compositing

// cvLayer is premultiplied RGBA (0-1) over a rectangle of the surface.
type cvLayer struct {
	r   image.Rectangle
	pix []float32
}

func newLayer(r image.Rectangle) *cvLayer {
	l := cvLayers.Get().(*cvLayer)
	l.r = r
	l.pix = zeroFloats(l.pix, r.Dx()*r.Dy()*4)
	return l
}

// release returns the layer's pixels to the pool; the layer is unusable then.
func (l *cvLayer) release() {
	if cap(l.pix) <= cvMaxFloats {
		cvLayers.Put(l)
	}
}

// Keep layers and coverage separately: a large layer shouldn't displace
// the small coverage buffer needed by the next shape.
var cvLayers = sync.Pool{New: func() any { return new(cvLayer) }}

const cvMaxFloats = 1 << 22

func zeroFloats(s []float32, n int) []float32 {
	if cap(s) < n {
		return make([]float32, n)
	}
	clear(s[:n])
	return s[:n]
}

// paintLayer applies the paint to coverage.
func paintLayer(cov *cvCover, p *cvPaint) *cvLayer {
	r := cov.r
	l := newLayer(r)
	w := r.Dx()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row, lo, _ := cov.row(y)
		for j, cv := range row {
			if cv <= 0 {
				continue
			}
			i := lo + j
			c := p.at(r.Min.X+i, y)
			o := l.pix[((y-r.Min.Y)*w+i)*4:][:4]
			o[0], o[1], o[2], o[3] = c[0]*cv, c[1]*cv, c[2]*cv, c[3]*cv
		}
	}
	return l
}

// drawCover paints coverage: what draw does with its paintLayer, looking
// at the covered pixels only.
func (s *cvSurface) drawCover(cov *cvCover, p *cvPaint, st *cvState) {
	if s.float || st.hasShadow() || cvUnbounded(st.op) {
		l := paintLayer(cov, p)
		s.draw(l, st)
		l.release()
		return
	}
	if !s.alloc() {
		return
	}
	s.changed()
	dst := s.img
	r := st.clip.bound(cov.r.Intersect(dst.Bounds()))
	ga := float32(st.alpha)
	c := p.col
	solid := p.kind == 0 && st.op == 0 && c[3] == 1 && ga == 1
	var full uint32
	if solid {
		full = solidRGBA(c)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row, start, end := cov.row(y)
		lo, hi := max(start, r.Min.X-cov.r.Min.X), min(end, r.Max.X-cov.r.Min.X)
		if lo >= hi {
			continue
		}
		px := dst.Pix[dst.PixOffset(cov.r.Min.X+lo, y):][:(hi-lo)*4]
		row = row[lo-start : hi-start]
		clip := st.clip.row(cov.r.Min.X+lo, y)
		if solid && clip == nil {
			drawSolidRow(px, row, c, full)
			continue
		}
		for i, cv := range row {
			if cv <= 0 {
				continue
			}
			x := cov.r.Min.X + lo + i
			cm := float32(1)
			if clip != nil {
				if cm = clip[i]; cm <= 0 {
					continue
				}
			}
			d := px[i*4:][:4]
			if p.kind != 0 {
				c = p.at(x, y)
			}
			compositePixel(d, [4]float32{float32(c[0]*cv) * ga, float32(c[1]*cv) * ga, float32(c[2]*cv) * ga, float32(c[3]*cv) * ga}, cm, st.op)
		}
	}
	if s.opaque {
		s.keepOpaque(cov.r)
	}
}

func solidRGBA(c [4]float32) uint32 {
	return uint32(to8(c[0])) | uint32(to8(c[1]))<<8 | uint32(to8(c[2]))<<16 | 255<<24
}

// drawSolidRow is source-over for a solid opaque color. Only edge pixels
// need blending. Their source alpha is their coverage.
func drawSolidRow(px []byte, row []float32, c [4]float32, full uint32) {
	for i, v := range row {
		if v <= 0 {
			continue
		}
		d := px[i*4:][:4]
		if v >= 1 {
			binary.LittleEndian.PutUint32(d, full)
			continue
		}
		f := (1 - v) / 255
		d[0] = unitByte(float32(c[0]*v) + float32(d[0])*f)
		d[1] = unitByte(float32(c[1]*v) + float32(d[1])*f)
		d[2] = unitByte(float32(c[2]*v) + float32(d[2])*f)
		d[3] = unitByte(v + float32(d[3])*f)
	}
}

// shadowLayer renders the shadow of l (the shadow color with l's alpha,
// offset and blurred) in bounds, with what blurs into them from outside.
func shadowLayer(l *cvLayer, st *cvState, bounds image.Rectangle) *cvLayer {
	sigma := st.shadowBlur / 2
	rad := int(math.Ceil(3 * sigma))
	off := image.Pt(int(math.Round(st.shadowX)), int(math.Round(st.shadowY)))
	from := l.r.Add(off).Intersect(bounds.Inset(-rad))
	r := from.Inset(-rad).Intersect(bounds)
	if from.Empty() || r.Empty() {
		return nil
	}
	col := premul(st.shadow)
	out := newLayer(r)
	put := func(o []float32, av float32) {
		if av > 0 {
			o[0], o[1], o[2], o[3] = col[0]*av, col[1]*av, col[2]*av, col[3]*av
		}
	}
	w := r.Dx()
	// alphas returns l's pixels in the row y of from
	alphas := func(y int) []float32 {
		return l.pix[((y-off.Y-l.r.Min.Y)*l.r.Dx()+from.Min.X-off.X-l.r.Min.X)*4:][:from.Dx()*4]
	}
	if rad == 0 {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			row := alphas(y)
			for x := range w {
				put(out.pix[((y-r.Min.Y)*w+x)*4:][:4], row[x*4+3])
			}
		}
		return out
	}
	k := make([]float32, 2*rad+1)
	sum := float32(0)
	for i := range k {
		d := float64(i - rad)
		k[i] = float32(math.Exp(-d * d / (2 * sigma * sigma)))
		sum += k[i]
	}
	for i := range k {
		k[i] /= sum
	}
	// blurred along the rows of from, then along the columns of r
	tmp := make([]float32, w*from.Dy())
	for y := from.Min.Y; y < from.Max.Y; y++ {
		row, to := alphas(y), tmp[(y-from.Min.Y)*w:][:w]
		for x := range to {
			at := r.Min.X + x - rad - from.Min.X // of k[0] in row
			v := float32(0)
			for i := max(0, -at); i < len(k) && at+i < from.Dx(); i++ {
				v += row[(at+i)*4+3] * k[i]
			}
			to[x] = v
		}
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		at := y - rad - from.Min.Y
		for x := range w {
			v := float32(0)
			for i := max(0, -at); i < len(k) && at+i < from.Dy(); i++ {
				v += tmp[(at+i)*w+x] * k[i]
			}
			put(out.pix[((y-r.Min.Y)*w+x)*4:][:4], v)
		}
	}
	return out
}

func (st *cvState) hasShadow() bool {
	return st.shadow[3] > 0 && (st.shadowBlur > 0 || st.shadowX != 0 || st.shadowY != 0)
}

// draw runs the drawing model for a source layer: its shadow, then the
// layer itself, each with global alpha and the composition operator,
// within the clipping region.
func (s *cvSurface) draw(l *cvLayer, st *cvState) {
	if !s.alloc() || l == nil {
		return
	}
	if st.hasShadow() {
		if sh := shadowLayer(l, st, st.clip.bound(s.bounds())); sh != nil {
			s.composite(sh, st)
			sh.release()
		} else if cvUnbounded(st.op) {
			s.composite(&cvLayer{}, st)
		}
	}
	s.composite(l, st)
}

func (s *cvSurface) composite(l *cvLayer, st *cvState) {
	s.changed()
	if s.opaque {
		defer func() {
			r := l.r
			if cvUnbounded(st.op) {
				r = s.bounds()
			}
			s.keepOpaque(r)
		}()
	}
	if s.float {
		s.compositeF(l, st)
		return
	}
	dst := s.img
	unbounded := cvUnbounded(st.op)
	r := l.r.Intersect(dst.Bounds())
	if unbounded {
		r = dst.Bounds()
	}
	if r = st.clip.bound(r); r.Empty() {
		return
	}
	ga := float32(st.alpha)
	lw := l.r.Dx()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		inY := y >= l.r.Min.Y && y < l.r.Max.Y
		row := dst.Pix[dst.PixOffset(r.Min.X, y):]
		clip := st.clip.row(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			cm := float32(1)
			if clip != nil {
				if cm = clip[x-r.Min.X]; cm <= 0 {
					continue
				}
			}
			var sc [4]float32
			if inY && x >= l.r.Min.X && x < l.r.Max.X {
				i := ((y-l.r.Min.Y)*lw + x - l.r.Min.X) * 4
				sc = [4]float32{l.pix[i] * ga, l.pix[i+1] * ga, l.pix[i+2] * ga, l.pix[i+3] * ga}
			}
			if sc == ([4]float32{}) && !unbounded {
				continue
			}
			compositePixel(row[(x-r.Min.X)*4:][:4], sc, cm, st.op)
		}
	}
}

// compositePixel composites the source color sc onto the pixel d with the
// operator op, clipped to cm (0-1).
func compositePixel(d []uint8, sc [4]float32, cm float32, op int) {
	_ = d[3]
	if sc[3] <= 0 && !cvUnbounded(op) {
		return
	}
	if op == 0 && cm >= 1 { // source-over, unclipped
		if sc[3] >= 1 {
			d[0], d[1], d[2], d[3] = to8(sc[0]), to8(sc[1]), to8(sc[2]), 255
			return
		}
		f := (1 - sc[3]) / 255
		d[0], d[1], d[2], d[3] = to8(sc[0]+float32(d[0])*f), to8(sc[1]+float32(d[1])*f), to8(sc[2]+float32(d[2])*f), to8(sc[3]+float32(d[3])*f)
		return
	}
	dc := [4]float32{float32(d[0]) / 255, float32(d[1]) / 255, float32(d[2]) / 255, float32(d[3]) / 255}
	res := compositeOp(op, sc, dc)
	for k := 0; k < 4; k++ {
		v := res[k]
		if cm < 1 {
			v = dc[k] + (v-dc[k])*cm
		}
		d[k] = to8(v)
	}
}

// compositeF is composite for float surfaces, whose values aren't clamped.
func (s *cvSurface) compositeF(l *cvLayer, st *cvState) {
	unbounded := cvUnbounded(st.op)
	r := l.r.Intersect(s.bounds())
	if unbounded {
		r = s.bounds()
	}
	if r = st.clip.bound(r); r.Empty() {
		return
	}
	s.stale = true
	ga := float32(st.alpha)
	lw := l.r.Dx()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		inY := y >= l.r.Min.Y && y < l.r.Max.Y
		clip := st.clip.row(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			cm := float32(1)
			if clip != nil {
				if cm = clip[x-r.Min.X]; cm <= 0 {
					continue
				}
			}
			var sc [4]float32
			if inY && x >= l.r.Min.X && x < l.r.Max.X {
				i := ((y-l.r.Min.Y)*lw + x - l.r.Min.X) * 4
				sc = [4]float32{l.pix[i] * ga, l.pix[i+1] * ga, l.pix[i+2] * ga, l.pix[i+3] * ga}
			}
			if sc[3] == 0 && sc[0] == 0 && sc[1] == 0 && sc[2] == 0 && !unbounded {
				continue
			}
			d := s.f[(y*s.w+x)*4 : (y*s.w+x)*4+4]
			dc := [4]float32{d[0], d[1], d[2], d[3]}
			res := compositeOp(st.op, sc, dc)
			for k := 0; k < 4; k++ {
				v := res[k]
				if cm < 1 {
					v = dc[k] + (v-dc[k])*cm
				}
				d[k] = v
			}
			d[3] = max(0, min(1, d[3]))
		}
	}
}

// unitByte rounds a channel known to be in [0,1]. In drawSolidRow
// both the solid ink and destination are in range, as is their mix.
func unitByte(v float32) uint8 { return uint8(v*255 + .5) }

func to8(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return unitByte(v)
}

func compositeOp(op int, s, d [4]float32) [4]float32 {
	as, ad := s[3], d[3]
	pd := func(fa, fb float32) [4]float32 {
		return [4]float32{s[0]*fa + d[0]*fb, s[1]*fa + d[1]*fb, s[2]*fa + d[2]*fb, as*fa + ad*fb}
	}
	switch op {
	case 0:
		return pd(1, 1-as)
	case 1:
		return pd(ad, 0)
	case 2:
		return pd(1-ad, 0)
	case 3:
		return pd(ad, 1-as)
	case 4:
		return pd(1-ad, 1)
	case 5:
		return pd(0, as)
	case 6:
		return pd(0, 1-as)
	case 7:
		return pd(1-ad, as)
	case 8:
		return [4]float32{min(1, s[0]+d[0]), min(1, s[1]+d[1]), min(1, s[2]+d[2]), min(1, as+ad)}
	case 9:
		return s
	case 10:
		return pd(1-ad, 1-as)
	case 26:
		return [4]float32{}
	}
	// Blend modes: source-over with the colors mixed by the blend function.
	if as <= 0 {
		return d
	}
	var cs, cb [3]float32
	for k := 0; k < 3; k++ {
		cs[k] = s[k] / as
		if ad > 0 {
			cb[k] = d[k] / ad
		}
	}
	var b [3]float32
	if op >= 22 {
		b = blendNonSeparable(op, cs, cb)
	} else {
		for k := 0; k < 3; k++ {
			b[k] = blendSeparable(op, cs[k], cb[k])
		}
	}
	var out [4]float32
	for k := 0; k < 3; k++ {
		out[k] = s[k]*(1-ad) + d[k]*(1-as) + as*ad*b[k]
	}
	out[3] = as + ad*(1-as)
	return out
}

func blendSeparable(op int, cs, cb float32) float32 {
	switch op {
	case 11:
		return cs * cb
	case 12:
		return cs + cb - cs*cb
	case 13: // overlay: hard-light with the layers swapped
		return blendSeparable(18, cb, cs)
	case 14:
		return min(cs, cb)
	case 15:
		return max(cs, cb)
	case 16:
		if cb == 0 {
			return 0
		}
		if cs >= 1 {
			return 1
		}
		return min(1, cb/(1-cs))
	case 17:
		if cb >= 1 {
			return 1
		}
		if cs <= 0 {
			return 0
		}
		return 1 - min(1, (1-cb)/cs)
	case 18:
		if cs <= 0.5 {
			return cb * 2 * cs
		}
		s2 := 2*cs - 1
		return cb + s2 - cb*s2
	case 19:
		if cs <= 0.5 {
			return cb - (1-2*cs)*cb*(1-cb)
		}
		var dd float32
		if cb <= 0.25 {
			dd = ((16*cb-12)*cb + 4) * cb
		} else {
			dd = float32(math.Sqrt(float64(cb)))
		}
		return cb + (2*cs-1)*(dd-cb)
	case 20:
		if cs > cb {
			return cs - cb
		}
		return cb - cs
	case 21:
		return cs + cb - 2*cs*cb
	}
	return cs
}

func lum(c [3]float32) float32 { return 0.3*c[0] + 0.59*c[1] + 0.11*c[2] }

func clipColor(c [3]float32) [3]float32 {
	l := lum(c)
	n := min(c[0], c[1], c[2])
	x := max(c[0], c[1], c[2])
	for k := range c {
		if n < 0 {
			c[k] = l + (c[k]-l)*l/(l-n)
		}
		if x > 1 {
			c[k] = l + (c[k]-l)*(1-l)/(x-l)
		}
	}
	return c
}

func setLum(c [3]float32, l float32) [3]float32 {
	d := l - lum(c)
	return clipColor([3]float32{c[0] + d, c[1] + d, c[2] + d})
}

func sat(c [3]float32) float32 { return max(c[0], c[1], c[2]) - min(c[0], c[1], c[2]) }

func setSat(c [3]float32, s float32) [3]float32 {
	idx := []int{0, 1, 2}
	sort.Slice(idx, func(i, j int) bool { return c[idx[i]] < c[idx[j]] })
	mn, md, mx := idx[0], idx[1], idx[2]
	var out [3]float32
	if c[mx] > c[mn] {
		out[md] = (c[md] - c[mn]) * s / (c[mx] - c[mn])
		out[mx] = s
	}
	return out
}

func blendNonSeparable(op int, cs, cb [3]float32) [3]float32 {
	switch op {
	case 22: // hue
		return setLum(setSat(cs, sat(cb)), lum(cb))
	case 23: // saturation
		return setLum(setSat(cb, sat(cs)), lum(cb))
	case 24: // color
		return setLum(cs, lum(cb))
	default: // luminosity
		return setLum(cb, lum(cs))
	}
}

// ---------------------------------------------------------------------------
// Drawing operations

const cvTol = 0.05 // flattening tolerance in device pixels

func (s *cvSurface) bounds() image.Rectangle { return image.Rect(0, 0, s.w, s.h) }

// layerRect is the part of a shape's bounds to render: what lies on the
// surface in the clipping region, and what casts a shadow there.
func (s *cvSurface) layerRect(shape image.Rectangle, st *cvState, clip *cvClip) image.Rectangle {
	view := clip.bound(s.bounds())
	r := shape.Intersect(view)
	if st.hasShadow() {
		rad := int(math.Ceil(3*st.shadowBlur/2)) + 1
		off := image.Pt(int(math.Round(st.shadowX)), int(math.Round(st.shadowY)))
		r = r.Union(shape.Intersect(view.Sub(off).Inset(-rad)))
	}
	return r
}

// canvasDim is a canvas element's width or height attribute (a valid
// non-negative integer, else the default).
func canvasDim(n *html.Node, name string, def int) int {
	v, ok := getAttr(n, name)
	if !ok {
		return def
	}
	if i, ok := parseHTMLNonNegInt(v); ok && i <= 1<<31-1 {
		return int(i)
	}
	return def
}

// replaceRect overwrites a nonempty rectangle in the byte bitmap.
func (s *cvSurface) replaceRect(r image.Rectangle, rgba uint32) {
	s.changed()
	dst := s.img
	if rgba == 0 && r.Dx()*4 == dst.Stride {
		clear(dst.Pix[dst.PixOffset(r.Min.X, r.Min.Y):][:r.Dy()*dst.Stride])
		return
	}
	first := dst.Pix[dst.PixOffset(r.Min.X, r.Min.Y):][:r.Dx()*4]
	for i := 0; i < len(first); i += 4 {
		binary.LittleEndian.PutUint32(first[i:], rgba)
	}
	for y := r.Min.Y + 1; y < r.Max.Y; y++ {
		copy(dst.Pix[dst.PixOffset(r.Min.X, y):], first)
	}
}

// fillPolys paints device-space polygons.
func (s *cvSurface) fillPolys(shape cvShape, evenOdd bool, p *cvPaint, st *cvState) {
	if cov := s.paintPolys(shape, evenOdd, p, st, st.clip); cov != nil {
		cov.release()
	}
}

// paintPolys returns the coverage it used, if any, for the caller to release:
// that within clip, which is st's or nil for all of the shape's.
func (s *cvSurface) paintPolys(shape cvShape, evenOdd bool, p *cvPaint, st *cvState, clip *cvClip) *cvCover {
	if !s.alloc() || p.kind == 5 && !cvUnbounded(st.op) {
		return nil
	}
	polys := shape.polys
	r := s.layerRect(polysBounds(polys), st, clip)
	if r.Empty() {
		if cvUnbounded(st.op) {
			s.draw(&cvLayer{}, st)
		}
		return nil
	}
	if len(polys) == 1 && pixelRect(polys[0]) && !s.float && p.kind == 0 && p.col[3] == 1 &&
		st.alpha == 1 && st.op == 0 && st.clip.whole() && !st.hasShadow() {
		if r = st.clip.bound(r); !r.Empty() {
			s.replaceRect(r, solidRGBA(p.col))
		}
		return nil
	}
	cov := shape.rasterize(evenOdd, r)
	s.drawCover(cov, p, st)
	return cov
}

func (g *cvGeometry) path(v js.Value) []cvSub {
	g.commands = readNumbers(g.commands, v)
	return g.parse(g.commands)
}

func (g *cvGeometry) devicePolys(subs []cvSub, m mat6) cvShape {
	for _, l := range g.flatten(subs, m, cvTol) {
		if len(l.pts) > 1 {
			g.polys = append(g.polys, l.pts)
		}
	}
	return g.cvShape
}

// strokePolys is the device-space outline of a path in path space, where
// toDevice maps path space to device space and st.m is the transform that
// strokes are computed in.
func (g *cvGeometry) strokePolys(subs []cvSub, toDevice mat6, st *cvState) cvShape {
	inv, ok := st.m.invert()
	if !ok || !(st.stroke.width > 0) {
		return cvShape{}
	}
	toUser := inv.mul(toDevice)
	scale := st.m.maxScale()
	if !(scale > 0) || math.IsInf(scale, 0) {
		return cvShape{}
	}
	tol := cvTol / scale
	polys := g.strokeOutline(g.flatten(subs, toUser, tol), st.stroke, tol)
	if st.m == identity6 {
		return g.cvShape
	}
	for _, p := range polys {
		for i := range p {
			p[i] = st.m.apply(p[i])
		}
	}
	return g.cvShape
}

// ---------------------------------------------------------------------------
// Images

// cvSource returns the pixels of an image source: a surface or snapshot
// handle, or an img or canvas element. ok is false when it can't be read.
func (c *Context) cvSource(v js.Value) (src cvPix, im *cvImage, ok bool) {
	switch x := cvHost(v).(type) {
	case *cvSurface:
		return x.pix(), nil, true
	case *cvImage:
		if x.empty() {
			return cvPix{}, nil, false
		}
		return x.cvPix, x, true
	}
	n := c.nodeArg(v)
	if n == nil {
		return cvPix{}, nil, false
	}
	owner := c.nodeHome(n)
	if owner == nil {
		owner = c
	}
	switch {
	case isHTMLTag(n, "canvas"):
		if sf := owner.lyState().cvSurfaces.get(n); sf != nil {
			return sf.pix(), nil, true
		}
		return cvPix{w: canvasDim(n, "width", 300), h: canvasDim(n, "height", 150)}, nil, true
	case isHTMLTag(n, "img") || (n.Namespace == "svg" && n.Data == "image"):
		st := owner.hstate().img.get(n)
		if st == nil || st.broken || st.pending || len(st.encoded) == 0 {
			return cvPix{}, nil, false
		}
		ly := owner.lyState()
		if ly.cvDecoded == nil {
			ly.cvDecoded = map[cvDecodeKey]*cvImage{}
		}
		key := cvDecodeKey{&st.encoded[0], imageFragment(st.url)}
		im, ok := ly.cvDecoded[key]
		if !ok {
			im = decodeCvImage(st.encoded, st.mime, key.fragment)
			ly.cvDecoded[key] = im
		}
		if im == nil {
			return cvPix{}, nil, false
		}
		src := im.cvPix
		src.tainted = st.tainted
		return src, im, true
	}
	return cvPix{}, nil, false
}

// cvTainted tells whether scripts may not read the pixels of a source, or
// of a canvas element or its surface.
func (c *Context) cvTainted(v js.Value) bool {
	switch x := cvHost(v).(type) {
	case *cvSurface:
		return x.tainted
	case *cvImage:
		return x.tainted
	}
	n := c.nodeArg(v)
	if n == nil {
		return false
	}
	owner := c.nodeHome(n)
	if owner == nil {
		owner = c
	}
	if isHTMLTag(n, "canvas") {
		s := owner.lyState().cvSurfaces.get(n)
		return s != nil && s.tainted
	}
	st := owner.hstate().img.get(n)
	return st != nil && st.tainted
}

// decodeCvImage decodes an image for drawing, in the color space of its
// embedded profile; nil when it can't be decoded.
func decodeCvImage(data []byte, mime, fragment string) *cvImage {
	dec := decodeImage(data, mime, fragment)
	if dec == nil {
		return nil
	}
	if b := dec.Bounds(); b.Dx() <= 0 || b.Dy() <= 0 {
		return nil
	}
	p := decodedPix(dec)
	p.cs = imageColorSpace(data)
	im := newCvImage(p)
	if p.f != nil || !p.img.Opaque() {
		im.encoded, im.mime, im.fragment = data, mime, fragment
	}
	return im
}

// straight returns the image's pixels in a color space as they were before
// they were multiplied with alpha, four bytes each; nil when that makes no
// difference.
func (im *cvImage) straight(cs *colorSpace) []byte {
	if im.empty() || im.f == nil && opaquePix(im.img, im.img.Rect) {
		return nil
	}
	if im.plain == nil && im.encoded != nil {
		if dec := decodeImage(im.encoded, im.mime, im.fragment); dec != nil {
			n, ok := dec.(*image.NRGBA)
			if b := dec.Bounds(); !ok || n.Stride != 4*b.Dx() {
				n = image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
				for y := range b.Dy() {
					for x := range b.Dx() {
						n.Set(x, y, dec.At(b.Min.X+x, b.Min.Y+y))
					}
				}
			}
			im.plain = n.Pix
		}
		im.encoded = nil
	}
	if im.plain != nil && sameSpace(im.cs, cs) {
		return im.plain
	}
	out := make([]byte, 4*im.w*im.h)
	if p := im.in(cs, false); p.f != nil {
		for i := 0; i+4 <= len(p.f); i += 4 {
			if a := p.f[i+3]; a > 0 {
				out[i], out[i+1], out[i+2], out[i+3] = to8(p.f[i]/a), to8(p.f[i+1]/a), to8(p.f[i+2]/a), to8(a)
			}
		}
	} else {
		webgl.Unpremultiply(out, p.img.Pix)
	}
	return out
}

// srcIn returns a source's pixels in a color space (cached for images).
func srcIn(src cvPix, im *cvImage, cs *colorSpace, float bool) cvPix {
	if im != nil {
		return im.in(cs, float)
	}
	return src.in(cs, float)
}

// drawImage draws the source rectangle of img into the destination
// rectangle (both normalized, non-empty) with the drawing model.
func (s *cvSurface) drawImage(src cvPix, sx, sy, sw, sh, dx, dy, dw, dh float64, st *cvState) {
	iw, ih := src.w, src.h
	// Clip the source rectangle to the image, the destination in proportion.
	kx, ky := dw/sw, dh/sh
	if sx < 0 {
		dx -= sx * kx
		dw += sx * kx
		sw += sx
		sx = 0
	}
	if sy < 0 {
		dy -= sy * ky
		dh += sy * ky
		sh += sy
		sy = 0
	}
	if over := sx + sw - float64(iw); over > 0 {
		sw -= over
		dw -= over * kx
	}
	if over := sy + sh - float64(ih); over > 0 {
		sh -= over
		dh -= over * ky
	}
	if !(sw > 0 && sh > 0 && dw > 0 && dh > 0) || !s.alloc() {
		return
	}
	s.glow = s.glow || src.glow && !s.opaque
	toDevice := st.m.mul(mat6{dw / sw, 0, 0, dh / sh, dx - sx*dw/sw, dy - sy*dh/sh})
	inv, ok := toDevice.invert()
	if !ok || s.blit(src, sx, sy, sw, sh, toDevice, st) {
		return
	}
	q := st.m.rect(dx, dy, dw, dh)
	quad := [][]vec{q[:]}
	r := s.layerRect(polysBounds(quad), st, st.clip)
	if r.Empty() {
		if cvUnbounded(st.op) {
			s.draw(&cvLayer{}, st)
		}
		return
	}
	cov := cvShape{polys: quad}.rasterize(false, r)
	// Samples stay within the source rectangle.
	x0, y0 := int(math.Floor(sx)), int(math.Floor(sy))
	x1, y1 := int(math.Ceil(sx+sw))-1, int(math.Ceil(sy+sh))-1
	px := func(x, y int) [4]float32 { return src.at(max(x0, min(x, x1)), max(y0, min(y, y1))) }
	// Scaling by whole pixels at whole offsets samples exactly.
	smooth := st.smoothing
	l := newLayer(r)
	w := r.Dx()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row, lo, _ := cov.row(y)
		for j, cv := range row {
			i := j + lo
			x := r.Min.X + i
			if cv <= 0 {
				continue
			}
			u := inv.apply(vec{float64(x) + 0.5, float64(y) + 0.5})
			var c [4]float32
			if smooth {
				c = bilinear(u.x-0.5, u.y-0.5, px)
			} else {
				c = px(int(math.Floor(u.x)), int(math.Floor(u.y)))
			}
			o := l.pix[((y-r.Min.Y)*w+i)*4:][:4]
			o[0], o[1], o[2], o[3] = c[0]*cv, c[1]*cv, c[2]*cv, c[3]*cv
		}
	}
	cov.release()
	s.draw(l, st)
	l.release()
}

// copy copies pixels; transparent ones get a bitmap.
func (p cvPix) copy() cvPix {
	out := cvPix{w: p.w, h: p.h, cs: p.cs, glow: p.glow, tainted: p.tainted}
	switch {
	case p.f != nil:
		out.f = append([]float32(nil), p.f[:p.w*p.h*4]...)
	case p.img != nil:
		out.img = image.NewRGBA(image.Rect(0, 0, p.w, p.h))
		draw.Draw(out.img, out.img.Bounds(), p.img, p.img.Bounds().Min, draw.Src)
	default:
		out.img = image.NewRGBA(image.Rect(0, 0, p.w, p.h))
	}
	return out
}

// ---------------------------------------------------------------------------
// Natives

func (c *Context) cvSurfaceArg(v js.Value) *cvSurface {
	s, _ := cvHost(v).(*cvSurface)
	return s
}

func (c *Context) installCanvas2D(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// cvNew(canvasElement | null, width, height, placeholder): a surface.
	def("cvNew", func(call *js.Call) js.Value {
		w, h := int(toInt(call.Arg(1))), int(toInt(call.Arg(2)))
		if node := c.nodeArg(call.Arg(0)); node != nil {
			owner := c.nodeHome(node)
			if owner == nil {
				owner = c
			}
			ly := owner.lyState()
			s := ly.cvSurfaces.get(node)
			if s == nil {
				s = &cvSurface{node: node, owner: owner}
				s.resize(w, h)
				ly.cvSurfaces.set(node, s)
			}
			s.placeholder = call.Bool(3)
			return c.cvHandle(s)
		}
		s := &cvSurface{}
		s.resize(w, h)
		return c.cvHandle(s)
	})
	// cvConfig(surface, colorSpace, float16, alpha): a context's settings.
	def("cvConfig", func(call *js.Call) js.Value {
		if s := c.cvSurfaceArg(call.Arg(0)); s != nil {
			cs, float, opaque := predefinedColorSpace(call.String(1)), call.Bool(2), !call.Bool(3)
			if s.cs.orSRGB() != cs || s.float != float || s.opaque != opaque {
				s.cs, s.float, s.opaque = cs, float, opaque
				s.resize(s.w, s.h)
			}
		}
		return js.Undefined
	})
	// cvTransfer(surface): an image of the surface's pixels, which start
	// over (transferToImageBitmap()).
	def("cvTransfer", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		if s == nil || !s.alloc() && s.gl == nil {
			return js.Null
		}
		im := newCvImage(s.pix())
		if s.gl != nil {
			s.gl.TakeFrame()
			return c.cvHandle(im)
		}
		s.resize(s.w, s.h)
		return c.cvHandle(im)
	})
	// cvResize(surface, w, h, keep) clears a surface, for another size; it
	// may be read again unless keep.
	def("cvResize", func(call *js.Call) js.Value {
		if s := c.cvSurfaceArg(call.Arg(0)); s != nil {
			s.resize(int(toInt(call.Arg(1))), int(toInt(call.Arg(2))))
			s.tainted = s.tainted && call.Bool(3)
		}
		return js.Undefined
	})
	// cvTainted(source) tells whether scripts may not read its pixels, and
	// cvTaint(surface, source) makes a surface so if the source is.
	def("cvTainted", func(call *js.Call) js.Value { return js.Bool(c.cvTainted(call.Arg(0))) })
	def("cvTaint", func(call *js.Call) js.Value {
		if s := c.cvSurfaceArg(call.Arg(0)); s != nil && c.cvTainted(call.Arg(1)) {
			s.tainted = true
		}
		return js.Undefined
	})
	// cvFill(surface, path, pathToDevice, evenOdd, state, paint)
	def("cvFill", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		if s == nil {
			return js.Undefined
		}
		st := c.cvReadState(call.Arg(4), s)
		g := newGeometry()
		defer g.release()
		shape := g.devicePolys(g.path(call.Arg(1)), jsMat(call.Arg(2)))
		p := c.cvReadPaint(call.Arg(5), &st)
		s.fillPolys(shape, call.Bool(3), &p, &st)
		return js.Undefined
	})
	// cvStroke(surface, path, pathToDevice, state, paint)
	def("cvStroke", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		if s == nil {
			return js.Undefined
		}
		st := c.cvReadState(call.Arg(3), s)
		g := newGeometry()
		defer g.release()
		g.commands = readNumbers(g.commands, call.Arg(1))
		m := jsMat(call.Arg(2))
		p := c.cvReadPaint(call.Arg(4), &st)
		c.strokePath(s, g, m, &p, &st)
		return js.Undefined
	})
	// cvFillRect(surface, x, y, w, h, state, paint)
	def("cvFillRect", func(call *js.Call) js.Value {
		if s := c.cvSurfaceArg(call.Arg(0)); s != nil {
			st := c.cvReadState(call.Arg(5), s)
			q := st.m.rect(call.Float(1), call.Float(2), call.Float(3), call.Float(4))
			p := c.cvReadPaint(call.Arg(6), &st)
			s.fillPolys(cvShape{polys: [][]vec{q[:]}}, false, &p, &st)
		}
		return js.Undefined
	})
	// cvClearRect(surface, x, y, w, h, state)
	def("cvClearRect", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		if s == nil || !s.allocated() {
			return js.Undefined
		}
		st := c.cvReadState(call.Arg(5), s)
		q := st.m.rect(call.Float(1), call.Float(2), call.Float(3), call.Float(4))
		quad := [][]vec{q[:]}
		r := st.clip.bound(polysBounds(quad).Intersect(s.bounds()))
		if r.Empty() {
			return js.Undefined
		}
		if st.clip.whole() && !s.float && pixelRect(q[:]) {
			var rgba uint32
			if s.opaque {
				rgba = 255 << 24
			}
			s.replaceRect(r, rgba)
			return js.Undefined
		}
		cov := cvShape{polys: quad}.rasterize(false, r)
		s.changed()
		for yy := r.Min.Y; yy < r.Max.Y; yy++ {
			row, lo, hi := cov.row(yy)
			clip := st.clip.row(r.Min.X+lo, yy)
			if clip == nil && !s.float && lo < hi && row[0] >= 1 && row[len(row)-1] >= 1 && !slices.ContainsFunc(row, func(v float32) bool { return v < 1 }) {
				clear(s.img.Pix[s.img.PixOffset(r.Min.X+lo, yy):][:(hi-lo)*4])
				continue
			}
			for i, cv := range row {
				xx := r.Min.X + lo + i
				if clip != nil {
					cv *= clip[i]
				}
				if cv <= 0 {
					continue
				}
				if s.float {
					d := s.f[(yy*s.w+xx)*4:]
					for k := 0; k < 4; k++ {
						d[k] *= 1 - cv
					}
					s.stale = true
					continue
				}
				d := s.img.Pix[s.img.PixOffset(xx, yy):]
				for k := 0; k < 4; k++ {
					d[k] = to8(float32(d[k]) / 255 * (1 - cv))
				}
			}
		}
		cov.release()
		s.keepOpaque(r)
		return js.Undefined
	})
	// cvClip(surface, path, pathToDevice, evenOdd, oldClip): the new clip.
	def("cvClip", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		if s == nil {
			return js.Null
		}
		old, _ := cvHost(call.Arg(4)).(*cvClip)
		if old != nil && (old.w != s.w || old.h != s.h) {
			old = nil
		}
		g := newGeometry()
		defer g.release()
		shape := g.devicePolys(g.path(call.Arg(1)), jsMat(call.Arg(2)))
		return c.cvHandle(newClip(s.w, s.h, shape, call.Bool(3), old))
	})
	// cvDrawImage(surface, source, sx, sy, sw, sh, dx, dy, dw, dh, state)
	// returns false when the source can't be drawn.
	def("cvDrawImage", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		src, im, ok := c.cvSource(call.Arg(1))
		if !ok {
			return js.False
		}
		if s == nil || src.w <= 0 || src.h <= 0 {
			return js.True
		}
		a := make([]float64, 8)
		for i := range a {
			a[i] = call.Float(2 + i)
			if math.IsNaN(a[i]) || math.IsInf(a[i], 0) {
				return js.True
			}
		}
		sx, sy, sw, sh, dx, dy, dw, dh := a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]
		if sw < 0 {
			sx, sw = sx+sw, -sw
		}
		if sh < 0 {
			sy, sh = sy+sh, -sh
		}
		if dw < 0 {
			dx, dw = dx+dw, -dw
		}
		if dh < 0 {
			dy, dh = dy+dh, -dh
		}
		if sw == 0 || sh == 0 || dw == 0 || dh == 0 || sx >= float64(src.w) || sy >= float64(src.h) || sx+sw <= 0 || sy+sh <= 0 {
			return js.True
		}
		s.tainted = s.tainted || src.tainted
		if src.img != nil && src.img == s.img || len(src.f) > 0 && len(s.f) > 0 && &src.f[0] == &s.f[0] {
			src = src.copy() // drawing a canvas onto itself
		}
		st := c.cvReadState(call.Arg(10), s)
		s.drawImage(srcIn(src, im, s.cs, s.float), sx, sy, sw, sh, dx, dy, dw, dh, &st)
		return js.True
	})
	// cvImageSize(source): [width, height], or null.
	def("cvImageSize", func(call *js.Call) js.Value {
		src, _, ok := c.cvSource(call.Arg(0))
		if !ok {
			return js.Null
		}
		return c.array([]js.Value{js.Int(int64(src.w)), js.Int(int64(src.h))}).Value()
	})
	// cvSnapshot(source): a copy of its pixels, or null.
	def("cvSnapshot", func(call *js.Call) js.Value {
		src, _, ok := c.cvSource(call.Arg(0))
		if !ok || src.w <= 0 || src.h <= 0 || src.w > cvMaxPixels/src.h {
			return js.Null
		}
		return c.cvHandle(newCvImage(src.copy()))
	})
	// cvGetImageData(surface, x, y, w, h, colorSpace, float16): unpremultiplied
	// RGBA in colorSpace, as bytes or half floats.
	def("cvGetImageData", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		x0, y0, w, h := int(toInt(call.Arg(1))), int(toInt(call.Arg(2))), int(toInt(call.Arg(3))), int(toInt(call.Arg(4)))
		cs, float := predefinedColorSpace(call.String(5)), call.Bool(6)
		size := 4
		if float {
			size = 8
		}
		if w <= 0 || h <= 0 || w > (1<<31-1)/size/h {
			return js.Null
		}
		out := make([]byte, w*h*size)
		if s != nil && s.allocated() {
			s.readPixels(out, image.Rect(x0, y0, x0+w, y0+h), cs, float)
		}
		return vm.NewArrayBuffer(out).Value()
	})
	// cvPutImageData(surface, data, iw, ih, dx, dy, dirtyX, dirtyY, dirtyW,
	// dirtyH, colorSpace, float16): data is unpremultiplied RGBA in
	// colorSpace, bytes or half floats.
	def("cvPutImageData", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		data := bytesOf(call.Arg(1))
		iw, ih := int(toInt(call.Arg(2))), int(toInt(call.Arg(3)))
		cs, float := predefinedColorSpace(call.String(10)), call.Bool(11)
		size := 4
		if float {
			size = 8
		}
		if s == nil || !s.alloc() || len(data) < iw*ih*size {
			return js.Undefined
		}
		dx, dy := int(toInt(call.Arg(4))), int(toInt(call.Arg(5)))
		r := image.Rect(int(toInt(call.Arg(6))), int(toInt(call.Arg(7))), int(toInt(call.Arg(6)))+int(toInt(call.Arg(8))), int(toInt(call.Arg(7)))+int(toInt(call.Arg(9))))
		r = r.Canon().Intersect(image.Rect(0, 0, iw, ih))
		s.writePixels(data, iw, r, dx, dy, cs, float)
		return js.Undefined
	})
	// cvPointInPath(path, pathToDevice, x, y, evenOdd)
	def("cvPointInPath", func(call *js.Call) js.Value {
		g := newGeometry()
		defer g.release()
		shape := g.devicePolys(g.path(call.Arg(0)), jsMat(call.Arg(1)))
		return js.Bool(windingAt(shape.polys, vec{call.Float(2), call.Float(3)}, call.Bool(4)))
	})
	// cvPointInStroke(path, pathToDevice, x, y, state)
	def("cvPointInStroke", func(call *js.Call) js.Value {
		st := c.cvReadState(call.Arg(4), nil)
		g := newGeometry()
		defer g.release()
		shape := g.strokePolys(g.path(call.Arg(0)), jsMat(call.Arg(1)), &st)
		return js.Bool(windingAt(shape.polys, vec{call.Float(2), call.Float(3)}, false))
	})
	// cvEncode(source, type, quality, dataURL): the encoded image (PNG unless
	// type is image/jpeg) as bytes, or as a data: URL.
	def("cvEncode", func(call *js.Call) js.Value {
		src, _, ok := c.cvSource(call.Arg(0))
		if !ok || src.w <= 0 || src.h <= 0 || src.w > cvMaxPixels/src.h {
			return js.Null
		}
		mime, q := "image/png", 0
		if strings.EqualFold(call.String(1), "image/jpeg") {
			mime, q = "image/jpeg", 92
			if v := call.Arg(2); v.IsNumber() {
				if f := toNum(v); f >= 0 && f <= 1 {
					q = max(1, int(math.Round(f*100)))
				}
			}
		}
		data := encodeCanvas(src, q)
		if data == nil {
			return js.Null
		}
		if call.Bool(3) {
			return js.Str("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data))
		}
		return vm.NewArrayBuffer(data).Value()
	})
}
