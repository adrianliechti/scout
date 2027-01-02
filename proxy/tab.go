package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

// tab is a Scout tab that a tab of the user's browser shows. Its viewers
// come and go: each document of the browser's tab has one of its own. The
// tab waits parked for the next, so that the page survives reloads of the
// viewer, a lost connection, and the way to another site, for which the
// browser has to load a viewer there.
//
// The browser's history follows that of the page. A viewer puts the tab's
// ID and the page's history entry (engine.Location.Entry) in the state of
// the browser's own entries, and steps through them as the tab says.
type tab struct {
	p      *profile
	id     string
	engine *engine.Tab
	closed sync.Once
	done   chan struct{}

	// (held by a viewer that comes or goes, for the page to hear of them in
	// order)
	passing sync.Mutex

	mu     sync.Mutex
	viewer *viewer     // nil: parked
	expire *time.Timer // closes a parked tab
	loc    engine.Location
	// The page's entries that the browser's history has, and the one it is
	// at.
	entries []string
	at      int
	// The user went in the browser's history or to another address, and the
	// page is on its way there: to target, or a new entry ("").
	going  bool
	target string
	since  time.Time
	// the tabs for the windows that the page opened (browser.WindowOpenEvent)
	windows map[int]*tab
	// the page waits for the answer to a dialog
	dialog chan answer
}

type answer struct {
	accept bool
	text   string
}

const (
	// parkTime is how long a tab waits for a viewer. The browser may be
	// back after a while: a computer that wakes up, or the Back button.
	parkTime = 5 * time.Minute
	// takeTime is how long a viewer waits for a tab that another still
	// shows: the one of the document before it, which is about to go. If it
	// doesn't, the user duplicated the browser's tab.
	takeTime = 2 * time.Second
	// goTime is how long a page has to start going where the user wants to.
	goTime = 2 * time.Second
)

// newTab opens a tab for v at open.URL.
func (p *profile) newTab(v *viewer, m message, open browser.WindowOpenEvent) *tab {
	t := &tab{p: p, id: newID(), done: make(chan struct{}), viewer: v, windows: map[int]*tab{}}
	t.expire = time.AfterFunc(parkTime, t.expired)
	t.expire.Stop()
	open.Background = m.Hidden
	v.event("tab", t.id)
	t.engine = engine.NewTabFrom(p.browser, t, m.Window, m.Width, m.Height, m.Scale, m.Dark, open)
	p.mu.Lock()
	p.tabs[t.id] = t
	p.pages[t.engine.PageID()] = t
	p.mu.Unlock()
	go func() {
		<-t.engine.Done() // (after a failure, too)
		t.close()
	}()
	return t
}

// close closes the page. Its viewer, if it has one, tells the user, or comes
// back once the proxy does.
func (t *tab) close() {
	t.closed.Do(func() {
		close(t.done) // (the page's loop may wait for a dialog)
		t.engine.Close()
		t.mu.Lock()
		t.expire.Stop()
		v := t.viewer
		t.mu.Unlock()
		p := t.p
		switch {
		case v == nil:
		case p.s.closing():
			v.stop()
		default:
			v.event("closed", nil)
		}
		p.mu.Lock()
		delete(p.tabs, t.id)
		delete(p.pages, t.engine.PageID())
		if p.active == t {
			p.active = nil
		}
		p.mu.Unlock()
		p.release()
	})
}

func (t *tab) expired() {
	t.mu.Lock()
	parked := t.viewer == nil
	t.mu.Unlock()
	if parked {
		t.close()
	}
}

// take returns the open tab with the ID for v to show, nil if there is none
// or another viewer goes on showing it.
func (p *profile) take(id string, v *viewer, m message) *tab {
	timeout := time.NewTimer(takeTime)
	defer timeout.Stop()
	for {
		p.mu.Lock()
		t := p.tabs[id]
		p.mu.Unlock()
		if t == nil {
			return nil
		}
		t.mu.Lock()
		other := t.viewer
		if other == nil {
			t.viewer = v
			t.expire.Stop()
			v.event("tab", t.id)
		}
		t.mu.Unlock()
		if other == nil {
			return t
		}
		select {
		case <-other.gone:
		case <-timeout.C:
			return nil
		case <-t.done:
			return nil
		}
	}
}

// resume has the page of a tab taken show in the viewer's window.
func (t *tab) resume(m message) {
	t.passing.Lock()
	defer t.passing.Unlock()
	t.engine.SetPrefersDark(m.Dark)
	resize := m.Input
	resize.Type = "resize"
	resize.Apply(t.engine)
	t.engine.SetHidden(m.Hidden)
	t.engine.Moved() // (which shows the location)
}

// leave parks the tab when v goes.
func (t *tab) leave(v *viewer) {
	t.passing.Lock()
	defer t.passing.Unlock()
	t.mu.Lock()
	if t.viewer != v {
		t.mu.Unlock()
		return
	}
	t.viewer = nil
	t.expire.Reset(parkTime)
	close(v.gone) // (also ends a dialog, which the page's event loop waits for)
	t.mu.Unlock()
	t.engine.FindDone()
	t.engine.ExitFullscreen()
	t.engine.SetHidden(true)
}

func (t *tab) shown() *viewer {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.viewer
}

// notice tells the user something in passing.
func (t *tab) notice(text string) {
	if v := t.shown(); v != nil {
		v.event("notice", text)
	}
}

// ---------------------------------------------------------------------------
// The browser's history

// A step is what a location does to the browser's history.
type step struct {
	Push bool `json:",omitempty"` // a new entry
	Go   int  `json:",omitempty"` // so many entries on, or back
}

// follow moves t.entries along with the page, which is at entry.
func (t *tab) follow(entry string) step {
	if len(t.entries) == 0 {
		t.entries = []string{entry}
	}
	if t.entries[t.at] == entry {
		return step{}
	}
	if i := slices.Index(t.entries, entry); i >= 0 {
		s := step{Go: i - t.at}
		t.at = i
		return s
	}
	t.at++
	t.entries = append(t.entries[:t.at], entry)
	return step{Push: true}
}

// expects notes that the page goes to target, or a new entry (""), since the
// user does: the browser's history is there already, and mustn't follow the
// page back until it is.
func (t *tab) expects(target string) {
	t.going, t.target, t.since = true, target, time.Now()
	time.AfterFunc(goTime+100*time.Millisecond, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.going { // (it didn't go anywhere)
			t.showLocation()
		}
	})
}

// arrived reports whether the page is where the user went, or not going.
func (t *tab) arrived() bool {
	if !t.going {
		return true
	}
	there := t.loc.Entry == t.target
	if t.target == "" {
		there = len(t.entries) == 0 || t.loc.Entry != t.entries[t.at]
	}
	if there || !t.loc.Loading && time.Since(t.since) > goTime {
		t.going = false
	}
	return !t.going
}

// goTo follows the user to an entry of the browser's history, which was at
// url.
func (t *tab) goTo(entry, url string) {
	t.mu.Lock()
	if i := slices.Index(t.entries, entry); i >= 0 {
		t.at = i
	}
	if t.loc.Entry == entry {
		t.going = false
		t.mu.Unlock()
		return
	}
	t.expects(entry)
	t.mu.Unlock()
	t.engine.GoTo(entry, url)
}

// navigate follows the user to url, an address they entered: the browser
// has an entry for it already.
func (t *tab) navigate(url string) {
	t.mu.Lock()
	t.expects("")
	t.mu.Unlock()
	t.engine.Navigate(url)
}

// location is what a viewer shows of engine.Location. URL and Entry are ""
// while there is nothing to change in the browser's history.
type location struct {
	URL, Entry, Title, Icon string
	Back, Forward, Loading  bool
	Unverified              bool
	step
}

// showLocation tells the viewer where the page is. (Holding t.mu.)
func (t *tab) showLocation() {
	v := t.viewer
	if v == nil {
		return
	}
	loc := location{Title: cut(t.loc.Title, 1024), Back: t.loc.CanGoBack, Forward: t.loc.CanGoForward, Loading: t.loc.Loading, Unverified: t.loc.UnverifiedTLS}
	if t.loc.Icon != nil {
		// (encoded here: no site's picture gets to the browser as it is)
		var buf bytes.Buffer
		if png.Encode(&buf, t.loc.Icon) == nil {
			loc.Icon = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	// A page that the browser can't be at leaves it where it was.
	if u := shownAt(t.loc.URL); u != "" && t.arrived() {
		loc.URL, loc.Entry, loc.step = u, t.loc.Entry, t.follow(t.loc.Entry)
	}
	v.event("location", loc)
}

// ---------------------------------------------------------------------------
// engine.View

var (
	_ engine.View     = (*tab)(nil)
	_ engine.Finder   = (*tab)(nil)
	_ engine.Prompter = (*tab)(nil)
	_ engine.Leaver   = (*tab)(nil)
)

func (t *tab) ShowLocation(loc engine.Location) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.loc = loc
	t.showLocation()
}

func (t *tab) ShowFrame(f browser.CompositorFrame, s engine.ScrollState) {
	v := t.shown()
	if v == nil || !v.started && !f.Reset {
		return // (a viewer starts with a whole frame: engine.Tab.Moved)
	}
	select {
	case <-v.painted:
	case <-v.gone:
		return
	case <-v.stopped:
		return
	case <-t.done:
		return
	}
	v.started = true
	if packet, err := engine.EncodeFrame(f, s, false); err == nil {
		v.frame(packet)
	}
}

func (t *tab) ShowHover(cursor, link string) {
	if v := t.shown(); v != nil {
		v.event("hover", struct{ Cursor, Link string }{safeCursor(cursor), cut(link, 1024)})
	}
}

// cursors are CSS's. A page's own are pictures, which the browser would load.
var cursors = strings.Fields(`auto default none context-menu help pointer progress wait cell crosshair text vertical-text
	alias copy move no-drop not-allowed grab grabbing all-scroll col-resize row-resize n-resize e-resize s-resize w-resize
	ne-resize nw-resize se-resize sw-resize ew-resize ns-resize nesw-resize nwse-resize zoom-in zoom-out`)

// safeCursor returns the keyword of a computed cursor, the one to fall back
// to for a picture.
func safeCursor(cursor string) string {
	if name := strings.TrimSpace(cursor[strings.LastIndexByte(cursor, ',')+1:]); slices.Contains(cursors, name) {
		return name
	}
	return "default"
}

// OpenTab has the browser open a tab, whose viewer gets what w opens.
func (t *tab) OpenTab(w browser.WindowOpenEvent) {
	t.mu.Lock()
	v, opened := t.viewer, t.windows[w.Window]
	t.mu.Unlock()
	if w.Window != 0 && opened != nil {
		select {
		case <-opened.done:
		default:
			opened.engine.OpenHere(w)
			return
		}
	}
	if v == nil {
		return
	}
	u := shownAt(w.URL)
	if u == "" {
		t.notice("The page can’t open “" + cut(w.URL, 200) + "”.")
		return
	}
	v.opens(u, &claim{open: &w, from: t})
}

// SetClipboard keeps what the user copies for their pages, and hands the
// text to their computer if Options allow it.
func (t *tab) SetClipboard(item browser.ClipboardItem) error {
	t.p.copy(item)
	v := t.shown()
	if v == nil {
		return nil
	}
	if !t.p.s.opts.Copy {
		v.event("notice", "Copied. You can paste it in pages, but not outside of this browser.")
	} else if text, ok := item["text/plain"]; ok {
		v.event("clipboard", string(text))
	}
	return nil
}

func (t *tab) ShowContextMenu(m engine.ContextMenu) {
	if v := t.shown(); v != nil {
		m.Selection = cut(m.Selection, 64) // (to tell that there is one)
		v.event("menu", m)
	}
}

func (t *tab) ShowFind(f browser.FindEvent) {
	if v := t.shown(); v != nil {
		v.event("find", f)
	}
}

// ShowDialog waits for the user's answer, and dismisses the dialog of a page
// that nobody sees.
func (t *tab) ShowDialog(d browser.DialogEvent) (bool, string) {
	answers := make(chan answer, 1)
	t.mu.Lock()
	v := t.viewer
	t.dialog = answers
	t.mu.Unlock()
	if v == nil {
		return false, ""
	}
	v.event("dialog", struct{ Type, Message, Default, URL string }{d.Type, cut(d.Message, 4096), cut(d.DefaultPrompt, 4096), d.URL})
	select {
	case a := <-answers:
		return a.accept, a.text
	case <-v.gone:
	case <-t.done:
	}
	return false, ""
}

func (t *tab) answer(a answer) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dialog != nil {
		t.dialog <- a
		t.dialog = nil
	}
}

// Leave goes back in the browser, to what it showed before the tab.
func (t *tab) Leave() {
	if v := t.shown(); v != nil {
		v.event("exit", nil)
	}
}

// The browser's developer tools show the viewer. There are none for pages.
func (t *tab) DevToolsMessages([]byte)           {}
func (t *tab) ShowHighlight(*devtools.Highlight) {}
func (t *tab) ShowInspectMode(bool)              {}

// cut returns at most n characters of s.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// packet is a message for a viewer.
type packet struct {
	binary bool
	data   []byte
}

func eventPacket(kind string, data any) packet {
	b, err := json.Marshal(struct {
		Type string
		Data any
	}{kind, data})
	if err != nil {
		panic(err) // (all are ours, and plain data)
	}
	return packet{data: b}
}
