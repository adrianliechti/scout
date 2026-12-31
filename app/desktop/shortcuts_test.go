package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// TestShortcuts runs the window's own page: Chrome's keys for the platform.
func TestShortcuts(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	release := make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>"+r.URL.Path+`</title><body style="margin:0"><a href="/link" style="display:block;height:100vh">link</a>`)
		if r.URL.Path == "/slow" {
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}))
	defer site.Close()
	defer close(release)
	handler, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(handler)
	defer server.Close()

	b := browser.New(browser.Options{})
	defer b.Close()
	window := b.NewPage()
	window.SetViewport(900, 600)
	if err := window.Navigate(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
	do := func(fn func(c *browser.Context)) {
		t.Helper()
		if err := window.Do(fn); err != nil {
			t.Fatal(err)
		}
	}
	eval := func(script string) (out string) {
		t.Helper()
		do(func(c *browser.Context) {
			v, err := c.Evaluate(script)
			if err != nil {
				t.Errorf("%s: %v", script, err)
			}
			out = v.String()
		})
		return out
	}
	wait := func(what, script, want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if got = eval(script); got == want {
				return
			}
		}
		t.Fatalf("%s: %q, want %q", what, got, want)
	}
	const (
		alt, ctrl, meta, shift = 1, 2, 4, 8
		titles                 = `[...document.querySelectorAll('[role=tab]')].map(t => {
			const s = t.textContent.trim(); return t.getAttribute('aria-selected') === 'true' ? '[' + s + ']' : s }).join(' ')`
		loading = `String(document.querySelector('.tab:has([aria-selected=true])').classList.contains('loading'))`
	)
	mac := runtime.GOOS == "darwin"
	command := ctrl
	if mac {
		command = meta
	}
	pick := func(onMac, other int) int {
		if mac {
			return onMac
		}
		return other
	}
	key := func(k string, modifiers int) {
		t.Helper()
		code := ""
		if len(k) == 1 && k[0] >= 'a' && k[0] <= 'z' {
			code = "Key" + string(k[0]-'a'+'A')
		}
		do(func(c *browser.Context) {
			init := browser.KeyInit{Key: k, Code: code, Modifiers: modifiers}
			c.KeyDown(init)
			c.KeyUp(init)
		})
	}
	click := func(modifiers, button int) {
		t.Helper()
		do(func(c *browser.Context) {
			m := browser.MouseInit{X: 400, Y: 400, Button: button, Buttons: map[int]int{0: 1, 1: 4}[button], ClickCount: 1, Modifiers: modifiers}
			c.MouseEvent("mouseMoved", browser.MouseInit{X: 400, Y: 400, Button: -1})
			c.MouseEvent("mousePressed", m)
			m.Buttons = 0
			c.MouseEvent("mouseReleased", m)
		})
	}
	typed := func(path string) {
		eval(`(() => { const a = document.getElementById('address'); a.focus(); a.value = '` + site.URL + path + `'; a.dispatchEvent(new InputEvent('input')); return 0 })()`)
	}
	visit := func(path string) {
		t.Helper()
		typed(path)
		eval(`document.getElementById('address').form.requestSubmit(); 0`)
		wait("visit "+path, `document.querySelector('[aria-selected=true]').textContent.trim() + `+loading, path+"false")
	}

	visit("/a")
	key("t", command)
	visit("/b")
	key("t", command)
	visit("/c")
	wait("tabs", titles, "/a /b [/c]")

	// Settings does not create or close a tab. The close shortcut and
	// Escape both dismiss it.
	for _, k := range []string{"Escape", "w"} {
		key(",", command)
		wait("settings open", settingsDoc+`?.getElementById('search') != null`, "true")
		wait("unchanged tabs", titles, "/a /b [/c]")
		if k == "Escape" {
			key(k, 0)
		} else {
			key(k, command)
		}
		wait("settings dismissed", `document.getElementById('settings').open`, "false")
		wait("same tab selected", titles, "/a /b [/c]")
	}

	// from tab to tab
	key("Tab", ctrl)
	wait("next tab", titles, "[/a] /b /c")
	key("Tab", ctrl|shift)
	wait("previous tab", titles, "/a /b [/c]")
	key("PageUp", ctrl)
	wait("previous tab", titles, "/a [/b] /c")
	key("PageDown", ctrl)
	wait("next tab", titles, "/a /b [/c]")
	key("1", command)
	wait("first tab", titles, "[/a] /b /c")
	key("9", command)
	wait("last tab", titles, "/a /b [/c]")
	key("2", command)
	if mac {
		key("ArrowLeft", meta|alt)
		wait("previous tab", titles, "[/a] /b /c")
		key("ArrowRight", meta|alt)
		wait("next tab", titles, "/a [/b] /c")
		key("}", meta|shift)
		wait("next tab", titles, "/a /b [/c]")
		key("{", meta|shift)
	}
	wait("second tab", titles, "/a [/b] /c")

	// closed tabs come back in turn, where they were
	key("w", command)
	wait("close", titles, "/a [/c]")
	key("1", command)
	if mac {
		key("w", command)
	} else {
		key("F4", ctrl)
	}
	wait("close", titles, "[/c]")
	key("t", command|shift)
	wait("reopen", titles, "[/a] /c")
	key("t", command|shift)
	wait("reopen", titles, "/a [/b] /c")
	key("t", command|shift)
	wait("nothing to reopen", titles, "/a [/b] /c")

	// links
	click(command, 0)
	wait("link behind", titles, "/a [/b] /link /c")
	click(0, 1)
	wait("middle click", titles, "/a [/b] /link /link /c")
	click(command|shift, 0)
	wait("link in front", titles, "/a /b /link /link [/link] /c")
	for range 3 {
		key("3", command)
		key("w", command)
	}
	wait("closed", titles, "/a /b [/c]")

	// the address field
	key("l", command)
	wait("address", `document.activeElement.id`, "address")
	typed("/typed")
	key("Enter", pick(meta, alt))
	wait("typed", titles, map[bool]string{true: "/a /b [/c] /typed", false: "/a /b /c [/typed]"}[mac])
	key("4", command)
	key("w", command)
	wait("closed", titles, "/a /b [/c]")
	key(pick2(mac, "f", "k"), pick(meta|alt, ctrl))
	wait("search", `document.activeElement.id`, "address")

	// back and forward, but not from a text field
	click(0, 0)
	wait("follow", titles, "/a /b [/link]")
	back, forward := pick(meta, alt), pick(meta, alt)
	key("ArrowLeft", back)
	wait("back", titles, "/a /b [/c]")
	key("ArrowRight", forward)
	wait("forward", titles, "/a /b [/link]")
	if mac {
		key("ArrowLeft", alt)
		time.Sleep(200 * time.Millisecond)
		wait("Option and an arrow", titles, "/a /b [/link]")
	}

	// Escape stops a page that loads, and only that
	typed("/slow")
	eval(`document.getElementById('address').form.requestSubmit(); 0`)
	wait("slow", loading, "true")
	time.Sleep(100 * time.Millisecond)
	if got := eval(loading); got != "true" {
		t.Fatal("the slow page has loaded")
	}
	key("Escape", 0)
	wait("stop", loading, "false")

	// the console, and the history to clear
	key("j", command|pick(alt, shift))
	wait("console", `String(document.querySelector('.inspector')?.contentDocument?.activeElement?.closest('#console, .console, [data-panel=console]') != null || document.querySelector('.inspector')?.contentWindow.location.hash === '#console')`, "true")
	key(pick2(mac, "Backspace", "Delete"), command|shift)
	wait("clear history", `String(document.querySelector('iframe.history')?.contentDocument?.getElementById('confirm')?.open)`, "true")
}

func pick2(mac bool, onMac, other string) string {
	if mac {
		return onMac
	}
	return other
}
