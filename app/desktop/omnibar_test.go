package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

// While an address is typed, the rest of the closest page of the list
// shows after it. →, Tab and End accept it. Enter opens what was typed.
func TestAddressCompletion(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>"+r.URL.Path+"</title>")
	}))
	defer site.Close()
	a, shutdown := application(site.URL+"/start", nil)
	defer shutdown()
	for _, v := range [][2]string{
		{"https://example.org/github", "Hosting"},
		{"https://www.github.com/scout/Issues?q=a", "Issues"},
		{"https://golang.example/", "Go"},
		{site.URL + "/guide/one", "One"},
	} {
		a.history.Visit(v[0], v[1])
	}
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	w := openWindowPage(t, b, server.URL)
	w.wait("the first tab", windowTabs, "[/start]")

	press := func(keys ...string) {
		t.Helper()
		if err := w.page.Do(func(c *browser.Context) {
			for _, k := range keys {
				init := browser.KeyInit{Key: k}
				if len(k) == 1 {
					init.Text = k
				}
				c.KeyDown(init)
				c.KeyUp(init)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	typing := func(text string) {
		t.Helper()
		for _, r := range text {
			press(string(r))
		}
	}
	start := func() {
		t.Helper()
		press("Escape", "Escape")
		w.eval(`document.getElementById('address').blur(), document.getElementById('address').focus(), 0`)
	}
	// value|ghost text, after the reply to the last key
	const field = `(() => {
		const a = document.getElementById('address'), g = document.getElementById('completion');
		return a.value + '|' + (g.hidden ? '' : g.lastElementChild.textContent) })()`
	const row = `document.querySelector('#suggestions [aria-selected=true]')?.dataset.url ?? 'typed'`

	for _, tc := range []struct{ text, rest string }{
		{"g", "olang.example"}, // the most recent of two
		{"GITHUB.com/s", "cout/Issues?q=a"},
		{"www.gi", "thub.com/scout/Issues?q=a"},
		{"https://go", "lang.example"},
		{"golang.example", ""}, // all of it
		{"h", ""},
		{"hosting", ""}, // a title
		{"git hub", ""},
	} {
		start()
		typing(tc.text)
		w.wait("typing "+tc.text, field, tc.text+"|"+tc.rest)
	}

	// Typing goes on over the ghost text, and Backspace takes a typed letter.
	start()
	typing("gi")
	w.wait("ghost text", field, "gi|thub.com/scout/Issues?q=a")
	press("t")
	if got := w.eval(field); got != "git|hub.com/scout/Issues?q=a" {
		t.Errorf("before the reply: %s", got)
	}
	press("x")
	w.wait("no match", field, "gitx|")
	press("Backspace")
	w.wait("a match again", field, "git|hub.com/scout/Issues?q=a")

	for _, key := range []string{"ArrowRight", "Tab", "End"} {
		start()
		typing("gi")
		w.wait("ghost text", field, "gi|thub.com/scout/Issues?q=a")
		press(key)
		w.wait(key+" accepts", field, "https://www.github.com/scout/Issues?q=a|")
		w.wait("its row", row, "https://www.github.com/scout/Issues?q=a")
		press("Escape")
		w.wait("Escape restores the text", field, "gi|")
	}

	// Accepted before the reply to the last key.
	start()
	typing("gi")
	w.wait("ghost text", field, "gi|thub.com/scout/Issues?q=a")
	press("t", "ArrowRight")
	w.wait("the reply", `document.querySelector('#suggestions [role=option] span').textContent`, "git")
	w.wait("still accepted", field, "https://www.github.com/scout/Issues?q=a|")

	// Within the text the arrow moves the caret.
	start()
	typing("gi")
	w.wait("ghost text", field, "gi|thub.com/scout/Issues?q=a")
	press("ArrowLeft", "ArrowRight")
	w.wait("the caret moved", field, "gi|thub.com/scout/Issues?q=a")

	// A previewed row hides the ghost text.
	press("ArrowDown")
	w.wait("a preview", `String(document.getElementById('completion').hidden)`, "true")

	// Enter opens the typed address, and an accepted one once accepted.
	start()
	typing(site.URL + "/guide")
	w.wait("ghost text", field, site.URL+"/guide|/one")
	press("Enter")
	w.wait("the typed address", windowTabs, "[/guide]")
	start()
	typing(site.URL + "/guide/")
	w.wait("ghost text", field, site.URL+"/guide/|one")
	press("Tab", "Enter")
	w.wait("the accepted address", windowTabs, "[/guide/one]")
}
