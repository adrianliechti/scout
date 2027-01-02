package proxy

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// An origin is a site's: its scheme and its host, with the port if it is not
// the scheme's.
type origin struct{ scheme, host string }

func newOrigin(scheme, host string) origin {
	host = strings.ToLower(host)
	return origin{scheme, strings.TrimSuffix(host, map[string]string{"http": ":80", "https": ":443"}[scheme])}
}

func (o origin) String() string { return o.scheme + "://" + o.host }

// The proxy is a site of its own in the browser, whose name exists only
// there.
const homeHost = "scout.internal"

var home = origin{"https", homeHost}

// own is the path of what the proxy serves on every site for its viewer.
const own = "/.scout/"

// A browser sends cookies to the site that set them, and every site is the
// proxy's to answer for. So each has the session token of the browser's
// profile in a cookie, and the proxy's own site has the first: a site
// without one sends the browser there, and it comes back with one.
//
//	site/page             no token: set a state, go to
//	home/session          has or makes the profile, goes to
//	site/.scout/session   with the site's token: takes it if the state is
//	                      the one it set, goes to
//	site/page
//
// The state keeps anyone else from signing a browser in to their profile
// with a link. Browsers clear these cookies as they do others: then, and in
// a private window, the browser has a new profile.
const (
	sessionCookie = "scout-session"
	stateCookie   = "scout-state"
	// (browsers keep a cookie for 400 days at most)
	sessionLifetime = 400 * 24 * time.Hour
)

func setCookie(w http.ResponseWriter, o origin, name, value string, lifetime time.Duration) {
	c := &http.Cookie{Name: cookieName(o, name), Value: value, Path: "/", MaxAge: int(lifetime / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: o.scheme == "https"}
	http.SetCookie(w, c)
}

// cookieName has browsers take the cookie of an https site from that site
// only, not from one on its parent domain.
func cookieName(o origin, name string) string {
	if o.scheme == "https" {
		return "__Host-" + name
	}
	return name
}

func cookie(r *http.Request, o origin, name string) string {
	if c, err := r.Cookie(cookieName(o, name)); err == nil {
		return c.Value
	}
	return ""
}

// session returns the ID of the profile of the browser that sent r to o, ""
// if it has none.
func (s *Server) session(r *http.Request, o origin) string {
	return s.signer.verify(o.String(), cookie(r, o, sessionCookie))
}

// startSession sends a browser without a token at o for one.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, o origin) {
	state := newID()
	setCookie(w, o, stateCookie, state, time.Minute)
	redirect(w, home.String()+"/session?"+url.Values{"site": {o.String()}, "state": {state}, "to": {r.URL.RequestURI()}}.Encode())
}

// serveSession is home's part: the browser's token is here, or it gets one
// now.
func (s *Server) serveSession(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	site, ok := siteOf(q.Get("site"))
	if !ok {
		http.Error(w, "bad site", http.StatusBadRequest)
		return
	}
	id := s.session(r, home)
	if id == "" {
		id = newID()
	}
	setCookie(w, home, sessionCookie, s.signer.token(home.String(), id), sessionLifetime) // (again: it lasts from now)
	redirect(w, site.String()+own+"session?"+url.Values{"state": {q.Get("state")}, "token": {s.signer.token(site.String(), id)}, "to": {q.Get("to")}}.Encode())
}

// siteOf returns the origin written as raw, if its token is safe to send
// there: a browser has to ask the proxy for it.
func siteOf(raw string) (origin, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return origin{}, false
	}
	o := newOrigin(u.Scheme, u.Host)
	return o, o.String() == raw && shownAt(raw) != ""
}

// finishSession is the site's part: it takes the token that it asked for.
func (s *Server) finishSession(w http.ResponseWriter, r *http.Request, o origin) {
	q := r.URL.Query()
	state, token := cookie(r, o, stateCookie), q.Get("token")
	// (Of two tabs that ask at once one has the other's state: it goes on
	// with the token the other got, or asks again.)
	if state != "" && state == q.Get("state") && s.signer.verify(o.String(), token) != "" {
		setCookie(w, o, sessionCookie, token, sessionLifetime)
	}
	to := q.Get("to")
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, own) {
		to = "/"
	}
	redirect(w, o.String()+to)
}

// redirect goes to u, which isn't shortened as http.Redirect does.
func redirect(w http.ResponseWriter, u string) {
	w.Header().Set("Location", u)
	w.WriteHeader(http.StatusFound)
}

// shownAt returns the address the browser shows for a page at raw, or "" if
// it can't show it: one that isn't a web page's, one of the proxy's own, or
// one that browsers connect to without the proxy, which a page mustn't send
// the user's browser to. (The viewer checks the last once more, as the
// browser reads the address.)
func shownAt(raw string) string {
	u, err := browser.ParseURL(raw, nil)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || strings.HasPrefix(u.Path, own) {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == homeHost || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if addr, ok := netip.AddrFromSlice(ip); ok && localAddress(addr.Unmap()) {
			return ""
		}
	}
	u.User = nil
	return u.String()
}

// localAddress reports whether addr is the computer's own or of its link.
func localAddress(addr netip.Addr) bool {
	return addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsMulticast()
}
