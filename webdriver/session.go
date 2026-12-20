package webdriver

import (
	"crypto/tls"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
)

// Session is a WebDriver session: one browser with its windows.
type Session struct {
	srv  *Server
	id   string
	b    *browser.Browser
	caps map[string]any

	// cmdMu serializes the session's commands.
	cmdMu sync.Mutex

	mu       sync.Mutex
	closed   bool
	timeouts timeouts
	strategy string            // page load strategy: normal, eager, none
	prompts  map[string]string // user prompt handler: prompt type (or "default") -> behavior
	pages    []*pageState
	windows  []*window
	cur      *window
	frame    browser.Frame // current browsing context; zero: cur's top-level one
	elems    map[string]*elemRef
	elemIDs  map[elemKey]string
	elemSeq  int                      // numbers element ids
	frameIDs map[browser.Frame]string // browsing context ids (window handles of top-level ones)
	input    *inputState
	scripts  bool            // JavaScript enabled
	bopts    browser.Options // the browser's options (for new user contexts)

	bidi     *bidiState // nil unless the session speaks WebDriver BiDi
	bidiOnly bool       // created with session.new: it ends with its connection

	// frameIDsSweep: the size of frameIDs at which idOfLocked next drops
	// discarded frames
	frameIDsSweep int
	// elemDocs: the documents elems refers to; goneElems: the references
	// to elements of discarded documents (elements.go)
	elemDocs  map[*browser.Context]bool
	goneElems int
}

type timeouts struct {
	script   int64 // ms; <0: no timeout (null)
	pageLoad int64
	implicit int64
}

func (t timeouts) json() map[string]any {
	m := map[string]any{"pageLoad": t.pageLoad, "implicit": t.implicit, "script": nil}
	if t.script >= 0 {
		m["script"] = t.script
	}
	return m
}

// window is a top-level browsing context: a page's own or a popup's.
type window struct {
	handle string
	ps     *pageState
	frame  browser.Frame
	closed bool
}

func (ss *Session) isClosed() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.closed
}

func (ss *Session) close() {
	ss.mu.Lock()
	if ss.closed {
		ss.mu.Unlock()
		return
	}
	ss.closed = true
	pages := append([]*pageState(nil), ss.pages...)
	ss.mu.Unlock()
	for _, ps := range pages {
		ps.shutdown()
	}
	ss.b.Close()
	if b := ss.bidi; b != nil {
		ss.mu.Lock()
		var users []*userCtx
		for _, u := range b.users {
			users = append(users, u)
		}
		ss.mu.Unlock()
		for _, u := range users {
			if u.b != ss.b {
				u.b.Close()
			}
		}
		b.mu.Lock()
		var conns []*bidiConn
		for c := range b.conns {
			conns = append(conns, c)
		}
		b.mu.Unlock()
		for _, c := range conns {
			c.closeAfterFlush()
		}
	}
}

func (ss *Session) timeoutsNow() timeouts {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.timeouts
}

func (ss *Session) pageLoadStrategy() string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.strategy
}

// ---------------------------------------------------------------------------
// Pages and user prompts

// pageState tracks one page of the session and its user prompt. A page
// script's alert, confirm or prompt blocks the page (its event loop) until
// a WebDriver command answers it, like a modal dialog.
type pageState struct {
	ss    *Session
	page  *browser.Page
	user  string // user context
	unsub func()

	mu     sync.Mutex
	prompt *prompt
	opened chan struct{} // closed (and replaced) when a prompt opens
	done   bool
}

type prompt struct {
	typ, message, def string
	text              *string
	answer            chan promptAnswer
	ctx               string // BiDi browsing context
}

type promptAnswer struct {
	accept bool
	text   string
}

var errPromptOpened = errors.New("a user prompt is open")

// openPage opens a new page (tab) in a user context ("" for the default)
// and announces it to BiDi clients.
func (ss *Session) openPage(user string) (*pageState, error) {
	b := ss.b
	if user == "" {
		user = "default"
	}
	if user != "default" {
		u := ss.userContext(user)
		if u == nil {
			return nil, errorf(errNoSuchUserContext, "no such user context: %s", user)
		}
		b = u.b
	}
	p := b.NewPage()
	if !ss.scripts {
		p.SetScriptsEnabled(false)
	}
	ps := ss.addPage(p, user)
	if ss.bidi == nil {
		return ps, nil
	}
	var f browser.Frame
	var c *browser.Context
	origin := "null"
	if err := ps.do(func(cc *browser.Context) { f, c, origin = p.TopFrame(), cc, cc.Origin() }); err != nil || c == nil {
		return ps, nil
	}
	ss.mu.Lock()
	bc := ss.registerLocked(ps, f, p.ID)
	bc.url = c.URL().String()
	info := ss.contextInfoLocked(bc, 0, false)
	info["children"] = nil
	r, _ := ss.realmForLocked(c, "", bc)
	ss.mu.Unlock()
	ss.emit("browsingContext.contextCreated", bc.id, info)
	ss.emit("script.realmCreated", bc.id, realmInfo(r, origin))
	_ = ps.do(func(*browser.Context) { ss.runPreloads(bc, c) })
	return ps, nil
}

func (ss *Session) addPage(p *browser.Page, user string) *pageState {
	ps := &pageState{ss: ss, page: p, user: user, opened: make(chan struct{})}
	ps.unsub = p.Subscribe(ps.onEvent)
	ss.mu.Lock()
	ss.pages = append(ss.pages, ps)
	ss.mu.Unlock()
	return ps
}

// onEvent runs on the page loop. For a dialog it blocks the loop until the
// prompt is answered.
func (ps *pageState) onEvent(ev browser.Event) {
	ss := ps.ss
	if ss.bidi != nil {
		ss.bidiEvent(ps, ev)
	}
	e, ok := ev.(browser.DialogEvent)
	if !ok {
		return
	}
	beh := ss.promptBehavior(e.Type)
	if e.Type == "beforeunload" && (ss.bidi == nil || ss.promptBehaviorSet("beforeUnload") == "") {
		ps.page.SetDialogBehavior(true, "") // WebDriver accepts beforeunload prompts
		return
	}
	pr := &prompt{typ: e.Type, message: e.Message, def: e.DefaultPrompt, answer: make(chan promptAnswer, 1)}
	ps.mu.Lock()
	if ps.done {
		ps.mu.Unlock()
		ps.page.SetDialogBehavior(false, "")
		return
	}
	ps.prompt = pr
	close(ps.opened)
	ps.opened = make(chan struct{})
	ps.mu.Unlock()
	if ss.bidi != nil {
		pr.ctx = ss.promptContext(ps, e.Context)
		handler := "ignore"
		switch beh {
		case "accept", "accept and notify":
			handler = "accept"
		case "dismiss", "dismiss and notify":
			handler = "dismiss"
		}
		params := map[string]any{"context": pr.ctx, "handler": handler, "message": e.Message, "type": e.Type, "userContext": ps.user}
		if e.Type == "prompt" {
			params["defaultValue"] = e.DefaultPrompt
		}
		ss.emit("browsingContext.userPromptOpened", pr.ctx, params)
		// With BiDi, the handler applies as the prompt opens (as in
		// Chrome); classic-only sessions handle prompts at the next command.
		if handler != "ignore" {
			_ = ps.answer(handler == "accept")
		}
	}
	ans := <-pr.answer
	ps.page.SetDialogBehavior(ans.accept, ans.text)
}

// openPrompt returns the open user prompt, or nil.
func (ps *pageState) openPrompt() *prompt {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.prompt
}

// promptOpened returns a channel closed when the next prompt opens.
func (ps *pageState) promptOpened() <-chan struct{} {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.opened
}

// answer closes the open prompt.
func (ps *pageState) answer(accept bool) error {
	ps.mu.Lock()
	pr := ps.prompt
	ps.prompt = nil
	ps.mu.Unlock()
	if pr == nil {
		return errorf(errNoSuchAlert, "no such alert")
	}
	a := promptAnswer{accept: accept}
	if pr.text != nil {
		a.text = *pr.text
	} else if accept && pr.typ == "prompt" {
		a.text = pr.def
	}
	if ss := ps.ss; ss.bidi != nil {
		params := map[string]any{"context": pr.ctx, "accepted": accept, "type": pr.typ, "userContext": ps.user}
		if pr.typ == "prompt" && accept {
			params["userText"] = a.text
		}
		ss.emit("browsingContext.userPromptClosed", pr.ctx, params)
	}
	pr.answer <- a
	return nil
}

// shutdown answers an open prompt and stops tracking the page.
func (ps *pageState) shutdown() {
	ps.mu.Lock()
	ps.done = true
	pr := ps.prompt
	ps.prompt = nil
	ps.mu.Unlock()
	if pr != nil {
		pr.answer <- promptAnswer{}
	}
	if ps.unsub != nil {
		ps.unsub()
	}
}

// do runs fn on the page loop. If a user prompt opens while fn runs (the
// page is then blocked inside fn), do returns errPromptOpened at once and fn
// completes once the prompt is answered: fn must only write to its own
// variables and to state guarded by mutexes.
func (ps *pageState) do(fn func(c *browser.Context)) error {
	ps.mu.Lock()
	if ps.prompt != nil {
		ps.mu.Unlock()
		return errPromptOpened
	}
	opened := ps.opened
	ps.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- ps.page.Do(fn) }()
	select {
	case err := <-done:
		return err
	case <-opened:
		select {
		case err := <-done:
			return err
		default:
			return errPromptOpened
		}
	}
}

// handlePrompts applies the user prompt handler to an open prompt of the
// current window ("handle any user prompts").
func (ss *Session) handlePrompts() error {
	ss.mu.Lock()
	w := ss.cur
	ss.mu.Unlock()
	if w == nil || w.closed {
		return nil
	}
	pr := w.ps.openPrompt()
	if pr == nil {
		return nil
	}
	beh := ss.promptBehavior(pr.typ)
	switch beh {
	case "accept", "accept and notify":
		_ = w.ps.answer(true)
	case "dismiss", "dismiss and notify":
		_ = w.ps.answer(false)
	}
	if beh == "accept" || beh == "dismiss" {
		return nil
	}
	return &Error{Code: errUnexpectedAlertOpen, Message: "unexpected alert open: {Alert text : " + pr.message + "}",
		Data: map[string]any{"text": pr.message}}
}

// promptBehaviorSet returns the behavior configured for a prompt type key
// ("" if none).
func (ss *Session) promptBehaviorSet(key string) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.prompts[key]
}

func (ss *Session) promptBehavior(typ string) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if typ == "beforeunload" {
		typ = "beforeUnload"
	}
	if b, ok := ss.prompts[typ]; ok {
		return b
	}
	if b, ok := ss.prompts["default"]; ok {
		return b
	}
	return "dismiss and notify"
}

// ---------------------------------------------------------------------------
// Windows

// syncWindows updates the window list from the pages' browsing contexts
// (popups come and go with page scripts).
func (ss *Session) syncWindows() {
	ss.mu.Lock()
	pages := append([]*pageState(nil), ss.pages...)
	ss.mu.Unlock()
	type tops struct {
		ps     *pageState
		frames []browser.Frame
		ok     bool
	}
	var all []tops
	for _, ps := range pages {
		t := tops{ps: ps}
		if !ps.page.Closed() {
			err := ps.do(func(*browser.Context) {
				t.frames = append([]browser.Frame{ps.page.TopFrame()}, ps.page.Popups()...)
			})
			if errors.Is(err, errPromptOpened) {
				t.ok = false // keep its windows as they are
				all = append(all, t)
				continue
			}
			t.ok = err == nil
		} else {
			t.ok = true
		}
		all = append(all, t)
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	live := map[browser.Frame]bool{}
	known := map[*pageState]bool{}
	for _, t := range all {
		if !t.ok {
			known[t.ps] = true
			continue
		}
		for _, f := range t.frames {
			live[f] = true
		}
	}
	var keep []*window
	have := map[browser.Frame]bool{}
	for _, w := range ss.windows {
		if known[w.ps] || live[w.frame] {
			keep = append(keep, w)
			have[w.frame] = true
		} else {
			w.closed = true
		}
	}
	for _, t := range all {
		if !t.ok {
			continue
		}
		for i, f := range t.frames {
			if f.IsZero() || have[f] {
				continue
			}
			def := ""
			if i == 0 {
				def = t.ps.page.ID
			}
			h := ss.idOfLocked(f, def)
			keep = append(keep, &window{handle: h, ps: t.ps, frame: f})
			have[f] = true
		}
	}
	ss.windows = keep
	var ps2 []*pageState
	for _, ps := range ss.pages {
		if !ps.page.Closed() {
			ps2 = append(ps2, ps)
		}
	}
	ss.pages = ps2
}

func (ss *Session) windowByHandle(h string) *window {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for _, w := range ss.windows {
		if w.handle == h && !w.closed {
			return w
		}
	}
	return nil
}

// current returns the current window and browsing context.
func (ss *Session) current() (*window, browser.Frame, error) {
	ss.mu.Lock()
	w, f := ss.cur, ss.frame
	ss.mu.Unlock()
	if w == nil || w.closed {
		return nil, browser.Frame{}, errorf(errNoSuchWindow, "no such window: target window already closed")
	}
	if f.IsZero() {
		f = w.frame
	}
	return w, f, nil
}

// inContext runs fn on the page loop with the document of the current
// browsing context.
func (ss *Session) inContext(fn func(c *browser.Context) error) error {
	w, f, err := ss.current()
	if err != nil {
		return err
	}
	return ss.inFrame(w, f, fn)
}

// inTop runs fn with the document of the current top-level browsing context.
func (ss *Session) inTop(fn func(c *browser.Context) error) error {
	w, _, err := ss.current()
	if err != nil {
		return err
	}
	return ss.inFrame(w, w.frame, fn)
}

func (ss *Session) inFrame(w *window, f browser.Frame, fn func(c *browser.Context) error) error {
	var ferr error
	var gone, frameGone bool
	derr := w.ps.do(func(*browser.Context) {
		if w.frame.Discarded() {
			gone = true
			return
		}
		c := f.Context()
		if c == nil {
			frameGone = true
			return
		}
		ferr = fn(c)
	})
	switch {
	case errors.Is(derr, browser.ErrPageClosed), gone:
		ss.mu.Lock()
		w.closed = true
		ss.mu.Unlock()
		return errorf(errNoSuchWindow, "no such window: target window already closed")
	case derr != nil:
		return asError(derr)
	case frameGone:
		return errorf(errNoSuchWindow, "no such window: the current browsing context is no longer open")
	}
	return ferr
}

// asError converts errors of page code to WebDriver errors.
func asError(err error) error {
	var we *Error
	if err == nil || errors.Is(err, errPromptOpened) || errors.As(err, &we) {
		return err
	}
	var ex *js.Exception
	var intr *js.InterruptedError
	switch {
	case errors.As(err, &intr):
		return errorf(errScriptTimeout, "script timeout: %v", err)
	case errors.As(err, &ex):
		return &Error{Code: errJavaScript, Message: "javascript error: " + exceptionText(ex)}
	}
	return errorf(errUnknown, "%v", err)
}

// ---------------------------------------------------------------------------
// New Session, Delete Session, timeouts

func newSession(s *Server, _ *Session, r *request) (any, error) {
	if s.opts.MaxSessions > 0 && s.Sessions() >= s.opts.MaxSessions {
		return nil, errorf(errSessionNotCreated, "session not created: the maximum number of active sessions (%d) is reached", s.opts.MaxSessions)
	}
	caps, err := processCapabilities(r)
	if err != nil {
		return nil, err
	}
	ss, err := s.startSession(caps, r.http.Host, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"sessionId": ss.id, "capabilities": ss.caps}, nil
}

func (s *Server) startSession(req map[string]any, host string, bidiOnly bool) (*Session, error) {
	bo := s.opts.Browser
	ss := &Session{
		srv:      s,
		id:       newID(),
		timeouts: timeouts{script: 30000, pageLoad: 300000, implicit: 0},
		strategy: "normal",
		prompts:  map[string]string{},
		elems:    map[string]*elemRef{},
		elemIDs:  map[elemKey]string{},
		elemDocs: map[*browser.Context]bool{},
		frameIDs: map[browser.Frame]string{},
	}
	if v, ok := req["pageLoadStrategy"].(string); ok {
		ss.strategy = v
	}
	if v, ok := req["timeouts"].(timeouts); ok {
		ss.timeouts = v
	}
	if v, ok := req["unhandledPromptBehavior"].(map[string]string); ok {
		ss.prompts = v
	}
	insecure, _ := req["acceptInsecureCerts"].(bool)
	ss.scripts = true
	if ws, _ := req["webSocketUrl"].(bool); ws || bidiOnly {
		ss.bidi = newBidiState()
		ss.bidiOnly = bidiOnly
	}

	// scout:options and the useful goog:chromeOptions arguments
	if po, ok := req["scout:options"].(map[string]any); ok {
		if v, ok := po["userAgent"].(string); ok {
			bo.UserAgent = v
		}
		if v, ok := po["viewport"].(string); ok {
			w, h, err := parseSize(v)
			if err != nil {
				return nil, errorf(errInvalidArgument, "scout:options viewport: %v", err)
			}
			bo.ViewportWidth, bo.ViewportHeight = w, h
		}
		if v, ok := po["languages"].([]any); ok {
			bo.Languages = nil
			for _, l := range v {
				if s, ok := l.(string); ok {
					bo.Languages = append(bo.Languages, s)
				}
			}
		}
		if v, ok := po["loadImages"].(bool); ok {
			bo.LoadImages = v
		}
		if v, ok := po["loadFonts"].(bool); ok {
			bo.LoadFonts = v
		}
		if v, ok := po["media"].(bool); ok && v {
			bo.Video, bo.Audio = browser.ChromeVideo, browser.ChromeAudio // (Chrome's types)
		}
		if v, ok := po["skipStylesheets"].(bool); ok {
			bo.SkipStylesheets = v
		}
		if v, ok := po["webMCP"].(bool); ok {
			bo.WebMCP = v
		}
		if v, ok := po["javascript"].(bool); ok {
			ss.scripts = v
		}
		if v, ok := po["colorScheme"].(string); ok {
			bo.PrefersDark = v == "dark"
		}
	}
	if co, ok := req["goog:chromeOptions"].(map[string]any); ok {
		args, _ := co["args"].([]any)
		for _, a := range args {
			arg, _ := a.(string)
			k, v, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
			switch k {
			case "user-agent":
				bo.UserAgent = v
			case "window-size":
				if w, h, err := parseSize(strings.ReplaceAll(v, ",", "x")); err == nil {
					bo.ViewportWidth, bo.ViewportHeight = w, h
				}
			case "lang":
				if v != "" {
					bo.Languages = []string{v}
				}
			case "ignore-certificate-errors":
				insecure = true
			case "force-dark-mode":
				bo.PrefersDark = true
			}
		}
	}

	proxy, _ := req["proxy"].(map[string]any)
	if (insecure || proxy != nil) && bo.Transport == nil && bo.HTTPClient == nil {
		tr, err := transportFor(insecure, proxy)
		if err != nil {
			return nil, err
		}
		bo.Transport = tr
	}
	ss.b = browser.New(bo)
	ss.bopts = bo
	if ss.bidi != nil {
		ss.bidi.users["default"] = &userCtx{id: "default", b: ss.b}
	}
	ps, _ := ss.openPage("default")
	p := ps.page
	w := &window{handle: p.ID, ps: ps}
	_ = ps.do(func(*browser.Context) { w.frame = p.TopFrame() })
	ss.windows = []*window{w}
	ss.cur = w
	ss.input = newInputState()

	opts := ss.b.Options()
	name, _ := req["browserName"].(string)
	if name == "" {
		name = "scout"
	}
	prompts := any("dismiss and notify")
	if len(ss.prompts) > 0 {
		if d, ok := ss.prompts["default"]; ok && len(ss.prompts) == 1 {
			prompts = d
		} else {
			m := map[string]any{}
			for k, v := range ss.prompts {
				m[k] = v
			}
			prompts = m
		}
	}
	caps := map[string]any{
		"browserName":               name,
		"browserVersion":            productVersion(opts.UserAgent),
		"platformName":              platformName(),
		"acceptInsecureCerts":       insecure,
		"pageLoadStrategy":          ss.strategy,
		"proxy":                     map[string]any{},
		"setWindowRect":             true,
		"strictFileInteractability": req["strictFileInteractability"] == true,
		"timeouts":                  ss.timeouts.json(),
		"unhandledPromptBehavior":   prompts,
		"userAgent":                 opts.UserAgent,
		"scout:options": map[string]any{
			"userAgent": opts.UserAgent,
			"viewport":  fmt.Sprintf("%dx%d", opts.ViewportWidth, opts.ViewportHeight),
		},
	}
	if proxy != nil {
		caps["proxy"] = proxy
	}
	if ss.bidi != nil {
		caps["webSocketUrl"] = "ws://" + host + s.opts.URLBase + "/session/" + ss.id
	}
	ss.caps = caps

	s.mu.Lock()
	s.sessions[ss.id] = ss
	s.mu.Unlock()
	s.log.Info("webdriver: session created", "id", ss.id)
	return ss, nil
}

func deleteSession(s *Server, ss *Session, _ *request) (any, error) {
	s.endSession(ss)
	return nil, nil
}

// endSession ends a session: its browsers close and its BiDi connections
// are dropped.
func (s *Server) endSession(ss *Session) {
	s.removeSession(ss)
	ss.close()
	s.log.Info("webdriver: session deleted", "id", ss.id)
}

func getTimeouts(_ *Server, ss *Session, _ *request) (any, error) {
	return ss.timeoutsNow().json(), nil
}

func setTimeouts(_ *Server, ss *Session, r *request) (any, error) {
	t, err := parseTimeouts(r.body, ss.timeoutsNow())
	if err != nil {
		return nil, err
	}
	ss.mu.Lock()
	ss.timeouts = t
	ss.mu.Unlock()
	return nil, nil
}

// parseTimeouts applies a timeouts object to t. The legacy JSON Wire form
// {"type": "implicit", "ms": 1000} is accepted too.
func parseTimeouts(obj map[string]jsontext.Value, t timeouts) (timeouts, error) {
	if typ, ok := obj["type"]; ok {
		var k string
		var ms float64
		if json.Unmarshal(typ, &k, wire.Decode) == nil && json.Unmarshal(obj["ms"], &ms, wire.Decode) == nil {
			switch k {
			case "implicit":
				t.implicit = int64(ms)
			case "page load", "pageLoad":
				t.pageLoad = int64(ms)
			case "script":
				t.script = int64(ms)
			}
			return t, nil
		}
	}
	for _, k := range []string{"script", "pageLoad", "implicit"} {
		raw, ok := obj[k]
		if !ok {
			continue
		}
		if string(raw) == "null" {
			if k != "script" {
				return t, errorf(errInvalidArgument, "%s timeout must be an integer, not null", k)
			}
			t.script = -1
			continue
		}
		var v float64
		if err := json.Unmarshal(raw, &v, wire.Decode); err != nil || v < 0 || v > 1<<53-1 || v != math.Trunc(v) {
			return t, errorf(errInvalidArgument, "%s timeout must be an integer between 0 and 2^53 - 1", k)
		}
		switch k {
		case "script":
			t.script = int64(v)
		case "pageLoad":
			t.pageLoad = int64(v)
		case "implicit":
			t.implicit = int64(v)
		}
	}
	return t, nil
}

// ---------------------------------------------------------------------------
// Capabilities

var promptBehaviors = map[string]bool{"dismiss": true, "accept": true, "dismiss and notify": true, "accept and notify": true, "ignore": true}

var browserNames = map[string]bool{"scout": true, "chrome": true, "chromium": true, "chrome-headless-shell": true, "headless chrome": true}

// processCapabilities validates and merges the requested capabilities and
// returns the first set scout matches.
func processCapabilities(r *request) (map[string]any, error) {
	var always map[string]jsontext.Value
	var first []map[string]jsontext.Value
	if raw, ok := r.body["capabilities"]; ok && string(raw) != "null" {
		var c struct {
			AlwaysMatch jsontext.Value `json:"alwaysMatch"`
			FirstMatch  jsontext.Value `json:"firstMatch"`
		}
		if err := json.Unmarshal(raw, &c, wire.Decode); err != nil {
			return nil, errorf(errInvalidArgument, "capabilities must be a JSON object")
		}
		if len(c.AlwaysMatch) > 0 && string(c.AlwaysMatch) != "null" {
			if err := json.Unmarshal(c.AlwaysMatch, &always, wire.Decode); err != nil {
				return nil, errorf(errInvalidArgument, "alwaysMatch must be a JSON object")
			}
		}
		if len(c.FirstMatch) > 0 && string(c.FirstMatch) != "null" {
			if err := json.Unmarshal(c.FirstMatch, &first, wire.Decode); err != nil {
				return nil, errorf(errInvalidArgument, "firstMatch must be an array of JSON objects")
			}
			if len(first) == 0 {
				return nil, errorf(errInvalidArgument, "firstMatch must not be empty")
			}
		}
	} else if raw, ok := r.body["desiredCapabilities"]; ok {
		// JSON Wire Protocol clients: keep the W3C capabilities.
		var legacy map[string]jsontext.Value
		if err := json.Unmarshal(raw, &legacy, wire.Decode); err == nil {
			always = map[string]jsontext.Value{}
			for k, v := range legacy {
				if _, err := validateCap(k, v); err == nil {
					always[k] = v
				}
			}
		}
	}
	if len(first) == 0 {
		first = []map[string]jsontext.Value{{}}
	}
	base, err := validateCaps(always)
	if err != nil {
		return nil, err
	}
	var errs []string
	for _, fm := range first {
		extra, err := validateCaps(fm)
		if err != nil {
			return nil, err
		}
		merged := map[string]any{}
		for k, v := range base {
			merged[k] = v
		}
		for k, v := range extra {
			if _, dup := base[k]; dup {
				return nil, errorf(errInvalidArgument, "capability %q is in both alwaysMatch and firstMatch", k)
			}
			merged[k] = v
		}
		if why := matchCaps(merged); why != "" {
			errs = append(errs, why)
			continue
		}
		return merged, nil
	}
	return nil, errorf(errSessionNotCreated, "session not created: no matching capabilities found (%s)", strings.Join(errs, "; "))
}

func validateCaps(m map[string]jsontext.Value) (map[string]any, error) {
	out := map[string]any{}
	for k, raw := range m {
		if string(raw) == "null" {
			continue
		}
		v, err := validateCap(k, raw)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

func validateCap(name string, raw jsontext.Value) (any, error) {
	bad := func(what string) error { return errorf(errInvalidArgument, "capability %s must be %s", name, what) }
	var v any
	if err := json.Unmarshal(raw, &v, wire.Decode); err != nil {
		return nil, bad("valid JSON")
	}
	switch name {
	case "acceptInsecureCerts", "strictFileInteractability", "setWindowRect", "webSocketUrl":
		b, ok := v.(bool)
		if !ok {
			return nil, bad("a boolean")
		}
		return b, nil
	case "browserName", "browserVersion", "platformName":
		s, ok := v.(string)
		if !ok {
			return nil, bad("a string")
		}
		return s, nil
	case "pageLoadStrategy":
		s, ok := v.(string)
		if !ok || (s != "none" && s != "eager" && s != "normal") {
			return nil, bad(`"none", "eager" or "normal"`)
		}
		return s, nil
	case "proxy":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, bad("an object")
		}
		if _, err := proxyFunc(m); err != nil {
			return nil, err
		}
		return m, nil
	case "timeouts":
		var obj map[string]jsontext.Value
		if json.Unmarshal(raw, &obj, wire.Decode) != nil {
			return nil, bad("an object")
		}
		return parseTimeouts(obj, timeouts{script: 30000, pageLoad: 300000})
	case "unhandledPromptBehavior":
		switch x := v.(type) {
		case string:
			if !promptBehaviors[x] {
				return nil, bad("a known prompt behavior")
			}
			return map[string]string{"default": x}, nil
		case map[string]any:
			out := map[string]string{}
			for k, b := range x {
				s, ok := b.(string)
				switch k {
				case "alert", "beforeUnload", "confirm", "default", "file", "prompt":
				default:
					return nil, bad("an object with known prompt types")
				}
				if !ok || !promptBehaviors[s] {
					return nil, bad("an object of known prompt behaviors")
				}
				out[k] = s
			}
			return out, nil
		}
		return nil, bad("a string or an object")
	}
	if strings.Contains(name, ":") {
		return v, nil // extension capability
	}
	return nil, errorf(errInvalidArgument, "unrecognized capability: %s", name)
}

// matchCaps returns why scout cannot satisfy caps ("" if it can).
func matchCaps(caps map[string]any) string {
	if n, ok := caps["browserName"].(string); ok && !browserNames[strings.ToLower(n)] {
		return fmt.Sprintf("browserName %q (scout answers to scout, chrome and chromium)", n)
	}
	return ""
}

// transportFor builds an HTTP transport that skips certificate checks
// (insecure) or uses a proxy (a proxy capability).
func transportFor(insecure bool, proxy map[string]any) (*http.Transport, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	if proxy != nil {
		pf, err := proxyFunc(proxy)
		if err != nil {
			return nil, err
		}
		tr.Proxy = pf
	}
	return tr, nil
}

// proxyFunc builds the transport proxy function of a proxy capability.
func proxyFunc(m map[string]any) (func(*http.Request) (*url.URL, error), error) {
	typ, _ := m["proxyType"].(string)
	switch strings.ToLower(typ) {
	case "direct":
		return nil, nil
	case "system", "autodetect", "":
		return http.ProxyFromEnvironment, nil
	case "manual":
		parse := func(k string) (*url.URL, error) {
			s, _ := m[k].(string)
			if s == "" {
				return nil, nil
			}
			if !strings.Contains(s, "://") {
				s = "http://" + s
			}
			u, err := url.Parse(s)
			if err != nil {
				return nil, errorf(errInvalidArgument, "proxy %s: %v", k, err)
			}
			return u, nil
		}
		httpP, err := parse("httpProxy")
		if err != nil {
			return nil, err
		}
		sslP, err := parse("sslProxy")
		if err != nil {
			return nil, err
		}
		var no []string
		if l, ok := m["noProxy"].([]any); ok {
			for _, x := range l {
				if s, ok := x.(string); ok {
					no = append(no, strings.ToLower(s))
				}
			}
		}
		return func(r *http.Request) (*url.URL, error) {
			host := strings.ToLower(r.URL.Hostname())
			for _, n := range no {
				n = strings.TrimPrefix(n, "*")
				if host == strings.TrimPrefix(n, ".") || (strings.HasPrefix(n, ".") && strings.HasSuffix(host, n)) {
					return nil, nil
				}
			}
			if r.URL.Scheme == "https" || r.URL.Scheme == "wss" {
				return sslP, nil
			}
			return httpP, nil
		}, nil
	}
	return nil, errorf(errInvalidArgument, "proxy type %q is not supported (direct, system or manual)", typ)
}

func parseSize(s string) (int, int, error) {
	ws, hs, ok := strings.Cut(strings.ToLower(strings.TrimSpace(s)), "x")
	if !ok {
		return 0, 0, fmt.Errorf("want WxH, got %q", s)
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(ws))
	h, err2 := strconv.Atoi(strings.TrimSpace(hs))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("want WxH, got %q", s)
	}
	return w, h, nil
}

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
