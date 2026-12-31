// Package webdriver exposes scout over the W3C WebDriver protocols, so that
// Selenium, WebdriverIO, Nightwatch, Puppeteer and other WebDriver clients
// can drive it like they drive chromedriver or geckodriver:
//
//   - WebDriver classic, the HTTP protocol of
//     https://www.w3.org/TR/webdriver2/;
//   - WebDriver BiDi (https://w3c.github.io/webdriver-bidi/) on the same
//     port: a classic session that asks for webSocketUrl: true gets a
//     WebSocket at /session/<id>, and BiDi-only clients connect to /session
//     and send session.new. Browsing context ids are the window handles and
//     node sharedIds are the element ids, so both protocols can drive the
//     same session.
//
// Every session gets its own browser.Browser (cookies, storage and cache are
// not shared between sessions). Window handles are the top-level browsing
// contexts of the session's pages: the pages opened by New Window and the
// popups page scripts open with window.open or target=_blank links.
package webdriver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// Options configures a Server.
type Options struct {
	// Browser holds the defaults for the browsers of new sessions (user
	// agent, viewport, timeouts, transport, logger). Capabilities may
	// override some of them (see Server).
	Browser browser.Options
	// URLBase is a path prefix for every endpoint, e.g. "/wd/hub" for
	// clients written for Selenium Grid (default: none).
	URLBase string
	// MaxSessions limits concurrent sessions (0: no limit).
	MaxSessions int
	// AllowOrigins lists Origin header values accepted ("*" allows all).
	// Requests without an Origin header (as sent by Selenium, WebdriverIO
	// and other clients) are always accepted; browsers send one, so this
	// keeps web pages from driving scout.
	AllowOrigins []string
	// AllowHosts lists extra Host header values accepted besides IP
	// addresses and localhost (protects against DNS rebinding).
	AllowHosts []string
	Logger     *slog.Logger
	// Trace, if set, is called with every WebDriver BiDi message: dir is
	// "<-" for commands received, "->" for responses and events sent.
	Trace func(dir string, msg []byte)
}

// Server is a WebDriver remote end.
type Server struct {
	opts Options
	log  *slog.Logger

	mu       sync.Mutex
	sessions map[string]*Session
}

// NewServer creates a WebDriver server.
func NewServer(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Browser.Logger == nil {
		opts.Browser.Logger = opts.Logger
	}
	opts.URLBase = "/" + strings.Trim(opts.URLBase, "/")
	if opts.URLBase == "/" {
		opts.URLBase = ""
	}
	return &Server{opts: opts, log: opts.Logger, sessions: map[string]*Session{}}
}

// newBrowser creates a browser whose pages learn that it is automated: the
// standard's webdriver-active flag.
func newBrowser(opts browser.Options) *browser.Browser {
	b := browser.New(opts)
	b.SetAutomated(true)
	return b
}

// ListenAndServe serves WebDriver on addr (for example 127.0.0.1:4444)
// until ctx is done.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve serves WebDriver on ln until ctx is done, then ends every session.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = hs.Close()
	}()
	err := hs.Serve(ln)
	s.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close ends every session.
func (s *Server) Close() {
	s.mu.Lock()
	all := make([]*Session, 0, len(s.sessions))
	for _, ss := range s.sessions {
		all = append(all, ss)
	}
	s.sessions = map[string]*Session{}
	s.mu.Unlock()
	for _, ss := range all {
		ss.close()
	}
}

// Sessions returns the number of open sessions.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func (s *Server) session(id string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *Server) removeSession(ss *Session) {
	s.mu.Lock()
	if s.sessions[ss.id] == ss {
		delete(s.sessions, ss.id)
	}
	s.mu.Unlock()
}

// ---------------------------------------------------------------------------
// HTTP

// ServeHTTP dispatches WebDriver commands.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		writeError(w, errorf(errUnknown, "Host header is specified and is not an IP address or localhost"), http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); !s.originAllowed(o) {
		writeError(w, errorf(errUnknown, "requests from origin %s are not allowed (see the allow-origin option)", o), http.StatusForbidden)
		return
	}
	path := r.URL.Path
	if s.opts.URLBase != "" {
		if !strings.HasPrefix(path, s.opts.URLBase+"/") && path != s.opts.URLBase {
			writeErr(w, errorf(errUnknownCommand, "unknown command: %s %s", r.Method, r.URL.Path))
			return
		}
		path = strings.TrimPrefix(path, s.opts.URLBase)
	}
	parts := splitPath(path)
	if s.serveBiDi(w, r, parts) {
		return
	}
	rt, params, methodOK := match(r.Method, parts)
	if rt == nil {
		if methodOK {
			writeErr(w, errorf(errUnknownMethod, "unknown method %s for %s", r.Method, r.URL.Path))
		} else {
			writeErr(w, errorf(errUnknownCommand, "unknown command: %s %s", r.Method, r.URL.Path))
		}
		return
	}
	req := &request{params: params, http: r}
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, 512<<20))
		if err != nil {
			writeErr(w, errorf(errInvalidArgument, "reading the request body: %v", err))
			return
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			body = []byte("{}")
		}
		var obj map[string]jsontext.Value
		if err := json.Unmarshal(body, &obj, wire.Decode); err != nil || obj == nil {
			writeErr(w, errorf(errInvalidArgument, "the request body must be a JSON object"))
			return
		}
		req.body = obj
	}

	var res any
	var err error
	if rt.flags&noSession != 0 {
		res, err = s.call(rt, nil, req)
	} else {
		ss := s.session(params["sessionId"])
		if ss == nil {
			writeErr(w, errorf(errInvalidSessionID, "invalid session id"))
			return
		}
		ss.cmdMu.Lock()
		if ss.isClosed() {
			ss.cmdMu.Unlock()
			writeErr(w, errorf(errInvalidSessionID, "invalid session id"))
			return
		}
		if rt.flags&noPrompt == 0 {
			err = ss.handlePrompts()
		}
		if err == nil {
			res, err = s.call(rt, ss, req)
		}
		ss.cmdMu.Unlock()
	}
	if err != nil {
		var we *Error
		if !errors.As(err, &we) {
			we = errorf(errUnknown, "%v", err)
		}
		if we.Code == errUnknown || we.Code == errJavaScript {
			s.log.Debug("webdriver: command failed", "method", r.Method, "path", r.URL.Path, "err", we.Message)
		}
		writeErr(w, we)
		return
	}
	writeValue(w, res)
}

func (s *Server) call(rt *route, ss *Session, req *request) (res any, err error) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("webdriver: handler panic", "path", req.http.URL.Path, "panic", p, "stack", string(debug.Stack()))
			res, err = nil, errorf(errUnknown, "internal error: %v", p)
		}
	}()
	res, err = rt.h(s, ss, req)
	if errors.Is(err, errPromptOpened) {
		// the command opened a user prompt: it completed, and the next
		// command will see the prompt
		return nil, nil
	}
	return res, err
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

func writeValue(w http.ResponseWriter, v any) {
	writeJSON(w, http.StatusOK, map[string]any{"value": v})
}

func writeErr(w http.ResponseWriter, e *Error) { writeError(w, e, e.status()) }

func writeError(w http.ResponseWriter, e *Error, status int) {
	v := map[string]any{"error": e.Code, "message": e.Message, "stacktrace": e.Stack}
	if e.Data != nil {
		v["data"] = e.Data
	}
	writeJSON(w, status, map[string]any{"value": v})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v, wire.Encode)
	if err != nil {
		b, _ = json.Marshal(map[string]any{"value": map[string]any{
			"error": errUnknown, "message": "cannot encode the result: " + err.Error(), "stacktrace": ""}}, wire.Encode)
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// ---------------------------------------------------------------------------
// Errors

// Error codes (WebDriver "errors" table).
const (
	errElementClickIntercepted = "element click intercepted"
	errElementNotInteractable  = "element not interactable"
	errInsecureCertificate     = "insecure certificate"
	errInvalidArgument         = "invalid argument"
	errInvalidCookieDomain     = "invalid cookie domain"
	errInvalidElementState     = "invalid element state"
	errInvalidSelector         = "invalid selector"
	errInvalidSessionID        = "invalid session id"
	errJavaScript              = "javascript error"
	errMoveTargetOutOfBounds   = "move target out of bounds"
	errNoSuchAlert             = "no such alert"
	errNoSuchCookie            = "no such cookie"
	errNoSuchElement           = "no such element"
	errNoSuchFrame             = "no such frame"
	errNoSuchWindow            = "no such window"
	errNoSuchShadowRoot        = "no such shadow root"
	errScriptTimeout           = "script timeout"
	errSessionNotCreated       = "session not created"
	errStaleElement            = "stale element reference"
	errDetachedShadowRoot      = "detached shadow root"
	errTimeout                 = "timeout"
	errUnableToSetCookie       = "unable to set cookie"
	errUnableToCaptureScreen   = "unable to capture screen"
	errUnexpectedAlertOpen     = "unexpected alert open"
	errUnknownCommand          = "unknown command"
	errUnknown                 = "unknown error"
	errUnknownMethod           = "unknown method"
	errUnsupportedOperation    = "unsupported operation"
)

var errStatus = map[string]int{
	errElementClickIntercepted: 400, errElementNotInteractable: 400, errInsecureCertificate: 400,
	errInvalidArgument: 400, errInvalidCookieDomain: 400, errInvalidElementState: 400, errInvalidSelector: 400,
	errInvalidSessionID: 404, errJavaScript: 500, errMoveTargetOutOfBounds: 500, errNoSuchAlert: 404,
	errNoSuchCookie: 404, errNoSuchElement: 404, errNoSuchFrame: 404, errNoSuchWindow: 404,
	errNoSuchShadowRoot: 404, errScriptTimeout: 500, errSessionNotCreated: 500, errStaleElement: 404,
	errDetachedShadowRoot: 404, errTimeout: 500, errUnableToSetCookie: 500, errUnableToCaptureScreen: 500,
	errUnexpectedAlertOpen: 500, errUnknownCommand: 404, errUnknown: 500, errUnknownMethod: 405,
	errUnsupportedOperation: 500,
}

// Error is a WebDriver error.
type Error struct {
	Code    string
	Message string
	Stack   string
	Data    map[string]any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func (e *Error) status() int {
	if s, ok := errStatus[e.Code]; ok {
		return s
	}
	return http.StatusInternalServerError
}

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ---------------------------------------------------------------------------
// Status

func status(s *Server, _ *Session, _ *request) (any, error) {
	ready := s.opts.MaxSessions <= 0 || s.Sessions() < s.opts.MaxSessions
	msg := "scout is ready to create a session"
	if !ready {
		msg = "scout is at its session limit"
	}
	return map[string]any{
		"ready":   ready,
		"message": msg,
		"build":   map[string]any{"version": productVersion(s.opts.Browser.UserAgent)},
		"os":      map[string]any{"name": platformName(), "arch": runtime.GOARCH, "version": ""},
	}, nil
}

// productVersion is the Chrome version scout presents (that of the
// configured user agent, or scout.ChromeUserAgent's).
func productVersion(ua string) string {
	if ua == "" {
		ua = scout.UserAgent
	}
	prof := browser.DeriveProfile(ua, nil, 0, 0)
	if !prof.Chromium {
		prof = browser.DeriveProfile(scout.ChromeUserAgent, nil, 0, 0)
	}
	return prof.FullVersion
}

func platformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "mac"
	}
	return runtime.GOOS
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// newHexID returns 32 uppercase hex digits, the shape of Chrome's frame and
// user context ids.
func newHexID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}
