// Package cdp exposes a scout browser over the Chrome DevTools Protocol so
// that Puppeteer, Playwright (connectOverCDP), chromedp and similar clients
// can drive it.
package cdp

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// Options configures a Server.
type Options struct {
	// AllowOrigins lists Origin header values accepted for WebSocket
	// connections ("*" allows all). Requests without an Origin header (as
	// sent by Node, Go and Python clients) are always accepted. Browsers
	// send an Origin, so this keeps web pages from driving scout.
	AllowOrigins []string
	// AllowHosts lists extra Host header values accepted besides IP
	// addresses and localhost (protects against DNS rebinding).
	AllowHosts []string
	Logger     *slog.Logger
	// Trace, if set, receives every protocol message ("<-" in, "->" out).
	Trace func(dir string, msg []byte)
}

// Server is a CDP endpoint for one browser.
type Server struct {
	b      *browser.Browser
	opts   Options
	log    *slog.Logger
	id     string
	start  time.Time
	mu     sync.Mutex
	conns  map[*Conn]bool
	tgts   map[string]*target
	order  []string
	bctxs  map[string]bool
	defCtx string
}

// NewServer wraps b. Existing pages of b become targets, and pages learn that
// b is automated (Browser.SetAutomated).
func NewServer(b *browser.Browser, opts Options) *Server {
	b.SetAutomated(true)
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{
		b:      b,
		opts:   opts,
		log:    opts.Logger,
		id:     randomID(),
		start:  time.Now(),
		conns:  map[*Conn]bool{},
		tgts:   map[string]*target{},
		bctxs:  map[string]bool{},
		defCtx: randomID(),
	}
	for _, p := range b.Pages() {
		s.addTarget(p, "")
	}
	return s
}

// ListenAndServe serves CDP on addr (for example 127.0.0.1:9222) until ctx
// is done.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve serves CDP on ln until ctx is done.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = hs.Close()
	}()
	err := hs.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// ServeHTTP implements the /json endpoints and the WebSocket endpoints.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		http.Error(w, "Host header is specified and is not an IP address or localhost.", http.StatusForbidden)
		return
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case path == "/json/version":
		writeJSON(w, map[string]any{
			"Browser":              s.product() + " (Scout/0.1)",
			"Protocol-Version":     "1.3",
			"User-Agent":           s.b.Options().UserAgent,
			"V8-Version":           "0.0",
			"WebKit-Version":       "537.36",
			"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/" + s.id,
		})
	case path == "/json" || path == "/json/list":
		var out []map[string]any
		for _, t := range s.targets() {
			out = append(out, s.jsonTarget(t, r.Host))
		}
		if out == nil {
			out = []map[string]any{}
		}
		writeJSON(w, out)
	case path == "/json/new":
		if r.Method != http.MethodPut && r.Method != http.MethodGet {
			http.Error(w, "Using unsafe HTTP verb", http.StatusMethodNotAllowed)
			return
		}
		u := r.URL.RawQuery
		if u == "" {
			u = "about:blank"
		}
		t := s.createTarget(u, "")
		writeJSON(w, s.jsonTarget(t, r.Host))
	case strings.HasPrefix(path, "/json/close/"):
		if t := s.target(strings.TrimPrefix(path, "/json/close/")); t != nil {
			s.closeTarget(t)
			io.WriteString(w, "Target is closing")
			return
		}
		http.Error(w, "No such target id", http.StatusNotFound)
	case strings.HasPrefix(path, "/json/activate/"):
		io.WriteString(w, "Target activated")
	case path == "/json/protocol":
		writeJSON(w, map[string]any{"version": map[string]string{"major": "1", "minor": "3"}, "domains": []any{}})
	case strings.HasPrefix(path, "/devtools/browser"):
		s.serveWS(w, r, nil)
	case strings.HasPrefix(path, "/devtools/page/"):
		t := s.target(strings.TrimPrefix(path, "/devtools/page/"))
		if t == nil {
			http.Error(w, "No such target id", http.StatusNotFound)
			return
		}
		s.serveWS(w, r, t)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) hostAllowed(host string) bool {
	if host == "" {
		return true
	}
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" || net.ParseIP(h) != nil {
		return true
	}
	for _, a := range s.opts.AllowHosts {
		if strings.EqualFold(a, h) || strings.EqualFold(a, host) {
			return true
		}
	}
	return false
}

func (s *Server) originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	for _, a := range s.opts.AllowOrigins {
		if a == "*" || strings.EqualFold(a, origin) {
			return true
		}
	}
	return false
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request, t *target) {
	origin := r.Header.Get("Origin")
	if !s.originAllowed(origin) {
		msg := fmt.Sprintf("Rejected an incoming WebSocket connection from the %s origin. Use the --allow-origin=%s flag to allow connections from this origin or --allow-origin=* to allow all origins.", origin, origin)
		http.Error(w, msg, http.StatusForbidden)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	ws.SetReadLimit(256 << 20)
	c := newConn(s, ws)
	s.mu.Lock()
	s.conns[c] = true
	s.mu.Unlock()
	if t != nil {
		c.root = c.newSession("", t)
	} else {
		c.root = c.newSession("", nil)
	}
	c.run(r.Context())
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

func (s *Server) jsonTarget(t *target, host string) map[string]any {
	info := t.info()
	return map[string]any{
		"description":          "",
		"devtoolsFrontendUrl":  "",
		"id":                   t.id,
		"title":                info["title"],
		"type":                 "page",
		"url":                  info["url"],
		"webSocketDebuggerUrl": "ws://" + host + "/devtools/page/" + t.id,
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	if json.MarshalWrite(w, v, wire.Encode, jsontext.WithIndent("   ")) == nil {
		_, _ = io.WriteString(w, "\n")
	}
}

// ---------------------------------------------------------------------------
// Targets

func (s *Server) targets() []*target {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*target, 0, len(s.order))
	for _, id := range s.order {
		if t := s.tgts[id]; t != nil {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) target(id string) *target {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tgts[id]
}

func (s *Server) connections() []*Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Conn, 0, len(s.conns))
	for c := range s.conns {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

func (s *Server) addTarget(p *browser.Page, opener string) *target {
	t := newTarget(s, p, opener)
	s.mu.Lock()
	s.tgts[t.id] = t
	s.order = append(s.order, t.id)
	s.mu.Unlock()
	return t
}

// createTarget opens a page, announces it to discovering/auto-attaching
// connections and starts loading url.
func (s *Server) createTarget(url, browserContextID string) *target {
	return s.createTargetOpener(url, "", browserContextID, "", browser.Sandbox{})
}

// createTargetOpener creates a target for a page of an origin that opens url
// ("": for the client), with the sandbox that the page gives it.
func (s *Server) createTargetOpener(url, origin, browserContextID, opener string, sandbox browser.Sandbox) *target {
	p := s.b.NewPageInContext(browserContextID)
	p.SetSandbox(sandbox)
	t := s.addTarget(p, opener)
	for _, c := range s.connections() {
		c.targetCreated(t)
	}
	if url != "" && url != "about:blank" {
		p.StartNavigationFrom(origin, url, "", func(string, error) {})
	}
	return t
}

func (s *Server) closeTarget(t *target) {
	s.mu.Lock()
	if s.tgts[t.id] == nil {
		s.mu.Unlock()
		return
	}
	delete(s.tgts, t.id)
	for i, id := range s.order {
		if id == t.id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
	t.close()
	for _, c := range s.connections() {
		c.targetDestroyed(t)
	}
}

func (s *Server) browserContextOf(id string) string {
	if id == "" {
		return s.defCtx
	}
	return id
}

// monotonic returns CDP's monotonic timestamp (seconds).
func (s *Server) monotonic() float64 { return time.Since(s.start).Seconds() }

func wallTime(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// BrowserID is the id in the browser WebSocket URL.
func (s *Server) BrowserID() string { return s.id }

// product is the browser version CDP clients see, e.g.
// "Chrome/143.0.7499.192": the Chrome version of the configured user agent,
// or of scout.ChromeUserAgent when that is not a Chromium user agent.
func (s *Server) product() string {
	prof := browser.DeriveProfile(s.b.Options().UserAgent, nil, 0, 0)
	if !prof.Chromium {
		prof = browser.DeriveProfile(scout.ChromeUserAgent, nil, 0, 0)
	}
	return "Chrome/" + prof.FullVersion
}
