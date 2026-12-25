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
// scripts and script preload hints, style sheets and images. The parser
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
	sp := lp.ps.Speculate(&htmlparse.Hooks{Insert: func(_, n, _ *html.Node) {
		if n.Type != html.ElementNode || n.Namespace != "" {
			return
		}
		switch n.Data {
		case "base", "script", "link", "img", "meta":
		default:
			return
		}
		if !seen[n] {
			seen[n] = true
			found = append(found, n)
		}
	}})
	c := lp.c
	go func() {
		for tokens := 0; limit == 0 || tokens < limit; {
			s, paused := sp.PumpLimit(256)
			if s == nil && !paused {
				break
			}
			if paused {
				tokens += 256
			} else {
				tokens++
			}
		}
		c.post(func() {
			if !c.disposed && c.mainParser == lp {
				c.speculativeFetches(found)
			}
		})
	}()
}

// specRerunTokens is how many tokens the speculative parser parses when it
// runs again after a write.
const specRerunTokens = 4096

// speculativeFetches starts the fetches for the elements the speculative
// parser inserted, in order. URLs resolve against the document's base URL
// or, when the document has no <base>, the first one the speculative
// parser found (outside templates).
func (c *Context) speculativeFetches(found []*html.Node) {
	var base *url.URL
	docBase := findFirst(c.doc, func(n *html.Node) bool { return isTag(n, "base") && hasAttr(n, "href") }) != nil
	for _, n := range found {
		if n.Namespace != "" {
			continue
		}
		inTemplate, inert := specTemplates(n)
		if inert {
			continue
		}
		switch n.Data {
		case "meta":
			if !inTemplate && strings.EqualFold(strings.TrimSpace(attr(n, "http-equiv")), "content-security-policy") {
				return // what follows waits for the policy
			}
		case "base":
			href, ok := getAttr(n, "href")
			if !ok || inTemplate || docBase || base != nil {
				continue
			}
			if u, err := c.resolveAgainst(href, c.fallbackBaseURL()); err == nil && u.Scheme != "data" && u.Scheme != "javascript" {
				base = u
			}
		case "script":
			kind := scriptKindOf(n)
			src := attr(n, "src")
			if kind == scriptNone || (kind == scriptClassic && hasAttr(n, "nomodule")) || strings.TrimSpace(src) == "" {
				continue
			}
			if u := c.specURL(src, base); u != nil && c.specFirst(u) {
				c.preload(u, scriptCORS(n), c.specSubject(n))
			}
		case "link":
			rel := " " + strings.ToLower(strings.Join(strings.Fields(attr(n, "rel")), " ")) + " "
			href := attr(n, "href")
			if strings.TrimSpace(href) == "" {
				continue
			}
			switch {
			case strings.Contains(rel, " modulepreload ") || strings.Contains(rel, " preload ") && strings.EqualFold(strings.TrimSpace(attr(n, "as")), "script"):
				if u := c.specURL(href, base); u != nil && c.specFirst(u) {
					c.preload(u, scriptCORS(n), c.specSubject(n))
				}
			case strings.Contains(rel, " stylesheet ") && !strings.Contains(rel, " alternate ") && !hasAttr(n, "disabled"):
				if t := strings.TrimSpace(attr(n, "type")); t != "" && !strings.EqualFold(t, "text/css") {
					continue
				}
				if m, ok := getAttr(n, "media"); ok && !c.cssMediaTextMatches(m) {
					continue
				}
				if u := c.specURL(href, base); u != nil && c.specFirst(u) {
					c.cssPreload(u, scriptCORS(n), cssSubject(n))
				}
			}
		case "img":
			if c.page == nil || c.page.b == nil || !c.page.b.opts.LoadImages && !c.page.painted.Load() || imgIsLazy(n) {
				continue
			}
			sel, _, ok := c.imgSelectSource(n)
			if !ok {
				continue
			}
			if u := c.specImageURL(sel, base); u != nil && c.specFirst(u) {
				c.imgPreload(u, n)
			}
		}
	}
}

// specSubject is the scriptSubject of an element that the parser is yet to
// insert.
func (c *Context) specSubject(n *html.Node) cspSubject {
	by := c.scriptSubject(n)
	by.parserMade = isTag(n, "script")
	return by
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
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	k := u.String()
	if c.specURLs[k] {
		return false
	}
	c.noteFetched(k)
	return true
}

// noteFetched records that the document fetched URL k while parsing, for
// the speculative parser not to fetch it again.
func (c *Context) noteFetched(k string) {
	if c.mainParser == nil {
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

// imgPreload starts the speculative download of image u, for the img
// element (with LoadImages) and for painting (when the page is painted).
func (c *Context) imgPreload(u *url.URL, n *html.Node) {
	k := preloadKey(u, n)
	if c.imgPreloads[k] != nil {
		return
	}
	if c.imgPreloads == nil {
		c.imgPreloads = map[string]*imageLoad{}
	}
	c.imgPreloads[k] = c.startImageLoad(u, n)
}

// imgRequest is the request for image u of element n: a CORS request when
// n has a crossorigin attribute.
//
// Painting fetches the images that no element's load has fetched, n nil
// for a style's.
func (c *Context) imgRequest(u *url.URL, n *html.Node) resourceRequest {
	r := resourceRequest{url: u, typ: "Image", loaderID: c.loaderID, referrer: c.referrerTo(u),
		dest: "image", mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8"}}, client: c}
	if n != nil {
		if v, ok := getAttr(n, "crossorigin"); ok {
			c.corsRequest(&r, v)
		}
	}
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
	o := c.origin()
	r.headers.Set("Origin", o)
	if !withCredentials(crossorigin) {
		r.sameOriginCookies(o)
	}
}

// preloadKey keys a speculative image download: its URL, and whether it
// is a CORS request, and with cookies, which a later request must match to
// adopt it.
func preloadKey(u *url.URL, n *html.Node) string {
	if n != nil {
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
