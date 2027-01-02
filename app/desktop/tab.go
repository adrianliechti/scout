package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"log"
	"math"
	"net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/internal/providers/search"
	"github.com/adrianliechti/scout/layout"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Each socket shows one tab in a window. Switching tabs leaves the page,
// history and inspector alive. Closing the tab or losing the window closes
// the socket, and with it the page, unless the window let go of it for
// another one (moving.go).
// Its window (the window query parameter) has the browser its page is
// in, and the renderer that paints it. The pages of private windows are
// not recorded in the browsing history.
func serveTab(a *app, w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	renderer := a.renderer(window)
	b, private := a.browserFor(window)
	if b == nil {
		http.Error(w, "the window is closed", http.StatusGone)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(2 << 20)

	var open input
	if wsjson.Read(a.ctx, conn, &open) != nil || open.Type != "open" || !open.validSize() {
		return
	}
	v, err := a.adopt(open.Tab, b)
	if err != nil {
		log.Printf("scout: move tab: %v", err)
		return
	}
	moved := v != nil
	if moved {
		v.attachWindow(window)
		v.mediaHost.move(renderer)
		v.tab.SetHidden(open.Hidden)
		v.tab.SetPrefersDark(open.Dark)
		resize := open
		resize.Type = "resize"
		resize.apply(v.tab)
		v.tab.Moved()
	} else if v = a.openTab(window, b, renderer, open, private); v == nil {
		return
	}
	left := false
	defer func() {
		if !left {
			v.close()
		}
	}()
	var native *nativePage
	if renderer != nil && open.validViewport() {
		if surface, err := renderer.NewSurface(); err == nil {
			native = &nativePage{surface: surface, video: v.video}
			native.viewport(open)
		} else {
			log.Printf("Using canvas: %v", err)
		}
	}
	show := &showing{view: v, conn: conn, window: window, hidden: open.Hidden, moved: moved,
		stop: make(chan struct{}), stopped: make(chan struct{})}
	hasSurface := native != nil
	go func() {
		defer close(show.stopped)
		show.write(native)
	}()
	if !show.read(a, hasSurface) {
		return
	}
	// The other window shows the page once this one is done with it.
	close(show.stop)
	<-show.stopped
	if v.ctx.Err() != nil {
		return
	}
	id := a.park(v)
	left = true
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	if wsjson.Write(ctx, conn, event{"left", id}) == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
}

// openTab opens a page for a window (nil: the app is shutting down).
func (a *app) openTab(window string, b *browser.Browser, renderer *shell.Renderer, open input, private bool) *view {
	ctx, cancel := context.WithCancel(a.ctx)
	v := &view{ctx: ctx, cancel: cancel, events: make(chan event, 64), frames: make(chan paintRequest), painted: make(chan struct{}, 1),
		mediaHost: newMediaHost(renderer), app: a, browser: b, private: private}
	v.attachWindow(window)
	var shown engine.View = v
	if !private && a.history != nil {
		shown = recordingView{v, a.history}
	}
	if open.NewTab && open.Text == "" && a.prefs != nil {
		g := a.prefs.general()
		open.Text = g.StartPage(g.NewTabs)
	}
	if open.Text != "" && !a.prefs.waitForFilters(ctx) {
		cancel()
		return nil
	}
	v.tab = engine.NewTabFrom(b, shown, open.Window, open.Width, open.Height, open.Scale, open.Dark,
		browser.WindowOpenEvent{URL: open.Text, Origin: open.Origin, Sandbox: open.Sandbox, Background: open.Hidden})
	return v
}

// Native prompts belong to the current window. A move ends them without
// hiding or unloading the document. The window may still be opening when
// the tab starts, so look up the native handle only when needed.
type tabWindow struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
}

func (v *view) attachWindow(id string) {
	ctx, cancel := context.WithCancel(v.ctx)
	v.owner.Store(&tabWindow{id, ctx, cancel})
}

func (v *view) detachWindow() {
	if w := v.owner.Swap(nil); w != nil {
		w.cancel()
	}
}

// close closes the page.
func (v *view) close() {
	v.cancel()
	v.tab.Close()
	v.mediaHost.close()
}

// showing is a tab in a window, as long as their socket lasts.
type showing struct {
	*view
	conn    *websocket.Conn
	window  string
	hidden  bool          // initial visibility
	moved   bool          // another window showed the tab before
	stop    chan struct{} // closed to end write between two messages
	stopped chan struct{} // write ended
}

// read passes on what the window sends, until its socket closes, or it lets
// go of the tab for another window to show: it returns true for that.
func (s *showing) read(a *app, hasSurface bool) bool {
	v, tab, ctx := s.view, s.tab, s.ctx
	for {
		var in input
		if wsjson.Read(ctx, s.conn, &in) != nil {
			return false
		}
		switch in.Type {
		case "painted":
			select {
			case v.painted <- struct{}{}:
			default:
			}
			continue
		case "leave":
			tab.DevToolsDisconnect()
			tab.FindDone()
			tab.ExitFullscreen()
			return true
		case "home":
			if a.prefs != nil {
				if home := a.prefs.general().Homepage; home != "" {
					in.Type, in.Text = "navigate", home
				}
			}
		case "suggest":
			if !v.private && a.history != nil {
				v.send("suggestions", a.history.suggest(in.Seq, in.Text))
			} else {
				v.send("suggestions", engine.Suggest(in.Seq, in.Text, nil))
			}
			continue
		case "open-file":
			if !v.private {
				go a.pickDocument(ctx, s.window, shell.PickFiles)
			}
			continue
		case "export":
			v.export(in.Text)
			continue
		case "history-menu":
			v.showHistoryMenu(in.Text == "forward")
			continue
		case "history-page-menu":
			v.showHistoryPageMenu(strings.Fields(in.Text))
			continue
		case "resize", "scroll", "hidden", "disconnect", "cover":
			if (hasSurface || in.Type == "hidden") && (in.Type != "resize" || in.validViewport()) && (in.Type != "scroll" || in.validPinch()) {
				select {
				case v.events <- event{"viewport", viewport{s.conn, in}}:
				case <-ctx.Done():
					return false
				case <-s.stopped:
					return false
				}
			}
		}
		if in.Type == "navigate" && !a.prefs.waitForFilters(ctx) {
			return false
		}
		in.apply(tab)
	}
}

// viewport is a change of the viewport that a window sent. Another window
// that shows the tab by then has its own.
type viewport struct {
	from *websocket.Conn
	input
}

// The viewport of a resize or open: Width and Height in CSS px of the
// page, which Zoom (the page zoom) makes CSS px of the window, and Scale
// device px per CSS px of the page. Left and Top place it in the window
// (CSS px of the window), Ratio device px per CSS px of the window. Render
// is the scale to render the page at while a pinch magnifies it, which a
// magnify changes when the pinch ends (with the viewport, unchanged).
// Window is where the window is, and its screen; a window message tells
// when it moved.
//
// A scroll scrolls the page to Mouse.X, Y (CSS px of the page), as of the
// Shift of the last frame shown (engine.ScrollState). The window
// shows the Visual part of its viewport, which a pinch magnifies Pinch
// times (1 or 0: none, and all of it).
type input struct {
	Type, Text           string
	Width, Height, Scale float64
	Left, Top, Ratio     float64
	Zoom, Render         float64
	Window               browser.Window
	Pinch                float64
	Visual               layout.Rect
	Mouse                browser.MouseInit
	Key                  browser.KeyInit
	Seq                  uint64
	Shift                float64
	Glide                bool // a scroll that isn't the user's (engine.Tab.Glide)
	Hidden, Scroll, Dark bool
	Modal                bool // cover the entire native surface for a dialog
	NewTab               bool
	WordStarts, Back     bool            // of a find, a find-next
	Origin               string          // of the page that opens the tab (engine.NewTabFrom), or what it shows (open-here)
	Sandbox              browser.Sandbox // from that page
	Tab                  string          // the tab that another window let go of, to show (app.park)
}

// Limits of the viewport: at most maxScale device px per CSS px of the
// page, maxPixels device px in all, page zoom from minZoom to maxZoom and
// pinches up to maxPinch.
const (
	maxScale  = 16
	maxPixels = 32 << 20
	minZoom   = 0.25
	maxZoom   = 5
	maxPinch  = 5
)

func (in input) validSize() bool {
	return in.Width >= 1 && in.Width <= 8192 && in.Height >= 1 && in.Height <= 8192 &&
		in.Scale > 0 && in.Scale <= maxScale && in.Width*in.Height*in.Scale*in.Scale <= maxPixels
}

func (in input) validViewport() bool {
	return in.validSize() && in.Ratio >= 0.25 && in.Ratio <= 16 && math.Abs(in.Left) <= 32768 && math.Abs(in.Top) <= 32768 &&
		(in.Zoom == 0 || in.Zoom >= minZoom && in.Zoom <= maxZoom)
}

// render is the scale to render the page at while a pinch magnifies it,
// 0 for the page's own.
func (in input) render() float64 {
	if in.Render > in.Scale && in.Render <= maxScale && in.Width*in.Height*in.Render*in.Render <= maxPixels {
		return in.Render
	}
	return 0
}

// visual is the part of the viewport a pinch shows, empty for all of it.
func (in input) visual() layout.Rect {
	if in.Pinch <= 1 || !in.validPinch() {
		return layout.Rect{}
	}
	return in.Visual
}

func (in input) validPinch() bool {
	v := in.Visual
	finite := func(x float64) bool { return math.Abs(x) <= 1<<20 } // (not NaN)
	return in.Pinch == 0 || in.Pinch >= 1 && in.Pinch <= maxPinch &&
		finite(v.X) && finite(v.Y) && v.W >= 0 && v.H >= 0 && finite(v.W) && finite(v.H)
}

func (in input) apply(t *engine.Tab) {
	m := in.Mouse
	switch in.Type {
	case "resize":
		if in.validSize() {
			t.SetWindow(in.Window)
			t.Resize(in.Width, in.Height, in.Scale)
			t.Magnify(in.render())
		}
	case "window":
		t.SetWindow(in.Window)
	case "magnify":
		if in.validSize() {
			t.Magnify(in.render())
		}
	case "hidden":
		t.SetHidden(in.Hidden)
	case "appearance":
		t.SetPrefersDark(in.Dark)
	case "search-provider":
		t.SearchProviderChanged()
	case "navigate":
		t.Navigate(in.Text)
	case "open-here":
		t.OpenHere(browser.WindowOpenEvent{URL: in.Text, Origin: in.Origin, Sandbox: in.Sandbox})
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
	case "move":
		t.MouseMove(m.X, m.Y, m.Buttons)
	case "down":
		t.MouseDown(m.X, m.Y, m.Button, m.ClickCount, m.Modifiers)
	case "up":
		t.MouseUp(m.X, m.Y, m.Button, m.ClickCount, m.Modifiers)
	case "wheel":
		t.Wheel(m.X, m.Y, m.DeltaX, m.DeltaY, in.Scroll)
	case "scroll":
		if in.Glide {
			t.Glide(m.X, m.Y, in.Shift)
		} else {
			t.ScrollTo(m.X, m.Y, in.Shift, in.Seq)
		}
		t.SetVisualViewport(in.visual())
	case "keydown", "keyup":
		t.Key(in.Type == "keydown", in.Key)
	case "insert":
		t.InsertText(in.Text)
	case "copy":
		t.Copy()
	case "cut":
		t.Cut()
	case "paste":
		t.Paste(readClipboard)
	case "selectAll":
		t.SelectAll()
	case "find":
		t.Find(in.Text, in.WordStarts)
	case "find-next":
		t.FindNext(in.Back)
	case "find-done":
		t.FindDone()
	case "connect":
		t.DevToolsConnect()
	case "devtools":
		t.DevToolsSend(in.Text)
	case "disconnect":
		t.DevToolsDisconnect()
	}
}

// A view is also the page's MediaHost: the window plays its media.
type view struct {
	ctx     context.Context
	cancel  context.CancelFunc
	events  chan event
	frames  chan paintRequest
	painted chan struct{}
	*mediaHost
	app       *app // opens windows
	owner     atomic.Pointer[tabWindow]
	browser   *browser.Browser
	tab       *engine.Tab // what the context menu acts on
	private   bool        // the window is private
	exporting atomic.Bool // an export of the page runs
}

// recordingView is the view of a tab whose visits the browsing history
// records (engine.Recorder): one of a window that is not private.
type recordingView struct {
	*view
	*history
}

var (
	_ engine.Recorder = recordingView{}
	_ engine.Finder   = recordingView{}
	_ engine.Searcher = recordingView{}
)

type event struct {
	Type string
	Data any
}

type paintRequest struct {
	frame  browser.CompositorFrame
	scroll engine.ScrollState
	done   chan struct{}
}

type hover struct{ Cursor, Link string }

// The writer orders viewport changes, overlays and paints. The painter
// lends its pixels until we upload them or encode a canvas packet. Release
// them before waiting on the socket.
func (s *showing) write(native *nativePage) {
	v, conn, tab := s.view, s.conn, s.tab
	left := false
	defer func() {
		if !left {
			v.cancel()
		}
	}()
	defer func() {
		if v := recover(); v != nil {
			log.Printf("scout: tab writer failed: %v\n%s", v, debug.Stack())
		}
	}()
	defer func() {
		if native != nil {
			native.surface.Close()
		}
	}()
	hidden := s.hidden
	var leave func()
	var notice <-chan time.Time
	setFullscreen := func(on bool) {
		if on == (leave != nil) {
			return
		}
		if on {
			leave = enterWindowFullscreen(s.window)
			notice = time.After(3 * time.Second)
		} else {
			leave()
			leave = nil
			notice = nil
		}
		if native != nil {
			native.exitNotice = on
		}
	}
	defer setFullscreen(false)
	frames := v.frames
	firstFrame := true
	waitReset := s.moved // (what the tab painted for the window before is no use here)
	fallback := func(err error) {
		if err != shell.ErrSurfaceClosed {
			log.Printf("Switching to canvas: %v", err)
		}
		native.surface.Close()
		native = nil
		waitReset = true
		tab.Repaint()
	}
	for {
		select {
		case <-v.ctx.Done():
			return
		case <-tab.Done():
			return
		case <-s.stop:
			left = true
			return
		case <-v.painted:
			frames = v.frames
		case req := <-frames:
			if waitReset && !req.frame.Reset {
				close(req.done)
				continue
			}
			waitReset = false
			setFullscreen(req.frame.Fullscreen && !hidden)
			// Native layers sit above the web view. Draw in the web view's
			// canvases while a modal dialog covers the page.
			target := native
			if native != nil && native.modal {
				target = nil
			}
			packet, err := req.encode(target)
			if err != nil {
				if target != nil {
					fallback(err)
					continue
				}
				return
			}
			ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
			err = conn.Write(ctx, websocket.MessageBinary, packet)
			cancel()
			if err != nil {
				return
			}
			if firstFrame {
				firstFrame = false
				if v.app != nil && v.app.prefs != nil {
					v.app.prefs.passwords.Start()
				}
			}
			// Canvas packets are deltas. Wait for the web view to apply
			// each one before accepting another pixel payload.
			if target == nil {
				frames = nil
			}
		case <-notice:
			notice = nil
			if native != nil {
				native.exitNotice = false
				if err := native.present(); err != nil {
					fallback(err)
				}
			}
		case msg := <-v.events:
			if in, ok := msg.Data.(viewport); ok {
				if in.from != conn {
					continue
				}
				msg.Data = in.input
				if native != nil && in.Type == "cover" && in.Modal != native.modal {
					// A change of renderer needs a complete first frame.
					waitReset = true
					tab.Repaint()
				}
				if in.Type == "hidden" {
					hidden = in.Hidden
					if hidden {
						setFullscreen(false)
					}
				}
			}
			if native != nil && native.event(msg) {
				if err := native.present(); err != nil {
					fallback(err)
				}
			}
			if msg.Type == "viewport" {
				continue
			}
			ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
			err := wsjson.Write(ctx, conn, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// Always release the frame, even if uploading its pixels panics.
func (req paintRequest) encode(native *nativePage) ([]byte, error) {
	defer close(req.done)
	if native != nil {
		native.apply(req.frame, req.scroll)
		if err := native.present(); err != nil {
			return nil, err
		}
	}
	return engine.EncodeFrame(req.frame, req.scroll, native != nil)
}

func (n *nativePage) event(msg event) bool {
	switch msg.Type {
	case "viewport":
		n.viewport(msg.Data.(input))
	case "hover":
		link := msg.Data.(hover).Link
		if link == n.link {
			return false
		}
		n.link = link
	case "highlight":
		n.highlight = msg.Data.(*devtools.Highlight)
	default:
		return false
	}
	return true
}

// Callbacks on Scout's page loop must never wait on the network.
func (v *view) send(kind string, data any) {
	select {
	case v.events <- event{kind, data}:
	default:
		v.cancel()
	}
}

func (v *view) ShowFrame(f browser.CompositorFrame, s engine.ScrollState) {
	req := paintRequest{f, s, make(chan struct{})}
	select {
	case v.frames <- req:
		<-req.done
	case <-v.ctx.Done():
	}
}

func (v *view) ShowLocation(loc engine.Location) {
	var icon string
	if loc.Icon != nil {
		var buf bytes.Buffer
		if png.Encode(&buf, loc.Icon) == nil {
			icon = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	v.send("location", struct {
		URL, Title, Icon       string
		Back, Forward, Loading bool
		UnverifiedTLS          bool
	}{loc.URL, loc.Title, icon, loc.CanGoBack, loc.CanGoForward, loc.Loading, loc.UnverifiedTLS})
}

func (v *view) ShowHover(cursor, link string) {
	v.send("hover", hover{cursor, link})
}

// openTab is a tab for the window to open, next to this one. Background
// tabs open without switching to them. The tab opened for the same Window
// before (0: none) shows the URL instead.
type openTab struct {
	URL        string
	Origin     string          // of the page that opens it (engine.NewTabFrom)
	Sandbox    browser.Sandbox // from that page
	Window     int             // of that page (browser.WindowOpenEvent)
	Background bool
}

func (v *view) OpenTab(w browser.WindowOpenEvent) {
	// (a window of its own can't take a sandbox: that stays in this one)
	if w.NewWindow && w.Sandbox == (browser.Sandbox{}) {
		go func() {
			if err := v.app.openWindow(openWindow{url: w.URL, origin: w.Origin, private: v.private}); err != nil {
				log.Printf("scout: new window: %v", err)
			}
		}()
		return
	}
	v.send("open", openTab{URL: w.URL, Origin: w.Origin, Sandbox: w.Sandbox, Window: w.Window, Background: w.Background})
}

func (v *view) SetClipboard(item browser.ClipboardItem) error {
	return shell.WriteClipboard(shell.ClipboardItem(item))
}

func readClipboard() browser.ClipboardItem {
	item, err := shell.ReadClipboard()
	if err != nil {
		log.Printf("scout: read clipboard: %v", err)
		return nil
	}
	return browser.ClipboardItem(item)
}

// SearchProvider follows the user's setting (engine.Searcher).
func (v *view) SearchProvider() search.Provider { return v.app.search() }

func (v *view) ShowFind(f browser.FindEvent) { v.send("find", f) }

func (v *view) DevToolsMessages(batch []byte)       { v.send("devtools", json.RawMessage(batch)) }
func (v *view) ShowHighlight(h *devtools.Highlight) { v.send("highlight", h) }
func (v *view) ShowInspectMode(on bool)             { v.send("picking", on) }
