package browser

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"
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
	partition   string   // top-level site and requesting origin, for preflights
	credentials bool     // credentials mode "include"
	names       []string // the headers the script set, in lower case
	// A preflight goes ahead of a simple request too: upload listeners
	// would show whether there is a server.
	force bool
}

// Opaque origins serialize alike but cannot share cached permission.
func (c *Context) preflightPartition() string {
	if key := c.storageKey(); key != "" {
		return key
	}
	return c.originKey()
}

// A response remains CORS-tainted on returning to the requesting origin.
func (s *corsState) cross(req *http.Request) bool {
	return urlOrigin(req.URL) != s.origin || req.Header.Get("Origin") == "null"
}

// redirected checks the redirect that led to req, after the requests via:
// one of another origin is a response that has to allow the request, too.
func (s *corsState) redirected(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || req.Response == nil {
		return nil
	}
	prev := via[len(via)-1]
	cross := s.cross(prev)
	if req.URL.User != nil && (cross || urlOrigin(req.URL) != s.origin) {
		password, _ := req.URL.User.Password()
		if req.URL.User.Username() != "" || password != "" {
			return errors.New("credentials in CORS redirect URL")
		}
	}
	if !cross {
		return nil
	}
	if err := s.allowed(req.Response.Header, prev.Header.Get("Origin")); err != nil {
		return fmt.Errorf("redirect: %w", err)
	}
	return nil
}

// requestOrigin is the origin that a request of c's is made for. What a
// worker's first module imports is fetched for the realm that started it.
func (c *Context) requestOrigin(req *resourceRequest) string {
	if ws := c.worker; ws != nil && ws.outside != nil && req.owner == ws.outside {
		return ws.owner.origin
	}
	return c.origin()
}

// elementCORS sets up the redirect checks for elements in CORS mode.
// Also check the final response with elementResponse before using it.
func (c *Context) elementCORS(req *resourceRequest) {
	if req.mode == "cors" {
		req.cors = &corsState{origin: c.requestOrigin(req), credentials: !req.noCookie && req.ownCookies == ""}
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
		prev := via[len(via)-1]
		if prev.Header.Get("Origin") == "null" || urlOrigin(prev.URL) != r.cors.origin && urlOrigin(prev.URL) != urlOrigin(req.URL) {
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
	creds := h.Values("Access-Control-Allow-Credentials")
	switch {
	case len(vs) == 0:
		return errors.New("no 'Access-Control-Allow-Origin' header is present on the requested resource")
	case len(vs) == 1 && !s.credentials && strings.Trim(vs[0], " \t") == "*":
		return nil
	case len(vs) > 1 || strings.Trim(vs[0], " \t") != origin:
		return fmt.Errorf("the 'Access-Control-Allow-Origin' header %q does not allow the origin %q", strings.Join(vs, ", "), origin)
	case s.credentials && (len(creds) != 1 || strings.Trim(creds[0], " \t") != "true"):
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
		// Fetch checks individual field values before combining them
		// on the wire. The 1 KiB limit counts only safelisted values.
		listed := true
		for _, v := range vs {
			if safelistedHeader(name, v) {
				size += len(v)
			} else {
				listed = false
			}
		}
		if listed {
			safe = append(safe, name)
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
		essence := mimeEssence(value)
		return essence == "application/x-www-form-urlencoded" || essence == "multipart/form-data" || essence == "text/plain"
	case "range":
		first, _, ok := singleRange(value, false)
		return ok && first >= 0
	case "save-data":
		return value == "on"
	case "device-memory", "dpr", "downlink":
		whole, fraction, dot := strings.Cut(value, ".")
		return asciiDigits(whole) && (!dot || asciiDigits(fraction))
	case "width", "viewport-width", "rtt":
		return asciiDigits(value)
	case "ect":
		return value == "slow-2g" || value == "2g" || value == "3g" || value == "4g"
	}
	return false
}

// checkCORS lets a request in cors mode go to u, or not: if it goes to
// another origin and needs a preflight, that is made, unless a recent one
// covers the request. h are its headers, and origin its Origin.
func (p *Page) checkCORS(ctx context.Context, r *resourceRequest, u *url.URL, method string, h http.Header, origin string) error {
	s := r.cors
	r.preflight = nil
	if p.b.corsDisabled() || urlOrigin(u) == origin || u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	unsafe := s.unsafeHeaders(h)
	if !s.force && len(unsafe) == 0 && safelistedMethod(method) {
		return nil
	}
	target := *u
	target.Fragment, target.RawFragment = "", ""
	key := preflightKey{partition: s.partition, origin: origin, url: target.String()}
	r.preflight = &key
	if p.b.preflights.allows(key, s, method, unsafe) {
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
		noCookie: true, redirect: "manual", client: r.client, noWorker: true,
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
	grant, err := parsePreflight(res.headers)
	if err != nil {
		return err
	}
	if err := grant.allows(s, method, unsafe); err != nil {
		return fmt.Errorf("CORS preflight: %w", err)
	}
	// A forced preflight (upload listeners or a stream) can cache a
	// safelisted method even when the response omitted Allow-Methods.
	if s.force && res.headers.Values("Access-Control-Allow-Methods") == nil {
		grant.methods = []string{method}
	}
	p.b.preflights.put(key, s.credentials, grant)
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
	partition, origin, url string
}

func parsePreflight(h http.Header) (*preflightGrant, error) {
	list := func(name string) ([]string, error) {
		var out []string
		for _, v := range h.Values(name) {
			for s := range strings.SplitSeq(v, ",") {
				if s = strings.Trim(s, " \t"); s != "" {
					if !httpguts.ValidHeaderFieldName(s) {
						return nil, fmt.Errorf("CORS preflight: invalid %s", name)
					}
					out = append(out, s)
				}
			}
		}
		return out, nil
	}
	methods, err := list("Access-Control-Allow-Methods")
	if err != nil {
		return nil, err
	}
	headers, err := list("Access-Control-Allow-Headers")
	if err != nil {
		return nil, err
	}
	age := 5 // seconds, unless the server says; Chrome keeps none for over two hours
	if v := h.Get("Access-Control-Max-Age"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			age = min(max(n, 0), 7200)
		}
	}
	g := &preflightGrant{methods: methods, headers: headers,
		expires: time.Now().Add(time.Duration(age) * time.Second)}
	for i, name := range g.headers {
		g.headers[i] = strings.ToLower(name)
	}
	return g, nil
}

// allows reports, as an error, what of a request the server does not
// allow. "*" stands for everything but Authorization, when the request
// has no credentials.
func (g *preflightGrant) allows(s *corsState, method string, headers []string) error {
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

// Fetch caches method and header-name permissions separately. A new
// answer for a URL need not repeat all of its still-valid permissions.
type preflightEntry struct {
	preflightKey
	credentials    bool
	method, header string // exactly one is set
}

type preflightCache struct {
	mu      sync.Mutex
	entries map[preflightEntry]time.Time
}

func (c *preflightCache) allows(k preflightKey, s *corsState, method string, headers []string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	match := func(method, header string) bool {
		entry := preflightEntry{k, s.credentials, method, header}
		if now.Before(c.entries[entry]) {
			return true
		}
		// Permission with credentials also covers a request without them.
		entry.credentials = true
		return !s.credentials && now.Before(c.entries[entry])
	}
	if (s.force || !safelistedMethod(method)) && !match(method, "") && (s.credentials || !match("*", "")) {
		return false
	}
	for _, name := range headers {
		if !match("", name) && (s.credentials || name == "authorization" || !match("", "*")) {
			return false
		}
	}
	return true
}

func (c *preflightCache) put(k preflightKey, credentials bool, g *preflightGrant) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[preflightEntry]time.Time{}
	}
	if len(c.entries) >= 512 {
		now := time.Now()
		maps.DeleteFunc(c.entries, func(_ preflightEntry, expiry time.Time) bool { return !now.Before(expiry) })
		if len(c.entries) >= 512 {
			clear(c.entries)
		}
	}
	for _, method := range g.methods {
		c.entries[preflightEntry{k, credentials, method, ""}] = g.expires
	}
	for _, header := range g.headers {
		c.entries[preflightEntry{k, credentials, "", header}] = g.expires
	}
}

func (c *preflightCache) clear(k preflightKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.entries, func(e preflightEntry, _ time.Time) bool { return e.preflightKey == k })
}
