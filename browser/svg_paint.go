package browser

import (
	"image"
	"image/color"
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// svgPropNames are the longhands that decide how SVG elements paint.
// (Those of fonts count by font-size: a text's come with its layout
// style.)
var svgPropNames = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range strings.Fields(`alignment-baseline baseline-shift clip-path clip-rule color color-interpolation
		color-interpolation-filters cx cy d direction display dominant-baseline fill fill-opacity fill-rule filter flood-color
		flood-opacity font-size height image-rendering isolation lighting-color marker-end marker-mid marker-start mask-image
		mask-type mix-blend-mode offset-path opacity overflow-x paint-order pointer-events r rotate rx ry scale shape-rendering stop-color
		stop-opacity stroke stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-miterlimit
		stroke-opacity stroke-width text-anchor text-decoration-line transform transform-box transform-origin translate
		vector-effect visibility white-space-collapse width x y`) {
		m[p] = true
	}
	return m
}()

// svgInherited are the inherited ones an <svg> takes from its ancestors.
var svgInherited = strings.Fields(`clip-rule color-interpolation color-interpolation-filters direction dominant-baseline fill
	fill-opacity fill-rule font-size image-rendering marker-end marker-mid marker-start paint-order pointer-events shape-rendering stroke
	stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-miterlimit stroke-opacity stroke-width
	text-anchor visibility white-space-collapse`)

// svgProps calls f with the longhands declared for an element in an inline
// <svg> that decide how it paints, and their cascaded values, var()
// substituted: not with those it inherits.
func (c *Context) svgProps(es *cssElemStyle, f func(name, value string)) {
	var few [24]string
	seen := few[:0]
	for i := range es.matched {
		m := &es.matched[i]
		if m.ua {
			continue // (the renderer's defaults)
		}
		m.block.longhands()
	names:
		for _, name := range m.block.svg {
			for _, s := range seen {
				if s == name {
					continue names
				}
			}
			seen = append(seen, name)
			v, _, inherit := c.cssSpecified(es, name)
			if inherit {
				if info := cssProps[name]; info != nil && info.inherited {
					continue
				}
				v = c.cssGet(es, name)
			}
			switch name {
			case "fill", "stroke", "stop-color", "flood-color", "lighting-color":
				// light-dark() and system colors in the element's color
				// scheme
				v = c.cssSchemeIn(es, v)
			case "opacity", "fill-opacity", "stroke-opacity", "stop-opacity", "flood-opacity", "stroke-miterlimit":
				if strings.Contains(v, "(") {
					v = c.cssGet(es, name)
				}
			case "overflow-x":
				name = "overflow"
			}
			if v != "" {
				f(name, v)
			}
		}
	}
}

// svgOverflow is how far a drawing with a signature paints beyond its
// viewport. of holds what the signature is made of (paint.SVG.SigOf).
type svgOverflow struct {
	sig  uint64
	of   []any
	area layout.Rect
}

// inlineSVG returns an inline <svg> element as a renderable image, with
// its elements' presentation properties from the cascade. The image has a
// Sig unless it is too large to sign: its renderings are kept while it
// paints the same, and so is its overflow, which takes all of its scene to
// measure.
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
	im := c.svgImage(n, cb.W/z, cb.H/z)
	im.Over = b.Over()
	x, y := b.Style.OverflowX == layout.OverflowVisible, b.Style.OverflowY == layout.OverflowVisible
	h := newSig()
	var of []any
	if !svgSigOf(&h, c, n, &of) {
		im.ShowOverflow(x, y)
		return im
	}
	h.f64(im.W)
	h.f64(im.H)
	h.bool(x)
	h.bool(y)
	im.Sig, im.SigOf = max(h.h, 1), of
	if o := c.svgOverflows.get(n); o != nil && o.sig == im.Sig {
		im.Overflow = o.area
		return im
	}
	im.ShowOverflow(x, y)
	c.svgOverflows.set(n, &svgOverflow{im.Sig, of, im.Overflow})
	return im
}

// svgImage returns the drawing of an inline <svg> with a viewport of w×h
// CSS px.
func (c *Context) svgImage(n *html.Node, w, h float64) *paint.SVG {
	if !c.isConnected(n) {
		return &paint.SVG{Root: n, W: w, H: h}
	}
	styled := func(e *html.Node) bool { return e.Type == html.ElementNode && c.isConnected(e) }
	var looks map[*cssElemStyle]*layout.Style
	var alike map[*cssVals]*layout.Style // of elements that share their values
	var styler *lyStyler
	return &paint.SVG{Root: n, W: w, H: h, Foreign: true,
		Props: func(e *html.Node, f func(name, value string)) {
			if !styled(e) {
				return
			}
			es := c.cssStyleOf(e, "")
			if e != n {
				c.svgProps(es, f)
				return
			}
			// the root's computed values: it inherits paint from its
			// HTML ancestors (fill set on a wrapping icon element)
			for _, name := range svgInherited {
				f(name, c.cssGet(es, name))
			}
		},
		Look: func(e *html.Node) *layout.Style {
			if !styled(e) {
				return nil
			}
			es := c.cssStyleOf(e, "")
			var ok bool
			var st *layout.Style
			if es.vals != nil && e.Namespace == "svg" {
				if st, ok = alike[es.vals]; !ok {
					defer func() { alike[es.vals] = st }()
				}
			} else {
				st, ok = looks[es]
			}
			if !ok {
				if styler == nil {
					styler = &lyStyler{c: c, st: c.cssValidateCache(), styles: map[*html.Node]lyEntry{}, pseudo: map[cssStyleKey]lyEntry{}, zoom: 1}
					looks, alike = map[*cssElemStyle]*layout.Style{}, map[*cssVals]*layout.Style{}
				}
				st = styler.compute(es, e, "")
				looks[es] = st
			}
			return st
		},
		Length: func(e *html.Node, v string, full float64) (float64, bool) {
			if !styled(e) {
				return 0, false
			}
			es := c.cssStyleOf(e, "")
			vals := cssTrimWS(cssParseComponents(v))
			if len(vals) != 1 {
				return 0, false
			}
			return c.cssLengthPx(es, &vals[0], c.cssFontSize(es), full)
		},
		Image: func(_ *html.Node, href string) image.Image { return c.lyState().images[c.svgImageURL(href)] },
		Color: func(e *html.Node) color.NRGBA {
			if !styled(e) {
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
		// (ids resolve in the <svg>'s tree: to what is in another <svg> of
		// the page too, the symbols of an icon sprite, gradients)
		ByID: func(id string) *html.Node { return c.svgTarget(n, id) },
		Laid: c.svgLaid,
	}
}

// svgRefs returns what resolves the SVG elements that the effects of an
// element reference (paint.Options.Refs).
func (c *Context) svgRefs(n *html.Node) *paint.SVG { return c.svgImage(n, 0, 0) }

// svgImageURL returns the URL of the image an <image> of an inline SVG
// shows, "" for none.
func (c *Context) svgImageURL(href string) string {
	if href == "" || strings.HasPrefix(href, "#") {
		return ""
	}
	if u := c.parseURLW(href); u != nil {
		return u.String()
	}
	return ""
}

// imageFragment is the decoded part after the first #. A plus in an
// element ID is literal, including in a data URL.
func imageFragment(raw string) string {
	_, frag, _ := strings.Cut(raw, "#")
	if decoded, err := url.PathUnescape(frag); err == nil {
		return decoded
	}
	return frag
}

// parseSVGImage parses an SVG image, including any selected view.
func parseSVGImage(b []byte, fragment string) *paint.SVG {
	if len(b) > 8<<20 {
		return nil
	}
	s := paint.ParseSVGView(b, fragment)
	if s != nil {
		s.ParseColor = cssParseColorNRGBA
	}
	return s
}

// svgTarget returns the element of n's document with an id, nil if there
// is none.
func (c *Context) svgTarget(n *html.Node, id string) *html.Node {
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
}

// svgSig adds what an inline SVG document paints to a signature: its
// nodes, their attributes, text and styles, what they reference elsewhere,
// and whether the images and documents they show are loaded. It reports
// false for a document too large to sign.
func svgSig(h *sigHash, c *Context, n *html.Node) bool { return svgSigOf(h, c, n, nil) }

// svgSigOf is svgSig; it adds the pointers signed to of, if not nil, whose
// holder keeps them from meaning another node or style.
func svgSigOf(h *sigHash, c *Context, n *html.Node, of *[]any) bool {
	const maxNodes = 2000
	count, text := 0, false
	var beyond []*html.Node // referenced, and not under n
	refer := func(id string) {
		t := c.svgTarget(n, id)
		h.bool(t != nil && c.svgLaid(t))
		if t == nil || containsNode(n, t) {
			return
		}
		for _, b := range beyond {
			if containsNode(b, t) {
				return
			}
		}
		beyond = append(beyond, t)
	}
	var walk func(e *html.Node) bool
	walk = func(e *html.Node) bool {
		if count++; count > maxNodes {
			return false
		}
		h.ptr(e)
		if of != nil {
			*of = append(*of, e)
		}
		switch e.Type {
		case html.ElementNode:
			h.str(e.Data)
			for _, a := range e.Attr {
				h.str(a.Namespace)
				h.str(a.Key)
				h.str(a.Val)
			}
			es := c.cssStyleOf(e, "")
			h.ptr(es)
			if of != nil {
				*of = append(*of, es)
			}
			text = text || e.Data == "text"
			switch e.Data {
			case "use", "image", "feImage", "linearGradient", "radialGradient", "pattern", "textPath":
				href := svgHrefOf(e)
				if id, ok := strings.CutPrefix(href, "#"); ok {
					refer(id)
				} else if href == "" {
				} else if e.Data == "use" {
					if doc, _ := c.svgExternalRef(href); doc != "" {
						h.str(doc)
						h.bool(c.lyState().images[doc] != nil)
					}
				} else if e.Data == "image" || e.Data == "feImage" {
					h.bool(c.lyState().images[c.svgImageURL(href)] != nil)
				}
			}
			for i := range es.matched {
				m := &es.matched[i]
				if m.ua {
					continue
				}
				m.block.longhands()
				for _, name := range m.block.svg {
					switch name {
					case "fill", "stroke", "clip-path", "mask-image", "filter", "marker-start", "marker-mid", "marker-end":
						ex, _ := m.block.lookup(name)
						v := ex.value
						if ex.pending != nil || cssHasSubstText(v) {
							v, _, _ = c.cssSpecified(es, name)
						}
						if strings.Contains(v, "url(") {
							if id, ok := svgURLID(v); ok {
								refer(id)
							}
						}
					}
				}
			}
		case html.TextNode:
			h.str(e.Data)
		}
		if e.Data == "foreignObject" && e.Namespace == "svg" {
			h.u64(0)
			return true // (its content paints on its own)
		}
		for ch := e.FirstChild; ch != nil; ch = ch.NextSibling {
			if !walk(ch) {
				return false
			}
		}
		h.u64(0)
		return true
	}
	if !walk(n) {
		return false
	}
	if len(c.lyState().drawn) > 0 {
		if b := c.lyBox(n); b != nil { // (a mask, say, has none)
			for _, f := range b.Over() {
				h.ptr(f)
			}
		}
	}
	for i := 0; i < len(beyond); i++ {
		if !walk(beyond[i]) {
			return false
		}
	}
	if text {
		h.u64(uint64(c.fontsGen()))
	}
	return true
}

// svgURLID returns the id the first url() of a value references (whatever
// document it names, as the renderer).
func svgURLID(v string) (string, bool) {
	_, v, ok := strings.Cut(v, "url(")
	if !ok {
		return "", false
	}
	v, _, _ = strings.Cut(v, ")")
	_, id, ok := strings.Cut(strings.Trim(v, `"' `), "#")
	return id, ok
}
