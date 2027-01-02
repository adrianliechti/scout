package browser

import (
	"cmp"
	"context"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// CookieJar is the browser's cookie store. It follows RFC 6265bis as
// Chrome does: Set-Cookie headers and document.cookie strings are parsed
// as they are (UTF-8, JSON, spaces and brackets kept: Go's net/http parser
// drops or quotes them), cookie prefixes, Secure and HttpOnly are
// enforced, and Cookie headers list longer paths first. The browser's
// HTTP client reads and writes the raw headers through cookieTransport;
// as an http.CookieJar it also serves automation clients (CDP, WebDriver)
// and custom clients.
type CookieJar struct {
	mu    sync.Mutex
	recs  map[string]*CookieRecord // key: name|domain|host-only|path
	seq   int64                    // creation order
	edits int64                    // changes, for a profile to write (profile.go)
}

// CookieRecord is a stored cookie.
type CookieRecord struct {
	Name, Value, Domain, Path string
	Expires                   time.Time // zero for a session cookie
	HttpOnly, Secure          bool
	SameSite                  string // "Strict", "Lax", "None" or "" (unspecified)
	HostOnly                  bool

	created    int64     // creation order (Cookie header order among equal paths)
	set        time.Time // when it got its value (zero: an earlier run)
	lastAccess time.Time
}

// Chrome's limits: name and value together, an attribute value, the
// expiry (400 days ahead at most) and the cookies kept per domain.
const (
	maxCookieSize      = 4096
	maxCookieAttribute = 1024
	maxCookieAge       = 400 * 24 * time.Hour
	maxDomainCookies   = 180
	purgedDomainTarget = 150
)

// NewCookieJar returns an empty cookie store, for an Options.HTTPClient.
func NewCookieJar() *CookieJar { return newCookieJar() }

func newCookieJar() *CookieJar { return &CookieJar{recs: map[string]*CookieRecord{}} }

func (r *CookieRecord) key() string {
	return r.Name + "|" + r.Domain + "|" + strconv.FormatBool(r.HostOnly) + "|" + r.Path
}

func (r *CookieRecord) expired(now time.Time) bool {
	return !r.Expires.IsZero() && !r.Expires.After(now)
}

// cookieAttrs is a parsed Set-Cookie string (RFC 6265bis §5.6).
type cookieAttrs struct {
	name, value string
	expires     time.Time // zero: none
	maxAge      *time.Duration
	domain      string
	hasDomain   bool
	path        string
	secure      bool
	httpOnly    bool
	sameSite    string
	partitioned bool
}

// isCookieCTL reports control characters other than HTAB, which make a
// cookie string invalid.
func isCookieCTL(b byte) bool { return b <= 0x08 || b >= 0x0A && b <= 0x1F || b == 0x7F }

func trimWSP(s string) string { return strings.Trim(s, " \t") }

// parseSetCookie parses a Set-Cookie header value or document.cookie
// string; false if it is to be ignored.
func parseSetCookie(line string) (cookieAttrs, bool) {
	var a cookieAttrs
	for i := 0; i < len(line); i++ {
		if isCookieCTL(line[i]) {
			return a, false
		}
	}
	nvp, attrs, _ := strings.Cut(line, ";")
	if name, value, ok := strings.Cut(nvp, "="); ok {
		a.name, a.value = trimWSP(name), trimWSP(value)
	} else {
		a.value = trimWSP(nvp) // a nameless cookie
	}
	// Chrome also refuses a tab inside the name or value (one around them
	// is trimmed).
	if a.name == "" && a.value == "" || len(a.name)+len(a.value) > maxCookieSize || strings.ContainsRune(a.name+a.value, '\t') {
		return a, false
	}
	for attrs != "" {
		var av string
		av, attrs, _ = strings.Cut(attrs, ";")
		name, value, _ := strings.Cut(av, "=")
		name, value = trimWSP(name), trimWSP(value)
		if len(value) > maxCookieAttribute {
			continue
		}
		switch strings.ToLower(name) {
		case "expires":
			if t, ok := parseCookieDate(value); ok {
				a.expires = t
			}
		case "max-age":
			if d, ok := parseMaxAge(value); ok {
				a.maxAge = &d
			}
		case "domain":
			if value != "" {
				a.domain, a.hasDomain = strings.ToLower(strings.TrimPrefix(value, ".")), true
			}
		case "path":
			a.path = value
		case "secure":
			a.secure = true
		case "httponly":
			a.httpOnly = true
		case "samesite":
			switch strings.ToLower(value) {
			case "strict":
				a.sameSite = "Strict"
			case "lax":
				a.sameSite = "Lax"
			case "none":
				a.sameSite = "None"
			default:
				a.sameSite = ""
			}
		case "partitioned":
			a.partitioned = true
		}
	}
	return a, true
}

// parseMaxAge parses a Max-Age value: an optionally negative integer.
func parseMaxAge(v string) (time.Duration, bool) {
	digits := strings.TrimPrefix(v, "-")
	if digits == "" {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	if v[0] == '-' {
		return -1, true
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n > int64(maxCookieAge/time.Second) {
		return maxCookieAge, true
	}
	return time.Duration(n) * time.Second, true
}

// parseCookieDate is RFC 6265bis's cookie-date algorithm (§5.1.1).
func parseCookieDate(s string) (time.Time, bool) {
	isDelim := func(c byte) bool {
		return c == 0x09 || c >= 0x20 && c <= 0x2F || c >= 0x3B && c <= 0x40 || c >= 0x5B && c <= 0x60 || c >= 0x7B && c <= 0x7E
	}
	var tokens []string
	for i := 0; i < len(s); {
		for i < len(s) && isDelim(s[i]) {
			i++
		}
		j := i
		for j < len(s) && !isDelim(s[j]) {
			j++
		}
		if j > i {
			tokens = append(tokens, s[i:j])
		}
		i = j
	}
	// digits reads 1 to max leading digits of t, followed by a non-digit
	// or the end.
	digits := func(t string, min, max int) (int, string, bool) {
		n := 0
		for n < len(t) && t[n] >= '0' && t[n] <= '9' {
			n++
		}
		if n < min || n > max {
			return 0, t, false
		}
		v, _ := strconv.Atoi(t[:n])
		return v, t[n:], true
	}
	months := []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	var haveTime, haveDay, haveMonth, haveYear bool
	var hour, minute, sec, day, month, year int
	for _, t := range tokens {
		if !haveTime {
			if h, rest, ok := digits(t, 1, 2); ok && strings.HasPrefix(rest, ":") {
				if m, rest, ok := digits(rest[1:], 1, 2); ok && strings.HasPrefix(rest, ":") {
					if s, rest, ok := digits(rest[1:], 1, 2); ok && (rest == "" || rest[0] < '0' || rest[0] > '9') {
						haveTime, hour, minute, sec = true, h, m, s
						continue
					}
				}
			}
		}
		if !haveDay {
			if d, _, ok := digits(t, 1, 2); ok {
				haveDay, day = true, d
				continue
			}
		}
		if !haveMonth && len(t) >= 3 {
			if i := slices.Index(months, strings.ToLower(t[:3])); i >= 0 {
				haveMonth, month = true, i+1
				continue
			}
		}
		if !haveYear {
			if y, _, ok := digits(t, 2, 4); ok {
				haveYear, year = true, y
				continue
			}
		}
	}
	if year >= 70 && year <= 99 {
		year += 1900
	} else if year >= 0 && year <= 69 {
		year += 2000
	}
	if !haveTime || !haveDay || !haveMonth || !haveYear || day < 1 || day > 31 || year < 1601 || hour > 23 || minute > 59 || sec > 59 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, hour, minute, sec, 0, time.UTC)
	if t.Day() != day { // Feb 31 and the like
		return time.Time{}, false
	}
	return t, true
}

// cookieSecureURL reports whether u is a secure context for cookies:
// https or wss, or a loopback host as in Chrome.
func cookieSecureURL(u *url.URL) bool {
	switch u.Scheme {
	case "https", "wss":
		return true
	}
	h := u.Hostname()
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// domainMatch is RFC 6265bis's domain-match of host against domain.
func domainMatch(host, domain string) bool {
	if host == domain {
		return true
	}
	return strings.HasSuffix(host, "."+domain) && net.ParseIP(host) == nil
}

// pathMatch is RFC 6265bis's path-match of a request path against a
// cookie path.
func pathMatch(reqPath, cookiePath string) bool {
	if reqPath == cookiePath {
		return true
	}
	if !strings.HasPrefix(reqPath, cookiePath) {
		return false
	}
	return strings.HasSuffix(cookiePath, "/") || reqPath[len(cookiePath)] == '/'
}

// cookieURLPath is the path of u cookies are matched against: its
// serialization, percent-encoding included.
func cookieURLPath(u *url.URL) string {
	p := u.EscapedPath()
	if p == "" {
		return "/"
	}
	return p
}

// defaultCookiePath is the default-path of a request path (§5.1.4).
func defaultCookiePath(p string) string {
	if p == "" || p[0] != '/' {
		return "/"
	}
	i := strings.LastIndexByte(p, '/')
	if i == 0 {
		return "/"
	}
	return p[:i]
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// store is RFC 6265bis's storage model (§5.7) for a cookie set by a
// response to (or a document at) u; http is false for document.cookie, and
// use says how close to its site the request or document is.
// It reports whether the cookie was stored (or deleted, when expired).
func (j *CookieJar) store(u *url.URL, a cookieAttrs, http bool, use siteUse) bool {
	if u == nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	now := time.Now()
	r := &CookieRecord{Name: a.name, Value: a.value, Secure: a.secure, HttpOnly: a.httpOnly, SameSite: a.sameSite}
	switch {
	case a.maxAge != nil:
		if *a.maxAge <= 0 {
			r.Expires = time.Unix(0, 0)
		} else {
			r.Expires = now.Add(*a.maxAge)
		}
	case !a.expires.IsZero():
		r.Expires = a.expires
		if limit := now.Add(maxCookieAge); r.Expires.After(limit) {
			r.Expires = limit
		}
		if !r.Expires.After(now) {
			r.Expires = time.Unix(0, 0)
		}
	}
	domain := ""
	if a.hasDomain {
		domain = a.domain
		if ps, _ := publicsuffix.PublicSuffix(domain); ps == domain {
			if domain != host {
				return false
			}
			domain = ""
		}
	}
	if domain != "" {
		if !domainMatch(host, domain) {
			return false
		}
		r.Domain = domain
	} else {
		r.Domain, r.HostOnly = host, true
	}
	if a.path != "" && a.path[0] == '/' {
		r.Path = a.path
	} else {
		r.Path = defaultCookiePath(cookieURLPath(u))
	}
	secureURL := cookieSecureURL(u)
	if r.Secure && !secureURL {
		return false
	}
	if r.HttpOnly && !http {
		return false
	}
	if r.SameSite == "None" && !r.Secure || use == crossSite && r.SameSite != "None" {
		return false
	}
	// Prefixes (case-insensitive): __Secure- needs Secure; __Host- needs
	// Secure, no Domain and Path=/; __Http- needs Secure and HttpOnly set
	// by a response. A nameless cookie may not look like one.
	if r.Name == "" {
		for _, p := range []string{"__Secure-", "__Host-", "__Http-", "__Host-Http-"} {
			if hasPrefixFold(r.Value, p) {
				return false
			}
		}
	}
	if hasPrefixFold(r.Name, "__Secure-") && !r.Secure {
		return false
	}
	if hasPrefixFold(r.Name, "__Host-") && (!r.Secure || !r.HostOnly || r.Path != "/") {
		return false
	}
	if (hasPrefixFold(r.Name, "__Http-") || hasPrefixFold(r.Name, "__Host-Http-")) && (!r.Secure || !r.HttpOnly || !http) {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	// A page without a secure context may not shadow a Secure cookie.
	if !r.Secure && !secureURL {
		for _, o := range j.recs {
			if o.Secure && o.Name == r.Name && (domainMatch(r.Domain, o.Domain) || domainMatch(o.Domain, r.Domain)) && pathMatch(r.Path, o.Path) {
				return false
			}
		}
	}
	k := r.key()
	j.seq++
	j.edits++
	r.created, r.set, r.lastAccess = j.seq, now, now
	if old := j.recs[k]; old != nil {
		if old.HttpOnly && !http {
			return false
		}
		if old.Value == r.Value { // (as Chrome: a new value makes a new cookie)
			r.created, r.set = old.created, old.set
		}
		delete(j.recs, k)
	}
	if r.expired(now) {
		return true
	}
	j.recs[k] = r
	j.evict(r.Domain, now)
	return true
}

// evict keeps a domain's cookies under Chrome's limit: past it, expired
// ones go, then the least recently used.
func (j *CookieJar) evict(domain string, now time.Time) {
	var same []*CookieRecord
	for k, r := range j.recs {
		if r.expired(now) {
			delete(j.recs, k)
			continue
		}
		if r.Domain == domain {
			same = append(same, r)
		}
	}
	if len(same) <= maxDomainCookies {
		return
	}
	slices.SortFunc(same, func(a, b *CookieRecord) int { return a.lastAccess.Compare(b.lastAccess) })
	for _, r := range same[:len(same)-purgedDomainTarget] {
		delete(j.recs, r.key())
	}
}

// matching returns the cookies to send to u in Cookie header order
// (longer paths first, then older ones), http false leaving out HttpOnly
// ones (document.cookie), and only those for a request or document this
// close to their site.
func (j *CookieJar) matching(u *url.URL, http bool, use siteUse) []*CookieRecord {
	if u == nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	path := cookieURLPath(u)
	secure := cookieSecureURL(u)
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []*CookieRecord
	for k, r := range j.recs {
		if r.expired(now) {
			delete(j.recs, k)
			continue
		}
		if r.HostOnly && host != r.Domain || !r.HostOnly && !domainMatch(host, r.Domain) {
			continue
		}
		if !pathMatch(path, r.Path) || r.Secure && !secure || r.HttpOnly && !http || !r.allowed(use, now) {
			continue
		}
		r.lastAccess = now
		cp := *r
		out = append(out, &cp)
	}
	slices.SortFunc(out, func(a, b *CookieRecord) int {
		if len(a.Path) != len(b.Path) {
			return len(b.Path) - len(a.Path)
		}
		return int(a.created - b.created)
	})
	return out
}

// header serializes the cookies to send to u (§5.8.3); http false is
// document.cookie's view.
func (j *CookieJar) header(u *url.URL, http bool, use siteUse) string {
	var sb strings.Builder
	for i, r := range j.matching(u, http, use) {
		if i > 0 {
			sb.WriteString("; ")
		}
		if r.Name != "" {
			sb.WriteString(r.Name)
			sb.WriteByte('=')
		}
		sb.WriteString(r.Value)
	}
	return sb.String()
}

// SetCookieString stores a cookie from a Set-Cookie header value received
// from u (http) or a document.cookie string of a document at u.
func (j *CookieJar) SetCookieString(u *url.URL, line string, http bool) bool {
	return j.setCookie(u, line, http, sameSite)
}

func (j *CookieJar) setCookie(u *url.URL, line string, http bool, use siteUse) bool {
	a, ok := parseSetCookie(line)
	return ok && j.store(u, a, http, use)
}

// CookieHeader returns the Cookie header for a request to u of its own site.
func (j *CookieJar) CookieHeader(u *url.URL) string { return j.header(u, true, sameSite) }

// SetCookies implements http.CookieJar, for cookies given as fields
// (CDP, WebDriver) or parsed by a custom client.
func (j *CookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	for _, c := range cookies {
		a := cookieAttrs{name: c.Name, value: c.Value, path: c.Path, secure: c.Secure, httpOnly: c.HttpOnly, expires: c.Expires}
		if d := strings.ToLower(strings.TrimPrefix(c.Domain, ".")); d != "" {
			a.domain, a.hasDomain = d, true
		}
		if c.MaxAge != 0 {
			d := time.Duration(c.MaxAge) * time.Second
			if c.MaxAge < 0 {
				d = -1
			}
			a.maxAge = &d
		}
		switch c.SameSite {
		case http.SameSiteLaxMode:
			a.sameSite = "Lax"
		case http.SameSiteStrictMode:
			a.sameSite = "Strict"
		case http.SameSiteNoneMode:
			a.sameSite = "None"
		}
		j.store(u, a, true, sameSite)
	}
}

// Cookies implements http.CookieJar.
func (j *CookieJar) Cookies(u *url.URL) []*http.Cookie {
	var out []*http.Cookie
	for _, r := range j.matching(u, true, sameSite) {
		out = append(out, &http.Cookie{Name: r.Name, Value: r.Value})
	}
	return out
}

// All returns every stored cookie.
func (j *CookieJar) All() []CookieRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []CookieRecord
	now := time.Now()
	for _, r := range j.recs {
		if !r.expired(now) {
			out = append(out, *r)
		}
	}
	slices.SortFunc(out, func(a, b CookieRecord) int { return int(a.created - b.created) })
	return out
}

// ForURL returns the cookies that would be sent to u.
func (j *CookieJar) ForURL(u *url.URL) []CookieRecord {
	var out []CookieRecord
	for _, r := range j.matching(u, true, sameSite) {
		out = append(out, *r)
	}
	return out
}

// Delete removes cookies by name, optionally restricted to a domain/path.
func (j *CookieJar) Delete(name, domain, path string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	domain = strings.ToLower(strings.TrimPrefix(domain, "."))
	for k, r := range j.recs {
		if r.Name == name && (domain == "" || domain == r.Domain) && (path == "" || path == r.Path) {
			delete(j.recs, k)
			j.edits++
		}
	}
}

// Clear removes every cookie.
func (j *CookieJar) Clear() {
	j.mu.Lock()
	defer j.mu.Unlock()
	clear(j.recs)
	j.edits++
}

// clearSite removes the cookies of the site that host belongs to: its
// registrable domain, or the host itself if it has none.
func (j *CookieJar) clearSite(host string) {
	site := registrable(strings.ToLower(host))
	j.mu.Lock()
	defer j.mu.Unlock()
	for k, r := range j.recs {
		if registrable(r.Domain) == site {
			delete(j.recs, k)
			j.edits++
		}
	}
}

// persistent returns the cookies a profile keeps across runs, those with
// an expiry that has not passed, in creation order, and the count of
// edits they reflect.
func (j *CookieJar) persistent() ([]CookieRecord, int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []CookieRecord
	now := time.Now()
	for _, r := range j.recs {
		if !r.Expires.IsZero() && !r.expired(now) {
			out = append(out, *r)
		}
	}
	slices.SortFunc(out, func(a, b CookieRecord) int { return cmp.Compare(a.created, b.created) })
	return out, j.edits
}

// restore adds the cookies a profile kept, in their creation order.
func (j *CookieJar) restore(recs []CookieRecord) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	for _, r := range recs {
		if r.expired(now) {
			continue
		}
		j.seq++
		r.created = j.seq
		if r.lastAccess.IsZero() {
			r.lastAccess = now
		}
		j.recs[r.key()] = &r
	}
}

// editCount is the count of changes made to the cookies.
func (j *CookieJar) editCount() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.edits
}

// Jar returns the browser's cookie store (nil if a custom client without
// a scout jar was supplied).
func (b *Browser) Jar() *CookieJar {
	if b.jar != nil {
		return b.jar
	}
	j, _ := b.client.Jar.(*CookieJar)
	return j
}

func (b *Browser) isHTTPOnly(u *url.URL, name string) bool {
	j := b.Jar()
	if j == nil {
		return false
	}
	for _, r := range j.matching(u, true, sameSite) {
		if r.Name == name && r.HttpOnly {
			return true
		}
	}
	return false
}

// cookieTransport sends and stores the browser's cookies on every request
// of its HTTP client, redirects and WebSocket handshakes included, from
// the raw headers. The request's context (cookieRequest) says which.
type cookieTransport struct {
	next http.RoundTripper
	jar  *CookieJar
}

// cookieRequest says which cookies a request and its redirects send and
// store; a request without one has them all.
type cookieRequest struct {
	// omit leaves them out (fetch's credentials "omit"). In mode
	// "same-origin", own is the origin that gets some, and omit is set for
	// good once a redirect leaves it.
	omit bool
	own  string
	site *cookieSite // samesite.go
	// notes gets what the console should know of the response. Without it,
	// the response can't clear data (clear_site_data.go).
	notes *consoleNotes
}

type cookieRequestKey struct{}

// cookies returns ctx for r and its redirects.
func (r *resourceRequest) cookies(ctx context.Context) context.Context {
	c := &cookieRequest{omit: r.noCookie, own: r.ownCookies, site: r.site, notes: &consoleNotes{}}
	if c.site == nil && r.client != nil {
		c.site = &r.client.cookies
	}
	if r.mode != "navigate" {
		c.notes.client = cmp.Or(r.client, r.owner)
	}
	return context.WithValue(ctx, cookieRequestKey{}, c)
}

// requestCookies is what ctx says of the cookies of a request to u.
func requestCookies(ctx context.Context, u *url.URL) (site *cookieSite, omit bool) {
	c, _ := ctx.Value(cookieRequestKey{}).(*cookieRequest)
	if c == nil {
		return nil, false
	}
	c.omit = c.omit || c.own != "" && urlOrigin(u) != c.own
	return c.site, c.omit
}

// sameOriginCookies has a request made by a document of an origin send
// cookies to that alone (credentials mode "same-origin").
func (r *resourceRequest) sameOriginCookies(origin string) {
	r.ownCookies = origin // keep the credentials mode for a service worker
	if urlOrigin(r.url) != origin {
		r.noCookie = true
	}
}

func (t *cookieTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	site, omit := requestCookies(req.Context(), req.URL)
	if omit {
		return next.RoundTrip(req)
	}
	if h := t.jar.header(req.URL, true, site.use(req.URL, req.Method)); h != "" {
		req = req.Clone(req.Context())
		if old := req.Header.Get("Cookie"); old != "" {
			h = old + "; " + h
		}
		req.Header.Set("Cookie", h)
	}
	resp, err := next.RoundTrip(req)
	if err == nil {
		for _, line := range resp.Header.Values("Set-Cookie") {
			t.jar.setCookie(req.URL, line, true, site.setUse(req.URL))
		}
	}
	return resp, err
}
