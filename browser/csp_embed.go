package browser

import (
	"net/http"
	"net/url"
	"strings"
)

// requiredCSP snapshots the iframe's policy on navigation. A descendant
// can tighten the policy required by its parent, but cannot remove it.
// https://w3c.github.io/webappsec-cspee/#required-csp
func (f *frame) requiredCSP(in *Context) *cspPolicy {
	if in == nil || f.element == nil || in.page.tab().bypassCSP.Load() {
		return nil
	}
	parent := in.policy().required
	if !isHTMLTag(f.element, "iframe") {
		return parent
	}
	p := parseRequiredCSP(attr(f.element, "csp"))
	if p == nil {
		return parent
	}
	p.self = in.siteURL()
	if parent != nil && !parent.subsumes([]*cspPolicy{p}, p.self) {
		return parent
	}
	return p
}

// Unlike a response header, the attribute must be a single serialized
// policy. Validate the whole string before it can become a request header.
func parseRequiredCSP(value string) *cspPolicy {
	if len(value) == 0 || len(value) > 4096 {
		return nil
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b < ' ' && b != '\t' || b > '~' || b == ',' {
			return nil
		}
	}
	for d := range strings.SplitSeq(value, ";") {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		name := strings.Fields(d)[0]
		for _, r := range name {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return nil
			}
		}
	}
	p := parseCSPPolicy(value, false)
	if p == nil || p.directive("report-uri", "report-to") != nil {
		return nil
	}
	return p
}

// A response must either enforce a sufficiently restrictive policy itself
// or give the embedder permission to add the required policy. Decide before
// reporting completion, including for downloads and 204/205 responses.
// Only the navigation's own policy container gets the added restriction.
func (r *resourceRequest) checkRequiredCSP(res *resourceResponse) error {
	if r.nav == nil || r.nav.required == nil {
		return nil
	}
	required := *r.nav.required
	required.self = res.url
	d := readDocumentHeaders(res)
	if !required.subsumes(d.policy.csp, res.url) {
		if !allowsEmbeddedCSP(res.url, res.headers, r.nav.embedderOrigin) {
			return errFraming
		}
		d.policy.csp = append(d.policy.csp, &required)
	}
	d.policy.required = &required
	res.document = d
	return nil
}

func allowsEmbeddedCSP(u *url.URL, h http.Header, origin string) bool {
	if inheritsPolicy(u) {
		return true
	}
	v := h.Values("Allow-CSP-From")
	if len(v) != 1 {
		return false
	}
	value := strings.TrimSpace(v[0])
	return value == "*" || origin != "" && origin != "null" && value == origin
}
