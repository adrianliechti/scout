package browser

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CORS for the requests of scripts (fetch, XMLHttpRequest, beacons): one
// that could do more than a form or a link does, by its method or the
// headers the script gave it, goes to another origin only after that
// origin agreed to it, in the response to a preflight (the Fetch Standard,
// CORS-preflight fetch). Sites rely on that to be safe from requests other
// sites make with their users' cookies.

// A corsState is what the checks of a request in cors mode need to know.
type corsState struct {
	origin      string   // of the document or worker
	credentials bool     // credentials mode "include"
	names       []string // the headers the script set, in lower case
	// A preflight goes ahead of a simple request too: upload listeners
	// would show whether there is a server.
	force bool
}

// redirected checks the redirect that led to req, after the requests via:
// one of another origin is a response that has to allow the request, too.
func (s *corsState) redirected(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || req.Response == nil {
		return nil
	}
	prev := via[len(via)-1]
	if urlOrigin(prev.URL) == s.origin {
		return nil
	}
	if err := s.allowed(req.Response.Header, prev.Header.Get("Origin")); err != nil {
		return fmt.Errorf("redirect: %w", err)
	}
	return nil
}

// elementCORS sets up the redirect checks for elements in CORS mode.
// Also check the final response with elementResponse before using it.
func (c *Context) elementCORS(req *resourceRequest) {
	if req.mode == "cors" {
		req.cors = &corsState{origin: c.origin(), credentials: !req.noCookie && req.ownCookies == ""}
		req.onRedirect = c.corsRedirect(req)
	}
}

// elementResponse reports whether a no-cors response is opaque. A CORS
// response must allow the requesting document, including after redirects.
func (p *Page) elementResponse(res *resourceResponse, cors *corsState, origin string) (tainted bool, err error) {
	if res.opaqueFile {
		return true, nil
	}
	other := res.workerType == "opaque"
	if res.workerType == "" {
		other = responseCrossOrigin(origin, res)
	}
	if !other || p.b.corsDisabled() {
		return false, nil
	}
	if cors == nil {
		return true, nil
	}
	if res.workerType != "" {
		return false, errors.New("an opaque response to a CORS request")
	}
	return false, cors.allowed(res.headers, redirectOrigin(res.urlList, origin))
}

// corsRedirect is the resourceRequest.onRedirect of a CORS request the
// browser makes for an element (r.cors is set).
func (c *Context) corsRedirect(r *resourceRequest) func(req *http.Request, via []*http.Request) error {
	off := c.page.b.corsDisabled()
	return func(req *http.Request, via []*http.Request) error {
		if off || len(via) == 0 {
			return nil
		}
		if err := r.cors.redirected(req, via); err != nil {
			return err
		}
		if prev := urlOrigin(via[len(via)-1].URL); prev != r.cors.origin && prev != urlOrigin(req.URL) {
			req.Header.Set("Origin", "null")
		}
		return nil
	}
}

// redirectOrigin is the origin a request in cors mode has at the end of a
// chain of redirects: an opaque one once another origin sent it on to yet
// another.
func redirectOrigin(chain []string, origin string) string {
	prev := origin
	for i, s := range chain {
		u, err := url.Parse(s)
		if err != nil {
			return "null"
		}
		o := urlOrigin(u)
		if i > 0 && prev != o && prev != origin {
			return "null"
		}
		prev = o
	}
	return origin
}

// allowed is the CORS check of a response to a request with origin.
func (s *corsState) allowed(h http.Header, origin string) error {
	vs := h.Values("Access-Control-Allow-Origin")
	switch {
	case len(vs) == 0:
		return errors.New("no 'Access-Control-Allow-Origin' header is present on the requested resource")
	case len(vs) == 1 && !s.credentials && strings.TrimSpace(vs[0]) == "*":
		return nil
	case len(vs) > 1 || strings.TrimSpace(vs[0]) != origin:
		return fmt.Errorf("the 'Access-Control-Allow-Origin' header %q does not allow the origin %q", strings.Join(vs, ", "), origin)
	case s.credentials && strings.TrimSpace(h.Get("Access-Control-Allow-Credentials")) != "true":
		return errors.New("the 'Access-Control-Allow-Credentials' header is not 'true'")
	}
	return nil
}

// unsafeHeaders are the names of the headers the script set that need a
// server's consent, as Access-Control-Request-Headers lists them.
func (s *corsState) unsafeHeaders(h http.Header) []string {
	var unsafe, safe []string
	size := 0
	for _, name := range s.names {
		vs := h.Values(name)
		if len(vs) == 0 || slices.Contains(unsafe, name) || slices.Contains(safe, name) {
			continue // (a redirect took it away)
		}
		if v := strings.Join(vs, ", "); safelistedHeader(name, v) {
			safe = append(safe, name)
			size += len(v)
		} else {
			unsafe = append(unsafe, name)
		}
	}
	if size > 1024 {
		unsafe = append(unsafe, safe...)
	}
	slices.Sort(unsafe)
	return unsafe
}

// safelistedHeader reports whether any page may send the header to any
// site (the Fetch Standard's CORS-safelisted request-headers, and the
// client hints Chrome adds to them).
func safelistedHeader(name, value string) bool {
	if len(value) > 128 {
		return false
	}
	unsafeByte := func(c rune) bool {
		return c < 0x20 && c != '\t' || c == 0x7f || strings.ContainsRune(`"():<>?@[\]{}`, c)
	}
	switch name {
	case "accept":
		return !strings.ContainsFunc(value, unsafeByte)
	case "accept-language", "content-language":
		return !strings.ContainsFunc(value, func(c rune) bool {
			return (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && !strings.ContainsRune(" *,-.;=", c)
		})
	case "content-type":
		if strings.ContainsFunc(value, unsafeByte) {
			return false
		}
		essence, _, err := mime.ParseMediaType(value)
		if err != nil && !errors.Is(err, mime.ErrInvalidMediaParameter) {
			essence, _, _ = strings.Cut(value, ";")
			essence = strings.ToLower(strings.TrimSpace(essence))
		}
		return essence == "application/x-www-form-urlencoded" || essence == "multipart/form-data" || essence == "text/plain"
	case "range":
		from, to, ok := strings.Cut(strings.TrimPrefix(value, "bytes="), "-")
		a, err := strconv.ParseUint(from, 10, 63)
		if !ok || err != nil || !strings.HasPrefix(value, "bytes=") {
			return false
		}
		b, err := strconv.ParseUint(to, 10, 63)
		return to == "" || err == nil && a <= b
	case "save-data":
		return value == "on"
	case "device-memory", "dpr", "width", "viewport-width", "rtt", "downlink", "ect":
		return true
	}
	return false
}

// checkCORS lets a request in cors mode go to u, or not: if it goes to
// another origin and needs a preflight, that is made, unless a recent one
// covers the request. h are its headers, and origin its Origin.
func (p *Page) checkCORS(ctx context.Context, r *resourceRequest, u *url.URL, method string, h http.Header, origin string) error {
	s := r.cors
	if p.b.corsDisabled() || urlOrigin(u) == s.origin || u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	unsafe := s.unsafeHeaders(h)
	if !s.force && len(unsafe) == 0 && safelistedMethod(method) {
		return nil
	}
	target := *u
	target.Fragment, target.RawFragment = "", ""
	key := preflightKey{origin: origin, url: target.String(), credentials: s.credentials}
	if p.b.preflights.get(key).allows(s, method, unsafe) == nil {
		return nil
	}
	headers := http.Header{"Accept": {"*/*"}, "Access-Control-Request-Method": {method}, "Origin": {origin}}
	if len(unsafe) > 0 {
		headers.Set("Access-Control-Request-Headers", strings.Join(unsafe, ","))
	}
	for _, k := range []string{"Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Referer"} {
		if v := h.Get(k); v != "" {
			headers.Set(k, v)
		}
	}
	res, err := p.doRequest(ctx, resourceRequest{
		url: &target, method: http.MethodOptions, headers: headers, typ: "Preflight", loaderID: r.loaderID,
		referrer: r.referrer, noCookie: true, redirect: "manual", client: r.client, noWorker: true,
	})
	if err != nil {
		return fmt.Errorf("CORS preflight: %w", err)
	}
	if err := s.allowed(res.headers, origin); err != nil {
		return fmt.Errorf("CORS preflight: %w", err)
	}
	if res.status < 200 || res.status > 299 {
		return fmt.Errorf("CORS preflight: the response has status %d", res.status)
	}
	grant := parsePreflight(res.headers)
	if err := grant.allows(s, method, unsafe); err != nil {
		return fmt.Errorf("CORS preflight: %w", err)
	}
	p.b.preflights.put(key, grant)
	return nil
}

func safelistedMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodPost
}

// A preflightGrant is what a server allows the requests of an origin.
type preflightGrant struct {
	methods, headers []string // (header names in lower case)
	expires          time.Time
}

type preflightKey struct {
	origin, url string
	credentials bool
}

func parsePreflight(h http.Header) *preflightGrant {
	list := func(name string) (out []string) {
		for _, v := range h.Values(name) {
			for s := range strings.SplitSeq(v, ",") {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	age := 5 // seconds, unless the server says; Chrome keeps none for over two hours
	if v := h.Get("Access-Control-Max-Age"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			age = min(max(n, 0), 7200)
		}
	}
	g := &preflightGrant{methods: list("Access-Control-Allow-Methods"), headers: list("Access-Control-Allow-Headers"),
		expires: time.Now().Add(time.Duration(age) * time.Second)}
	for i, name := range g.headers {
		g.headers[i] = strings.ToLower(name)
	}
	return g
}

var errNoPreflight = errors.New("none")

// allows reports, as an error, what of a request the server does not
// allow. "*" stands for everything but Authorization, when the request
// has no credentials.
func (g *preflightGrant) allows(s *corsState, method string, headers []string) error {
	if g == nil {
		return errNoPreflight
	}
	wild := func(list []string) bool { return !s.credentials && slices.Contains(list, "*") }
	if !safelistedMethod(method) && !slices.Contains(g.methods, method) && !wild(g.methods) {
		return fmt.Errorf("method %s is not allowed by 'Access-Control-Allow-Methods'", method)
	}
	for _, name := range headers {
		if !slices.Contains(g.headers, name) && (name == "authorization" || !wild(g.headers)) {
			return fmt.Errorf("request header field %s is not allowed by 'Access-Control-Allow-Headers'", name)
		}
	}
	return nil
}

// A preflightCache keeps the grants that did not expire.
type preflightCache struct {
	mu     sync.Mutex
	grants map[preflightKey]*preflightGrant
}

func (c *preflightCache) get(k preflightKey) *preflightGrant {
	c.mu.Lock()
	defer c.mu.Unlock()
	if g := c.grants[k]; g != nil && time.Now().Before(g.expires) {
		return g
	}
	return nil
}

func (c *preflightCache) put(k preflightKey, g *preflightGrant) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grants == nil {
		c.grants = map[preflightKey]*preflightGrant{}
	}
	if len(c.grants) >= 512 {
		now := time.Now()
		maps.DeleteFunc(c.grants, func(_ preflightKey, g *preflightGrant) bool { return !now.Before(g.expires) })
		if len(c.grants) >= 512 {
			clear(c.grants)
		}
	}
	c.grants[k] = g
}
