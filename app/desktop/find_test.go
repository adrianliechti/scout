package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// TestFindBar runs the window's own page: the find bar searches the page of
// the tab in front.
func TestFindBar(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>"+r.URL.Path+`</title><body style="font:20px sans-serif"><h1>Top 6: Der beste elektrische Handwärmer</h1>
			<p>Die besten elektrischen Modelle, auch nichtelektrische.`)
	}))
	defer site.Close()
	handler, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(handler)
	defer server.Close()

	b := browser.New(browser.Options{})
	defer b.Close()
	window := b.NewPage()
	window.SetViewport(900, 500)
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
	wait := func(script, want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if got = eval(script); got == want {
				return
			}
		}
		t.Fatalf("%s: %q, want %q", script, got, want)
	}
	key := func(k string, modifiers int) {
		t.Helper()
		text := ""
		if len(k) == 1 && modifiers == 0 {
			text = k
		}
		do(func(c *browser.Context) {
			init := browser.KeyInit{Key: k, Text: text, Modifiers: modifiers}
			c.KeyDown(init)
			c.KeyUp(init)
		})
	}
	command := func(name string) {
		eval(`dispatchEvent(new CustomEvent('shell:command', { detail: '` + name + `' })); 0`)
	}
	visit := func(path string) {
		t.Helper()
		eval(`(() => { const a = document.getElementById('address'); a.focus(); a.value = '` + site.URL + path + `'; a.form.requestSubmit(); return 0 })()`)
		wait(`document.querySelector('[aria-selected=true]').textContent.trim() + document.querySelector('.tab:has([aria-selected=true])').classList.contains('loading')`, path+"false")
	}
	const (
		shown   = `String(!document.getElementById('find').hidden)`
		status  = `document.querySelector('#find [role=status]').textContent`
		focused = `document.activeElement.closest('#find') ? 'find' : document.activeElement.className`
		shift   = 8
	)
	visit("/a")
	wait(shown, "false")
	command("find")
	wait(shown, "true")
	wait(focused, "find")
	do(func(c *browser.Context) { c.InsertText("elektrische") })
	wait(status, "1 of 3 matches")
	key("Enter", 0)
	wait(status, "2 of 3 matches")
	key("Enter", shift)
	wait(status, "1 of 3 matches")
	command("find-previous")
	wait(status, "3 of 3 matches")
	eval(`document.querySelector('#find .next').click(); 0`)
	wait(status, "1 of 3 matches")
	eval(`(() => { const s = document.querySelector('#find select'); s.value = 'starts'; s.dispatchEvent(new Event('change')); return 0 })()`)
	wait(status, "1 of 2 matches")
	if name := os.Getenv("SCOUT_FIND_SCREENSHOT"); name != "" {
		time.Sleep(300 * time.Millisecond)
		shot, err := window.Screenshot(t.Context(), browser.ScreenshotOptions{Scale: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, shot, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// another tab has a search of its own, for the same text at first
	command("new")
	wait(shown, "false")
	visit("/b")
	command("find-next")
	wait(status, "1 of 2 matches")
	do(func(c *browser.Context) { c.InsertText("xyz") })
	wait(status, "Not found")
	eval(`document.querySelector('[role=tab]').click(); 0`)
	wait(status, "1 of 2 matches")
	wait(`document.querySelector('#find input').value`, "elektrische")

	// Escape goes back to the page, and another page ends the search
	eval(`document.querySelector('#find input').focus(); 0`)
	key("Escape", 0)
	wait(shown, "false")
	wait(focused, "viewport")
	command("find") // (for what was searched for last, selected)
	wait(status, "Not found")
	do(func(c *browser.Context) { c.InsertText("beste") })
	wait(status, "1 of 2 matches")
	visit("/c")
	wait(shown, "false")
}
