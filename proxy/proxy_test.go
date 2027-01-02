package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// webOf is the web of a test: Options.Browser.Transport.
type webOf struct {
	mu       sync.Mutex
	handler  http.HandlerFunc
	requests []string
}

func (w *webOf) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.requests = append(w.requests, r.Method+" "+r.URL.String())
	w.mu.Unlock()
	rec := httptest.NewRecorder()
	r = r.Clone(r.Context())
	r.Host = r.URL.Host
	w.handler(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

func (w *webOf) asked() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.requests...)
}

// start serves a proxy for the test and returns its address.
func start(t *testing.T, opts Options) (*Server, *url.URL) {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, ln) }()
	t.Cleanup(sync.OnceFunc(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
		s.Close()
	}))
	return s, &url.URL{Scheme: "http", Host: ln.Addr().String()}
}

// transport is that of a browser set up with the proxy.
func transport(s *Server, proxy *url.URL) *http.Transport {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(s.CertificatePEM())
	return &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: roots}}
}

// user is a browser with the cookies it got.
func user(t *testing.T, s *Server, proxy *url.URL) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	tr := transport(s, proxy)
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Jar: jar, Transport: tr}
}

func get(t *testing.T, c *http.Client, url string, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func TestAuthority(t *testing.T) {
	dir := t.TempDir()
	a, err := openAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(a.cert)
	for _, host := range []string{"example.com", "192.0.2.1", "2001:db8::1", strings.Repeat("a", 60) + ".example.com"} {
		c, err := a.certificate(host)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots}); err != nil {
			t.Errorf("%s: %v", host, err)
		}
		if _, err := c.Leaf.Verify(x509.VerifyOptions{DNSName: "other.example", Roots: roots}); err == nil {
			t.Errorf("the certificate of %s is good for another host", host)
		}
		if c.Leaf.IsCA {
			t.Errorf("the certificate of %s is a CA's", host)
		}
	}
	if !a.cert.IsCA || !a.cert.MaxPathLenZero || len(a.cert.ExtKeyUsage) != 1 || a.cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Errorf("the CA signs more than web sites' certificates: %+v", a.cert)
	}
	again, err := openAuthority(dir)
	if err != nil || again.fingerprint() != a.fingerprint() {
		t.Errorf("another CA in the same directory (%v)", err)
	}
	if info, err := os.Stat(filepath.Join(dir, caKeyFile)); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("others can read the key: %v %v", info.Mode(), err)
	}
	// A key without a certificate stays: someone may have a use for it.
	if err := os.Remove(filepath.Join(dir, caFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := openAuthority(dir); err == nil {
		t.Error("a new CA replaced the key of another")
	}
}

func TestToken(t *testing.T) {
	s, err := openSigner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := newID()
	token := s.token("https://a.test", id)
	if got := s.verify("https://a.test", token); got != id {
		t.Errorf("verify = %q, want %q", got, id)
	}
	for _, bad := range [][2]string{
		{"http://a.test", token}, {"https://b.test", token}, // another site's
		{"https://a.test", newID() + token[32:]}, {"https://a.test", id}, {"https://a.test", id + "."}, {"https://a.test", ""},
		{"https://a.test", s.token("https://a.test", "../../../../../../etc/aaaaaaaaaaa")},
	} {
		if got := s.verify(bad[0], bad[1]); got != "" {
			t.Errorf("verify(%q, %q) = %q", bad[0], bad[1], got)
		}
	}
}

func TestShownAt(t *testing.T) {
	for raw, want := range map[string]string{
		"https://a.test/x?q=1#f":               "https://a.test/x?q=1#f",
		"http://a.test:8080/":                  "http://a.test:8080/",
		"https://user:secret@a.test/":          "https://a.test/",
		"http://10.1.2.3/":                     "http://10.1.2.3/",
		"about:blank":                          "",
		"file:///etc/passwd":                   "",
		"javascript:alert(1)":                  "",
		"data:text/html,x":                     "",
		"https://scout.internal/session":       "",
		"https://a.test/.scout/session?to=%2F": "",
		// The browser opens these without the proxy, however they are
		// written.
		"http://localhost:8080/":            "",
		"http://LOCALHOST./":                "",
		"http://app.localhost/":             "",
		"http://ⓛocalhost/":                 "",
		"http://127.0.0.1/":                 "",
		"http://127.1/":                     "",
		"http://0x7f.1/":                    "",
		"http://2130706433/":                "",
		"http://１２７.0.0.1/":                 "",
		"http://0/":                         "",
		"http://[::1]/":                     "",
		"http://[::ffff:127.0.0.1]/":        "",
		"http://[fe80::1]/":                 "",
		"http://169.254.169.254/latest/":    "",
		"http://a.test/?u=http://localhost": "http://a.test/?u=http://localhost",
	} {
		if got := shownAt(raw); got != want {
			t.Errorf("shownAt(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSession(t *testing.T) {
	sites := &webOf{handler: http.NotFound}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	c := user(t, s, addr)
	resp, body := get(t, c, "https://a.test/page?q=1")
	if resp.Request.URL.String() != "https://a.test/page?q=1" || body != string(viewerPage) {
		t.Fatalf("%s: %s", resp.Request.URL, body)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "connect-src 'self' wss://a.test;") {
		t.Errorf("policy: %s", csp)
	}
	profile := func(c *http.Client, site string) string {
		u, _ := url.Parse(site)
		r := &http.Request{Header: http.Header{}}
		for _, cookie := range c.Jar.Cookies(u) {
			r.AddCookie(cookie)
		}
		return s.session(r, newOrigin(u.Scheme, u.Host))
	}
	id := profile(c, "https://a.test")
	get(t, c, "http://b.test/")
	if other := profile(c, "http://b.test"); id == "" || other != id {
		t.Errorf("profiles at two sites: %q and %q", id, other)
	}
	stranger := user(t, s, addr)
	get(t, stranger, "https://a.test/")
	if other := profile(stranger, "https://a.test"); other == "" || other == id {
		t.Errorf("profiles of two browsers: %q and %q", id, other)
	}

	// Nobody signs a browser in to their profile.
	victim := user(t, s, addr)
	resp, _ = get(t, victim, "https://a.test/.scout/session?"+url.Values{"state": {""}, "token": {s.signer.token("https://a.test", id)}, "to": {"/"}}.Encode())
	if got := profile(victim, "https://a.test"); got == "" || got == id {
		t.Errorf("a link signed a browser in to %q", got)
	}
	if resp.Request.URL.String() != "https://a.test/" {
		t.Errorf("at %s", resp.Request.URL)
	}
	resp, _ = get(t, victim, "https://a.test/.scout/session?to=//evil.test/")
	if got := resp.Request.URL.Hostname(); got != "a.test" {
		t.Errorf("sent to %s", got)
	}
	// Tokens go to where the browser has to ask the proxy only.
	for _, site := range []string{"", "a.test", "https://a.test/path", "https://u@a.test", "ftp://a.test", "https://scout.internal", "http://localhost:1234", "http://0x7f.1", "http://169.254.1.1"} {
		if resp, _ := get(t, c, "https://scout.internal/session?"+url.Values{"site": {site}}.Encode()); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("site=%s: %s", site, resp.Status)
		}
	}
	if asked := sites.asked(); len(asked) != 0 {
		t.Errorf("the sites were asked for %q", asked)
	}
}

func TestRequests(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "from the site") }}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	c := user(t, s, addr)
	get(t, c, "https://a.test/")
	for _, tt := range []struct {
		url    string
		header []string
		want   int
	}{
		{"https://a.test/app.js", []string{"Accept", "*/*", "Sec-Fetch-Dest", "script"}, http.StatusForbidden},
		{"https://a.test/", []string{"Sec-Fetch-Dest", "iframe"}, http.StatusForbidden},
		{"http://a.test/logo.png", []string{"Accept", "image/*"}, http.StatusForbidden},
		{"https://a.test/", []string{"Sec-Fetch-Dest", "document", "Sec-Purpose", "prefetch"}, http.StatusServiceUnavailable},
		{"https://a.test/.scout/socket", []string{"Origin", "https://b.test"}, http.StatusForbidden},
		{"https://b.test/.scout/socket", []string{"Origin", "https://b.test"}, http.StatusForbidden}, // (no session there)
		{"https://a.test/.scout/x/viewer.js", nil, http.StatusOK},
		{"https://a.test/.scout/x/viewer.html", nil, http.StatusNotFound},
		{"https://scout.internal/", nil, http.StatusOK},
	} {
		if resp, body := get(t, c, tt.url, tt.header...); resp.StatusCode != tt.want || strings.Contains(body, "from the site") {
			t.Errorf("%s %q: %s, want %d", tt.url, tt.header, resp.Status, tt.want)
		}
	}
	resp, err := c.Post("https://a.test/", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("POST: %s", resp.Status)
	}
	// The proxy's own address, which browsers open without it.
	if resp, body := get(t, http.DefaultClient, addr.String()+"/"); resp.StatusCode != http.StatusOK || !strings.Contains(body, s.Fingerprint()) {
		t.Errorf("the proxy's page: %s %q", resp.Status, body)
	}
	if resp, body := get(t, http.DefaultClient, addr.String()+"/ca.crt"); resp.StatusCode != http.StatusOK || body != string(s.CertificatePEM()) {
		t.Errorf("the CA: %s %q", resp.Status, body)
	}
	if resp, _ := get(t, http.DefaultClient, addr.String()+"/session?site=https://a.test"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a session without the proxy: %s", resp.Status)
	}
	if asked := sites.asked(); len(asked) != 0 {
		t.Errorf("the sites were asked for %q", asked)
	}

	// A browser may speak TLS to the proxy, too.
	secure := *addr
	secure.Scheme = "https"
	if _, body := get(t, user(t, s, &secure), "https://a.test/"); body != string(viewerPage) {
		t.Errorf("through an https proxy: %s", body)
	}
}

func TestExpireProfiles(t *testing.T) {
	dir := t.TempDir()
	old, recent := newID(), newID()
	for _, name := range []string{old, recent, "other"} {
		if err := os.MkdirAll(filepath.Join(dir, "profiles", name, "storage"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-31 * 24 * time.Hour)
	for _, name := range []string{old, "other"} {
		if err := os.Chtimes(filepath.Join(dir, "profiles", name), past, past); err != nil {
			t.Fatal(err)
		}
	}
	start(t, Options{Dir: dir})
	left, _ := os.ReadDir(filepath.Join(dir, "profiles"))
	var names []string
	for _, d := range left {
		names = append(names, d.Name())
	}
	if got := strings.Join(names, " "); strings.Contains(got, old) || !strings.Contains(got, recent) || !strings.Contains(got, "other") {
		t.Errorf("left %s, of old %s and recent %s", got, old, recent)
	}
}

// ---------------------------------------------------------------------------
// The socket

// testViewer is a viewer without a browser: it keeps what the proxy says.
type testViewer struct {
	t    *testing.T
	conn *websocket.Conn
	tab  string

	mu     sync.Mutex
	events []event
	frames int
	at     location // the last
	steps  []step   // of the browser's history
}

type event struct {
	Type string
	Data json.RawMessage
}

// view opens a viewer at rawURL, with what m says besides.
func view(t *testing.T, c *http.Client, rawURL string, m message) *testViewer {
	t.Helper()
	resp, body := get(t, c, rawURL)
	if body != string(viewerPage) {
		t.Fatalf("%s: %s %s", rawURL, resp.Status, body)
	}
	u := *resp.Request.URL
	o := newOrigin(u.Scheme, u.Host)
	conn, _, err := websocket.Dial(t.Context(), o.String()+own+"socket", &websocket.DialOptions{HTTPClient: c, HTTPHeader: http.Header{"Origin": {o.String()}}})
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(-1)
	t.Cleanup(func() { conn.CloseNow() })
	v := &testViewer{t: t, conn: conn}
	m.Type, m.URL = "open", rawURL
	m.Width, m.Height, m.Scale = 400, 300, 1
	v.send(m)
	go v.read()
	v.wait("tab", func() bool { return v.tab != "" })
	return v
}

func (v *testViewer) read() {
	for {
		kind, data, err := v.conn.Read(context.Background())
		if err != nil {
			return
		}
		v.mu.Lock()
		if kind == websocket.MessageBinary {
			v.frames++
			v.mu.Unlock()
			v.send(message{Input: engine.Input{Type: "painted"}})
			continue
		}
		var e event
		if err := json.Unmarshal(data, &e); err != nil {
			v.t.Error(err)
		}
		switch e.Type {
		case "tab":
			_ = json.Unmarshal(e.Data, &v.tab)
		case "location":
			v.at = location{}
			_ = json.Unmarshal(e.Data, &v.at)
			if v.at.step != (step{}) {
				v.steps = append(v.steps, v.at.step)
			}
		default:
			v.events = append(v.events, e)
		}
		v.mu.Unlock()
	}
}

func (v *testViewer) send(m message) {
	if err := wsjson.Write(context.Background(), v.conn, m); err != nil && m.Type != "painted" {
		v.t.Error(err)
	}
}

func (v *testViewer) wait(what string, ok func() bool) {
	v.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		v.mu.Lock()
		done := ok()
		v.mu.Unlock()
		if done {
			return
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.t.Fatalf("waiting for %s: %+v, events %s", what, v.at, v.events)
}

// loaded waits for the page with the title.
func (v *testViewer) loaded(title string) location {
	v.t.Helper()
	v.wait(title, func() bool { return v.at.Title == title && !v.at.Loading && v.at.URL != "" })
	return v.at
}

// next waits for an event of a type that came since the last call and
// returns its data.
func (v *testViewer) next(kind string) string {
	v.t.Helper()
	var data string
	v.wait(kind, func() bool {
		for i, e := range v.events {
			if e.Type == kind {
				data, v.events = string(e.Data), v.events[i+1:]
				return true
			}
		}
		return false
	})
	return data
}

func (v *testViewer) click(x, y float64) {
	m := message{Input: engine.Input{Type: "down"}}
	m.Mouse.X, m.Mouse.Y, m.Mouse.Buttons, m.Mouse.ClickCount = x, y, 1, 1
	v.send(m)
	m.Type, m.Mouse.Buttons = "up", 0
	v.send(m)
}

func (v *testViewer) input(kind, text string) {
	v.send(message{Input: engine.Input{Type: kind, Text: text}})
}

// page is an HTML page with full-width blocks of 50 pixels each.
func page(title string, rows ...string) string {
	out := "<!doctype html><title>" + title + "</title><style>body{margin:0}body>*{display:block;box-sizing:border-box;width:100%;height:50px}</style>"
	return out + strings.Join(rows, "")
}

func row(n int) (x, y float64) { return 20, float64(50*n + 25) }

func TestHistory(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		switch r.Host + r.URL.Path {
		case "a.test/":
			io.WriteString(w, page("one", `<a href=/two>two</a>`, `<a href=https://b.test/>b</a>`, `<button onclick="history.pushState(0,'','/pushed');document.title='pushed'">push</button>`))
		case "a.test/two":
			io.WriteString(w, page("two", `<button onclick="history.back()">back</button>`))
		case "b.test/":
			io.WriteString(w, page("b "+r.Referer(), `<button onclick="history.back()">back</button>`))
		}
	}}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	c := user(t, s, addr)
	v := view(t, c, "https://a.test/", message{})
	one := v.loaded("one")
	if one.Entry == "" {
		t.Errorf("no entry: %+v", one)
	}
	// moved checks how v moved the browser's history since the last call.
	moved := func(v *testViewer, want string) {
		t.Helper()
		v.mu.Lock()
		defer v.mu.Unlock()
		if got := fmt.Sprint(v.steps); got != want {
			t.Errorf("steps %s, want %s", got, want)
		}
		v.steps = nil
	}
	moved(v, "[]")
	v.wait("a frame", func() bool { return v.frames > 0 })

	v.click(row(0))
	two := v.loaded("two")
	v.click(row(0)) // (the page goes back)
	back := v.loaded("one")
	if back.Entry != one.Entry || two.Entry == one.Entry {
		t.Errorf("entries %s, %s and back at %s", one.Entry, two.Entry, back.Entry)
	}
	moved(v, "[{true 0} {false -1}]")

	// The user goes forward in the browser: its history doesn't move again.
	v.send(message{Input: engine.Input{Type: "go"}, Entry: two.Entry, URL: two.URL})
	if got := v.loaded("two"); got.Entry != two.Entry {
		t.Errorf("went to %+v, want %+v", got, two)
	}
	v.send(message{Input: engine.Input{Type: "go"}, Entry: one.Entry, URL: one.URL})
	v.loaded("one")
	moved(v, "[]")

	// Another site is for the viewer of another document, which gets the
	// tab.
	v.click(row(1))
	b := v.loaded("b https://a.test/")
	if b.URL != "https://b.test/" {
		t.Errorf("to another site: %+v", b)
	}
	moved(v, "[{true 0}]")
	v.send(message{Input: engine.Input{Type: "leave"}, URL: b.URL})
	v.next("left")
	w := view(t, c, "https://b.test/", message{})
	if got := w.loaded("b https://a.test/"); w.tab != v.tab || got.Entry != b.Entry {
		t.Errorf("tab %s is at %+v, want tab %s at %+v", w.tab, got, v.tab, b)
	}
	moved(w, "[]")
	w.click(row(0))
	if got := w.loaded("one"); got.URL != one.URL {
		t.Errorf("back from another site: %+v", got)
	}
	moved(w, "[{false -1}]")
	// The browser goes back by itself, with the entry it has for the page.
	w.conn.CloseNow()
	v = view(t, c, "https://a.test/", message{Tab: w.tab, Entry: one.Entry})
	if got := v.loaded("one"); v.tab != w.tab || got.Entry != one.Entry {
		t.Errorf("came back to tab %s at %+v", v.tab, got)
	}
	// A duplicate of the browser's tab has one of its own.
	if d := view(t, c, "https://a.test/", message{Tab: v.tab, Entry: one.Entry}); d.tab == v.tab {
		t.Error("two viewers show a tab")
	}
}

func TestLogin(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			http.SetCookie(w, &http.Cookie{Name: "user", Value: r.FormValue("user"), MaxAge: 3600, HttpOnly: true, Secure: true})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie("user"); err == nil {
			io.WriteString(w, page("welcome "+c.Value))
			return
		}
		io.WriteString(w, page("login", `<form method=post><input name=user autofocus style="width:100%;height:50px"></form>`))
	}}
	dir := t.TempDir()
	opts := Options{Dir: dir, Browser: browser.Options{Transport: sites}}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, ln) }()
	c := user(t, s, &url.URL{Scheme: "http", Host: ln.Addr().String()})
	v := view(t, c, "https://a.test/", message{})
	v.loaded("login")
	v.click(row(0))
	v.input("insert", "ann")
	enter := message{Input: engine.Input{Type: "keydown"}}
	enter.Key = browser.KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"}
	v.send(enter)
	v.loaded("welcome ann")
	view(t, c, "https://a.test/", message{}).loaded("welcome ann")
	view(t, user(t, s, &url.URL{Scheme: "http", Host: ln.Addr().String()}), "https://a.test/", message{}).loaded("login")
	cancel()
	<-served
	s.Close()

	// The user is still signed in when the proxy comes back.
	s, addr := start(t, opts)
	c.Transport = transport(s, addr)
	view(t, c, "https://a.test/", message{}).loaded("welcome ann")
}

func TestClipboard(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page("text", `<input value="from the page">`, `<input id=i oninput="document.title='typed '+value">`,
			`<button onclick="navigator.clipboard.readText().then(t=>document.title='read '+t,e=>document.title=e.name)">read</button>`))
	}}
	for _, tt := range []struct {
		copy, paste bool
		notice      string // after a copy
		pasted      string // of a text on the user's computer
	}{
		{false, false, "notice", "typed from the page"},
		{true, true, "clipboard", "typed from my computer"},
	} {
		t.Run(fmt.Sprintf("copy=%t,paste=%t", tt.copy, tt.paste), func(t *testing.T) {
			s, addr := start(t, Options{Copy: tt.copy, Paste: tt.paste, Browser: browser.Options{Transport: sites}})
			c := user(t, s, addr)
			v := view(t, c, "https://a.test/", message{})
			v.loaded("text")
			v.click(row(0))
			v.input("selectAll", "")
			v.input("copy", "")
			if got := v.next(tt.notice); tt.copy && got != `"from the page"` {
				t.Errorf("copied %s", got)
			}
			if !tt.copy {
				for _, e := range v.events {
					if strings.Contains(string(e.Data), "from the page") {
						t.Errorf("told the browser %s", e)
					}
				}
			}
			v.click(row(1))
			v.input("paste", "")
			v.loaded("typed from the page")
			v.input("selectAll", "")
			v.input("paste", "from my computer")
			v.loaded(tt.pasted)
			v.click(row(2))
			v.loaded("NotAllowedError")
		})
	}
}

func TestPageLimits(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file" {
			w.Header().Set("Content-Disposition", `attachment; filename="tool.exe"`)
			return
		}
		io.WriteString(w, page("limits", `<a href=/file>file</a>`, `<input type=file>`, `<button onclick="document.title='answer '+prompt('Name?','Joe')">ask</button>`,
			`<button onclick="window.open('http://0x7f.1/')">local</button>`, `<button onclick="window.open('/pop')">pop</button>`,
			`<div style="cursor:url(https://a.test/c.png), wait"></div>`)+`<script>navigator.mediaDevices.getUserMedia({video:true}).catch(e=>document.title='limits '+e.name)</script>`)
	}}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	c := user(t, s, addr)
	v := view(t, c, "https://a.test/", message{})
	v.loaded("limits NotFoundError")
	v.click(row(0))
	if got := v.next("notice"); !strings.Contains(got, "tool.exe") {
		t.Errorf("download: %s", got)
	}
	v.click(row(1))
	if got := v.next("notice"); !strings.Contains(got, "Uploads") {
		t.Errorf("upload: %s", got)
	}
	v.click(row(2))
	if got := v.next("dialog"); !strings.Contains(got, `"Message":"Name?","Default":"Joe"`) {
		t.Errorf("dialog: %s", got)
	}
	v.send(message{Input: engine.Input{Type: "dialog", Text: "Ann"}, Accept: true})
	v.loaded("answer Ann")
	v.click(row(3))
	if got := v.next("notice"); !strings.Contains(got, "can’t open") {
		t.Errorf("a window at a local address: %s", got)
	}
	v.click(row(4))
	var open struct{ ID, URL string }
	if err := json.Unmarshal([]byte(v.next("open")), &open); err != nil || open.URL != "https://a.test/pop" {
		t.Fatalf("opens %+v (%v)", open, err)
	}
	v.send(message{Input: engine.Input{Type: "opening"}, Tab: open.ID, URL: open.URL})
	if p := view(t, c, open.URL, message{}); p.tab == v.tab {
		t.Error("the window is the page's own tab")
	}
	x, y := row(5)
	move := message{Input: engine.Input{Type: "move"}}
	move.Mouse.X, move.Mouse.Y = x, y
	v.send(move)
	v.wait("the cursor", func() bool {
		for _, e := range v.events {
			if e.Type == "hover" && strings.Contains(string(e.Data), `"wait"`) {
				return true
			}
			if strings.Contains(string(e.Data), "c.png") {
				t.Fatalf("told the browser %s", e)
			}
		}
		return false
	})
}

// TestLocalFiles has a page try to show files of the proxy's computer.
func TestLocalFiles(t *testing.T) {
	name := filepath.Join(t.TempDir(), "secret.html")
	if err := os.WriteFile(name, []byte("<title>secret</title><script>parent.document.title = 'secret'</script>"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := "file://" + filepath.ToSlash(name)
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page("files", `<a href="`+file+`">file</a>`, `<button onclick="location='`+file+`'">go</button>`, `<button onclick="window.open('`+file+`')">open</button>`, `<iframe src="`+file+`"></iframe>`,
			`<button onclick="fetch('`+file+`').then(()=>document.title='secret',()=>document.title='refused')">fetch</button>`))
	}}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	c := user(t, s, addr)
	v := view(t, c, "https://a.test/", message{})
	v.loaded("files")
	v.click(row(4))
	v.loaded("refused")
	v.click(row(2))
	v.click(row(0))
	v.wait("the link's end", func() bool { return v.at.Title == "Can't open the page" })
	for _, e := range v.events {
		if e.Type == "open" {
			t.Errorf("the browser is to open %s", e.Data)
		}
	}
	w := view(t, c, "https://a.test/", message{})
	w.loaded("files")
	w.click(row(1))
	w.wait("the script's end", func() bool { return w.at.Title == "Can't open the page" })
}

func TestLocalAddresses(t *testing.T) {
	for _, local := range []bool{false, true} {
		p := &profile{s: &Server{opts: Options{Local: local}}}
		var opts browser.Options
		p.limit(&opts)
		for addr, want := range map[string]bool{
			"127.0.0.1:80": local, "127.8.9.10:80": local, "0.0.0.0:80": local, "169.254.169.254:80": local, "[::1]:443": local, "[fe80::1]:443": local,
			"192.0.2.1:80": true, "10.0.0.1:80": true, "[2001:db8::1]:443": true,
		} {
			ask := opts.Hooks.Connect
			if got := ask == nil || ask(netip.MustParseAddrPort(addr)) == nil; got != want {
				t.Errorf("Local %t: pages can connect to %s: %t", local, addr, got)
			}
		}
	}
}
