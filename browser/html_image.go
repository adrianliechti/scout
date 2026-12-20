package browser

// The img element's image request model (HTML "update the image data"):
// source selection from src, srcset, sizes and <picture> sources; the
// current request's URL (currentSrc), completeness and natural size;
// load/error events and decode(). Images are fetched only with the
// LoadImages option (data: and local blob: URLs need no network);
// otherwise a request completes with load as soon as its task runs, with no
// natural size. The natural size comes from the encoded image's header.

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/internal/codec/ico"
	"github.com/adrianliechti/scout/js"
)

// imgState is an img element's current image request.
type imgState struct {
	url        string // current request's URL (currentSrc)
	gen        int    // bumped by every new request; stale tasks compare it
	pending    bool   // a request is in flight
	broken     bool   // the last request failed or selected nothing
	waiting    bool   // the node document is not fully active
	doc        *html.Node
	natW, natH int
	encoded    []byte // current image data, also available after its blob URL is revoked
	mime       string
	decodes    []imgDecode // pending decode() promises
}

type imgDecode struct {
	resolve, reject func(js.Value)
}

func (c *Context) imgState(n *html.Node) *imgState {
	hs := c.hstate()
	if hs.img == nil {
		hs.img = map[*html.Node]*imgState{}
	}
	st := hs.img[n]
	if st == nil {
		st = &imgState{}
		hs.img[n] = st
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

// sourceSize implements "parse a sizes attribute": the size of the first
// entry whose media condition matches, else 100vw.
func (c *Context) sourceSize(sizes string, has bool) float64 {
	vw, _ := c.viewport()
	if !has {
		return vw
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

// pickCandidate selects from a source set for a device pixel ratio of 1:
// the smallest density not below 1, else the largest.
func pickCandidate(set []imgCandidate, size float64) (string, bool) {
	best, bestD := -1, 0.0
	over := false
	for i, cand := range set {
		d := cand.density
		if cand.width > 0 {
			if size <= 0 {
				d = math.Inf(1)
			} else {
				d = float64(cand.width) / size
			}
		}
		switch {
		case best < 0:
		case d >= 1 && (!over || d < bestD):
		case !over && d > bestD:
		default:
			continue
		}
		best, bestD, over = i, d, d >= 1
	}
	if best < 0 {
		return "", false
	}
	return set[best].url, true
}

// imgSelectSource implements "select an image source" for an img that
// uses srcset or picture.
func (c *Context) imgSelectSource(n *html.Node) (string, bool) {
	return c.imgSelectSourceOf(n, supportedImageType)
}

// imgPaintFallback returns, for an img whose selected source is an AVIF
// image, the alternative to paint if its coding tools are unsupported.
// Select again without AVIF sources ("" when there is no alternative).
func (c *Context) imgPaintFallback(n *html.Node) string {
	if !isHTMLTag(n.Parent, "picture") {
		return ""
	}
	u, ok := c.imgSelectSourceOf(n, func(t string) bool { return supportedImageType(t) && !isAVIFType(t) })
	if !ok || u == "" {
		return ""
	}
	pu := c.parseURLW(u)
	if pu == nil {
		return ""
	}
	return pu.String()
}

// isAVIFType reports whether a MIME type names AVIF.
func isAVIFType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return t == "image/avif"
}

// imgPictureSource returns the <source> of img n's <picture> that "update
// the source set" selects: the first before n with a srcset, a matching
// media and a type that passes typeOK; nil for none.
func (c *Context) imgPictureSource(n *html.Node, typeOK func(string) bool) *html.Node {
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
		if t, ok := getAttr(ch, "type"); ok && !typeOK(t) {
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
	if src := c.imgPictureSource(n, supportedImageType); src != nil && (hasAttr(src, "width") || hasAttr(src, "height")) {
		return src
	}
	return n
}

// imgSelectSourceOf selects the source of an img, using the <source>s of
// a <picture> whose type passes typeOK.
func (c *Context) imgSelectSourceOf(n *html.Node, typeOK func(string) bool) (string, bool) {
	if src := c.imgPictureSource(n, typeOK); src != nil {
		sizes, has := getAttr(src, "sizes")
		return pickCandidate(parseSrcset(attr(src, "srcset")), c.sourceSize(sizes, has))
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
	sizes, has := getAttr(n, "sizes")
	return pickCandidate(set, c.sourceSize(sizes, has))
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
	usesSrcset := imgUsesSrcset(n)
	var sel string
	ok := false
	if usesSrcset {
		sel, ok = c.imgSelectSource(n)
	} else if v := attr(n, "src"); v != "" {
		sel, ok = v, true
	}
	if !ok {
		// Nothing selected: the request is broken, and an error fires when
		// a source was given at all.
		if !force && st.url == "" && st.broken && !st.pending {
			return
		}
		c.imgSupersede(st)
		st.url, st.broken, st.natW, st.natH = "", true, 0, 0
		c.dropKeptImage(n)
		c.lyImageChanged(n)
		if hasAttr(n, "src") || usesSrcset {
			c.imgQueue(n, st.gen, false)
		}
		return
	}
	u := c.parseURLW(sel)
	if u == nil {
		c.imgSupersede(st)
		st.url, st.broken, st.natW, st.natH = sel, true, 0, 0
		c.dropKeptImage(n)
		c.lyImageChanged(n)
		c.imgQueue(n, st.gen, false)
		return
	}
	us := u.String()
	if !force && us == st.url && (st.pending || !st.broken) {
		return
	}
	c.imgSupersede(st)
	c.keepImage(n, st.url, us)
	st.url, st.pending, st.broken = us, true, false
	if u.scheme == "blob" {
		entry, ok := c.localBlob(us)
		if ok {
			st.encoded, st.mime = entry.data, entry.typ
		}
		c.imgQueue(n, st.gen, ok)
		return
	}
	if pu, err := url.Parse(us); err == nil && (pu.Scheme == "data" || c.page != nil && c.page.b != nil && c.page.b.opts.LoadImages) {
		c.imgFetch(n, st.gen, pu)
		return
	}
	c.imgQueue(n, st.gen, true)
}

// imgFetch downloads request gen of n in the background and completes it
// from the response: an error status or a body that is no image fails it.
func (c *Context) imgFetch(n *html.Node, gen int, u *url.URL) {
	p := c.page
	if p == nil {
		c.imgQueue(n, gen, false)
		return
	}
	delayed := c.delayLoad()
	p.requestStarted()
	req := c.imgRequest(u, n)
	pre := c.imgPreloads[preloadKey(u, n)] // the speculative parser's download
	delete(c.imgPreloads, preloadKey(u, n))
	var own *imgPrefetch // (painting takes it, rather than downloading the image again)
	if pre == nil && p.painted.Load() {
		own = &imgPrefetch{done: make(chan struct{})}
		c.imgShare(u.String(), own)
	}
	c.noteFetched(u.String())
	timeout := p.resourceTimeout()
	go func() {
		ok, w, h := false, 0, 0
		var data []byte
		var mime string
		defer p.post(p.requestFinished)
		defer p.post(func() {
			if delayed {
				defer c.undelayLoad()
			}
			if !c.disposed {
				if st := c.hstate().img[n]; ok && st != nil && st.gen == gen {
					st.encoded, st.mime = data, mime
				}
				c.imgSettle(n, gen, ok, w, h)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		go func() {
			select {
			case <-p.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		var res *resourceResponse
		var err error
		if pre != nil {
			select {
			case <-pre.done:
				res, err = pre.res, pre.err
			case <-ctx.Done():
				return
			}
		} else {
			res, err = p.doRequest(ctx, req)
			if own != nil {
				own.res, own.err = res, err
				close(own.done)
			}
		}
		if err != nil || res.status == 0 || res.status >= 400 {
			return
		}
		data, mime = res.body, res.headers.Get("Content-Type")
		w, h, ok = imageSize(data, mime)
	}()
}

// imgSupersede abandons the current request: its queued task is ignored
// and pending decode() promises reject.
func (c *Context) imgSupersede(st *imgState) {
	st.gen++
	st.pending = false
	st.encoded, st.mime = nil, ""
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
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		if delayed {
			defer c.undelayLoad()
		}
		if !c.disposed {
			w, h := 0, 0
			if st := c.hstate().img[n]; ok && st != nil && st.gen == gen && st.encoded != nil {
				w, h, ok = imageSize(st.encoded, st.mime)
			}
			c.imgSettle(n, gen, ok, w, h)
		}
		return js.Undefined, nil
	}), 0, false, nil)
}

// imgSettle completes request gen of n, unless a newer one replaced it.
func (c *Context) imgSettle(n *html.Node, gen int, ok bool, w, h int) {
	st := c.hstate().img[n]
	if st == nil || st.gen != gen {
		return
	}
	st.pending = false
	st.broken = !ok
	st.natW, st.natH = w, h
	if !ok {
		c.dropKeptImage(n)
	}
	c.lyImageChanged(n)
	c.imgSettleDecodes(st, ok)
	typ := "error"
	if ok {
		typ = "load"
	}
	c.dispatchSimple(c.wrap(n), typ, false, false)
}

var (
	svgSizeAttr    = regexp.MustCompile(`(?i)\s(width|height)\s*=\s*["']\s*([0-9.]+)\s*(px)?\s*["']`)
	svgViewBoxAttr = regexp.MustCompile(`(?i)\sviewBox\s*=\s*["']([^"']*)["']`)
)

// svgNaturalSize reads the natural width and height (0: none) and aspect
// ratio of an SVG image from the attributes of its root: its width and
// height, else its viewBox gives the ratio alone (css-images-3 §5.2,
// as in Chrome). ok is false for data that is no SVG.
func svgNaturalSize(data []byte) (w, h, ratio float64, ok bool) {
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

// imageSize reads the natural size of an image from its header. It fails
// for a body that is no image: an unknown format is accepted (with no
// size) only when served as image/*.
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
		// AVIF and HEIF: the image spatial extents in the item properties
		if w, h, ok := isobmffImageSize(b); ok {
			return w, h, true
		}
		return 0, 0, strings.HasPrefix(strings.ToLower(contentType), "image/")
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
	return 0, 0, strings.HasPrefix(ct, "image/")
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
				if isHTMLTag(m, "img") && c.hstate().img[m] != nil {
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
			if hs.img[n] != nil {
				c.updateImage(n, false)
			} else if hasAttr(n, "src") || imgUsesSrcset(n) {
				// a <picture>'s img may take its source from the <source>s
				c.updateImage(n, true)
			}
		} else if isImageInput(n) {
			if hs.img[n] != nil {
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
	vm := c.realm
	state := func(this js.Value) (*html.Node, *imgState) {
		n := c.thisElement(this)
		return n, c.hstate().img[n]
	}
	img.getter("currentSrc", func(this js.Value) (js.Value, error) {
		if _, st := state(this); st != nil {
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
			return js.Int(int64(st.natW)), nil
		}
		return js.Int(0), nil
	})
	img.getter("naturalHeight", func(this js.Value) (js.Value, error) {
		if _, st := state(this); st != nil {
			return js.Int(int64(st.natH)), nil
		}
		return js.Int(0), nil
	})
	// width/height: the attribute, else (no rendering) the natural size.
	for _, d := range []struct {
		name    string
		natural func(*imgState) int
	}{{"width", func(st *imgState) int { return st.natW }}, {"height", func(st *imgState) int { return st.natH }}} {
		d := d
		img.accessor(d.name, func(this js.Value) (js.Value, error) {
			n, st := state(this)
			if v, ok := parseHTMLNonNegInt(attr(n, d.name)); ok && v <= math.MaxInt32 {
				return js.Int(v), nil
			}
			if st != nil {
				return js.Int(int64(d.natural(st))), nil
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
