package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/settings"
)

const settingsDoc = `document.querySelector('#settings[open] iframe')?.contentDocument`

// A failed first load must not strand the window's reusable dialog.
func TestReopenSettingsAfterError(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	a, shutdown := application("scout://settings", nil)
	defer shutdown()
	var tried atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings" && !tried.Swap(true) {
			http.Error(w, "Try again.", http.StatusServiceUnavailable)
			return
		}
		a.ServeHTTP(w, r)
	}))
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	w := openWindowPage(t, b, server.URL)
	const alert = settingsDoc + `?.querySelector('main [role=alert]:not([hidden])')?.textContent`
	w.wait("load error", alert, "Try again.")
	w.eval(settingsDoc + `.getElementById('close-settings').click(); 0`)
	w.visit("scout://settings")
	w.wait("settings on retry", `!!`+settingsDoc+`?.getElementById('homepage')`, "true")
	w.wait("cleared error", alert, "undefined")
	w.wait("same tab", windowTabs, "[Scout]")
}

// A save can outlive the dialog. Closing it must leave the request alive
// and send the new setting to the window even when the dialog is hidden.
func TestDismissSettingsWhileSaving(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	a, shutdown := application("scout://settings", nil)
	defer shutdown()
	saving, release := make(chan struct{}, 1), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/settings" {
			saving <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		a.ServeHTTP(w, r)
	}))
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	w := openWindowPage(t, b, server.URL)
	const google = settingsDoc + `?.querySelector('#search [value=google]')`
	w.wait("settings at startup", `!!`+google, "true")
	w.wait("the start page behind the dialog", windowTabs, "[Scout]")
	w.eval(google + `.click(); 0`)
	select {
	case <-saving:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("no settings request")
	}
	w.eval(`document.getElementById('settings').dispatchEvent(new MouseEvent('mousedown', {button: 0})); 0`)
	close(release)
	w.wait("dismissed via backdrop", `document.getElementById('settings').open`, "false")
	w.wait("the saved choice", `document.getElementById('address').placeholder`, "Search Google or enter an address")
	a.openURLs("", []string{"scout://preferences/"})
	w.wait("the reopened dialog", google+`?.getAttribute('aria-pressed')`, "true")
	w.wait("still one tab", windowTabs, "[Scout]")
}

// Typing the Settings address opens the dialog over the current page.
// Only a regular window can offer that page as the homepage.
func TestUseCurrentPage(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><title>Page</title>")
	}))
	defer site.Close()
	a, shutdown := application(site.URL+"/regular", nil)
	defer shutdown()
	var opened windowLog
	a.open = opened.open
	if err := a.newWindow("", true); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	const doc = settingsDoc
	const current = doc + `?.getElementById('use-current')`
	settingsDialog := func(path string) windowPage {
		w := openWindowPage(t, b, server.URL+path)
		w.wait("the web page", windowTabs, "[Page]")
		w.visit("scout://settings")
		w.wait("Use Current Page", `!!`+current, "true")
		w.wait("the tab behind Settings", windowTabs, "[Page]")
		return w
	}
	private := settingsDialog("/?window=1&open=" + url.QueryEscape(site.URL+"/private"))
	if private.eval(current+`.disabled`) != "true" {
		t.Error("a private page was offered as the homepage")
	}
	regular := settingsDialog("/")
	if regular.eval(current+`.disabled`) != "false" {
		t.Fatal("the page just visited was lost when Settings opened")
	}
	regular.eval(current + `.click(); 0`)
	private.wait("the saved homepage", doc+`?.getElementById('homepage')?.value`, site.URL+"/regular")
}

// Changing provider updates even a Start Page that's already open, without
// navigating away or losing a search in progress.
func TestOpenStartPageSearch(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	a, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	w := openWindowPage(t, b, server.URL)
	w.wait("the start page", windowTabs, "[Scout]")
	start := windowPage{t, a.browser.Pages()[0]}
	start.wait("the search field", "document.forms[0]?.q.placeholder", "Search DuckDuckGo")
	start.eval(`const field = document.forms[0].q; field.value = 'a draft'; field.focus(); 0`)
	w.eval(`const address = document.getElementById('address'); address.focus(); address.value = 'some words'; address.dispatchEvent(new Event('input')); 0`)
	const label = `document.querySelector('#suggestions [role=option] span + span')?.textContent`
	w.wait("the search suggestion", label, "Search DuckDuckGo")
	settingsRequest(t, a, "/settings", `{"revision":0,"general":{"search":"google"}}`, 204)
	w.wait("the address bar", `document.getElementById('address').placeholder`, "Search Google or enter an address")
	w.wait("the open suggestion", label, "Search Google")
	start.wait("the updated form", `[field.form.action, field.placeholder, field.getAttribute('aria-label'), field.value, field === document.activeElement].join('|')`,
		"https://www.google.com/search|Search Google|Search Google|a draft|true")
}

// Settings saves each change at once and follows those of other windows.
func TestSettingsDialog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_PROFILE", dir)
	a, shutdown := application("data:text/html,<title>Page</title>", nil)
	defer shutdown()
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	w := openWindowPage(t, b, server.URL)
	w.wait("the page", windowTabs, "[Page]")
	tab := a.browser.Pages()[0]
	w.visit("scout://preferences")
	const doc = settingsDoc
	w.wait("the settings", `String(!!`+doc+`?.getElementById('search'))`, "true")
	w.wait("the tab behind Settings", windowTabs, "[Page]")
	w.wait("unchanged address", `document.getElementById('address').value`, tab.URL())
	click := func(selector string) {
		t.Helper()
		w.eval(doc + `.querySelector('` + selector + `').click(); 0`)
	}
	saved := func(what string, ok func(settings.Settings) bool) {
		t.Helper()
		// (the page shows a change before it is saved)
		var s settings.Settings
		var err error
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if s, err = settings.Read(filepath.Join(dir, "settings.json")); err == nil && ok(s) {
				w.wait(what, `String(`+doc+`.querySelectorAll('.error:not([hidden])').length)`, "0")
				return
			}
		}
		t.Errorf("%s: saved %+v, %v", what, s, err)
	}
	pressed := func(group string) string {
		return doc + `.querySelector('#` + group + ` [aria-pressed=true]').textContent`
	}
	undo := func(id string) string {
		return `String(` + doc + `.getElementById('` + id + `').closest('.row').querySelector('.undo').hidden)`
	}

	// The provider: the address bar tells it, and tabs search with it.
	w.wait("the default", pressed("search"), "DuckDuckGo")
	w.wait("no arrow", undo("search"), "true")
	click("#search [value=google]")
	w.wait("the choice", pressed("search"), "Google")
	w.wait("the arrow", undo("search"), "false")
	w.wait("the address bar", `document.getElementById('address').placeholder`, "Search Google or enter an address")
	saved("the provider", func(s settings.Settings) bool { return s.General.Search == "google" })
	if got := a.search().Name; got != "Google" {
		t.Errorf("tabs search with %s", got)
	}

	// A homepage, which has to be an address, before anything opens with it.
	const homepage = doc + `.getElementById('homepage')`
	w.wait("no homepage", `String(`+doc+`.querySelector('#new_tabs [value=homepage]').disabled)`, "true")
	set := func(value string) {
		t.Helper()
		w.eval(`(() => { const f = ` + homepage + `; f.value = '` + value + `'; f.dispatchEvent(new Event('change')); return 0 })()`)
	}
	set("ftp://example.org")
	w.wait("the error", `String(`+homepage+`.getAttribute('aria-invalid') + `+homepage+`.value)`, "trueftp://example.org")
	if w.eval(undo("homepage")) != "false" {
		t.Error("cannot reset a rejected homepage to the default")
	}
	// Correct another invalid edit before the server has rejected it.
	w.eval(`(() => { const f = ` + homepage + `;
		for (const value of ['ftp://bad.example', 'example.org']) {
			f.value = value; f.dispatchEvent(new Event('change'));
		}
		return 0;
	})()`)
	w.wait("the homepage", homepage+`.value + `+homepage+`.getAttribute('aria-invalid')`, "https://example.orgfalse")
	click("#new_tabs [value=homepage]")
	w.wait("new tabs", pressed("new_tabs"), "Homepage")
	saved("the homepage", func(s settings.Settings) bool {
		return s.General.Homepage == "https://example.org" && s.General.NewTabs == "homepage"
	})
	set("")
	w.wait("new tabs without a homepage", pressed("new_tabs"), "Start Page")
	saved("no homepage", func(s settings.Settings) bool { return s.General.Homepage == "" && s.General.NewTabs == "start" })

	// Another window's change shows, and doesn't get lost to a later one here.
	s := a.prefs.current.Load()
	settingsRequest(t, a, "/settings", `{"revision":`+fmt.Sprint(s.Revision)+`,"general":{"search":"duckduckgo"},"privacy":{"webrtc":true}}`, 204)
	w.wait("the other window's change", pressed("search"), "DuckDuckGo")
	w.wait("the other window's change", `String(`+doc+`.getElementById('webrtc').checked)`, "true")
	click("#media_capture")
	w.wait("the camera", undo("media_capture"), "false")
	saved("both", func(s settings.Settings) bool { return s.Privacy.WebRTC && s.Privacy.MediaCapture })

	// Everything back, even a rejected edit that still shows in the field.
	set("ftp://invalid.example")
	w.wait("an invalid draft", homepage+`.getAttribute('aria-invalid')`, "true")
	click("#restore")
	if got := w.eval(doc + `.getElementById('history-limit').textContent`); got != fmt.Sprint(settings.Default().General.HistoryDays) {
		t.Errorf("Restore Defaults showed an incorrect history limit of %q days", got)
	}
	click("dialog [value=restore]")
	w.wait("the camera", `String(`+doc+`.getElementById('media_capture').checked)`, "false")
	w.wait("the homepage reset", homepage+`.value + `+homepage+`.getAttribute('aria-invalid')`, "false")
	saved("the defaults", func(s settings.Settings) bool { return s.Privacy == settings.Privacy{} })

	click("#close-settings")
	w.wait("dialog closed", `document.getElementById('settings').open`, "false")
	w.wait("original tab", windowTabs, "[Page]")
	if pages := a.browser.Pages(); len(pages) != 1 || pages[0] != tab || w.eval(`document.getElementById('back').disabled`) != "true" {
		t.Fatal("Settings changed the tab or its history")
	}
}
