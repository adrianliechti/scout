package browser

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"net/url"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Content Security Policy Level 3: parsing policies and matching requests,
// inline code and URLs against them. What asks (requests, script elements,
// eval...) is in security_policy.go.

// cspPolicy is one policy of a Content-Security-Policy header or <meta>.
type cspPolicy struct {
	directives []*cspDirective
	text       string   // as served: an event's originalPolicy
	reportOnly bool     // Content-Security-Policy-Report-Only
	self       *url.URL // what 'self' stands for; nil: an opaque origin
	reportURIs []string
}

// cspDirective is a directive of a policy.
type cspDirective struct {
	name    string
	text    string // as messages show it: "script-src 'self'"
	sources cspSources
	sandbox sandboxFlags // of the sandbox directive
}

// cspSources is a directive's source list.
type cspSources struct {
	urls   []cspSource
	nonces []string
	hashes []cspHash

	star, self             bool
	inline, hashAttributes bool // 'unsafe-inline', 'unsafe-hashes'
	eval, wasmEval         bool // 'unsafe-eval', 'wasm-unsafe-eval'
	strictDynamic, sample  bool // 'strict-dynamic', 'report-sample'
}

// cspSource is a scheme-source ("https:") or a host-source
// ("https://*.example.com:*/path/").
type cspSource struct {
	scheme, host, port, path string
	subdomains               bool // *.host
	anyHost                  bool // https://*
}

type cspHash struct {
	alg string // sha256, sha384 or sha512
	sum string // standard base64
}

// parseCSP parses the policies of header values (or of a <meta> element's
// content). self is the URL of the document that they are for.
func parseCSP(values []string, self *url.URL, reportOnly bool) []*cspPolicy {
	var out []*cspPolicy
	for _, v := range values {
		for _, text := range strings.Split(v, ",") {
			if p := parseCSPPolicy(text, reportOnly); p != nil {
				p.self = self
				out = append(out, p)
			}
		}
	}
	return out
}

func parseCSPPolicy(text string, reportOnly bool) *cspPolicy {
	p := &cspPolicy{text: strings.TrimSpace(text), reportOnly: reportOnly}
	for _, t := range strings.Split(text, ";") {
		f := strings.Fields(t)
		if len(f) == 0 || strings.ContainsFunc(t, func(r rune) bool { return r >= 0x80 }) {
			continue
		}
		name := strings.ToLower(f[0])
		if p.directive(name) != nil {
			continue // a duplicate: the first one counts
		}
		d := &cspDirective{name: name, text: strings.Join(append([]string{name}, f[1:]...), " ")}
		switch name {
		case "sandbox":
			d.sandbox = parseSandbox(strings.Join(f[1:], " "))
		case "report-uri":
			p.reportURIs = f[1:]
		default:
			d.sources = parseCSPSources(f[1:])
		}
		p.directives = append(p.directives, d)
	}
	if len(p.directives) == 0 {
		return nil
	}
	return p
}

// directive returns the first of the named directives that p has.
func (p *cspPolicy) directive(names ...string) *cspDirective {
	for _, name := range names {
		for _, d := range p.directives {
			if d.name == name {
				return d
			}
		}
	}
	return nil
}

func parseCSPSources(tokens []string) (s cspSources) {
	for _, t := range tokens {
		l := strings.ToLower(t)
		switch l {
		case "'none'": // (it matches nothing, and is ignored next to others)
		case "*":
			s.star = true
		case "'self'":
			s.self = true
		case "'unsafe-inline'":
			s.inline = true
		case "'unsafe-hashes'":
			s.hashAttributes = true
		case "'unsafe-eval'":
			s.eval = true
		case "'wasm-unsafe-eval'":
			s.wasmEval = true
		case "'strict-dynamic'":
			s.strictDynamic = true
		case "'report-sample'":
			s.sample = true
		default:
			if n, quoted := strings.CutSuffix(t, "'"); quoted && strings.HasPrefix(t, "'") {
				alg, v, _ := strings.Cut(n[1:], "-")
				switch alg = strings.ToLower(alg); alg {
				case "nonce":
					if v != "" {
						s.nonces = append(s.nonces, v)
					}
				case "sha256", "sha384", "sha512":
					s.hashes = append(s.hashes, cspHash{alg, standardBase64(v)})
				}
			} else if u, ok := parseCSPSource(t); ok {
				s.urls = append(s.urls, u)
			}
		}
	}
	return s
}

func standardBase64(s string) string {
	s = strings.TrimRight(s, "=")
	return strings.ReplaceAll(strings.ReplaceAll(s, "-", "+"), "_", "/")
}

func parseCSPSource(t string) (s cspSource, ok bool) {
	validScheme := func(s string) bool {
		return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.')
		})
	}
	if v, is := strings.CutSuffix(t, ":"); is {
		s.scheme = strings.ToLower(v)
		return s, validScheme(s.scheme)
	}
	if scheme, rest, is := strings.Cut(t, "://"); is {
		if s.scheme = strings.ToLower(scheme); !validScheme(s.scheme) {
			return s, false
		}
		t = rest
	}
	host := t
	if i := strings.IndexByte(t, '/'); i >= 0 {
		host, s.path = t[:i], t[i:]
		if i := strings.IndexAny(s.path, "?#"); i >= 0 {
			s.path = s.path[:i]
		}
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") {
		host, s.port = host[:i], host[i+1:]
		if s.port == "" || s.port != "*" && strings.Trim(s.port, "0123456789") != "" {
			return s, false
		}
	}
	host = strings.ToLower(host)
	switch {
	case host == "*":
		s.anyHost = true
	case strings.HasPrefix(host, "*."):
		s.subdomains, s.host = true, host[1:]
	default:
		s.host = host
	}
	return s, (s.anyHost || s.host != "") && !strings.ContainsAny(s.host, "*'\"")
}

var defaultPorts = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}

// portOf is u's port, or its scheme's default one.
func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return defaultPorts[u.Scheme]
}

// cspSchemeMatches reports whether the scheme allowed also allows scheme: a
// more secure version of a protocol is, and a page's own scheme (own: the
// source names none) allows WebSockets too.
func cspSchemeMatches(allowed, scheme string, own bool) bool {
	switch {
	case allowed == scheme, allowed == "http" && scheme == "https", allowed == "ws" && scheme == "wss":
		return true
	case !own:
		return false
	}
	return allowed == "http" && (scheme == "ws" || scheme == "wss") || allowed == "https" && scheme == "wss"
}

// matches reports whether s allows u. A redirected request's path says
// nothing, or a policy would tell where another site redirects.
func (s *cspSource) matches(u, self *url.URL, redirected bool) bool {
	switch {
	case s.host == "" && !s.anyHost:
		return cspSchemeMatches(s.scheme, u.Scheme, false)
	case u.Hostname() == "":
		return false
	case s.scheme != "":
		if !cspSchemeMatches(s.scheme, u.Scheme, false) {
			return false
		}
	case self == nil || !cspSchemeMatches(self.Scheme, u.Scheme, true):
		return false
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	switch {
	case s.anyHost:
	case s.subdomains:
		if !strings.HasSuffix(host, s.host) {
			return false
		}
	case s.host != host:
		return false
	}
	port := portOf(u)
	switch s.port {
	case "*", port:
	case "":
		if port != defaultPorts[u.Scheme] {
			return false
		}
	default:
		if !(s.port == "80" && port == "443" && (u.Scheme == "https" || u.Scheme == "wss")) {
			return false
		}
	}
	if s.path == "" || s.path == "/" || redirected {
		return true
	}
	// Split first so a percent-encoded slash stays in its own segment.
	// A trailing slash permits descendants of that directory.
	want, got := s.path, u.EscapedPath()
	for {
		a, more, slash := strings.Cut(want, "/")
		b, rest, sep := strings.Cut(got, "/")
		if slash != sep || a != b && percentDecode(a) != percentDecode(b) {
			return false
		}
		if more == "" {
			return true
		}
		want, got = more, rest
	}
}

// matchesSelf reports whether u is of the origin of self, or a more secure
// version of it.
func matchesSelf(u, self *url.URL) bool {
	if self == nil {
		return false
	}
	if self.Scheme != "http" && self.Scheme != "https" {
		return self.Scheme == u.Scheme && strings.EqualFold(self.Host, u.Host) && self.Scheme != "data"
	}
	if !strings.EqualFold(self.Hostname(), u.Hostname()) || !cspSchemeMatches(self.Scheme, u.Scheme, true) {
		return false
	}
	a, b := portOf(self), portOf(u)
	return a == b || a == defaultPorts[self.Scheme] && b == defaultPorts[u.Scheme]
}

// allowsURL reports whether the source list allows u.
func (s *cspSources) allowsURL(u, self *url.URL, redirected bool) bool {
	if s.star && (defaultPorts[u.Scheme] != "" || self != nil && self.Scheme == u.Scheme) {
		return true
	}
	if s.self && matchesSelf(u, self) {
		return true
	}
	return slices.ContainsFunc(s.urls, func(e cspSource) bool { return e.matches(u, self, redirected) })
}

func (s *cspSources) allowsNonce(nonce string) bool {
	return nonce != "" && slices.Contains(s.nonces, nonce)
}

// allowsHash reports whether the source list has the hash of src.
func (s *cspSources) allowsHash(src string) bool {
	sums := map[string]string{}
	return slices.ContainsFunc(s.hashes, func(h cspHash) bool {
		sum, ok := sums[h.alg]
		if !ok {
			sum = standardBase64(hashOf(h.alg, []byte(src)))
			sums[h.alg] = sum
		}
		return sum == h.sum
	})
}

// allowsIntegrity reports whether the source list has all the hashes that
// an external script's integrity attribute allows it to have.
func (s *cspSources) allowsIntegrity(integrity string) bool {
	hs := parseIntegrity(integrity)
	return len(hs) > 0 && !slices.ContainsFunc(hs, func(h cspHash) bool { return !slices.Contains(s.hashes, h) })
}

// allowsInline reports whether the source list allows all inline code of a
// kind: 'unsafe-inline' counts only without nonces and hashes.
func (s *cspSources) allowsInline(script bool) bool {
	return s.inline && len(s.nonces) == 0 && len(s.hashes) == 0 && !(script && s.strictDynamic)
}

// hashOf is the base64 hash of b.
func hashOf(alg string, b []byte) string {
	switch alg {
	case "sha256":
		h := sha256.Sum256(b)
		return base64.StdEncoding.EncodeToString(h[:])
	case "sha384":
		h := sha512.Sum384(b)
		return base64.StdEncoding.EncodeToString(h[:])
	}
	h := sha512.Sum512(b)
	return base64.StdEncoding.EncodeToString(h[:])
}

// cspFallbacks lists the directives that decide for one that a policy does
// not have, in order.
var cspFallbacks = map[string][]string{
	"default-src":     {"default-src"},
	"script-src":      {"script-src", "default-src"},
	"script-src-elem": {"script-src-elem", "script-src", "default-src"},
	"script-src-attr": {"script-src-attr", "script-src", "default-src"},
	"style-src-elem":  {"style-src-elem", "style-src", "default-src"},
	"style-src-attr":  {"style-src-attr", "style-src", "default-src"},
	"worker-src":      {"worker-src", "child-src", "script-src", "default-src"},
	"frame-src":       {"frame-src", "child-src", "default-src"},
	"connect-src":     {"connect-src", "default-src"},
	"font-src":        {"font-src", "default-src"},
	"img-src":         {"img-src", "default-src"},
	"manifest-src":    {"manifest-src", "default-src"},
	"media-src":       {"media-src", "default-src"},
	"object-src":      {"object-src", "default-src"},
	"base-uri":        {"base-uri"},
	"form-action":     {"form-action"},
	"frame-ancestors": {"frame-ancestors"},
}

// deciding is the directive of p that decides about name, or nil.
func (p *cspPolicy) deciding(name string) *cspDirective { return p.directive(cspFallbacks[name]...) }

// cspSubject is a request as its policies see it.
type cspSubject struct {
	directive  string // script-src-elem, img-src...
	nonce      string
	integrity  string
	parserMade bool // a script that the parser inserted
	redirected bool
	reported   *url.URL       // the URL that a violation is reported with, if another
	node       *html.Node     // the element that asks, if one does
	preload    *scriptReports // redirect reports for a speculative script
}

// allows reports whether p allows a request for u; if not, by is the
// directive that it violates.
func (p *cspPolicy) allows(s cspSubject, u *url.URL) (by *cspDirective, ok bool) {
	d := p.deciding(s.directive)
	if d == nil {
		return nil, true
	}
	l := &d.sources
	switch s.directive {
	case "script-src-elem":
		if l.allowsNonce(s.nonce) || l.allowsIntegrity(s.integrity) {
			return d, true
		}
		if l.strictDynamic {
			return d, !s.parserMade
		}
	case "worker-src":
		if l.strictDynamic && d.name != "worker-src" && d.name != "child-src" {
			return d, !s.parserMade
		}
	case "style-src-elem":
		if l.allowsNonce(s.nonce) {
			return d, true
		}
	}
	return d, l.allowsURL(u, p.self, s.redirected)
}

// allowsInline reports whether p allows inline code; if not, by is the
// directive that it violates.
func (p *cspPolicy) allowsInline(i inlineCode) (by *cspDirective, ok bool) {
	d := p.deciding(i.directive)
	if d == nil {
		return nil, true
	}
	l := &d.sources
	if l.allowsInline(strings.HasPrefix(i.directive, "script")) {
		return d, true
	}
	if i.element {
		if i.dynamic && i.directive == "script-src-elem" && l.strictDynamic {
			return d, true
		}
		return d, l.allowsNonce(i.nonce) || l.allowsHash(i.src)
	}
	return d, l.hashAttributes && l.allowsHash(i.src)
}

// nonceOf is the nonce of a script, style or link element. One with markup
// of a script or style in its attributes may have taken in the nonce of an
// element after it (CSP's dangling markup), and has none.
func nonceOf(n *html.Node) string {
	nonce := attr(n, "nonce")
	if nonce == "" || n.Data != "script" {
		return nonce
	}
	for _, a := range n.Attr {
		for _, s := range []string{a.Key, a.Val} {
			if s = strings.ToLower(s); strings.Contains(s, "<script") || strings.Contains(s, "<style") {
				return ""
			}
		}
	}
	return nonce
}
