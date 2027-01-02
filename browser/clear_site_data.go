package browser

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// The Clear-Site-Data header (its standard, as Chrome follows it): a server
// has the browser forget what an origin keeps here, as when a user signs out.
// A response waits until that is done, redirects too. It clears
//
//   - "cookies": those of the whole site (the registrable domain);
//   - "cache": the origin's responses in the HTTP cache, for the site of the
//     page that asks;
//   - "storage": what the origin keeps for scripts (Web Storage, databases,
//     caches, files), with its service workers, which go at once. A frame of
//     another site has storage of its own in each page, and clears only that;
//   - "clientHints", which the first two clear as well: what the origin asked
//     to be told of the browser;
//   - "*": all of these.
//
// Only the network's responses count, of secure origins, and for requests that
// may change cookies.

// siteData is a set of the types that the header names.
type siteData uint8

const (
	siteCookies siteData = 1 << iota
	siteStorage
	siteCache
	siteHints
)

var siteDataTypes = []string{`"cookies"`, `"storage"`, `"cache"`, `"clientHints"`}

// parseSiteData reads the header's list. note gets Chrome's messages for the
// console.
func parseSiteData(header string, note func(level, text string)) siteData {
	if strings.ContainsFunc(header, func(r rune) bool { return r > 127 }) {
		note("warning", "Must only contain ASCII characters.")
		return 0
	}
	var set siteData
	var names []string
	add := func(i int) {
		if set&(1<<i) == 0 {
			set |= 1 << i
			names = append(names, siteDataTypes[i])
		}
	}
	all := false
	for t := range strings.SplitSeq(header, ",") {
		switch t = strings.Trim(t, " \t"); {
		case t == "":
		case t == `"*"`:
			all = true
		case slices.Contains(siteDataTypes, t):
			add(slices.Index(siteDataTypes, t))
		default:
			note("warning", "Unrecognized type: "+t+".")
		}
	}
	if all {
		for i := range siteDataTypes {
			add(i)
		}
	}
	if set == 0 {
		note("warning", "No recognized types specified.")
		return 0
	}
	note("info", "Cleared data types: "+strings.Join(names, ", ")+".")
	return set
}

// siteDataTransport clears what a response asks for before anyone has it. It is
// below the HTTP cache, whose responses ask for nothing, and above the
// cookies: those that the response sets go as well.
type siteDataTransport struct {
	next http.RoundTripper
	b    *Browser
}

func (t *siteDataTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	res, err := next.RoundTrip(req)
	if err == nil {
		if lines := res.Header.Values("Clear-Site-Data"); len(lines) > 0 {
			t.b.clearSiteData(req, strings.Join(lines, ", "))
		}
	}
	return res, err
}

// clearSiteData does what the response to req asks for.
func (b *Browser) clearSiteData(req *http.Request, header string) {
	c, _ := req.Context().Value(cookieRequestKey{}).(*cookieRequest)
	if c == nil || c.notes == nil {
		return // (a WebSocket's handshake)
	}
	u := req.URL
	note := func(level, text string) {
		c.notes.add(u, level, "Clear-Site-Data header on '"+u.String()+"': "+text)
	}
	if !potentiallyTrustworthy(u) {
		note("error", "Not supported for insecure origins.")
		return
	}
	if _, omit := requestCookies(req.Context(), u); omit {
		note("error", "The request's credentials mode prohibits modifying cookies and other local data.")
		return
	}
	set := parseSiteData(header, note)
	origin, key := urlOrigin(u), c.site.storageKey(u)
	if set&siteCookies != 0 {
		if jar := b.Jar(); jar != nil {
			jar.clearSite(u.Hostname())
		}
	}
	if set&siteCache != 0 && b.cache != nil {
		cr, _ := req.Context().Value(cacheCtxKey{}).(cacheRequest)
		where := []string{cr.partition}
		if top := c.site.topSite(u); key == origin || top != siteOf(u) {
			where = append(where, top)
		} // else another site is in between, and the page on top has its own
		b.cache.forget(origin, where...)
	}
	if set&siteStorage != 0 {
		b.clearStorage(key)
	}
	if set&(siteCookies|siteCache|siteHints) != 0 {
		if key == origin {
			b.mu.Lock()
			delete(b.hints, origin)
			b.mu.Unlock()
		} else if set&siteHints != 0 {
			note("warning", "It's not possible to clear the client hints cache from a third-party context.")
		}
	}
}

// clearStorage removes all that a storage key has, with its service workers.
// Any goroutine but a page's loop may call it.
func (b *Browser) clearStorage(key string) {
	b.swPurge(key) // (first: they store things, too)
	b.originStorage(key).clear()
	pages := b.Pages()
	for _, ws := range b.workers.running() {
		pages = append(pages, ws.page)
	}
	for _, p := range pages {
		p.post(func() {
			if s := p.sessionStorage[key]; s != nil {
				s.clear()
			}
			for _, c := range append([]*Context{p.ctx}, p.frameContexts()...) {
				if c == nil || c.disposed || c.nativeIfMade == nil || c.storageKey() != key {
					continue
				}
				if fn, ok := assertFunction(jsGet(c.nativeIfMade, "idbCleared")); ok { // (idb.js has run)
					_, _ = c.Call(fn, js.Undefined)
				}
			}
		})
	}
}

// consoleNotes are messages of a request for the console of a document of the
// same origin as the response: the one that asked, or for a navigation the one
// that comes of it.
type consoleNotes struct {
	client *Context // nil: a navigation

	mu   sync.Mutex
	list []consoleNote
}

type consoleNote struct{ origin, level, text string }

func (n *consoleNotes) add(u *url.URL, level, text string) {
	note := consoleNote{urlOrigin(u), level, text}
	if c := n.client; c != nil {
		c.post(func() { c.showNotes([]consoleNote{note}) })
		return
	}
	n.mu.Lock()
	n.list = append(n.list, note)
	n.mu.Unlock()
}

func (n *consoleNotes) all() []consoleNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.list)
}

// showNotes is called on c's loop.
func (c *Context) showNotes(list []consoleNote) {
	for _, n := range list {
		if !c.disposed && n.origin == c.origin() {
			c.consoleMessage(n.level, n.text)
		}
	}
}
