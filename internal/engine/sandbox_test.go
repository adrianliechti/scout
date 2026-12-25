package engine

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

// TestSandboxedPopup: the popup of a sandboxed frame is sandboxed, in a tab
// of its own as in the same one, also when it loads at the second try.
func TestSandboxedPopup(t *testing.T) {
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/popup" && down.Load() {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "text/html")
		page := "<title>.</title><script>document.title = location.pathname + ' of ' + self.origin</script>"
		if r.URL.Path == "/" {
			page += `<iframe sandbox="allow-scripts allow-popups" srcdoc="<script>open('/popup')</script>"></iframe>`
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()

	for _, here := range []bool{false, true} {
		down.Store(false)
		v := newTestView()
		tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, srv.URL)
		defer tab.Close()
		title := func(v *testView, want string) {
			t.Helper()
			v.waitFor(t, want, func() bool { return strings.HasPrefix(v.loc.Title, want) })
		}
		title(v, "/ of "+srv.URL)
		v.waitFor(t, "the popup", func() bool { return len(v.opened) == 1 })
		w := v.opened[0]
		if w.URL != srv.URL+"/popup" || w.Origin != "null" || w.Sandbox == (browser.Sandbox{}) {
			t.Fatalf("opened %+v", w)
		}

		down.Store(true)
		pop, shown := tab, v
		if here {
			tab.OpenHere(w)
		} else {
			shown = newTestView()
			pop = NewTabFrom(b, shown, browser.Window{}, 400, 300, 1, false, w.URL, w.Origin, w.Sandbox)
			defer pop.Close()
		}
		shown.waitFor(t, "the error page", func() bool { return shown.loc.URL == w.URL && !shown.loc.Loading && shown.loc.Title != "" })
		down.Store(false)
		pop.Reload()
		title(shown, "/popup of null")

		// where the user goes from there: out of the sandbox if the tab was
		// there before
		pop.Navigate(srv.URL + "/typed")
		if here {
			title(shown, "/typed of "+srv.URL)
			pop.Back()
			title(shown, "/popup of null")
		} else {
			title(shown, "/typed of null")
		}
	}
}
