package browser

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Resource hints in Link response headers. Only the event loop touches
// the provisional document or its requests. The links never enter the DOM.
type responseLinks struct {
	nodes       []*html.Node
	provisional *Context
	violations  []cspViolation // delivered after the document's realm is ready
	requests    documentRequests
	base        *url.URL // first base element in an incoming HTML head
}

// RFC 8288 section 3. Targets and quoted parameter values (notably
// imagesrcset and media) can contain commas, even within a combined field.
// Ignore hints with an anchor, which may identify a different document.
func parseResponseLinks(h http.Header) *responseLinks {
	const maxLinks = 64
	var nodes []*html.Node
	for _, field := range h.Values("Link") {
		for {
			field = strings.TrimLeft(field, " \t,")
			if len(field) == 0 || field[0] != '<' {
				break
			}
			href, tail, ok := strings.Cut(field[1:], ">")
			if !ok {
				break
			}
			n := &html.Node{Type: html.ElementNode, Data: "link", Attr: make([]html.Attribute, 1, 5)}
			n.Attr[0] = html.Attribute{Key: "href", Val: href}
			field = strings.TrimLeft(tail, " \t")
			valid := href != "" && !strings.ContainsAny(href, "<>\r\n\x00")
			for strings.HasPrefix(field, ";") {
				field = strings.TrimLeft(field[1:], " \t")
				end := strings.IndexAny(field, "=;, \t")
				if end < 0 {
					end = len(field)
				}
				name := strings.ToLower(field[:end])
				field = strings.TrimLeft(field[end:], " \t")
				value := ""
				if strings.HasPrefix(field, "=") {
					field = strings.TrimLeft(field[1:], " \t")
					if strings.HasPrefix(field, "\"") {
						value, field, ok = linkQuoted(field[1:])
						if !ok {
							valid = false
							break
						}
					} else {
						end := strings.IndexAny(field, ";, \t")
						if end < 0 {
							end = len(field)
						}
						value, field = field[:end], field[end:]
					}
					field = strings.TrimLeft(field, " \t")
				}
				switch name {
				case "anchor":
					valid = false
				case "as", "rel", "crossorigin", "type", "media", "nonce", "integrity", "referrerpolicy", "imagesrcset", "imagesizes", "fetchpriority":
					if !hasAttr(n, name) {
						n.Attr = append(n.Attr, html.Attribute{Key: name, Val: value})
					}
				}
			}
			if field != "" && field[0] != ',' {
				break
			}
			if rel := linkRel(n); valid && !rel.stylesheet && (rel.preload || rel.modulepreload || rel.prefetch) {
				nodes = append(nodes, n)
				if len(nodes) == maxLinks {
					return &responseLinks{nodes: nodes}
				}
			}
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	return &responseLinks{nodes: nodes}
}

func linkQuoted(s string) (value, tail string, ok bool) {
	var b strings.Builder
	for {
		i := strings.IndexAny(s, "\\\"")
		if i < 0 {
			break
		}
		if s[i] == '"' {
			if b.Len() == 0 {
				return s[:i], s[i+1:], true
			}
			b.WriteString(s[:i])
			return b.String(), s[i+1:], true
		}
		if i+1 == len(s) {
			break
		}
		b.WriteString(s[:i])
		b.WriteByte(s[i+1])
		s = s[i+2:]
	}
	return "", "", false
}

type documentHeaders struct {
	links          *responseLinks
	policy         *responsePolicy
	permissions    permissionsPolicy
	headerReferrer string
	unverifiedTLS  bool
}

func readDocumentHeaders(res *resourceResponse) *documentHeaders {
	d := &documentHeaders{permissions: parsePermissionsPolicy(res.headers, urlOrigin(res.url))}
	d.policy = parseResponsePolicy(res.url, res.headers)
	d.policy.fullscreen = d.permissions["fullscreen"]
	d.policy.capture = d.permissions
	for _, field := range res.headers.Values("Referrer-Policy") {
		for value := range strings.SplitSeq(field, ",") {
			if policy := strings.ToLower(strings.TrimSpace(value)); referrerPolicySet[policy] {
				d.headerReferrer = policy
			}
		}
	}
	if res.status >= 200 && res.status < 300 {
		d.links = parseResponseLinks(res.headers)
	}
	return d
}

// Start a top-level document's hints as soon as the final headers arrive.
// Keep the active document (and its network-idle accounting) untouched.
// If a worker controls the document, or it could be retried for critical
// client hints, wait for the final navigation result instead.
func (p *Page) startResponseLinks(r resourceRequest, res *resourceResponse, resp *http.Response, decoded bool) {
	if res.status < 200 || res.status >= 300 || extractedMIME(res.headers) != "text/html" || r.controller != nil ||
		res.headers.Get("Critical-CH") != "" || p.b.swNavigationControllerFor(r.url, r.dest, r.initiator) != nil {
		return
	}
	d, u, id := res.document, res.url, r.loaderID
	if d.links != nil {
		p.postResponseLinks(id, u, d, nil)
	}
	if _, cached := resp.Body.(*bufferedBody); cached || !decoded || p.js.disabled.Load() {
		return
	}
	if d.links == nil {
		d.links = &responseLinks{}
	}
	// Tap the network reader below the cache so it can still store the
	// very same byte slice the document parser consumes.
	body := &resp.Body
	if store, ok := resp.Body.(*storingBody); ok {
		body = &store.ReadCloser
	}
	*body = &headReader{ReadCloser: *body, length: resp.ContentLength, contentType: resp.Header.Get("Content-Type"),
		send: func(batch []*html.Node) { p.postResponseLinks(id, u, d, batch) }}
}

// Header hints and each batch of head elements run on the event loop in
// wire order. No provisional context is needed until there is a hint.
func (p *Page) postResponseLinks(id string, u *url.URL, d *documentHeaders, batch []*html.Node) {
	p.post(func() {
		f := p.fetching
		if f == nil || f.loaderID != id || f.links != nil && f.links != d.links {
			return
		}
		if f.links == nil {
			c := newContext(p, u, nil, "text/html", id)
			c.setNavigationPolicy(f.req, d.policy, nil)
			c.headerReferrer = d.headerReferrer
			c.hintDoc = &hintDocument{origin: urlOrigin(u), policy: d.permissions}
			site := cookieOrigin(c.origin())
			c.cookies = cookieSite{party: site, asker: site}
			f.links = d.links
			f.links.provisional = c
			f.links.requests.page = p
			c.recordResources()
			c.loadResponseLinks(f.links)
		}
		if batch != nil {
			l := f.links
			l.base = l.provisional.speculativeFetches(batch, l.base, false)
		}
	})
}

func (l *responseLinks) discard() {
	if l != nil && l.provisional != nil {
		l.provisional.dispose()
		l.provisional = nil
	}
}

func (c *Context) loadResponseLinks(l *responseLinks) {
	if l != nil && !c.disposed {
		c.speculativeFetches(l.nodes, c.url, true)
	}
}

// Only requests of the incoming document belong to this counter. The
// same counter moves to the page at commit, including requests in flight.
func (c *Context) resourceStarted() *documentRequests {
	if f := c.page.fetching; f != nil && f.links != nil && f.links.provisional == c {
		f.links.requests.inflight++
		return &f.links.requests
	}
	return c.page.requestStarted()
}
