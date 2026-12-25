// The iPhone and iPad app has one tab and no persistent store. UIKit owns
// the window, the address bar, gestures and text input. Scout owns the page.
package main

import (
	"runtime"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

type display interface {
	draw(browser.CompositorFrame, engine.ScrollState)
	locate(engine.Location)
	keyboard(kind string)
}

type view struct {
	display
	browser *browser.Browser
	tab     *engine.Tab
	surface surface
}

func (v *view) open(screen display, width, height, scale float64, dark, tablet bool) {
	v.display = screen
	device := "iPhone"
	if tablet {
		device = "iPad"
	}
	v.browser = browser.New(browser.Options{
		Cache: browser.MemoryCache(), CacheSize: 32 << 20,
		LoadImages: true, LoadFonts: true,
		UserAgent: "Mozilla/5.0 (" + device + ") Mobile Scout/1.0",
		Device:    &browser.Device{Cores: runtime.NumCPU(), Architecture: "arm"},
	})
	v.tab = engine.NewTab(v.browser, v, geometry(width, height), width, height, scale, dark, "")
}

func geometry(width, height float64) browser.Window {
	w, h := int(width), int(height)
	return browser.Window{Width: w, Height: h, Screen: browser.Screen{Width: w, Height: h}}
}

func (v *view) resize(width, height, scale float64, dark bool) {
	v.tab.SetWindow(geometry(width, height))
	v.tab.Resize(width, height, scale)
	v.tab.SetPrefersDark(dark)
}

func (v *view) close() {
	v.tab.Close()
	v.browser.Close()
}

func (v *view) input(action, text string) {
	t := v.tab
	switch action {
	case "navigate":
		t.Navigate(text)
	case "home":
		t.Home()
	case "back":
		t.Back()
	case "forward":
		t.Forward()
	case "reload":
		t.Reload()
	case "stop":
		t.Stop()
	case "hide", "show":
		t.SetHidden(action == "hide")
	case "insert":
		t.InsertText(text)
	case "enter", "delete":
		key := browser.KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"}
		if action == "delete" {
			key = browser.KeyInit{Key: "Backspace", Code: "Backspace", KeyCode: 8}
		}
		t.Key(true, key)
		t.Key(false, key)
	}
}

func (v *view) ShowFrame(f browser.CompositorFrame, scroll engine.ScrollState) {
	v.surface.update(&f)
	v.draw(f, scroll)
}

func (v *view) ShowLocation(loc engine.Location)  { v.locate(loc) }
func (v *view) OpenTab(w browser.WindowOpenEvent) { v.tab.OpenHere(w) }
func (*view) ShowHover(string, string)            {}
func (*view) ShowContextMenu(engine.ContextMenu)  {}
func (*view) SetClipboard(browser.ClipboardItem)  {}
func (*view) DevToolsMessages([]byte)             {}
func (*view) ShowHighlight(*devtools.Highlight)   {}
func (*view) ShowInspectMode(bool)                {}
