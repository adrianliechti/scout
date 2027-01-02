package browser

import (
	"net/http"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Event is emitted by a Page to its subscribers (see Page.Subscribe).
type Event interface{ pageEvent() }

// NavigationStartedEvent: a cross-document navigation began.
type NavigationStartedEvent struct {
	URL      string
	LoaderID string
}

// NavigationDownloadEvent ends a navigation without committing a document.
type NavigationDownloadEvent struct {
	URL      string
	LoaderID string
}

// NavigationFailedEvent: fetching a document failed.
type NavigationFailedEvent struct {
	URL      string
	LoaderID string
	Err      error
	Sandbox  Sandbox // that Page.OpenHere gave it, for the error page
}

// NavigatedEvent: a new document was committed, or the URL changed within the
// document (SameDocument).
type NavigatedEvent struct {
	URL          string
	LoaderID     string
	Context      *Context
	SameDocument bool
	Status       int
	MimeType     string
}

// LifecycleEvent: init, DOMContentLoaded, load, networkAlmostIdle, networkIdle.
type LifecycleEvent struct {
	Name     string
	LoaderID string
}

// ContextCreatedEvent: a JavaScript realm for a new document is ready.
type ContextCreatedEvent struct{ Context *Context }

// ContextDestroyedEvent: a document was discarded, or a worker ended.
type ContextDestroyedEvent struct{ Context *Context }

// ConsoleEvent: console.* was called. Args are only valid on the event loop of
// Context.Page(), where the subscriber is called: that of a worker isn't the
// page's.
type ConsoleEvent struct {
	Context *Context
	Level   string
	Args    []js.Value
	Text    string
	Time    time.Time
}

// ExceptionEvent: an uncaught exception or unhandled rejection. Value is as
// ConsoleEvent's Args.
type ExceptionEvent struct {
	Context *Context
	Message string
	Stack   string
	URL     string
	Value   js.Value
}

// RequestEvent: a network request is about to be sent.
type RequestEvent struct {
	ID       string
	LoaderID string
	URL      string
	Method   string
	Headers  http.Header
	PostData string
	Type     string // Document, Script, XHR, Fetch, Other
	Time     time.Time

	// Resource Timing attributes a frame navigation or an embedded
	// image to its container.
	// Keep just the document ID, never a reference to the page.
	frameOwnerID, frameDest string
}

// ResponseEvent: response headers were received.
type ResponseEvent struct {
	ID         string
	LoaderID   string
	URL        string
	Status     int
	StatusText string
	Headers    http.Header
	MimeType   string
	Type       string
	Time       time.Time
	timing     timingResponse
}

// RequestFinishedEvent: a request completed (Err == nil) or failed.
type RequestFinishedEvent struct {
	ID   string
	Size int
	Body []byte
	Err  error
	Time time.Time

	download bool // exclude from the embedding document's resource timing
}

// DialogEvent: alert, confirm, prompt or beforeunload was shown. It was
// answered automatically with Accepted/PromptText.
type DialogEvent struct {
	Type, Message, DefaultPrompt string
	URL                          string
	Context                      *Context // the document that opened it
}

// BindingCalledEvent: page script called a function added with AddBinding.
type BindingCalledEvent struct {
	Context *Context
	Name    string
	Payload string
}

// PageClosedEvent: the page was closed.
type PageClosedEvent struct{}

// WindowOpenEvent: page script called window.open or followed target=_blank,
// in a document of Origin. Sandbox is what the window's documents may not
// do. The embedder shows it in a new page, which gets the sandbox first
// (Page.SetSandbox, Page.StartNavigationFrom), or in the same one
// (Page.OpenHere).
type WindowOpenEvent struct {
	URL, Origin string
	Sandbox     Sandbox
	// Window tells the page's windows apart, for WindowNavigatedEvent.
	Window int
	// Background and NewWindow: the user opens a link there, with a modifier
	// key or the middle button: behind the page, or in a window of its own.
	Background, NewWindow bool
}

// WindowNavigatedEvent: a document showed another URL in a window that the
// page opened before (WindowOpenEvent.Window): it named the window again, in
// a link's target or window.open, or set its location. The embedder shows
// URL in the page that it has for the window, or in a new one: it had
// nothing to show for a window that opened without a URL, and the user may
// have closed the page.
type WindowNavigatedEvent struct{ WindowOpenEvent }

// FindEvent: the user's search of the page (Context.Find) has Count matches,
// or more than that (More). The current one is number Index, from 1; it is 0
// without matches. Done: the page went to another document, which ended the
// search.
type FindEvent struct {
	Count, Index int
	More, Done   bool
}

// ContextMenuEvent: the right mouse button opened a context menu over
// Target, an element of Context's document, and no listener canceled the
// contextmenu event. The embedder shows its menu. It is emitted on the event
// loop, while the page handles the mouse input.
type ContextMenuEvent struct {
	Context *Context
	Target  *html.Node
}

// DragStartEvent reports a drag that mouse input started, intercepted
// (Page.InterceptDrags): the strings it carries, and the operations it
// allows, a mask (1 copy, 2 link, 16 move).
type DragStartEvent struct {
	Items      []DragItem
	Operations int
}

// DragItem is a string dragged, and its MIME type.
type DragItem struct{ Type, Data string }

// FrameEvent reports the life of one browsing context of the page: the
// top-level one, a popup or an iframe. The page-level events above only
// cover the top-level document; FrameEvent is for automation protocols that
// track every browsing context (WebDriver BiDi). It is emitted on the event
// loop.
type FrameEvent struct {
	Kind     FrameEventKind
	Frame    Frame
	URL      string
	LoaderID string   // the navigation (document) the event belongs to
	Context  *Context // the document (FrameCreated, FrameCommitted)
	Err      error    // FrameFailed
}

// FrameEventKind is what happened to a browsing context.
type FrameEventKind int

const (
	// FrameCreated: a popup or iframe was created, showing its initial
	// about:blank document (Context).
	FrameCreated FrameEventKind = iota + 1
	// FrameNavigating: a navigation to URL started.
	FrameNavigating
	// FrameFailed: fetching the document failed (Err).
	FrameFailed
	// FrameAborted: the navigation stopped, became a download or was
	// superseded before commit.
	FrameAborted
	// FrameCommitted: a new document (Context) replaced the previous one.
	FrameCommitted
	// FrameFragment: a same-document navigation to a fragment.
	FrameFragment
	// FrameHistoryUpdated: history.pushState or replaceState, or a traversal
	// within the document, changed the URL.
	FrameHistoryUpdated
	FrameDOMContentLoaded
	FrameLoaded
	// FrameDestroyed: a popup or iframe was discarded.
	FrameDestroyed
)

func (DragStartEvent) pageEvent()          {}
func (FrameEvent) pageEvent()              {}
func (NavigationStartedEvent) pageEvent()  {}
func (NavigationDownloadEvent) pageEvent() {}
func (NavigationFailedEvent) pageEvent()   {}
func (NavigatedEvent) pageEvent()          {}
func (LifecycleEvent) pageEvent()          {}
func (ContextCreatedEvent) pageEvent()     {}
func (ContextDestroyedEvent) pageEvent()   {}
func (ConsoleEvent) pageEvent()            {}
func (ExceptionEvent) pageEvent()          {}
func (RequestEvent) pageEvent()            {}
func (ResponseEvent) pageEvent()           {}
func (RequestFinishedEvent) pageEvent()    {}
func (DialogEvent) pageEvent()             {}
func (BindingCalledEvent) pageEvent()      {}
func (PageClosedEvent) pageEvent()         {}
func (WindowOpenEvent) pageEvent()         {}
func (PrintEvent) pageEvent()              {}
func (ContextMenuEvent) pageEvent()        {}
func (FindEvent) pageEvent()               {}
