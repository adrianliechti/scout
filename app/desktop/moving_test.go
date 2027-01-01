package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

// windowPage is a window's own page, run without a native window.
type windowPage struct {
	t    *testing.T
	page *browser.Page
}

func openWindowPage(t *testing.T, b *browser.Browser, url string) windowPage {
	t.Helper()
	w := windowPage{t, b.NewPage()}
	w.page.SetViewport(900, 600)
	if err := w.page.Navigate(t.Context(), url); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w windowPage) eval(script string) (out string) {
	w.t.Helper()
	if err := w.page.Do(func(c *browser.Context) {
		v, err := c.Evaluate(script)
		if err != nil {
			w.t.Errorf("%s: %v", script, err)
		}
		out = v.String()
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w windowPage) wait(what, script, want string) {
	w.t.Helper()
	var got string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if got = w.eval(script); got == want {
			return
		}
	}
	w.t.Fatalf("%s: %q, want %q", what, got, want)
}

func (w windowPage) visit(address string) {
	w.t.Helper()
	w.eval(`(() => { const a = document.getElementById('address'); a.focus(); a.value = '` + address + `'; a.form.requestSubmit(); return 0 })()`)
}

// menu picks a command from the context menu of the tab in front. There is
// no native menu to click.
func (w windowPage) menu(command string) {
	w.t.Helper()
	w.eval(`(() => {
		const ask = window.fetch;
		window.fetch = (path, options) => {
			if (!path.startsWith('/tab-menu')) return ask(path, options);
			window.fetch = ask;
			return Promise.resolve(new Response('` + command + `'));
		};
		document.querySelector('.tab:has([aria-selected=true])').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
		return 0 })()`)
}

const windowTabs = `[...document.querySelectorAll('[role=tab]')].map(t => {
	const s = t.textContent.trim(); return t.getAttribute('aria-selected') === 'true' ? '[' + s + ']' : s }).join(' ')`

type closableWindow struct{ closed chan struct{} }

func (closableWindow) Show() error    { return nil }
func (w closableWindow) Close() error { close(w.closed); return nil }

// A tab moves to a window of its own, back, and to where another window
// wants it. Its page doesn't notice.
func TestMoveTab(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>"+r.URL.Path+`</title><body style="height:3000px"><input>`)
	}))
	defer site.Close()
	a, shutdown := application(site.URL+"/a", nil)
	defer shutdown()
	native := closableWindow{make(chan struct{})}
	opened := make(chan shell.WindowOptions, 4)
	a.open = func(o shell.WindowOptions) (appWindow, error) {
		opened <- o
		return native, nil
	}
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()

	first := openWindowPage(t, b, server.URL)
	first.wait("the first tab", windowTabs, "[/a]")
	first.menu("new-right")
	first.wait("a new tab", `String(document.querySelectorAll('[role=tab]').length)`, "2")
	first.visit(site.URL + "/b")
	first.wait("the second tab", windowTabs, "/a [/b]")

	tabPage := func(path string) *browser.Page {
		t.Helper()
		for _, p := range a.browser.Pages() {
			if p.URL() == site.URL+path {
				return p
			}
		}
		t.Fatalf("no page shows %s", path)
		return nil
	}
	moving := tabPage("/b")
	script := func(want, script string) {
		t.Helper()
		if err := moving.Do(func(c *browser.Context) {
			if v, err := c.Evaluate(script); err != nil || v.String() != want {
				t.Errorf("%s: %v, %v, want %s", script, v, err, want)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	script("typed", `globalThis.kept = 'typed'; document.querySelector('input').value = kept`)

	first.menu("move-new")
	var o shell.WindowOptions
	select {
	case o = <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("no window opened")
	}
	first.wait("the tab left", windowTabs, "[/a]")
	params := url.Values{}
	for k, v := range o.Params {
		params.Set(k, v)
	}
	second := openWindowPage(t, b, server.URL+"/?"+params.Encode())
	second.wait("the tab came", windowTabs, "[/b]")
	second.wait("its address", `document.getElementById('address').value`, site.URL+"/b")
	if tabPage("/b") != moving || len(a.browser.Pages()) != 2 {
		t.Fatal("the tab loaded a new page")
	}
	script("typed", `globalThis.kept + ''`)
	script("typed", `document.querySelector('input').value`)

	// It is a tab like any other: it follows links, and shows them.
	script("/c", `history.pushState({}, '', '/c'); document.title = '/c'`)
	second.wait("a new title", windowTabs, "[/c]")

	// The first window asks for it, as when the user drops it there. The
	// other window has no tabs left, and closes.
	id := second.eval(`document.querySelector('[role=tab]').id.replace('tab-', '')`)
	first.eval(`fetch('/give?from=` + o.Params["window"] + `&to=&at=0&tab=` + id + `', { method: 'POST' }); 0`)
	first.wait("the tab is back", windowTabs, "[/c] /a")
	select {
	case <-native.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the empty window stayed open")
	}
	script("typed", `globalThis.kept + ''`)
	if len(a.browser.Pages()) != 2 {
		t.Fatalf("%d pages, want 2", len(a.browser.Pages()))
	}

	// Without a window to take it, a tab stays.
	first.eval(`window.alert = text => { window.alerted = text }; 0`)
	first.menu("move:99")
	first.wait("the message", `String(window.alerted)`, "The tab did not move: "+errNotTaken.Error())
	first.wait("the tab stays", windowTabs, "[/c] /a")
	script("typed", `globalThis.kept + ''`)
}

// While a window is giving away its last tab, it must stay open if the
// user opens a new tab or types an address.
func TestMoveLastTab(t *testing.T) {
	t.Run("new tab", func(t *testing.T) {
		moveLastTab(t, "Scout", func(w windowPage) {
			w.eval(`dispatchEvent(new CustomEvent('shell:command', { detail: 'new' })); 0`)
		})
	})
	t.Run("navigate", func(t *testing.T) {
		moveLastTab(t, "Next", func(w windowPage) {
			w.visit("data:text/html,<title>Next</title>")
		})
	})
}

func moveLastTab(t *testing.T, title string, open func(windowPage)) {
	t.Helper()
	a, shutdown := application("data:text/html,<title>First</title>", nil)
	defer shutdown()
	native := closableWindow{make(chan struct{})}
	a.open = func(shell.WindowOptions) (appWindow, error) { return native, nil }
	if err := a.newWindow("", false); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	first := openWindowPage(t, b, server.URL)
	first.wait("the destination", windowTabs, "[First]")
	second := openWindowPage(t, b, server.URL+"/?window=1&open="+url.QueryEscape("data:text/html,<title>Moving</title>"))
	second.wait("the only tab", windowTabs, "[Moving]")
	second.eval(`(() => {
		const ask = window.fetch;
		window.fetch = (path, options) => path.startsWith('/move?')
			? new Promise(resolve => { window.resumeMove = () => resolve(ask(path, options)); })
			: ask(path, options);
		return 0;
	})()`)
	second.menu("move:")
	second.wait("the transfer to start", "typeof window.resumeMove", "function")
	open(second)
	second.wait("the new tab", windowTabs, "Moving ["+title+"]")
	second.eval(`window.resumeMove(); 0`)
	first.wait("the moved tab", windowTabs, "First [Moving]")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		select {
		case <-native.closed:
			t.Fatal("the window closed with the newly opened tab")
		default:
		}
		if second.eval(windowTabs) == "["+title+"]" {
			return
		}
	}
	t.Fatalf("tabs left after the move: %s", second.eval(windowTabs))
}

// Tabs of private windows stay in private windows.
func TestMoveTabPrivate(t *testing.T) {
	a, shutdown := application("", nil)
	defer shutdown()
	a.open = func(o shell.WindowOptions) (appWindow, error) { return new(shell.Window), nil }
	if err := a.newWindow("", true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/move?from=1&to=", "/move?from=&to=1", "/give?from=1&to=&tab=1", "/give?from=&to=1&tab=1"} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"Tab":"x"}`)))
		if w.Code != http.StatusConflict {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	// Not even who knows its ID gets one.
	v := a.openTab("1", a.incognito, nil, input{Width: 200, Height: 100, Scale: 1}, true)
	owner := v.owner.Load()
	id := a.park(v)
	if owner.ctx.Err() == nil || v.owner.Load() != nil || v.ctx.Err() != nil {
		t.Error("parking a tab should end its window prompts and keep its page alive")
	}
	if got, err := a.adopt(id, a.browser); got != nil || err != errOtherBrowser {
		t.Errorf("adopted %v, %v", got, err)
	}
	if got, err := a.adopt(id, a.incognito); got != v || err != nil {
		t.Errorf("adopted %v, %v, want %v", got, err, v)
	}
	v.close()
}

// A late request from a closed private window must not open a page in the
// regular browser or send its address to a regular window.
func TestClosedWindowTab(t *testing.T) {
	a, shutdown := application("", nil)
	defer shutdown()
	var opened windowLog
	a.open = opened.open
	if err := a.newWindow("", true); err != nil {
		t.Fatal(err)
	}
	opened[0].OnClose()
	if b, _ := a.browserFor("1"); b != nil {
		t.Error("closed window still has a browser")
	}
	messages := make(chan any, 2)
	a.windows[""].page = messages
	if got := a.otherWindows("1"); len(got) != 0 {
		t.Errorf("closed window sees %v", got)
	}
	for _, path := range []string{"/move?from=1&to=", "/give?from=&to=1&tab=1", "/window?from=1"} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"Location":{"URL":"https://private.example/"}}`)))
		if w.Code < 400 {
			t.Errorf("accepted %s: %d", path, w.Code)
		}
	}
	if len(messages) != 0 || len(opened) != 1 {
		t.Errorf("delivered %d messages, opened %d extra windows", len(messages), len(opened)-1)
	}
}

func TestTabMenuItems(t *testing.T) {
	list := func(items []shell.MenuItem) string {
		var out []string
		for _, it := range items {
			switch {
			case it.Separator:
				out = append(out, "-")
			case it.Disabled:
				out = append(out, "("+it.Command+")")
			default:
				out = append(out, it.Command)
			}
			if !it.Separator && (it.Symbol == "" || it.Glyph == "") {
				t.Errorf("%s has no icon", it.Command)
			}
		}
		return strings.Join(out, " ")
	}
	others := []otherWindow{{"", "Go"}, {"2", "News"}}
	for _, tc := range []struct {
		menu   tabMenu
		others []otherWindow
		want   string
	}{
		{tabMenu{At: 0, Tabs: 1}, nil, "new-right reload duplicate - (move-new) - close (close-others) (close-right)"},
		{tabMenu{At: 0, Tabs: 3}, others, "new-right reload duplicate - move-new move: move:2 - close close-others close-right"},
		{tabMenu{At: 2, Tabs: 3}, nil, "new-right reload duplicate - move-new - close close-others (close-right)"},
	} {
		if got := list(tabMenuItems(tc.menu, tc.others, false)); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.menu, got, tc.want)
		}
	}
	if title := tabMenuItems(tabMenu{Tabs: 2}, others, false)[6].Title; title != "Move Tab to “News”" {
		t.Errorf("title %q", title)
	}
}
