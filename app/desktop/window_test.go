package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

type windowLog []shell.WindowOptions

func (l *windowLog) open(opts shell.WindowOptions) (appWindow, error) {
	*l = append(*l, opts)
	return new(shell.Window), nil
}

// A window is visible before the first frame. Keep both native theme
// colors in sync with the background the embedded UI paints next.
func TestWindowBackground(t *testing.T) {
	data, err := web.ReadFile("web/scout.css")
	if err != nil {
		t.Fatal(err)
	}
	want := "background: light-dark(" + browserBackground(false) + ", " + browserBackground(true) + ")"
	if !strings.Contains(string(data), want) {
		t.Errorf("window colors do not match scout.css, expected %q", want)
	}
}

// Closing the last web page leaves a Start Page. Closing that tab, or a
// lone blank page, closes the window.
func TestCloseLastTab(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	a, shutdown := application("data:text/html,<title>Page</title>", nil)
	defer shutdown()
	first := closableWindow{make(chan struct{})}
	a.windows[""].native = first
	second := closableWindow{make(chan struct{})}
	a.open = func(shell.WindowOptions) (appWindow, error) { return second, nil }
	if err := a.newWindow("about:blank", true); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()

	w := openWindowPage(t, b, server.URL)
	w.wait("the web page", windowTabs, "[Page]")
	const clickClose = `document.querySelector('[aria-selected=true] + .close').click(); 0`
	w.eval(`document.getElementById('new').click(); 0`)
	w.wait("another tab", windowTabs, "Page [Scout]")
	w.eval(clickClose)
	w.wait("the remaining tab", windowTabs, "[Page]")
	w.eval(clickClose)
	w.wait("the Start Page", windowTabs, "[Scout]")
	if w.eval(`document.querySelector('.tab .close').hidden`) != "false" {
		t.Fatal("the Start Page has no close button")
	}

	blank := openWindowPage(t, b, server.URL+"/?window=1&open=about:blank")
	blank.wait("the blank page", windowTabs, "[New Tab]")
	blank.eval(`dispatchEvent(new CustomEvent('shell:command', { detail: 'close' })); 0`)
	select {
	case <-second.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the blank window stayed open")
	}
	select {
	case <-first.closed:
		t.Fatal("the first window closed too soon")
	default:
	}
	w.eval(clickClose)
	select {
	case <-first.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the window stayed open after closing the Start Page")
	}
}

// Each window gets its own renderer, which the app forgets once the window
// closes or fails to open.
func TestNewWindow(t *testing.T) {
	first := new(shell.Renderer)
	a := newApp(context.Background(), nil, openHistory(""), first)
	var opened windowLog
	a.open = opened.open
	if err := a.newWindow("https://go.dev/", false); err != nil {
		t.Fatal(err)
	}
	if err := a.newWindow("", false); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 2 || opened[0].Params["window"] != "1" || opened[0].Params["open"] != "https://go.dev/" ||
		opened[1].Params["window"] != "2" || opened[1].Params["open"] != "" {
		t.Fatalf("opened %+v", opened)
	}
	r1, r2 := a.renderer("1"), a.renderer("2")
	if a.renderer("") != first || r1 == nil || r1 != opened[0].Renderer || r2 != opened[1].Renderer || r1 == r2 {
		t.Fatal("each window needs a renderer of its own")
	}
	opened[0].OnClose()
	if a.renderer("1") != nil || a.renderer("2") != r2 {
		t.Fatal("a closed window kept its renderer")
	}
	a.open = func(shell.WindowOptions) (appWindow, error) { return nil, errors.New("shutting down") }
	if err := a.newWindow("", false); err == nil || a.renderer("3") != nil {
		t.Fatal("a window that did not open kept its renderer")
	}

	// in canvas mode windows paint without one
	canvas := newApp(context.Background(), nil, openHistory(""), nil)
	canvas.open = opened.open
	if err := canvas.newWindow("", false); err != nil || opened[len(opened)-1].Renderer != nil || canvas.renderer("1") != nil {
		t.Fatal("a canvas window got a renderer")
	}
}

// Private windows share a browser of their own, which goes once the last
// of them closes; the profile's windows share the app's.
func TestPrivateWindow(t *testing.T) {
	profile := browser.New(browser.Options{})
	defer profile.Close()
	a := newApp(context.Background(), profile, openHistory(""), nil)
	var opened windowLog
	a.open = opened.open
	for _, private := range []bool{true, false, true} {
		if err := a.newWindow("", private); err != nil {
			t.Fatal(err)
		}
		if got := opened[len(opened)-1].BackgroundColor; got != browserBackground(shell.DarkMode()) {
			t.Errorf("browser window background = %q, private = %t", got, private)
		}
	}
	p1, private1 := a.browserFor("1")
	b2, private2 := a.browserFor("2")
	p3, _ := a.browserFor("3")
	if !private1 || private2 || p1 == nil || p1 == profile || b2 != profile || p3 != p1 {
		t.Fatal("private windows need one browser apart from the profile's")
	}
	if !a.isPrivate("1") || a.isPrivate("2") || a.isPrivate("") {
		t.Fatal("isPrivate")
	}
	opened[0].OnClose()
	if b, _ := a.browserFor("3"); b != p1 {
		t.Fatal("a private window lost its browser while another was open")
	}
	opened[2].OnClose()
	if a.incognito != nil {
		t.Fatal("the private browser outlived the private windows")
	}
	if err := a.newWindow("", true); err != nil {
		t.Fatal(err)
	}
	if b, _ := a.browserFor("4"); b == nil || b == p1 {
		t.Fatal("a new private window has to start afresh")
	}
}

// A further window's page knows its ID and what it opens; New Window asks
// the app for one.
func TestWindowPage(t *testing.T) {
	handler, shutdown := application("go.dev", nil)
	defer shutdown()
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Body.String()
	}
	if body := get("/"); !strings.Contains(body, `data-start="go.dev" data-window=""`) {
		t.Errorf("first window: %s", body)
	}
	if body := get("/?window=4&open=https%3A%2F%2Fexample.com%2F&origin=https%3A%2F%2Fgo.dev"); !strings.Contains(body, `data-start="https://example.com/" data-window="4" data-origin="https://go.dev"`) {
		t.Errorf("further window: %s", body)
	}
	// Without go-shell running there is no window to open.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/window", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("POST /window: %d", rec.Code)
	}
}
