package browser

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

// The speculative HTML parser (HTML's "speculative HTML parsing", the
// preload scanner): while the parser of a document's source waits for a
// parsing-blocking script, a copy of it parses the input not parsed yet,
// without running scripts, and what it finds is fetched ahead: external
// scripts, style sheets, images and font preloads. The parser
// takes these downloads when it reaches the elements that ask for them.
// What a script writes (document.write) the copy doesn't see until the
// next wait.

// speculate starts the speculative parser over lp's input not parsed yet,
// unless it already ran over the same input (nothing was written since).
func (lp *liveParser) speculate() {
	if lp.specced && lp.specInputs == lp.inputs {
		return
	}
	// The first run parses all the input. Later runs follow writes, which
	// put their markup in front of the source the first run parsed: they
	// parse the start of the input only.
	limit := 0
	if lp.specced {
		limit = specRerunTokens
	}
	lp.specced, lp.specInputs = true, lp.inputs
	var found []*html.Node
	seen := map[*html.Node]bool{}
	var stopped, imagesOnly, noReferrer bool
	sp := lp.ps.Speculate(&htmlparse.Hooks{Insert: func(_, n, _ *html.Node) {
		if stopped || n.Type != html.ElementNode {
			return
		}
		switch n.Namespace {
		case "":
			switch n.Data {
			case "meta":
				if !specPolicyBoundary(n) {
					return
				}
			case "script", "link", "base", "img", "video":
			default:
				return
			}
		case "svg":
			if n.Data != "script" && n.Data != "image" {
				return
			}
		default:
			return
		}
		if imagesOnly && n.Data != "meta" && n.Data != "base" && n.Data != "img" && n.Data != "image" && n.Data != "video" {
			return
		}
		if seen[n] {
			return
		}
		seen[n] = true
		if inTemplate, inert := specTemplates(n); inert || inTemplate && (n.Data == "base" || n.Data == "meta") {
			return
		}
		if n.Data == "meta" {
			// Never relax a policy based on speculative markup. Only
			// carry on with network images if the new policy permits
			// every HTTP(S) hop. specFirst excludes all other schemes.
			imagesOnly = true
			value := attr(n, "content")
			if strings.EqualFold(strings.TrimSpace(attr(n, "name")), "referrer") {
				switch strings.ToLower(strings.TrimSpace(value)) {
				case "no-referrer", "never":
					noReferrer = true
				default:
					stopped = true
				}
			}
			if strings.EqualFold(strings.TrimSpace(attr(n, "http-equiv")), "content-security-policy") && !unrestrictedWebImages(parseCSP([]string{value}, nil, false)) {
				stopped = true
			}
			return
		}
		// Post just the element and, for picture, the sources that
		// precede it. The scanner keeps changing its own tree.
		el := copyNode(n, false)
		if noReferrer && !referrerPolicySet[strings.ToLower(attr(el, "referrerpolicy"))] {
			setAttrRaw(el, "referrerpolicy", "no-referrer")
		}
		if n.Data == "img" && isHTMLTag(n.Parent, "picture") {
			picture := &html.Node{Type: html.ElementNode, Data: "picture"}
			for s := n.Parent.FirstChild; s != nil && s != n; s = s.NextSibling {
				if isHTMLTag(s, "source") {
					picture.AppendChild(copyNode(s, false))
				}
			}
			picture.AppendChild(el)
		}
		found = append(found, el)
	}})
	c := lp.c
	ctx := c.resourceContext()
	var base *url.URL // read and written only by the event loop, in batch order
	send := func() {
		if len(found) == 0 {
			return
		}
		batch := found
		found = nil
		c.post(func() {
			if !c.disposed && c.mainParser == lp {
				base = c.speculativeFetches(batch, base, false)
			}
		})
	}
	go func() {
		defer c.page.b.recoverLoad("preload scan", nil)
		// Let the head's requests start while the scanner reads the
		// rest of a large document. Bound the work of each loop task.
		budget := 256
		for tokens := 0; !stopped && (limit == 0 || tokens < limit); {
			if ctx.Err() != nil {
				return
			}
			s, paused := sp.PumpLimit(budget)
			if s == nil && !paused {
				break
			}
			if paused {
				tokens += budget
			} else {
				tokens++
			}
			if paused || len(found) >= 16 {
				send()
				budget = parserBudget
			}
		}
		send()
	}()
}

// Leave the remaining requests to the parser once a meta element
// could change which requests or referrers the document permits.
func specPolicyBoundary(meta *html.Node) bool {
	return strings.EqualFold(strings.TrimSpace(attr(meta, "name")), "referrer") ||
		isHTMLTag(meta.Parent, "head") && strings.EqualFold(strings.TrimSpace(attr(meta, "http-equiv")), "content-security-policy")
}

// specRerunTokens is how many tokens the speculative parser parses when it
// runs again after a write.
const specRerunTokens = 4096

// speculativeFetches starts the fetches for the elements the speculative
// parser inserted, in order. URLs resolve against the document's base URL
// or, when the document has no <base>, the first one the speculative
// parser found (outside templates). Response headers have a known base
// and commit their modulepreloads immediately.
func (c *Context) speculativeFetches(found []*html.Node, base *url.URL, header bool) *url.URL {
	for _, n := range found {
		switch n.Data {
		case "base":
			href, ok := getAttr(n, "href")
			if !ok || base != nil || findFirst(c.doc, func(n *html.Node) bool { return isTag(n, "base") && hasAttr(n, "href") }) != nil {
				continue
			}
			if u, err := c.resolveAgainst(href, c.fallbackBaseURL()); err == nil && u.Scheme != "data" && u.Scheme != "javascript" && c.cspAllows(cspSubject{directive: "base-uri"}, u, false) {
				base = u
			}
		case "script":
			kind := scriptKindOf(n)
			src, _ := scriptSrc(n)
			if kind == scriptNone || (kind == scriptClassic && hasAttr(n, "nomodule")) || strings.TrimSpace(src) == "" {
				continue
			}
			if u := c.specURL(src, base); u != nil && c.specFirst(u) {
				c.preload(u, c.scriptRequest(n, kind), false)
			}
		case "link":
			rel := linkRel(n)
			if rel.stylesheet && hasAttr(n, "import") {
				continue // resolution needs the document's active import map
			}
			hint := rel.preload && !rel.stylesheet && !rel.modulepreload
			as := strings.TrimSpace(attr(n, "as"))
			if hint && strings.EqualFold(as, "image") {
				if c.preloadImages() {
					if u := c.imgHintURL(n, base); u != nil && c.specFirst(u) {
						c.imgPreload(u, n)
					}
				}
				continue
			}
			href := attr(n, "href")
			if strings.TrimSpace(href) == "" {
				continue
			}
			switch {
			case header && rel.prefetch && !rel.modulepreload && !hint:
				if u := c.specURL(href, base); u != nil {
					c.prefetch(n, u, true)
				}
			case hint && strings.EqualFold(as, "font"):
				if !c.preloadFonts() || !c.fontHintMatches(n) || scriptCORS(n) != "anonymous" {
					continue
				}
				if u := c.specURL(href, base); u != nil && c.specFirst(u) {
					c.fontPreload(u, n, nil)
				}
			case rel.modulepreload && !rel.stylesheet || hint && strings.EqualFold(as, "script"):
				r, matches := c.scriptHintRequest(n, !hint)
				if !matches || r.dest == "" {
					continue
				}
				if u := c.specURL(href, base); u != nil && c.specFirst(u) {
					if header && r.kind == scriptModule {
						c.moduleSource(u, r)
					} else {
						c.preload(u, r, header)
					}
				}
			case (rel.stylesheet && !rel.alternate || hint && strings.EqualFold(as, "style")) && !hasAttr(n, "disabled"):
				if t := strings.TrimSpace(attr(n, "type")); t != "" && !strings.EqualFold(t, "text/css") {
					continue
				}
				if m, ok := getAttr(n, "media"); ok && !c.cssMediaTextMatches(m) {
					continue
				}
				if u := c.specURL(href, base); u != nil && c.specFirst(u) {
					c.cssPreload(u, n)
				}
			}
		case "img", "image", "video":
			if !c.preloadImages() || imgIsLazy(n) {
				continue
			}
			var sel string
			if n.Data == "video" {
				sel = strings.TrimSpace(attr(n, "poster"))
			} else {
				sel, _, _ = c.imgSelectSource(n)
			}
			if sel == "" {
				continue
			}
			if u := c.specImageURL(sel, base); u != nil && c.specFirst(u) {
				c.imgPreload(u, n)
			}
		}
	}
	return base
}

// specTemplates reports whether n is in a template (inTemplate), and
// whether that makes it inert: in a template's contents, unless all the
// templates around it are declarative shadow roots.
func specTemplates(n *html.Node) (inTemplate, inert bool) {
	for a := n.Parent; a != nil; a = a.Parent {
		if !isHTMLTag(a, "template") {
			continue
		}
		inTemplate = true
		mode := strings.ToLower(attr(a, "shadowrootmode"))
		if mode != "open" && mode != "closed" {
			return true, true
		}
	}
	return inTemplate, false
}

// specFirst reports whether URL u is fetched for the first time while the
// document is parsed, and records it: the speculative parser fetches a URL
// once, and not again what the parser fetched already.
func (c *Context) specFirst(u *url.URL) bool {
	if u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	k := u.String()
	if c.specURLs[k] {
		return false
	}
	c.noteFetched(k)
	return true
}

// Remember URLs from the incoming head and from the parser itself.
// A scan cannot replace an earlier authorized hint with a speculative
// request that has different permissions.
func (c *Context) noteFetched(k string) {
	if c.mainParser == nil && !c.parsePending {
		return
	}
	if c.specURLs == nil {
		c.specURLs = map[string]bool{}
	}
	c.specURLs[k] = true
}

// specURL resolves a script or style sheet URL of the speculative parser:
// against base when it found one, else as the parser will.
func (c *Context) specURL(ref string, base *url.URL) *url.URL {
	if base == nil {
		base = c.baseURL()
	}
	u, err := c.resolveAgainst(ref, base)
	if err != nil {
		return nil
	}
	return u
}

// specImageURL resolves an image URL of the speculative parser, as
// updateImage does.
func (c *Context) specImageURL(ref string, base *url.URL) *url.URL {
	var w *wURL
	if base == nil {
		w = c.parseURLW(ref)
	} else if b, err := whatwgParse(base.String(), nil); err == nil {
		w, _ = whatwgParseEnc(ref, b, c.urlEncoding())
	}
	if w == nil {
		return nil
	}
	u, err := url.Parse(w.String())
	if err != nil {
		return nil
	}
	return u
}

func (c *Context) preloadImages() bool {
	return c.page != nil && c.page.b != nil && (c.page.b.opts.LoadImages || c.page.painted.Load())
}

func (c *Context) preloadFonts() bool {
	return c.page != nil && c.page.b != nil && (c.page.b.opts.LoadFonts || c.page.painted.Load())
}

func (c *Context) fontHintMatches(n *html.Node) bool {
	if hasAttr(n, "disabled") || !c.cssMediaTextMatches(attr(n, "media")) {
		return false
	}
	switch mimeOf(attr(n, "type")) {
	case "", "font/ttf", "font/otf", "font/collection", "font/woff", "font/woff2",
		"application/font-woff", "application/x-font-ttf", "application/x-font-opentype":
		return true
	}
	return false
}

// scriptHintRequest is shared by the scanner and the real link. Nonmatching
// media and unsupported types are ignored. A known but invalid module
// destination instead queues an error at the link, without a network request.
func (c *Context) scriptHintRequest(n *html.Node, module bool) (scriptRequest, bool) {
	if hasAttr(n, "disabled") || !c.cssMediaTextMatches(attr(n, "media")) {
		return scriptRequest{}, false
	}
	kind := scriptClassic
	if module {
		kind = scriptModule
	}
	r := c.scriptRequest(n, kind)
	if module {
		switch as := strings.ToLower(strings.TrimSpace(attr(n, "as"))); as {
		case "style", "json", "text", "worker", "sharedworker", "serviceworker", "audioworklet", "paintworklet":
			r.dest = as
		case "audio", "document", "embed", "font", "frame", "iframe", "image", "manifest", "object", "report", "track", "video", "webidentity", "xslt", "fetch":
			r.dest = ""
			return r, true
			// Missing and unrecognized values default to script.
		}
	}
	t := strings.TrimSpace(attr(n, "type"))
	return r, t == "" || r.acceptsType(t)
}

func (r scriptRequest) acceptsType(t string) bool {
	m := mimeEssence(t)
	switch r.dest {
	case "style":
		return m == "text/css"
	case "json":
		return m == "application/json" || m == "text/json" || strings.HasSuffix(m, "+json")
	case "text":
		// A text module is decoded as UTF-8 regardless of MIME type.
		return true
	}
	return jsMIMEEssence(m)
}

// Only an anonymous CORS preload has the credentials of a CSS font.
// Both the scanner and the link use the same request as the face.
func (c *Context) fontPreload(u *url.URL, n *html.Node, then func(*fontLoad)) {
	ref := c.navigationReferrer(n)
	wf := c.webFontState()
	wf.preloads++
	c.fontDownload(u, referrerFor(ref.policy, ref.source, u), func(ld *fontLoad) {
		wf.preloads--
		if then != nil {
			then(ld)
		}
	})
}

// imgHintURL resolves a responsive link both in the scanner and when
// inserted. An unsupported format or a nonmatching media condition
// prevents even a speculative request.
func (c *Context) imgHintURL(n *html.Node, base *url.URL) *url.URL {
	if !supportedImageType(attr(n, "type")) || hasAttr(n, "disabled") {
		return nil
	}
	if m := attr(n, "media"); m != "" && !c.cssMediaTextMatches(m) {
		return nil
	}
	var scratch [8]imgCandidate
	set := parseSrcset(attr(n, "imagesrcset"), scratch[:0])
	src, _, ok := c.imgCandidate(strings.TrimSpace(attr(n, "href")), set, attr(n, "imagesizes"), nil, nil)
	if !ok {
		return nil
	}
	return c.specImageURL(src, base)
}

// imgHintEvent fires when the request settles, unless the hint was
// replaced or removed. A preload doesn't hold up window.load.
func (c *Context) imgHintEvent(n *html.Node, u *url.URL, ls *cssLinkState) {
	current := func() bool { return c.css.links[n] == ls && c.isConnected(n) }
	if !c.preloadImages() {
		c.cssQueueEvent(n, "load", current) // image fetching disabled
		return
	}
	switch u.Scheme {
	case "http", "https", "data":
	default:
		c.cssQueueEvent(n, "error", current)
		return
	}
	c.noteFetched(u.String())
	l := c.imgPreload(u, n)
	done := func() {
		if c.disposed || !current() {
			return
		}
		typ := "load"
		// Decoding and HTTP status belong to the consumer. Only a
		// network failure (including CORS) fails the hint.
		if l.err != nil || l.res == nil || l.res.status == 0 {
			typ = "error"
		}
		c.cssQueueEvent(n, typ, current)
	}
	if l.settled {
		done()
	} else {
		l.then = append(l.then, done)
	}
}

// imgPreload starts the speculative download of image u, for the img
// element (with LoadImages) and for painting (when the page is painted).
func (c *Context) imgPreload(u *url.URL, n *html.Node) *imageLoad {
	k := preloadKey(u, n)
	if l := c.imageLoadOf(u, n); l != nil && integrityCompatible(l.integrity, attr(n, "integrity")) {
		return l // an img already asked for this resource
	}
	if c.imgPreloads == nil {
		c.imgPreloads = map[string]*imageLoad{}
	}
	c.imgPreloads[k] = c.startImageLoad(u, n)
	return c.imgPreloads[k]
}

// imgRequest is the request for image u of element n: a CORS request when
// n has a crossorigin attribute.
//
// Painting fetches the images that no element's load has fetched, n nil
// for a style's.
func (c *Context) imgRequest(u *url.URL, n *html.Node) resourceRequest {
	ref := c.navigationReferrer(n)
	r := resourceRequest{url: u, typ: "Image", loaderID: c.loaderID, referrer: referrerFor(ref.policy, ref.source, u),
		dest: "image", mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8"}}, client: c}
	// The video's crossorigin attribute applies to the media resource.
	// Poster images always use no-cors with credentials.
	if isObjectElement(n) {
		r.dest = n.Data
	} else if n != nil && !isTag(n, "video") {
		if v, ok := getAttr(n, "crossorigin"); ok {
			c.corsRequest(&r, v)
		}
	}
	c.elementCORS(&r)
	c.bindBlob(&r)
	return r
}

// corsRequest makes r the CORS request of an element's crossorigin
// attribute value (HTML's "create a potential-CORS request"): it carries
// an Origin header (to its own origin too, as Chrome's do), and to another
// origin cookies only for use-credentials.
func (c *Context) corsRequest(r *resourceRequest, crossorigin string) {
	r.mode, r.url = "cors", c.upgraded(r.url)
	if r.url.Scheme != "http" && r.url.Scheme != "https" {
		return
	}
	o := c.requestOrigin(r)
	r.headers.Set("Origin", o)
	if crossorigin == "omit" { // (scriptOptions)
		r.noCookie = true
	} else if !withCredentials(crossorigin) {
		r.sameOriginCookies(o)
	}
}

// preloadKey keys a speculative image download: its URL, and whether it
// is a CORS request, and with cookies, which a later request must match to
// adopt it.
func preloadKey(u *url.URL, n *html.Node) string {
	if isObjectElement(n) {
		// Object requests have a different fetch destination and policy.
		return u.String() + "\x00" + n.Data
	}
	if n != nil && !isTag(n, "video") {
		if v, ok := getAttr(n, "crossorigin"); ok {
			if withCredentials(v) {
				return u.String() + "\x00use-credentials"
			}
			return u.String() + "\x00anonymous"
		}
	}
	return u.String()
}

// withCredentials tells whether a crossorigin attribute's value asks for
// cookies to go to other origins.
func withCredentials(crossorigin string) bool {
	return strings.EqualFold(strings.TrimSpace(crossorigin), "use-credentials")
}

// resourceTimeout is how long a subresource download may take.
func (p *Page) resourceTimeout() time.Duration {
	if t := p.b.opts.NavigationTimeout; t > 0 {
		return t
	}
	return 30 * time.Second
}
