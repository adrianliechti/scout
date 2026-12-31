package main

import (
	"log"
	"runtime"
	"strconv"
	"strings"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/internal/engine"
)

// showHistoryMenu shows the menu of the Back button (forward: Forward), as
// Chrome does for a right-click or a long press: the entries of the
// session history in that direction, nearest first, and Show Full
// History, and goes where the user picks.
func (v *view) showHistoryMenu(forward bool) {
	items := v.tab.SessionHistory(forward)
	if len(items) == 0 {
		return
	}
	go func() {
		command, err := shell.ShowContextMenu(historyMenuItems(items, runtime.GOOS == "windows"))
		if err != nil {
			log.Printf("scout: history menu: %v", err)
			return
		}
		if command == "history" {
			v.send("command", "history")
		} else if delta, err := strconv.Atoi(strings.TrimPrefix(command, "go:")); err == nil && delta != 0 {
			v.tab.Go(delta)
		}
	}()
}

// maxHistoryMenu is how many entries the menus of Back and Forward list,
// as in Chrome.
const maxHistoryMenu = 12

func historyMenuItems(items []engine.HistoryItem, windows bool) []shell.MenuItem {
	var menu []shell.MenuItem
	for _, it := range items[:min(len(items), maxHistoryMenu)] {
		menu = append(menu, shell.MenuItem{Title: excerptN(it.Title, 60), Command: "go:" + strconv.Itoa(it.Delta)})
	}
	return append(menu, shell.MenuItem{Separator: true},
		addIcons([]shell.MenuItem{{Title: labels(windows)("Show Full History", "Show full history"), Command: "history"}})[0])
}

// showHistoryPageMenu shows the context menu of the rows selected on the
// History page, as Safari's: for the pages at urls, or for days (none).
// It opens a page in a new window and copies addresses itself, and tells
// the page what else the user picked: to open the pages (open, tab) or to
// delete the rows (delete).
func (v *view) showHistoryPageMenu(urls []string) {
	go func() {
		command, err := shell.ShowContextMenu(historyPageMenuItems(len(urls), runtime.GOOS == "windows"))
		if err != nil {
			log.Printf("scout: history menu: %v", err)
			return
		}
		switch command {
		case "":
		case "window":
			if err := v.app.newWindow(urls[0], v.private); err != nil {
				log.Printf("scout: new window: %v", err)
			}
		case "copy":
			writeText(strings.Join(urls, "\n"))
		default:
			v.send("history-page-menu", command)
		}
	}()
}

func historyPageMenuItems(pages int, windows bool) []shell.MenuItem {
	title := labels(windows)
	var menu []shell.MenuItem
	switch {
	case pages == 1:
		menu = append(menu,
			shell.MenuItem{Title: "Open", Command: "open"},
			shell.MenuItem{Title: title("Open in New Tab", "Open in new tab"), Command: "tab"},
			shell.MenuItem{Title: title("Open in New Window", "Open in new window"), Command: "window"},
			shell.MenuItem{Separator: true},
			shell.MenuItem{Title: title("Copy Address", "Copy address"), Command: "copy"},
			shell.MenuItem{Separator: true})
	case pages > 1:
		menu = append(menu,
			shell.MenuItem{Title: title("Open in New Tabs", "Open in new tabs"), Command: "tab"},
			shell.MenuItem{Separator: true},
			shell.MenuItem{Title: title("Copy Addresses", "Copy addresses"), Command: "copy"},
			shell.MenuItem{Separator: true})
	}
	return addIcons(append(menu, shell.MenuItem{Title: "Delete", Command: "delete"}))
}

// ShowContextMenu shows Chrome's context menu for what the user
// right-clicked, in go-shell's native menu, and carries out the choice. The
// menu waits for the user on a goroutine of its own.
func (v *view) ShowContextMenu(m engine.ContextMenu) {
	go func() {
		command, err := shell.ShowContextMenu(contextMenuItems(m, v.SearchProvider().Name, runtime.GOOS == "windows"))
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
		v.send("open", openTab{URL: m.Link, Origin: m.Origin, Background: true})
	case "link-window":
		if err := v.app.openWindow(openWindow{url: m.Link, origin: m.Origin, private: v.private}); err != nil {
			log.Printf("scout: new window: %v", err)
		}
	case "copy-link":
		writeText(m.Link)
	case "image-tab":
		v.send("open", openTab{URL: m.Image, Origin: m.Origin, Background: true})
	case "copy-image":
		writeText(m.Image)
	case "search":
		v.send("open", openTab{URL: v.SearchProvider().URL(m.Selection)})
	case "undo":
		v.tab.Undo()
	case "redo":
		v.tab.Redo()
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
	case "settings":
		v.send("command", command)
	case "export-pdf":
		v.export("pdf")
	case "export-image":
		v.export("image")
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
// page's, and Inspect. search names the provider of web searches. Windows
// labels are in sentence case, as there.
func contextMenuItems(m engine.ContextMenu, search string, windows bool) []shell.MenuItem {
	label := labels(windows)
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
			shell.MenuItem{Title: label("Undo", "Undo"), Command: "undo", Disabled: !m.CanUndo},
			shell.MenuItem{Title: label("Redo", "Redo"), Command: "redo", Disabled: !m.CanRedo},
		)
		add(
			shell.MenuItem{Title: label("Cut", "Cut"), Command: "cut", Disabled: none},
			shell.MenuItem{Title: label("Copy", "Copy"), Command: "copy", Disabled: none},
			shell.MenuItem{Title: label("Paste", "Paste"), Command: "paste"},
			shell.MenuItem{Title: label("Select All", "Select all"), Command: "select-all"},
		)
	case m.Selection != "":
		add(
			shell.MenuItem{Title: label("Copy", "Copy"), Command: "copy"},
			shell.MenuItem{Title: "Search " + search + " for “" + excerpt(m.Selection) + "”", Command: "search"},
		)
	case !link && m.Image == "":
		add(
			shell.MenuItem{Title: label("Back", "Back"), Command: "back", Disabled: !m.CanGoBack},
			shell.MenuItem{Title: label("Forward", "Forward"), Command: "forward", Disabled: !m.CanGoForward},
			shell.MenuItem{Title: label("Reload", "Reload"), Command: "reload"},
		)
		// (where Chrome has Save As and Print)
		add(
			shell.MenuItem{Title: label("Export as PDF…", "Export as PDF…"), Command: "export-pdf"},
			shell.MenuItem{Title: label("Export as Image…", "Export as image…"), Command: "export-image"},
		)
		if windows { // Windows has no File menu.
			add(shell.MenuItem{Title: "Settings…", Command: "settings"})
		}
	}
	add(shell.MenuItem{Title: label("Inspect", "Inspect"), Command: "inspect"})

	var items []shell.MenuItem
	for i, g := range groups {
		if i > 0 {
			items = append(items, shell.MenuItem{Separator: true})
		}
		items = append(items, g...)
	}
	return addIcons(items)
}

// excerpt is the start of the selected text on one line, as a menu item
// quotes it.
func excerpt(text string) string { return excerptN(text, 32) }

// excerptN is the start of text on one line, up to max characters.
func excerptN(text string, max int) string {
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) <= max {
		return string(r)
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}
