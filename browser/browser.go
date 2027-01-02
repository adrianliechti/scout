// Package browser implements a web browser in pure Go.
//
// Documents are trees of package html, scripts run in package js, and the
// DOM is exposed to them through hand-written bindings; package layout lays
// documents out and package paint draws them. ENGINE.md describes how the
// parts work together.
package browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/layout/font"
)

// DefaultUserAgent is used when Options.UserAgent is empty.
const DefaultUserAgent = scout.UserAgent

// Options configure a Browser.
type Options struct {
	UserAgent string
	// AllowFileURLs enables file: navigations and local subresources.
	// Use only for trusted local content. These reads access the host
	// filesystem directly, bypassing HTTPClient.
	AllowFileURLs bool
	// AllowFileDocument may grant an individual file URL for a top-level
	// user navigation, e.g. a document the OS asked this app to open.
	// By itself this grants no subresource, frame or script access.
	AllowFileDocument func(rawURL string) bool
	// AllowFileDocumentImages lets an HTML or XHTML document granted by
	// AllowFileDocument display images from its directory and below.
	// Scripts cannot read their bytes or the pixels drawn to a canvas.
	AllowFileDocumentImages bool
	// Developer optionally supplies the desktop browser’s live developer settings.
	Developer *DeveloperSettings
	// FilePicker handles user-activated HTML file and directory inputs.
	// With nil, no chooser opens. It is independent of AllowFileURLs.
	FilePicker FilePicker

	// Autofill has the saved logins, cards and addresses that forms offer to
	// fill in, on pages with popups (Page.ShowPopups). Nil offers none.
	Autofill AutofillProvider
	// Download handles user-initiated downloads on a separate goroutine.
	// The context is canceled when the browser closes. With nil, downloads
	// are disabled and the browser never prompts for a destination.
	Download func(context.Context, Download) error
	// NavigationTimeout bounds fetching a document and running its scripts.
	NavigationTimeout time.Duration
	// ScriptTimeout bounds a single synchronous run of JavaScript, 30
	// seconds without one. (Pages compute for seconds, as with maps of the
	// world, and an interpreter takes longer than Chrome.)
	ScriptTimeout time.Duration
	// HTTPClient overrides the default client. Its Jar is used for cookies.
	HTTPClient *http.Client
	// Transport, when HTTPClient is nil, is the round tripper of the default
	// client (tests use it to serve pages in-process).
	Transport http.RoundTripper
	// TLS configures the default transport. A supplied HTTPClient or
	// Transport manages its own TLS settings.
	TLS    TLSConfig
	Logger *slog.Logger
	// ContentBlocker optionally blocks subresources and hides elements
	// according to filter lists. With nil, no content is filtered.
	ContentBlocker *ContentBlocker
	// Hooks are the application's rules for what pages do: the requests
	// they make, copying and pasting, printing, downloads, uploads and
	// screenshots. See Hooks.
	Hooks Hooks
	// ViewportWidth/Height are reported to scripts (window.innerWidth...).
	ViewportWidth, ViewportHeight int
	// Languages are the preferred languages (navigator.languages and
	// Accept-Language); default en-US, en. See Profile.
	Languages []string
	// Device is what pages may learn of the computer the browser runs on:
	// its processor cores, memory and system version. By default scout
	// presents a common one, so that pages don't learn about the server
	// it runs on. A browser that a person uses at their computer, as any
	// other, tells what it is. See Device and Page.SetWindow.
	Device *Device
	// SkipStylesheets disables fetching <link rel=stylesheet> and @import
	// sheets: links fire load without a sheet.
	SkipStylesheets bool
	// TimeZone is the IANA time zone pages see (Date, Intl), e.g.
	// "Europe/Zurich"; empty means the host's. See Page.SetTimeZone.
	TimeZone string
	// LoadImages fetches <img> sources, so that load/error reflect the
	// response and naturalWidth/Height the image's header. By default
	// images are not fetched: they fire load with no natural size
	// (html_image.go).
	LoadImages bool
	// WebGPU opens a driver per adapter. The default is software, or
	// Metal with software fallback on Apple silicon with the metal tag.
	// Return a gpu.ComputeDriver, nil for software, or an error to decline
	// an adapter. The same factory supplies WebGL unless overridden.
	WebGPU func() (gpu.Driver, error)
	// WebGL overrides the driver factory for WebGL contexts only.
	// An error prevents context creation.
	WebGL func() (gpu.Driver, error)
	// LoadFonts fetches the web fonts of @font-face rules when layout first
	// sets text in them, as Chrome does, and the document's load event
	// waits for them. By default fonts are fetched when the page is
	// painted (screenshots, Compositor, Renderer), and layout measures
	// text in the embedded fallback fonts until then (fonts.go).
	LoadFonts bool
	// SystemFonts sets text in the fonts of the computer the browser runs
	// on that a page's font-family lists name, and the generic families in
	// the ones Chrome takes there, as a browser that a person uses at their
	// computer does. By default pages find the embedded fonts only, whose
	// metrics are Arial's, Times New Roman's and Courier New's: they look
	// the same everywhere.
	SystemFonts bool
	// Video and Audio say what the media elements play: the types and
	// codecs that canPlayType, MediaSource.isTypeSupported and
	// navigator.mediaCapabilities take. Media of those types load and
	// play: a page's MediaHost decodes and presents them, and without one
	// they play silently, on their clock. With neither, no media play: a
	// media element's resource fails to load, as in a browser that
	// decodes nothing. ChromeVideo and ChromeAudio answer as Chrome does.
	Video *VideoPlayer
	Audio *AudioPlayer
	// WebRTC enables Scout's native ICE and secure media transport.
	WebRTC bool
	// MediaCapture supplies camera and microphone input. A nil provider
	// makes navigator.mediaDevices report no attached capture devices.
	MediaCapture MediaCapture
	// MediaSettings optionally restricts WebRTC and MediaCapture at run
	// time. Browsers sharing these settings see the same user choices.
	MediaSettings *MediaSettings
	// WebMCP exposes document.modelContext and its interfaces, with which a
	// page offers tools to an agent. Chrome keeps WebMCP behind a flag, so
	// by default pages do not see it.
	WebMCP bool
	// Cache, if not nil, is where the HTTP cache keeps the responses it
	// may reuse, as a browser's disk cache does: a later request for
	// them, from any page of the browser, is answered from it while they
	// are fresh, or once the server confirmed them (a 304 to a conditional
	// request). DirCache keeps them in a directory, across runs;
	// MemoryCache keeps them in memory. With nil, every request goes to
	// the network. See httpcache.go.
	Cache CacheFS
	// CacheSize bounds the HTTP cache, in bytes (default 256 MiB): past
	// it, the responses used least recently are removed.
	CacheSize int64
	// Storage, if not nil, is where the browser keeps what pages store
	// across runs, as a browser's profile does: the cookies that have an
	// expiry, and each origin's localStorage, IndexedDB databases, Cache
	// API caches and origin private file system. What a page changes is
	// written within a second, and when the browser closes. A DirCache
	// keeps them in a directory (use another than the Cache's); with nil
	// they last as long as the browser. A directory-backed Storage
	// keeps OPFS files on disk. With only a directory-backed Cache,
	// OPFS uses temporary files there until Close. See profile.go.
	Storage CacheFS
	// PrefersDark makes the preferred color scheme of new pages dark
	// (prefers-color-scheme: dark), as an operating system in dark mode
	// does: pages that support it (color-scheme, <meta
	// name=color-scheme>) render in dark. The default is light, as
	// Chrome's. See Page.SetPrefersDark.
	PrefersDark bool
}

// Browser holds state shared by its pages: the HTTP client, cookies and
// localStorage.
type Browser struct {
	opts          Options
	downloadCtx   context.Context
	stopDownloads context.CancelFunc
	client        *http.Client
	jar           *CookieJar     // the cookie store of the default client (cookies.go)
	transport     *tlsTransport  // only the pools owned by this browser
	cache         *httpCache     // nil without Options.Cache (httpcache.go)
	preflights    preflightCache // cors.go
	profile       *profile       // nil without Options.Storage (profile.go)
	log           *slog.Logger

	mu       sync.Mutex
	origins  map[string]*originStorage // by origin: localStorage, IndexedDB, OPFS (storage.go)
	sw       swRegistry                // service workers (serviceworker.go)
	locks    map[string]*lockManager   // by storage key (web_locks.go)
	workers  workerGroup               // the web workers of all tabs (worker_page.go)
	wasm     *wasmStore                // WebAssembly runtime (wasm.go)
	pages    map[string]*Page
	contexts map[string]bool
	mediaKey []byte             // per-browser key for origin-scoped capture device identifiers
	shared   browserShared      // clipboard and permissions
	blobs    blobStore          // blob_urls.go
	fonts    fontCache          // web fonts loaded, by URL (fonts.go)
	hints    map[string]hintSet // the client hints origins asked for (client_hints.go)
	hsts     *hstsStore         // the hosts to reach over https only (hsts.go)

	automated atomic.Bool // SetAutomated
}

// SetAutomated tells pages, in navigator.webdriver, whether a program drives
// the browser rather than a person. The packages cdp, webdriver and agent
// set it for the browsers they drive.
func (b *Browser) SetAutomated(on bool) { b.automated.Store(on) }

// New creates a Browser.
func New(opts Options) *Browser {
	go preparePolyfill() // while the first page's document is on its way
	if opts.WebGPU == nil {
		opts.WebGPU = defaultGPU
	}
	if opts.WebGL == nil {
		opts.WebGL = opts.WebGPU
	}
	if opts.SystemFonts {
		go font.Installed("") // (finds them)
	}
	if opts.UserAgent == "" {
		opts.UserAgent = DefaultUserAgent
	}
	if opts.NavigationTimeout == 0 {
		opts.NavigationTimeout = 30 * time.Second
	}
	if opts.ScriptTimeout == 0 {
		opts.ScriptTimeout = 30 * time.Second
	}
	if opts.ViewportWidth == 0 {
		opts.ViewportWidth = 1920
	}
	if opts.ViewportHeight == 0 {
		opts.ViewportHeight = 1080
	}
	if opts.Logger == nil && os.Getenv("SCOUT_LOG") != "" {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	var transport *http.Transport
	var jar *CookieJar
	client := opts.HTTPClient
	hsts := &hstsStore{}
	if client != nil {
		cl := *client
		cl.Transport = &hstsTransport{next: cl.Transport, store: hsts}
		client = &cl
	} else {
		client = &http.Client{Timeout: opts.NavigationTimeout, Transport: opts.Transport}
		if tr, ok := http.DefaultTransport.(*http.Transport); ok && opts.Transport == nil {
			// A large module graph can otherwise open hundreds of sockets
			// at once and overwhelm an HTTP/1.1 server's accept queue.
			transport = tr.Clone()
			transport.MaxConnsPerHost = 6
			transport.MaxIdleConnsPerHost = transport.MaxConnsPerHost
			opts.TLS.configure(transport)
			if ask := opts.Hooks.Connect; ask != nil {
				guardConnections(transport, ask)
			}
			client.Transport = codingTransport{transport}
		}
		// Cookies travel as raw headers (cookies.go), past net/http's
		// cookie parsing.
		jar = newCookieJar()
		client.Transport = &cookieTransport{next: &hstsTransport{next: client.Transport, store: hsts}, jar: jar}
	}
	siteData := &siteDataTransport{next: client.Transport}
	client.Transport = siteData
	var cache *httpCache
	if opts.Cache != nil {
		// above the cookies: a response from the cache sets none
		cache = newHTTPCache(opts.Cache, opts.CacheSize)
		cache.log = opts.Logger
		next := client.Transport
		if next == nil {
			next = http.DefaultTransport
		}
		cl := *client
		cl.Transport = &cacheTransport{cache: cache, next: next}
		client = &cl
	}
	downloadCtx, stopDownloads := context.WithCancel(context.Background())
	b := &Browser{
		downloadCtx:   downloadCtx,
		stopDownloads: stopDownloads,
		opts:          opts,
		client:        client,
		jar:           jar,
		cache:         cache,
		log:           opts.Logger,
		origins:       map[string]*originStorage{},
		pages:         map[string]*Page{},
		contexts:      map[string]bool{},
		hsts:          hsts,
	}
	siteData.b = b
	if transport != nil {
		b.transport = &tlsTransport{
			base: transport, next: client.Transport, hsts: hsts, jar: jar, b: b,
			allowed: make(map[string]*http.Transport),
		}
		for _, exception := range opts.TLS.Exceptions {
			b.transport.allow(exception)
		}
		client.Transport = b.transport
	}
	if opts.MediaCapture != nil {
		b.mediaKey = randomBytes(32)
	}
	if opts.Storage != nil {
		b.profile = openProfile(b, opts.Storage)
	}
	return b
}

// Options returns the browser's effective options for a new document.
func (b *Browser) Options() Options {
	o := b.opts
	if o.MediaSettings != nil {
		network, capture := o.mediaAccess()
		o.WebRTC = network != nil
		if capture == nil {
			o.MediaCapture = nil
		}
	}
	return o
}

// Client returns the HTTP client used for all requests.
func (b *Browser) Client() *http.Client { return b.client }

// Pages lists the open pages.
func (b *Browser) Pages() []*Page {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]*Page, 0, len(b.pages))
	for _, p := range b.pages {
		out = append(out, p)
	}
	return out
}

// Page returns the open page with the given id.
func (b *Browser) Page(id string) *Page {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pages[id]
}

// Close cancels active downloads, closes every page and writes what the
// pages stored to Options.Storage.
func (b *Browser) Close() {
	b.stopDownloads()
	if b.cache != nil {
		b.cache.close()
	}
	for _, p := range b.Pages() {
		p.Close()
	}
	b.sw.mu.Lock()
	hosts := b.sw.hosts
	b.sw.hosts, b.sw.closed = nil, true
	b.sw.mu.Unlock()
	for _, p := range hosts {
		p.Close()
	}
	stopAll(b.workers.running(), closeWait) // (those that outlive their tabs)
	if b.transport != nil {
		b.transport.close()
	}
	if b.profile != nil {
		b.profile.close() // (what the pages stored last)
	}
	b.mu.Lock()
	for _, s := range b.origins {
		s.closeOPFS()
	}
	b.mu.Unlock()
}

// storageFor is the localStorage area of a storage key.
func (b *Browser) storageFor(key string) *storageArea { return b.originStorage(key).local }

func newID() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

// storageArea is a Web Storage area. It is shared between pages, hence the lock.
type storageArea struct {
	mu    sync.Mutex
	keys  []string
	items map[string]string
	edits int64 // changes, for a profile to write (profile.go)
}

func newStorageArea() *storageArea { return &storageArea{items: map[string]string{}} }

func (s *storageArea) get(k string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[k]
	return v, ok
}

func (s *storageArea) set(k, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[k]; !ok {
		s.keys = append(s.keys, k)
	}
	s.items[k] = v
	s.edits++
}

func (s *storageArea) remove(k string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[k]; !ok {
		return
	}
	delete(s.items, k)
	for i, key := range s.keys {
		if key == k {
			s.keys = append(s.keys[:i], s.keys[i+1:]...)
			break
		}
	}
	s.edits++
}

func (s *storageArea) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.keys) == 0 {
		return
	}
	s.keys = nil
	s.items = map[string]string{}
	s.edits++
}

func (s *storageArea) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.keys...)
}
