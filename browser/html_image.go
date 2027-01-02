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
	near     bool    // released from lazy loading for this source
	delaying bool    // this request delays the document while downloading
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

func isObjectElement(n *html.Node) bool {
	return isHTMLTag(n, "object") || isHTMLTag(n, "embed")
}

// PDF plug-ins have their own browsing context. Other object and embed
// sources use the image loader, including its load delay and cancellation,
// so their requests are observable even before the document is painted.
func objectImageSource(n *html.Node) string {
	if pdfSource(n) != "" {
		return ""
	}
	if n.Data == "object" {
		return strings.TrimSpace(attr(n, "data"))
	}
	return strings.TrimSpace(attr(n, "src"))
}

func (c *Context) updateObjectImage(n *html.Node, changed bool) {
	if c.page == nil || !c.page.b.opts.LoadImages || !c.isConnected(n) {
		return
	}
	if objectImageSource(n) == "" {
		c.dropObjectImage(n)
		return
	}
	hs := c.hstate()
	if hs.objectImages == nil {
		hs.objectImages = make(map[*html.Node]bool)
	}
	hs.objectImages[n] = true
	c.updateImage(n, changed)
}

// Unlike img, a detached object no longer delays its document's load.
func (c *Context) dropObjectImage(n *html.Node) {
	hs := c.hstate()
	delete(hs.objectImages, n)
	if st := hs.img.get(n); st != nil {
		c.imgSupersede(st)
		// Keep the generation across removal and reinsertion. A queued
		// completion of the old request must not settle the new one.
		*st = imgState{gen: st.gen}
		c.dropKeptImage(n)
		c.lyImageChanged(n)
	}
}

// imgUsesSrcset reports whether an img "uses srcset or picture".
func imgUsesSrcset(n *html.Node) bool {
	return hasAttr(n, "srcset") || isHTMLTag(n.Parent, "picture")
}

// imgCandidate is one image source of a source set.
type imgCandidate struct {
	url           string
	density       float64 // 0 when given by width
	width, height int
}

// parseSrcset implements HTML's "parse a srcset attribute". Descriptors
// are slices of the original attribute. No valid candidate has more than
// two, so we only need to remember whether there was a third.
func parseSrcset(s string, out []imgCandidate) []imgCandidate {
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
		var descs [3]string
		count := 0
		if strings.HasSuffix(u, ",") {
			u = strings.TrimRight(u, ",")
		} else {
			for i < n {
				if isWS(s[i]) {
					i++
					continue
				}
				if s[i] == ',' {
					i++
					break
				}
				start, parens := i, false
				for i < n {
					ch := s[i]
					if !parens && (isWS(ch) || ch == ',') {
						break
					}
					if ch == '(' || ch == ')' {
						parens = ch == '('
					}
					i++
				}
				if count < len(descs) {
					descs[count] = s[start:i]
					count++
				}
			}
		}
		if cand, ok := srcsetDescriptors(u, descs[:count]); ok {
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
			cand.height, hasH = v, true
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

// A two-dimensional source size gives the box to contain or cover. The
// effective width may differ per candidate when their aspect ratios vary.
type imageSourceSize struct {
	width, height, ratio float64
	fit                  string
}

func (box imageSourceSize) effectiveWidth(c imgCandidate) float64 {
	if box.fit == "" {
		return box.width
	}
	ratio := box.ratio
	if c.height > 0 {
		ratio = float64(c.width) / float64(c.height)
	}
	if ratio == 0 {
		return box.width
	}
	if strings.EqualFold(box.fit, "contain") {
		return min(box.width, box.height*ratio)
	}
	return max(box.width, box.height*ratio)
}

// sourceSize picks the first valid sizes entry whose media condition
// matches, else 100vw. For a preload n and dimensions are both nil.
func (c *Context) sourceSize(sizes string, n, dimensions *html.Node) imageSourceSize {
	vw, _ := c.viewport()
	if sizes == "" {
		return imageSourceSize{width: vw}
	}
	if v := strings.TrimSpace(sizes); len(v) >= 4 && strings.EqualFold(v[:4], "auto") && n != nil && imgIsLazy(n) {
		if w := c.lazyWidth(n); w > 0 {
			return imageSourceSize{width: w}
		}
	}
	for _, e := range cssSplitCommas(cssParseComponents(sizes)) {
		e = cssTrimWS(e)
		if len(e) == 0 {
			continue
		}
		last, ok := c.sizesLength(&e[len(e)-1])
		if !ok {
			continue
		}
		size := imageSourceSize{width: last}
		cond := cssTrimWS(e[:len(e)-1])
		if len(cond) >= 2 {
			rest := cssTrimWS(cond[:len(cond)-1])
			if len(rest) > 0 && (rest[len(rest)-1].isIdent("contain") || rest[len(rest)-1].isIdent("cover")) {
				w, valid := c.sizesLength(&cond[len(cond)-1])
				if !valid {
					continue
				}
				size.width, size.height, size.fit = w, last, rest[len(rest)-1].tok.value
				cond = cssTrimWS(rest[:len(rest)-1])
				if dimensions != nil {
					w, _ := parseHTMLNonNegInt(attr(dimensions, "width"))
					h, _ := parseHTMLNonNegInt(attr(dimensions, "height"))
					if w > 0 && h > 0 {
						size.ratio = float64(w) / float64(h)
					}
				}
			}
		}
		if len(cond) == 0 || c.cssMediaMatches(cssParseMediaList(cond)) {
			return size
		}
	}
	return imageSourceSize{width: vw}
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
func pickCandidate(set []imgCandidate, box imageSourceSize, dpr float64, loaded func(string) bool) (u string, density float64, ok bool) {
	if len(set) == 0 {
		return "", 0, false
	}
	// The caller gives us the freshly parsed set to sort in place.
	for i := range set {
		cand := &set[i]
		if cand.width > 0 {
			cand.density = math.MaxFloat32
			if size := box.effectiveWidth(*cand); size > 0 {
				cand.density = float64(cand.width) / size
			}
		}
	}
	slices.SortStableFunc(set, func(a, b imgCandidate) int { return cmp.Compare(a.density, b.density) })
	// (the first of those with the same density counts)
	list := slices.CompactFunc(set, func(a, b imgCandidate) bool { return a.density == b.density })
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
	if isObjectElement(n) {
		u = objectImageSource(n)
		return u, 1, u != ""
	}
	if n.Namespace == "svg" && n.Data == "image" {
		href := svgHrefOf(n)
		return href, 1, href != "" && href[0] != '#'
	}
	if !imgUsesSrcset(n) {
		u = attr(n, "src")
		return u, 1, u != ""
	}
	var scratch [8]imgCandidate
	if src, set := c.pictureCandidates(n, scratch[:0]); src != nil {
		return c.imgCandidate("", set, attr(src, "sizes"), n, dimensionSource(n, src))
	}
	return c.imgCandidate(attr(n, "src"), parseSrcset(attr(n, "srcset"), scratch[:0]), attr(n, "sizes"), n, n)
}

// imgCandidate selects the same resource for an image and its preload.
// A width descriptor or an explicit 1x replaces the fallback source.
func (c *Context) imgCandidate(src string, set []imgCandidate, sizes string, n, dimensions *html.Node) (string, float64, bool) {
	if len(set) == 0 {
		return src, 1, src != ""
	}
	add := src != ""
	var box imageSourceSize
	for _, cand := range set {
		if cand.width > 0 {
			box = c.sourceSize(sizes, n, dimensions)
			add = false
			break
		}
		if cand.density == 1 {
			add = false
		}
	}
	if add {
		set = append(set, imgCandidate{url: src, density: 1})
	}
	return pickCandidate(set, box, c.page.profile().DevicePixelRatio, c.imageAvailable)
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

// pictureCandidates returns the selected source and the candidates that
// made it eligible. Check media and type before parsing the list.
func (c *Context) pictureCandidates(n *html.Node, scratch []imgCandidate) (*html.Node, []imgCandidate) {
	if !isHTMLTag(n.Parent, "picture") {
		return nil, nil
	}
	for ch := n.Parent.FirstChild; ch != nil && ch != n; ch = ch.NextSibling {
		if !isHTMLTag(ch, "source") || !supportedImageType(attr(ch, "type")) {
			continue
		}
		if m, ok := getAttr(ch, "media"); ok && !c.cssMediaTextMatches(m) {
			continue
		}
		if set := parseSrcset(attr(ch, "srcset"), scratch); len(set) > 0 {
			return ch, set
		}
	}
	return nil, nil
}

func dimensionSource(n, src *html.Node) *html.Node {
	if src != nil && (hasAttr(src, "width") || hasAttr(src, "height")) {
		return src
	}
	return n
}

// imgDimensionSource returns the element whose width and height attributes
// size img n (HTML's dimension attribute source).
func (c *Context) imgDimensionSource(n *html.Node) *html.Node {
	var scratch [8]imgCandidate
	src, _ := c.pictureCandidates(n, scratch[:0])
	return dimensionSource(n, src)
}

// imgIsLazy reports whether img n loads when the viewport comes near.
func imgIsLazy(n *html.Node) bool {
	return strings.EqualFold(attr(n, "loading"), "lazy")
}

// imgDownloads reports whether image u is downloaded for the elements that
// show it.
func (c *Context) imgDownloads(u *url.URL) bool {
	return u.Scheme == "data" || u.Scheme == officeImages || c.page != nil && c.page.b != nil && c.page.b.opts.LoadImages
}

// updateImage runs "update the image data" for img n. A forced update
// (the img's own attributes changed) always starts a new request; an
// unforced one (a <picture> mutation, an insertion) only when the selected
// URL changes.
func (c *Context) updateImage(n *html.Node, attrChanged bool) {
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
	force := attrChanged || st.waiting || st.doc != c.doc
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
			c.watchLazyLoad(n)
		}
		return
	}
	c.imgSupersede(st)
	c.keepImage(n, st, us)
	st.url, st.density, st.pending, st.broken = us, density, true, false
	// Keep an already visible slide responsive during a source swap.
	// If it has since scrolled away, let the new source wait again.
	if st.near && attrChanged {
		st.near = imgIsLazy(n) && c.imageInLastViewport(n)
	}
	if pu, err := url.Parse(us); err == nil && (u.scheme == "blob" || c.imgDownloads(pu) || c.imageView != nil && n == c.imageView.img) {
		c.imgFetch(n, st, pu, attrChanged)
		return
	}
	c.imgQueue(n, st.gen, true)
}

// imgWaits reports whether n's image is one to download only when the
// viewport comes near.
func (c *Context) imgWaits(n *html.Node, st *imgState) bool {
	return !st.near && imgIsLazy(n) && !isObjectElement(n) && c.page != nil && c.page.b.opts.LoadImages && !c.page.scriptsOff() && !c.sandboxed(sandboxScripts)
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

// imgFetch uses the response body to determine whether n has an image,
// even for a non-success HTTP status. An image that the document
// has is there at once, but for the event.
func (c *Context) imgFetch(n *html.Node, st *imgState, u *url.URL, attrChanged bool) {
	// Reuse only a complete image that matches the request. A pending
	// download alone does not make an offscreen image available.
	l := c.imageLoadOf(u, n)
	lazy := c.imgWaits(n, st)
	if l == nil || !l.settled || !l.ok {
		if lazy {
			st.deferred = true
			c.watchLazyLoad(n)
			return
		}
		// A script can set loading immediately after src or srcset.
		// Await a stable state before starting an uncached download.
		if attrChanged && c.realmIfMade != nil && isHTMLTag(n, "img") && u.Scheme != "blob" {
			gen := st.gen
			c.queueMicrotask(func() {
				if c.disposed || st.gen != gen {
					return
				}
				if c.ownerDocument(n) != c.doc {
					c.updateImage(n, false)
					return
				}
				c.imgFetch(n, st, u, false)
			})
			return
		}
	}
	if u.Scheme == "blob" && (l == nil || c.imageView == nil) {
		entry, ok := c.localBlob(st.url)
		if ok {
			st.encoded, st.mime = entry.data, entry.typ
		}
		c.imgQueue(n, st.gen, ok)
		return
	}
	if c.page == nil {
		c.imgQueue(n, st.gen, false)
		return
	}
	if l == nil {
		l = c.startImageLoad(u, n)
	}
	delete(c.imgPreloads, preloadKey(u, n)) // (the element holds it now)
	c.noteFetched(u.String())
	st.load = l
	gen := st.gen
	if l.settled {
		if !l.ok {
			c.imgQueue(n, gen, false)
			return
		}
		st.take(l)
		c.imgComplete(n, st, true, l.w, l.h)
		// The pixels are already available, but an eager image still
		// delays the document through delivery of its load event.
		delayed := !lazy && !st.near && c.delayLoad()
		c.queueTask(0, func() {
			if delayed {
				defer c.undelayLoad()
			}
			if !c.disposed && st.gen == gen {
				c.fire(n, "load", false, false)
			}
		})
		return
	}
	st.delaying = !st.near && c.delayLoad()
	l.then = append(l.then, func() {
		if st.gen != gen {
			return // superseded, including its load delay
		}
		if st.delaying {
			st.delaying = false
			defer c.undelayLoad()
		}
		if !c.disposed {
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
	// Only release this element's delay. Other elements can still be
	// waiting for the same download.
	if st.delaying {
		st.delaying = false
		c.undelayLoad()
	}
	st.gen++
	st.pending, st.deferred = false, false
	st.load, st.encoded, st.mime, st.tainted = nil, nil, "", false
	c.imgSettleDecodes(st, false)
}

func (c *Context) imgSettleDecodes(st *imgState, ok bool) {
	ds := st.decodes
	if len(ds) == 0 {
		return
	}
	st.decodes = nil
	c.queueTask(0, func() {
		for _, d := range ds {
			if ok {
				d.resolve(js.Undefined)
			} else {
				d.reject(c.domExceptionValue("EncodingError", "The source image cannot be decoded."))
			}
		}
	})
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

// A poster delays the window's load event, but never dispatches an
// image load event on the video. The painter shares this download.
type posterLoad struct {
	load     *imageLoad
	delaying bool
}

func (c *Context) updatePoster(n *html.Node) {
	hs := c.hstate()
	prev := hs.posters.get(n)
	if prev != nil {
		hs.posters.del(n)
		if prev.delaying {
			prev.delaying = false
			defer c.undelayLoad()
		}
	}
	src := strings.TrimSpace(attr(n, "poster"))
	if src == "" || imgIsLazy(n) || !c.isConnected(n) {
		return
	}
	u := c.specImageURL(src, nil)
	if u == nil || !c.imgDownloads(u) {
		return
	}
	l := c.imgPreload(u, n)
	delete(c.imgPreloads, preloadKey(u, n))
	c.noteFetched(u.String())
	p := &posterLoad{load: l}
	hs.posters.set(n, p)
	if !l.settled && c.delayLoad() {
		p.delaying = true
		l.then = append(l.then, func() {
			if p.delaying {
				p.delaying = false
				c.undelayLoad()
			}
		})
	}
}

// imgMutation runs the image steps for a DOM change (html_steps.go).
func (c *Context) imgMutation(rec *mutationRecord) {
	switch rec.typ {
	case "attributes":
		t := rec.target
		if t == nil || t.Type != html.ElementNode {
			return
		}
		if t.Namespace != "" {
			if t.Namespace == "svg" && t.Data == "image" && (rec.attrName == "href" || rec.attrName == "crossorigin") && c.isConnected(t) {
				c.updateImage(t, true)
			}
			return
		}
		switch t.Data {
		case "video":
			if rec.attrName == "poster" || rec.attrName == "loading" && hasAttr(t, "poster") {
				c.updatePoster(t)
			}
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
		case "object", "embed":
			if rec.attrName == "type" || t.Data == "object" && rec.attrName == "data" || t.Data == "embed" && rec.attrName == "src" {
				c.updateObjectImage(t, true)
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
		if len(rec.removed) > 0 && c.hs != nil {
			for n := range c.hs.objectImages {
				if !c.isConnected(n) {
					c.dropObjectImage(n)
				}
			}
		}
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

// imgAdopted updates images moved by document.adoptNode. These can
// become active without an insertion, even inside a detached picture.
func (c *Context) imgAdopted(n *html.Node) {
	update := func(m *html.Node) bool {
		if isHTMLTag(m, "img") && (hasAttr(m, "src") || imgUsesSrcset(m) || c.hs != nil && c.hs.img.get(m) != nil) {
			c.updateImage(m, false)
		}
		return true
	}
	update(n)
	walkDescendants(n, update)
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
		if m.Type == html.ElementNode && (m.FirstChild != nil || isHTMLTag(m, "img") || isImageInput(m) || isObjectElement(m) ||
			m.Namespace == "svg" && m.Data == "image" || isHTMLTag(m, "video") && hasAttr(m, "poster")) {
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
			if hs.img.get(n) != nil || hasAttr(n, "src") || imgUsesSrcset(n) {
				// a <picture>'s img may take its source from the <source>s
				c.updateImage(n, false)
			}
		} else if n.Namespace == "svg" && n.Data == "image" {
			c.updateImage(n, false)
		} else if isHTMLTag(n, "video") && hasAttr(n, "poster") {
			c.updatePoster(n)
		} else if isObjectElement(n) {
			c.updateObjectImage(n, false)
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
		var gen int
		var loaded *imageLoad
		if st != nil {
			gen = st.gen
			if !st.pending && !st.broken {
				loaded = st.load
			}
		}
		// Source selection runs in a microtask too. Check the document
		// there, then settle a successful decode from a task.
		c.queueMicrotask(func() {
			// Reassigning the same available image queues another load
			// event but leaves the pixels of this decode unchanged.
			switch {
			case c.ownerDocument(n) != c.doc, st == nil, st.waiting, st.broken,
				st.gen != gen && (loaded == nil || loaded != st.load):
				reject(c.domExceptionValue("EncodingError", "The source image cannot be decoded."))
			case st.pending:
				st.decodes = append(st.decodes, imgDecode{resolve: resolve, reject: reject})
			default:
				c.queueTask(0, func() { resolve(js.Undefined) })
			}
		})
		return p.Value(), nil
	})
}
