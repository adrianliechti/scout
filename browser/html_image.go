package browser

// The img element's image request model (HTML "update the image data"):
// source selection from src, srcset, sizes and <picture> sources; the
// current request's URL (currentSrc), completeness and natural size;
// load/error events and decode(). Images are fetched only with the
// LoadImages option (data: and local blob: URLs need no network), those with
// loading=lazy when the viewport comes near (html_image_lazy.go);
// otherwise a request completes with load as soon as its task runs, with no
// natural size. The natural size comes from the encoded image's header.

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/codec/ico"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// imgState is an img element's current image request.
type imgState struct {
	w, h     int     // the image's pixels
	url      string  // current request's URL (currentSrc)
	density  float64 // the image's pixels per CSS pixel, by its srcset
	gen      int     // bumped by every new request; stale tasks compare it
	pending  bool    // a request is in flight
	deferred bool    // (or waits for the viewport to come near: loading=lazy)
	near     bool    // the viewport came near before: later requests don't wait
	broken   bool    // the last request failed or selected nothing
	waiting  bool    // the node document is not fully active
	doc      *html.Node
	natural  imgNatural
	load     *imageLoad
	encoded  []byte // current image data, also available after its blob URL is revoked
	mime     string
	tainted  bool        // scripts may not read it (readableImage)
	decodes  []imgDecode // pending decode() promises
}

// imgNatural is the natural size of an img's image in CSS pixels. Scripts
// read w and h; an SVG that has only a ratio, or one of the two, lays out
// with those alone.
type imgNatural struct {
	w, h                    float64
	layoutW, layoutH, ratio float64
}

// imageNatural is the natural size of the current image request.
func (st *imgState) imageNatural() (n imgNatural) {
	w, h, density := st.w, st.h, st.density
	if density <= 0 {
		density = 1
	}
	n.w, n.h = dense(float64(w), density), dense(float64(h), density)
	n.layoutW, n.layoutH = n.w, n.h
	if h > 0 {
		n.ratio = float64(w) / float64(h)
	}
	if sw, sh, ratio, ok := svgNaturalSize(st.encoded, st.url); ok {
		n.layoutW, n.layoutH, n.ratio = dense(sw, density), dense(sh, density), ratio
		sw, sh = svgDefaultSize(sw, sh, ratio)
		n.w, n.h = dense(sw, density), dense(sh, density)
	}
	return n
}

// dense is the length of v pixels of an image, as precise as Chrome's
// layout.
func dense(v, density float64) float64 { return math.Round(v/density*64) / 64 }

type imgDecode struct {
	resolve, reject func(js.Value)
}

func (c *Context) imgState(n *html.Node) *imgState {
	hs := c.hstate()
	st := hs.img.get(n)
	if st == nil {
		st = &imgState{}
		hs.img.set(n, st)
		hs.imgs.add(n)
	}
	return st
}

func isHTMLTag(n *html.Node, name string) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data == name
}

// imgUsesSrcset reports whether an img "uses srcset or picture".
func imgUsesSrcset(n *html.Node) bool {
	return hasAttr(n, "srcset") || isHTMLTag(n.Parent, "picture")
}

// imgCandidate is one image source of a source set.
type imgCandidate struct {
	url     string
	density float64 // 0 when given by width
	width   int
}

// parseSrcset implements HTML's "parse a srcset attribute", dropping
// candidates with invalid descriptors.
func parseSrcset(s string) []imgCandidate {
	var out []imgCandidate
	isWS := func(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r' }
	i, n := 0, len(s)
	for {
		for i < n && (isWS(s[i]) || s[i] == ',') {
			i++
		}
		if i >= n {
			return out
		}
		start := i
		for i < n && !isWS(s[i]) {
			i++
		}
		u := s[start:i]
		var descs []string
		if strings.HasSuffix(u, ",") {
			u = strings.TrimRight(u, ",")
		} else {
			// Tokenize the descriptors.
			for i < n && isWS(s[i]) {
				i++
			}
			cur, state := "", 0 // 0 in descriptor, 1 in parens, 2 after descriptor
		loop:
			for ; ; i++ {
				if i >= n {
					if cur != "" {
						descs = append(descs, cur)
					}
					break
				}
				ch := s[i]
				switch state {
				case 0:
					switch {
					case isWS(ch):
						if cur != "" {
							descs = append(descs, cur)
							cur = ""
							state = 2
						}
					case ch == ',':
						i++
						if cur != "" {
							descs = append(descs, cur)
						}
						break loop
					case ch == '(':
						cur += "("
						state = 1
					default:
						cur += string(ch)
					}
				case 1:
					if ch == ')' {
						state = 0
					}
					cur += string(ch)
				case 2:
					if !isWS(ch) {
						state = 0
						i--
					}
				}
			}
		}
		if cand, ok := srcsetDescriptors(u, descs); ok {
			out = append(out, cand)
		}
	}
}

func srcsetDescriptors(u string, descs []string) (imgCandidate, bool) {
	cand := imgCandidate{url: u}
	hasW, hasX, hasH := false, false, false
	for _, d := range descs {
		if d == "" {
			return cand, false
		}
		val := d[:len(d)-1]
		switch d[len(d)-1] {
		case 'w':
			if hasW || hasX {
				return cand, false
			}
			v, ok := parseHTMLNonNegIntStrict(val)
			if !ok || v == 0 {
				return cand, false
			}
			cand.width, hasW = v, true
		case 'x':
			if hasW || hasX || hasH {
				return cand, false
			}
			v, ok := parseValidFloat(val)
			if !ok || v < 0 {
				return cand, false
			}
			cand.density, hasX = v, true
		case 'h':
			if hasH || hasX {
				return cand, false
			}
			v, ok := parseHTMLNonNegIntStrict(val)
			if !ok || v == 0 {
				return cand, false
			}
			hasH = true
		default:
			return cand, false
		}
	}
	if hasH && !hasW {
		return cand, false
	}
	if !hasW && !hasX {
		cand.density = 1
	}
	return cand, true
}

// parseHTMLNonNegIntStrict accepts only a valid non-negative integer
// (ASCII digits, nothing else).
func parseHTMLNonNegIntStrict(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	return v, err == nil
}

// sourceSize implements "parse a sizes attribute", src's, for img n: the
// size of the first entry whose media condition matches, else 100vw. auto
// is the width a lazy image is laid out with.
func (c *Context) sourceSize(src, n *html.Node) float64 {
	vw, _ := c.viewport()
	sizes, has := getAttr(src, "sizes")
	if !has {
		return vw
	}
	if v := strings.TrimSpace(sizes); len(v) >= 4 && strings.EqualFold(v[:4], "auto") && imgIsLazy(n) {
		if w := c.lazyWidth(n); w > 0 {
			return w
		}
	}
	var entries [][]cssValue
	var cur []cssValue
	for _, v := range cssParseComponents(sizes) {
		if v.isToken(tkComma) {
			entries = append(entries, cur)
			cur = nil
			continue
		}
		cur = append(cur, v)
	}
	entries = append(entries, cur)
	for _, e := range entries {
		e = cssTrimWS(e)
		if len(e) == 0 {
			continue
		}
		size, ok := c.sizesLength(&e[len(e)-1])
		if !ok {
			continue
		}
		cond := cssTrimWS(e[:len(e)-1])
		if len(cond) == 0 {
			return size
		}
		if c.cssMediaMatches(cssParseMediaList(cond)) {
			return size
		}
	}
	return vw
}

// sizesLength evaluates a <source-size-value>: a non-negative length
// (no percentages).
func (c *Context) sizesLength(v *cssValue) (float64, bool) {
	vw, vh := c.viewport()
	unit := func(u string, x float64) (float64, bool) {
		switch strings.ToLower(u) {
		case "px":
			return x, true
		case "em", "rem":
			return x * 16, true
		case "ex", "ch", "rex", "rch":
			return x * 8, true
		case "vw", "svw", "lvw", "dvw":
			return x * vw / 100, true
		case "vh", "svh", "lvh", "dvh":
			return x * vh / 100, true
		case "vmin", "svmin", "lvmin", "dvmin":
			return x * math.Min(vw, vh) / 100, true
		case "vmax", "svmax", "lvmax", "dvmax":
			return x * math.Max(vw, vh) / 100, true
		case "in":
			return x * 96, true
		case "cm":
			return x * 96 / 2.54, true
		case "mm":
			return x * 96 / 25.4, true
		case "q":
			return x * 96 / 101.6, true
		case "pt":
			return x * 4 / 3, true
		case "pc":
			return x * 16, true
		}
		return 0, false
	}
	switch {
	case v.isToken(tkNumber) && v.tok.num == 0:
		return 0, true
	case v.isToken(tkDimension):
		if v.tok.num < 0 {
			return 0, false
		}
		return unit(v.tok.value, v.tok.num)
	case v.fn:
		// calc(), min(100vw, 600px)...: percentages are invalid here
		cl, ok := cssParseCalc(v)
		if !ok {
			return 0, false
		}
		switch cl.kind() {
		case "length":
		case "number": // calc(0)
			return 0, cl.node == nil && cl.terms[""] == 0
		default:
			return 0, false
		}
		total, ok := cl.eval(func(x float64, u string) (float64, bool) { return unit(u, x) })
		if !ok {
			return 0, false
		}
		return math.Max(0, cssClampCalcPx(total)), true
	}
	return 0, false
}

// supportedImageType reports whether a <source type> names an image
// format browsers decode.
func supportedImageType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	switch t {
	case "", "image/png", "image/apng", "image/jpeg", "image/jpg", "image/pjpeg", "image/gif", "image/webp",
		"image/avif", "image/svg+xml", "image/bmp", "image/x-bmp", "image/x-icon", "image/vnd.microsoft.icon":
		return true
	}
	return false
}

// pickCandidate selects from a source set as Chrome does: the smallest
// density not below the display's, or in its place a denser one that is
// loaded already. It gives the image's density too.
func pickCandidate(set []imgCandidate, size, dpr float64, loaded func(string) bool) (u string, density float64, ok bool) {
	if len(set) == 0 {
		return "", 0, false
	}
	list := make([]imgCandidate, 0, len(set))
	for _, cand := range set {
		if cand.width > 0 {
			cand.density = math.MaxFloat32
			if size > 0 {
				cand.density = float64(cand.width) / size
			}
		}
		list = append(list, cand)
	}
	slices.SortStableFunc(list, func(a, b imgCandidate) int { return cmp.Compare(a.density, b.density) })
	// (the first of those with the same density counts)
	list = slices.CompactFunc(list, func(a, b imgCandidate) bool { return a.density == b.density })
	i := 0
	for i < len(list)-1 && list[i].density < dpr {
		i++
	}
	for j := len(list) - 1; j > i; j-- {
		if loaded(list[j].url) {
			i = j
			break
		}
	}
	return list[i].url, list[i].density, true
}

// imgSelectSource implements "select an image source" for an img: the URL
// of its image, and how many of its pixels make a CSS pixel.
func (c *Context) imgSelectSource(n *html.Node) (u string, density float64, ok bool) {
	if !imgUsesSrcset(n) {
		u = attr(n, "src")
		return u, 1, u != ""
	}
	dpr := c.page.profile().DevicePixelRatio
	if src := c.imgPictureSource(n); src != nil {
		return pickCandidate(parseSrcset(attr(src, "srcset")), c.sourceSize(src, n), dpr, c.imageAvailable)
	}
	set := parseSrcset(attr(n, "srcset"))
	if src := attr(n, "src"); src != "" {
		add := true
		for _, cand := range set {
			if cand.width > 0 || cand.density == 1 {
				add = false
				break
			}
		}
		if add {
			set = append(set, imgCandidate{url: src, density: 1})
		}
	}
	return pickCandidate(set, c.sourceSize(n, n), dpr, c.imageAvailable)
}

// imageAvailable reports whether the document has the image of a source,
// which it shows rather than load another.
func (c *Context) imageAvailable(src string) bool {
	if len(src) >= 5 && strings.EqualFold(src[:5], "data:") {
		return true
	}
	if len(c.imgLoads) == 0 && (c.ly == nil || len(c.ly.images) == 0) {
		return false
	}
	w := c.parseURLW(src)
	if w == nil {
		return false
	}
	us := w.String()
	if l := c.imgLoads[us].Value(); l != nil {
		return l.settled && l.ok
	}
	return c.ly != nil && c.ly.paintable(us) != nil
}

// imgPictureSource returns the <source> of img n's <picture> that "update
// the source set" selects: the first before n with a srcset, a matching
// media and a type that is supported; nil for none.
func (c *Context) imgPictureSource(n *html.Node) *html.Node {
	p := n.Parent
	if !isHTMLTag(p, "picture") {
		return nil
	}
	for ch := p.FirstChild; ch != nil && ch != n; ch = ch.NextSibling {
		if !isHTMLTag(ch, "source") || len(parseSrcset(attr(ch, "srcset"))) == 0 {
			continue
		}
		if m, ok := getAttr(ch, "media"); ok && !c.cssMediaTextMatches(m) {
			continue
		}
		if t, ok := getAttr(ch, "type"); ok && !supportedImageType(t) {
			continue
		}
		return ch
	}
	return nil
}

// imgDimensionSource returns the element whose width and height attributes
// size img n (HTML's dimension attribute source): the selected <source>
// of its <picture> when that has either, else n.
func (c *Context) imgDimensionSource(n *html.Node) *html.Node {
	if src := c.imgPictureSource(n); src != nil && (hasAttr(src, "width") || hasAttr(src, "height")) {
		return src
	}
	return n
}

// imgIsLazy reports whether img n loads when the viewport comes near.
func imgIsLazy(n *html.Node) bool {
	return strings.EqualFold(attr(n, "loading"), "lazy")
}

// imgDownloads reports whether image u is downloaded for the elements that
// show it.
func (c *Context) imgDownloads(u *url.URL) bool {
	return u.Scheme == "data" || c.page != nil && c.page.b != nil && c.page.b.opts.LoadImages
}

// updateImage runs "update the image data" for img n. A forced update
// (the img's own attributes changed) always starts a new request; an
// unforced one (a <picture> mutation, an insertion) only when the selected
// URL changes.
func (c *Context) updateImage(n *html.Node, force bool) {
	st := c.imgState(n)
	if doc := c.ownerDocument(n); doc != c.doc {
		// Wait until the element's node document is fully active (adopted
		// into this window's document).
		if !st.waiting {
			c.imgSupersede(st)
			st.waiting = true
		}
		return
	}
	if st.waiting || st.doc != c.doc {
		force = true
	}
	st.waiting, st.doc = false, c.doc
	sel, density, ok := c.imgSelectSource(n)
	if !ok {
		// Nothing selected: the request is broken, and an error fires when
		// a source was given at all.
		if !force && st.url == "" && st.broken && !st.pending {
			return
		}
		c.imgSupersede(st)
		st.url, st.broken, st.natural = "", true, imgNatural{}
		c.dropKeptImage(n)
		c.lyImageChanged(n)
		if hasAttr(n, "src") || imgUsesSrcset(n) {
			c.imgQueue(n, st.gen, false)
		}
		return
	}
	u := c.parseURLW(sel)
	if u == nil {
		c.imgSupersede(st)
		st.url, st.broken, st.natural = sel, true, imgNatural{}
		c.dropKeptImage(n)
		c.lyImageChanged(n)
		c.imgQueue(n, st.gen, false)
		return
	}
	us := u.String()
	if !force && us == st.url && (st.pending || !st.broken) {
		c.imgSetDensity(n, st, density)
		if st.deferred {
			c.watchLazyImage(n)
		}
		return
	}
	c.imgSupersede(st)
	c.keepImage(n, st, us)
	st.url, st.density, st.pending, st.broken = us, density, true, false
	if u.scheme == "blob" {
		entry, ok := c.localBlob(us)
		if ok {
			st.encoded, st.mime = entry.data, entry.typ
		}
		c.imgQueue(n, st.gen, ok)
		return
	}
	if pu, err := url.Parse(us); err == nil && c.imgDownloads(pu) {
		if c.imgWaits(n, st) {
			st.deferred = true
			c.watchLazyImage(n)
			return
		}
		c.imgFetch(n, st, pu)
		return
	}
	c.imgQueue(n, st.gen, true)
}

// imgWaits reports whether n's image is one to download only when the
// viewport comes near.
func (c *Context) imgWaits(n *html.Node, st *imgState) bool {
	return !st.near && imgIsLazy(n) && c.page != nil && c.page.b.opts.LoadImages
}

// imgSetDensity updates the size of n's image for another density.
func (c *Context) imgSetDensity(n *html.Node, st *imgState, density float64) {
	if density == st.density {
		return
	}
	st.density = density
	if st.natural != (imgNatural{}) {
		st.natural = st.imageNatural()
	}
	c.lyImageChanged(n)
}

// imgEnvironmentChanged reruns the selection of the imgs that depend on
// the viewport's size or the display's density, after either changed
// (HTML's "react to environment changes"). An image that stays the same
// loads no more, and neither does a broken one.
func (c *Context) imgEnvironmentChanged() {
	if c.hs == nil {
		return
	}
	for _, n := range slices.Clone(c.hs.imgs.all()) {
		st := c.hs.img.get(n)
		if st == nil || st.waiting || st.doc != c.doc || !isHTMLTag(n, "img") || !imgUsesSrcset(n) {
			continue
		}
		if sel, density, ok := c.imgSelectSource(n); ok {
			if u := c.parseURLW(sel); u != nil && u.String() == st.url {
				c.imgSetDensity(n, st, density)
				continue
			}
		}
		c.updateImage(n, false)
	}
}

// imgFetch downloads n's image and completes its request with it: an error
// status or a body that is no image fails it. An image that the document
// has is there at once, but for the event.
func (c *Context) imgFetch(n *html.Node, st *imgState, u *url.URL) {
	if c.page == nil {
		c.imgQueue(n, st.gen, false)
		return
	}
	l := c.imageLoadOf(u, n)
	if l == nil {
		l = c.startImageLoad(u, n)
	}
	delete(c.imgPreloads, preloadKey(u, n)) // (the element holds it now)
	c.noteFetched(u.String())
	st.load = l
	gen := st.gen
	if l.settled {
		st.take(l)
		c.imgComplete(n, st, true, l.w, l.h)
		c.queueTask(0, func() {
			if !c.disposed && st.gen == gen {
				c.fire(n, "load", false, false)
			}
		})
		return
	}
	delayed := !st.near && c.delayLoad() // (lazy images don't)
	l.then = append(l.then, func() {
		if delayed {
			defer c.undelayLoad()
		}
		if !c.disposed && st.gen == gen {
			if l.ok {
				st.take(l)
			}
			c.imgSettle(n, gen, l.ok, l.w, l.h)
		}
	})
}

func (st *imgState) take(l *imageLoad) {
	st.encoded, st.mime, st.tainted = l.res.body, l.res.headers.Get("Content-Type"), l.tainted
}

// imgSupersede abandons the current request: its queued task is ignored
// and pending decode() promises reject.
func (c *Context) imgSupersede(st *imgState) {
	st.gen++
	st.pending, st.deferred = false, false
	st.load, st.encoded, st.mime, st.tainted = nil, nil, "", false
	c.imgSettleDecodes(st, false)
}

func (c *Context) imgSettleDecodes(st *imgState, ok bool) {
	ds := st.decodes
	st.decodes = nil
	for _, d := range ds {
		if ok {
			d.resolve(js.Undefined)
		} else {
			d.reject(c.domExceptionValue("EncodingError", "The source image cannot be decoded."))
		}
	}
}

// imgQueue queues the task that completes request gen of n, firing load
// (ok) or error. The document's load event waits for it.
func (c *Context) imgQueue(n *html.Node, gen int, ok bool) {
	delayed := c.delayLoad()
	c.queueTask(0, func() {
		if delayed {
			defer c.undelayLoad()
		}
		if !c.disposed {
			w, h := 0, 0
			if st := c.hstate().img.get(n); ok && st != nil && st.gen == gen && st.encoded != nil {
				w, h, ok = imageSize(st.encoded, st.mime)
			}
			c.imgSettle(n, gen, ok, w, h)
		}
	})
}

// imgSettle completes request gen of n, unless a newer one replaced it.
func (c *Context) imgSettle(n *html.Node, gen int, ok bool, w, h int) {
	st := c.hstate().img.get(n)
	if st == nil || st.gen != gen {
		return
	}
	c.imgComplete(n, st, ok, w, h)
	typ := "error"
	if ok {
		typ = "load"
	}
	c.fire(n, typ, false, false)
}

func (c *Context) imgComplete(n *html.Node, st *imgState, ok bool, w, h int) {
	st.pending = false
	st.broken = !ok
	st.w, st.h = w, h
	st.natural = st.imageNatural()
	if !ok {
		c.dropKeptImage(n)
	}
	c.lyImageChanged(n)
	c.imgSettleDecodes(st, ok)
}

var (
	svgSizeAttr    = regexp.MustCompile(`(?i)\s(width|height)\s*=\s*["']\s*([0-9.]+)\s*(px)?\s*["']`)
	svgViewBoxAttr = regexp.MustCompile(`(?i)\sviewBox\s*=\s*["']([^"']*)["']`)
)

// svgNaturalSize reads the natural width and height (0: none) and aspect
// ratio of an SVG image from the attributes of its root: its width and
// height, else its viewBox gives the ratio alone (css-images-3 §5.2,
// as in Chrome). ok is false for data that is no SVG.
func svgNaturalSize(data []byte, raw string) (w, h, ratio float64, ok bool) {
	head := data
	if len(head) > 4096 {
		head = head[:4096]
	}
	i := bytes.Index(head, []byte("<svg"))
	if i < 0 {
		return 0, 0, 0, false
	}
	tag := head[i:]
	if j := bytes.IndexByte(tag, '>'); j >= 0 {
		tag = tag[:j]
	}
	for _, m := range svgSizeAttr.FindAllSubmatch(tag, -1) {
		if v, err := strconv.ParseFloat(string(m[2]), 64); err == nil {
			if strings.EqualFold(string(m[1]), "width") {
				w = v
			} else {
				h = v
			}
		}
	}
	if w > 0 && h > 0 {
		return w, h, w / h, true
	}
	// A selected view can supply a different aspect ratio. Only these
	// images need more than the header to determine their size.
	if frag := imageFragment(raw); frag != "" {
		if svg := parseSVGImage(data, frag); svg != nil {
			w, h, ratio = svg.NaturalSize()
			return w, h, ratio, true
		}
	}
	if m := svgViewBoxAttr.FindSubmatch(tag); m != nil {
		if f := strings.Fields(strings.ReplaceAll(string(m[1]), ",", " ")); len(f) == 4 {
			vw, _ := strconv.ParseFloat(f[2], 64)
			vh, _ := strconv.ParseFloat(f[3], 64)
			if vw > 0 && vh > 0 {
				ratio = vw / vh
			}
		}
	}
	return w, h, ratio, true
}

// svgDefaultSize supplies missing dimensions for naturalWidth and
// naturalHeight using the default object size of 300 by 150 CSS pixels.
func svgDefaultSize(w, h, ratio float64) (float64, float64) {
	switch {
	case w > 0 && h > 0:
		return w, h
	case w > 0 && ratio > 0:
		return w, w / ratio
	case h > 0 && ratio > 0:
		return h * ratio, h
	case w > 0:
		return w, 150
	case h > 0:
		return 300, h
	case ratio > 0:
		return min(300, 150*ratio), min(150, 300/ratio)
	default:
		return 300, 150
	}
}

// imageSize reads the natural size of an image from its header. It fails
// for a body that is no image.
func imageSize(b []byte, contentType string) (int, int, bool) {
	be16 := func(i int) int { return int(binary.BigEndian.Uint16(b[i:])) }
	le16 := func(i int) int { return int(binary.LittleEndian.Uint16(b[i:])) }
	le24 := func(i int) int { return int(b[i]) | int(b[i+1])<<8 | int(b[i+2])<<16 }
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		if len(b) < 24 || string(b[12:16]) != "IHDR" {
			return 0, 0, false
		}
		return int(binary.BigEndian.Uint32(b[16:])), int(binary.BigEndian.Uint32(b[20:])), true
	case ico.IsIcon(b):
		cfg, err := ico.DecodeConfig(b)
		return cfg.Width, cfg.Height, err == nil
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		if len(b) < 10 {
			return 0, 0, false
		}
		return le16(6), le16(8), true
	case bytes.HasPrefix(b, []byte{0xff, 0xd8}):
		for i := 2; i+9 < len(b); {
			if b[i] != 0xff {
				return 0, 0, false
			}
			m := b[i+1]
			switch {
			case m == 0xff:
				i++
				continue
			case m == 0x01 || m >= 0xd0 && m <= 0xd9:
				i += 2
				continue
			case m >= 0xc0 && m <= 0xcf && m != 0xc4 && m != 0xc8 && m != 0xcc:
				return be16(i + 7), be16(i + 5), true
			}
			i += 2 + be16(i+2)
		}
		return 0, 0, false
	case len(b) >= 30 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		switch string(b[12:16]) {
		case "VP8 ":
			return le16(26) & 0x3fff, le16(28) & 0x3fff, true
		case "VP8L":
			return 1 + (int(b[21]) | int(b[22]&0x3f)<<8), 1 + (int(b[22]>>6) | int(b[23])<<2 | int(b[24]&0xf)<<10), true
		case "VP8X":
			return 1 + le24(24), 1 + le24(27), true
		}
		return 0, 0, true
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		// AVIF: the image spatial extents in the item properties
		return isobmffImageSize(b)
	case len(b) >= 26 && string(b[:2]) == "BM":
		w, h := int32(binary.LittleEndian.Uint32(b[18:])), int32(binary.LittleEndian.Uint32(b[22:]))
		if h < 0 {
			h = -h
		}
		return int(w), int(h), true
	}
	head := b
	if len(head) > 4096 {
		head = head[:4096]
	}
	ct := strings.ToLower(contentType)
	if i := bytes.Index(head, []byte("<svg")); i >= 0 || strings.Contains(ct, "svg") {
		// An SVG: its width and height, or 300x150 like a replaced
		// element without a size of its own.
		w, h := 300, 150
		if i >= 0 {
			tag := head[i:]
			if j := bytes.IndexByte(tag, '>'); j >= 0 {
				tag = tag[:j]
			}
			for _, m := range svgSizeAttr.FindAllSubmatch(tag, -1) {
				if v, err := strconv.ParseFloat(string(m[2]), 64); err == nil {
					if strings.EqualFold(string(m[1]), "width") {
						w = int(v)
					} else {
						h = int(v)
					}
				}
			}
		}
		return w, h, true
	}
	return 0, 0, false
}

// isobmffImageSize reads the size of an AVIF or HEIF image (ISO/IEC
// 23008-12): the largest "ispe" property in meta/iprp/ipco, which is the
// primary image's (a grid's, past its tiles and thumbnails), turned by an
// "irot" of 90 or 270 degrees.
func isobmffImageSize(b []byte) (w, h int, ok bool) {
	rot := false
	var walk func(b []byte, depth int)
	walk = func(b []byte, depth int) {
		for len(b) >= 8 && depth < 6 {
			size := int64(binary.BigEndian.Uint32(b))
			typ := string(b[4:8])
			hdr := int64(8)
			switch size {
			case 0:
				size = int64(len(b))
			case 1:
				if len(b) < 16 {
					return
				}
				size, hdr = int64(binary.BigEndian.Uint64(b[8:])), 16
			}
			if size < hdr || size > int64(len(b)) {
				return
			}
			body := b[hdr:size]
			switch typ {
			case "meta":
				if len(body) >= 4 {
					walk(body[4:], depth+1) // a full box
				}
			case "iprp", "ipco":
				walk(body, depth+1)
			case "ispe":
				if len(body) >= 12 {
					iw, ih := int(binary.BigEndian.Uint32(body[4:])), int(binary.BigEndian.Uint32(body[8:]))
					if iw*ih > w*h {
						w, h, ok = iw, ih, true
					}
				}
			case "irot":
				if len(body) >= 1 && body[0]&3%2 == 1 {
					rot = true
				}
			}
			b = b[size:]
		}
	}
	walk(b, 0)
	if rot {
		w, h = h, w
	}
	return w, h, ok && w > 0 && h > 0
}

// imgMutation runs the image steps for a DOM change (html_steps.go).
func (c *Context) imgMutation(rec *mutationRecord) {
	switch rec.typ {
	case "attributes":
		t := rec.target
		if t == nil || t.Type != html.ElementNode || t.Namespace != "" {
			return
		}
		switch t.Data {
		case "img":
			switch rec.attrName {
			case "src", "srcset", "sizes", "crossorigin", "referrerpolicy":
				c.updateImage(t, true)
			case "loading":
				if st := c.hstate().img.get(t); st != nil && st.deferred && !imgIsLazy(t) {
					c.startLazyImage(t, st)
				}
			}
		case "input":
			if rec.attrName == "src" || rec.attrName == "type" {
				c.updateInputImage(t)
			}
		case "source":
			switch rec.attrName {
			case "srcset", "sizes", "media", "type", "width", "height":
				if isHTMLTag(t.Parent, "picture") {
					c.updatePictureImages(t.Parent, t)
				}
			}
		}
	case "childList":
		t := rec.target
		if isHTMLTag(t, "picture") {
			for _, l := range [][]*html.Node{rec.added, rec.removed} {
				for _, m := range l {
					if isHTMLTag(m, "source") {
						c.updatePictureImages(t, nil)
						break
					}
				}
			}
			for _, m := range rec.removed {
				if isHTMLTag(m, "img") && c.hstate().img.get(m) != nil {
					c.updateImage(m, false)
				}
			}
		}
		if len(rec.added) > 0 {
			c.imgInserted(t, rec.added)
		}
	}
}

// updatePictureImages reruns the selection of the imgs of a <picture>
// (those after source, when given).
func (c *Context) updatePictureImages(p, source *html.Node) {
	seen := source == nil
	for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch == source {
			seen = true
			continue
		}
		if seen && isHTMLTag(ch, "img") {
			c.updateImage(ch, false)
		}
	}
}

// imgInserted handles the imgs of subtrees inserted into parent, when it
// is connected (images of detached trees aren't requested, so building one
// costs no walk). An img seen for the first time starts its request; a
// known one reruns its selection, which an adoption or a new <picture>
// parent may change.
func (c *Context) imgInserted(parent *html.Node, added []*html.Node) {
	need := false
	for _, m := range added {
		// The parser inserts elements before their children: a childless
		// element other than an img needs no walk.
		if m.Type == html.ElementNode && (m.FirstChild != nil || isHTMLTag(m, "img") || isImageInput(m)) {
			need = true
			break
		}
	}
	if !need || !c.isConnected(parent) {
		return
	}
	hs := c.hstate()
	var stack []*html.Node
	for i := len(added) - 1; i >= 0; i-- {
		if added[i].Type == html.ElementNode {
			stack = append(stack, added[i])
		}
	}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.Namespace == "" && n.Data == "img" {
			if hs.img.get(n) != nil {
				c.updateImage(n, false)
			} else if hasAttr(n, "src") || imgUsesSrcset(n) {
				// a <picture>'s img may take its source from the <source>s
				c.updateImage(n, true)
			}
		} else if isImageInput(n) {
			if hs.img.get(n) != nil {
				c.updateImage(n, false)
			} else if hasAttr(n, "src") {
				c.updateImage(n, true)
			}
		}
		for ch := n.LastChild; ch != nil; ch = ch.PrevSibling {
			if ch.Type == html.ElementNode {
				stack = append(stack, ch)
			}
		}
	}
}

// installHTMLImage defines the request-dependent members of
// HTMLImageElement.
func (c *Context) installHTMLImage(img *class) {
	vm := c.realm()
	state := func(this js.Value) (*html.Node, *imgState) {
		n := c.thisElement(this)
		return n, c.hstate().img.get(n)
	}
	img.getter("currentSrc", func(this js.Value) (js.Value, error) {
		if _, st := state(this); st != nil && !st.deferred {
			return js.Str(st.url), nil
		}
		return js.Str(""), nil
	})
	img.getter("complete", func(this js.Value) (js.Value, error) {
		n, st := state(this)
		src, hasSrc := getAttr(n, "src")
		hasSrcset := hasAttr(n, "srcset")
		switch {
		case !hasSrc && !hasSrcset, !hasSrcset && src == "":
			return js.Bool(true), nil
		case st == nil:
			return js.Bool(true), nil // never requested (a detached parse)
		}
		return js.Bool(!st.pending), nil
	})
	img.getter("naturalWidth", func(this js.Value) (js.Value, error) {
		if _, st := state(this); st != nil {
			return js.Int(int64(math.Round(st.natural.w))), nil
		}
		return js.Int(0), nil
	})
	img.getter("naturalHeight", func(this js.Value) (js.Value, error) {
		if _, st := state(this); st != nil {
			return js.Int(int64(math.Round(st.natural.h))), nil
		}
		return js.Int(0), nil
	})
	// width/height: the size it is rendered at, else the attribute, else
	// the natural size.
	for _, d := range []struct {
		name     string
		rendered func(layout.Rect) float64
		natural  func(*imgState) float64
	}{{"width", func(r layout.Rect) float64 { return r.W }, func(st *imgState) float64 { return st.natural.w }},
		{"height", func(r layout.Rect) float64 { return r.H }, func(st *imgState) float64 { return st.natural.h }}} {
		d := d
		img.accessor(d.name, func(this js.Value) (js.Value, error) {
			n, st := state(this)
			if b := c.lyBox(n); b != nil {
				return js.Int(int64(math.Round(d.rendered(b.ContentBox()) / c.zoomOf(n)))), nil
			}
			if v, ok := parseHTMLNonNegInt(attr(n, d.name)); ok && v <= math.MaxInt32 {
				return js.Int(v), nil
			}
			if st != nil {
				return js.Int(int64(math.Round(d.natural(st)))), nil
			}
			return js.Int(0), nil
		}, func(this js.Value, v js.Value) error {
			u := toUint32(v)
			if u > math.MaxInt32 {
				u = 0
			}
			c.setAttribute(c.thisElement(this), d.name, strconv.FormatUint(uint64(u), 10))
			return nil
		})
	}
	img.method("decode", func(call *js.Call) (js.Value, error) {
		n, st := state(call.This())
		p, resolve, reject := vm.NewPromise()
		fail := func() {
			reject(c.domExceptionValue("EncodingError", "The source image cannot be decoded."))
		}
		switch {
		case c.ownerDocument(n) != c.doc, st == nil, st.waiting:
			fail()
		case st.pending:
			st.decodes = append(st.decodes, imgDecode{resolve: resolve, reject: reject})
		case st.broken:
			fail()
		default:
			resolve(js.Undefined)
		}
		return p.Value(), nil
	})
}
