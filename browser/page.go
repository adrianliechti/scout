package browser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/wasm"
)

// Page is a browser tab. All document and JavaScript state is owned by the
// page's event loop goroutine; other goroutines interact through Do and the
// higher-level helpers built on it.
type Page struct {
	ID               string
	BrowserContextID string

	gl      glAgent                    // its WebGL contexts
	sharing *sharing                   // the message being cloned (shared_memory.go)
	cookies atomic.Pointer[cookieSite] // its document's (samesite.go), for other goroutines

	nextNavTiming  *navTiming               // for the next document's context (perf_nav.go)
	nextController *swVersion               // the service worker of the next frame document (frames.go)
	wasmBuffers    []*wasmBuffer            // the realms' Memory buffers (wasm.go)
	wasm           *wasmAgent               // the realms' WebAssembly heap (wasm.go)
	wasmFuncs      js.ObjectMap[*wasm.Func] // the realms' exported functions

	find *finder // the user's search of the page (find.go; nil: none)

	mediaMu   sync.Mutex
	mediaHost MediaHost // plays the media (media_host.go)
	feeds     map[*mediaFeed]struct{}

	b   *Browser
	log interface {
		Debug(string, ...any)
		Warn(string, ...any)
	}

	tasks     taskQueue   // loop.go
	first     chan func() // DoFirst's tasks, which go before those in tasks
	lifetime  context.Context
	endLife   context.CancelFunc
	closed    <-chan struct{}
	closeOnce sync.Once
	crashed   atomic.Bool
	// painted: a Renderer or Compositor paints the page, so the images its
	// documents show are fetched (image_loader.go), and the speculative
	// parser fetches those it finds ahead (speculate.go)
	painted atomic.Bool
	// bypassCSP is SetBypassCSP's, requestFilter SetRequestFilter's
	bypassCSP     atomic.Bool
	sandbox       atomic.Uint32 // SetSandbox's flags
	requestFilter atomic.Pointer[func(RequestInfo) error]
	onFrame       atomic.Pointer[func()] // OnFrame

	subsMu sync.Mutex
	subs   map[int]func(Event)
	subSeq int

	// Everything below is owned by the loop goroutine.
	writeClipboard func(ClipboardItem) error // of the window showing this page
	passkeys       PasskeyProvider           // of the window showing this page
	ctx            *Context
	js             scriptSwitch // SetScriptsEnabled (scripting.go)
	pendingNav     *navRequest
	fetching       *documentFetch          // a top-level navigation waiting on the network
	docs           []*Context              // runNext's
	laneRan        [numLanes]time.Duration // the loop's time since both lanes have work
	idlePeriods    int                     // how many idle periods began, and the end of the last (idle.go)
	idleEnd        time.Time
	later          []queuedTask // tasks that wait for the page to be parsed (loop.go)
	laterRan       time.Time    // when the last of them ran
	firstNext      time.Time    // until then the page's queued tasks go before DoFirst's (firstShare)
	resumeScripts  func()       // the rest of a script batch that yielded to DoFirst
	discreteInput  bool         // a trusted click, key or button transition in the current priority task
	unseen         bool         // the current priority task is a frame that shows nothing new (unseenTurn)
	busy           bool         // the event loop has not waited since the last priority task (busyShare)
	scrollShift    float64      // see Context.ScrollShift
	userScrolled   time.Time    // when the window last scrolled a viewport (scrollShare)
	fx             *pageFrames  // browsing contexts (frames.go)
	requests       *documentRequests
	loaded         bool
	idleGen        int
	loaderID       string
	hist           sessionHistory                          // top-level session history (navigation.go)
	historySeq     uint64                                  // last step assigned to a session history entry
	frameHist      map[*frame]*sessionHistory              // child frames' and popups' (navigation.go)
	scrolls        map[*Context]*scrollState               // viewport scroll positions (scroll.go)
	loads          map[*Context]map[int]context.CancelFunc // fetches window.stop() aborts (navigation.go)
	loadSeq        int
	sessionStorage map[string]*storageArea
	of             *atomic.Pointer[Page] // the tab whose worker this page runs (worker_page.go)
	worker         *workerState          // the worker that runs here
	clients        workerClients         // the Worker objects of the page's realms
	timer          *time.Timer
	rt             *js.Runtime // JavaScript agent shared by the page's realms (jsruntime.go)
	// observerRegs are the mutation observers of the nodes of every document
	// (mutation_observer.go), pendingObservers those to be called.
	observerRegs     nodeMap[[]*observerReg]
	pendingObservers []*mutationObserver
	observerSeq      int
	// hidden is whether the page is hidden (SetVisible, rendering.go),
	// hiddenGen counts its changes; throttled: its timers are.
	filesTest      *filesTest // platformfiles.go
	hidden         atomic.Bool
	hiddenGen      int
	throttled      bool
	effects        []*Context              // with style sheets that declare animations or transitions (checkLayouts)
	interceptDrags bool                    // drags are reported, not run (dnd.go)
	liveFrame      bool                    // the frame being painted shows the caret
	paintingFrames bool                    // child frames show at their size now (frameViewport)
	frameCost      float64                 // ms of processor time a frame that changes takes, lately (cssUnseen)
	observing      []*Context              // the contexts with observers of their layout (observe.go)
	focusing       []*Context              // the contexts whose focus is on an element (observe.go)
	jsDepth        int                     // nesting of Context.guard across the page's realms
	turn           uint64                  // tasks and script entries run: animations sample one time per turn (css_anim.go)
	wrappers       nodeMap[nodeWrapper]    // node wrappers of every realm (jsruntime.go)
	fragments      nodeMap[bool]           // DocumentNodes that are fragments, for every realm
	globals        map[*js.Object]*Context // realms' global objects (jsruntime.go)
	proxyFrames    js.ObjectMap[*frame]    // WindowProxy objects of every realm
	classOwner     map[*js.Class]*Context  // the realm of each host class

	viewportW, viewportH int
	prefersDark          bool
	popups               bool       // form controls have popups (ShowPopups)
	popup                *popup     // the one it shows
	popupClosed          *html.Node // the control whose popup the current press closed
	lastLogin            lastLogin  // filled in (login.go)
	nextPopup            int
	keyScrolled          bool           // a key scrolled the viewport (KeyScrolled)
	scrollGoal           *[2]float64    // where the window still scrolls to for a key (SetScrollGoal)
	deviceScale          float64        // screenshots' device scale factor (0: 1)
	timeZone             *time.Location // emulated time zone (nil: Options.TimeZone)
	dialogMu             sync.Mutex
	dialogAccepts        bool
	dialogText           string

	cfgMu        sync.Mutex
	window       Window  // see SetWindow (written on the event loop)
	prof         Profile // the profile of profFrom, once profKnown
	profFrom     profileFrom
	profKnown    bool
	hintDoc      hintDocument // see client_hints.go
	initScripts  []InitScript
	initSeq      int
	bindings     []Binding
	worldNames   []string // isolated worlds of every new document (AddWorld)
	extraHeaders http.Header
	userAgent    string
}

// InitScript is evaluated in every new document before its own scripts.
type InitScript struct {
	ID     string
	Source string
	World  string // the isolated world to run it in; "" for the main world
}

// Binding is a function that automation clients add to new documents
// (Runtime.addBinding): calling it emits BindingCalledEvent.
type Binding struct {
	Name  string
	World string // "" for the main world
}

type navRequest struct {
	url         *url.URL
	method      string
	body        []byte
	contentType string
	origin      string // the submitting document's origin for a POST
	referrer    navigationReferrer
	noopener    bool             // a new window it opens has no opener (rel, target=_blank)
	blob        *blobEntry       // resolved before queuing a blob: navigation
	content     *fetchedDocument // literal document (about:blank, srcdoc, SetContent, SetPDF)
	replace     bool
	histIndex   int // >=0 when navigating through history
	onCommit    func(loaderID string, err error)

	// Session history and Navigation API details (navigation.go).
	push          bool             // history handling "push" asked for explicitly
	reload        bool             // a reload of the current entry
	histEntry     *historyEntry    // the entry a traversal goes to
	initialBlank  bool             // the page's initial about:blank document
	browserUI     bool             // started by the user agent (no navigate event)
	userActivated bool             // its initiator had transient activation (Sec-Fetch-User)
	downloadName  *string          // HTML download attribute
	download      *downloadRequest // snapshot for the fetch
	emptyFragment bool             // the URL ends with an empty fragment ("#")
	initiator     *Context         // the document that started the navigation
	initiatorURL  *url.URL         // its URL when the fetch starts (Sec-Fetch-Site)
	askedBy       string           // the origin that asked for it, "" for the user (samesite.go)
	sandbox       sandboxFlags     // of a window that opens in the page (Page.OpenHere)
	cookies       cookieSite       // which cookies it has
	nested        bool             // a child frame's navigation (Sec-Fetch-Dest: iframe)
	fromElement   bool             // a src or data attribute initiated the request (Resource Timing)
	frameDest     string           // a frame, object or embed element's navigation (Sec-Fetch-Dest)
	source        *html.Node       // the link or form submitter that started it
	formEntries   []formEntry      // a form submission's entries
	navState      js.Value         // navigation API state for the new entry
	navRealm      *Context         // realm of navState
	submitter     *Context         // the document that submits the form, whose policy says where forms go
	nav           *navLimits       // who limits it, when the fetch starts (security_policy.go)
}

// NewPage opens a new tab showing about:blank.
func (b *Browser) NewPage() *Page {
	return b.NewPageInContext("")
}

// NewPageInContext opens a new tab tagged with a browser context id.
func (b *Browser) NewPageInContext(browserContextID string) *Page {
	return b.newPage(browserContextID, true, "")
}

// newPage opens a page with a document; one not listed is not a tab
// (Pages): it hosts a service worker (serviceworker.go) or a popup.
func (b *Browser) newPage(browserContextID string, listed bool, content string) *Page {
	p := b.makePage()
	p.ID, p.BrowserContextID = strings.ToUpper(newID()[:32]), browserContextID
	if listed {
		b.mu.Lock()
		b.pages[p.ID] = p
		b.mu.Unlock()
	}
	go p.run()
	blank, _ := url.Parse("about:blank")
	done := make(chan struct{})
	p.post(func() {
		defer close(done)
		p.navigate(&navRequest{url: blank, content: literalHTML(content), histIndex: -1, initialBlank: true, browserUI: true})
	})
	select {
	case <-done:
	case <-p.closed:
	}
	return p
}

func (b *Browser) makePage() *Page {
	lifetime, endLife := context.WithCancel(context.Background())
	return &Page{
		b:              b,
		log:            b.log,
		tasks:          taskQueue{wake: make(chan struct{}, 1)},
		first:          make(chan func(), 16),
		lifetime:       lifetime,
		endLife:        endLife,
		closed:         lifetime.Done(),
		subs:           map[int]func(Event){},
		sessionStorage: map[string]*storageArea{},
		hist:           sessionHistory{idx: -1},
		dialogAccepts:  true,
		prefersDark:    b.opts.PrefersDark,
	}
}

// Browser returns the browser that owns this page.
func (p *Page) Browser() *Browser { return p.b }

// closeWait is how long Close waits for the page's loop, and then for its
// workers, to end.
const closeWait = 2 * time.Second

// Close stops the event loop and discards the page.
func (p *Page) Close() {
	p.closeOnce.Do(func() {
		done := make(chan struct{})
		p.post(func() {
			defer close(done)
			p.abortFetch()
			if p.ctx != nil {
				p.ctx.beforeUnload()
				p.ctx.dispose()
				p.emit(ContextDestroyedEvent{Context: p.ctx})
			}
			if ws := p.worker; ws != nil && ws.ctx != nil { // a service worker
				ws.ctx.dispose()
			}
		})
		select {
		case <-done:
		case <-time.After(closeWait):
		}
		p.stopWorkers(closeWait)
		p.finishClose()
	})
}

// finishClose also runs when the loop itself failed. Nothing may wait for
// it to run another task then, including Close. Only closeOnce calls this.
func (p *Page) finishClose() {
	if p.of == nil {
		p.b.mu.Lock()
		delete(p.b.pages, p.ID)
		p.b.mu.Unlock()
	}
	p.endLife()
	p.stopWorkers(0)
	p.group().dropPorts(func(c *Context) bool { return c.page == p })
	p.emit(PageClosedEvent{})
}

// guardLoop also covers work between tasks, such as timers, navigation
// and the rendering observers. A panic can leave the document inconsistent.
func (p *Page) guardLoop() {
	if v := recover(); v != nil {
		p.crashed.Store(true)
		p.b.log.Error("scout: page loop failed", "page", p.ID, "panic", v, "stack", string(debug.Stack()))
		// Never run unload handlers or enter the failed script runtime.
		// Socket, file and worker-client registrations otherwise outlive
		// the tab. A broken cleanup hook must not prevent later ones.
		for _, c := range p.globals {
			c.disposed = true
			if c.cancelFilePicker != nil {
				c.cancelFilePicker()
				c.cancelFilePicker = nil
			}
			for len(c.onDispose) > 0 {
				p.releaseAfterFailure(c)
			}
			c.dropWorkerClients()
		}
		p.closeOnce.Do(p.finishClose)
		if p.of != nil {
			p.worker.crashed()
		}
	}
	// A navigation can still be queued or already committing (past
	// p.fetching) when the loop fails. Release all its callers.
	q := &p.tasks
	q.mu.Lock()
	commits := q.commits
	q.commits = nil
	q.mu.Unlock()
	p.fetching = nil
	for req := range commits {
		p.completeNavigation(req, "", ErrPageClosed)
	}
}

func (p *Page) releaseAfterFailure(c *Context) {
	defer func() {
		if v := recover(); v != nil {
			p.b.log.Error("scout: page cleanup failed", "page", p.ID, "panic", v)
		}
	}()
	c.releaseResources()
}

// Done returns a channel that is closed when the page is closed.
func (p *Page) Done() <-chan struct{} { return p.closed }

// Crashed reports whether an internal failure stopped the page's event loop.
// A script exception or a normal close does not count as a crash.
func (p *Page) Crashed() bool { return p.crashed.Load() }

// Closed reports whether the page has been closed.
func (p *Page) Closed() bool {
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// Event loop

// ErrPageClosed is returned when a page is used after Close.
var ErrPageClosed = errors.New("page closed")

// Do runs fn on the page's event loop with the current document context and
// waits for it to return.
func (p *Page) Do(fn func(c *Context)) error {
	return p.do(func(task func()) { p.post(task) }, fn)
}

// DoInput runs a window input event at the next task boundary, in order
// with navigation commands. Unlike DoFirst, input never waits for the
// page's share of time following an expensive frame.
func (p *Page) DoInput(fn func(c *Context)) error {
	return p.do(p.postInput, fn)
}

// DoFirst is Do for what a user waits on, such as a window's frames and
// input. fn runs at a task boundary, between two tasks or two timers,
// ahead of the tasks that the page has queued (network responses, scripts
// and parsing), however many there are. Browsers render and take input
// between tasks in the same way. A busy page keeps a share of its event
// loop (firstShare), so fn can wait for the page's turn to end. DoFirst
// calls run in order. A DoFirst call runs after a Do call only if it
// starts after that Do returns.
func (p *Page) DoFirst(fn func(c *Context)) error {
	return p.do(func(task func()) {
		select {
		case p.first <- task:
		case <-p.closed:
		}
	}, fn)
}

// queueFirst is DoFirst for one who waits otherwise: it returns at once, and
// done is called on the event loop when fn has returned, with what it
// panicked with, if it did. When the page closes neither may be called.
func (p *Page) queueFirst(fn func(c *Context), done func(panicked any)) {
	task := func() {
		defer func() { done(recover()) }()
		fn(p.ctx)
	}
	select {
	case p.first <- task:
	default:
		go func() {
			select {
			case p.first <- task:
			case <-p.closed:
			}
		}()
	}
}

func (p *Page) do(queue func(task func()), fn func(c *Context)) error {
	done := make(chan struct{})
	var panicVal any
	task := func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				panicVal = r
			}
		}()
		fn(p.ctx)
	}
	queue(task)
	select {
	case <-done:
	case <-p.closed:
		return ErrPageClosed
	}
	if panicVal != nil {
		if ex, ok := panicVal.(*js.Exception); ok {
			return ex
		}
		if err, ok := panicVal.(error); ok {
			return err
		}
		return fmt.Errorf("%v", panicVal)
	}
	return nil
}

// firstShare and firstTurn limit DoFirst tasks when the page has queued
// tasks of its own. After a DoFirst task that took d, those tasks keep the
// event loop for firstShare×d, up to firstTurn, before the next DoFirst
// task can go ahead of them. A window's frames lay the page out again as
// it changes. They thus don't slow down a short burst of work, but one comes
// at least every firstTurn plus the task running (but see scrollShare), as
// Chrome's scheduler also puts a frame before all other tasks 100 ms after
// the last one. When the page has nothing queued, a DoFirst task runs at
// once. A page that stays busy, without a pause since the DoFirst task
// before, only has a turn of busyShare×d, for frames that follow closer.
const (
	firstShare = 6
	busyShare  = 2
	firstTurn  = 100 * time.Millisecond
)

// After a frame that showed nothing new in the viewport, such as one of a
// page that loads what is below it, the page's turn is up to unseenTurn:
// likely the next ones show nothing either, and the page is done sooner
// without them.
const unseenTurn = 250 * time.Millisecond

// While the user scrolls (the window scrolled a viewport in the last
// scrollingFor), the page's turn is scrollShare×d, up to scrollTurn: the
// window needs a frame at every refresh of the display for the tiles that
// come into view, which a turn of firstShare×d would hold back. Chrome's
// scheduler likewise gives rendering priority over the page's timers and
// loading during a scroll. So it is while the window still waits for the
// page's initial content.
const (
	scrollShare  = 1
	scrollTurn   = 16 * time.Millisecond
	scrollingFor = 250 * time.Millisecond
)

// runFirst runs the DoFirst tasks that are waiting, at a task boundary,
// unless it is the page's turn (firstShare). It runs only the tasks that
// were queued when it started.
func (p *Page) runFirst() {
	for n := len(p.first); n > 0 && !time.Now().Before(p.firstNext); n-- {
		select {
		case fn := <-p.first:
			p.runFirstTask(fn)
		default:
			return
		}
	}
}

// runFirstTask runs a DoFirst task and starts the page's turn after it.
func (p *Page) runFirstTask(fn func()) {
	start := time.Now()
	p.discreteInput, p.unseen = false, false
	p.runTask(fn)
	end := time.Now()
	// A key or button can spend its whole task running page script. Give the
	// window a chance to show the result at the next task boundary
	// before charging the usual share for that frame.
	if p.discreteInput {
		p.firstNext = end
		return
	}
	share, turn := time.Duration(firstShare), firstTurn
	switch {
	case p.unseen:
		turn = unseenTurn
	case p.busy:
		share = busyShare
	}
	p.busy = true
	awaited := p.ctx != nil && !p.ctx.disposed && p.ctx.awaitingPaint()
	if awaited || end.Sub(p.userScrolled) < scrollingFor {
		share, turn = scrollShare, scrollTurn
	}
	p.firstNext = end.Add(min(share*end.Sub(start), turn))
}

func (p *Page) handlePendingNav() {
	for p.pendingNav != nil {
		req := p.pendingNav
		p.pendingNav = nil
		p.navigate(req)
	}
}

// requestNavigation schedules a navigation from within the event loop. It
// runs after the current task, like a browser's navigation task.
func (p *Page) requestNavigation(req *navRequest) {
	if req.histIndex == 0 && req.content == nil && req.histEntry == nil {
		req.histIndex = -1
	}
	req.bindBlob(p.b, p.ctx, p.ctx)
	// javascript: URLs, fragment navigations (which complete synchronously)
	// and the navigate event (navigation.go).
	if c := p.ctx; c != nil && !c.disposed && !c.beginNavigation(req, req.initiator) {
		return
	}
	p.pendingNav = req
}

// ---------------------------------------------------------------------------
// Events

// Subscribe registers fn for page events. fn is called synchronously from the
// event loop or from network goroutines and must not block or call back into
// the page synchronously.
func (p *Page) Subscribe(fn func(Event)) (unsubscribe func()) {
	p.subsMu.Lock()
	p.subSeq++
	id := p.subSeq
	p.subs[id] = fn
	p.subsMu.Unlock()
	return func() {
		p.subsMu.Lock()
		delete(p.subs, id)
		p.subsMu.Unlock()
	}
}

func (p *Page) emit(ev Event) {
	var local [8]func(Event)
	p.subsMu.Lock()
	fns := local[:0]
	for _, fn := range p.subs {
		fns = append(fns, fn)
	}
	p.subsMu.Unlock()
	for _, fn := range fns {
		p.deliver(fn, ev)
	}
	if p.of != nil { // a worker is part of its tab
		switch ev.(type) {
		case PageClosedEvent, ContextDestroyedEvent: // (Page.run has it)
		default:
			if tab := p.tab(); !tab.Closed() {
				tab.emit(ev)
			}
		}
	}
}

// Network workers and the closing page also notify subscribers. A broken
// observer must not prevent other subscribers from seeing the event.
func (p *Page) deliver(fn func(Event), ev Event) {
	defer func() {
		if v := recover(); v != nil {
			p.b.log.Error("scout: page observer failed", "page", p.ID, "panic", v, "stack", string(debug.Stack()))
		}
	}()
	fn(ev)
}

// ---------------------------------------------------------------------------
// Configuration used by automation clients

// AddInitScript registers a script that runs at the start of every new document.
func (p *Page) AddInitScript(source string) string { return p.AddWorldInitScript("", source) }

// AddWorldInitScript registers a script that runs at the start of every
// new document in its isolated world named world, which the document gets
// for it ("" is the main world).
func (p *Page) AddWorldInitScript(world, source string) string {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	p.initSeq++
	id := fmt.Sprint(p.initSeq)
	p.initScripts = append(p.initScripts, InitScript{ID: id, Source: source, World: world})
	return id
}

// RemoveInitScript unregisters a script added with AddInitScript.
func (p *Page) RemoveInitScript(id string) {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	for i, s := range p.initScripts {
		if s.ID == id {
			p.initScripts = append(p.initScripts[:i], p.initScripts[i+1:]...)
			return
		}
	}
}

// AddBinding installs a global function name(payload) in every document of
// the page; calls are reported as BindingCalledEvent.
func (p *Page) AddBinding(name string) { p.AddWorldBinding("", name) }

// AddWorldBinding installs a binding in the isolated worlds named world of
// the page's documents, existing and new ("" is the main world).
func (p *Page) AddWorldBinding(world, name string) {
	p.cfgMu.Lock()
	for _, b := range p.bindings {
		if b == (Binding{Name: name, World: world}) {
			p.cfgMu.Unlock()
			return
		}
	}
	p.bindings = append(p.bindings, Binding{Name: name, World: world})
	p.cfgMu.Unlock()
	p.post(func() {
		if p.ctx == nil {
			return
		}
		for _, c := range p.ctx.allWorlds() {
			if c.worldName == world {
				c.installBinding(name)
			}
		}
	})
}

// AddWorld gives every new document of the page an isolated world named
// name, as soon as the document is created.
func (p *Page) AddWorld(name string) {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	for _, w := range p.worldNames {
		if w == name {
			return
		}
	}
	p.worldNames = append(p.worldNames, name)
}

// configuredWorlds lists the isolated worlds a new document gets: those
// asked for with AddWorld, and those with new-document scripts.
func (p *Page) configuredWorlds() []string {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	seen := map[string]bool{"": true}
	var out []string
	add := func(w string) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	for _, w := range p.worldNames {
		add(w)
	}
	for _, s := range p.initScripts {
		add(s.World)
	}
	return out
}

// SetExtraHeaders sets headers sent with every request of the page.
func (p *Page) SetExtraHeaders(h http.Header) {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	p.extraHeaders = h
}

// SetUserAgent overrides the user agent for this page.
func (p *Page) SetUserAgent(ua string) {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	p.userAgent = ua
}

func (p *Page) userAgentProducts() string {
	p = p.tab()
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	if p.userAgent != "" {
		return userAgentProducts(p.userAgent)
	}
	return userAgentProducts(p.b.opts.UserAgent)
}

func (p *Page) config() ([]InitScript, []Binding, http.Header) {
	p = p.tab()
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	return append([]InitScript(nil), p.initScripts...), append([]Binding(nil), p.bindings...), p.extraHeaders.Clone()
}

// ---------------------------------------------------------------------------
// Public navigation API

// Navigate loads rawURL and waits for the load event or ctx's end.
// It returns ErrDownload if Options.Download takes over the response, or
// an error wrapping context.Canceled if the server returns no document.
func (p *Page) Navigate(ctx context.Context, rawURL string) error {
	u, err := p.resolveURL(rawURL)
	if err != nil {
		return err
	}
	return p.navigateAndWait(ctx, &navRequest{url: u, method: http.MethodGet, histIndex: -1, browserUI: true})
}

// SetContent replaces the document with the given HTML and waits for load.
func (p *Page) SetContent(ctx context.Context, htmlSrc string) error {
	return p.setContent(ctx, literalHTML(htmlSrc))
}

func literalHTML(src string) *fetchedDocument {
	return &fetchedDocument{body: []byte(src), contentType: "text/html"}
}

func (p *Page) setContent(ctx context.Context, doc *fetchedDocument) error {
	cur := p.URL()
	u, _ := url.Parse(cur)
	if u == nil {
		u, _ = url.Parse("about:blank")
	}
	return p.navigateAndWait(ctx, &navRequest{url: u, content: doc, histIndex: -1, replace: true, browserUI: true})
}

func (p *Page) navigateAndWait(ctx context.Context, req *navRequest) error {
	// Ignore loads before our commit. Afterwards the next top-level
	// load may be for the document that replaced ours (a script did
	// location.replace during parsing). Both callbacks run on the loop.
	done := make(chan error, 1)
	waiting := false
	unsub := p.Subscribe(func(ev Event) {
		if le, ok := ev.(LifecycleEvent); ok && le.Name == "load" && waiting {
			waiting = false
			done <- nil
		}
	})
	defer unsub()
	req.onCommit = func(_ string, err error) {
		if err != nil || p.loaded { // also a fragment in a loaded document
			done <- err
			return
		}
		waiting = true
	}
	p.post(func() {
		if ctx.Err() == nil {
			p.navigate(req)
		}
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		p.post(func() {
			if p.fetching != nil && p.fetching.req == req {
				p.abortFetch()
			}
		})
		return ctx.Err()
	case <-p.closed:
		return ErrPageClosed
	}
}

// StartNavigation begins loading rawURL. onCommit is called (from the event
// loop) once the response has been received and the new document created, or
// with an error.
func (p *Page) StartNavigation(rawURL string, referrer string, onCommit func(loaderID string, err error)) {
	p.StartNavigationFrom("", rawURL, referrer, onCommit)
}

// StartNavigationFrom is StartNavigation on behalf of a page of an origin
// (WindowOpenEvent.Origin, Context.Origin), whose link opens here say, and
// not of the user ("" is the user): another site's cookies that are only
// for its own pages' requests (SameSite) stay out of it.
func (p *Page) StartNavigationFrom(origin, rawURL, referrer string, onCommit func(loaderID string, err error)) {
	p.startNavigation(rawURL, referrer, &navRequest{askedBy: origin, onCommit: onCommit})
}

// startNavigation starts req, a navigation to rawURL by the user agent.
func (p *Page) startNavigation(rawURL, referrer string, req *navRequest) {
	u, err := p.resolveURL(rawURL)
	if err != nil {
		if req.onCommit != nil {
			req.onCommit("", err)
		}
		return
	}
	req.url, req.method, req.histIndex, req.browserUI = u, http.MethodGet, -1, true
	if referrer != "" {
		source, _ := url.Parse(referrer)
		req.referrer.source = referrerURL(source)
	}
	p.postNavigation(req)
}

// Reload reloads the current document.
func (p *Page) Reload(onCommit func(string, error)) {
	p.postNavigation(&navRequest{method: http.MethodGet, replace: true, reload: true, histIndex: -1, onCommit: onCommit, browserUI: true})
}

func (p *Page) postNavigation(req *navRequest) {
	q := &p.tasks
	q.mu.Lock()
	if p.Closed() {
		q.mu.Unlock()
		p.completeNavigation(req, "", ErrPageClosed)
		return
	}
	if req.onCommit != nil {
		if q.commits == nil {
			q.commits = make(map[*navRequest]struct{})
		}
		q.commits[req] = struct{}{}
	}
	q.pushInput(func() {
		if req.reload {
			req.url = p.currentURL()
		}
		p.navigate(req)
	})
	q.mu.Unlock()
	q.signal()
}

// GoHistory moves through session history by delta entries.
func (p *Page) GoHistory(delta int) {
	p.postInput(func() { p.historyGo(delta) })
}

// StopLoading stops the current navigation and document's loads. Queue
// it with StartNavigation so a Stop immediately after Enter cannot run
// ahead of the navigation it is meant to stop.
func (p *Page) StopLoading() {
	p.postInput(func() {
		if c := p.ctx; c != nil {
			c.stopLoading()
		}
	})
}

// HistoryEntries returns the URLs in session history and the current index.
func (p *Page) HistoryEntries() (urls []string, current int) {
	_ = p.Do(func(*Context) { urls, current = p.historyEntries() })
	return
}

func (p *Page) historyEntries() (urls []string, current int) {
	if c := p.ctx; c != nil && !c.disposed {
		steps, idx := browserSteps(c.jointSteps())
		for _, step := range steps {
			urls = append(urls, step.top.href())
		}
		return urls, idx
	}
	for _, e := range p.hist.entries {
		urls = append(urls, e.href())
	}
	return urls, p.hist.idx
}

func (p *Page) resolveURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" {
		// Bare host such as "example.com/path".
		u, err = url.Parse("https://" + raw)
		if err != nil {
			return nil, err
		}
	}
	return u, nil
}

// URL returns the current document URL.
func (p *Page) URL() string {
	var s string
	if err := p.Do(func(c *Context) {
		if c != nil {
			s = c.url.String()
		}
	}); err != nil {
		return ""
	}
	return s
}

// Title returns the document title.
func (p *Page) Title() string {
	var s string
	_ = p.Do(func(c *Context) {
		if c != nil {
			s = c.documentTitle()
		}
	})
	return s
}

// HTML serializes the current document.
func (p *Page) HTML() string {
	var s string
	_ = p.Do(func(c *Context) {
		if c != nil {
			s = renderDocument(c.Document())
		}
	})
	return s
}

// WaitIdle waits until the document has loaded and the network has been idle
// for quiet, or until ctx ends.
func (p *Page) WaitIdle(ctx context.Context, quiet time.Duration) error {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var idleSince time.Time
	for {
		var loaded bool
		var inflight int
		var pendingTimer time.Duration = -1
		if err := p.Do(func(c *Context) {
			loaded = p.loaded && !p.navigating()
			inflight = p.requests.inflight
			if c != nil {
				if d, ok := c.nextBusyTimer(); ok {
					pendingTimer = d
				}
			}
		}); err != nil {
			return err
		}
		busy := !loaded || inflight > 0 || (pendingTimer >= 0 && pendingTimer < quiet)
		if busy {
			idleSince = time.Time{}
		} else if idleSince.IsZero() {
			idleSince = time.Now()
		} else if time.Since(idleSince) >= quiet {
			return nil
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return ctx.Err()
		case <-p.closed:
			return ErrPageClosed
		}
	}
}

// ---------------------------------------------------------------------------
// Navigation (event loop only)

func (p *Page) currentURL() *url.URL {
	if p.ctx != nil {
		u := *p.ctx.url
		return &u
	}
	u, _ := url.Parse("about:blank")
	return u
}

// documentFetch is owned by the event loop. A response may commit only
// while its fetch is still current. The old document remains usable
// while the network is busy, including for the Stop and Back commands.
type documentFetch struct {
	links    *responseLinks // belongs to the incoming document until commit
	req      *navRequest
	loaderID string
	top      Frame
	cancel   context.CancelFunc
	delaying *Context // wait to fire the old document's load event
}

func (p *Page) navigating() bool { return p.pendingNav != nil || p.fetching != nil }

func (p *Page) completeNavigation(req *navRequest, loader string, err error) {
	if fn := req.onCommit; fn != nil {
		req.onCommit = nil
		p.tasks.mu.Lock()
		delete(p.tasks.commits, req)
		p.tasks.mu.Unlock()
		defer p.b.recoverLoad("navigation callback", nil)
		fn(loader, err)
	}
}

// The old document can finish loading when the new one failed to
// replace it (a download, cancellation or failure).
func (p *Page) resumeDocument(f *documentFetch) {
	f.links.discard()
	if f.delaying != nil {
		f.delaying.undelayLoad()
	}
	p.checkNetworkIdle()
}

func (p *Page) abortFetch() {
	if f := p.fetching; f != nil {
		p.fetching = nil
		f.cancel()
		p.resumeDocument(f)
		if !f.top.IsZero() {
			p.emit(FrameEvent{Kind: FrameAborted, Frame: f.top, URL: f.req.url.String(), LoaderID: f.loaderID})
		}
		p.completeNavigation(f.req, "", context.Canceled)
	}
}

func (p *Page) navigate(req *navRequest) {
	p.abortFetch()
	u := req.url
	maker := req.initiator // the document that makes the navigation
	if maker == nil && req.nav != nil {
		maker = req.nav.initiator
	}
	if u.Scheme == "javascript" {
		if p.ctx != nil {
			src, _ := url.PathUnescape(strings.TrimPrefix(u.String(), "javascript:"))
			if p.ctx.javascriptURLAllowed(src, maker) {
				p.ctx.runScriptSource(src, "javascript:")
			}
		}
		p.completeNavigation(req, p.loaderID, nil)
		return
	}
	if req.browserUI {
		req.bindBlob(p.b, p.ctx, maker)
	}
	// Same-document fragment navigation.
	if req.content == nil && req.histEntry == nil && req.histIndex < 0 && !req.reload && p.ctx != nil && !p.ctx.disposed &&
		(req.sandbox == 0 || req.sandbox == p.ctx.openedWith) && // (else it is another document)
		req.downloadName == nil && req.method != http.MethodPost && (u.Fragment != "" || req.emptyFragment) && sameDocumentURL(p.ctx.url, u) {
		p.ctx.navigateFragment(req)
		p.completeNavigation(req, p.loaderID, nil)
		return
	}

	if p.ctx != nil {
		p.ctx.stopPrefetch()
	}
	loaderID := newLoaderID()
	p.emit(NavigationStartedEvent{URL: u.String(), LoaderID: loaderID})
	top := Frame{p.pf().top}
	if !top.IsZero() {
		p.emit(FrameEvent{Kind: FrameNavigating, Frame: top, URL: u.String(), LoaderID: loaderID})
	}

	var res *fetchedDocument
	var err error
	if req.content != nil {
		res = req.content
		res.url = u
		if maker != nil {
			res.from = maker.policy()
		}
	} else {
		if req.initiator != nil {
			req.initiatorURL = req.initiator.siteURL()
			_, req.userActivated = req.initiator.activationState()
		}
		req.nav = &navLimits{submitter: req.submitter, initiator: maker}
		req.asked(req.initiator, nil, p.ctx)
		if p.sandboxFor(req)&sandboxDownloads == 0 { // (a popup has no initiator here)
			req.download = req.downloadPolicy(p.b, req.initiator)
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			ctx, cancel := context.WithCancel(p.lifetime)
			f := &documentFetch{req: req, loaderID: loaderID, top: top, cancel: cancel}
			p.fetching = f
			if p.ctx != nil && p.ctx.delayLoad() {
				f.delaying = p.ctx
			}
			p.idleGen++
			go func() {
				defer cancel()
				res, err := p.fetchDocument(ctx, req, loaderID)
				p.post(func() {
					if p.fetching != f {
						res.closePDF()
						return // stopped or superseded
					}
					p.fetching = nil
					if err != nil {
						p.resumeDocument(f)
					} else if f.links != res.links || res.controller != nil || res.contentType != "text/html" ||
						f.links != nil && f.links.provisional != nil && f.links.provisional.sandbox != p.sandboxFor(req)|cspSandbox(f.links.provisional.policy().csp) {
						f.links.discard()
					}
					p.finishNavigation(req, maker, loaderID, top, res, err)
				})
			}()
			return
		}
		res, err = p.fetchDocument(p.lifetime, req, loaderID)
	}
	p.finishNavigation(req, maker, loaderID, top, res, err)
}

// Apply the same restrictions before the first speculative fetch and
// when committing a document that did not preload anything.
func (c *Context) setNavigationPolicy(req *navRequest, policy *responsePolicy, from *securityPolicy) {
	p := c.page
	c.openedWith = p.openedWith(req)
	c.sandbox = p.sandboxFor(req)
	c.setPolicy(policy, from, nil) // security_policy.go
	if c.sandboxed(sandboxOrigin) {
		c.fx().origin, c.fx().originKey = "null", ""
	}
	if c.sandboxed(sandboxScripts) {
		c.scripting = false
	}
}

func (p *Page) finishNavigation(req *navRequest, maker *Context, loaderID string, top Frame, res *fetchedDocument, err error) {
	u := req.url
	if download := errors.Is(err, ErrDownload); download || errors.Is(err, errNoDocument) {
		if download {
			if req.userActivated && req.initiator != nil {
				req.initiator.consumeActivation()
			}
			p.emit(NavigationDownloadEvent{URL: u.String(), LoaderID: loaderID})
		}
		if !top.IsZero() {
			p.emit(FrameEvent{Kind: FrameAborted, Frame: top, URL: u.String(), LoaderID: loaderID})
		}
		p.completeNavigation(req, "", err)
		return
	}
	if err != nil {
		p.log.Warn("navigation failed", "url", u.String(), "err", err)
		p.emit(NavigationFailedEvent{URL: u.String(), LoaderID: loaderID, Err: err, Sandbox: Sandbox{p.openedWith(req)}})
		if !top.IsZero() {
			p.emit(FrameEvent{Kind: FrameFailed, Frame: top, URL: u.String(), LoaderID: loaderID, Err: err})
		}
		p.completeNavigation(req, "", err)
		return
	}

	if inheritsPolicy(res.url) {
		res.from = req.makerPolicy(maker, nil, p.ctx)
	}

	// Commit: discard the old document. A reload keeps its scroll
	// position unless the page opted out or the request redirected.
	var reloadScroll *[2]float64
	if old := p.ctx; old != nil {
		if req.reload && old.scrollRestoration == "auto" && old.url.String() == res.url.String() {
			x, y := old.windowScroll()
			if x != 0 || y != 0 || old.url.Fragment != "" {
				reloadScroll = &[2]float64{x, y}
			}
		}
		old.beforeUnload()
		old.dispose()
		p.emit(ContextDestroyedEvent{Context: old})
	}
	p.loaderID = loaderID
	p.loaded = false
	p.idleGen++
	p.nextNavTiming = res.timing
	p.setHintDocument(res.url, res.permissions)
	var c *Context
	if links := res.links; links != nil && links.provisional != nil {
		c, links.provisional = links.provisional, nil
		p.requests = &links.requests
		for _, v := range links.violations {
			c.queueViolation(v)
		}
		links.nodes, links.violations, res.links = nil, nil, nil
		c.source = res.body
		c.takeNavTiming(p)
	} else {
		p.requests = &documentRequests{page: p}
		c = newContext(p, res.url, res.body, res.contentType, loaderID)
		c.setNavigationPolicy(req, res.policy, res.from)
		c.swController = res.controller // serviceworker.go
	}
	if res.blob != nil {
		c.setDocumentBlob(res.blob)
	}
	if res.url.Scheme == "file" && req.content == nil && req.userNav() && req.initiatorURL == nil {
		c.openFileImages()
	}
	c.reloadScroll = reloadScroll
	if res.pdf != nil {
		c.showPDF(res.pdf)
	}
	if res.image != nil {
		c.showImage(res.image)
	}
	c.charset = res.encoding // encoding.go
	c.referrer = res.referrer
	c.unverifiedTLS = res.unverifiedTLS
	c.isolated = res.coop && res.coep && potentiallyTrustworthy(res.url) // window_surface.go
	c.isolatedGroup = c.isolated
	p.ctx = c
	c.swControllerSeen = res.controller
	p.attachTopContext(c)
	c.askedBy = req.askedBy
	if c.hintDoc != nil {
		// Early requests are already using this document's cookie site.
		c.joinStorage()
	} else {
		c.joinSite(nil, nil)
	}
	if c.swController != nil {
		c.swJoin()
	}
	p.cookies.Store(&c.cookies)
	c.loadType = p.hist.commitHistory(req, c, res.url) // navigation.go
	if c.loadType == "push" {
		// Includes the outgoing document's suspended frame histories.
		c.pruneOtherFrames()
	}
	p.emit(NavigatedEvent{URL: res.url.String(), LoaderID: loaderID, Context: c, Status: res.status, MimeType: res.contentType})
	p.emit(LifecycleEvent{Name: "init", LoaderID: loaderID})
	c.install()
	if c.loadType == "traverse" {
		c.historyState = c.restoreClassicState(p.hist.current())
	}
	p.emit(ContextCreatedEvent{Context: c})
	c.createConfiguredWorlds() // world.go
	p.emit(FrameEvent{Kind: FrameCommitted, Frame: Frame{p.pf().top}, URL: res.url.String(), LoaderID: loaderID, Context: c})
	c.showNotes(res.notes)
	p.completeNavigation(req, loaderID, nil)

	c.setRefresh(res.refresh)
	c.loadResponseLinks(res.links)
	c.load()
}

// onDocumentLoaded is called by the context after the load event.
func (p *Page) onDocumentLoaded(c *Context) {
	if c != p.ctx {
		return
	}
	p.loaded = true
	p.emit(LifecycleEvent{Name: "load", LoaderID: c.loaderID})
	c.startPrefetch()
	p.checkNetworkIdle()
}

// documentRequests counts the top document's requests, including those of
// its frames. A request can finish long after another document committed.
// Its completion must never make the new document appear idle.
type documentRequests struct {
	page     *Page
	inflight int
	of       *documentRequests // a worker's page: those of the tab's document
}

func (p *Page) requestStarted() *documentRequests {
	r := p.requests
	r.inflight++
	p.idleGen++
	if of := r.of; of != nil {
		of.page.post(func() {
			of.inflight++
			of.page.idleGen++
		})
	}
	return r
}

// top is the requests of the tab's document that r is part of.
func (r *documentRequests) top() *documentRequests {
	if r != nil && r.of != nil {
		return r.of
	}
	return r
}

// letGo gives up what the requests of a worker's page are part of: none of
// them keeps the document busy any more.
func (r *documentRequests) letGo() {
	of, n := r.of, r.inflight
	if of == nil {
		return
	}
	r.of = nil
	of.page.post(func() {
		for range n {
			of.finished()
		}
	})
}

func (r *documentRequests) finished() {
	r.inflight--
	if r.of != nil {
		r.of.page.post(r.of.finished)
		return
	}
	if r.inflight == 0 && r.page.requests == r {
		r.page.checkNetworkIdle()
	}
}

func (p *Page) checkNetworkIdle() {
	if !p.loaded || p.navigating() || p.ctx == nil || p.ctx.idleEmitted || p.requests.inflight > 0 {
		return
	}
	p.idleGen++
	gen := p.idleGen
	loaderID := p.ctx.loaderID // not the context: the timer must not keep it
	time.AfterFunc(500*time.Millisecond, func() {
		p.post(func() {
			c := p.ctx
			if gen != p.idleGen || c == nil || c.loaderID != loaderID || c.idleEmitted {
				return
			}
			c.idleEmitted = true
			p.emit(LifecycleEvent{Name: "networkAlmostIdle", LoaderID: c.loaderID})
			p.emit(LifecycleEvent{Name: "networkIdle", LoaderID: c.loaderID})
		})
	})
}

// historyGo traverses the top-level session history on behalf of the user
// agent (automation): same-document entries synchronously, others by
// loading their document.
func (p *Page) historyGo(delta int) {
	if delta == 0 {
		p.navigate(&navRequest{url: p.currentURL(), method: http.MethodGet, replace: true, reload: true, histIndex: -1, browserUI: true})
		return
	}
	if c := p.ctx; c != nil && !c.disposed {
		c.traverseBy(delta, true)
		return
	}
	idx := p.hist.idx + delta
	if idx < 0 || idx >= len(p.hist.entries) {
		return
	}
	e := p.hist.entries[idx]
	p.navigate(&navRequest{url: e.url, method: http.MethodGet, histEntry: e, histIndex: idx, browserUI: true, userActivated: true})
}

// sameDocumentURL reports whether a and b differ at most in their fragment.
func sameDocumentURL(a, b *url.URL) bool {
	if a == nil || b == nil || a.Scheme != b.Scheme || a.Host != b.Host || a.RawQuery != b.RawQuery {
		return false
	}
	x, y := *a, *b
	x.Fragment, y.Fragment = "", ""
	x.RawFragment, y.RawFragment = "", ""
	return x == y || x.String() == y.String()
}

// SetDialogBehavior sets how confirm() and prompt() are answered.
func (p *Page) SetDialogBehavior(accept bool, promptText string) {
	p.dialogMu.Lock()
	defer p.dialogMu.Unlock()
	p.dialogAccepts = accept
	p.dialogText = promptText
}

func (p *Page) dialogAccept() bool {
	p.dialogMu.Lock()
	defer p.dialogMu.Unlock()
	return p.dialogAccepts
}

func (p *Page) dialogPromptText() string {
	p.dialogMu.Lock()
	defer p.dialogMu.Unlock()
	return p.dialogText
}

// SetViewport changes the viewport size reported to scripts.
func (p *Page) SetViewport(w, h int) {
	_ = p.Do(func(c *Context) {
		if c != nil && !c.viewportKnown { // (nothing was laid out yet)
			vw, vh := c.viewport()
			c.viewportSeen, c.viewportKnown = [2]float64{vw, vh}, true
		}
		p.cfgMu.Lock()
		p.viewportW, p.viewportH = w, h
		p.cfgMu.Unlock()
		if c != nil {
			c.layoutCache = nil
			c.viewportChanged(c.viewport())
		}
	})
}

// runTask runs one event-loop task. A panic (a bug in scout or in a Go
// callback) is logged and reported instead of killing the process.
func (p *Page) runTask(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			switch r.(type) {
			case *hostThrow, *js.Exception:
				// An uncaught script exception belongs to the document.
			default:
				panic(r) // guardLoop stops a broken tab and wakes its waiters
			}
			stack := string(debug.Stack())
			p.b.log.Error("scout: panic in page task", "page", p.ID, "panic", r, "stack", stack)
			c := p.mainContext()
			p.jsDepth = 0
			if c != nil {
				c.depth = 0
				if c.realmIfMade != nil {
					c.realm().Runtime().ClearInterrupt()
				}
			}
			p.emit(ExceptionEvent{Context: c, Message: fmt.Sprintf("internal error: %v", r), Stack: stack})
		}
	}()
	p.turn++
	fn()
	p.endOfTask()
}

// mainContext is the page's document, or for a worker's page its realm.
func (p *Page) mainContext() *Context {
	if p.ctx == nil && p.worker != nil {
		return p.worker.ctx
	}
	return p.ctx
}

// endOfTask performs the microtask checkpoint that ends a task: the
// microtasks Go code queued (mutation observers, custom element reactions)
// run, if no script did it.
func (p *Page) endOfTask() {
	if p.rt == nil || p.jsDepth > 0 {
		return
	}
	if !p.rt.HasPendingJobs() {
		p.rt.EndTask()
		return
	}
	if c := p.mainContext(); c != nil && !c.disposed && c.realmIfMade != nil {
		c.microtaskCheckpoint()
	}
}
