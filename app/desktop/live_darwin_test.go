//go:build darwin && scout_live

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/app/desktop/livetest"
)

// These tests need a desktop. They open Scout's own window, which covers the
// screen for a moment:
//
//	go test -count=1 -tags scout_live -run TestLive .
//
// AppKit runs on the main thread, and the tests on the goroutine that go-shell
// tells of the window.
func init() {
	runTests = func(m *testing.M) int {
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "<!doctype html><title>%s</title><body style='background:linear-gradient(teal,gold);height:3000px'><h1>Page %[1]s</h1>", strings.TrimPrefix(r.URL.Path, "/"))
		}))
		defer site.Close()
		opts := desktop([]string{site.URL + "/one"})
		opened := opts.OnWindow
		done := make(chan int, 1)
		opts.OnWindow = func(w *shell.Window) {
			opened(w)
			liveApp = opts.Handler.(*app)
			livetest.Watch(w.Handle())
			done <- m.Run()
			_ = w.Close()
		}
		if err := shell.Run(opts); err != nil {
			panic(err)
		}
		select {
		case code := <-done:
			return code
		default:
			return 1 // the window closed before the tests finished
		}
	}
}

var liveApp *app

func liveWait(t *testing.T, what string, check func() bool) {
	t.Helper()
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s: %s", what, livetest.Describe())
}

// picture keeps what the web views show, in the directory SCOUT_PICTURES.
func picture(t *testing.T, name string) {
	dir := os.Getenv("SCOUT_PICTURES")
	if dir == "" {
		return
	}
	for view, part := range map[int]string{livetest.Page: "page", livetest.Tabs: "tabs", livetest.Toolbar: "toolbar"} {
		livetest.Snapshot(view, filepath.Join(dir, name+"-"+part+".png"))
	}
	t.Log(name, livetest.Describe())
}

func TestLiveFullScreen(t *testing.T) {
	page := func(script string) bool { return livetest.Evaluate(livetest.Page, script) }
	tabs := func(script string) bool { return livetest.Evaluate(livetest.Tabs, script) }
	toolbar := func(script string) bool { return livetest.Evaluate(livetest.Toolbar, script) }
	command := func(name string) {
		t.Helper()
		if !page(`dispatchEvent(new CustomEvent('shell:command', { detail: '` + name + `' }))`) {
			t.Fatal("could not run " + name)
		}
	}
	const windowed = `document.querySelector('main').getBoundingClientRect().top ===
		document.querySelector('header')?.offsetHeight + document.querySelector('nav')?.offsetHeight`
	const full = `!document.querySelector('header, nav') && document.querySelector('.viewport').offsetHeight === innerHeight`
	liveWait(t, "the first tab", func() bool {
		return page(windowed + ` && document.querySelector('.tab')?.textContent.trim() === 'one'`)
	})
	picture(t, "window")

	if !livetest.ToggleFullScreen() {
		t.Fatal("could not enter full screen")
	}
	liveWait(t, "the bars to hide and the page to get the keyboard", func() bool {
		return livetest.Bars(false) && page(full+" && document.hasFocus()") &&
			tabs(`document.querySelector('.tab')?.textContent.trim() === 'one'`) && toolbar(`document.querySelector('#address')?.offsetHeight > 0`)
	})
	picture(t, "full-screen")

	command("address")
	liveWait(t, "the address field, with suggestions", func() bool {
		return livetest.Bars(true) && page(full) && toolbar(`document.hasFocus() && document.activeElement.id === 'address' &&
			!document.querySelector('#suggestions').hidden && innerHeight >= document.querySelector('nav').offsetHeight + document.querySelector('#suggestions').offsetHeight`)
	})
	picture(t, "address")
	toolbar(`document.execCommand('insertText', false, '127.0')`)
	liveWait(t, "the rest of the address after the typed text", func() bool {
		return toolbar(`(() => { const g = document.querySelector('#completion'); return !g.hidden && g.offsetHeight > 0 && g.lastElementChild.textContent.endsWith('/one') })()`)
	})
	picture(t, "completion")
	if !toolbar(`(() => {
		const a = document.querySelector('#address');
		a.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })); // the suggestions
		a.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })); // the field
		return true;
	})()`) {
		t.Fatal("could not leave the address field")
	}
	liveWait(t, "the keyboard in the page and the toolbar's height", func() bool {
		return page("document.hasFocus()") && toolbar(`document.activeElement === document.body && innerHeight === document.querySelector('nav').offsetHeight`)
	})

	command("settings")
	liveWait(t, "settings over the current page", func() bool {
		return page(settingsDoc+`?.getElementById('search') != null && !!document.querySelector('.viewport:not(.native) canvas')`) &&
			tabs(`document.querySelectorAll('.tab').length === 1 && document.querySelector('[aria-selected=true]').textContent.trim() === 'one'`)
	})
	picture(t, "settings")

	if !livetest.ToggleFullScreen() {
		t.Fatal("could not leave full screen")
	}
	liveWait(t, "the bars back in the window", func() bool {
		return page(windowed + ` && document.querySelectorAll('.tab').length === 1 && document.querySelector('#settings').open`)
	})
	picture(t, "settings-window")
	page(settingsDoc + `.getElementById('close-settings').click(); true`)
	liveWait(t, "the same native page after settings", func() bool {
		return page(`!document.querySelector('#settings').open && document.activeElement.matches('.viewport.native') &&
			document.querySelector('[aria-selected=true]').textContent.trim() === 'one'`)
	})
	picture(t, "window-again")
}

// A tab with a native surface, moved to a window of its own and back.
func TestLiveMoveTab(t *testing.T) {
	page := func(script string) bool { return livetest.Evaluate(livetest.Page, script) }
	const shows = `document.querySelector('section:not([inert]) .viewport').matches('.native') &&
		document.querySelector('[aria-selected=true]').textContent.trim() === `
	liveWait(t, "a tab", func() bool { return page(`!!document.querySelector('.tab')`) })
	page(`(() => { dispatchEvent(new CustomEvent('shell:command', { detail: 'new' })); return true })()`)
	liveWait(t, "a new tab", func() bool { return page(`document.querySelectorAll('.tab').length > 1 && ` + shows + `'Scout'`) })
	tabs := len(liveApp.browser.Pages())
	first := liveApp.nativeWindow("").(*shell.Window).Handle()
	page(`(() => {
		const ask = window.fetch;
		window.fetch = (path, options) => {
			if (!path.startsWith('/tab-menu')) return ask(path, options);
			window.fetch = ask;
			return Promise.resolve(new Response('move-new'));
		};
		document.querySelector('.tab:has([aria-selected=true])').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
		return true })()`)
	var id string
	var second uintptr
	liveWait(t, "the tab to leave", func() bool {
		others := liveApp.otherWindows("")
		if len(others) != 1 {
			return false
		}
		id = others[0].ID
		w, _ := liveApp.nativeWindow(id).(*shell.Window)
		second = w.Handle()
		return second != 0 && page(`document.querySelector('[aria-selected=true]').textContent.trim() !== 'Scout'`)
	})
	picture(t, "moved-from")
	livetest.Watch(second)
	liveWait(t, "the tab in its window", func() bool {
		return page(`document.querySelectorAll('.tab').length === 1 && !!document.querySelector('section:not([inert]) .viewport') && ` + shows + `'Scout'`)
	})
	if got := len(liveApp.browser.Pages()); got != tabs {
		t.Errorf("%d pages, want %d", got, tabs)
	}
	time.Sleep(300 * time.Millisecond) // (for the picture)
	picture(t, "moved-to")

	page(`(() => { fetch('/give?from=` + id + `&to=&at=0&tab=1', { method: 'POST' }); return true })()`)
	livetest.Watch(first)
	liveWait(t, "the tab back in front", func() bool {
		return page(`document.querySelector('.tab').textContent.trim() === 'Scout' && ` + shows + `'Scout'`)
	})
	liveWait(t, "the other window to close", func() bool { return len(liveApp.otherWindows("")) == 0 })
	time.Sleep(300 * time.Millisecond)
	picture(t, "moved-back")
}
