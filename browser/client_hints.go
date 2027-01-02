package browser

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// HTTP Client Hints (RFC 8942, and the User-Agent and Device client hints):
// a site asks for more about the browser than what every request carries
// (Page.identify) with an Accept-CH header on its documents. The browser
// remembers that for the site's origin, and sends the hints with later
// navigations to it and with the requests its documents make, to the
// origin itself and to others that the document's Permissions-Policy names.
// A Critical-CH header has a navigation that lacked a hint start over with
// it. As in Chrome, all of it is for secure contexts only.

// A hintSet is a set of client hints: bits by index in clientHints.
type hintSet uint32

type clientHint struct {
	name   string // as in Accept-CH
	policy string // the Permissions-Policy feature that delegates it
	value  func(p *Page, prof *Profile) string
}

var clientHints = func() []clientHint {
	quote := func(get func(*Profile) string) func(*Page, *Profile) string {
		return func(_ *Page, prof *Profile) string { return strconv.Quote(get(prof)) }
	}
	is := func(v string) func(*Page, *Profile) string { return func(*Page, *Profile) string { return v } }
	memory := func(_ *Page, prof *Profile) string { return strconv.Itoa(prof.DeviceMemory) }
	dpr := func(_ *Page, prof *Profile) string { return strconv.FormatFloat(prof.DevicePixelRatio, 'g', -1, 64) }
	width := func(p *Page, _ *Profile) string { w, _ := p.viewportSize(); return strconv.Itoa(w) }
	height := func(p *Page, _ *Profile) string { _, h := p.viewportSize(); return strconv.Itoa(h) }
	list := []clientHint{
		{name: "Device-Memory", value: memory}, {name: "Sec-CH-Device-Memory", value: memory},
		{name: "DPR", value: dpr}, {name: "Sec-CH-DPR", value: dpr},
		{name: "Viewport-Width", value: width}, {name: "Sec-CH-Viewport-Width", value: width},
		{name: "Sec-CH-Viewport-Height", value: height},
		{name: "Sec-CH-UA-Full-Version", value: quote(func(p *Profile) string { return p.FullVersion })},
		{name: "Sec-CH-UA-Arch", value: quote(func(p *Profile) string { return p.Architecture })},
		{name: "Sec-CH-UA-Platform-Version", value: quote(func(p *Profile) string { return p.PlatformVersion })},
		{name: "Sec-CH-UA-Model", value: is(`""`)},
		{name: "Sec-CH-UA-Bitness", value: quote(func(p *Profile) string { return p.Bitness })},
		{name: "Sec-CH-UA-WoW64", value: is("?0")},
		{name: "Sec-CH-UA-Full-Version-List", value: func(_ *Page, prof *Profile) string { return brandHeader(prof.FullVersionList) }},
		{name: "Sec-CH-UA-Form-Factors", value: quote(func(p *Profile) string {
			if p.Mobile {
				return "Mobile"
			}
			return "Desktop"
		})},
		{name: "Sec-CH-Prefers-Color-Scheme", value: func(p *Page, _ *Profile) string {
			if p.prefersDark {
				return "dark"
			}
			return "light"
		}},
		{name: "Sec-CH-Prefers-Reduced-Motion", value: is("no-preference")},
		{name: "Sec-CH-Prefers-Reduced-Transparency", value: is("no-preference")},
	}
	for i := range list {
		list[i].policy = "ch-" + strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(list[i].name), "sec-"), "ch-")
	}
	return list
}()

// parseHints reads an Accept-CH or Critical-CH header. Hints that scout
// has no value for are left out.
func parseHints(h []string) hintSet {
	var set hintSet
	for _, line := range h {
		for name := range strings.SplitSeq(line, ",") {
			name, _, _ = strings.Cut(name, ";")
			name = strings.TrimSpace(name)
			for i := range clientHints {
				if strings.EqualFold(name, clientHints[i].name) {
					set |= 1 << i
				}
			}
		}
	}
	return set
}

// permissionsPolicy lists the origins each named response directive
// permits. An absent directive and an explicit empty list differ.
type permissionsPolicy map[string][]string

func parsePermissionsPolicy(h http.Header, self string) permissionsPolicy {
	var policy permissionsPolicy
	for _, line := range h.Values("Permissions-Policy") {
		for line != "" {
			var directive string
			// (the lists have no commas; a quoted origin has none either)
			directive, line, _ = strings.Cut(line, ",")
			name, value, _ := strings.Cut(strings.TrimSpace(directive), "=")
			name = strings.TrimSpace(name)
			if name != "fullscreen" && name != "camera" && name != "microphone" && !strings.HasPrefix(name, "ch-") {
				continue
			}
			if i := strings.IndexByte(value, ')'); i >= 0 {
				value = value[:i] // (and any parameters)
			}
			origins := []string{}
			for _, tok := range strings.Fields(strings.TrimLeft(value, "( ")) {
				switch tok = strings.Trim(tok, `"`); tok {
				case "self":
					origins = append(origins, self)
				case "*":
					origins = append(origins, "*")
				default:
					if u, err := url.Parse(tok); err == nil && u.Host != "" {
						origins = append(origins, urlOrigin(u))
					}
				}
			}
			if policy == nil {
				policy = permissionsPolicy{}
			}
			policy[name] = origins
		}
	}
	return policy
}

// allowed is the part of set that a document of origin self with this
// policy sends to origin to.
func (hp permissionsPolicy) allowed(set hintSet, self, to string) hintSet {
	if len(hp) == 0 {
		if self == to {
			return set
		}
		return 0
	}
	for i := range clientHints {
		if set&(1<<i) == 0 {
			continue
		}
		origins, named := hp[clientHints[i].policy]
		ok := !named && self == to
		for _, o := range origins {
			ok = ok || o == "*" || o == to
		}
		if !ok {
			set &^= 1 << i
		}
	}
	return set
}

// hintDocument is the page's document as far as its requests' client hints
// go: its origin and policy.
type hintDocument struct {
	origin string
	policy permissionsPolicy
}

func (p *Page) setHintDocument(u *url.URL, policy permissionsPolicy) {
	p.cfgMu.Lock()
	p.hintDoc = hintDocument{urlOrigin(u), policy}
	p.cfgMu.Unlock()
}

// acceptedHints is what the documents of an origin asked for last.
func (b *Browser) acceptedHints(origin string) hintSet {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hints[origin]
}

// acceptHints remembers the hints that the response of a navigation to u
// asks for, if it says so.
func (b *Browser) acceptHints(u *url.URL, h http.Header) {
	accept := h.Values("Accept-Ch")
	if accept == nil || !potentiallyTrustworthy(u) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hints == nil {
		b.hints = map[string]hintSet{}
	}
	if set := parseHints(accept); set != 0 {
		b.hints[urlOrigin(u)] = set
	} else {
		delete(b.hints, urlOrigin(u))
	}
}

// missesCriticalHints reports whether the response of a navigation to u,
// which carried the hints sent, needs others that it is allowed to have.
func (b *Browser) missesCriticalHints(u *url.URL, h http.Header, sent hintSet) bool {
	critical := h.Values("Critical-Ch")
	return critical != nil && parseHints(critical)&b.acceptedHints(urlOrigin(u))&^sent != 0
}

// hintDocument is the document that the tab shows.
func (p *Page) hintDocument() hintDocument {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	return p.hintDoc
}

// hintDocument is the one that c's requests are for.
func (c *Context) hintDocument() hintDocument {
	if c.hintDoc != nil {
		return *c.hintDoc
	}
	return c.page.tab().hintDocument()
}

// requestHints is the client hints a request to u carries.
func (p *Page) requestHints(r *resourceRequest, u *url.URL) hintSet {
	if !potentiallyTrustworthy(u) {
		return 0
	}
	to := urlOrigin(u)
	if r.mode == "navigate" && r.dest == "document" {
		return p.b.acceptedHints(to)
	}
	var doc hintDocument
	if r.client != nil {
		doc = r.client.hintDocument()
	} else {
		doc = p.tab().hintDocument()
	}
	if doc.origin == "" {
		return 0
	}
	set := p.b.acceptedHints(doc.origin)
	if set == 0 {
		return 0
	}
	return doc.policy.allowed(set, doc.origin, to)
}

// setClientHints adds to h the client hints of a request, and hooks r's
// redirects to send those that the next URL gets.
func (p *Page) setClientHints(r *resourceRequest, h http.Header) {
	set := func(h http.Header, hints hintSet) {
		if hints == 0 {
			return
		}
		prof := p.profile()
		if !prof.Chromium {
			return
		}
		for i := range clientHints {
			if hints&(1<<i) != 0 {
				h.Set(clientHints[i].name, clientHints[i].value(p, &prof))
			}
		}
	}
	sent := p.requestHints(r, r.url)
	set(h, sent)
	document := r.mode == "navigate" && r.dest == "document"
	prev, req := r.onRedirect, *r
	r.onRedirect = func(next *http.Request, via []*http.Request) error {
		if prev != nil {
			if err := prev(next, via); err != nil {
				return err
			}
		}
		if document && next.Response != nil {
			p.b.acceptHints(via[len(via)-1].URL, next.Response.Header)
		}
		for i := range clientHints {
			if sent&(1<<i) != 0 {
				next.Header.Del(clientHints[i].name)
			}
		}
		sent = p.requestHints(&req, next.URL)
		set(next.Header, sent)
		return nil
	}
}
