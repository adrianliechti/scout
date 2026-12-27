package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// TestPopupTabs runs the window's own page: what a site opens gets a tab in
// front, next to the site's, and a window that it uses again keeps its tab.
func TestPopupTabs(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		page := "<title>" + r.URL.Path + "</title>"
		if r.URL.Path == "/" {
			// each click anywhere is the next step
			page = `<title>site</title><body style="margin:0;height:100vh">
				<a id=blank target=_blank href=/blank></a><a id=named target=win href=/named></a><a id=again target=win href=/again></a>
				<script>const steps = [() => blank.click(), () => named.click(), () => again.click(),
					() => { const w = window.open('about:blank'); setTimeout(() => w.location = '/late', 20) }];
				onclick = e => { if (e.isTrusted) steps.shift()() }</script>`
		}
		_, _ = io.WriteString(w, page)
	}))
	defer site.Close()
	handler, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(handler)
	defer server.Close()

	b := browser.New(browser.Options{})
	defer b.Close()
	window := b.NewPage()
	window.SetViewport(800, 600)
	if err := window.Navigate(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
	eval := func(script string) (out string) {
		t.Helper()
		if err := window.Do(func(c *browser.Context) {
			v, err := c.Evaluate(script)
			if err != nil {
				t.Errorf("%s: %v", script, err)
			}
			out = v.String()
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// the titles of the tabs, that of the one in front in brackets
	const titles = `[...document.querySelectorAll('[role=tab]')].map(t => {
		const s = t.textContent.trim(); return t.getAttribute('aria-selected') === 'true' ? '[' + s + ']' : s }).join(' ')`
	wait := func(want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if got = eval(titles); got == want {
				return
			}
		}
		t.Fatalf("tabs: %s, want %s", got, want)
	}
	click := func() {
		t.Helper()
		if err := window.Do(func(c *browser.Context) {
			for _, m := range []browser.MouseInit{{Button: -1}, {Buttons: 1, ClickCount: 1}, {ClickCount: 1}} {
				m.X, m.Y = 400, 400
				kind := map[bool]string{true: "mousePressed", false: "mouseReleased"}[m.Buttons == 1]
				if m.Button < 0 {
					kind = "mouseMoved"
				}
				c.MouseEvent(kind, m)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	wait("[" + strings.TrimSpace(eval(`document.querySelector('[role=tab]').textContent`)) + "]")
	eval(`(() => { const a = document.querySelector('input'); a.focus(); a.value = '` + site.URL + `/'; a.form.requestSubmit(); return 0 })()`)
	wait("[site]")
	for _, want := range []string{
		"[/blank]",
		"/blank [/named]",
		"/blank [/again]",
		"/blank /again [/late]",
	} {
		click()
		wait("site " + want)
		eval(`document.querySelector('[role=tab]').click(); 0`) // back to the site
		wait("[site] " + strings.NewReplacer("[", "", "]", "").Replace(want))
	}
}
