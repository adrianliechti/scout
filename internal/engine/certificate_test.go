package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

func TestCertificateWarning(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=3600")
		switch r.URL.Path {
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			io.WriteString(w, "document.title = 'Welcome ' + location.search")
		default:
			io.WriteString(w, `<title>Loading</title><script src="/app.js"></script>`)
		}
	}))
	defer srv.Close()
	opts := browser.Options{Cache: browser.MemoryCache(), Storage: browser.MemoryCache()}
	b := browser.New(opts)
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 800, 600, 1, true, "")
	defer tab.Close()
	at := func(title, url string) {
		t.Helper()
		v.waitFor(t, title, func() bool { return !v.loc.Loading && v.loc.Title == title && v.loc.URL == url })
	}
	at("Scout", "")
	addr := srv.URL + "/?test=1"
	tab.Navigate(addr)
	at("Certificate warning", addr)
	check := func(js, want string) {
		t.Helper()
		if !tab.do(func(c *browser.Context) {
			got, err := c.Evaluate(js)
			if err != nil || got.String() != want {
				t.Errorf("%s = %q (%v), want %q", js, got.String(), err, want)
			}
		}) {
			t.Fatal("warning page closed")
		}
	}
	check(`document.querySelector("strong").textContent`, srv.Listener.Addr().String())
	check(`document.querySelector("code").textContent`, fmt.Sprintf("%x", sha256.Sum256(srv.Certificate().Raw)))
	check(`document.getElementById("accept").click()`, "undefined")
	if resp, err := b.Client().Get(addr); err == nil {
		resp.Body.Close()
		t.Fatal("a programmatic click accepted a certificate")
	} else if _, ok := errors.AsType[*browser.CertificateError](err); !ok {
		t.Fatal(err)
	}
	click := func(selector string) {
		t.Helper()
		var x, y float64
		if !tab.do(func(c *browser.Context) {
			n, err := c.QuerySelector(c.Document(), selector)
			if err != nil || n == nil {
				t.Errorf("cannot find %s: %v", selector, err)
				return
			}
			left, top, w, h := c.Box(n)
			x, y = left+w/2, top+h/2
		}) || x <= 0 || x >= 800 || y <= 0 || y >= 600 {
			t.Fatalf("missing button %s at %f, %f", selector, x, y)
		}
		tab.MouseDown(x, y, 0, 1, 0)
		tab.MouseUp(x, y, 0, 1, 0)
	}
	click("#leave")
	at("Scout", "")
	tab.Forward()
	at("Certificate warning", addr)
	click("#accept")
	at("Welcome ?test=1", addr)
	if !tab.Location().UnverifiedTLS {
		t.Error("the toolbar lost the warning about the unverified certificate")
	}
	if history := tab.SessionHistory(false); len(history) != 1 || history[0].Title != "Start Page" {
		t.Errorf("the retry should replace the warning in history: %+v", history)
	}
	// The exception belongs to the browser, even when its first tab closes.
	tab.Close()
	another := newTestView()
	second := NewTab(b, another, browser.Window{}, 800, 600, 1, false, srv.URL+"/?test=2")
	another.waitFor(t, "a second tab", func() bool { return !another.loc.Loading && another.loc.Title == "Welcome ?test=2" })
	second.Close()
	b.Close()

	// Reuse both the profile and the HTTP cache, as on a real restart.
	b = browser.New(opts)
	defer b.Close()
	v = newTestView()
	tab = NewTab(b, v, browser.Window{}, 360, 600, 1, false, addr)
	defer tab.Close()
	at("Certificate warning", addr)
	if tab.Location().UnverifiedTLS {
		t.Error("a fresh session claims to have accepted the certificate")
	}
	check(`document.querySelector("#leave").textContent`, "Go to start page")
	check(`document.documentElement.scrollWidth <= innerWidth`, "true")
	click("#leave")
	at("Scout", "")
}

func TestCertificateWarningRedirect(t *testing.T) {
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<title>Reached</title>")
	}))
	defer secure.Close()
	first := httptest.NewServer(http.RedirectHandler(secure.URL+"/redirected", http.StatusFound))
	defer first.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 800, 600, 1, false, first.URL)
	defer tab.Close()
	v.waitFor(t, "redirect warning", func() bool { return v.loc.Title == "Certificate warning" && !v.loc.Loading })
	if !strings.Contains(tab.page.HTML(), "<strong>"+secure.Listener.Addr().String()+"</strong>") {
		t.Error("the warning must name the server that presented the certificate")
	}
	tab.do(func(c *browser.Context) { _, _ = c.Evaluate(`document.querySelector("#accept").focus()`) })
	key := browser.KeyInit{Key: "Enter", Code: "Enter", Text: "\r", KeyCode: 13}
	tab.Key(true, key)
	tab.Key(false, key)
	v.waitFor(t, "redirect target", func() bool { return v.loc.Title == "Reached" && v.loc.URL == secure.URL+"/redirected" })
}
