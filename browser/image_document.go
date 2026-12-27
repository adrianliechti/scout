package browser

import (
	"fmt"
	"math"
	"mime"
	"net/url"
	"path"
	"strings"
	"weak"

	"github.com/adrianliechti/scout/html"
)

// imageView is the document of an image that is opened by itself: a page
// that shows nothing else, as in Chrome. An image larger than the viewport
// is made to fit, and a click changes between that and its actual size.
type imageView struct {
	img    *html.Node
	w, h   float64 // its actual size
	fits   bool    // it is made to fit: not in a frame, as in Chrome
	zoomed bool    // to its actual size, by a click
}

// imageDocumentType reports whether a response of a MIME type is shown as an
// image document. (SVG images are XML documents of their own.)
func imageDocumentType(mimeType string) bool {
	return strings.HasPrefix(mimeType, "image/") && supportedImageType(mimeType)
}

// documentName is what to call the document of a file: its name in the
// response or its URL, "" without one.
func (res *resourceResponse) documentName() string {
	_, params, _ := mime.ParseMediaType(res.headers.Get("Content-Disposition"))
	if name := params["filename"]; name != "" {
		return name
	}
	if u := res.url; u != nil && u.Path != "" && !strings.HasSuffix(u.Path, "/") && u.Scheme != "data" && u.Scheme != "blob" {
		return path.Base(u.Path)
	}
	return ""
}

// showImage makes c the document of the image in res. The img element gets
// the image that the navigation loaded: the server is not asked again, and
// the response's own policy, which is often to load nothing, doesn't apply
// to it. Nor does it to the styles (as in showPDF).
func (c *Context) showImage(res *resourceResponse) {
	l := &imageLoad{policies: len(c.cspList()), done: make(chan struct{}), res: res, settled: true}
	close(l.done)
	l.w, l.h, l.ok = imageSize(res.body, res.headers.Get("Content-Type"))
	f := c.bctx()
	v := &imageView{w: float64(l.w), h: float64(l.h), fits: f == nil || f.parent == nil}
	c.imageView = v

	title := res.documentName()
	if l.ok {
		title = strings.TrimSpace(fmt.Sprintf("%s (%d×%d)", title, l.w, l.h))
	}
	c.parsePending, c.source = false, nil
	c.doc.AppendChild(&html.Node{Type: html.DoctypeNode, Data: "html"})
	root := c.pdfElement(c.doc, "html", "")
	c.pdfElement(c.pdfElement(root, "head", ""), "title", "").AppendChild(newText(title))
	body := c.pdfElement(root, "body", "margin:0;min-height:100vh;display:flex;background:#0e0e0e")
	v.img = c.pdfElement(body, "img", c.imageStyle())
	src := c.href()
	setAttrRaw(v.img, "src", src)

	if w := c.parseURLW(src); w != nil {
		if u, err := url.Parse(w.String()); err == nil {
			k := preloadKey(u, v.img)
			c.imgPreloads = map[string]*imageLoad{k: l}
			c.imgLoads = map[string]weak.Pointer[imageLoad]{k: weak.Make(l)}
		}
	}
}

// shrinks reports whether the image has to shrink to fit the viewport.
func (v *imageView) shrinks(vw, vh float64) bool { return v.fits && (v.w > vw || v.h > vh) }

// imageStyle is the style of the image, for the viewport's size.
func (c *Context) imageStyle() string {
	v := c.imageView
	s := "display:block;flex:none;margin:auto;background:#e6e6e6"
	switch shrinks := v.shrinks(c.viewport()); {
	case shrinks && v.zoomed:
		s += ";cursor:zoom-out"
	case shrinks:
		s += ";max-width:100%;max-height:100vh;cursor:zoom-in"
	}
	return s
}

func (c *Context) updateImageStyle() {
	if s := c.imageStyle(); s != attr(c.imageView.img, "style") {
		c.setStyleText(c.imageView.img, s)
	}
}

// zoomImage changes between the image's actual size and one that fits the
// viewport. The point that was clicked goes to the middle.
func (c *Context) zoomImage() {
	v := c.imageView
	vw, vh := c.viewport()
	if !v.shrinks(vw, vh) {
		return
	}
	x, y := 0.5, 0.5 // (of the image)
	if e, b := c.clickEvent, c.lyBox(v.img); e != nil && e.trusted && b != nil {
		if cx, ok := e.fields["clientX"]; ok {
			r := b.BorderBox()
			sx, sy := c.windowScroll()
			x = (toNum(cx) + sx - r.X) / r.W
			y = (toNum(e.fields["clientY"]) + sy - r.Y) / r.H
		}
	}
	v.zoomed = !v.zoomed
	c.updateImageStyle()
	if v.zoomed {
		c.scrollTo(documentElement(c.doc), math.Round(x*v.w-vw/2), math.Round(y*v.h-vh/2), "instant")
	}
}
