// Package devtools is a web inspector for scout pages, like Chrome's
// DevTools (https://developer.chrome.com/docs/devtools) or Safari's Web
// Inspector. An Inspector records a page's console messages and network
// requests from the start, and a frontend, an HTML application of the
// package's own, shows them, the page's DOM with its styles, and its
// storage: cookies, localStorage and sessionStorage, IndexedDB and the
// origin private file system.
//
// The frontend talks to the Inspector in JSON messages: requests
// {"id", "method", "params"}, answered by {"id", "result"} or {"id",
// "error"}, and events {"method", "params"}. A host carries them. Handler
// serves the frontend and a WebSocket for it over HTTP; an application that
// shows the frontend in a web view of its own loads FrontendHTML and passes the
// messages itself (Inspector.Connect).
//
//	insp := devtools.New(page, devtools.Options{})
//	defer insp.Close()
//	http.ListenAndServe("127.0.0.1:9230", devtools.Handler(insp))
package devtools

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
)

// Options configures an Inspector.
type Options struct {
	// Highlight shows the boxes of an element over the page (h non-nil),
	// or hides them (nil), for a host that draws the page: the frontend
	// highlights the element under the mouse, and the element picker the
	// one under the page's. It is called from the Inspector's goroutines.
	Highlight func(h *Highlight)
	// InspectMode tells the host that the element picker turned on or
	// off. While it is on, the host sends the mouse over the page to
	// Inspector.InspectAt instead of to the page.
	InspectMode func(on bool)

	// MaxMessages is how many console messages are kept (default 1000),
	// MaxRequests how many network requests (default 1000), and
	// MaxBodyBytes how many bytes of response bodies (default 64 MiB; a
	// larger body is not kept).
	MaxMessages  int
	MaxRequests  int
	MaxBodyBytes int
}

// Highlight is what the inspector highlights over the page: an element's
// boxes, in CSS px of the document (where they are at the page's scroll
// position), and a label naming it.
type Highlight struct {
	Content, Padding, Border, Margin Rect
	Label                            string // "div#main.wide  640 × 480"
}

// Rect is a rectangle in CSS px.
type Rect struct{ X, Y, W, H float64 }

// Inspector inspects a page. It records the page's console and network from
// New on, and serves a frontend connected with Connect.
type Inspector struct {
	page  *browser.Page
	opts  Options
	unsub func()
	start time.Time

	mu       sync.Mutex
	closed   bool
	front    *Frontend
	pristine map[*browser.Context]*pristine

	// the console
	msgs            []*consoleMessage
	msgSeq          int64
	groupSeq        int64 // the last message that has objects
	preserveConsole bool

	// the network
	reqs            []*netRequest
	reqByID         map[string]*netRequest
	bodyBytes       int
	preserveNetwork bool
	navStart        time.Time // the current document's navigation
	lifecycle       map[string]float64

	// script values shown to the frontend
	objects  map[string]*objRef
	objSeq   int64
	lastEval js.Value // $_

	inspecting bool      // the element picker is on
	inspect    *domEntry // an element to select when a frontend enables

	// the frontend whose mutation hook each document has (on the loop)
	hookOwner map[*browser.Context]*Frontend
}

// New starts inspecting page: from now on its console messages and network
// requests are recorded, for a frontend to show.
func New(page *browser.Page, opts Options) *Inspector {
	if opts.MaxMessages <= 0 {
		opts.MaxMessages = 1000
	}
	if opts.MaxRequests <= 0 {
		opts.MaxRequests = 1000
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 64 << 20
	}
	in := &Inspector{
		page:      page,
		opts:      opts,
		start:     time.Now(),
		pristine:  map[*browser.Context]*pristine{},
		reqByID:   map[string]*netRequest{},
		objects:   map[string]*objRef{},
		lifecycle: map[string]float64{},
		navStart:  time.Now(),
		hookOwner: map[*browser.Context]*Frontend{},
	}
	in.unsub = page.Subscribe(in.onEvent)
	// the document there is already
	_ = page.Do(func(c *browser.Context) {
		if c != nil {
			in.contextCreated(c)
		}
	})
	return in
}

// Close stops inspecting the page and disconnects the frontend.
func (in *Inspector) Close() {
	in.mu.Lock()
	if in.closed {
		in.mu.Unlock()
		return
	}
	in.closed = true
	f := in.front
	in.mu.Unlock()
	in.unsub()
	if f != nil {
		f.Close()
	}
}

// Page returns the page inspected.
func (in *Inspector) Page() *browser.Page { return in.page }

// ---------------------------------------------------------------------------
// Frontends

// A Frontend is a frontend connected to an Inspector: Handle takes its
// messages, and the send function Connect was given its Inspector's.
type Frontend struct {
	in   *Inspector
	send func([]byte)

	// messages to the frontend, sent in batches by a goroutine
	outMu  sync.Mutex
	outC   *sync.Cond
	out    [][]byte
	closed bool

	// requests from the frontend, handled in order by a goroutine
	inMu sync.Mutex
	inC  *sync.Cond
	reqs []*request

	enabled bool // Inspector.enable (under in.mu)

	dom *domState // the DOM the frontend was shown (on the page's loop)
}

type request struct {
	ID     int64          `json:"id"`
	Method string         `json:"method"`
	Params jsontext.Value `json:"params"`
}

// Connect connects a frontend. send delivers the Inspector's messages to
// it: a JSON array of one or more messages, from a goroutine of the
// Frontend, one call at a time. A frontend connected before is
// disconnected: an Inspector serves one at a time.
func (in *Inspector) Connect(send func(messages []byte)) *Frontend {
	f := &Frontend{in: in, send: send}
	f.outC = sync.NewCond(&f.outMu)
	f.inC = sync.NewCond(&f.inMu)
	f.dom = newDOMState(f)
	in.mu.Lock()
	old := in.front
	in.front = f
	closed := in.closed
	in.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if closed {
		f.Close()
		return f
	}
	go f.write()
	go f.work()
	return f
}

// Handle takes a message of the frontend. It does not wait for it to be
// handled.
func (f *Frontend) Handle(message []byte) {
	var r request
	if err := json.Unmarshal(message, &r, wire.Decode); err != nil || r.Method == "" {
		f.reply(r.ID, nil, errors.New("malformed message"))
		return
	}
	f.inMu.Lock()
	f.reqs = append(f.reqs, &r)
	f.inC.Signal()
	f.inMu.Unlock()
}

// Close disconnects the frontend: the Inspector goes on recording.
func (f *Frontend) Close() {
	f.outMu.Lock()
	if f.closed {
		f.outMu.Unlock()
		return
	}
	f.closed = true
	f.outC.Broadcast()
	f.outMu.Unlock()
	f.inMu.Lock()
	f.inC.Broadcast()
	f.inMu.Unlock()

	in := f.in
	in.mu.Lock()
	if in.front == f {
		in.front = nil
	}
	f.enabled = false
	inspecting := in.inspecting
	in.inspecting = false
	in.mu.Unlock()
	// (not waiting for the page, which may be busy: the host calls Close
	// from its UI)
	go func() { _ = in.page.Do(func(c *browser.Context) { f.dom.reset() }) }()
	if inspecting && in.opts.InspectMode != nil {
		in.opts.InspectMode(false)
	}
	if in.opts.Highlight != nil {
		in.opts.Highlight(nil)
	}
}

func (f *Frontend) isClosed() bool {
	f.outMu.Lock()
	defer f.outMu.Unlock()
	return f.closed
}

// write sends the queued messages, in batches.
func (f *Frontend) write() {
	for {
		f.outMu.Lock()
		for len(f.out) == 0 && !f.closed {
			f.outC.Wait()
		}
		if f.closed {
			f.outMu.Unlock()
			return
		}
		batch := f.out
		f.out = nil
		f.outMu.Unlock()
		var b bytes.Buffer
		b.WriteByte('[')
		for i, m := range batch {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(m)
		}
		b.WriteByte(']')
		f.send(b.Bytes())
	}
}

// work handles the frontend's requests in order.
func (f *Frontend) work() {
	for {
		f.inMu.Lock()
		for len(f.reqs) == 0 && !f.isClosedLocked() {
			f.inC.Wait()
		}
		if f.isClosedLocked() {
			f.inMu.Unlock()
			return
		}
		r := f.reqs[0]
		f.reqs = f.reqs[1:]
		f.inMu.Unlock()
		f.dispatch(r)
	}
}

func (f *Frontend) isClosedLocked() bool {
	f.outMu.Lock()
	defer f.outMu.Unlock()
	return f.closed
}

// errAsync tells dispatch that the handler replies later.
var errAsync = errors.New("async reply")

func (f *Frontend) dispatch(r *request) {
	h := methods[r.Method]
	if h == nil {
		f.reply(r.ID, nil, fmt.Errorf("unknown method %s", r.Method))
		return
	}
	res, err := func() (res any, err error) {
		defer func() {
			if x := recover(); x != nil {
				err = fmt.Errorf("internal error: %v", x)
			}
		}()
		return h(f, r)
	}()
	if errors.Is(err, errAsync) {
		return
	}
	f.reply(r.ID, res, err)
}

// reply answers a request.
func (f *Frontend) reply(id int64, result any, err error) {
	m := map[string]any{"id": id}
	if err != nil {
		m["error"] = err.Error()
	} else {
		if result == nil {
			result = struct{}{}
		}
		m["result"] = result
	}
	f.queue(m)
}

// event sends an event.
func (f *Frontend) event(method string, params any) {
	if params == nil {
		params = struct{}{}
	}
	f.queue(map[string]any{"method": method, "params": params})
}

func (f *Frontend) queue(m map[string]any) {
	b, err := json.Marshal(m, wire.Encode)
	if err != nil {
		// a reply still answers its request
		failed := map[string]any{"method": "Inspector.error", "params": map[string]string{"message": err.Error()}}
		if id, ok := m["id"]; ok {
			failed = map[string]any{"id": id, "error": "the reply could not be encoded: " + err.Error()}
		}
		b, _ = json.Marshal(failed, wire.Encode)
	}
	f.outMu.Lock()
	if !f.closed {
		f.out = append(f.out, b)
		f.outC.Signal()
	}
	f.outMu.Unlock()
}

// emit sends an event to the frontend, if one is connected and enabled
// (with in.mu held, so that events follow Inspector.enable's history).
func (in *Inspector) emitLocked(method string, params any) {
	if f := in.front; f != nil && f.enabled {
		f.event(method, params)
	}
}

func (in *Inspector) emit(method string, params any) {
	in.mu.Lock()
	in.emitLocked(method, params)
	in.mu.Unlock()
}

// frontend returns the connected frontend, if enabled.
func (in *Inspector) frontend() *Frontend {
	in.mu.Lock()
	defer in.mu.Unlock()
	if f := in.front; f != nil && f.enabled {
		return f
	}
	return nil
}

// ---------------------------------------------------------------------------
// Methods

type handler func(f *Frontend, r *request) (any, error)

var methods = map[string]handler{}

// decode decodes a request's parameters. Their names match the Go fields'
// whatever their case (objectId: ObjectID).
func decode[T any](r *request) (T, error) {
	var p T
	if len(r.Params) > 0 && string(r.Params) != "null" {
		if err := json.Unmarshal(r.Params, &p, wire.Decode); err != nil {
			return p, fmt.Errorf("invalid parameters: %v", err)
		}
	}
	return p, nil
}

// onPage runs fn on the page's event loop with its document.
func (in *Inspector) onPage(fn func(c *browser.Context) error) error {
	var err error
	ran := false
	if e := in.page.Do(func(c *browser.Context) {
		if c == nil {
			err = errors.New("the page has no document")
			return
		}
		ran = true
		err = fn(c)
	}); e != nil {
		return errors.New("the page is closed")
	}
	if !ran && err == nil {
		err = errors.New("the page has no document")
	}
	return err
}

// workerPatience is how long the frontend waits for a worker's event loop: a
// worker may run without an end, or wait for another one.
const workerPatience = time.Second

// onLoop runs fn on the event loop of the object: the page's, or that of the
// worker it is from.
func (o *objRef) onLoop(in *Inspector, fn func() error) error {
	var taken atomic.Bool // by the loop, or by who gave up
	done := make(chan error, 1)
	go func() {
		err := errGone
		_ = o.ctx.Page().Do(func(*browser.Context) {
			if taken.CompareAndSwap(false, true) && !o.ctx.Disposed() {
				err = fn()
			}
		})
		done <- err
	}()
	if o.ctx.Page() != in.page {
		select {
		case err := <-done:
			return err
		case <-time.After(workerPatience):
			if taken.CompareAndSwap(false, true) {
				return errors.New("the worker is busy")
			}
		}
	}
	return <-done
}

func init() {
	methods["Inspector.enable"] = func(f *Frontend, r *request) (any, error) {
		in := f.in
		var url, title string
		_ = in.page.Do(func(c *browser.Context) {
			if c != nil {
				url, title = c.URL().String(), c.Title()
			}
		})
		in.mu.Lock()
		defer in.mu.Unlock()
		f.enabled = true
		if e := in.inspect; e != nil {
			// (after the reply, as DOM.getDocument reveals its pending node)
			in.inspect = nil
			go func() {
				_ = in.page.Do(func(*browser.Context) {
					if !e.c.Disposed() {
						f.dom.selected, f.dom.selCtx = e.n, e.c
						_, _ = f.dom.reveal(e.c, e.n, true)
					}
				})
			}()
		}
		msgs := make([]*consoleMessage, len(in.msgs))
		copy(msgs, in.msgs)
		reqs := make([]*netRequest, len(in.reqs))
		for i, q := range in.reqs {
			reqs[i] = q.snapshot()
		}
		return map[string]any{
			"url": url, "title": title,
			"console": msgs, "network": reqs,
			"preserveConsole": in.preserveConsole, "preserveNetwork": in.preserveNetwork,
			"navigationStart": ms(in.navStart), "lifecycle": in.lifecycle,
			"inspecting": in.inspecting,
		}, nil
	}
	methods["Page.reload"] = func(f *Frontend, r *request) (any, error) {
		f.in.page.Reload(func(string, error) {})
		return nil, nil
	}
}

// ms is a time in milliseconds since the Unix epoch, as JavaScript's.
func ms(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.UnixNano()) / 1e6
}

// ---------------------------------------------------------------------------
// Page events

// onEvent records a page event. It runs on the page's event loop, one of its
// workers' or a network goroutine, and must not block or call Page.Do.
func (in *Inspector) onEvent(ev browser.Event) {
	switch e := ev.(type) {
	case browser.ContextCreatedEvent:
		in.contextCreated(e.Context)
	case browser.ContextDestroyedEvent:
		in.contextDestroyed(e.Context)
	case browser.NavigationStartedEvent:
		in.navigationStarted(e)
	case browser.NavigatedEvent:
		in.navigated(e)
	case browser.LifecycleEvent:
		in.lifecycleEvent(e)
	case browser.ConsoleEvent:
		in.consoleEvent(e)
	case browser.ExceptionEvent:
		in.exceptionEvent(e)
	case browser.RequestEvent:
		in.requestEvent(e)
	case browser.ResponseEvent:
		in.responseEvent(e)
	case browser.RequestFinishedEvent:
		in.requestFinished(e)
	}
}

// pristine are built-ins of a document as they were before its scripts
// ran, for the inspector to call.
type pristine struct {
	funcToString, then js.Value
}

func (in *Inspector) contextCreated(c *browser.Context) {
	p := &pristine{}
	if v, err := c.Evaluate(`[Function.prototype.toString, Promise.prototype.then]`); err == nil {
		if o := v.Object(); o != nil {
			p.funcToString, _ = o.GetIndex(0)
			p.then, _ = o.GetIndex(1)
		}
	}
	in.mu.Lock()
	in.pristine[c] = p
	in.mu.Unlock()
	if f := in.frontend(); f != nil {
		f.dom.contextCreated(c)
	}
}

func (in *Inspector) contextDestroyed(c *browser.Context) {
	in.mu.Lock()
	delete(in.pristine, c)
	for id, o := range in.objects {
		if o.ctx == c {
			delete(in.objects, id)
		}
	}
	in.mu.Unlock()
	if c.Page() != in.page {
		return // a worker's
	}
	if f := in.frontend(); f != nil {
		f.dom.contextDestroyed(c)
	}
}

func (in *Inspector) pristineOf(c *browser.Context) *pristine {
	in.mu.Lock()
	defer in.mu.Unlock()
	if p := in.pristine[c]; p != nil {
		return p
	}
	return &pristine{}
}

func (in *Inspector) navigationStarted(e browser.NavigationStartedEvent) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.navStart = time.Now()
	in.lifecycle = map[string]float64{}
	if !in.preserveNetwork {
		in.reqs = nil
		in.reqByID = map[string]*netRequest{}
		in.bodyBytes = 0
	}
	in.emitLocked("Page.navigationStarted", map[string]any{"url": e.URL, "time": ms(in.navStart)})
}

func (in *Inspector) navigated(e browser.NavigatedEvent) {
	if e.SameDocument {
		in.emit("Page.navigatedWithinDocument", map[string]any{"url": e.URL})
		return
	}
	if f := in.frontend(); f != nil {
		f.dom.documentChanged()
		if in.opts.Highlight != nil {
			in.opts.Highlight(nil) // (of the document gone)
		}
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.preserveConsole {
		in.addMessageLocked(&consoleMessage{Source: "navigation", Level: "info", Type: "log", Text: "Navigated to " + e.URL})
	} else {
		in.clearMessagesLocked()
	}
	in.lastEval = js.Undefined
	in.emitLocked("Page.navigated", map[string]any{"url": e.URL, "status": e.Status})
}

func (in *Inspector) lifecycleEvent(e browser.LifecycleEvent) {
	switch e.Name {
	case "DOMContentLoaded", "load":
	default:
		return
	}
	title := ""
	if c := in.page.LoopContext(); c != nil {
		title = c.Title()
	}
	now := ms(time.Now())
	in.mu.Lock()
	in.lifecycle[e.Name] = now
	in.emitLocked("Page.lifecycle", map[string]any{"name": e.Name, "time": now, "title": title})
	in.mu.Unlock()
}

// truncate shortens s to n bytes at most (on a rune boundary), marking
// the cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := n
	for i > 0 && i < len(s) && s[i]&0xc0 == 0x80 {
		i--
	}
	return s[:i] + "…"
}

// lines splits s into lines, dropping a trailing empty one.
func lines(s string) []string {
	return strings.Split(strings.TrimRight(s, "\n"), "\n")
}
