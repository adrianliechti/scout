package browser

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SameSite cookies (RFC 6265bis §5.2 and §8.8), as Chrome applies them:
// a request that another site had a part in goes without the cookies that
// are meant for their own site. testdata/samesite has what Chrome does.

// cookieSite is what decides whether requests are of the same site as the
// document that makes them. Sites are siteOf's, "null" and "" an opaque
// origin's. The zero value never has a same-site request; a nil cookieSite
// is the browser's own request, which has every cookie.
type cookieSite struct {
	// party is the "site for cookies": the site of the page in the address
	// bar, if every document from there down to the one that asks is of
	// that site ("" otherwise).
	party string
	// asker is the site of the document that asks, "" for a navigation the
	// user started.
	asker string
	// top is set for a navigation of a page itself, whose site for cookies
	// is that of the URL it goes to, through every redirect.
	top bool
	// above is the site of the page in the address bar, whatever is in
	// between ("" for a navigation of the page itself).
	above string
}

// topSite is the site of the page that a request to u is for.
func (s *cookieSite) topSite(u *url.URL) string {
	if s == nil || s.top || s.above == "" {
		return siteOf(u)
	}
	return s.above
}

// storageKey is the storage key that u's origin has there (Context.storageKey).
func (s *cookieSite) storageKey(u *url.URL) string {
	site := siteOf(u)
	if s == nil || s.top || s.party == site && s.topSite(u) == site {
		return urlOrigin(u)
	}
	return urlOrigin(u) + " ^" + s.topSite(u)
}

// siteUse is how close to its site a request is.
type siteUse uint8

const (
	crossSite  siteUse = iota // SameSite=None only
	postedFrom                // another site navigated the page here with a POST
	linkedFrom                // or with a method that is safe
	sameSite                  // every cookie
)

// laxPost is the age up to which a cookie without a SameSite attribute goes
// with a POST that another site navigates the page with. Logins that such a
// POST completes need it (Chrome's "Lax+POST").
const laxPost = 2 * time.Minute

// cookieOrigin is a serialized origin's site for a cookieSite.
func cookieOrigin(o string) string {
	if u, err := url.Parse(o); err == nil && o != "null" && o != "" {
		return siteOf(u)
	}
	return "null"
}

// originURL stands for a serialized origin as a request's initiator, nil
// for the user's own requests.
func originURL(o string) *url.URL {
	if o == "" {
		return nil
	}
	if u, err := url.Parse(o); err == nil && o != "null" {
		return u
	}
	return aboutBlankURL
}

// use is how close to its site a request to u is.
func (s *cookieSite) use(u *url.URL, method string) siteUse {
	if s == nil {
		return sameSite
	}
	site := siteOf(u)
	switch {
	case !s.top && s.party != site:
		return crossSite
	case s.asker == site || s.top && s.asker == "":
		return sameSite
	case !s.top:
		return crossSite
	}
	switch method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return linkedFrom
	}
	return postedFrom
}

// setUse is use for the cookies that a response sets: a page's own document
// sets any.
func (s *cookieSite) setUse(u *url.URL) siteUse {
	if s != nil && s.top {
		return sameSite
	}
	return s.use(u, "")
}

// allowed reports whether a cookie is for requests this close to its site.
func (r *CookieRecord) allowed(use siteUse, now time.Time) bool {
	switch r.SameSite {
	case "None":
		return true
	case "Strict":
		return use == sameSite
	case "":
		if use == postedFrom {
			return now.Sub(r.set) <= laxPost
		}
	}
	return use >= linkedFrom
}

// joinSite makes c, a new document shown in f (nil: the page itself) or a
// worker (of a realm with the site owner), part of the site for cookies of
// what it is in, and gives it its storage. Its origin is known by then.
func (c *Context) joinSite(f *frame, owner *cookieSite) {
	site := cookieOrigin(c.origin())
	s := cookieSite{party: site, asker: site}
	if f != nil && f.parent != nil && f.parent.ctx != nil {
		owner = &f.parent.ctx.cookies
	}
	if site == "null" || owner != nil && owner.party != site {
		s.party = ""
	}
	s.above = site
	if owner != nil {
		s.above = owner.above
	} else if c.worker != nil && c.worker.service != nil {
		if _, top, ok := strings.Cut(c.storageKey(), " ^"); ok {
			s.above = top
		}
	}
	c.cookies = s
	c.joinStorage()
}

// cookieUse is how close the document is to its own site: whether its
// scripts use the site's cookies.
func (c *Context) cookieUse() siteUse { return c.cookies.use(c.url, "") }

// asked has a navigation use cookies as one that src asked for, or, src nil,
// a page of the origin askedBy ("": the user). in is the document with the
// frame it navigates, nil for a page itself, and shown what it replaces. A
// history entry is shown again as it was asked for first, and so is what
// the user reloads.
func (req *navRequest) asked(src, in, shown *Context) {
	switch {
	case req.histEntry != nil:
		req.askedBy = req.histEntry.askedBy
	case src != nil:
		req.askedBy = src.origin()
	case req.reload && shown != nil:
		if e := shown.histFor().current(); e != nil {
			req.askedBy = e.askedBy
		}
	}
	req.cookies = cookieSite{top: in == nil}
	if in != nil {
		req.cookies.party, req.cookies.above = in.cookies.party, in.cookies.above
	}
	if req.askedBy != "" {
		req.cookies.asker = cookieOrigin(req.askedBy)
	}
	if src == nil || req.histEntry != nil {
		req.initiatorURL = originURL(req.askedBy) // (Sec-Fetch-Site)
	}
}
