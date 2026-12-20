package main

import (
	"log"
	"runtime"
	"strings"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/app/desktop/engine"
)

// ShowContextMenu shows Chrome's context menu for what the user
// right-clicked, in go-shell's native menu, and carries out the choice. The
// menu waits for the user on a goroutine of its own.
func (v *view) ShowContextMenu(m engine.ContextMenu) {
	go func() {
		command, err := shell.ShowContextMenu(contextMenuItems(m, runtime.GOOS == "windows"))
		if err != nil {
			log.Printf("scout: context menu: %v", err)
			return
		}
		v.runMenuCommand(command, m)
	}()
}

func (v *view) runMenuCommand(command string, m engine.ContextMenu) {
	switch command {
	case "link-tab":
		v.send("open", openTab{URL: m.Link, Background: true})
	case "link-window":
		if err := v.app.newWindow(m.Link); err != nil {
			log.Printf("scout: new window: %v", err)
		}
	case "copy-link":
		writeText(m.Link)
	case "image-tab":
		v.send("open", openTab{URL: m.Image, Background: true})
	case "copy-image":
		writeText(m.Image)
	case "search":
		v.send("open", openTab{URL: engine.SearchURL(m.Selection)})
	case "cut":
		v.tab.Cut()
	case "copy":
		v.tab.Copy()
	case "paste":
		v.tab.Paste(readClipboard)
	case "select-all":
		v.tab.SelectAll()
	case "back":
		v.tab.Back()
	case "forward":
		v.tab.Forward()
	case "reload":
		v.tab.Reload()
	case "inspect":
		// The window opens the inspector, if it is closed; the element is
		// selected once its frontend is ready.
		v.tab.Inspect(m.X, m.Y)
		v.send("inspect", nil)
	}
}

func writeText(text string) {
	if err := shell.WriteClipboard(shell.ClipboardItem{"text/plain": []byte(text)}); err != nil {
		log.Printf("scout: write clipboard: %v", err)
	}
}

// contextMenuItems are Chrome's items for what the user right-clicked: a
// link's and an image's, then a field's or the selection's, or else the
// page's, and Inspect. Windows labels are in sentence case, as there.
func contextMenuItems(m engine.ContextMenu, windows bool) []shell.MenuItem {
	label := func(mac, win string) string {
		if windows {
			return win
		}
		return mac
	}
	var groups [][]shell.MenuItem
	add := func(items ...shell.MenuItem) { groups = append(groups, items) }
	link := m.Link != "" && !strings.HasPrefix(strings.ToLower(m.Link), "javascript:")
	if link {
		add(
			shell.MenuItem{Title: label("Open Link in New Tab", "Open link in new tab"), Command: "link-tab"},
			shell.MenuItem{Title: label("Open Link in New Window", "Open link in new window"), Command: "link-window"},
		)
		add(shell.MenuItem{Title: label("Copy Link Address", "Copy link address"), Command: "copy-link"})
	}
	if m.Image != "" {
		add(
			shell.MenuItem{Title: label("Open Image in New Tab", "Open image in new tab"), Command: "image-tab"},
			shell.MenuItem{Title: label("Copy Image Address", "Copy image address"), Command: "copy-image"},
		)
	}
	switch {
	case m.Editable:
		none := m.Selection == ""
		add(
			shell.MenuItem{Title: label("Cut", "Cut"), Command: "cut", Disabled: none},
			shell.MenuItem{Title: label("Copy", "Copy"), Command: "copy", Disabled: none},
			shell.MenuItem{Title: label("Paste", "Paste"), Command: "paste"},
			shell.MenuItem{Title: label("Select All", "Select all"), Command: "select-all"},
		)
	case m.Selection != "":
		add(
			shell.MenuItem{Title: label("Copy", "Copy"), Command: "copy"},
			shell.MenuItem{Title: "Search DuckDuckGo for “" + excerpt(m.Selection) + "”", Command: "search"},
		)
	case !link && m.Image == "":
		add(
			shell.MenuItem{Title: label("Back", "Back"), Command: "back", Disabled: !m.CanGoBack},
			shell.MenuItem{Title: label("Forward", "Forward"), Command: "forward", Disabled: !m.CanGoForward},
			shell.MenuItem{Title: label("Reload", "Reload"), Command: "reload"},
		)
	}
	add(shell.MenuItem{Title: label("Inspect", "Inspect"), Command: "inspect"})

	var items []shell.MenuItem
	for i, g := range groups {
		if i > 0 {
			items = append(items, shell.MenuItem{Separator: true})
		}
		items = append(items, g...)
	}
	return items
}

// excerpt is the start of the selected text on one line, as a menu item
// quotes it.
func excerpt(text string) string {
	const max = 32
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) <= max {
		return string(r)
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}
