package proxy

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"html/template"
	"net/http"
	"path"
	"strings"

	"github.com/adrianliechti/scout/internal/engine"
)

//go:embed web
var web embed.FS

// assets are the viewer's files, by name. They are served below a path that
// changes with them, so that browsers can keep them.
var (
	assets     = map[string][]byte{"page.js": []byte(engine.PageJS)}
	viewerPage []byte
	homePage   *template.Template
)

func init() {
	sum := sha256.New()
	sum.Write(assets["page.js"])
	for _, name := range []string{"viewer.js", "viewer.css"} {
		data, err := web.ReadFile("web/" + name)
		if err != nil {
			panic(err)
		}
		assets[name] = data
		sum.Write(data)
	}
	version := hex.EncodeToString(sum.Sum(nil)[:8])
	page, err := web.ReadFile("web/viewer.html")
	if err != nil {
		panic(err)
	}
	viewerPage = []byte(strings.ReplaceAll(string(page), "{{assets}}", own+version))
	homePage = template.Must(template.ParseFS(web, "web/home.html"))
}

// serveSite answers a browser's request to a site. Nothing here asks the
// site: its pages load in the tab that the viewer opens.
func (s *Server) serveSite(w http.ResponseWriter, r *http.Request, o origin) {
	if o.host == home.host {
		s.serveHome(w, r)
		return
	}
	protect(w, o)
	if name, ok := strings.CutPrefix(r.URL.Path, own); ok {
		switch {
		case r.Method != http.MethodGet:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		case name == "session":
			s.finishSession(w, r, o)
		case name == "socket":
			s.serveSocket(w, r, o)
		default:
			serveAsset(w, r, path.Base(name))
		}
		return
	}
	switch {
	case r.Header.Get("Sec-Purpose") != "" || r.Header.Get("Purpose") == "prefetch":
		// (a page the user may never open doesn't get a tab)
		w.WriteHeader(http.StatusServiceUnavailable)
	case !opensPage(r):
		http.Error(w, "Scout loads the contents of pages itself", http.StatusForbidden)
	case s.session(r, o) == "":
		s.startSession(w, r, o)
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(viewerPage)
	}
}

// opensPage reports whether a browser makes r to open a page in a tab. On
// http sites browsers don't tell what a request is for, but what they
// accept.
func opensPage(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "" {
		return dest == "document"
	}
	return strings.HasPrefix(r.Header.Get("Accept"), "text/html")
}

// protect sets the limits of what is served at o: the viewer runs its own
// script only, talks to the proxy only, and can't use the computer's
// devices, even if a page found a way into it.
func protect(w http.ResponseWriter, o origin) {
	h := w.Header()
	socket := strings.Replace(o.scheme, "http", "ws", 1) + "://" + o.host
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src data:; connect-src 'self' "+socket+
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types 'none'")
	h.Set("Permissions-Policy", permissions)
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
}

// permissions turns off what reaches devices and the computer. The clipboard
// stays on for the viewer, which gets and gives no more than Options allow
// (tab.go).
var permissions = func() string {
	off := strings.Fields(`accelerometer autoplay bluetooth camera clipboard-read compute-pressure display-capture
		encrypted-media gamepad geolocation gyroscope hid idle-detection local-fonts magnetometer microphone midi
		payment picture-in-picture publickey-credentials-create publickey-credentials-get screen-wake-lock serial
		storage-access usb window-management xr-spatial-tracking`)
	return strings.Join(off, "=(), ") + "=(), clipboard-write=(self), fullscreen=(self)"
}()

func serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	data, ok := assets[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	kind := "text/javascript; charset=utf-8"
	if path.Ext(name) == ".css" {
		kind = "text/css; charset=utf-8"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

// serveHome serves the proxy's own site, which a browser reaches at home
// through the proxy or at the proxy's address: the CA to import, and how to
// set up a browser.
func (s *Server) serveHome(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	conn, _ := r.Context().Value(connKey{}).(*sniffConn)
	switch {
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	case r.URL.Path == "/session" && conn != nil && conn.secure && newOrigin("https", r.Host) == home:
		s.serveSession(w, r)
	case r.URL.Path == "/ca.crt":
		h.Set("Content-Type", "application/x-x509-ca-cert")
		h.Set("Content-Disposition", `attachment; filename="scout-proxy-ca.crt"`)
		_, _ = w.Write(s.ca.pem())
	case r.URL.Path == "/":
		h.Set("Content-Type", "text/html; charset=utf-8")
		_ = homePage.Execute(w, struct{ Fingerprint string }{s.ca.fingerprint()})
	default:
		http.NotFound(w, r)
	}
}
