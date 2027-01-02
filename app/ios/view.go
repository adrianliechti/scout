// The iPhone and iPad app has one tab and no persistent store. UIKit owns
// the window, the address bar, gestures and text input. Scout owns the page.
package main

import (
	"errors"
	"runtime"
	"strconv"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

type display interface {
	draw(browser.CompositorFrame, engine.ScrollState)
	locate(engine.Location)
	keyboard(kind string)
	clipboard(text []byte)
}

// The same tab can run on the host for tests without an Apple media stack.
type mediaDisplay interface {
	browser.MediaHost
	players() (*browser.VideoPlayer, *browser.AudioPlayer)
}

type view struct {
	display
	browser *browser.Browser
	tab     *engine.Tab
	surface surface
	videos  videoViewport
}

type device struct {
	tablet bool
	major  int
}

// Mobile sites use the iOS version to select their player and UI. Include
// the major version only, and identify Scout consistently on every site.
func (d device) userAgent() string {
	model := "iPhone; CPU iPhone OS "
	if d.tablet {
		model = "iPad; CPU OS "
	}
	return "Mozilla/5.0 (" + model + strconv.Itoa(d.major) + "_0 like Mac OS X) Mobile Scout/1.0"
}

func (v *view) open(screen display, width, height, scale float64, dark bool, d device) {
	v.display = screen
	opts := browser.Options{
		Cache: browser.MemoryCache(), CacheSize: 32 << 20,
		LoadImages: true, LoadFonts: true,
		UserAgent: d.userAgent(),
		Device:    &browser.Device{Cores: runtime.NumCPU(), Architecture: "arm"},
	}
	var host engine.View = v
	if player, ok := screen.(mediaDisplay); ok {
		opts.Video, opts.Audio = player.players()
		type playerView struct {
			*view
			browser.MediaHost
		}
		pv := playerView{v, player}
		host = pv
		if codecs, ok := player.(browser.CodecHost); ok {
			host = struct {
				playerView
				browser.CodecHost
			}{pv, codecs}
		}
	}
	v.browser = browser.New(opts)
	v.tab = engine.NewTab(v.browser, host, geometry(width, height), width, height, scale, dark, "")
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
	case "exit-fullscreen":
		t.ExitFullscreen()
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
		v.videos.setHidden(action == "hide")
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
	v.videos.update(&f, scroll.UserSeq)
	v.surface.update(&f)
	v.draw(f, scroll)
}

func (v *view) SetClipboard(item browser.ClipboardItem) error {
	text, ok := item["text/plain"]
	if !ok {
		return errors.New("iOS clipboard requires plain text")
	}
	v.clipboard(text)
	return nil
}

func (v *view) ShowLocation(loc engine.Location)  { v.locate(loc) }
func (v *view) OpenTab(w browser.WindowOpenEvent) { v.tab.OpenHere(w) }
func (*view) ShowHover(string, string)            {}
func (*view) ShowContextMenu(engine.ContextMenu)  {}
func (*view) DevToolsMessages([]byte)             {}
func (*view) ShowHighlight(*devtools.Highlight)   {}
func (*view) ShowInspectMode(bool)                {}
