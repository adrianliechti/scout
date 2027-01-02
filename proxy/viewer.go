package proxy

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// viewer is a document of the user's browser that shows a tab: the socket
// of web/viewer.js, as long as it lasts.
type viewer struct {
	conn *websocket.Conn
	out  chan packet
	// painted holds a token for each frame the viewer can take
	painted chan struct{}
	started bool          // it got a frame (engine's painter goroutine)
	gone    chan struct{} // closed once it no longer shows the tab
	stopped chan struct{} // closed once its socket is
	stop    context.CancelFunc

	mu       sync.Mutex
	finished bool              // out is closed
	claims   map[string]*claim // the tabs it was asked to open, by an ID
}

// framesAhead is how many frames may be on their way to the viewer: with
// one, a connection's latency would hold up every frame.
const framesAhead = 2

// message is what a viewer sends: its page.js's input, and
//
//	open       the first, with its size, its address (URL), the browser's time
//	           zone and languages, and the Tab that it had before, if any, at
//	           Entry if the browser came back to that; Reload if it reloads
//	leave      it goes to URL, another site, for the tab to go on there
//	opening    it opens URL in a new tab for the claim Tab
//	go         the browser went to Entry, which was at URL
//	navigate   the user entered URL, in the same document for the browser
//	open-link  the user opens the link URL of the page Origin in a new tab
//	dialog     the answer to the page's dialog: Accept, and a prompt's Text
//	find       search for Text; find-next, Back; find-done
//	copy-text  the user copies Text, the address of a link, say
type message struct {
	engine.Input
	URL, Tab, Entry  string
	Origin, TimeZone string
	Languages        []string
	Reload           bool
	Accept, Back     bool
}

// serveSocket shows a tab to the viewer at o.
func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request, o origin) {
	id := s.session(r, o)
	if id == "" || r.Header.Get("Origin") != o.String() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	options := &websocket.AcceptOptions{}
	if host, _, _ := net.SplitHostPort(r.RemoteAddr); !net.ParseIP(host).IsLoopback() {
		// Frames are plain pixels: compress them for a network.
		options.CompressionMode = websocket.CompressionNoContextTakeover
	}
	conn, err := websocket.Accept(w, r, options)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(2 << 20)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var m message
	opening, opened := context.WithTimeout(ctx, 10*time.Second)
	err = wsjson.Read(opening, conn, &m)
	opened()
	if err != nil || m.Type != "open" || !m.ValidSize() || !o.has(m.URL) {
		return
	}
	v := &viewer{conn: conn, out: make(chan packet, 64), painted: make(chan struct{}, framesAhead),
		gone: make(chan struct{}), stopped: make(chan struct{}), stop: cancel}
	for range framesAhead {
		v.painted <- struct{}{}
	}
	go v.write(ctx)

	p, err := s.acquire(id, client{r.UserAgent(), m.TimeZone, m.Languages})
	if err != nil {
		s.log.Error("cannot open a profile", "err", err)
		return
	}
	t := p.show(v, m)
	v.read(ctx, t, o)
	t.leave(v)
	// (what it sent last goes out first)
	v.finish()
	select {
	case <-v.stopped:
	case <-time.After(5 * time.Second):
	}
}

// show finds or opens the tab for a viewer. It takes over the caller's hold
// of the profile, for a new tab.
func (p *profile) show(v *viewer, m message) *tab {
	c := (*claim)(nil)
	if m.Entry == "" {
		c = p.claimed(m.URL)
	}
	var t *tab
	switch {
	case m.Entry != "": // the browser came back to an entry of the tab's
		if t = p.take(m.Tab, v, m); t != nil {
			if m.Reload {
				t.engine.Reload()
			}
			t.goTo(m.Entry, m.URL)
		}
	case c != nil && c.tab != nil: // the page went to another site
		t = p.take(c.tab.id, v, m)
	case c != nil: // the page opens a tab
		t = p.newTab(v, m, *c.open)
		if c.open.Window != 0 {
			c.from.mu.Lock()
			c.from.windows[c.open.Window] = t
			c.from.mu.Unlock()
		}
		return t
	case m.Tab != "": // the user entered an address of the site they are at
		if t = p.take(m.Tab, v, m); t != nil {
			t.navigate(m.URL)
		}
	}
	if t == nil {
		return p.newTab(v, m, browser.WindowOpenEvent{URL: m.URL})
	}
	p.release()
	t.resume(m)
	return t
}

// read gives t what the viewer sends, until the socket closes or it leaves.
func (v *viewer) read(ctx context.Context, t *tab, o origin) {
	p := t.p
	for {
		var m message
		if wsjson.Read(ctx, v.conn, &m) != nil {
			return
		}
		switch m.Type {
		case "painted":
			select {
			case v.painted <- struct{}{}:
			default:
			}
		case "leave":
			t.leave(v)
			p.expect(&claim{url: m.URL, tab: t})
			v.event("left", nil)
			return
		case "opening":
			v.opening(p, m)
		case "open-link":
			if u := shownAt(m.URL); u != "" {
				v.opens(u, &claim{open: &browser.WindowOpenEvent{URL: m.URL, Origin: m.Origin}, from: t})
			}
		case "go":
			t.goTo(m.Entry, m.URL)
		case "navigate":
			if o.has(m.URL) {
				t.navigate(m.URL)
			}
		case "dialog":
			t.answer(answer{m.Accept, m.Text})
		case "find":
			t.engine.Find(m.Text, false)
		case "find-next":
			t.engine.FindNext(m.Back)
		case "find-done":
			t.engine.FindDone()
		case "paste":
			text := ""
			if p.s.opts.Paste {
				text = m.Text
			}
			t.engine.Paste(func() browser.ClipboardItem { return p.paste(text) })
		case "copy-text":
			_ = t.SetClipboard(browser.ClipboardItem{"text/plain": []byte(m.Text)})
		case "down", "keydown":
			p.mu.Lock()
			p.active = t
			p.mu.Unlock()
			m.Apply(t.engine)
		case "resize", "window", "magnify", "hidden", "appearance", "exit-fullscreen", "back", "forward", "reload", "stop",
			"move", "up", "wheel", "scroll", "keyup", "insert", "copy", "cut", "selectAll":
			m.Apply(t.engine)
		}
	}
}

// opens asks the viewer to open u in a new tab of the browser. It answers
// with the address as the browser writes it, for the claim.
func (v *viewer) opens(u string, c *claim) {
	id := newID()
	v.mu.Lock()
	if v.claims == nil || len(v.claims) >= 64 { // (those it never opened)
		v.claims = map[string]*claim{}
	}
	v.claims[id] = c
	v.mu.Unlock()
	v.event("open", struct{ ID, URL string }{id, u})
}

func (v *viewer) opening(p *profile, m message) {
	v.mu.Lock()
	c := v.claims[m.Tab]
	delete(v.claims, m.Tab)
	v.mu.Unlock()
	if c != nil {
		c.url = m.URL
		p.expect(c)
	}
}

// event sends the viewer an event. It may be called on the page's event
// loop, which must not wait for the network: a viewer that doesn't keep up
// loses its socket, and comes back.
func (v *viewer) event(kind string, data any) { v.send(eventPacket(kind, data)) }

func (v *viewer) frame(data []byte) { v.send(packet{binary: true, data: data}) }

func (v *viewer) send(p packet) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.finished {
		return
	}
	select {
	case v.out <- p:
	default:
		v.stop()
	}
}

// finish has write end once it sent what is queued.
func (v *viewer) finish() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.finished = true
	close(v.out)
}

// write sends what is queued, and checks that the browser is still there.
func (v *viewer) write(ctx context.Context) {
	defer close(v.stopped)
	defer v.conn.CloseNow()
	defer v.stop()
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		timeout, cancel := context.WithTimeout(ctx, 30*time.Second)
		var err error
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-ping.C:
			err = v.conn.Ping(timeout)
		case p, ok := <-v.out:
			if !ok {
				cancel()
				_ = v.conn.Close(websocket.StatusNormalClosure, "")
				return
			}
			kind := websocket.MessageText
			if p.binary {
				kind = websocket.MessageBinary
			}
			err = v.conn.Write(timeout, kind, p.data)
		}
		cancel()
		if err != nil {
			return
		}
	}
}
