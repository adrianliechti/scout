package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"syscall"
	"time"
)

// Hooks are an application's own rules for what pages do: each function is
// asked before the browser does something, and an error it returns keeps it
// from happening. Copy, Paste and Upload may also change what goes through.
// A nil function allows everything.
//
// Request and Connect are called from network goroutines, several at a time; Download
// from the goroutine of the download; the others on the page's event loop.
// The page waits meanwhile, so they should return soon and must not call
// methods of a Page.
type Hooks struct {
	// Request is asked about every request over the network or for a local
	// file, whatever makes it: a navigation, a link, a form, a frame, a
	// script, style sheet, image or font, fetch, a beacon, a worker, a
	// WebSocket, a window that opens. It is asked again for each redirect.
	// See also Page.SetRequestFilter, for the rules of one page.
	Request func(RequestInfo) error
	// Connect is asked before the browser connects to an address, once the
	// name of a host is resolved: a rule for addresses holds whatever name
	// a site gives them. Through a proxy of the environment it is not
	// asked: the proxy connects. Options.HTTPClient and Options.Transport
	// connect by themselves.
	Connect func(netip.AddrPort) error
	// Copy is asked before a page's data goes to the clipboard: the
	// selection the user copies or cuts, what a page sets in a copy event,
	// and what scripts write (navigator.clipboard,
	// document.execCommand("copy")). It returns what goes there. With an
	// error, or without any data, the clipboard keeps what it has and
	// nothing is cut.
	Copy func(ActionSource, ClipboardItem) (ClipboardItem, error)
	// Paste is asked before a page gets the clipboard's data: what the
	// user pastes, and what scripts read (navigator.clipboard). It returns
	// what the page gets. With an error nothing is pasted.
	Paste func(ActionSource, ClipboardItem) (ClipboardItem, error)
	// Print is asked when a page calls window.print(), before the
	// PrintEvent, and before an image that is for printing is made
	// (ScreenshotOptions.Print).
	Print func(ActionSource) error
	// Download is asked before Options.Download gets a file.
	Download func(DownloadInfo) error
	// Upload is asked before a file input gets files, of the user's choice
	// or an automation client's. It returns those that it gets. With an
	// error the input keeps those it has.
	Upload func(ActionSource, []InputFile) ([]InputFile, error)
	// Screenshot is asked before an image of the page is made
	// (Page.Screenshot, Page.ScreenshotImage). A Compositor and a
	// Renderer, which show the page in a window, are not.
	Screenshot func(ActionSource) error
}

// ErrBlocked is the error of what a hook, a page's request filter or a
// content blocker does not allow. It wraps the error that the hook gave.
var ErrBlocked = errors.New("net::ERR_BLOCKED_BY_CLIENT")

func blockedError(err error) error {
	if errors.Is(err, ErrBlocked) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrBlocked, err)
}

// ActionSource is the document that something is done in.
type ActionSource struct {
	PageID string // Page.ID
	// URL and Origin are the document's; Origin is "null" for a sandboxed
	// or data: document. TopURL is that of the page's top-level document,
	// which a frame's document is in.
	URL, Origin, TopURL string
	// UserGesture reports whether the user has just acted in the document.
	UserGesture bool
}

// RequestInfo describes a request.
type RequestInfo struct {
	PageID string // Page.ID
	URL    *url.URL
	Method string
	// Type is that of RequestEvent: Document, Script, Stylesheet, Image,
	// Font, Media, XHR, Fetch, EventSource, WebSocket, Ping, Beacon; or
	// Popup, for a window that opens.
	Type string
	// MainFrame is set for the document of a page or popup window, as
	// opposed to a frame's.
	MainFrame bool
	// Redirect is set when a server sent the request to URL.
	Redirect bool
	// Initiator is the URL of the document that asks, or its origin where
	// its URL says nothing (about:blank); "" when the user does.
	Initiator string
}

// DownloadInfo describes a file that is about to be downloaded.
type DownloadInfo struct {
	// Source is the document that the download comes from: without a URL,
	// the user asked for the file's.
	Source                 ActionSource
	URL, Name, ContentType string
	Size                   int64 // -1: unknown
}

// PrintEvent: the page called window.print(). Scout prints nothing itself.
type PrintEvent struct{ Context *Context }

// actionSource describes c's document. (On the loop.)
func (c *Context) actionSource() ActionSource {
	s := ActionSource{PageID: c.page.tab().ID, URL: c.href(), Origin: c.origin(), TopURL: c.href()}
	if f := c.bctx(); f != nil && f.top().ctx != nil {
		s.TopURL = f.top().ctx.href()
	}
	_, s.UserGesture = c.activationState()
	return s
}

// SetRequestFilter sets a rule for the page's requests, as Hooks.Request is
// for those of all pages: both must allow a request. The service workers
// that the page's documents register follow it too, and a shared worker those
// of all tabs that use it. fn is called from network goroutines; nil allows
// everything.
func (p *Page) SetRequestFilter(fn func(RequestInfo) error) {
	if fn == nil {
		p.requestFilter.Store(nil)
		return
	}
	p.requestFilter.Store(&fn)
}

// allowRequest asks the content blocker and the hooks about r, made for u.
func (p *Page) allowRequest(r *resourceRequest, u *url.URL, redirected bool) error {
	if p.b.opts.ContentBlocker.blocks(r, u) {
		return ErrBlocked
	}
	hook := p.b.opts.Hooks.Request
	var filters []func(RequestInfo) error
	for _, tab := range p.tabs() {
		if f := tab.requestFilter.Load(); f != nil {
			filters = append(filters, *f)
		}
	}
	if hook == nil && filters == nil {
		return nil
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss", "file":
	default:
		return nil // (what the page has already)
	}
	target := *u
	info := RequestInfo{PageID: p.tab().ID, URL: &target, Method: r.method, Type: r.typ, Redirect: redirected,
		MainFrame: r.typ == "Document" && r.dest == "document"}
	if info.Method == "" {
		info.Method = "GET"
	}
	if r.initiator != nil {
		info.Initiator = r.initiator.String()
	}
	for _, filter := range filters {
		if err := filter(info); err != nil {
			return blockedError(err)
		}
	}
	if hook != nil {
		if err := hook(info); err != nil {
			return blockedError(err)
		}
	}
	return nil
}

// refused tells the console and the log that a hook keeps c from doing
// something.
func (c *Context) refused(what string, err error) {
	c.page.log.Debug("refused by the application", "what", what, "url", c.href(), "err", err)
	c.consoleError("The application does not allow this page to " + what + ": " + err.Error())
}

// mayCopy returns what of item, c's, may go to the clipboard: nil for
// nothing.
func (c *Context) mayCopy(item ClipboardItem) ClipboardItem {
	return c.filterClipboard(c.page.b.opts.Hooks.Copy, "copy", item)
}

// mayPaste returns what of the clipboard's item c may get.
func (c *Context) mayPaste(item ClipboardItem) ClipboardItem {
	return c.filterClipboard(c.page.b.opts.Hooks.Paste, "paste", item)
}

func (c *Context) filterClipboard(hook func(ActionSource, ClipboardItem) (ClipboardItem, error), what string, item ClipboardItem) ClipboardItem {
	if hook == nil || len(item) == 0 {
		return item
	}
	item, err := hook(c.actionSource(), item.clone())
	if err != nil {
		c.refused(what, err)
		return nil
	}
	if len(item) == 0 {
		return nil
	}
	return item
}

// mayPrint reports whether c's page may be printed.
func (c *Context) mayPrint() error {
	if hook := c.page.b.opts.Hooks.Print; hook != nil {
		if err := hook(c.actionSource()); err != nil {
			c.refused("print", err)
			return blockedError(err)
		}
	}
	return nil
}

// mayCapture reports whether an image of c's page may be made.
func (c *Context) mayCapture(o ScreenshotOptions) error {
	if o.Print {
		return c.mayPrint()
	}
	if hook := c.page.b.opts.Hooks.Screenshot; hook != nil {
		if err := hook(c.actionSource()); err != nil {
			return blockedError(err)
		}
	}
	return nil
}

// mayUpload returns the files that a file input of c gets.
func (c *Context) mayUpload(files []InputFile) ([]InputFile, error) {
	hook := c.page.b.opts.Hooks.Upload
	if hook == nil || len(files) == 0 {
		return files, nil
	}
	files, err := hook(c.actionSource(), files)
	if err != nil {
		c.refused("upload", err)
		return nil, blockedError(err)
	}
	return files, nil
}

// mayDownload reports whether d may be downloaded.
func (b *Browser) mayDownload(src ActionSource, d *Download) error {
	if hook := b.opts.Hooks.Download; hook != nil {
		if err := hook(DownloadInfo{Source: src, URL: d.URL, Name: d.Name, ContentType: d.ContentType, Size: d.Size}); err != nil {
			b.log.Debug("download refused by the application", "url", d.URL, "name", d.Name, "err", err)
			return blockedError(err)
		}
	}
	return nil
}

// guardConnections has tr ask Hooks.Connect about the addresses it connects
// to, except those of the proxies it uses.
func guardConnections(tr *http.Transport, ask func(netip.AddrPort) error) {
	var proxies sync.Map // host:port
	if proxy := tr.Proxy; proxy != nil {
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			u, err := proxy(req)
			if u != nil {
				port := u.Port()
				if port == "" {
					port = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}[u.Scheme]
				}
				proxies.Store(net.JoinHostPort(u.Hostname(), port), true)
			}
			return u, err
		}
	}
	direct := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	guarded := *direct
	guarded.Control = func(_, address string, _ syscall.RawConn) error {
		addr, err := netip.ParseAddrPort(address)
		if err == nil {
			err = ask(netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()))
		}
		if err != nil {
			return blockedError(err)
		}
		return nil
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, ok := proxies.Load(addr); ok {
			return direct.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
}
