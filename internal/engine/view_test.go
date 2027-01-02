package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

// TestGoTo moves through the session history by the entries that
// ShowLocation tells.
func TestGoTo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<title>"+r.URL.Path+"</title>")
	}))
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, srv.URL+"/a")
	defer tab.Close()
	at := func(title string) string {
		t.Helper()
		v.waitFor(t, title, func() bool { return !v.loc.Loading && v.loc.Title == title })
		return tab.Location().Entry
	}
	js := func(script string) {
		t.Helper()
		if !tab.do(func(c *browser.Context) {
			if _, err := c.Evaluate(script); err != nil {
				t.Error(err)
			}
		}) {
			t.Fatal("page closed")
		}
	}
	a := at("/a")
	js("history.replaceState(0, '', '/other'); document.title = 'replaced'")
	if got := at("replaced"); got != a || a == "" {
		t.Errorf("a replaced URL is at entry %q, was %q", got, a)
	}
	js("history.pushState(0, '', '/pushed'); document.title = 'pushed'")
	pushed := at("pushed")
	tab.Navigate(srv.URL + "/b")
	last := at("/b")
	if pushed == a || last == a || last == pushed {
		t.Errorf("entries %q, %q, %q", a, pushed, last)
	}
	tab.GoTo(a, "")
	v.waitFor(t, "the first entry", func() bool { return !v.loc.Loading && v.loc.Entry == a })
	tab.GoTo(last, "")
	if got := at("/b"); got != last {
		t.Errorf("at entry %q, want %q", got, last)
	}
	// An entry that is gone: its URL, in a new one.
	tab.GoTo("gone", srv.URL+"/c")
	if got := at("/c"); got == last || got == "" {
		t.Errorf("at entry %q", got)
	}
}

// promptingView answers dialogs, and takes the user off warnings.
type promptingView struct {
	*testView
	asked []browser.DialogEvent
	left  bool
}

func (v *promptingView) ShowDialog(d browser.DialogEvent) (bool, string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.asked = append(v.asked, d)
	return d.Type != "confirm", "answer"
}

func (v *promptingView) Leave() {
	v.mu.Lock()
	v.left = true
	v.mu.Unlock()
}

func TestPrompter(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	const page = "<script>alert('a'); document.title = [confirm('b'), prompt('c', 'd')].join()</script>"
	v := &promptingView{testView: newTestView()}
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(page))
	defer tab.Close()
	v.waitFor(t, "the answers", func() bool { return v.loc.Title == "false,answer" })
	if len(v.asked) != 3 || v.asked[0].Message != "a" || v.asked[2].DefaultPrompt != "d" {
		t.Errorf("asked %+v", v.asked)
	}
	// Other views accept.
	w := newTestView()
	other := NewTab(b, w, browser.Window{}, 400, 300, 1, false, dataURL(page))
	defer other.Close()
	w.waitFor(t, "the defaults", func() bool { return w.loc.Title == "true,d" })
}

func TestLeaver(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &promptingView{testView: newTestView()}
	tab := NewTab(b, v, browser.Window{}, 800, 600, 1, false, srv.URL)
	defer tab.Close()
	v.waitFor(t, "the warning", func() bool { return v.loc.Title == "Certificate warning" && !v.loc.Loading })
	tab.do(func(c *browser.Context) {
		if got, err := c.Evaluate("const b = document.getElementById('leave'); b.click(); b.textContent"); err != nil || got.String() != "Go back" {
			t.Errorf("button %q (%v)", got.String(), err)
		}
	})
	v.waitFor(t, "the way out", func() bool { return v.left })
}
