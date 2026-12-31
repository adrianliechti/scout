package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// windowState is what the app knows of an open window.
type windowState struct {
	native appWindow // nil until it opened
	title  string    // of the tab in front
	tab    string    // the tab another window gives it to start with (JSON)
	page   chan any  // messages for its page (nil: none listens)
}

func (a *app) windowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /window", a.postWindow)
	mux.HandleFunc("DELETE /window", func(w http.ResponseWriter, r *http.Request) {
		native := a.nativeWindow(r.URL.Query().Get("window"))
		if native == nil {
			http.Error(w, "no such window", http.StatusNotImplemented)
			return
		}
		go native.Close()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /front", func(w http.ResponseWriter, r *http.Request) {
		if native := a.nativeWindow(r.URL.Query().Get("window")); native != nil {
			go native.Show()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /messages", a.serveMessages)
	mux.HandleFunc("POST /move", a.postMove)
	mux.HandleFunc("POST /give", a.postGive)
	mux.HandleFunc("GET /pointer", servePointer)
	mux.HandleFunc("POST /tab-menu", a.postTabMenu)
}

// windowSettings are the settings a window's page shows. Its Settings dialog
// reads all of them again when they change.
type windowSettings struct{ Search string }

// startTab takes the tab of another window once. On a reload the window
// restores its current tabs from session storage.
func (a *app) startTab(window string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.windows[window]; s != nil {
		tab := s.tab
		s.tab = ""
		return tab
	}
	return ""
}

// windowOpened takes the first window, once it is open.
func (a *app) windowOpened(w *shell.Window) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.windows[""]; s != nil {
		s.native = w
	}
}

func (a *app) nativeWindow(id string) appWindow {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.windows[id]; s != nil {
		return s.native
	}
	return nil
}

// postWindow opens a window: with the start page, private or not, or with
// the tab in the body that the window with ID from lets go of, at x and y
// on the screen (where the user dropped it) or next to that window.
func (a *app) postWindow(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	open := openWindow{private: q.Has("private")}
	var tab movedTab
	if q.Has("from") {
		raw, err := tab.read(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b, private := a.browserFor(q.Get("from"))
		if b == nil {
			http.Error(w, errNotTaken.Error(), http.StatusConflict)
			return
		}
		open.private, open.tab = private, raw
	}
	if q.Has("x") {
		x, errX := strconv.Atoi(q.Get("x"))
		y, errY := strconv.Atoi(q.Get("y"))
		if err := errors.Join(errX, errY); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		open.position = &shell.Point{X: x, Y: y}
	}
	err := a.openWindow(open)
	if err == nil {
		err = a.waitTaken(tab.Tab, r.Context().Done(), takeTime)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// takeTime is how long a window that opens or that gets a tab has to show
// it, before the window it comes from has it back.
const takeTime = parkTime - 5*time.Second

// movedTab is a tab on its way to another window. The page of the window it
// comes from describes it to the other one's (Tab.leave in scout.js); the
// app knows its ID ("": one without a page, only an address).
type movedTab struct{ Tab string }

func (t *movedTab) read(w http.ResponseWriter, r *http.Request) (string, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, t)
	}
	return string(raw), err
}

// postMove hands the tab in the body to another window, which shows it at a
// place among its tabs (none: as the last).
func (a *app) postMove(w http.ResponseWriter, r *http.Request) {
	var tab movedTab
	raw, err := tab.read(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	take := struct {
		Tab json.RawMessage
		At  *int
	}{Tab: json.RawMessage(raw)}
	if at, err := strconv.Atoi(q.Get("at")); err == nil {
		take.At = &at
	}
	if err = a.tabMessage(q.Get("to"), q.Get("from"), event{"take", take}); err == nil {
		err = a.waitTaken(tab.Tab, r.Context().Done(), takeTime)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// postGive asks a window (from) for one of its tabs, which the user dropped
// on another one (to).
func (a *app) postGive(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	give := struct {
		Tab, To string
		At      int
	}{Tab: q.Get("tab"), To: q.Get("to")}
	give.At, _ = strconv.Atoi(q.Get("at"))
	if err := a.tabMessage(q.Get("from"), give.To, event{"give", give}); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Check both windows before handing over even the address of a tab. A
// closed private window no longer appears in a.private.
func (a *app) tabMessage(window, other string, ev event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.windows[window]
	if s == nil || a.windows[other] == nil || window == other {
		return errNotTaken
	}
	if a.private[window] != a.private[other] {
		return errOtherBrowser
	}
	if !s.message(ev) {
		return errNotTaken
	}
	return nil
}

// message sends an event to the window's page if it listens, under a.mu.
func (s *windowState) message(ev event) bool {
	select {
	case s.page <- ev:
		return true
	default:
		return false
	}
}

// messageAll sends an event to the pages of all windows.
func (a *app) messageAll(ev event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.windows {
		s.message(ev)
	}
}

// serveMessages is the connection of a window's page, whatever its tabs do:
// it gets the messages of other windows, and tells the title of its tab in
// front.
func (a *app) serveMessages(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	page := make(chan any, 16)
	a.mu.Lock()
	s := a.windows[window]
	a.mu.Unlock()
	if s == nil {
		http.Error(w, "the window is closed", http.StatusGone)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.mu.Lock()
	s.page = page
	// An edit may have arrived while this window loaded or reconnected.
	s.message(event{"settings", windowSettings{a.search().Name}})
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if s.page == page { // (not that of a page loaded since)
			s.page = nil
		}
		a.mu.Unlock()
	}()
	go func() {
		defer cancel()
		for {
			var in struct{ Title string }
			if wsjson.Read(ctx, conn, &in) != nil {
				return
			}
			a.mu.Lock()
			s.title = in.Title
			a.mu.Unlock()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-page:
			writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := wsjson.Write(writeCtx, conn, m)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// servePointer tells where the mouse is on the screen, how many units of
// the screen a CSS px has there, and whether its button is down.
func servePointer(w http.ResponseWriter, _ *http.Request) {
	down := buttonDown()
	p, err := shell.CursorPosition()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	scale := 1.0 // (macOS counts in points)
	if runtime.GOOS == "windows" {
		if d, err := shell.DisplayAt(p); err == nil {
			scale = d.Scale
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		X, Y  int
		Scale float64
		Down  bool
	}{p.X, p.Y, scale, down})
}

// otherWindow is a window a tab can move to.
type otherWindow struct{ ID, Title string }

// otherWindows are the windows that a tab of a window can move to, in the
// order they opened.
func (a *app) otherWindows(window string) []otherWindow {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.windows[window] == nil {
		return nil
	}
	var list []otherWindow
	for id, s := range a.windows {
		if id != window && s.page != nil && a.private[id] == a.private[window] {
			list = append(list, otherWindow{id, s.title})
		}
	}
	slices.SortFunc(list, func(x, y otherWindow) int {
		if d := len(x.ID) - len(y.ID); d != 0 {
			return d
		}
		return strings.Compare(x.ID, y.ID)
	})
	return list
}

// tabMenu is what the user right-clicked on the tab strip: the tab at At
// (from 0) of Tabs.
type tabMenu struct {
	At, Tabs int
	Closable bool // (the only tab, on the start page, isn't)
}

// postTabMenu shows the context menu of a tab, and answers with the command
// the user picked ("": none).
func (a *app) postTabMenu(w http.ResponseWriter, r *http.Request) {
	var m tabMenu
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&m); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	command, err := shell.ShowContextMenu(tabMenuItems(m, a.otherWindows(r.URL.Query().Get("window")), runtime.GOOS == "windows"))
	if err != nil {
		log.Printf("scout: tab menu: %v", err)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, command)
}

func tabMenuItems(m tabMenu, others []otherWindow, windows bool) []shell.MenuItem {
	label := labels(windows)
	menu := []shell.MenuItem{
		{Title: label("New Tab to the Right", "New tab to the right"), Command: "new-right"},
		{Title: "Reload", Command: "reload"},
		{Title: "Duplicate", Command: "duplicate"},
		{Separator: true},
		{Title: label("Move Tab to New Window", "Move tab to new window"), Command: "move-new", Disabled: m.Tabs < 2},
	}
	for _, w := range others {
		menu = append(menu, shell.MenuItem{Title: label("Move Tab to “", "Move tab to “") + excerpt(w.Title) + "”", Command: "move:" + w.ID})
	}
	return addIcons(append(menu,
		shell.MenuItem{Separator: true},
		shell.MenuItem{Title: label("Close Tab", "Close tab"), Command: "close", Disabled: !m.Closable},
		shell.MenuItem{Title: label("Close Other Tabs", "Close other tabs"), Command: "close-others", Disabled: m.Tabs < 2},
		shell.MenuItem{Title: label("Close Tabs to the Right", "Close tabs to the right"), Command: "close-right", Disabled: m.At >= m.Tabs-1},
	))
}
