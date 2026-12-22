package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// Screenshots: the layout painted by scout/paint. Images the page shows
// (img, backgrounds, list markers, inline and external SVG) are fetched
// when a screenshot needs them, decoded and kept per document.

// ScreenshotOptions say what to capture.
type ScreenshotOptions struct {
	// Format is "png" (default) or "jpeg"; Quality is the JPEG quality.
	Format  string
	Quality int
	// Clip is the area to capture in CSS px, in document coordinates
	// (nil: the viewport).
	Clip *Rect
	// FullPage captures the whole document (when Clip is nil).
	FullPage bool
	// Selector captures the bounding box of the first matching element;
	// Element captures that element's.
	Selector string
	Element  *html.Node
	// MaxHeight caps the height of a FullPage capture in CSS px (0: no
	// cap but the painter's pixel limit).
	MaxHeight float64
	// Scale is the device scale factor (0: the page's, see
	// SetDeviceScaleFactor).
	Scale float64
	// ImageTimeout bounds fetching images (default 5s).
	ImageTimeout time.Duration
}

// Rect is a rectangle in CSS px.
type Rect struct{ X, Y, Width, Height float64 }

var shotDebug = os.Getenv("SCOUT_SHOTDEBUG") != ""

// errNoElement is returned when Selector matches nothing.
var errNoElement = errors.New("screenshot: no element matches the selector")

// Screenshot renders the page as PNG or JPEG.
func (p *Page) Screenshot(ctx context.Context, o ScreenshotOptions) ([]byte, error) {
	img, err := p.ScreenshotImage(ctx, o)
	if err != nil {
		return nil, err
	}
	return paint.EncodeBytes(img, o.Format, o.Quality)
}

// sheetsArrived waits for the style sheets that rendering waits for: until
// they are there, there is nothing to show.
func (p *Page) sheetsArrived(ctx context.Context) error {
	for start := time.Now(); time.Since(start) < renderBlockTimeout*time.Millisecond; {
		wait := false
		if err := p.Do(func(c *Context) { wait = c != nil && c.cssRenderBlocking() }); err != nil || !wait {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.closed:
			return ErrPageClosed
		case <-time.After(10 * time.Millisecond):
		}
	}
	return nil
}

// ScreenshotImage renders the page into an image.
func (p *Page) ScreenshotImage(ctx context.Context, o ScreenshotOptions) (*image.RGBA, error) {
	if err := p.sheetsArrived(ctx); err != nil {
		return nil, err
	}
	// 1. lay out and list the images to fetch and the fonts loading
	var reqs []paintedImage
	var loads []<-chan struct{}
	var restore func()
	defer func() {
		if restore != nil {
			_ = p.Do(func(*Context) { restore() })
		}
	}()
	err := p.Do(func(c *Context) {
		if c == nil {
			return
		}
		if o.FullPage && o.Selector == "" && o.Element == nil && (o.Clip == nil || o.Clip.Width <= 0) {
			// all of the document is on screen (content_visibility.go)
			restore = c.cvFullPage()
		}
		reqs = c.paintImageRequests()
		loads = c.fontsPending()
	})
	if err != nil {
		return nil, err
	}
	// 2. fetch the images (off the event loop), and meanwhile wait for the
	// fonts, laying out again with them (which can ask for more)
	fonts := make(chan struct{})
	go func() {
		defer close(fonts)
		p.loadFonts(ctx, loads, o.ImageTimeout)
	}()
	fetched := p.fetchImages(ctx, reqs, o.ImageTimeout)
	<-fonts
	// 3. paint
	var img *image.RGBA
	var perr error
	err = p.Do(func(c *Context) {
		if c == nil {
			perr = errors.New("screenshot: no document")
			return
		}
		img, perr = c.screenshot(o, fetched)
	})
	if err != nil {
		return nil, err
	}
	return img, perr
}

// SetDeviceScaleFactor sets the device pixel ratio of screenshots (and
// window.devicePixelRatio); 0 restores the default.
func (p *Page) SetDeviceScaleFactor(f float64) {
	_ = p.Do(func(c *Context) {
		if f == p.deviceScale {
			return
		}
		p.deviceScale = f
		if c != nil {
			c.densityChanged()
		}
	})
}

// densityChanged runs what follows from another device pixel ratio: the
// change events of media queries, and the choice among images' sources.
func (c *Context) densityChanged() {
	if st := c.css; st != nil {
		c.cssViewportChanged(st, st.cacheKey.vw, st.cacheKey.vh)
		c.cssSheetsMoved()
	}
	if c.ly != nil && c.ly.imageSets {
		c.lyRelayoutAll()
	}
	c.post(func() {
		if !c.disposed {
			c.evaluateMediaQueries()
			c.imgEnvironmentChanged()
		}
	})
	for _, f := range c.childFrames() {
		if f.ctx != nil && !f.ctx.disposed {
			f.ctx.densityChanged()
		}
	}
}

// DeviceScaleFactor returns the device scale factor set (0: default).
func (p *Page) DeviceScaleFactor() float64 {
	var f float64
	_ = p.Do(func(*Context) { f = p.deviceScale })
	return f
}

// screenshot paints the document on the event loop.
func (c *Context) screenshot(o ScreenshotOptions, fetched map[string]image.Image) (*image.RGBA, error) {
	c.page.paintingFrames, c.page.liveFrame = true, false
	defer func() { c.page.paintingFrames = false }()
	c.mergeImages(fetched)
	c.sampleImages(time.Now(), 0)
	selection := c.fieldSelection(false)
	ly := c.lyState()
	c.cssAnimCatchUpAll()
	tree := c.layoutTree()
	if tree == nil {
		return nil, errors.New("screenshot: no document")
	}
	sx, sy := c.windowScroll()
	opt := paint.Options{ScrollX: sx, ScrollY: sy, Scale: o.Scale}
	if opt.Scale <= 0 {
		opt.Scale = c.page.deviceScale
	}
	switch {
	case o.Selector != "" || o.Element != nil:
		n := o.Element
		if n == nil {
			var err error
			if n, err = c.QuerySelector(c.doc, o.Selector); err != nil {
				return nil, err
			}
		}
		if n == nil {
			return nil, errNoElement
		}
		if !c.isConnected(n) {
			return nil, errors.New("screenshot: the element is not in the document")
		}
		c.ScrollIntoView(n)
		sx, sy = c.windowScroll()
		opt.ScrollX, opt.ScrollY = sx, sy
		tree = c.layoutTree()
		r := c.box(n)
		if r.w <= 0 || r.h <= 0 {
			return nil, errors.New("screenshot: the element has no visible box")
		}
		opt.Clip = layout.Rect{X: r.x + sx, Y: r.y + sy, W: r.w, H: r.h}
	case o.Clip != nil && o.Clip.Width > 0 && o.Clip.Height > 0:
		opt.Clip = layout.Rect{X: o.Clip.X, Y: o.Clip.Y, W: o.Clip.Width, H: o.Clip.Height}
	case o.FullPage:
		opt.FullPage = true
		vw, vh := c.viewport()
		tree.UpdateScrollSizes()
		opt.Clip = layout.Rect{X: tree.Left, W: max(vw, tree.Width), H: max(vh, tree.Height)}
		if o.MaxHeight > 0 && opt.Clip.H > o.MaxHeight {
			opt.Clip.H = o.MaxHeight
		}
		opt.ScrollX, opt.ScrollY = 0, 0
	}
	opt.Image = c.paintImages(fetched, opt.Scale, 0)
	opt.URLImage = ly.paintable
	opt.MediaControls = c.mediaControls
	opt.Checked = c.isChecked
	opt.Progress = c.lyState().busy.phase
	opt.Selection = selection
	opt.Highlight = c.highlight(false)
	return paint.Paint(tree, opt), nil
}

// loadFonts waits for font downloads (at most timeout, default 5s) and
// lays out with the fonts, until layout asks for no more.
func (p *Page) loadFonts(ctx context.Context, loads []<-chan struct{}, timeout time.Duration) {
	if len(loads) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for round := 0; round < 3 && len(loads) > 0 && ctx.Err() == nil; round++ {
		waitFonts(ctx, loads)
		loads = nil
		if p.Do(func(c *Context) {
			if c != nil {
				c.paintImageRequests() // (lays out the document and its frames)
				loads = c.fontsPending()
			}
		}) != nil {
			return
		}
	}
}

// maxPaintedFrameDepth bounds the nesting of frames a screenshot paints.
const maxPaintedFrameDepth = 8

// mergeImages adds the fetched images c's document shows to the ones it
// has.
func (c *Context) mergeImages(fetched map[string]image.Image) {
	if len(fetched) == 0 {
		return
	}
	ly := c.lyState()
	if ly.images == nil {
		ly.images = map[string]image.Image{}
	}
	changed := false
	for _, u := range c.missingImageURLs() {
		if im, ok := fetched[u]; ok {
			ly.installImage(u, im, time.Now())
			changed = true
		}
	}
	if changed {
		c.settleKeptImages(nil)
		c.layoutChanged() // natural sizes of images not loaded before
	}
}

// paintImages returns the painter's Image callback for c's document at
// a device scale: replaced elements' images, and the documents of
// frames, painted in their content boxes.
func (c *Context) paintImages(fetched map[string]image.Image, scale float64, depth int) func(*html.Node) image.Image {
	return func(n *html.Node) image.Image {
		if isFrameElement(n) {
			return c.frameImage(n, fetched, scale, depth)
		}
		return c.paintImage(n)
	}
}

// frameCanvas is the color of the canvas of a frame's document (tree)
// where it has no background: transparent, the frame element (b) shows
// its container's background through, as in Chrome, unless the frame
// element's color scheme is not its document root's: then the document's
// Canvas (css-color-adjust-1 §2.2).
func frameCanvas(b *layout.Box, tree *layout.Tree) color.NRGBA {
	if tree.Root != nil && tree.Root.Style != nil && b.Style != nil && tree.Root.Style.DarkScheme != b.Style.DarkScheme {
		return paint.CanvasColor(tree)
	}
	return color.NRGBA{}
}

// frameImage paints the document of the frame element n at its content
// box's size, transparent where the document has no background (an
// iframe shows its container's background through, as in Chrome; see
// frameCanvas).
func (c *Context) frameImage(n *html.Node, fetched map[string]image.Image, scale float64, depth int) image.Image {
	if depth >= maxPaintedFrameDepth {
		return nil
	}
	f := c.frameOf(n)
	if f == nil || f.ctx == nil || f.ctx.disposed || f.ctx.renderBlocked() {
		return nil
	}
	b := c.layoutTree().Box(n)
	if b == nil {
		return nil
	}
	cb := b.ContentBox()
	if cb.W <= 0 || cb.H <= 0 {
		return nil
	}
	cc := f.ctx
	cc.mergeImages(fetched)
	tree := cc.layoutTree()
	if tree == nil || tree.Root == nil {
		return nil
	}
	ly := cc.lyState()
	sx, sy := cc.windowScroll()
	return paint.Paint(tree, paint.Options{
		Clip:          layout.Rect{X: sx, Y: sy, W: cb.W, H: cb.H},
		ScrollX:       sx,
		ScrollY:       sy,
		Scale:         scale,
		Background:    frameCanvas(b, tree),
		Image:         cc.paintImages(fetched, scale, depth+1),
		URLImage:      ly.paintable,
		MediaControls: cc.mediaControls,
		Checked:       cc.isChecked,
		Progress:      cc.lyState().busy.phase,
		Selection:     cc.fieldSelection(c.page.liveFrame),
		Highlight:     cc.highlight(c.page.liveFrame),
	})
}

// paintedImage is an image to paint: the request for it, or its download
// when an element has one.
type paintedImage struct {
	url  string
	req  resourceRequest
	load *imageLoad
}

// paintImageRequests lists the requests for the images that the rendered
// document and the documents of its frames show and that are not loaded
// yet.
func (c *Context) paintImageRequests() []paintedImage {
	seen := map[string]bool{}
	var out []paintedImage
	var walk func(c *Context, depth int)
	walk = func(c *Context, depth int) {
		c.missingImages(func(u string, use imageUse) {
			if seen[u] {
				return
			}
			seen[u] = true
			if pu, ok := paintableURL(u); ok {
				out = append(out, paintedImage{u, c.imgRequest(pu, use.node), c.imageLoadOf(pu, use.node)})
			}
		})
		if depth+1 >= maxPaintedFrameDepth {
			return
		}
		for _, f := range c.childFrames() {
			if f.ctx != nil && !f.ctx.disposed && c.lyBox(f.element) != nil {
				walk(f.ctx, depth+1)
			}
		}
	}
	walk(c, 0)
	return out
}

// missingImageURLs lists the images the rendered document shows that
// are not loaded yet.
func (c *Context) missingImageURLs() []string {
	var out []string
	c.missingImages(func(u string, _ imageUse) { out = append(out, u) })
	return out
}

// imageUse is how the rendered document uses an image it shows.
type imageUse struct {
	// layout: the image's size lays a box out (a replaced element's other
	// than an img, generated content's, a list marker's), not only what it
	// paints (a background); img: an img element's natural size
	layout, img bool
	// dist is how far from the viewport it is shown, in CSS px (0: in view)
	dist float64
	// lazy: only img elements with loading=lazy show it
	lazy bool
	// node is an img element that shows it, whose crossorigin attribute
	// makes the request
	node *html.Node
}

// missingImages calls fn with the images the rendered document shows
// that are not loaded yet, once per URL in document order, with their uses
// together: whether one lays a box out, and the one nearest the viewport.
func (c *Context) missingImages(fn func(u string, use imageUse)) {
	tree := c.layoutTree()
	if tree == nil || tree.Root == nil {
		return
	}
	ly := c.lyState()
	vw, vh := c.viewport()
	var order []string
	uses := map[string]*imageUse{}
	var dist float64 // (of the box being walked)
	lazy := false    // (of the box being walked)
	var node *html.Node
	add := func(u string, layout, img bool) {
		if u == "" {
			return
		}
		use := uses[u]
		if use == nil {
			if _, ok := ly.images[u]; ok {
				return
			}
			use = &imageUse{dist: dist, lazy: true}
			uses[u] = use
			order = append(order, u)
		}
		use.layout = use.layout || layout
		use.img = use.img || img
		use.dist = min(use.dist, dist)
		use.lazy = use.lazy && lazy
		if use.node == nil {
			use.node = node
		}
	}
	tree.Root.Walk(func(b *layout.Box) bool {
		st := b.Style
		if st == nil {
			return true
		}
		if st.Display == layout.DisplayNone {
			return false
		}
		r := c.toViewport(b, b.BorderBox())
		dist = max(0, -(r.x+r.w), r.x-vw) + max(0, -(r.y+r.h), r.y-vh)
		lazy = false
		for _, l := range st.BgLayers {
			add(l.URL, false, false)
		}
		for _, l := range st.MaskLayers {
			add(l.URL, false, false)
		}
		if st.ListStyleImage != "" && st.Display == layout.DisplayListItem {
			add(st.ListStyleImage, true, false)
		}
		add(st.ContentImage, true, false)
		if b.Node != nil && b.Pseudo == "" && b.Node.Namespace == "svg" && b.Node.Data == "svg" {
			// documents its <use>s show (icon sprites)
			walkSVGUses(b.Node, func(href string) {
				if doc, _ := c.svgExternalRef(href); doc != "" {
					add(doc, true, false)
				}
			})
		}
		if b.Node != nil && b.Pseudo == "" && b.IsReplaced() {
			img := isHTMLTag(b.Node, "img")
			if img {
				node, lazy = b.Node, imgIsLazy(b.Node)
				if st := c.hstate().img.get(b.Node); st != nil && (st.deferred || st.broken) {
					return true // (the element's request decides)
				}
			}
			add(c.replacedURL(b.Node), !img, img)
			node = nil
			if shotDebug {
				fmt.Fprintf(os.Stderr, "shot: replaced %s %q %v\n", b.Node.Data, c.replacedURL(b.Node), b.BorderBox())
			}
		}
		return true
	})
	for _, u := range order {
		fn(u, *uses[u])
	}
}

// walkSVGUses calls fn with the href of every <use> under an inline svg.
func walkSVGUses(n *html.Node, fn func(href string)) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		if ch.Namespace == "svg" && ch.Data == "use" {
			href, ok := getAttr(ch, "href")
			for _, at := range ch.Attr {
				if !ok && at.Key == "href" && at.Namespace == "xlink" {
					href, ok = at.Val, true
				}
			}
			fn(href)
		}
		walkSVGUses(ch, fn)
	}
}

// svgUseResolves reports whether a <use> references an element: one of
// its document, or one of a same-origin document (loaded or not).
func (c *Context) svgUseResolves(n *html.Node) bool {
	href := attr(n, "href")
	if !hasAttr(n, "href") {
		for _, a := range n.Attr {
			if a.Namespace == "xlink" && a.Key == "href" {
				href = a.Val
			}
		}
	}
	href = strings.TrimSpace(href)
	if id, ok := strings.CutPrefix(href, "#"); ok {
		if f, err := url.PathUnescape(id); err == nil {
			id = f
		}
		root := n
		for root.Parent != nil {
			root = root.Parent
		}
		return id != "" && findFirst(root, func(e *html.Node) bool { return attr(e, "id") == id }) != nil
	}
	doc, _ := c.svgExternalRef(href)
	return doc != ""
}

// svgExternalRef splits the href of a <use> that points into another
// document into that document's URL and the fragment ("" when the href is
// local or no URL). Only same-origin documents are used (SVG 2 §5.6.3, as
// Chrome does); a file: page may use other files.
func (c *Context) svgExternalRef(href string) (doc, frag string) {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") {
		return "", ""
	}
	u := c.parseURLW(href)
	if u == nil || !u.hasFrag || u.frag == "" {
		return "", ""
	}
	if c.url != nil && u.origin() != c.origin() && !(u.scheme == "file" && c.url.Scheme == "file") {
		return "", ""
	}
	frag = u.frag
	if f, err := url.PathUnescape(frag); err == nil {
		frag = f
	}
	cp := *u
	cp.frag, cp.hasFrag = "", false
	return cp.String(), frag
}

// replacedURL returns the URL of the image a replaced element shows.
func (c *Context) replacedURL(n *html.Node) string {
	if n.Namespace != "" {
		return ""
	}
	switch n.Data {
	case "img":
		if is := c.hstate().img.get(n); is != nil && is.url != "" {
			return is.url
		}
		if src := attr(n, "src"); src != "" {
			if u := c.parseURLW(src); u != nil {
				return u.String()
			}
		}
	case "video":
		if c.videoShowsFrames(n) {
			return "" // (its video layer shows its frames)
		}
		if p := attr(n, "poster"); p != "" {
			if u := c.parseURLW(p); u != nil {
				return u.String()
			}
		}
	case "input":
		if strings.EqualFold(attr(n, "type"), "image") {
			if u := c.parseURLW(attr(n, "src")); u != nil {
				return u.String()
			}
		}
	case "object", "embed":
		k := "data"
		if n.Data == "embed" {
			k = "src"
		}
		if v := attr(n, k); v != "" {
			if u := c.parseURLW(v); u != nil {
				return u.String()
			}
		}
	}
	return ""
}

// paintImage returns the content of a replaced element.
func (c *Context) paintImage(n *html.Node) image.Image {
	if isHTMLTag(n, "canvas") {
		if s := c.lyState().cvSurfaces.get(n); s != nil {
			if bitmap := s.display(); bitmap != nil {
				return bitmap
			}
		}
		return nil
	}
	if n.Namespace == "svg" && n.Data == "svg" {
		return c.inlineSVG(n)
	}
	if u := c.replacedURL(n); u != "" {
		if im := c.lyState().images[u]; im != nil {
			if _, undecoded := im.(undecodedImage); !undecoded {
				return im
			}
		}
	}
	if isHTMLTag(n, "img") {
		// the image it showed before its source changed, until the new
		// one has loaded (image_kept.go)
		ly := c.lyState()
		if k := ly.keptImage(n, c.replacedURL(n)); k != "" {
			return ly.paintable(k)
		}
	}
	return nil
}

// paintable returns the loaded image of a URL that can be painted.
func (ly *lyState) paintable(u string) image.Image {
	im := ly.images[u]
	if _, undecoded := im.(undecodedImage); undecoded {
		return nil
	}
	return im
}

// undecodedImage stands for an image scout cannot decode: it has
// the image's size, for layout, and no pixels.
type undecodedImage struct{ r image.Rectangle }

func (u undecodedImage) ColorModel() color.Model { return color.RGBAModel }
func (u undecodedImage) Bounds() image.Rectangle { return u.r }
func (u undecodedImage) At(x, y int) color.Color { return color.RGBA{} }

// fetchImages downloads and decodes images concurrently, by URL.
func (p *Page) fetchImages(ctx context.Context, images []paintedImage, timeout time.Duration) map[string]image.Image {
	if len(images) == 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	go func() {
		select {
		case <-p.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	if len(images) > 300 {
		images = images[:300]
	}
	var mu sync.Mutex
	out := map[string]image.Image{}
	sem := make(chan struct{}, 12)
	var wg sync.WaitGroup
	for _, r := range images {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			var im image.Image
			if r.load == nil {
				im = p.fetchImage(ctx, r.req)
			} else {
				im = r.load.image(ctx, r.url)
			}
			if im != nil {
				mu.Lock()
				out[r.url] = im
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// fetchImage downloads and decodes an image to paint (nil: it failed).
func (p *Page) fetchImage(ctx context.Context, req resourceRequest) image.Image {
	u := req.url
	res, err := p.doRequest(ctx, req)
	if err != nil || res.status == 0 || res.status >= 400 || len(res.body) == 0 {
		if shotDebug {
			st := 0
			if res != nil {
				st = res.status
			}
			fmt.Fprintf(os.Stderr, "shot: fetch %s: %v %d\n", u, err, st)
		}
		return nil
	}
	return decodePaintImage(u.String(), res.body, res.headers.Get("Content-Type"))
}

// decodePaintImage decodes the image to paint of a response body; an
// encoding scout cannot decode gives its size alone (nil: no image).
func decodePaintImage(raw string, body []byte, typ string) image.Image {
	im := decodeImage(body, typ)
	if im == nil {
		// an unsupported encoding: its size alone
		if w, h, ok := imageSize(body, typ); ok && w > 0 && h > 0 {
			im = undecodedImage{image.Rect(0, 0, w, h)}
		}
	}
	if shotDebug {
		fmt.Fprintf(os.Stderr, "shot: %s %s %d bytes -> %v\n", raw, typ, len(body), im != nil)
	}
	return im
}

const maxRasterPixels = 50_000_000

// decodeImage decodes a raster image or renders an SVG document.
func decodeImage(b []byte, contentType string) image.Image {
	if strings.Contains(contentType, "svg") || looksLikeSVG(b) {
		return renderSVGDocument(b)
	}
	if len(b) > 64<<20 {
		return nil
	}
	if cfg, err := paint.DecodeConfig(b); err != nil || cfg.Height <= 0 || cfg.Width <= 0 || cfg.Width > maxRasterPixels/cfg.Height {
		return nil
	}
	im, err := paint.Decode(b)
	if err != nil {
		return nil
	}
	return im
}

func looksLikeSVG(b []byte) bool {
	head := b
	if len(head) > 512 {
		head = head[:512]
	}
	head = bytes.TrimSpace(head)
	return bytes.HasPrefix(head, []byte("<svg")) || bytes.HasPrefix(head, []byte("<?xml")) && bytes.Contains(head, []byte("<svg"))
}

// inlineSVG returns an inline <svg> element as a renderable image, with
// its elements' presentation properties from the cascade.
func (c *Context) inlineSVG(n *html.Node) image.Image {
	b := c.lyBox(n)
	if b == nil {
		return nil
	}
	cb := b.ContentBox()
	if cb.W <= 0 || cb.H <= 0 {
		return nil
	}
	z := c.zoomOf(n) // (a drawing without a viewBox zooms by its viewport's size)
	return &paint.SVG{Root: n, W: cb.W / z, H: cb.H / z,
		Prop: func(e *html.Node, name string) string {
			if e.Type != html.ElementNode || !c.isConnected(e) {
				return ""
			}
			if e == n {
				// the root's computed values: it inherits paint from its
				// HTML ancestors (fill set on a wrapping icon element)
				return c.cssGet(c.cssStyleOf(e, ""), name)
			}
			es := c.cssStyleOf(e, "")
			spec, _, inherit := c.cssSpecified(es, name)
			if inherit {
				return ""
			}
			switch name {
			case "fill", "stroke", "stop-color", "flood-color", "lighting-color":
				// light-dark() and system colors in the element's color
				// scheme
				spec = c.cssSchemeIn(es, spec)
			}
			return spec
		},
		Color: func(e *html.Node) color.NRGBA {
			if e.Type != html.ElementNode || !c.isConnected(e) {
				return color.NRGBA{A: 255}
			}
			return lyColor(c.cssGet(c.cssStyleOf(e, ""), "color"))
		},
		ParseColor: cssParseColorNRGBA,
		External: func(href string) (*html.Node, *paint.SVG) {
			doc, frag := c.svgExternalRef(href)
			if doc == "" {
				return nil, nil
			}
			s, _ := c.lyState().images[doc].(*paint.SVG)
			if s == nil {
				return nil, nil
			}
			return s.Lookup(frag), s
		},
		// a <use> of a symbol in another <svg> of the page (an icon
		// sprite): ids resolve in the <svg>'s tree, as svgUseResolves does
		ByID: func(id string) *html.Node {
			if f, err := url.PathUnescape(id); err == nil {
				id = f
			}
			root := n
			for root.Parent != nil {
				root = root.Parent
			}
			if id == "" || root == n {
				return nil
			}
			return c.elementByID(root, id)
		},
	}
}

// renderSVGDocument parses an SVG image.
func renderSVGDocument(b []byte) image.Image {
	if len(b) > 8<<20 {
		return nil
	}
	if s := paint.ParseSVG(b); s != nil {
		s.ParseColor = cssParseColorNRGBA
		return s
	}
	return nil
}

// Viewport returns the page's viewport size in CSS px.
func (p *Page) Viewport() (w, h int) {
	_ = p.Do(func(*Context) {
		w, h = p.b.opts.ViewportWidth, p.b.opts.ViewportHeight
		if p.viewportW > 0 {
			w, h = p.viewportW, p.viewportH
		}
	})
	return w, h
}
