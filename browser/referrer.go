package browser

import (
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
	return &ref
}

var referrerPolicySet = map[string]bool{
	"no-referrer": true, "no-referrer-when-downgrade": true, "same-origin": true, "origin": true,
	"strict-origin": true, "origin-when-cross-origin": true, "strict-origin-when-cross-origin": true,
	"unsafe-url": true,
}

// referrerPolicy returns the document's referrer policy from its
// <meta name=referrer> elements ("" is the default); srcdoc documents
// inherit their container's.
func (c *Context) referrerPolicy() string {
	if c.refPolicy.ok && c.refPolicy.version == c.mutationVersion {
		return c.refPolicy.value
	}
	policy := c.findReferrerPolicy()
	c.refPolicy.value, c.refPolicy.version, c.refPolicy.ok = policy, c.mutationVersion, true
	return policy
}

func (c *Context) findReferrerPolicy() string {
	policy := ""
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
	if policy == "" && c.url.String() == "about:srcdoc" {
		if f := c.bctx(); f != nil && f.owner != nil && f.owner != c {
			return f.owner.referrerPolicy()
		}
	}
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
	if source == nil {
		return ""
	}
	downgrade := source.Scheme == "https" && target.Scheme != "https"
	same := urlOrigin(source) == urlOrigin(target)
	origin := urlOrigin(source) + "/"
	switch policy {
	case "no-referrer":
		return ""
	case "unsafe-url":
		return source.String()
	case "origin":
		return origin
	case "same-origin":
		if same {
			return source.String()
		}
		return ""
	case "strict-origin":
		if downgrade {
			return ""
		}
		return origin
	case "origin-when-cross-origin":
		if same {
			return source.String()
		}
		return origin
	case "no-referrer-when-downgrade":
		if downgrade {
			return ""
		}
		return source.String()
	}
	return strictOriginReferrer(source, target)
}
