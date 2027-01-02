package browser

import (
	"bytes"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

var contextSeq atomic.Int64

// Context is a document together with the JavaScript realm that scripts it.
// A new Context is created for every cross-document navigation. All methods
// must be called on the page's event loop (see Page.Do).
type Context struct {
	// docState is the document's state, shared by the document's worlds:
	// its main world and the isolated worlds of automation clients
	// (world.go). The fields below it are the world's own: its realm and
	// the script objects it made.
	*docState

	ID   int64
	page *Page
	// worldName names an isolated world ("" for the main world), whose
	// main world is mainWorld (world.go).
	worldName string
	// hidden marks the private world (world.go)
	hidden    bool
	mainWorld *Context
	// rejected promises without a handler yet (reported after a checkpoint)
	mutationObservers weakList[mutationObserver] // those made in this realm
	pendingRejections map[*js.Object]bool
	imports           *importMap
	// onDispose hooks run once when the document is discarded (perf.go).
	onDispose []func()
	passkey   *passkeyOperation // one outstanding WebAuthn prompt
	loadCtx   context.Context   // subresource downloads of the main world (resourceContext)
	// worker is set in a dedicated worker's realm (worker.go).
	worker           *workerState
	swController     *swVersion  // the service worker controlling the document (serviceworker.go): under sw.mu once a client
	swControllerSeen *swVersion  // navigator.serviceWorker.controller: swController as the loop has heard of it
	swID             string      // its client id
	rt               *js.Runtime // shared by every realm of the page (Page.jsRuntime)
	// The realm, its window, native helpers (N of the polyfills) and
	// classes, or nil: a child frame's is made when first needed (realm.go).
	// Read them through realm(), window(), native() and classes().
	realmIfMade     *js.Realm
	windowIfMade    *js.Object
	nativeIfMade    *js.Object
	classesIfMade   map[string]*class
	rangeObjs       rangeObjects             // range.go
	deferred        bool                     // the realm is still to be made
	eventAttrs      bool                     // the document has content attributes that handle events
	lazyGroups      map[string]*js.LazyGroup // platformfiles.go
	kept            map[string]js.Value      // the globals lazy files read (platformfiles.go)
	resources       *resourceTimings         // perf.go
	timingMarks     []timingMark             // perf_nav.go
	isolatedGroup   bool                     // its browsing context group is cross-origin isolated: it has SharedArrayBuffer
	isolated        bool                     // so is the realm, which may then share its memory (shared_memory.go)
	thrower         callable
	docBuiltins     map[string]bool // names on HTMLDocument.prototype's chain (doc_named.go)
	validityObjs    nodeMap[*js.Object]
	attrNodes       nodeMap[map[string]*js.Object] // Attr objects by qualified name
	tokenLists      nodeMap[*js.Object]
	datasets        nodeMap[*js.Object]
	nnms            nodeMap[*js.Object]
	docCollections  nodeMap[map[string]js.Value]
	domImpls        nodeMap[*js.Object]      // each document's DOMImplementation
	implDocs        js.ObjectMap[*html.Node] // and its document
	fonts           js.Value
	otherTokenLists nodeMap[map[string]*js.Object]
	customRegistry  *js.Object
	navigator       *js.Object
	screen          *js.Object
	orientation     *js.Object // screen.orientation (device.go)
	performance     *js.Object
	depth           int
	idle            idleCallbacks // idle.go

	// wrappers maps nodes to their wrapper objects; a wrapper carries its
	// node in the host slot (nodeOfObj). The map is shared by the realms of
	// the page so that a node has one wrapper; see wrapper (sidemaps.go).
	wrappers *nodeMap[nodeWrapper]
	nodeCls  *js.Class   // this realm's Node interface, for brand checks
	evr      *eventRealm // per-realm event binding state (js_events.go)

	lane      laneOf // loop.go
	timers    timerQueue
	timerMap  map[int]*jsTimer
	rendering rendering // rendering.go
	gl        glState   // webgl.go
	gpu       gpuState  // webgpu.go
	timerSeq  int       // the last id of a script's timer
	taskSeq   int       // and of the browser's own (addTimer, addTask)
	// fr is the frame/membrane state of the realm (frames.go, membrane.go).
	fr *frameRealm

	location       *js.Object
	history        *js.Object
	helpers        jsHelpers
	modules        map[string]*js.Object
	liveIntervals  int // setInterval timers not cleared (maxLiveIntervals)
	modulePromises map[string]js.Value

	// Remote object handles for automation clients (CDP).
	Handles *HandleTable
}

// docState is the state of a document shared by all of its worlds.
type docState struct {
	prefetchQueue  *prefetchQueue
	keepaliveBytes int           // upload budget shared by fetch and sendBeacon
	headerReferrer string        // Referrer-Policy before any meta element
	hintDoc        *hintDocument // immutable top document settings for early requests
	captureAllow   permissionsPolicy
	importOptions  map[string]scriptOptions
	worldState     // world.go
	doc            *html.Node
	url            *url.URL
	urlOrigin      string // serialized once, before inherited and sandboxed origins
	// scripting is whether scripting was enabled when the document was
	// created: it decides how <noscript> parses, renders and serializes
	scripting      bool
	cookiePrompt   *cookiePrompt // set only for opt-in handling (cookie_prompt.go)
	fnScope        *cssFnScope   // the custom properties visible to var() (css_function.go)
	fnCall         *cssFnScope   // the active calls, even when resolving an outer variable
	cqEval         *cssCQEval    // the container a container query reads (css_container.go)
	loaderID       string
	mimeType       string
	fileImages     *os.Root // images of an explicitly opened local page (developer.go)
	unverifiedTLS  bool
	askedBy        string     // the origin that navigated here, "" for the user (samesite.go)
	cookies        cookieSite // which cookies its requests and scripts have
	disposed       bool
	inBeforeUnload bool
	disposing      bool
	unloadHidden   bool

	security       *atomic.Pointer[securityPolicy] // policy (security_policy.go)
	sandbox        sandboxFlags                    // sandbox.go
	openedWith     sandboxFlags                    // the part of it that Page.OpenHere gave the document
	violationsSent map[string]bool                 // reports sent (sendViolation)
	evalFree       int                             // >0: running an automation client's code (evalAllowed)

	scrollWait    *scrollWait // of the running scroll method (scroll_smooth.go)
	paintMarks    []paintMark // the first frames a window showed (timePaint)
	visualContent bool        // more than a small initial fragment (frame pacing)

	iterationEvents bool // someone listens for animationiteration (cssAnimListen)

	// unitReads counts reads of viewport and font metrics while
	// computing styles (css_viewport.go).
	unitReads cssUnitReads
	// inFrameViewport: laying out for a child frame's viewport (frames.go)
	inFrameViewport   bool
	measuringViewport [2]float64

	idleEmitted     bool
	readyState      string
	timeOrigin      time.Time
	inErrorDispatch bool
	handlerProps    js.ObjectMap[map[string]js.Value]

	mutationDeliveryQueued  bool
	mutationHook            MutationHook
	customElements          map[string]*customElementDef
	customState             nodeMap[string]
	elemStateVersion        uint64                // bumped when an element state selectors read changes (cssElemStateFingerprint)
	autoDirs                nodeMap[string]       // the directionality of dir=auto text controls (autoDirChanged)
	urlCache                *urlCache             // parseURLW
	classSets               nodeMap[*selClassSet] // class attributes, split (selector.go)
	ce                      ceState
	calls                   []domCall           // the DOM methods and setters running, innermost last
	inertDocs               nodeMap[*html.Node] // document -> template contents owner
	inert                   nodeMap[bool]       // the documents of inertDocs
	dynamicMarkupBlock      int
	attrDocs                js.ObjectMap[*html.Node]
	shadowInfos             nodeMap[*shadowInfo]
	serialShadows           func(host *html.Node) *html.Node
	manualAssigned          nodeMap[[]*html.Node]
	manualSlot              nodeMap[*html.Node] // the slot of a manually assigned node
	dsdParse                bool
	dsdNoContextHost        bool // ShadowRoot.setHTMLUnsafe: top-level templates stay templates
	forceHTMLParse          bool // the HTML parsing methods: the HTML parser in XML documents too
	sp                      *parserState
	orderedScripts          []*scriptRun
	preloads                map[string]*scriptFetch // URL -> unconsumed speculative fetch
	cssPreloads             map[string]*cssFetch    // URL -> unconsumed speculative style sheet fetch
	viewerStyle             *html.Node              // the viewer's own style element (office.go)
	imgPreloads             map[string]*imageLoad   // unconsumed speculative image downloads (image_resource.go)
	imgLoads                map[string]weak.Pointer[imageLoad]
	imgLoadsMax             int             // when to drop those that are gone
	imageView               *imageView      // of an image document (image_document.go)
	specURLs                map[string]bool // URLs fetched while parsing (speculate.go)
	scriptPos               nodeMap[[2]int]
	handlerPos              nodeMap[[2]int]         // where handler attributes' code starts
	moduleSrc               map[string]*scriptFetch // module URL -> prefetched source
	docDomain               string                  // document.domain after a valid assignment
	emptyFragment           bool                    // the URL ends with an empty fragment ("#")
	nextEmptyFragment       bool                    // the fragment navigation in progress is to "#"
	treeVersion             int                     // bumped on every DOM mutation record
	childListVersion        int                     // bumped on every childList mutation record (sibling indexes)
	childLog                [64]uintptr             // the nodes of the last ones (childrenChanged)
	nthShared               map[nthKey]int64        // sibling indexes of :nth-*() without "of S", valid for nthSharedVer
	nthSharedVer            int
	ids                     idIndex               // getElementById's index (dom.go)
	windowNames             windowNames           // named access on Window (window_named.go)
	otherIDs                idIndex               // that of another tree than the document
	suppressObservers       int                   // >0: mutation records aren't delivered (replace)
	parserAborted           bool                  // stopped with an active parser: ignore document.open and write
	loadPending             bool                  // from parser start until window load starts or is aborted
	firingLoad              int                   // >0 while the window load event is dispatched
	slotAssigned            nodeMap[[]*html.Node] // last known assigned nodes per slot (slotchange.go)
	signalSlots             []*html.Node          // slots awaiting slotchange
	parseGen                int                   // generation of the parser and its pending load steps
	iframeLoadInProgress    bool                  // the container's load event is being fired
	muteIframeLoad          bool                  // document.open() during that event
	ignoreDestructiveWrites int                   // HTML: external/module script executing
	validityNodes           js.ObjectMap[*html.Node]
	plainDocs               nodeMap[bool]
	ranges                  *rangeState // live ranges and the selection (range.go)
	childLists              js.ObjectMap[js.Value]
	childrenLists           js.ObjectMap[js.Value]
	keptLists               js.ObjectMap[map[string]weak.Pointer[js.Object]] // keptCollection
	cdata                   nodeMap[bool]
	piTarget                nodeMap[string]
	nodeDocs                nodeMap[*html.Node]
	xmlDocs                 nodeMap[bool]
	docContentTypes         nodeMap[string] // XML document -> content type (xml.go)
	charset                 string          // the document's character encoding; "" = UTF-8 (encoding.go)
	attrOwners              js.ObjectMap[*html.Node]
	attrNamesOf             js.ObjectMap[string]
	attrValues              js.ObjectMap[string]
	nnmOwners               js.ObjectMap[*html.Node]
	shadowModes             nodeMap[string]
	referrer                string
	refresh                 *documentRefresh
	refPolicy               struct { // document policy, invalidated by changes to meta elements
		value string
		ok    bool
	}
	designMode         string
	nonAsync           nodeMap[bool]
	dialogReturn       nodeMap[string]
	dialogAsked        *html.Node // the dialog requestClose() asks to close,
	dialogResult       *string    // and its return value
	tokenListState     js.ObjectMap[*tokenList]
	selection          nodeMap[[2]int]
	indeterminate      stateMap[bool]
	customValidity     stateMap[string]
	userValidity       stateMap[bool]
	autofilled         nodeMap[bool] // the fields that a saved item filled in
	submitting         nodeMap[bool]
	parserForm         nodeMap[*html.Node]   // forms the parser associated controls with (forms.go)
	parserControls     nodeMap[[]*html.Node] // and back
	selectOptionLists  js.ObjectMap[js.Value]
	optionListOwner    js.ObjectMap[*html.Node]
	formElementLists   js.ObjectMap[js.Value]
	clicking           nodeMap[bool]
	edited             nodeMap[string] // fields the user edits, with their values before (commitChange)
	edits              editHistory     // edit_history.go
	executing          bool            // in document.execCommand
	targetRanges       []liveRange     // of the beforeinput event being fired
	caretX             caretX          // caret_move.go
	hovered, pressed   *html.Node
	drag               *dragState  // the drag of a document without a browsing context (dnd.go dragSlot)
	hoverDoc, pressDoc *Context    // the child frame documents the pointer is over and was pressed in
	pressFrame         *html.Node  // the frame element of pressDoc
	mouse              mouseState  // input_mouse.go
	typed              typeAhead   // looks up a select's option (keys.go)
	clickEvent         *eventState // the click whose activation behavior runs
	scrubbing          *mediaState // the media element whose timeline is dragged (media_controls.go)
	cancelFilePicker   func()      // stop an outstanding file selection on navigation
	activation         time.Time   // the last activation notification (zero: none); activation.go
	spaceTarget        *html.Node  // the control Space went down on
	target             *html.Node
	scrollRestoration  string
	reloadScroll       *[2]float64 // viewport to restore on reload or traversal once the document has layout
	storages           js.ObjectMap[*storageMap]
	sel                selectorState // selector.go
	fullscreen         fullscreenState

	listeners js.ObjectMap[[]*listener]
	wasm      wasmRealm // WebAssembly (wasm.go)
	// interactions counts the user's taps, clicks and key presses
	// (performance.interactionCount)
	interactions int
	// docLocation is the getter and setter of documents' own location
	docLocation [2]js.Value
	events      js.ObjectMap[*eventState]
	// eventParents links script-implemented event targets to their parent
	// in the event path (idb.go).
	eventParents js.ObjectMap[*js.Object]
	// mediaLists are the MediaQueryLists; listening holds those with change
	// listeners, which live on when the page keeps no reference to them.
	mediaLists js.ObjectMap[bool]
	listening  map[*js.Object]bool

	values         stateMap[string]
	checkedState   stateMap[bool]
	selectedState  stateMap[bool]
	formChanges    uint64 // of the state of form controls (formStateChanged)
	focused        *html.Node
	focus          focusState // focus.go
	caretSince     time.Time
	revealCaret    bool
	currentScript  *html.Node
	startedScripts nodeMap[bool]
	refusedBase    string                // the <base> URL that the policy does not allow (baseAllowed)
	styleAttrs     nodeMap[styleVerdict] // under a policy (styleAttr)
	parserScripts  nodeMap[bool]
	parserLinks    nodeMap[bool] // <link> and <style> elements the document's parser created (css_link.go)
	// renderBlocked's answer at DOM version renderBlockVer (render_blocking.go)
	renderBlockVer                 int
	renderBlockSet, renderBlockVal bool
	parserFrameDeadline            time.Time
	fontBlockDone                  bool // font hints can delay only the first rendering opportunity
	fontBlockTimer                 int
	parsing                        bool
	fragments                      *nodeMap[bool]
	templateContent                nodeMap[*html.Node]
	templateHost                   nodeMap[*html.Node] // and back
	handlerCache                   nodeMap[map[string]js.Value]
	shadowRoots                    nodeMap[*html.Node]
	attrElements                   map[attrElemKey]*html.Node   // explicitly set attr-elements (popover.go)
	attrElementLists               map[attrElemKey][]*html.Node // explicitly set ARIA element lists (chrome_members.go)
	shadowHosts                    nodeMap[*html.Node]
	mutationVersion                int
	layoutCache                    *layoutState
	svgDrawings                    map[*html.Node]*svgDrawing // by their <svg>
	svgOverflows                   nodeMap[*svgOverflow]      // likewise
	viewportSeen                   [2]float64                 // the viewport size the rendering update last saw (viewportChanged)
	viewportKnown                  bool
	viewportQueued                 bool
	framesCheckQueued              bool                      // a check of the child frames' viewports is queued
	ly                             *lyState                  // layout inputs and caches (layout.go)
	cvColors                       map[cvColorKey][4]float64 // parsed canvas colors (canvas2d.go)
	cvStrokes                      *cvStrokeCache
	cvKeys                         *cvKeys
	webfonts                       *webFonts                 // web fonts (fonts.go)
	cvFonts                        map[cvFontKey]*cvFontSpec // parsed canvas fonts (canvas_text.go)
	cvResolved                     map[string]*cvTextFont    // canvas fonts resolved to faces (canvas_text.go)
	// css is the style sheet and cascade state (css_cascade.go).
	css          *cssState
	hs           *htmlState    // per-document HTML element state (html_elements.go)
	scriptParser *scriptParser // document.open()'s parser (docwrite.go)
	// mainParser is the parser of the document's source while it runs
	// (scripts.go load); source is that source until load() starts it.
	mainParser   *liveParser
	source       []byte
	parsePending bool

	baseCache         *url.URL // document base URL cache (scripts.go baseURL)
	baseCacheVer      int
	baseCacheFallback url.URL
	baseCacheText     string
	navTiming         *navTiming // the navigation's fetch timing (perf_nav.go)
	loadType          string     // navigation type of this document’s load
	historyState      js.Value
	historyDepth      int // nested pushState and replaceState calls
	// its Web Storage areas (joinStorage), nil for an opaque origin
	localStorage   *storageArea
	sessionStorage *storageArea
}

type jsHelpers struct {
	queueMicrotask  callable
	structuredClone callable
	domException    callable
}

func newContext(p *Page, u *url.URL, body []byte, mimeType, loaderID string) *Context {
	scripting := p == nil || !p.js.disabled.Load()
	// An HTML document starts empty: load() parses its source.
	doc := &html.Node{Type: html.DocumentNode}
	c := &Context{
		ID:             contextSeq.Add(1),
		page:           p,
		classesIfMade:  map[string]*class{},
		timerMap:       map[int]*jsTimer{},
		modules:        map[string]*js.Object{},
		modulePromises: map[string]js.Value{},
		wrappers:       &p.wrappers,
		docState: &docState{
			security:          new(atomic.Pointer[securityPolicy]),
			fragments:         &p.fragments,
			scripting:         scripting,
			doc:               doc,
			url:               u,
			urlOrigin:         documentURLOrigin(u),
			loaderID:          loaderID,
			mimeType:          mimeType,
			readyState:        "loading",
			timeOrigin:        time.Now(),
			customElements:    map[string]*customElementDef{},
			designMode:        "off",
			scrollRestoration: "auto",
		},
	}
	c.watchFormState()                                      // css_invalidate_form.go
	c.takeNavTiming(p)                                      // perf_nav.go
	if d := c.parseNavigatedXML(body, mimeType); d != nil { // xml_nav.go
		doc = d
		c.doc = d
		c.scriptPositions(body, doc)
		c.extractTemplates(doc)
		c.attachDeclarativeShadows(doc, nil)
	} else {
		c.source, c.parsePending = body, true
	}
	if mimeType != "" && mimeType != "text/html" {
		c.setDocContentType(doc, mimeType) // document.contentType
	}
	c.Handles = newHandleTable()
	return c
}

// parseWhole parses the source of a document that load() does not run
// (a worker's placeholder document) at once, without running scripts.
func (c *Context) parseWhole() {
	if !c.parsePending {
		return
	}
	body := c.source
	c.parsePending, c.source = false, nil
	doc, err := htmlparse.ParseWithOptions(bytes.NewReader(body), htmlparse.ParseOptionEnableScripting(c.scripting),
		htmlparse.ParseOptionFormAssociation(c.parserAssociate))
	if err != nil || doc == nil {
		return
	}
	c.doc = doc
	c.extractTemplates(doc)
	c.attachDeclarativeShadows(doc, nil)
}

// resourceContext belongs to the document. Capture it on the loop.
// Discarding the document cancels its outstanding downloads together,
// without a goroutine watching for page closure for each of them.
func (c *Context) resourceContext() context.Context {
	m := c.MainWorld()
	if m.loadCtx == nil {
		ctx, cancel := context.WithCancel(m.page.lifetime)
		m.loadCtx = ctx
		if m.disposed {
			cancel()
		} else {
			m.onDispose = append(m.onDispose, cancel)
		}
	}
	return m.loadCtx
}

// Page returns the page that owns the context.
func (c *Context) Page() *Page { return c.page }

// VM returns the JavaScript runtime. Only use it on the event loop.
func (c *Context) VM() *js.Realm { return c.realm() }

// Document returns the root document node.
func (c *Context) Document() *html.Node {
	c.completePDF()
	return c.doc
}

// URL returns the document URL.
func (c *Context) URL() *url.URL { return c.url }

// UnverifiedTLS reports whether the top-level document loaded over TLS
// without a verified certificate chain, e.g. with a certificate exception.
func (c *Context) UnverifiedTLS() bool { return c.unverifiedTLS }

// LoaderID identifies the navigation that created the context.
func (c *Context) LoaderID() string { return c.loaderID }

// Disposed reports whether the document has been navigated away from.
func (c *Context) Disposed() bool { return c.disposed }

// ReadyState returns document.readyState.
func (c *Context) ReadyState() string { return c.readyState }

func (c *Context) origin() string {
	if o, ok := c.originOverride(); ok {
		return o
	}
	return c.urlOrigin
}

// The document's origin is fixed even as its URL changes with history.
// Keep originOverride above authoritative for inherited and opaque origins.
func documentURLOrigin(u *url.URL) string {
	switch u.Scheme {
	case "http", "https", "ws", "wss", "blob":
		return urlOrigin(u)
	case "file":
		return "file://"
	}
	return "null"
}

// beforeUnload runs for navigation and window close, including descendants,
// but not when an iframe is simply removed. A child handler can detach
// its own frame. The caller rechecks it before committing the new document.
func (c *Context) beforeUnload() {
	if c.disposed || c.disposing || c.inBeforeUnload {
		return
	}
	c.inBeforeUnload = true
	defer func() { c.inBeforeUnload = false }()
	if c.hasRealm() && !c.unheard() && c.worker == nil {
		c.dispatch(c.window(), c.newEventObject("BeforeUnloadEvent", "beforeunload", false, true))
	}
	for _, f := range c.childFrames() {
		if !f.discarded && f.ctx != nil {
			f.ctx.beforeUnload()
		}
	}
}

func (c *Context) dispose() {
	if c.disposed || c.disposing {
		return
	}
	c.disposing = true
	if c.fullscreenElement() != nil {
		c.ExitFullscreen()
	}
	// A removed frame or replaced navigation can no longer commit an
	// intercepted route, even if its precommit promises later fulfill.
	if c.worker == nil && c.hasRealm() {
		f := c.bctx()
		c.navAbortOngoing(f == nil || !f.discarding)
	}
	if c.worker == nil && c.hasRealm() && !c.unheard() && c.readyState == "complete" {
		c.firePageTransition("pagehide")
		if c.visibility(c.doc) == "visible" {
			c.unloadHidden = true
			c.fire(c.doc, "visibilitychange", true, false)
		}
		c.dispatchWithTargetOverride(c.newEventObject("Event", "unload", false, false))
	}
	c.discardChildFrames()
	c.disposeWorlds() // world.go
	c.disposed = true
	if c.fr != nil {
		c.fr.blob = nil
	}
	if u := c.page.popup; u != nil && u.owner == c {
		c.page.closePopup()
	}
	if c.cancelFilePicker != nil {
		c.cancelFilePicker()
		c.cancelFilePicker = nil
	}
	c.dropObservers() // mutation_observer.go
	c.stopObserving() // observe.go
	c.dropWorkerClients()
	c.releaseResources()
	c.page.releaseDocument(c)
	c.unmapWindow()
	if c.realmIfMade != nil {
		// The realm's functions are no longer called back by promise jobs
		// (HTML: its document is not fully active); its builtins and
		// awaits, which other realms may still use, run on.
		c.realm().SetCallbacksEnabled(false)
	}
	c.timers = nil
	c.timerMap = map[int]*jsTimer{}
	delete(c.page.scrolls, c)
	// A frame's realm stays usable by the realms holding its objects. The
	// runtime is shared by the page's realms: only interrupt script that is
	// running now (a guard at depth 0 clears the interrupt), and with a
	// worker its own only: its owner's terminate() goes on.
	if c.realmIfMade != nil && !c.isChildBrowsingContext() && c.page.jsDepth > 0 && (c.worker == nil || c.depth > 0) {
		c.rt.Interrupt(interruptDisposed)
	}
}

// Remove a hook before calling it. If it fails, the page's failure
// handler can still release the remaining resources exactly once.
func (c *Context) releaseResources() {
	for len(c.onDispose) > 0 {
		f := c.onDispose[0]
		c.onDispose = c.onDispose[1:]
		f()
	}
	c.onDispose = nil
}

// interruptDisposed interrupts the script of a document that went away
// (its page navigated) while it ran. Chrome stops such a script silently:
// it is not a page error.
const interruptDisposed = "context disposed"

// ---------------------------------------------------------------------------
// Realm setup

func (c *Context) install() {
	c.installRealm()
	c.installConfigured()
}

// installRealm creates c's realm with the window's interfaces.
func (c *Context) installRealm() {
	c.rt = c.page.jsRuntime()
	c.realmIfMade = c.rt.NewRealm()
	c.realm().SetData(c)
	if c.page.globals == nil {
		c.page.globals = map[*js.Object]*Context{}
	}
	c.page.globals[c.realm().Global()] = c

	c.windowIfMade = c.realm().Global()

	c.installEventClasses()
	c.installDOMClasses()
	c.installHTMLClasses()
	c.installWindow()
	c.installNetwork()
	c.installChromeMembers() // chrome_members.go
	c.installFrameHelpers()
	c.installPutForwards()
	c.tagClasses()
	c.runPolyfill()
	c.realm().NameBuiltins() // anonymous natives read as V8's: "get x", "x"
	c.arrangeGlobal()        // window_surface.go
	c.keepGlobals()          // platformfiles.go
}

// installConfigured installs the bindings and runs the new-document
// scripts that automation clients registered for c's world. Workers get
// neither: CDP's Page.addScriptToEvaluateOnNewDocument and
// Runtime.addBinding are a page's, and a worker is a target of its own.
func (c *Context) installConfigured() {
	if c.worker != nil {
		return
	}
	inits, bindings, _ := c.page.config()
	for _, b := range bindings {
		if b.World == c.worldName {
			c.installBinding(b.Name)
		}
	}
	for _, s := range inits {
		if s.World == c.worldName {
			c.runScriptSource(s.Source, "")
		}
	}
}

// class describes a JavaScript interface backed by Go. Classes are created
// per realm (Context) as js.Class values, so that a wrapper's class tells
// which realm it belongs to; natives are closures over their Context.
type class struct {
	name    string
	js      *js.Class
	ctor    *js.Object
	proto   *js.Object
	parent  *class
	c       *Context
	members map[string]*members // name -> the wrapped natives (forwardMember)
}

// members are the natives a class member was defined with. An attribute's
// are made on first use, from attr.
type members struct {
	method, get, set js.Func
	attr             *attribute
}

// attribute is an accessor of a class.
type attribute struct {
	cl   *class
	name string
	get  getterFunc
	set  setterFunc
}

// accessor returns an attribute's natives.
func (m *members) accessor() (get, set js.Func) {
	if m.attr != nil {
		m.get, m.set = m.attr.MakeAccessor()
		m.attr = nil
	}
	return m.get, m.set
}

func (cl *class) member(name string) *members {
	if cl.members == nil {
		cl.members = map[string]*members{}
	}
	m := cl.members[name]
	if m == nil {
		m = &members{}
		cl.members[name] = m
	}
	return m
}

// ctorFunc implements `new X(...)`: this is a fresh instance whose
// prototype comes from new.target; returning nil means this.
type ctorFunc func(call *js.Call, this *js.Object) (*js.Object, error)

func (c *Context) defineClass(name string, parent *class, construct ctorFunc) *class {
	return c.defineExoticClass(name, parent, construct, nil)
}

// defineExoticClass defines a class whose instances have exotic indexed or
// named properties (WebIDL legacy platform objects). The hooks may be
// filled in after the call (they are read at use time).
func (c *Context) defineExoticClass(name string, parent *class, construct ctorFunc, x *js.Exotic) *class {
	if construct == nil && parent != nil && name != "HTMLUnknownElement" && c.isHTMLElementClass(parent) {
		construct = func(call *js.Call, this *js.Object) (*js.Object, error) { return c.htmlConstruct(name, call, this) }
	}
	// Called without new, an interface without a constructor is illegal;
	// one with a constructor asks for new.
	callMsg := "Illegal constructor"
	if construct != nil {
		callMsg = "Failed to construct '" + name + "': Please use the 'new' operator, this DOM object constructor cannot be called as a function."
	}
	spec := js.ClassSpec{
		Name:   name,
		Exotic: x,
		Call: func(*js.Call) (js.Value, error) {
			return js.Undefined, js.TypeError("%s", callMsg)
		},
	}
	if parent != nil {
		spec.Parent = parent.js
	}
	if strings.HasSuffix(name, "Event") {
		spec.Length = 1 // event constructors take one required argument, the type
	}
	if construct != nil {
		spec.Construct = func(call *js.Call) (v js.Value, err error) {
			defer catchThrow(&err)
			this := call.NewInstance(nil)
			o, err := construct(call, this)
			if err != nil {
				return js.Undefined, err
			}
			if o == nil {
				o = this
			}
			return o.Value(), nil
		}
	}
	cls := js.NewClass(spec)
	c.realm().Install(cls)
	cl := &class{name: name, js: cls, ctor: c.realm().Constructor(cls), proto: c.realm().Prototype(cls), parent: parent, c: c}
	c.classes()[name] = cl
	if c.page.classOwner == nil {
		c.page.classOwner = map[*js.Class]*Context{}
	}
	c.page.classOwner[cls] = c
	if name == "Node" {
		c.nodeCls = cls
	}
	return cl
}

// isHTMLElementClass reports whether cl is HTMLElement or a subclass.
func (c *Context) isHTMLElementClass(cl *class) bool {
	for ; cl != nil; cl = cl.parent {
		if cl.name == "HTMLElement" {
			return true
		}
	}
	return false
}

// foreignThis is panicked by brand checks (thisNode) that find a wrapper
// of another realm of the page: the binding boundary then calls the same
// member on that object, which runs it in its own realm (like the goja-era
// membrane did for borrowed methods).
type memberKind int

const (
	memberMethod memberKind = iota
	memberGet
	memberSet
)

// boundary is deferred by every class member: it turns a *hostThrow into
// the error result and forwards members invoked on another realm's
// wrapper.
func (c *Context) boundary(v *js.Value, err *error, call *js.Call, name string, kind memberKind, self **js.Object) {
	r := recover()
	if r == nil {
		if kind != memberSet && *err == nil {
			if o := v.Object(); o != nil {
				*v = c.callerWindow(call, o, *v)
			}
		}
		return
	}
	switch t := r.(type) {
	case *hostThrow:
		*err = t.Unwrap()
	default:
		panic(r)
	}
}

// forwardMember runs member name of class cl as defined in realm d, the
// realm owning the receiver (foreignOwner): its state lives there.
func (c *Context) forwardMember(d *Context, cl *class, call *js.Call, name string, kind memberKind) (js.Value, error) {
	var fn js.Func
	if dcl := d.classes()[cl.name]; dcl != nil && dcl.members[name] != nil {
		m := dcl.members[name]
		switch kind {
		case memberGet:
			fn, _ = m.accessor()
		case memberSet:
			_, fn = m.accessor()
		default:
			fn = m.method
		}
	}
	if fn == nil {
		return js.Undefined, js.TypeError("Illegal invocation")
	}
	return fn(call)
}

// method defines a method. Every call is a [CEReactions] scope: custom
// element reactions it enqueues run before it returns.
func (cl *class) method(name string, fn js.Func) *class {
	return cl.methodN(name, idlMethodLength[name], fn)
}

// methodN is for an interface whose method takes a different number of
// required arguments than others of the same name.
func (cl *class) methodN(name string, n int, fn js.Func) *class {
	c := cl.c
	var self *js.Object
	wrapped := func(call *js.Call) (v js.Value, err error) {
		defer c.boundary(&v, &err, call, name, memberMethod, &self)
		c.unwrapProxyThis(call)
		if d := c.foreignOwner(call); d != nil {
			return c.forwardMember(d, cl, call, name, memberMethod)
		}
		if !c.implements(call, cl) {
			return c.illegalInvocation(name)
		}
		// WebIDL: too few arguments for every overload throws, after the
		// receiver is checked
		if call.Len() < n {
			plural := "s"
			if n == 1 {
				plural = ""
			}
			return js.Undefined, js.TypeError("Failed to execute '%s' on '%s': %d argument%s required, but only %d present.", name, cl.name, n, plural, call.Len())
		}
		c.calls = append(c.calls, domCall{cl.name, name, false})
		defer c.popCall()
		c.ce.stack = append(c.ce.stack, nil)
		defer c.cePop()
		return fn(call)
	}
	self = cl.proto.DefineFunc(name, n, wrapped, js.FlagsDefault)
	cl.member(name).method = wrapped
	return cl
}

// absorb makes cl's members names serve child's instances too (is picks
// them out) with child's implementations, and removes child's own: Chrome
// has them only on cl (Attr's nodeName is Node's).
func (cl *class) absorb(child *class, is func(js.Value) bool, names ...string) {
	pick := func(own, inherited js.Func) js.Func {
		switch {
		case own == nil:
			return inherited
		case inherited == nil:
			return own
		}
		return func(call *js.Call) (js.Value, error) {
			if is(call.This()) {
				return own(call)
			}
			return inherited(call)
		}
	}
	for _, name := range names {
		pm, cm := cl.member(name), child.member(name)
		if cm.method != nil {
			pm.method = pick(cm.method, pm.method)
			cl.proto.DefineFunc(name, idlMethodLength[name], pm.method, js.FlagsDefault)
		} else {
			cget, cset := cm.accessor()
			pget, pset := pm.accessor()
			pm.get, pm.set = pick(cget, pget), pick(cset, pset)
			cl.proto.DefineGetter(name, pm.get, pm.set, js.Enumerable|js.Configurable)
		}
		_ = child.proto.Delete(name)
		delete(child.members, name)
	}
}

// implements is WebIDL's receiver check for a member of cl: the receiver
// must be a platform object implementing cl, or, for an interface the
// global object implements (Window, EventTarget), the global object, which
// an undefined or null receiver stands for. Members called on anything
// else throw "Illegal invocation", as in Chrome.
func (c *Context) implements(call *js.Call, cl *class) bool {
	this := call.This()
	o := this.Object()
	if o != nil {
		if k := o.Class(); k != nil && (k.Is(cl.js) || inheritsFrom(o, cl.proto)) {
			return true // dynamic objects (newDynamic) have a class of their own
		}
		if c.page.globals[o] == nil {
			return false
		}
	}
	w := c.classes()["Window"]
	if w == nil || !w.js.Is(cl.js) {
		return false
	}
	if o == nil {
		if !this.IsUndefined() && !this.IsNull() {
			return false
		}
		if c.windowIfMade != nil {
			call.SetThis(c.window().Value())
		}
	}
	return true
}

// promiseMembers are the operations and attributes that return a promise:
// for them a failed receiver check rejects the promise instead of
// throwing, as WebIDL turns their exceptions into rejections.
var promiseMembers = map[string]bool{
	"exitFullscreen": true, "requestFullscreen": true, "requestPointerLock": true,
	"scroll": true, "scrollBy": true, "scrollTo": true, "scrollIntoView": true,
	"getHighEntropyValues": true, "decode": true, "play": true, "whenDefined": true,
	"ready": true, "loaded": true, "finished": true, "closed": true,
}

// illegalInvocation is the result of a member called on a receiver that
// does not implement its interface.
func (c *Context) illegalInvocation(name string) (js.Value, error) {
	if promiseMembers[name] {
		return c.rejectedPromise(c.realm().NewError(js.KindTypeError, "Illegal invocation").Value()), nil
	}
	return js.Undefined, js.TypeError("Illegal invocation")
}

// domCall is a DOM method or attribute setter that is running.
type domCall struct {
	iface, name string
	set         bool
}

func (c *Context) popCall() { c.calls = c.calls[:len(c.calls)-1] }

// callContext is the context Chrome's bindings give an exception raised
// in the innermost DOM call ("Failed to execute 'append' on 'Element': "),
// "" outside of one. A script that the call runs and that does not compile
// reports its SyntaxError with it.
func (c *Context) callContext() string {
	if len(c.calls) == 0 {
		return ""
	}
	dc := c.calls[len(c.calls)-1]
	if !dc.set {
		return "Failed to execute '" + dc.name + "' on '" + dc.iface + "': "
	}
	iface := dc.iface
	if dc.name == "textContent" || dc.name == "innerText" {
		// a setter that runs a script sets the script's own text, and
		// HTMLScriptElement overrides these (for Trusted Types)
		iface = "HTMLScriptElement"
	}
	return "Failed to set the '" + dc.name + "' property on '" + iface + "': "
}

// tagClasses gives the prototypes of the Go-defined interfaces their
// Symbol.toStringTag (so Object.prototype.toString reports the interface).
func (c *Context) tagClasses() {
	w := c.window()
	// The engine's own tag on the global object hides Window.prototype's.
	_ = w.DeleteAtom(js.SymbolToStringTag)
	for name := range c.classes() {
		p := surfaceMember(w, name+".prototype")
		if p == nil {
			continue
		}
		if ok, _ := p.HasOwn(js.SymbolToStringTag); !ok {
			_ = p.DefineValue(js.SymbolToStringTag, js.Str(name), js.Configurable)
		}
	}
}

// idlMethodLength gives the WebIDL "length" (required argument count) of
// common DOM methods; the names mean the same on every interface using them.
var idlMethodLength = map[string]int{
	"createElement": 1, "createElementNS": 2, "createTextNode": 1, "createComment": 1,
	"createAttribute": 1, "createAttributeNS": 2, "createEvent": 1, "createTreeWalker": 1,
	"createNodeIterator": 1, "createProcessingInstruction": 2, "createCDATASection": 1,
	"importNode": 1, "adoptNode": 1, "getElementById": 1, "getElementsByTagName": 1,
	"getElementsByTagNameNS": 2, "getElementsByClassName": 1, "getElementsByName": 1,
	"querySelector": 1, "querySelectorAll": 1, "appendChild": 1, "insertBefore": 2,
	"removeChild": 1, "replaceChild": 2, "compareDocumentPosition": 1,
	"isEqualNode": 1, "isSameNode": 1, "lookupPrefix": 1, "lookupNamespaceURI": 1,
	"isDefaultNamespace": 1, "getAttribute": 1, "getAttributeNS": 2, "setAttribute": 2,
	"setAttributeNS": 3, "removeAttribute": 1, "removeAttributeNS": 2, "hasAttribute": 1,
	"hasAttributeNS": 2, "toggleAttribute": 1, "getAttributeNode": 1, "getAttributeNodeNS": 2,
	"setAttributeNode": 1, "setAttributeNodeNS": 1, "removeAttributeNode": 1, "matches": 1,
	"closest": 1, "webkitMatchesSelector": 1, "insertAdjacentElement": 2,
	"insertAdjacentText": 2, "insertAdjacentHTML": 2, "attachShadow": 1,
	"addEventListener": 2, "removeEventListener": 2, "dispatchEvent": 1, "item": 1,
	"namedItem": 1, "getNamedItem": 1, "getNamedItemNS": 2, "setNamedItem": 1,
	"setNamedItemNS": 1, "removeNamedItem": 1, "removeNamedItemNS": 2, "appendData": 1,
	"insertData": 2, "deleteData": 2, "replaceData": 3, "substringData": 2, "splitText": 1,
	"moveBefore": 2, "setHTMLUnsafe": 1, "elementFromPoint": 2, "elementsFromPoint": 2, "caretPositionFromPoint": 2,
	"createDocumentType": 3, "createDocument": 2, "createHTMLDocument": 0,
	"setStart": 2, "setEnd": 2, "setStartBefore": 1, "setStartAfter": 1, "setEndBefore": 1,
	"setEndAfter": 1, "selectNode": 1, "selectNodeContents": 1, "compareBoundaryPoints": 2,
	"insertNode": 1, "surroundContents": 1, "isPointInRange": 2, "comparePoint": 2,
	"intersectsNode": 1, "initEvent": 1, "getModifierState": 1,
}

func (cl *class) static(name string, v any) *class {
	_ = defineData(cl.ctor, name, toValue(cl.c.realm(), v), false, false, true)
	return cl
}

// staticMethod defines a static operation of the interface (writable,
// configurable and enumerable, as WebIDL's operations are).
func (cl *class) staticMethod(name string, length int, fn js.Func) *class {
	_ = defineData(cl.ctor, name, newFnN(cl.c.realm(), name, length, fn), true, true, true)
	return cl
}

func (cl *class) constant(name string, v any) *class {
	cl.static(name, v)
	_ = defineData(cl.proto, name, toValue(cl.c.realm(), v), false, false, true)
	return cl
}

// getterFunc and setterFunc implement WebIDL attributes; this is the
// receiver.
type (
	getterFunc func(this js.Value) (js.Value, error)
	setterFunc func(this js.Value, v js.Value) error
)

func (cl *class) getter(name string, get getterFunc) *class {
	return cl.accessor(name, get, nil)
}

func (cl *class) accessor(name string, get getterFunc, set setterFunc) *class {
	a := &attribute{cl: cl, name: name, get: get, set: set}
	m := cl.member(name)
	m.get, m.set, m.attr = nil, nil, a
	cl.proto.DefineLazyGetter(name, a, js.Enumerable|js.Configurable)
	return cl
}

// MakeAccessor returns the natives that run a's functions for a script
// (js.AccessorMaker).
func (a *attribute) MakeAccessor() (g, s js.Func) {
	cl, name, get, set := a.cl, a.name, a.get, a.set
	c := cl.c
	var none *js.Object
	if get != nil {
		g = func(call *js.Call) (v js.Value, err error) {
			defer c.boundary(&v, &err, call, name, memberGet, &none)
			c.unwrapProxyThis(call)
			if d := c.foreignOwner(call); d != nil {
				return c.forwardMember(d, cl, call, name, memberGet)
			}
			if !c.implements(call, cl) {
				return c.illegalInvocation(name)
			}
			return get(call.This())
		}
	}
	if set != nil {
		s = func(call *js.Call) (v js.Value, err error) {
			defer c.boundary(&v, &err, call, name, memberSet, &none)
			c.unwrapProxyThis(call)
			if d := c.foreignOwner(call); d != nil {
				return c.forwardMember(d, cl, call, name, memberSet)
			}
			if !c.implements(call, cl) {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			c.calls = append(c.calls, domCall{cl.name, name, true})
			defer c.popCall()
			c.ce.stack = append(c.ce.stack, nil)
			defer c.cePop()
			return js.Undefined, set(call.This(), call.Arg(0))
		}
	}
	return g, s
}

func accessorFuncs(vm *js.Realm, get getterFunc, set setterFunc) (g, s js.Func) {
	if get != nil {
		g = func(call *js.Call) (v js.Value, err error) {
			defer catchThrow(&err)
			v, err = get(call.This())
			if o := v.Object(); o != nil && err == nil {
				v = mapWindow(vm, call, o, v)
			}
			return v, err
		}
	}
	if set != nil {
		s = func(call *js.Call) (v js.Value, err error) {
			defer catchThrow(&err)
			return js.Undefined, set(call.This(), call.Arg(0))
		}
	}
	return g, s
}

// instance creates an instance of the class (an empty host slot).
func (cl *class) instance() *js.Object {
	return cl.c.realm().NewInstance(cl.js, nil)
}

// ---------------------------------------------------------------------------
// Helpers for bindings

// throwType throws a TypeError from the enclosing binding (see hostThrow).
func (c *Context) throwType(format string, args ...any) {
	throwErr(js.TypeError(format, args...))
}

// throwDOM throws a DOMException with the given name from the enclosing
// binding.
func (c *Context) throwDOM(name, msg string) {
	throwErr(js.DOMException(name, msg))
}

func (c *Context) strOrNull(s string, ok bool) js.Value {
	if !ok {
		return js.Null
	}
	return js.Str(s)
}

func (c *Context) array(items []js.Value) *js.Object {
	return c.realm().NewArray(items...)
}

// nodeList returns a static NodeList of node wrappers.
func (c *Context) nodeList(nodes []*html.Node) js.Value { return c.staticNodeList(nodes) }

func (c *Context) callable(v js.Value) (callable, bool) {
	if isNullish(v) {
		return nil, false
	}
	return assertFunction(v)
}

// ---------------------------------------------------------------------------
// Running JavaScript

// guard runs fn as a top-level JavaScript entry point with a timeout and
// reports uncaught exceptions. The deadline is per page: realms of a page
// share one runtime.
func (c *Context) guard(fn func() (js.Value, error)) (v js.Value, err error) {
	if c.disposed {
		return js.Undefined, errors.New("context disposed")
	}
	p := c.page
	if p.js.frozen.Load() {
		return js.Undefined, errFrozen
	}
	if p.jsDepth == 0 {
		p.turn++
		if p.of == nil { // (a worker may run, or wait, for as long as it likes)
			c.rt.SetDeadline(time.Now().Add(p.b.opts.ScriptTimeout))
		}
		p.js.running.Store(c.rt)
		if p.js.frozen.Load() { // frozen meanwhile: stop at once
			c.rt.Interrupt(p.whyFrozen())
		}
	}
	p.jsDepth++
	c.depth++
	popRealm := c.pushRealm(c)
	func() {
		defer catchThrow(&err) // a Go helper threw outside any native
		v, err = fn()
	}()
	popRealm()
	c.depth--
	p.jsDepth--
	if p.jsDepth == 0 {
		c.rt.SetDeadline(time.Time{})
		p.js.running.CompareAndSwap(c.rt, nil)
		c.rt.ClearInterrupt()
	}
	return v, err
}

// Call invokes a JavaScript function as a top-level task and reports
// uncaught exceptions to the page.
func (c *Context) Call(fn callable, this js.Value, args ...js.Value) (js.Value, error) {
	v, err := c.guard(func() (js.Value, error) { return fn(this, args...) })
	if err != nil {
		c.reportException(err)
	}
	return v, err
}

func (c *Context) runScriptSource(src, name string) (js.Value, error) {
	v, err := c.guard(func() (js.Value, error) { return c.realm().RunScript(name, src) })
	if err != nil {
		c.reportException(err)
	}
	return v, err
}

// runClassic keeps the script's name in stack traces even when its base
// for imports differs. See also the string form of setTimeout.
func (c *Context) runClassic(src, name, base string, line, col int, prepared *js.PreparedScript) {
	_, err := c.guard(func() (js.Value, error) {
		return c.realm().RunScriptWithBase(name, src, base, line, col, prepared)
	})
	if err != nil {
		c.reportException(err)
	}
}

// Evaluate runs source in the global scope without reporting exceptions to
// the page. It is meant for automation clients.
func (c *Context) Evaluate(src string) (js.Value, error) {
	defer c.freeEval()()
	return c.guard(func() (js.Value, error) { return c.realm().RunScript("", src) })
}

// CallFunction compiles functionDeclaration and calls it with this and args,
// without reporting exceptions to the page.
func (c *Context) CallFunction(functionDeclaration string, this js.Value, args ...js.Value) (js.Value, error) {
	fnv, err := c.Evaluate("(" + functionDeclaration + "\n)")
	if err != nil {
		return js.Undefined, err
	}
	fn, ok := assertFunction(fnv)
	if !ok {
		return js.Undefined, errors.New("given expression does not evaluate to a function")
	}
	defer c.freeEval()()
	return c.guard(func() (js.Value, error) { return fn(this, args...) })
}

// freeEval lets the automation client's code that is about to run use eval
// whatever the page's policy says, until the function it returns is called.
func (c *Context) freeEval() (end func()) {
	c.evalFree++
	return func() { c.evalFree-- }
}

// adoptForeign returns v as seen from c: realms share objects, so only
// another realm's global object needs mapping (to c's WindowProxy).
func (c *Context) adoptForeign(v js.Value) js.Value {
	if o := v.Object(); o != nil {
		if d := c.page.globals[o]; d != nil && d != c {
			return c.importValue(d, v)
		}
	}
	return v
}

func (c *Context) reportException(err error) {
	var thrown error // a throwing getter on the reported value
	defer catchThrow(&thrown)
	if c.disposed {
		return
	}
	var ex *js.Exception
	var intr *js.InterruptedError
	switch {
	case errors.As(err, &intr):
		if intr.Value() == interruptDisposed {
			c.page.log.Debug("script stopped", "reason", intr.Value(), "url", c.url.String())
			return
		}
		c.page.log.Warn("script interrupted", "reason", intr.Value(), "url", c.url.String())
		c.page.emit(ExceptionEvent{Context: c, Message: fmt.Sprint("Script interrupted: ", intr.Value())})
		return
	case errors.As(err, &ex):
		val := c.adoptForeign(ex.Value())
		msg := ex.Error()
		file, line, col := errorPosition(ex.String())
		prefix := ""
		if f, l, col1, ok := ex.SyntaxLocation(); ok {
			// A script that did not compile: Chrome reports where in it
			// the error is, in the document when the script is unnamed,
			// and prefixes the message with the context of the DOM call
			// that ran it (not the stack, made before).
			file, line, col = f, l, col1
			if file == "" {
				file = c.url.String()
			}
			prefix = c.callContext()
		}
		if o, ok := asObj(val); ok {
			// The message is read once (a getter may be expensive).
			if m := jsGet(o, "message"); !m.IsUndefined() {
				name := "Error"
				if n := jsGet(o, "name"); !n.IsUndefined() {
					name = toStr(n)
				}
				ms := toStr(m)
				if v8 := prefix + v8Message(ms); v8 != ms {
					_ = o.Set("message", js.Str(v8))
					ms = v8
				}
				msg = name + ": " + ms
			}
		}
		c.page.emit(ExceptionEvent{Context: c, Message: msg, Stack: ex.String(), URL: c.url.String(), Value: val})
		c.dispatchErrorEventAt(msg, val, file, line, col)
	case isThrowable(err):
		// An error a host hook returned (a module fetch's TypeError...).
		var t js.Throwable
		errors.As(err, &t)
		val := t.JSValue(c.realm())
		c.page.emit(ExceptionEvent{Context: c, Message: err.Error(), URL: c.url.String(), Value: val})
		c.dispatchErrorEventAt(err.Error(), val, "", 0, 0)
	default:
		c.page.emit(ExceptionEvent{Context: c, Message: err.Error(), URL: c.url.String()})
		// A compile error: report a SyntaxError object.
		text := err.Error()
		file, line, col := errorPosition(text)
		errVal := js.Str(text)
		if ctor, ok := asObj(jsGet(c.realm().Global(), "SyntaxError")); ok {
			m := strings.TrimPrefix(text, "SyntaxError: ")
			if i := strings.LastIndex(m, " at "); i > 0 && line > 0 {
				m = m[:i]
			}
			if o, err := jsConstruct(ctor.Value(), js.Str(m)); err == nil {
				errVal = o.Value()
				text = "SyntaxError: " + m
			}
		}
		c.dispatchErrorEventAt(text, errVal, file, line, col)
	}
}

func isThrowable(err error) bool {
	var t js.Throwable
	return errors.As(err, &t)
}

func (c *Context) trackRejection(p *js.Object, op js.RejectionOp) {
	var thrown error // a throwing getter on the reported value
	defer catchThrow(&thrown)
	if op != js.RejectionReject {
		// A handler was attached after the rejection: no longer unhandled.
		if c.pendingRejections[p] {
			delete(c.pendingRejections, p)
			return
		}
		c.rejectionHandled(p) // js_events.go: rejectionhandled
		return
	}
	// Report after the current microtask checkpoint, if still unhandled.
	reason := promiseResult(p)
	if c.pendingRejections == nil {
		c.pendingRejections = map[*js.Object]bool{}
	}
	c.pendingRejections[p] = true
	c.post(func() {
		if !c.pendingRejections[p] {
			return
		}
		if c.disposed {
			delete(c.pendingRejections, p)
			return
		}
		// as Chrome reports it (CDP's text and the exception's description):
		// "Uncaught (in promise) TypeError: ...", "... undefined", "...
		// XMLHttpRequest"
		msg := "Uncaught (in promise) "
		if o, ok := asObj(reason); ok {
			if m := jsGet(o, "message"); !m.IsUndefined() {
				if n := jsGet(o, "name"); !n.IsUndefined() && toStr(n) != "" {
					msg += toStr(n) + ": "
				}
				msg += toStr(m)
			} else {
				msg += o.ConstructorName()
			}
		} else {
			msg += toStr(reason)
		}
		ev := c.newEventObject("PromiseRejectionEvent", "unhandledrejection", false, true)
		c.setEventField(ev, "reason", reason)
		c.setEventField(ev, "promise", p)
		c.dispatch(c.window(), ev)
		if c.pendingRejections[p] { // still unhandled after the listeners
			c.markRejectionOutstanding(p) // js_events.go
		}
		delete(c.pendingRejections, p)
		if !c.events.Get(ev).defaultPrevented {
			c.page.emit(ExceptionEvent{Context: c, Message: msg, URL: c.url.String(), Value: reason})
		}
	})
}

func (c *Context) installBinding(name string) {
	page := c.page
	fn := func(call *js.Call) (js.Value, error) {
		payload := call.String(0)
		page.emit(BindingCalledEvent{Context: c, Name: name, Payload: payload})
		return js.Undefined, nil
	}
	_ = c.window().Set(name, newFn(c.realm(), "", fn))
}

// ---------------------------------------------------------------------------
// Timers

type jsTimer struct {
	id       int
	when     time.Time
	due      time.Time // when a script's timer would run were it not throttled (throttleTimers)
	interval time.Duration
	repeat   bool
	script   bool // set by a script
	quiet    bool // one that does not keep the page busy (WaitIdle)
	fn       js.Value
	args     []js.Value
	run      func() // instead of fn
	seq      int
	index    int
}

type timerQueue []*jsTimer

func (q timerQueue) Len() int           { return len(q) }
func (q timerQueue) Less(i, j int) bool { return q[i].before(q[j]) }

func (t *jsTimer) before(o *jsTimer) bool {
	if t.when.Equal(o.when) {
		return t.seq < o.seq
	}
	return t.when.Before(o.when)
}
func (q timerQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].index = i
	q[j].index = j
}
func (q *timerQueue) Push(x any) {
	t := x.(*jsTimer)
	t.index = len(*q)
	*q = append(*q, t)
}
func (q *timerQueue) Pop() any {
	old := *q
	n := len(old)
	t := old[n-1]
	old[n-1] = nil
	t.index = -1
	*q = old[:n-1]
	return t
}

var seqCounter atomic.Int64

// addTimer has fn called after delay, for the browser's own needs. Its id is
// negative: pages clear ranges of timer ids, which must not reach the
// browser's own timers, and count on theirs following each other.
func (c *Context) addTimer(fn js.Value, delay time.Duration, repeat bool, args []js.Value) int {
	c.taskSeq--
	return c.newTimer(c.taskSeq, fn, delay, repeat, args)
}

func (c *Context) newTimer(id int, fn js.Value, delay time.Duration, repeat bool, args []js.Value) int {
	if delay < 0 {
		delay = 0
	}
	if repeat && delay < 4*time.Millisecond {
		delay = 4 * time.Millisecond
	}
	t := &jsTimer{id: id, when: time.Now().Add(delay), interval: delay, repeat: repeat, fn: fn, args: args, seq: int(seqCounter.Add(1))}
	c.timerMap[t.id] = t
	heap.Push(&c.timers, t)
	if repeat {
		c.liveIntervals++
	}
	return t.id
}

// addScriptTimer adds a script's timer, which a hidden page runs less often.
func (c *Context) addScriptTimer(fn js.Value, delay time.Duration, repeat bool, args []js.Value) int {
	c.timerSeq++
	id := c.newTimer(c.timerSeq, fn, delay, repeat, args)
	t := c.timerMap[id]
	t.script, t.due = true, t.when
	if fn.IsString() {
		base := c.rt.ScriptReferrer()
		t.run = func() { c.runClassic(toStr(fn), "", base, 0, 0, nil) }
	}
	if c.page.throttled {
		t.when = c.throttled(t.due)
		heap.Fix(&c.timers, t.index)
	}
	return id
}

// addTask runs run at the time at, on the event loop.
func (c *Context) addTask(at time.Time, run func()) int {
	c.taskSeq--
	t := &jsTimer{id: c.taskSeq, when: at, run: run, seq: int(seqCounter.Add(1))}
	c.timerMap[t.id] = t
	heap.Push(&c.timers, t)
	return t.id
}

// queueTask runs fn as a task of its own after delay, in the order of the
// timers: what it throws is reported, and the microtasks it queued follow.
func (c *Context) queueTask(delay time.Duration, fn func()) int {
	return c.addTask(time.Now().Add(delay), func() {
		if c.disposed {
			return
		}
		c.page.turn++
		if err := c.runGo(fn); err != nil {
			c.reportException(err)
		}
		c.microtaskCheckpoint()
	})
}

// runGo runs fn, returning what a helper in it throws.
func (c *Context) runGo(fn func()) (err error) {
	defer c.pushRealm(c)()
	defer catchThrow(&err)
	fn()
	return nil
}

// throttleEpoch is what throttled timers' whole seconds count from: every
// page's run together, so that the process sleeps in between.
var throttleEpoch = time.Now()

// throttled is when a script's timer due at due runs.
func (c *Context) throttled(due time.Time) time.Time {
	if !c.page.throttled || c.worker != nil || c.page.audible() {
		return due
	}
	return throttleEpoch.Add((due.Sub(throttleEpoch) + timerThrottle - 1) / timerThrottle * timerThrottle)
}

// retimeTimers applies a change of the page's throttling to the timers
// that wait.
func (c *Context) retimeTimers() {
	for _, t := range c.timers {
		if t.script {
			t.when = c.throttled(t.due)
		}
	}
	heap.Init(&c.timers)
}

// maxLiveIntervals caps a document's live setInterval timers: a runaway
// page can't make the browser spin on thousands of them.
const maxLiveIntervals = 2048

func (c *Context) clearTimer(id int) {
	t := c.timerMap[id]
	if t == nil {
		return
	}
	delete(c.timerMap, id)
	if t.repeat {
		c.liveIntervals--
	}
	if t.index >= 0 && t.index < len(c.timers) && c.timers[t.index] == t {
		heap.Remove(&c.timers, t.index)
	}
}

// nextBusyTimer returns the delay until the next timer that keeps the page
// busy, or an idle callback.
func (c *Context) nextBusyTimer() (time.Duration, bool) {
	if c.disposed {
		return 0, false
	}
	if len(c.idle.waiting) > 0 {
		return 0, true
	}
	var first *jsTimer
	for _, t := range c.timers {
		if !t.quiet && (first == nil || t.when.Before(first.when)) {
			first = t
		}
	}
	if first == nil {
		return 0, false
	}
	return max(time.Until(first.when), 0), true
}

// PendingTimers returns the number of scheduled timers.
func (c *Context) PendingTimers() int { return len(c.timers) }

// runTimer runs c's first timer.
func (c *Context) runTimer() {
	t := heap.Pop(&c.timers).(*jsTimer)
	if t.repeat {
		t.when = time.Now().Add(t.interval)
		if t.script {
			t.due = t.when
			t.when = c.throttled(t.due)
		}
		t.seq = int(seqCounter.Add(1))
		heap.Push(&c.timers, t)
	} else {
		delete(c.timerMap, t.id)
	}
	if t.run != nil {
		t.run()
	} else if fn, ok := c.callable(t.fn); ok {
		_, _ = c.Call(fn, c.window().Value(), t.args...)
	} else if !isNullish(t.fn) {
		c.runScriptSource(toStr(t.fn), "")
	}
}

// ---------------------------------------------------------------------------
// Microtasks

// queueMicrotask queues a microtask implemented in Go. It runs at the next
// microtask checkpoint: when the script running now returns, at a script
// end tag the parser reaches, or at the end of the task (Page.runTask), not
// right away when no script runs (the parser inserting nodes).
func (c *Context) queueMicrotask(fn func()) {
	if c.helpers.queueMicrotask == nil || c.realmIfMade == nil {
		fn()
		return
	}
	c.realm().EnqueueJob(func() error { fn(); return nil })
}
