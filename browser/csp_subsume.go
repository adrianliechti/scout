package browser

import (
	"net/url"
	"slices"
	"strings"
)

// subsumes reports whether the response's enforced policies, taken
// together, are at least as restrictive as the required policy. Resolve
// fallbacks separately for each directive before intersecting policies.
// https://w3c.github.io/webappsec-cspee/#subsume-policy
func (p *cspPolicy) subsumes(policies []*cspPolicy, self *url.URL) bool {
	for name := range cspFallbacks {
		if name == "default-src" {
			continue // checked through its effective directives
		}
		d := p.deciding(name)
		if d == nil {
			continue
		}
		code := strings.HasPrefix(name, "script-src") || strings.HasPrefix(name, "style-src")
		want := d.forComparison(self, name)
		var effective, inline cspSources
		found, restricted := false, false
		for _, q := range policies {
			if q.reportOnly {
				continue
			}
			got := q.deciding(name)
			if got == nil {
				continue
			}
			s := got.forComparison(self, name)
			// An unrestricted inline list doesn't constrain an inline
			// nonce or hash in another policy. For external requests
			// the token must be allowed by every list.
			if code && !want.inline && !s.inline {
				if restricted {
					inline.intersectTokens(s)
				} else {
					inline, restricted = s, true
				}
			}
			if !found {
				effective, found = s, true
			} else if !effective.intersect(s) {
				return false
			}
		}
		if !found || !want.subsumes(effective, code) || restricted && !want.acceptsTokens(inline) {
			return false
		}
	}
	if s := p.directive("sandbox"); s != nil && cspSandbox(policies)&s.sandbox != s.sandbox {
		return false
	}
	if p.directive("upgrade-insecure-requests") != nil && !slices.ContainsFunc(policies, func(q *cspPolicy) bool { return !q.reportOnly && q.directive("upgrade-insecure-requests") != nil }) {
		return false
	}
	return true
}

// Use explicit schemes, origins and ports so that an upgraded URL and
// a wildcard are compared in the same way as an ordinary host source.
func (d *cspDirective) forComparison(self *url.URL, name string) cspSources {
	s := d.sources
	script := strings.HasPrefix(name, "script-src") ||
		name == "worker-src" && d.name != "worker-src" && d.name != "child-src"
	s.inline = s.allowsInline(script)
	s.strictDynamic = s.strictDynamic && script
	raw := s.urls
	s.urls = nil
	if s.strictDynamic {
		return s
	}
	if s.star {
		for _, scheme := range []string{"http", "https", "ws", "wss", "ftp"} {
			s.urls = append(s.urls, cspSource{scheme: scheme, anyHost: true, port: "*"})
		}
	}
	add := func(u cspSource) {
		if u.host == "" && !u.anyHost {
			u.anyHost, u.port = true, "*" // a scheme source
		}
		if u.scheme == "" {
			u.scheme = self.Scheme
		}
		if u.path == "/" {
			u.path = ""
		}
		if u.port == "" {
			u.port = defaultPorts[u.scheme]
		}
		s.urls = append(s.urls, u)
		if u.scheme == "http" || u.scheme == "ws" {
			u.scheme += "s"
			if u.port == "80" {
				u.port = "443"
			}
			s.urls = append(s.urls, u)
		}
	}
	if s.self {
		add(cspSource{scheme: self.Scheme, host: strings.ToLower(self.Hostname()), port: portOf(self)})
	}
	for _, u := range raw {
		add(u)
	}
	return s
}

// A nonce authorizes particular elements within one document. The
// embedder can require use of a nonce without knowing its random value.
// Hashes, by contrast, identify the actual content.
func (s cspSources) acceptsTokens(other cspSources) bool {
	if len(other.nonces) > 0 && len(s.nonces) == 0 {
		return false
	}
	for _, h := range other.hashes {
		if !slices.Contains(s.hashes, h) {
			return false
		}
	}
	return true
}

func (s cspSources) subsumes(other cspSources, code bool) bool {
	if other.strictDynamic && !s.strictDynamic {
		return false
	}
	if code {
		if other.eval && !s.eval || other.wasmEval && !s.wasmEval && !s.eval ||
			other.inline && !s.inline || other.hashAttributes && !s.hashAttributes || !s.acceptsTokens(other) {
			return false
		}
	}
	for _, u := range other.urls {
		if !slices.ContainsFunc(s.urls, func(v cspSource) bool {
			got, ok := v.intersection(u)
			return ok && got == u
		}) {
			return false
		}
	}
	return true
}

// intersect keeps only sources allowed by both policies. Work on new
// slices because the parser's lists are shared across requests.
func (s *cspSources) intersect(other cspSources) bool {
	s.wasmEval = (s.eval || s.wasmEval) && (other.eval || other.wasmEval)
	s.eval = s.eval && other.eval
	s.strictDynamic = s.strictDynamic && other.strictDynamic
	s.intersectTokens(other)
	s.inline = s.inline && other.inline
	s.hashAttributes = s.hashAttributes && other.hashAttributes
	// Bound work for products of long source lists. If containment
	// cannot be established the embedder still needs explicit consent.
	if len(s.urls) > 0 && len(other.urls) > (1<<18)/len(s.urls) {
		return false
	}
	seen := map[cspSource]bool{}
	var out []cspSource
	for _, a := range s.urls {
		for _, b := range other.urls {
			if u, ok := a.intersection(b); ok && !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	s.urls = out
	return true
}

func (s *cspSources) intersectTokens(other cspSources) {
	s.nonces = commonSources(s.nonces, other.nonces)
	s.hashes = commonSources(s.hashes, other.hashes)
}

func commonSources[T comparable](a, b []T) []T {
	var out []T
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// Each component of the intersection must satisfy both sources. One
// policy can narrow the host while the other narrows the port or path.
func (u cspSource) intersection(v cspSource) (cspSource, bool) {
	if u.scheme != v.scheme {
		return cspSource{}, false
	}
	if u.port == "*" {
		u.port = v.port
	} else if v.port != "*" && u.port != v.port {
		return cspSource{}, false
	}
	covers := func(a, b cspSource) bool {
		return a.anyHost || a.host == b.host && a.subdomains == b.subdomains ||
			a.subdomains && strings.HasSuffix(b.host, a.host)
	}
	if covers(u, v) {
		u.host, u.anyHost, u.subdomains = v.host, v.anyHost, v.subdomains
	} else if !covers(v, u) {
		return cspSource{}, false
	}
	prefix := func(a, b string) bool {
		return a == "" || a == b || strings.HasSuffix(a, "/") && strings.HasPrefix(b, a)
	}
	if prefix(u.path, v.path) {
		u.path = v.path
	} else if !prefix(v.path, u.path) {
		return cspSource{}, false
	}
	return u, true
}
