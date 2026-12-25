package browser

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// samesiteServer is the server of testdata/samesite/chrome.mjs.
type samesiteServer struct {
	a, b, c, d string // the origins
	page       []byte
	mu         sync.Mutex
	log        map[string][]string
}

var cookieLetters = map[string]string{"strict": "S", "lax": "L", "none": "N", "plain": "P"}

// letters names the kinds of the cookies in a header whose names have a
// prefix.
func letters(header, prefix string) string {
	out := ""
	for _, c := range strings.Split(header, "; ") {
		name, _, _ := strings.Cut(c, "=")
		if k, ok := strings.CutPrefix(name, prefix); ok {
			out += cookieLetters[k]
		}
	}
	if out == "" {
		return "-"
	}
	return out
}

func setKinds(h http.Header, prefix string) {
	for _, c := range []string{"strict=1; SameSite=Strict", "lax=1; SameSite=Lax", "none=1; SameSite=None; Secure", "plain=1"} {
		h.Add("Set-Cookie", prefix+c)
	}
}

func (s *samesiteServer) hit(name, what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log[name] = append(s.log[name], what)
}

func (s *samesiteServer) hits(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.log[name]...)
}

func (s *samesiteServer) html(name, run string) string {
	n, _ := json.Marshal(name)
	return fmt.Sprintf("<!DOCTYPE html><title>x</title><body><script>const A = '%s', B = '%s', C = '%s', D = '%s', N = %s;\n%s</script><script>%s</script>", s.a, s.b, s.c, s.d, n, s.page, run)
}

func (s *samesiteServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q, h := r.URL.Query(), w.Header()
	n := q.Get("n")
	send := func(typ, body string) {
		h.Set("Content-Type", typ)
		_, _ = w.Write([]byte(body))
	}
	h.Set("Cache-Control", "no-store")
	if o := r.Header.Get("Origin"); o != "" {
		h.Set("Access-Control-Allow-Origin", o)
	}
	h.Set("Access-Control-Allow-Credentials", "true")
	sent := r.Method + " " + letters(r.Header.Get("Cookie"), "")
	switch r.URL.Path {
	case "/set":
		setKinds(h, "")
		send("text/html", "set")
	case "/page":
		send("text/html", s.html(n, q.Get("run")))
	case "/to":
		status := http.StatusFound
		if q.Get("s") == "307" {
			status = http.StatusTemporaryRedirect
		}
		h.Set("Location", q.Get("u"))
		w.WriteHeader(status)
	case "/says":
		s.hit(n, "says "+q.Get("v"))
	case "/show":
		s.hit("show "+n, r.Header.Get("Cookie"))
		send("text/html", "show")
	case "/login":
		s.hit(n, sent)
		h.Set("Set-Cookie", "session=1")
		h.Set("Location", "/p?t=page&n="+url.QueryEscape(n))
		w.WriteHeader(http.StatusSeeOther)
	case "/shared.js":
		send("text/javascript", "fetch('/p?t=text&n="+strings.ReplaceAll(url.QueryEscape(n), "+", "%20")+"')")
	case "/sw.js":
		send("text/javascript", "addEventListener('fetch', (e) => { if (new URL(e.request.url).pathname === '/p') e.respondWith(fetch(e.request)); })")
	case "/p":
		first := len(s.hits(n)) == 0
		s.hit(n, sent)
		setKinds(h, "r-")
		switch t := q.Get("t"); t {
		case "socket":
			conn, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n", wsAcceptKey(r.Header.Get("Sec-WebSocket-Key")))
			for _, c := range h.Values("Set-Cookie") {
				fmt.Fprintf(buf, "Set-Cookie: %s\r\n", c)
			}
			_, _ = buf.WriteString("\r\n")
			_ = buf.Flush()
			_, _ = bufio.NewReader(conn).ReadByte()
			_ = conn.Close()
		case "reloads", "goes", "pushes", "replaces":
			does := map[string]string{"reloads": "location.reload()", "goes": "history.go(0)", "pushes": "history.pushState(0, '', location.href)", "replaces": "history.replaceState(0, '', location.href)"}[t]
			if first {
				send("text/html", "<script>onload = () => "+does+"</script>")
			} else {
				send("text/html", "done")
			}
		case "events":
			w.WriteHeader(http.StatusNoContent)
		case "image":
			send("image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>`)
		case "script":
			send("text/javascript", "")
		case "style":
			send("text/css", "")
		case "video":
			send("video/mp4", "")
		case "page":
			send("text/html", "page")
		default:
			send("text/plain", "")
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestSameSiteAsChrome runs the cases of testdata/samesite: which of the
// SameSite kinds of cookies requests send and store.
func TestSameSiteAsChrome(t *testing.T) {
	read := func(f string) []byte {
		b, err := os.ReadFile("testdata/samesite/" + f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	s := &samesiteServer{page: read("page.js"), log: map[string][]string{}}
	one, two, three := httptest.NewServer(s), httptest.NewServer(s), httptest.NewTLSServer(s)
	t.Cleanup(func() {
		for _, srv := range []*httptest.Server{one, two, three} {
			srv.CloseClientConnections()
			srv.Close()
		}
	})
	local := func(srv *httptest.Server) string { return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) }
	s.a, s.b, s.c, s.d = one.URL, local(one), local(two), local(three)
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // (the test server's own certificate)
	want := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(read("chrome.txt"))), "\n") {
		name, _, _ := strings.Cut(l, ": ")
		want[name] = l
	}
	for _, l := range strings.Split(strings.TrimSpace(string(read("cases.txt"))), "\n") {
		if l[0] == '#' {
			continue
		}
		f := strings.Split(l, " | ")
		for i := range f {
			if f[i] == "-" {
				f[i] = ""
			}
		}
		t.Run(f[0], func(t *testing.T) {
			t.Parallel()
			hits, _, _ := strings.Cut(strings.TrimPrefix(want[f[0]], f[0]+": "), " / ")
			if got := s.run(t, f[0], f[1], f[2], f[3], len(strings.Split(hits, ", ")), transport); got != want[f[0]] {
				t.Errorf("\nscout:  %s\nChrome: %s", got, want[f[0]])
			}
		})
	}
}

// run is a case's outcome; n is how many requests it ends with in Chrome.
func (s *samesiteServer) run(t *testing.T, name, start, script, then string, n int, transport http.RoundTripper) string {
	b := New(Options{LoadImages: true, Transport: transport, Video: ChromeVideo, Audio: ChromeAudio,
		Download: func(_ context.Context, d Download) error { return d.Body.Close() }})
	t.Cleanup(b.Close)
	p := b.NewPage()
	p.SetMediaHost(newFakeHost())
	enc := strings.NewReplacer("+", "%20").Replace
	probe := func(typ string) string { return s.b + "/p?t=" + typ + "&n=" + enc(url.QueryEscape(name)) }
	at := func(o, run string) string {
		return o + "/page?n=" + enc(url.QueryEscape(name)) + "&run=" + enc(url.QueryEscape(run))
	}
	visit := func(u string) {
		if err := p.Navigate(t.Context(), u); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
	}
	eval := func(code string) {
		p.post(func() {
			if c := p.ctx; c != nil {
				c.UserGesture()
				_, _ = c.runScriptSource(code, "case")
			}
		})
	}
	wait := func(n int) {
		for end := time.Now().Add(3 * time.Second); len(s.hits(name)) < n && time.Now().Before(end); {
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(30 * time.Millisecond) // (the last response)
	}
	visit(s.b + "/set")
	if then == "old" {
		b.Jar().mu.Lock()
		for _, r := range b.Jar().recs {
			r.set = r.set.Add(-laxPost - time.Second)
		}
		b.Jar().mu.Unlock()
	}
	switch {
	case start != "":
		visit(at(map[string]string{"A": s.a, "B": s.b, "C": s.c, "D": s.d}[start], ""))
		if then == "reload" || then == "away back" {
			// The link's request reaches the server before its onload has
			// run pushState/replaceState. Wait for the actual document.
			loaded := make(chan struct{}, 1)
			unsubscribe := p.Subscribe(func(ev Event) {
				if e, ok := ev.(LifecycleEvent); ok && e.Name == "load" {
					select {
					case loaded <- struct{}{}:
					default:
					}
				}
			})
			defer unsubscribe()
			eval(script)
			select {
			case <-loaded:
			case <-time.After(3 * time.Second):
				t.Fatal("link did not finish loading")
			}
			break
		}
		eval(script)
		if strings.HasPrefix(name, "background") {
			_, _ = p.Screenshot(t.Context(), ScreenshotOptions{}) // (painting loads it)
		}
		if then == "click" {
			time.Sleep(200 * time.Millisecond)
		} else if then == "" || then == "old" {
			wait(n)
		} else {
			wait(1)
		}
	case !strings.HasPrefix(then, "goto"):
		visit(probe("page"))
	}
	redirect := "/to?s=302&u=" + url.QueryEscape(probe("page"))
	switch then {
	case "click":
		p.post(func() {
			p.ctx.MouseEvent("mousePressed", MouseInit{X: 100, Y: 80, Buttons: 1, ClickCount: 1})
			p.ctx.MouseEvent("mouseReleased", MouseInit{X: 100, Y: 80, ClickCount: 1})
		})
	case "reload":
		p.Reload(func(string, error) {})
	case "away back":
		visit(s.a + "/page")
		p.GoHistory(-1)
	case "goto A":
		visit(s.a + redirect)
	case "goto B":
		visit(s.b + redirect)
	case "goto-sw":
		visit(probe("page"))
	case "a-link-sw":
		visit(at(s.a, ""))
		eval("link().click()")
	case "a-image-sw":
		visit(at(s.a, "new Image().src = probe('image')"))
	case "a-frame-sw":
		visit(at(s.a, "add('iframe', { src: probe('page') })"))
	}
	wait(n)
	last := b.NewPage()
	if err := last.Navigate(t.Context(), s.b+"/show?n="+url.QueryEscape(name)); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(s.hits(name), ", ")
	if got == "" {
		got = "nothing"
	}
	return name + ": " + got + " / stored " + letters(strings.Join(s.hits("show "+name), ""), "r-")
}

// TestPopupOrigin follows a link that opens a tab of its own: the embedder
// learns whose link it was, and the tab it opens for that page goes without
// the cookies that are only for the other site's pages.
func TestPopupOrigin(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/set":
			setKinds(w.Header(), "")
		case "/link":
			_, _ = w.Write([]byte(`<a target="_blank" href="http://` + strings.Replace(r.Host, "127.0.0.1", "localhost", 1) + `/tab">x</a>`))
		case "/tab":
			mu.Lock()
			got = append(got, letters(r.Header.Get("Cookie"), "")+" "+r.Header.Get("Sec-Fetch-Site"))
			mu.Unlock()
		}
	}))
	t.Cleanup(srv.Close)
	other := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	b := New(Options{})
	t.Cleanup(b.Close)
	p := b.NewPage()
	opened := make(chan WindowOpenEvent, 1)
	p.Subscribe(func(ev Event) {
		if ev, ok := ev.(WindowOpenEvent); ok {
			opened <- ev
		}
	})
	for _, u := range []string{other + "/set", srv.URL + "/link"} {
		if err := p.Navigate(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	eval(t, p, `document.querySelector('a').click()`)
	ev := <-opened
	if ev.URL != other+"/tab" || ev.Origin != srv.URL {
		t.Fatalf("opened %+v", ev)
	}
	mu.Lock()
	got = nil // (scout's own popup may have loaded it)
	mu.Unlock()
	for _, origin := range []string{ev.Origin, ""} {
		done := make(chan struct{})
		b.NewPage().StartNavigationFrom(origin, ev.URL, "", func(string, error) { close(done) })
		<-done
	}
	mu.Lock()
	defer mu.Unlock()
	if s := strings.Join(got[max(0, len(got)-2):], ", "); s != "LNP cross-site, SLNP none" {
		t.Errorf("sent %s", s)
	}
}
