package main

import (
	"strings"

	"github.com/adrianliechti/go-shell"
)

// labels picks the menu titles of the platform: Windows writes them in
// sentence case.
func labels(windows bool) func(mac, win string) string {
	return func(mac, win string) string {
		if windows {
			return win
		}
		return mac
	}
}

// icons are what the native menus show for their commands: a name in SF
// Symbols on macOS, a character of Segoe Fluent Icons on Windows.
var icons = map[string]struct{ symbol, glyph string }{
	"new":            {"plus", "\uE710"},
	"new-right":      {"plus", "\uE710"},
	"window":         {"macwindow.badge.plus", "\uE78B"},
	"private-window": {"eyeglasses", "\uE727"},
	"close":          {"xmark", "\uE711"},
	"close-others":   {"rectangle.stack.badge.minus", "\uE8E6"},
	"close-right":    {"arrow.right.to.line", "\uE89F"},
	"reopen":         {"arrow.uturn.backward.square", "\uE7A7"},
	"duplicate":      {"plus.square.on.square", "\uE8C8"},
	"move-new":       {"macwindow.on.rectangle", "\uE8A7"},
	"move":           {"macwindow", "\uE8A7"},
	"address":        {"character.cursor.ibeam", "\uE8AC"},
	"open-file":      {"folder", "\uE838"},
	"open":           {"arrow.up.forward.square", "\uE8A7"},
	"back":           {"chevron.backward", "\uE72B"},
	"forward":        {"chevron.forward", "\uE72A"},
	"reload":         {"arrow.clockwise", "\uE72C"},
	"history":        {"clock.arrow.circlepath", "\uE81C"},
	"inspect":        {"hammer", "\uEC7A"},
	"find":           {"magnifyingglass", "\uE721"},
	"find-next":      {"chevron.down", "\uE70D"},
	"find-previous":  {"chevron.up", "\uE70E"},
	"export-pdf":     {"arrow.down.document", "\uE74E"},
	"export-image":   {"photo", "\uE91B"},
	"settings":       {"gear", "\uE713"},
	"tab":            {"plus.rectangle.on.rectangle", "\uE710"},
	"link-tab":       {"plus.rectangle.on.rectangle", "\uE710"},
	"link-window":    {"macwindow.badge.plus", "\uE78B"},
	"copy-link":      {"link", "\uE71B"},
	"image-tab":      {"photo", "\uE91B"},
	"copy-image":     {"link", "\uE71B"},
	"search":         {"magnifyingglass", "\uE721"},
	"undo":           {"arrow.uturn.backward", "\uE7A7"},
	"redo":           {"arrow.uturn.forward", "\uE7A6"},
	"cut":            {"scissors", "\uE8C6"},
	"copy":           {"document.on.document", "\uE8C8"},
	"paste":          {"document.on.clipboard", "\uE77F"},
	"select-all":     {"character.textbox", "\uE8B3"},
	"delete":         {"trash", "\uE74D"},
}

// addIcons gives menu items the icons of their commands. What follows a
// colon in a command doesn't matter.
func addIcons(items []shell.MenuItem) []shell.MenuItem {
	for i := range items {
		command, _, _ := strings.Cut(items[i].Command, ":")
		icon := icons[command]
		items[i].Symbol, items[i].Glyph = icon.symbol, icon.glyph
	}
	return items
}
