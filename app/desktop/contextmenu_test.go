package main

import (
	"context"
	"strings"
	"testing"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/internal/providers/search"
)

// menu lists a menu's commands, "-" for a separator, and the disabled
// ones in parentheses.
func menu(items []shell.MenuItem) string {
	var out []string
	for _, item := range items {
		switch {
		case item.Separator:
			out = append(out, "-")
		case item.Disabled:
			out = append(out, "("+item.Command+")")
		default:
			out = append(out, item.Command)
		}
	}
	return strings.Join(out, " ")
}

func TestContextMenuItems(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    engine.ContextMenu
		want string
	}{
		{"page", engine.ContextMenu{CanGoBack: true}, "back (forward) reload - export-pdf export-image - inspect"},
		{"link", engine.ContextMenu{Link: "https://go.dev/"}, "link-tab link-window - copy-link - inspect"},
		{"script link", engine.ContextMenu{Link: "JavaScript:void(0)"}, "(back) (forward) reload - export-pdf export-image - inspect"},
		{"image", engine.ContextMenu{Image: "https://go.dev/a.png"}, "image-tab copy-image - inspect"},
		{"linked image", engine.ContextMenu{Link: "https://go.dev/", Image: "https://go.dev/a.png"},
			"link-tab link-window - copy-link - image-tab copy-image - inspect"},
		{"selection", engine.ContextMenu{Selection: "gopher"}, "copy search - inspect"},
		{"selected link", engine.ContextMenu{Link: "https://go.dev/", Selection: "Go"},
			"link-tab link-window - copy-link - copy search - inspect"},
		{"field", engine.ContextMenu{Editable: true}, "(undo) (redo) - (cut) (copy) paste select-all - inspect"},
		{"field selection", engine.ContextMenu{Editable: true, CanUndo: true, Selection: "x"}, "undo (redo) - cut copy paste select-all - inspect"},
	} {
		if got := menu(contextMenuItems(tc.m, "Google", false)); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}

	link := engine.ContextMenu{Link: "https://go.dev/", Selection: "a  very\nlong selection that goes on and on"}
	mac, win := contextMenuItems(link, "Google", false), contextMenuItems(link, "Google", true)
	if mac[0].Title != "Open Link in New Tab" || win[0].Title != "Open link in new tab" {
		t.Errorf("labels %q and %q", mac[0].Title, win[0].Title)
	}
	if item := mac[len(mac)-3].Title; item != "Search Google for “a very long selection that goes…”" {
		t.Errorf("search item %q", item)
	}
	if got := menu(contextMenuItems(engine.ContextMenu{}, "Google", true)); !strings.Contains(got, " - settings - ") {
		t.Errorf("missing Windows Settings item in %q", got)
	}
}

func TestExcerpt(t *testing.T) {
	for in, want := range map[string]string{
		"gopher":                  "gopher",
		"  two\n\tlines  ":        "two lines",
		strings.Repeat("ab ", 20): "ab ab ab ab ab ab ab ab ab ab a…",
	} {
		if got := excerpt(in); got != want {
			t.Errorf("excerpt(%q) = %q, want %q", in, got, want)
		}
	}
}

// The menu's choices open tabs and windows of the app, and the inspector.
func TestRunMenuCommand(t *testing.T) {
	var opened windowLog
	a := newApp(t.Context(), nil, nil, nil)
	a.open = opened.open
	v := &view{ctx: context.Background(), cancel: func() {}, events: make(chan event, 8), app: a}
	m := engine.ContextMenu{Link: "https://go.dev/doc", Image: "https://go.dev/a.png", Selection: "go modules"}

	v.runMenuCommand("link-tab", m)
	v.runMenuCommand("image-tab", m)
	v.runMenuCommand("search", m)
	for _, want := range []openTab{
		{URL: "https://go.dev/doc", Background: true},
		{URL: "https://go.dev/a.png", Background: true},
		{URL: search.Default().URL("go modules")},
	} {
		if ev := <-v.events; ev.Type != "open" || ev.Data != want {
			t.Errorf("got %+v, want to open %+v", ev, want)
		}
	}
	v.runMenuCommand("link-window", m)
	if len(opened) != 1 || opened[0].Params["open"] != "https://go.dev/doc" {
		t.Errorf("new window %+v", opened)
	}
	v.runMenuCommand("", m) // dismissed
	select {
	case ev := <-v.events:
		t.Errorf("a dismissed menu sent %+v", ev)
	default:
	}
}

// The menus of Back and Forward list up to twelve entries, then Show Full
// History.
func TestHistoryMenuItems(t *testing.T) {
	var items []engine.HistoryItem
	for i := range 14 {
		items = append(items, engine.HistoryItem{Title: strings.Repeat("x", i*10), Delta: -1 - i})
	}
	menu := historyMenuItems(items, false)
	if len(menu) != 14 || menu[0].Command != "go:-1" || menu[11].Command != "go:-12" || !menu[12].Separator ||
		menu[13] != (shell.MenuItem{Title: "Show Full History", Command: "history", Symbol: icons["history"].symbol, Glyph: icons["history"].glyph}) {
		t.Fatalf("menu: %+v", menu)
	}
	if n := len([]rune(menu[11].Title)); n > 60 {
		t.Errorf("a title of %d characters", n)
	}
	if historyMenuItems(items[:1], true)[2].Title != "Show full history" {
		t.Error("Windows labels are in sentence case")
	}
}

// TestHistoryPageMenuItems checks the History page's menu: for a page, for
// pages, and for days.
func TestHistoryPageMenuItems(t *testing.T) {
	list := func(items []shell.MenuItem) string {
		var out []string
		for _, it := range items {
			if it.Separator {
				out = append(out, "-")
			} else {
				out = append(out, it.Command)
			}
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		pages int
		want  string
	}{
		{1, "open tab window - copy - delete"},
		{3, "tab - copy - delete"},
		{0, "delete"},
	} {
		if got := list(historyPageMenuItems(c.pages, false)); got != c.want {
			t.Errorf("%d pages: %s, want %s", c.pages, got, c.want)
		}
	}
	if got := historyPageMenuItems(1, true)[1].Title; got != "Open in new tab" {
		t.Errorf("on Windows: %q", got)
	}
}
