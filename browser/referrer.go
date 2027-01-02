package browser

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Referrer source and policy of a document's requests (Fetch "determine
// request's referrer", Referrer Policy).

// referrerSource returns the URL requests of c's document report as their
// referrer source: an iframe srcdoc document uses its container document's.
func (c *Context) referrerSource() *url.URL {
	d := c
	for i := 0; i < 32 && d.url.String() == "about:srcdoc"; i++ {
		f := d.bctx()
		if f == nil || f.owner == nil {
			break
		}
		d = f.owner
	}
	return referrerURL(d.url)
}

func referrerURL(u *url.URL) *url.URL {
	if u == nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	ref := *u
	ref.Fragment, ref.RawFragment, ref.User = "", "", nil
	if ref.Path == "" {
		ref.Path = "/"
	}
	return &ref
}

var referrerPolicySet = map[string]bool{
	"no-referrer": true, "no-referrer-when-downgrade": true, "same-origin": true, "origin": true,
	"strict-origin": true, "origin-when-cross-origin": true, "strict-origin-when-cross-origin": true,
	"unsafe-url": true,
}

// The last recognized token wins, including across multiple fields.
// On a redirect an absent or unrecognized policy keeps the previous one.
func responseReferrerPolicy(h http.Header, policy string) string {
	for _, field := range h.Values("Referrer-Policy") {
		for value := range strings.SplitSeq(field, ",") {
			if v := strings.ToLower(strings.TrimSpace(value)); referrerPolicySet[v] {
				policy = v
			}
		}
	}
	return policy
}

// referrerPolicy returns the response policy with any <meta name=referrer>
// overrides. A srcdoc document inherits its container's policy by default.
func (c *Context) referrerPolicy() string {
	if !c.refPolicy.ok {
		c.refPolicy.value = c.findReferrerPolicy()
		c.refPolicy.ok = true
	}
	if c.refPolicy.value == "" && c.url.Scheme == "about" && c.url.Opaque == "srcdoc" {
		if f := c.bctx(); f != nil && f.owner != nil && f.owner != c {
			return f.owner.referrerPolicy()
		}
	}
	return c.refPolicy.value
}

func (c *Context) findReferrerPolicy() string {
	policy := c.headerReferrer
	walkDescendants(c.doc, func(n *html.Node) bool {
		if isTag(n, "meta") && strings.EqualFold(strings.TrimSpace(attr(n, "name")), "referrer") {
			v := strings.ToLower(strings.TrimSpace(attr(n, "content")))
			switch v { // legacy keywords
			case "never":
				v = "no-referrer"
			case "default":
				v = "strict-origin-when-cross-origin"
			case "always":
				v = "unsafe-url"
			case "origin-when-crossorigin":
				v = "origin-when-cross-origin"
			}
			if referrerPolicySet[v] {
				policy = v
			}
		}
		return true
	})
	return policy
}

// referrerTo is the referrer a request of c's document to u sends: its URL
// under its referrer policy (by default strict-origin-when-cross-origin:
// the origin alone to other origins, as Chrome sends).
func (c *Context) referrerTo(u *url.URL) string {
	if u == nil {
		return ""
	}
	return referrerFor(c.referrerPolicy(), c.referrerSource(), u)
}

// Capture the policy and source on the document's event loop. The loader
// applies the policy to each hop without holding on to a live document.
type navigationReferrer struct {
	source *url.URL
	policy string
}

func (c *Context) navigationReferrer(n *html.Node) navigationReferrer {
	source := c.referrerSource()
	if n != nil && hasToken(attr(n, "rel"), "noreferrer") {
		return navigationReferrer{policy: "no-referrer"}
	}
	if source == nil {
		return navigationReferrer{}
	}
	var policy string
	if n != nil && !isTag(n, "form") {
		policy = strings.ToLower(attr(n, "referrerpolicy"))
	}
	if !referrerPolicySet[policy] {
		policy = c.referrerPolicy()
	}
	return navigationReferrer{source: source, policy: policy}
}

// referrerFor applies policy to the referrer source for a request to target.
func referrerFor(policy string, source, target *url.URL) string {
	if source == nil || policy == "no-referrer" {
		return ""
	}
	src := urlOrigin(source)
	same := src == urlOrigin(target)
	origin := src + "/"
	full := source.String()
	if len(full) > 4096 {
		full = origin
	}
	switch policy {
	case "unsafe-url":
		return full
	case "origin":
		return origin
	case "same-origin":
		if same {
			return full
		}
		return ""
	case "origin-when-cross-origin":
		if same {
			return full
		}
		return origin
	}
	if !same && potentiallyTrustworthy(source) && !potentiallyTrustworthy(target) {
		return ""
	}
	// strict-origin, no-referrer-when-downgrade, or the default
	// strict-origin-when-cross-origin.
	if policy == "strict-origin" || !same && policy != "no-referrer-when-downgrade" {
		return origin
	}
	return full
}

// A redirect can further restrict the referrer, but cannot recover a path
// or URL already stripped on an earlier hop. net/http would otherwise send
// the redirecting URL itself.
func redirectReferrer(next, prev *http.Request, policy string) string {
	policy = responseReferrerPolicy(next.Response.Header, policy)
	source, _ := url.Parse(prev.Referer())
	if ref := referrerFor(policy, referrerURL(source), next.URL); ref != "" {
		next.Header.Set("Referer", ref)
	} else {
		next.Header.Del("Referer")
	}
	return policy
}
