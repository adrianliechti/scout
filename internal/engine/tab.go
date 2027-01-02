// Package engine drives the pages, compositors and web inspectors in Scout's apps.
package engine

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"html"
	"image"
	"log"
	"math"
	"net"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/providers/search"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// View is the window that shows a Tab. Its methods are called from the
// Tab's goroutines and must not block for long.
type View interface {
	// ShowFrame applies a frame of the page's compositor. Its images are
	// the Tab's, valid during the call: the view copies what it needs.
	ShowFrame(f browser.CompositorFrame, s ScrollState)
	// ShowLocation updates the address bar, the window title and the
	// toolbar buttons.
	ShowLocation(loc Location)
	// ShowHover sets the mouse cursor (a CSS cursor name such as
	// "default", "pointer" or "text") and shows the link under the mouse
	// ("" none).
	ShowHover(cursor, link string)
	// OpenTab opens the window that the page asks for in a new tab
	// (NewTabFrom), or in this one if there are no others (Tab.OpenHere).
	// A tab that it opened for the same w.Window before shows w there
	// instead (Tab.OpenHere).
	OpenTab(w browser.WindowOpenEvent)
	// ShowContextMenu shows the context menu for what the user
	// right-clicked, where the page let the contextmenu event through. The
	// menu waits for the user; the view does not.
	ShowContextMenu(m ContextMenu)
	// SetClipboard writes the representations of one clipboard item
	// on the page's event loop (browser.Page.SetClipboardWriter).
	SetClipboard(item browser.ClipboardItem) error
	// DevToolsMessages gives the web inspector's frontend the
	// Inspector's messages: a JSON array of them.
	DevToolsMessages(messages []byte)
	// ShowHighlight highlights an element's boxes over the page for the
	// web inspector (nil: none).
	ShowHighlight(h *devtools.Highlight)
	// ShowInspectMode tells that the element picker turned on or off:
	// while it is on, the mouse over the page picks an element.
	ShowInspectMode(on bool)
}

// Recorder keeps the browsing history: a View that is one hears of the
// pages its Tab visits. Its methods are called from the Tab's goroutines.
type Recorder interface {
	// Visit records a visit to url, a top-level navigation the tab
	// committed, with its document's title ("" while it is unknown). It
	// returns the visit, for Retitle.
	Visit(url, title string) int64
	// Retitle gives a visit the title its document set since.
	Retitle(visit int64, title string)
	// Favicon gives a visit its page's favicon, once the page has loaded
	// it, and again if the page changes it.
	Favicon(visit int64, icon *image.RGBA)
}

// Finder shows how a search of the page goes (Tab.Find): a View that is one
// hears of it, from the Tab's goroutines.
type Finder interface {
	ShowFind(f browser.FindEvent)
}

// Prompter shows the dialogs of the page (alert, confirm, prompt): a View
// that is one answers them for the user, as Page.SetDialogBehavior takes it.
// The page waits for the answer, on its event loop. Other views accept them.
type Prompter interface {
	ShowDialog(d browser.DialogEvent) (accept bool, text string)
}

// Leaver is a View without a start page: Leave takes the user off a page
// that warns them, in a tab with none to go back to.
type Leaver interface {
	Leave()
}

// HistoryURL is the address of the History page. The tab shows a blank
// page of its own in session history for it, which the window covers with
// the History page.
const HistoryURL = "scout://history"

// ScrollState is what a frame tells the window about the page's
// scrolling, besides the compositor's frame.
type ScrollState struct {
	// PageScrolled: the page moved its scroll position, to X, Y, by itself
	// (a script, a link to an anchor, a key) after it applied the
	// window's scrolling of UserSeq. Smooth: a key scrolled it.
	PageScrolled, Smooth bool
	X, Y                 float64
	UserSeq              uint64
	// Shift is how far the page moved down to keep in place what the user
	// sees, in all (browser.Context.ScrollShift): a window that scrolled on
	// since UserSeq moves by what it grew.
	Shift float64
	// WheelCanceled: a wheel listener canceled a wheel event the window
	// scrolled for.
	WheelCanceled bool
}

// ContextMenu is what the user right-clicked: the items a context menu
// offers for it.
type ContextMenu struct {
	X, Y float64 // the mouse, in CSS px of the viewport (for Inspect)
	// the link and the image under the mouse ("" none), the selected text
	Link, Image, Selection string
	// the origin of the page, for the tab that opens one of them (NewTabFrom)
	Origin string
	// Editable: a text field or editable content, whose text can be cut and
	// pasted
	Editable bool
	// edits to undo and redo
	CanUndo, CanRedo bool
	// the history, for Back and Forward
	CanGoBack, CanGoForward bool
}

// Location is what the toolbar shows.
type Location struct {
	URL, Title              string
	Icon                    *image.RGBA // 32x32, or nil while unavailable
	CanGoBack, CanGoForward bool
	Loading                 bool
	UnverifiedTLS           bool
	// Entry is the page's entry in the session history (Tab.GoTo). It stays
	// the same when another URL replaces it.
	Entry string
}

// Tab is one scout page shown in a View. The window scrolls the page by
// itself, compositing the layers of the page's compositor (see
// browser.Compositor), and tells the page where it scrolled. The input
// methods never block: they queue the work for the goroutine that drives
// the page, and another goroutine renders the frames.
type Tab struct {
	page *browser.Page
	view View

	// the web inspector: it records the page's console and network from
	// the start; a frontend connects while the window shows it
	insp         *devtools.Inspector
	frontMu      sync.Mutex
	front        *devtools.Frontend
	preventPaste bool // the page canceled the key for the upcoming paste
	pickingUp    bool // a mouse up to swallow: its down picked an element (input goroutine)

	tasks   chan func()   // input and navigation, in order
	wake    chan struct{} // pending moves, scrolls or a resize to apply
	repaint chan struct{} // render a frame now
	framed  chan struct{} // the page made one
	done    chan struct{}
	close   sync.Once

	// Input the window sends faster than the page needs it: only the
	// latest mouse position, size and scroll position count, wheel deltas
	// add up.
	mu     sync.Mutex
	move   *mouseMove
	resize *viewport
	placed *browser.Window // where the window is now
	scroll *scrollTo
	shift  float64 // the last frame's ScrollState.Shift
	wheel  *wheel  // fired without scrolling
	pwheel *wheel  // fired, and the page scrolls
	find   *find   // a search
	size   viewport
	// how the window magnifies the page (a pinch): the scale to render it
	// at (0: the page's), and the part of the viewport it shows (empty: all)
	render float64
	visual layout.Rect

	// where the window scrolled the page last (userSeq), and where the
	// page was then or since (the frames)
	userSeq    uint64
	expect     [2]float64
	smooth     *[2]float64 // where a key scrolled the page, till a frame finds it there
	goal       *[2]float64 // where the window scrolls to since (Glide), till it is there
	canceled   bool        // a wheel listener canceled a wheel event
	moved      bool        // another window shows the page, till it got a whole frame (Moved)
	resetHover bool        // the new window needs a hover even over the same link

	// The tab's own pages, the start page and error pages, are data: URLs.
	// shown maps them to the address and actions of the page.
	shown map[string]tabPage

	menuEvent     *browser.ContextMenuEvent // the page let a contextmenu through (event loop)
	hovered       any                       // the element under the mouse (input goroutine)
	cursor, link  string                    // what the window shows (input goroutine)
	over          string                    // the cursor of what the mouse is over, but for a corner that resizes it
	locMu         sync.Mutex
	loc           Location // the location shown
	locShown      bool
	icon          tabIcon       // owned by the locate goroutine
	relocate      chan struct{} // the location may have changed
	full          atomic.Bool   // the view lost its retained pixels
	hidden        atomic.Bool   // a background tab keeps running but needn't paint
	frameInterval time.Duration

	// The page's event loop counts committed top-level navigations
	// in navs. The Back and Forward menus read titles under mu. The
	// locate goroutine owns the last recorded visit.
	recorder   Recorder
	navs       uint64
	titles     map[string]string
	recorded   uint64
	visit      int64
	visitTitle string
	visitIcon  *image.RGBA
	titleUntil time.Time
}

type tabPage struct {
	url         string // "" for the start page, the failed address for an error
	certificate browser.CertificateException
}

// Like Chrome, keep the titles a document sets while it loads and for a
// few seconds after, not those of a page that keeps changing its title
// (a count of unread mail).
const titleTimeout = 5 * time.Second

type mouseMove struct {
	x, y    float64
	buttons int
}

type wheel struct{ x, y, dx, dy float64 }

type find struct {
	text       string
	wordStarts bool
}

type viewport struct{ width, height, scale float64 }

type scrollTo struct {
	x, y, shift float64
	seq         uint64 // (0: of a window that no longer shows the page)
	glide       bool   // not the user's (Glide)
}

// NewTab opens a page in b and shows it in view: input, or the start page
// when input is "". The page learns of window (the zero Window: of a common
// one, see browser.Page.SetWindow).
func NewTab(b *browser.Browser, view View, window browser.Window, width, height, scale float64, dark bool, input string) *Tab {
	return NewTabFrom(b, view, window, width, height, scale, dark, browser.WindowOpenEvent{URL: input})
}

// NewTabFrom is NewTab for a URL that a page of an origin opens, or that
// the user opens from its link ("": the user's own). A site that another
// one opens like that learns so, and doesn't get the cookies it keeps for
// requests of its own pages (SameSite). Apply the sandbox and visibility
// before the new document runs its first script.
func NewTabFrom(b *browser.Browser, view View, window browser.Window, width, height, scale float64, dark bool, open browser.WindowOpenEvent) *Tab {
	t := &Tab{
		page:          b.NewPage(),
		view:          view,
		tasks:         make(chan func(), 256),
		wake:          make(chan struct{}, 1),
		repaint:       make(chan struct{}, 1),
		framed:        make(chan struct{}, 1),
		relocate:      make(chan struct{}, 1),
		done:          make(chan struct{}),
		size:          viewport{width, height, scale},
		cursor:        "default",
		shown:         map[string]tabPage{historyURL: {url: HistoryURL}},
		frameInterval: time.Second / 120,
		titles:        map[string]string{},
	}
	t.recorder, _ = view.(Recorder)
	if open.Background {
		t.SetHidden(true)
	}
	t.page.SetViewport(int(math.Round(width)), int(math.Round(height)))
	t.page.SetDeviceScaleFactor(scale)
	t.page.SetWindow(window)
	t.page.SetPrefersDark(dark)
	t.page.SetClipboardWriter(view.SetClipboard)
	t.page.ShowPopups(true)
	t.page.SetSandbox(open.Sandbox)
	if h, ok := view.(browser.MediaHost); ok {
		t.page.SetMediaHost(h) // (the window plays the media)
	}
	if provider, ok := view.(browser.PasskeyProvider); ok {
		t.page.SetPasskeyProvider(provider)
	}
	t.insp = devtools.New(t.page, devtools.Options{Highlight: view.ShowHighlight, InspectMode: view.ShowInspectMode})
	t.page.Subscribe(t.onEvent)
	// A frame goes ahead of queued page tasks. Start painting at commit
	// so the new page's temporary about:blank never reaches the window.
	// The callback also runs if the navigation fails or is a download.
	u := resolveInput(open.URL, t.searchProvider())
	if u == "" {
		u, open.Origin = t.startPage(), ""
	}
	t.page.StartNavigationFrom(open.Origin, u, "", func(string, error) {
		go t.paint()
		go t.locate()
	})
	go t.drive()
	return t
}

// Close closes the page.
func (t *Tab) Close() {
	t.close.Do(func() {
		close(t.done)
		t.insp.Close()
		t.page.Close()
	})
}

// Done closes when the tab stops, including after a failure. The window
// can drop its surface and offer to reload this tab in a fresh page.
func (t *Tab) Done() <-chan struct{} { return t.done }

// guard is deferred by each goroutine driving the tab. A panic in one
// must end the other two and release the page as well.
func (t *Tab) guard() {
	if v := recover(); v != nil {
		log.Printf("scout: tab %s failed: %v\n%s", t.page.ID, v, debug.Stack())
		t.Close()
	}
}

// ExitFullscreen is a browser control. It also works when a page has
// hidden its own controls or canceled key events.
func (t *Tab) ExitFullscreen() { t.post(func() { t.do((*browser.Context).ExitFullscreen) }) }

// Repaint starts a new compositor generation if the view lost its images.
func (t *Tab) Repaint() {
	t.full.Store(true)
	t.signal(t.repaint)
}

// Moved tells the tab that another window shows it from now on, which knows
// nothing of the page yet: the view gets the location, a whole frame and
// where the page is scrolled, and the media play in its host anew. The
// window counts its scrolling (ScrollTo) from the start.
func (t *Tab) Moved() {
	t.mu.Lock()
	t.moved, t.userSeq, t.visual, t.goal = true, 0, layout.Rect{}, nil
	t.move, t.resetHover = nil, true
	if t.scroll != nil {
		t.scroll.seq = 0
	}
	t.mu.Unlock()
	t.SearchProviderChanged() // (the setting may have changed between windows)
	t.page.ReopenPlayers()
	t.view.ShowLocation(t.Location())
	t.Repaint()
}

// SetHidden suspends painting while a view is offscreen, and tells the page
// (browser.Page.SetVisible). The view keeps its layers, so the next visible
// frame can still be incremental.
func (t *Tab) SetHidden(hidden bool) {
	t.hidden.Store(hidden)
	t.page.SetVisible(!hidden)
	t.signal(t.repaint)
}

// ---------------------------------------------------------------------------
// The web inspector

// DevToolsConnect connects the web inspector's frontend (devtools.FrontendHTML
// in a web view): the Inspector's messages go to the view's
// DevToolsMessages. A frontend connected before is disconnected.
func (t *Tab) DevToolsConnect() {
	t.frontMu.Lock()
	defer t.frontMu.Unlock()
	if t.front != nil {
		t.front.Close()
	}
	t.front = t.insp.Connect(t.view.DevToolsMessages)
}

// DevToolsSend gives the Inspector a message of the frontend.
func (t *Tab) DevToolsSend(message string) {
	t.frontMu.Lock()
	f := t.front
	t.frontMu.Unlock()
	if f != nil {
		f.Handle([]byte(message))
	}
}

// DevToolsDisconnect disconnects the frontend: the Inspector goes on
// recording the page's console and network.
func (t *Tab) DevToolsDisconnect() {
	t.frontMu.Lock()
	f := t.front
	t.front = nil
	t.frontMu.Unlock()
	if f != nil {
		f.Close()
	}
}

// ---------------------------------------------------------------------------
// Exporting the page

// Capture is a picture of the whole page, to export it.
type Capture struct {
	Image *image.RGBA
	Scale float64 // device px of Image per CSS px of the page
	// the page's title and the address bar's URL
	Title, URL string
	Links      []Link
}

// Link is a link of the captured page: its box in CSS px of the picture,
// and the URL it goes to, or with a Target of 0 or more the part of the
// picture it goes to (CSS px from the top).
type Link struct {
	X, Y, W, H float64
	URL        string
	Target     float64
}

// A capture is painted at the window's device px per CSS px, up to
// maxCaptureScale and down to 1, in at most maxCapturePixels device px:
// past those at scale 1, a long page is cut.
const (
	maxCaptureScale  = 2
	maxCapturePixels = 64 << 20
)

// Capture paints the whole page, as it is laid out in the viewport, and
// lists its links.
func (t *Tab) Capture(ctx context.Context) (*Capture, error) {
	var doc struct {
		Width, Height float64
		Title         string
		Links         []Link
	}
	var u string
	var err error
	if !t.do(func(c *browser.Context) {
		u = c.URL().String()
		var v js.Value
		if v, err = c.CallFunction(captureJS, js.Undefined); err == nil {
			err = json.Unmarshal([]byte(v.String()), &doc)
		}
	}) {
		return nil, errors.New("the page is closed")
	}
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	scale := t.size.scale
	if shown, ok := t.shown[u]; ok {
		u = shown.url
	}
	t.mu.Unlock()
	w, h := max(doc.Width, 1), max(doc.Height, 1)
	scale = max(1, min(scale, maxCaptureScale, math.Sqrt(maxCapturePixels/(w*h))))
	most := 0.0
	if w*h*scale*scale > maxCapturePixels {
		most = math.Floor(maxCapturePixels / (w * scale * scale))
	}
	img, err := t.page.ScreenshotImage(ctx, browser.ScreenshotOptions{FullPage: true, Scale: scale, MaxHeight: most, Print: true})
	if err != nil {
		return nil, err
	}
	return &Capture{Image: img, Scale: scale, Title: doc.Title, URL: u, Links: doc.Links}, nil
}

// ---------------------------------------------------------------------------
// Input from the window

// Navigate loads what was typed into the address bar: a URL, a host name
// or words to search for.
func (t *Tab) Navigate(input string) {
	u := resolveInput(input, t.searchProvider())
	if u == "" {
		return
	}
	t.post(func() { t.page.StartNavigation(u, "", func(string, error) {}) })
}

// OpenHere opens the window that a page asked for in this tab: for a view
// without others, or when this is the window's tab already (View.OpenTab).
func (t *Tab) OpenHere(w browser.WindowOpenEvent) {
	t.post(func() { t.page.OpenHere(w, func(string, error) {}) })
}

// Home shows the start page.
func (t *Tab) Home() {
	t.post(func() { t.page.StartNavigation(t.startPage(), "", func(string, error) {}) })
}

// Back and Forward move through the session history.
func (t *Tab) Back()    { t.Go(-1) }
func (t *Tab) Forward() { t.Go(1) }

// Go moves delta entries through the session history: back for a negative
// delta, forward for a positive one.
func (t *Tab) Go(delta int) { t.post(func() { t.page.GoHistory(delta) }) }

// GoTo moves to an entry of the session history (Location.Entry). If the
// page has pushed others in its place since, it loads url.
func (t *Tab) GoTo(entry, url string) {
	t.post(func() {
		found := false
		if t.do(func(c *browser.Context) { found = c.GoHistoryTo(entry) }) && !found && url != "" {
			t.page.StartNavigation(url, "", func(string, error) {})
		}
	})
}

// PageID is the page's (browser.Page.ID), by which browser.Hooks tell it.
func (t *Tab) PageID() string { return t.page.ID }

// HistoryItem is an entry of the tab's session history, as the menus of
// the Back and Forward buttons list it: its page's title and address, and
// how far it is from the current entry (Go).
type HistoryItem struct {
	Title, URL string
	Delta      int
}

// SessionHistory lists the entries of the session history behind the
// current one, nearest first, or with forward those ahead of it.
func (t *Tab) SessionHistory(forward bool) []HistoryItem {
	var urls []string
	var current int
	if !t.do(func(c *browser.Context) { urls, current = c.History() }) {
		return nil
	}
	var items []HistoryItem
	t.mu.Lock()
	defer t.mu.Unlock()
	add := func(i int) {
		u := urls[i]
		shown := u
		page, own := t.shown[u]
		if own {
			shown = page.url
		}
		title := cmp.Or(t.titles[u], shown)
		if own && page.url == "" {
			title = "Start Page"
		}
		items = append(items, HistoryItem{Title: title, URL: shown, Delta: i - current})
	}
	if forward {
		for i := current + 1; i < len(urls); i++ {
			add(i)
		}
	} else {
		for i := min(current, len(urls)) - 1; i >= 0; i-- {
			add(i)
		}
	}
	return items
}

// Stop stops loading the document.
func (t *Tab) Stop() {
	t.post(t.page.StopLoading)
}

// Reload reloads the page, or retries the navigation its error page is for.
func (t *Tab) Reload() {
	t.post(func() {
		u := t.url()
		t.mu.Lock()
		failed := t.shown[u].url
		t.mu.Unlock()
		if failed == "" || u == historyURL {
			t.page.Reload(func(string, error) {})
			return
		}
		t.do(func(c *browser.Context) {
			_, _ = c.CallFunction("function (u) { location.replace(u) }", js.Undefined, js.StringValue(failed))
		})
	})
}

// SetPrefersDark follows a change in the window's effective appearance.
func (t *Tab) SetPrefersDark(dark bool) {
	t.post(func() { t.page.SetPrefersDark(dark) })
}

// Resize sets the size of the viewport in CSS px and the device pixels
// per CSS px.
func (t *Tab) Resize(width, height, scale float64) {
	t.mu.Lock()
	t.resize = &viewport{width, height, scale}
	t.mu.Unlock()
	t.signal(t.wake)
}

// SetWindow tells the page where the window that shows it is, and its
// screen (see browser.Page.SetWindow).
func (t *Tab) SetWindow(w browser.Window) {
	t.mu.Lock()
	t.placed = &w
	t.mu.Unlock()
	t.signal(t.wake)
}

// Magnify renders the page at scale device pixels per CSS px, for a window
// that magnifies it as a pinch does, rather than at the page's own (see
// Resize). 0 renders it at the page's again.
func (t *Tab) Magnify(scale float64) {
	t.mu.Lock()
	t.render = scale
	t.mu.Unlock()
	t.signal(t.repaint)
}

// SetVisualViewport tells the tab the part of the viewport (CSS px) that
// the window shows while it magnifies the page: the tiles there are
// painted first. An empty part is the whole viewport.
func (t *Tab) SetVisualViewport(part layout.Rect) {
	t.mu.Lock()
	t.visual = part
	t.mu.Unlock()
	t.signal(t.repaint)
}

// ScrollTo tells the page where the window scrolled it (CSS px), as of the
// Shift of the last frame it was shown. seq grows with every call. The next
// frame applies the latest.
func (t *Tab) ScrollTo(x, y, shift float64, seq uint64) {
	t.mu.Lock()
	t.scroll = &scrollTo{x: x, y: y, shift: shift, seq: seq}
	t.mu.Unlock()
	t.signal(t.repaint)
}

// Glide follows the window on its way to where a key scrolled the page
// (ScrollState.Smooth): it is at x, y. That is no scrolling of the user's,
// so the next key may scroll the page meanwhile.
func (t *Tab) Glide(x, y, shift float64) {
	t.mu.Lock()
	if t.goal != nil {
		t.scroll = &scrollTo{x: x, y: y, shift: shift, glide: true}
	}
	t.mu.Unlock()
	t.signal(t.repaint)
}

// MouseMove moves the mouse to (x, y), in CSS px of the viewport, with
// buttons (1 left, 2 right, 4 middle) held down.
func (t *Tab) MouseMove(x, y float64, buttons int) {
	t.mu.Lock()
	t.move = &mouseMove{x, y, buttons}
	t.mu.Unlock()
	t.signal(t.wake)
}

// Tap delivers one touch in viewport CSS pixels. Report the field that actually
// received focus, including when a label or click handler moved it.
func (t *Tab) Tap(x, y float64, keyboard func(string)) {
	t.post(func() {
		var kind string
		if t.do(func(c *browser.Context) {
			c.Tap(x, y)
			if !c.Disposed() {
				kind = c.TextInputType()
			}
		}) {
			keyboard(kind)
		}
	})
}

// MouseDown and MouseUp press and release button (0 left, 1 middle, 2
// right) at (x, y). modifiers is a bit field: Alt 1, Ctrl 2, Meta 4,
// Shift 8.
func (t *Tab) MouseDown(x, y float64, button, clicks, modifiers int) {
	t.mouse("mousePressed", browser.MouseInit{X: x, Y: y, Button: button, ClickCount: clicks, Modifiers: modifiers})
}

func (t *Tab) MouseUp(x, y float64, button, clicks, modifiers int) {
	t.mouse("mouseReleased", browser.MouseInit{X: x, Y: y, Button: button, ClickCount: clicks, Modifiers: modifiers})
}

func (t *Tab) mouse(kind string, m browser.MouseInit) {
	t.post(func() {
		// the element picker takes a click (both its down and up)
		if kind == "mousePressed" && m.Button == 0 && t.insp.Inspecting() {
			t.insp.InspectAt(m.X, m.Y, true)
			t.pickingUp = true
			return
		}
		if kind == "mouseReleased" && t.pickingUp {
			t.pickingUp = false
			return
		}
		var menu ContextMenu
		var show bool
		if !t.do(func(c *browser.Context) {
			t.menuEvent = nil
			c.MouseEvent(kind, m)
			if ev := t.menuEvent; ev != nil {
				t.menuEvent = nil
				menu, show = contextMenuAt(ev), true
			}
		}) || !show {
			return
		}
		menu.X, menu.Y = m.X, m.Y
		t.locMu.Lock()
		menu.CanGoBack, menu.CanGoForward = t.loc.CanGoBack, t.loc.CanGoForward
		t.locMu.Unlock()
		t.view.ShowContextMenu(menu)
	})
}

// contextMenuAt reads what the context menu is for, on the page's event
// loop: the right-clicked element's link and image, and the selection.
func contextMenuAt(ev *browser.ContextMenuEvent) ContextMenu {
	var menu ContextMenu
	c := ev.Context
	if v, err := c.CallFunction(contextMenuJS, c.Wrap(ev.Target)); err == nil {
		_ = json.Unmarshal([]byte(v.String()), &menu)
	}
	menu.CanUndo, menu.CanRedo, menu.Origin = c.CanUndo(), c.CanRedo(), c.Origin()
	return menu
}

// Inspect opens the element at (x, y), in CSS px of the viewport, in the
// web inspector, which the view opens for it (DevToolsConnect).
func (t *Tab) Inspect(x, y float64) {
	t.post(func() { t.insp.Inspect(x, y) })
}

// Wheel fires a wheel event of (dx, dy) CSS px at (x, y). With scroll the
// page scrolls for it; else the window scrolled.
func (t *Tab) Wheel(x, y, dx, dy float64, scroll bool) {
	t.mu.Lock()
	w := &t.wheel
	if scroll {
		w = &t.pwheel
	}
	if *w == nil {
		*w = &wheel{}
	}
	(*w).x, (*w).y = x, y
	(*w).dx += dx
	(*w).dy += dy
	t.mu.Unlock()
	t.signal(t.wake)
}

// Key presses (down) or releases a key.
func (t *Tab) Key(down bool, k browser.KeyInit) {
	t.post(func() {
		if k.Key == "Escape" && t.insp.Inspecting() {
			if down {
				t.insp.SetInspectMode(false)
			}
			return
		}
		var preventPaste, stop bool
		var history int
		if !t.do(func(c *browser.Context) {
			if !down {
				c.KeyUp(k)
				return
			}
			t.mu.Lock()
			goal := t.goal
			if t.smooth != nil {
				goal = nil // (another key scrolled the page since, and it is there)
			}
			t.mu.Unlock()
			c.SetScrollGoal(goal)
			ok := c.KeyDown(k)
			if c.KeyScrolled() && !c.Disposed() {
				x, y := c.ViewportScroll()
				t.mu.Lock()
				t.smooth = &[2]float64{x, y}
				t.mu.Unlock()
			}
			if !ok {
				// The web view has to let the native paste through to
				// obtain the text. Ignore it if the page took the key.
				preventPaste = k.Modifiers&(2|4) != 0 && (k.Key == "v" || k.Key == "V")
				return
			}
			if c.Disposed() {
				return
			}
			if history = c.HistoryKey(k); k.Key == "Escape" && k.Modifiers == 0 {
				navigating, loaded, _ := c.LoadState()
				stop = navigating || !loaded
			}
			if k.Modifiers == 2 || k.Modifiers == 4 {
				switch k.Key {
				case "c", "C":
					c.Copy()
				case "x", "X":
					c.Cut()
				}
			}
		}) {
			return
		}
		t.preventPaste = preventPaste
		if stop {
			t.page.StopLoading()
		}
		if history != 0 {
			t.page.GoHistory(history)
		}
	})
}

// InsertText types text into the focused field.
func (t *Tab) InsertText(text string) {
	t.post(func() {
		t.do(func(c *browser.Context) { c.InsertText(text) })
	})
}

// Paste reads the clipboard for a window paste event, in input order,
// after checking whether the page canceled the corresponding shortcut.
func (t *Tab) Paste(read func() browser.ClipboardItem) {
	t.post(func() {
		if t.preventPaste {
			t.preventPaste = false
			return
		}
		item := read()
		t.do(func(c *browser.Context) { c.Paste(item) })
	})
}

// Copy and Cut handle the window's Edit menu independently of shortcuts.
func (t *Tab) Copy() { t.post(func() { t.do(func(c *browser.Context) { c.Copy() }) }) }
func (t *Tab) Cut()  { t.post(func() { t.do(func(c *browser.Context) { c.Cut() }) }) }

// Undo takes back the last edit of a field or editable content, and Redo
// does it again.
func (t *Tab) Undo() { t.post(func() { t.do((*browser.Context).Undo) }) }
func (t *Tab) Redo() { t.post(func() { t.do((*browser.Context).Redo) }) }

// Find searches the page for text as the user types it, and shows the
// matches ("": none): those where a word begins, with wordStarts. A Finder
// hears how many there are.
func (t *Tab) Find(text string, wordStarts bool) {
	t.mu.Lock()
	queued := t.find != nil
	t.find = &find{text, wordStarts}
	t.mu.Unlock()
	if queued {
		return // (a busy page needs only the last)
	}
	t.post(func() {
		t.mu.Lock()
		f := t.find
		t.find = nil
		t.mu.Unlock()
		t.do(func(c *browser.Context) { c.Find(f.text, browser.FindOptions{WordStarts: f.wordStarts}) })
	})
}

// FindNext goes to the next match of the search, or back to the one before.
func (t *Tab) FindNext(back bool) {
	t.post(func() { t.do(func(c *browser.Context) { c.FindNext(back) }) })
}

// FindDone ends the search, and selects the match it was at.
func (t *Tab) FindDone() { t.post(func() { t.do((*browser.Context).FindDone) }) }

// SelectAll selects the text of the focused field, or of the page.
func (t *Tab) SelectAll() {
	t.post(func() { t.do(func(c *browser.Context) { c.SelectAll() }) })
}

// post queues fn for the input goroutine. It drops fn rather than block the
// window when the page is stuck and the queue full.
func (t *Tab) post(fn func()) {
	select {
	case t.tasks <- fn:
	default:
		log.Print("scout: page busy, input dropped")
	}
}

func (t *Tab) signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// do runs fn on the page's event loop, if the page has a document, and
// reports whether fn returned. fn runs before the tasks that the page has
// queued (Page.DoInput). The window's input and frames thus get through
// while the page is busy. When the page closes first, do returns at once
// while fn may run still, later: what fn sets is not to be read then.
func (t *Tab) do(fn func(c *browser.Context)) bool {
	return t.page.DoInput(func(c *browser.Context) {
		if c != nil {
			fn(c)
		}
	}) == nil
}

// url returns the document's URL ("" without a document).
func (t *Tab) url() string {
	var u string
	if !t.do(func(c *browser.Context) { u = c.URL().String() }) {
		return ""
	}
	return u
}

// ---------------------------------------------------------------------------
// The input goroutine

func (t *Tab) drive() {
	defer t.guard()
	for {
		select {
		case <-t.done:
			return
		case <-t.page.Done():
			t.Close()
			return
		case fn := <-t.tasks:
			t.applyPending()
			fn()
		case <-t.wake:
			t.applyPending()
		}
		t.signal(t.repaint)
	}
}

// applyPending applies the latest size and mouse position the window
// sent, and the wheel events. (The frames apply the scroll position.)
func (t *Tab) applyPending() {
	t.mu.Lock()
	size, window, move, wh, pwh := t.resize, t.placed, t.move, t.wheel, t.pwheel
	t.resize, t.placed, t.move, t.wheel, t.pwheel = nil, nil, nil, nil, nil
	if t.resetHover {
		t.hovered, t.cursor, t.link, t.over = nil, "", "", ""
		t.resetHover = false
	}
	if size != nil {
		t.size = *size
	}
	t.mu.Unlock()

	if window != nil {
		t.page.SetWindow(*window)
	}
	if size != nil {
		// (the scale first: the page's resize listeners read both)
		t.page.SetDeviceScaleFactor(size.scale)
		t.page.SetViewport(int(math.Round(size.width)), int(math.Round(size.height)))
	}
	if wh != nil {
		t.do(func(c *browser.Context) {
			if c.WheelEvent(browser.MouseInit{X: wh.x, Y: wh.y, DeltaX: wh.dx, DeltaY: wh.dy}) {
				t.mu.Lock()
				t.canceled = true
				t.mu.Unlock()
			}
		})
	}
	if pwh != nil {
		t.do(func(c *browser.Context) {
			c.MouseEvent("mouseWheel", browser.MouseInit{X: pwh.x, Y: pwh.y, DeltaX: pwh.dx, DeltaY: pwh.dy})
		})
	}
	if move != nil {
		t.mouseMoved(move)
	}
}

// mouseMoved dispatches the mouse events of a move and updates the cursor
// and the link shown.
func (t *Tab) mouseMoved(m *mouseMove) {
	if t.insp.Inspecting() {
		// the element picker highlights the element under the mouse
		t.insp.InspectAt(m.x, m.y, false)
		return
	}
	hovered, cursor, link, corner := t.hovered, t.over, t.link, ""
	if !t.do(func(c *browser.Context) {
		n := c.HitTest(m.x, m.y)
		if any(n) != hovered {
			hovered = n
			cursor, link = "default", ""
			if n != nil {
				if v, err := c.CallFunction(hoverJS, c.Wrap(n)); err == nil {
					cursor, link, _ = strings.Cut(v.String(), "\n")
				}
			}
		}
		c.MouseEvent("mouseMoved", browser.MouseInit{X: m.x, Y: m.y, Buttons: m.buttons})
		corner = c.PartCursor(n, m.x, m.y)
	}) {
		return // the page can still be finishing the mouse event
	}
	t.hovered, t.over = hovered, cursor
	if corner != "" {
		cursor = corner
	}
	if cursor != t.cursor || link != t.link {
		t.cursor, t.link = cursor, link
		t.view.ShowHover(cursor, link)
	}
}

// onEvent runs on the page's event loop: it must not block or call
// Page.Do.
func (t *Tab) onEvent(ev browser.Event) {
	switch ev.(type) {
	case browser.NavigationStartedEvent, browser.NavigatedEvent, browser.NavigationFailedEvent, browser.NavigationDownloadEvent,
		browser.LifecycleEvent, browser.ContextCreatedEvent:
		t.signal(t.relocate)
	}
	switch ev := ev.(type) {
	case browser.NavigatedEvent:
		if ev.Context == nil || ev.Context.Frame() == t.page.TopFrame() {
			t.navs++
		}
	case browser.FrameEvent:
		if ev.Kind == browser.FrameAborted && ev.Frame == t.page.TopFrame() {
			t.signal(t.relocate)
		}
	case browser.DialogEvent:
		if p, ok := t.view.(Prompter); ok {
			t.page.SetDialogBehavior(p.ShowDialog(ev))
		}
	case browser.ContextMenuEvent:
		t.menuEvent = &ev // (during the mouse input, in mouse)
	case browser.WindowOpenEvent:
		if ev.URL != "" && ev.URL != "about:blank" {
			t.view.OpenTab(ev)
		}
	case browser.WindowNavigatedEvent:
		t.view.OpenTab(ev.WindowOpenEvent)
	case browser.FindEvent:
		if f, ok := t.view.(Finder); ok {
			f.ShowFind(ev)
		}
	case browser.NavigationStartedEvent:
		t.locMu.Lock()
		loc := t.loc
		t.locMu.Unlock()
		loc.Loading = true
		t.showLocation(loc)
	case browser.NavigationFailedEvent:
		if !strings.HasPrefix(ev.URL, "data:") {
			t.post(func() { t.showError(ev) })
		}
	case browser.LifecycleEvent:
		if ev.Name == "load" {
			t.setupPage(t.page.LoopContext())
		}
	}
	t.signal(t.repaint)
}

// showError shows an error page for a navigation that failed. The address
// bar shows the URL that failed, and reloading tries it again: in the
// sandbox that it had, which the error page keeps for it.
func (t *Tab) showError(failed browser.NavigationFailedEvent) {
	page := tabPage{url: failed.URL}
	template, reason := errorPage, failed.Err
	if cert, ok := errors.AsType[*browser.CertificateError](failed.Err); ok {
		page.certificate = cert.CertificateException
		template, reason = certificatePage, cert
	}
	u := dataURL(strings.NewReplacer(
		"{{url}}", html.EscapeString(failed.URL),
		"{{error}}", html.EscapeString(reason.Error()),
		"{{host}}", html.EscapeString(page.certificate.Host),
		"{{fingerprint}}", hex.EncodeToString(page.certificate.Fingerprint[:]),
	).Replace(template))
	t.mu.Lock()
	t.shown[u] = page
	t.mu.Unlock()
	if t.url() == u {
		return // retrying failed the same way
	}
	t.page.OpenHere(browser.WindowOpenEvent{URL: u, Sandbox: failed.Sandbox}, func(string, error) {})
}

func (t *Tab) ownPage(c *browser.Context) (tabPage, bool) {
	if c == nil || c.URL().Scheme != "data" {
		return tabPage{}, false
	}
	raw := c.URL().String()
	t.mu.Lock()
	page, ok := t.shown[raw]
	t.mu.Unlock()
	return page, ok
}

// Set up the tab's own documents, also on history traversal.
func (t *Tab) setupPage(c *browser.Context) {
	page, ok := t.ownPage(c)
	if !ok {
		return
	}
	if page.url == "" {
		t.updateSearchForm(c)
		return
	}
	if page.certificate.Host == "" {
		return
	}
	// Bind the action to the real warning document. No global binding or
	// navigable URL can grant an exception.
	raw := c.URL().String()
	accept := c.VM().NewFunction("", 0, func(*js.Call) (js.Value, error) {
		if navigating, _, _ := c.LoadState(); navigating || c.Disposed() || c.URL().String() != raw || t.hidden.Load() {
			return js.Bool(false), nil
		}
		t.page.Browser().AcceptCertificate(page.certificate)
		return js.Bool(true), nil
	})
	_, index := c.History()
	leave := js.Undefined
	if l, ok := t.view.(Leaver); ok {
		leave = c.VM().NewFunction("", 0, func(*js.Call) (js.Value, error) {
			l.Leave()
			return js.Undefined, nil
		}).Value()
	}
	_, _ = c.CallFunction(certificateButtonsJS, js.Undefined, accept.Value(), js.Str(page.url), js.Bool(index > 0), js.Str(t.startPage()), leave)
}

// dataURL returns a data: URL for an HTML page.
func dataURL(page string) string {
	return "data:text/html;charset=utf-8;base64," + base64.StdEncoding.EncodeToString([]byte(page))
}

// ---------------------------------------------------------------------------
// The frames

// Frame pacing: while the page changes, frames are rendered as often as a
// display shows them (120 a second for ProMotion displays); a page that
// has not changed for a while is checked ten times a second. A frame that
// leaves tiles near the viewport to paint is followed by another at once.
const (
	idleInterval     = 100 * time.Millisecond
	idleAfter        = time.Second
	locationInterval = 250 * time.Millisecond
)

// A blinking caret can change more often than idleAfter. Check briefly
// for motion after each such update. Keep the full rate for a second
// after a requested repaint, a change after idle or consecutive changes.
type frameActivity struct {
	last, burst time.Time
}

func (a *frameActivity) changed(now time.Time, requested bool) {
	gap := now.Sub(a.last)
	if requested || gap > idleAfter || gap <= 2*idleInterval {
		a.burst = now
	}
	a.last = now
}

func (a frameActivity) idle(now time.Time) bool {
	return now.Sub(a.burst) > idleAfter && now.Sub(a.last) > idleInterval/2
}

// locate shows the page's location: when the page navigated, and a few
// times a second for its title and loading state. It reads them on the
// page's event loop, which a busy page holds, on a goroutine of its own:
// the frames go on meanwhile.
func (t *Tab) locate() {
	defer t.guard()
	defer t.icon.stop()
	tick := time.NewTicker(locationInterval)
	defer tick.Stop()
	for {
		t.updateLocation()
		select {
		case <-t.done:
			return
		case <-t.relocate:
		case <-tick.C:
		}
	}
}

func (t *Tab) paint() {
	defer t.guard()
	comp := t.page.NewCompositor(func() { t.signal(t.repaint) }) // images loaded
	t.page.OnFrame(func() { t.signal(t.framed) })
	before := func(c *browser.Context) {
		select {
		case <-t.framed: // (this frame shows what the page made until now)
		default:
		}
		t.applyScroll(c)
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	var activity frameActivity
	activity.changed(time.Now(), true)
	var last browser.CompositorFrame // what the window was told last
	sent := false
	// framed is nil while nothing changes: many pages make frames all the
	// time that look the same.
	framed := t.framed
	for {
		requested := false
		select {
		case <-t.done:
			return
		case <-t.repaint:
			requested = true
		case <-framed:
		case <-timer.C:
		}
		if t.hidden.Load() {
			timer.Reset(idleInterval)
			continue
		}
		t.mu.Lock()
		scale, visual := max(t.size.scale, t.render), t.visual
		t.mu.Unlock()
		full := t.full.Swap(false)
		f, err := comp.Frame(browser.CompositeOptions{Scale: scale, Live: true, Canvases: true, MoveTiles: true, Full: full, Before: before, Window: t.window, Visual: visual})
		if errors.Is(err, browser.ErrCompositorFailed) {
			log.Printf("scout: tab %s: %v", t.page.ID, err)
			t.Close()
			return
		}
		if full && (err != nil || f.Deferred) {
			t.full.Store(true)
		}
		if err == nil && !f.Deferred {
			s := t.scrollState(&f)
			if !sent || f.Changed() || s.PageScrolled || s.WheelCanceled || !sameMetrics(&last, &f) {
				t.view.ShowFrame(f, s)
				comp.ReleaseFrame(f)
				f.Tiles, f.Contents = nil, nil
				last, sent = f, true
				activity.changed(time.Now(), f.Reset || requested)
			}
			if f.More {
				t.signal(t.repaint)
			}
		}
		if f.Deferred {
			activity.changed(time.Now(), true) // (a new page is about to show)
		}
		next := t.frameInterval
		framed = t.framed
		if activity.idle(time.Now()) {
			next, framed = idleInterval, nil
		}
		timer.Reset(next)
	}
}

// applyScroll scrolls the page to where the window scrolled it last, as a
// frame starts: a frame that waited for a busy page paints where the
// window is now.
func (t *Tab) applyScroll(c *browser.Context) {
	t.mu.Lock()
	scroll := t.scroll
	t.scroll = nil
	if scroll != nil && scroll.glide && (t.smooth != nil || t.goal == nil) {
		scroll = nil // (the page moved on since)
	}
	t.mu.Unlock()
	if scroll == nil {
		return
	}
	c.ScrollViewportTo(scroll.x, scroll.y+c.ScrollShift()-scroll.shift)
	if scroll.seq == 0 && !scroll.glide {
		return // (the new window isn't there: scrollState tells it)
	}
	x, y := c.ViewportScroll()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expect = [2]float64{x, y}
	if !scroll.glide {
		t.userSeq, t.smooth, t.goal = scroll.seq, nil, nil
	} else if g := t.goal; g != nil && math.Abs(x-g[0])+math.Abs(y-g[1]) < 1 {
		t.goal = nil
	}
}

// window returns where the window scrolled the page last, if the page has
// not been told yet (applyScroll): a busy page's frames paint there off
// its event loop.
func (t *Tab) window() (x, y float64, scrolled bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.scroll; s != nil {
		return s.x, s.y + t.shift - s.shift, true
	}
	return 0, 0, false
}

// sameMetrics reports whether two frames tell the window the same sizes
// and colors, and whether there is more to come.
func sameMetrics(a, b *browser.CompositorFrame) bool {
	return a.More == b.More && a.Fullscreen == b.Fullscreen && a.Width == b.Width && a.Height == b.Height && a.ViewportWidth == b.ViewportWidth &&
		a.ViewportHeight == b.ViewportHeight && a.UserScrollX == b.UserScrollX &&
		a.UserScrollY == b.UserScrollY && a.Background == b.Background && a.Scale == b.Scale
}

// scrollState finds whether the page scrolled by itself since the window
// scrolled it, by where a frame found it, and whether a wheel listener
// canceled a wheel event.
func (t *Tab) scrollState(f *browser.CompositorFrame) (s ScrollState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.moved && f.Reset {
		t.moved, t.smooth = false, nil
		t.expect = [2]float64{math.NaN(), math.NaN()} // (so the next one on the loop tells it too)
		s.PageScrolled = true
	}
	if f.Reset {
		t.goal = nil
	}
	// (a frame rendered before the key scrolled leaves its scrolling to
	// the frame that finds the page there, and so does one painted off the
	// event loop, whose position is from before applyScroll. A window that
	// scrolled before it knew of the shift isn't where applyScroll scrolled
	// the page. One on its way somewhere isn't where it told last.)
	p := [2]float64{f.ScrollX, f.ScrollY}
	if smooth := t.smooth != nil && *t.smooth == p; !f.OffLoop && (smooth || p != t.expect || f.ScrollShift != t.shift) {
		s.PageScrolled, s.Smooth = true, smooth
		t.expect, t.smooth, t.goal = p, nil, nil
		if s.Smooth {
			t.goal = &p
		}
	}
	s.X, s.Y, s.UserSeq = f.ScrollX, f.ScrollY, t.userSeq
	s.Shift, t.shift = f.ScrollShift, f.ScrollShift
	s.WheelCanceled, t.canceled = t.canceled, false
	return s
}

// record keeps the title of the document at raw for the session history's
// menus, and records a visit to it, or its new title or favicon, in the
// browsing history (see Recorder).
func (t *Tab) record(nav uint64, raw string, loc Location) {
	title, loading, icon := loc.Title, loc.Loading, loc.Icon
	if title != "" {
		t.mu.Lock()
		if len(t.titles) >= 256 {
			clear(t.titles) // (titles of entries long gone)
		}
		t.titles[raw] = title
		t.mu.Unlock()
	}
	if t.recorder == nil {
		return
	}
	if nav != t.recorded {
		t.recorded, t.visit, t.visitIcon = nav, 0, nil
		if recordable(raw) {
			t.visit = t.recorder.Visit(raw, title)
			t.visitTitle, t.titleUntil = title, time.Time{}
		}
	} else if t.visit != 0 && title != t.visitTitle && title != "" && t.titleCounts(loading) {
		t.visitTitle = title
		t.recorder.Retitle(t.visit, title)
	}
	// (the icon of the document loaded, not of the one before)
	if t.visit != 0 && !loading && icon != nil && icon != t.visitIcon {
		t.visitIcon = icon
		t.recorder.Favicon(t.visit, icon)
	}
}

// titleCounts reports whether a new title of the visit's document is its
// title in the browsing history: while it loads, and for titleTimeout
// after, as in Chrome, not a title a script keeps changing.
func (t *Tab) titleCounts(loading bool) bool {
	if loading {
		return true
	}
	if t.titleUntil.IsZero() {
		t.titleUntil = time.Now().Add(titleTimeout)
		return true
	}
	return !time.Now().After(t.titleUntil)
}

// recordable reports whether the browsing history keeps visits to u: web
// pages and files, not the tab's own pages or other data.
func recordable(u string) bool {
	scheme, _, _ := strings.Cut(u, ":")
	switch strings.ToLower(scheme) {
	case "http", "https", "file":
		return true
	}
	return false
}

// updateLocation reads the navigation number with its document on the
// page's event loop. Another navigation can commit while the view shows
// this location, before we record the visit.
func (t *Tab) updateLocation() {
	var read Location
	var nav uint64
	var iconURL string
	var ran bool // (the page has a document)
	if !t.do(func(c *browser.Context) {
		ran = true
		nav = t.navs
		navigating, loaded, _ := c.LoadState()
		read = Location{URL: c.URL().String(), Title: c.Title(), Loading: navigating || !loaded, UnverifiedTLS: c.UnverifiedTLS(), Entry: c.HistoryEntry()}
		if !read.Loading {
			iconURL = c.FaviconURL()
		}
		urls, current := c.History()
		read.CanGoBack = current > 0
		read.CanGoForward = current < len(urls)-1
	}) || !ran {
		return
	}
	loc := read
	t.mu.Lock()
	if shown, ok := t.shown[loc.URL]; ok {
		loc.URL = shown.url
	}
	t.mu.Unlock()
	if loc.URL == "about:blank" {
		loc.URL = ""
	}
	loc.Icon = t.icon.get(t.page, iconURL)
	t.showLocation(loc)
	t.record(nav, read.URL, loc)
}

// Each request gets its own result channel. A late response after
// navigation cannot replace the next page's icon or block the painter.
type tabIcon struct {
	url    string
	cancel context.CancelFunc
	ready  <-chan *image.RGBA
	image  *image.RGBA
}

func (i *tabIcon) stop() {
	if i.cancel != nil {
		i.cancel()
	}
	*i = tabIcon{}
}

func (i *tabIcon) get(p *browser.Page, url string) *image.RGBA {
	if url != i.url {
		i.stop()
		if url != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			ready := make(chan *image.RGBA, 1)
			i.url, i.cancel, i.ready = url, cancel, ready
			go func() {
				defer cancel()
				icon, _ := p.LoadFavicon(ctx, url)
				ready <- icon
			}()
		}
	}
	select {
	case i.image = <-i.ready:
		i.ready = nil
	default:
	}
	return i.image
}

// Location is what the toolbar shows for the tab.
func (t *Tab) Location() Location {
	t.locMu.Lock()
	defer t.locMu.Unlock()
	return t.loc
}

func (t *Tab) showLocation(loc Location) {
	t.locMu.Lock()
	changed := loc != t.loc || !t.locShown
	t.loc, t.locShown = loc, true
	t.locMu.Unlock()
	if changed {
		t.view.ShowLocation(loc)
	}
}

// ---------------------------------------------------------------------------

// resolveInput turns what was typed into the address bar into a URL: URLs
// stay as they are, host names get a scheme, anything else is searched for.
func resolveInput(s string, provider search.Provider) string {
	s = strings.TrimSpace(s)
	if u := addressURL(s); u != "" || s == "" {
		return u
	}
	return provider.URL(s)
}

// addressURL returns "" for search terms. The omnibar uses the same
// decision as Navigate to label the action for the typed text.
func addressURL(s string) string {
	switch strings.ToLower(strings.TrimSuffix(s, "/")) {
	case HistoryURL:
		return historyURL
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "about:") || strings.HasPrefix(s, "data:") {
		return s
	}
	if !strings.ContainsAny(s, " \t") {
		host, _, _ := strings.Cut(s, "/")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		switch {
		case host == "localhost" || net.ParseIP(strings.Trim(host, "[]")) != nil:
			return "http://" + s
		case strings.Contains(host, ".") && !strings.HasPrefix(host, ".") && !strings.HasSuffix(host, "."):
			return "https://" + s
		}
	}
	return ""
}
