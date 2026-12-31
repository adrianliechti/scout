// Package agent is scout's AI-facing browser API: a compact text view of the
// page whose interactive elements carry short [id]s, and actions on those ids
// that report what happened ("navigated to …", "page changed", "no change").
//
// It is used as a library and by scout/mcp ("scout mcp"). The design follows the lessons of
// browser-use 1.0 (accessibility-tree state, one-line outcomes, precise
// failure reasons, dialogs surfaced in the result).
package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
)

// Options configure a Session.
type Options struct {
	// StateMax is the default character budget of State (default 6000).
	StateMax int
	// SettleQuiet is how long the DOM must stay unchanged after an action
	// (default 80ms); SettleMax caps the wait when no navigation is pending
	// (default 1s). NavigationWait caps waiting for a navigation (default 30s).
	SettleQuiet, SettleMax, NavigationWait time.Duration
	// AllowedDomains, if not empty, restricts the session to these hosts and
	// their subdomains. Nothing is ever asked of BlockedDomains. Both are for
	// all requests of the session's pages, not only those of the agent:
	// links, redirects, forms, frames, scripts, images, fetch, WebSockets...
	AllowedDomains, BlockedDomains []string
	// WaitUntil is when Navigate returns:
	//   - "" or "idle": the load event, then until the network and the DOM
	//     have been quiet (an agent is about to interact with the page)
	//   - "load": the load event, then until the DOM has been quiet for
	//     SettleQuiet (at most 500ms), whatever the network still does
	//   - "domcontentloaded": the document is parsed and deferred scripts
	//     ran; then as for "load". Fastest for reading server-rendered pages.
	WaitUntil string
	// StopScriptsAfterLoad freezes the page (browser.Page.Freeze) once
	// Navigate considers it loaded (WaitUntil "load" or "domcontentloaded",
	// then at most 500ms of settling), so reading the page does not wait for
	// scripts that keep the event loop busy (ads, trackers). For read-only
	// use such as cmd/scout: actions that need JavaScript stop working.
	StopScriptsAfterLoad bool
	// AllowFileURLs permits navigating to file: URLs when the browser also
	// enables AllowFileURLs. Only enable this for trusted local tools.
	AllowFileURLs bool
}

// Session drives the tabs of one browser.
type Session struct {
	b    *browser.Browser
	opts Options

	mu     sync.Mutex
	tabs   []*Tab
	active *Tab
	seq    int // element ids, never reused
}

// Tab is one page with its element ids and recent events.
type Tab struct {
	ID   string
	Page *browser.Page
	s    *Session

	mu      sync.Mutex
	ctx     *browser.Context // document the ids belong to
	ids     map[*html.Node]int
	nodes   map[int]*html.Node
	shown   map[int]bool // ids already shown to the agent
	notes   []string     // dialogs, errors, popups since the last report
	navErr  string
	unsub   func()
	created time.Time
}

// New creates a session on b. It does not open a tab: the first Navigate does.
// Pages learn that b is automated (Browser.SetAutomated).
func New(b *browser.Browser, opts Options) *Session {
	b.SetAutomated(true)
	if opts.StateMax <= 0 {
		opts.StateMax = 6000
	}
	if opts.SettleQuiet <= 0 {
		opts.SettleQuiet = 80 * time.Millisecond
	}
	if opts.SettleMax <= 0 {
		opts.SettleMax = time.Second
	}
	if opts.NavigationWait <= 0 {
		opts.NavigationWait = 30 * time.Second
	}
	return &Session{b: b, opts: opts}
}

// Browser returns the underlying browser.
func (s *Session) Browser() *browser.Browser { return s.b }

// Close closes all tabs of the session.
func (s *Session) Close() {
	s.mu.Lock()
	tabs := s.tabs
	s.tabs, s.active = nil, nil
	s.mu.Unlock()
	for _, t := range tabs {
		t.close()
	}
}

// NewTab opens a blank tab and makes it the active one, e.g. to configure
// its page (SetScriptsEnabled) before the first Navigate.
func (s *Session) NewTab() *Tab { return s.newTab() }

func (s *Session) newTab() *Tab {
	p := s.b.NewPage()
	t := &Tab{Page: p, s: s, created: time.Now(), ids: map[*html.Node]int{}, nodes: map[int]*html.Node{}, shown: map[int]bool{}}
	id := strings.ToUpper(strings.ReplaceAll(p.ID, "-", ""))
	if len(id) > 4 {
		id = id[len(id)-4:]
	}
	t.ID = id
	if len(s.opts.AllowedDomains)+len(s.opts.BlockedDomains) > 0 {
		p.SetRequestFilter(t.allowRequest)
	}
	t.unsub = p.Subscribe(t.onEvent)
	s.mu.Lock()
	s.tabs = append(s.tabs, t)
	s.active = t
	s.mu.Unlock()
	return t
}

func (t *Tab) close() {
	if t.unsub != nil {
		t.unsub()
	}
	t.Page.Close()
}

func (t *Tab) note(format string, args ...any) {
	t.mu.Lock()
	if len(t.notes) < 20 {
		t.notes = append(t.notes, fmt.Sprintf(format, args...))
	}
	t.mu.Unlock()
}

func (t *Tab) takeNotes() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.notes
	t.notes = nil
	return n
}

func (t *Tab) onEvent(ev browser.Event) {
	switch e := ev.(type) {
	case browser.DialogEvent:
		msg := e.Message
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		t.note("[dialog %s] %q (accepted)", e.Type, msg)
	case browser.ExceptionEvent:
		msg := e.Message
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		t.note("[page error] %s", msg)
	case browser.NavigationFailedEvent:
		t.mu.Lock()
		t.navErr = fmt.Sprintf("%s: %v", e.URL, e.Err)
		t.mu.Unlock()
	case browser.NavigatedEvent:
		if !e.SameDocument {
			t.mu.Lock()
			t.navErr = ""
			t.mu.Unlock()
		}
	case browser.WindowOpenEvent:
		go t.s.openPopup(t, e)
	}
}

func (s *Session) openPopup(opener *Tab, e browser.WindowOpenEvent) {
	u := e.URL
	if err := s.checkURL(u); err != nil {
		opener.note("[popup blocked] %s: %v", u, err)
		return
	}
	nt := s.newTab()
	nt.Page.SetSandbox(e.Sandbox)
	if u != "" && u != "about:blank" {
		nt.Page.StartNavigationFrom(e.Origin, u, opener.Page.URL(), func(string, error) {})
	}
	opener.note("[new tab %s] opened %s; it is now the active tab", nt.ID, u)
}

// Active returns the active tab, creating one if needed.
func (s *Session) Active() *Tab {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil || t.Page.Closed() {
		s.prune()
		s.mu.Lock()
		t = s.active
		s.mu.Unlock()
		if t == nil {
			t = s.newTab()
		}
	}
	return t
}

func (s *Session) prune() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tabs = slices.DeleteFunc(s.tabs, func(t *Tab) bool { return t.Page.Closed() })
	if s.active != nil && s.active.Page.Closed() {
		s.active = nil
		if len(s.tabs) > 0 {
			s.active = s.tabs[len(s.tabs)-1]
		}
	}
}

// TabInfo describes a tab.
type TabInfo struct {
	ID, URL, Title string
	Active         bool
}

// Tabs lists the open tabs.
func (s *Session) Tabs() []TabInfo {
	s.prune()
	s.mu.Lock()
	tabs := slices.Clone(s.tabs)
	active := s.active
	s.mu.Unlock()
	out := make([]TabInfo, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, TabInfo{ID: t.ID, URL: t.Page.URL(), Title: t.Page.Title(), Active: t == active})
	}
	return out
}

func (s *Session) tabByID(id string) (*Tab, error) {
	s.prune()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tabs {
		if strings.EqualFold(t.ID, id) {
			return t, nil
		}
	}
	return nil, fmt.Errorf("no tab %q (open tabs: %s)", id, s.tabIDsLocked())
}

func (s *Session) tabIDsLocked() string {
	var ids []string
	for _, t := range s.tabs {
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// SwitchTab makes the tab with the given id active.
func (s *Session) SwitchTab(id string) error {
	t, err := s.tabByID(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.active = t
	s.mu.Unlock()
	return nil
}

// CloseTab closes a tab ("" means the active one).
func (s *Session) CloseTab(id string) error {
	t := s.Active()
	if id != "" {
		var err error
		if t, err = s.tabByID(id); err != nil {
			return err
		}
	}
	t.close()
	s.prune()
	return nil
}

// ---------------------------------------------------------------------------
// Domain policy

func hostMatches(host string, domains []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, d := range domains {
		d = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "*."))
		if d == "" {
			continue
		}
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// allowRequest is the domain policy for what the tab's page requests.
func (t *Tab) allowRequest(r browser.RequestInfo) error {
	err := t.s.checkParsed(r.URL)
	if err != nil && r.Type == "Popup" {
		t.note("[popup blocked] %s: %v", r.URL, err)
	}
	return err
}

func (s *Session) checkURL(raw string) error {
	if raw == "" || raw == "about:blank" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL %q", raw)
	}
	if u.Scheme == "ws" || u.Scheme == "wss" {
		return fmt.Errorf("scheme %q is not allowed", u.Scheme)
	}
	return s.checkParsed(u)
}

func (s *Session) checkParsed(u *url.URL) error {
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	case "about", "data":
		return nil
	case "file":
		if s.opts.AllowFileURLs {
			return nil
		}
		return fmt.Errorf("scheme %q is not allowed", u.Scheme)
	default:
		return fmt.Errorf("scheme %q is not allowed", u.Scheme)
	}
	if hostMatches(u.Hostname(), s.opts.BlockedDomains) {
		return fmt.Errorf("domain %s is blocked", u.Hostname())
	}
	if len(s.opts.AllowedDomains) > 0 && !hostMatches(u.Hostname(), s.opts.AllowedDomains) {
		return fmt.Errorf("domain %s is not in the allowed domains (%s)", u.Hostname(), strings.Join(s.opts.AllowedDomains, ", "))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Element ids

// idFor returns the agent id of n, assigning one if needed. Loop only.
func (t *Tab) idFor(c *browser.Context, n *html.Node) (id int, fresh bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resetIfNewDoc(c)
	if id, ok := t.ids[n]; ok {
		return id, !t.shown[id]
	}
	t.s.mu.Lock()
	t.s.seq++
	id = t.s.seq
	t.s.mu.Unlock()
	t.ids[n] = id
	t.nodes[id] = n
	return id, true
}

func (t *Tab) resetIfNewDoc(c *browser.Context) {
	if t.ctx != c {
		t.ctx = c
		clear(t.ids)
		clear(t.nodes)
		clear(t.shown)
	}
}

func (t *Tab) markShown(ids []int) {
	t.mu.Lock()
	for _, id := range ids {
		t.shown[id] = true
	}
	t.mu.Unlock()
}

// ErrStale reports an id that does not belong to the current page.
var ErrStale = errors.New("stale element id")

// node resolves an id on the loop.
func (t *Tab) node(c *browser.Context, id int) (*html.Node, error) {
	t.mu.Lock()
	t.resetIfNewDoc(c)
	n := t.nodes[id]
	t.mu.Unlock()
	if n == nil {
		return nil, fmt.Errorf("%w: element [%d] is not on the current page (ids expire when the page navigates); call state again", ErrStale, id)
	}
	if !c.IsConnected(n) {
		return nil, fmt.Errorf("%w: element [%d] was removed from the page; call state again", ErrStale, id)
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// Running actions and settling

type snapshot struct {
	ctx     *browser.Context
	url     string
	version uint64
	tabs    int
}

func (t *Tab) do(fn func(c *browser.Context) error) error {
	var ferr error
	err := t.Page.Do(func(c *browser.Context) {
		if c == nil {
			ferr = errors.New("the page has no document yet")
			return
		}
		ferr = fn(c)
	})
	if err != nil {
		return err
	}
	return ferr
}

func (t *Tab) snap() snapshot {
	var sn snapshot
	_ = t.Page.Do(func(c *browser.Context) {
		sn.ctx = c
		if c != nil {
			sn.version = c.MutationVersion()
			if u := c.URL(); u != nil {
				sn.url = u.String()
			}
		}
	})
	t.s.mu.Lock()
	sn.tabs = len(t.s.tabs)
	t.s.mu.Unlock()
	return sn
}

// settle waits until the page is quiet: no pending navigation, document
// loaded, no requests in flight and no DOM change for SettleQuiet. The wait is
// capped at SettleMax, or NavigationWait while a navigation is pending.
// navigateUntil navigates and returns once the new document fires the
// lifecycle event (e.g. DOMContentLoaded), without waiting for load. The
// subscriber only signals channels: it runs on the page loop.
func (t *Tab) navigateUntil(ctx context.Context, rawURL, event string) error {
	// One channel keeps the events in order: the main document's "init"
	// comes before its DOMContentLoaded, iframes' events come later.
	events := make(chan browser.LifecycleEvent, 64)
	unsub := t.Page.Subscribe(func(ev browser.Event) {
		if le, ok := ev.(browser.LifecycleEvent); ok && (le.Name == "init" || le.Name == event) {
			select {
			case events <- le:
			default:
			}
		}
	})
	defer unsub()
	nctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- t.Page.Navigate(nctx, rawURL) }()
	loader := ""
	for {
		select {
		case err := <-done: // loaded (or failed) before we saw the event
			return err
		case le := <-events:
			switch {
			case le.Name == "init":
				// the first document, or the one that replaced it before
				// it got to event (location.replace while loading)
				loader = le.LoaderID
			case le.Name == event && loader != "" && le.LoaderID == loader:
				cancel() // stop waiting for load; the page keeps loading
				<-done
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// settleDOM waits until the DOM has been quiet for SettleQuiet, at most max,
// ignoring network activity and the load event.
func (t *Tab) settleDOM(ctx context.Context, max time.Duration) {
	start, quietSince := time.Now(), time.Now()
	var last uint64
	for time.Since(start) < max {
		var version uint64
		if err := t.Page.Do(func(c *browser.Context) {
			if c != nil {
				version = c.MutationVersion()
			}
		}); err != nil {
			return
		}
		if version != last {
			last, quietSince = version, time.Now()
		} else if time.Since(quietSince) >= t.s.opts.SettleQuiet {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (t *Tab) settle(ctx context.Context) {
	o := t.s.opts
	start := time.Now()
	var lastVersion uint64
	var lastCtx *browser.Context
	quietSince := time.Now()
	for {
		var navigating, loaded bool
		var inflight int
		var version uint64
		var cur *browser.Context
		if err := t.Page.Do(func(c *browser.Context) {
			cur = c
			if c != nil {
				navigating, loaded, inflight = c.LoadState()
				version = c.MutationVersion()
			}
		}); err != nil {
			return
		}
		if version != lastVersion || cur != lastCtx {
			lastVersion, lastCtx = version, cur
			quietSince = time.Now()
		}
		limit := o.SettleMax
		if navigating || !loaded {
			limit = o.NavigationWait
		}
		elapsed := time.Since(start)
		busy := navigating || !loaded || (inflight > 0 && elapsed < 1500*time.Millisecond)
		if !busy && time.Since(quietSince) >= o.SettleQuiet {
			return
		}
		if elapsed >= limit {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// outcome describes what changed between before and now.
func (t *Tab) outcome(before snapshot) (string, bool) {
	t.s.mu.Lock()
	active := t.s.active
	t.s.mu.Unlock()
	if active != nil && active != t {
		return fmt.Sprintf("switched to new tab %s (%s)", active.ID, active.Page.URL()), true
	}
	after := t.snap()
	t.mu.Lock()
	navErr := t.navErr
	t.mu.Unlock()
	switch {
	case after.ctx != before.ctx:
		return "navigated to " + after.url, true
	case after.url != before.url:
		return "navigated to " + after.url + " (same document)", true
	case navErr != "":
		return "navigation failed: " + navErr, false
	case after.version != before.version:
		return "page changed", true
	}
	return "no change", false
}

// Result is the outcome of an action.
type Result struct {
	// Summary is one line, e.g. `clicked [12] button "Save" -> page changed`.
	Summary string
	// Notes are dialogs, page errors and popups that happened meanwhile.
	Notes []string
	// Changed is true when the page navigated or its DOM changed.
	Changed bool
}

func (r Result) String() string {
	var sb strings.Builder
	sb.WriteString(r.Summary)
	for _, n := range r.Notes {
		sb.WriteString("\n")
		sb.WriteString(n)
	}
	return sb.String()
}

func (s *Session) act(ctx context.Context, t *Tab, what string, fn func(c *browser.Context) error) (Result, error) {
	before := t.snap()
	t.mu.Lock()
	t.navErr = "" // (an earlier action's)
	t.mu.Unlock()
	if err := t.do(fn); err != nil {
		return Result{Notes: t.takeNotes()}, err
	}
	t.settle(ctx)
	if s.Active() != t {
		s.Active().settle(ctx)
	}
	oc, changed := t.outcome(before)
	return Result{Summary: "[ok] " + what + " -> " + oc, Notes: t.takeNotes(), Changed: changed}, nil
}

// Navigate loads url in the active tab (or a new one) and waits for it.
func (s *Session) Navigate(ctx context.Context, rawURL string, newTab bool) (Result, error) {
	// A file URL can start with file:/ as well as file:///.
	scheme, rest, hasColon := strings.Cut(rawURL, ":")
	hasScheme := hasColon && (strings.HasPrefix(rest, "//") || scheme == "about" || scheme == "data" || strings.EqualFold(scheme, "file"))
	if !hasScheme {
		rawURL = "https://" + rawURL
	}
	if err := s.checkURL(rawURL); err != nil {
		return Result{}, err
	}
	var t *Tab
	if newTab {
		t = s.newTab()
	} else {
		t = s.Active()
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.NavigationWait)
	defer cancel()
	var err error
	switch s.opts.WaitUntil {
	case "domcontentloaded":
		err = t.navigateUntil(ctx, rawURL, "DOMContentLoaded")
	default:
		err = t.Page.Navigate(ctx, rawURL)
	}
	if err != nil {
		return Result{Notes: t.takeNotes()}, fmt.Errorf("navigation to %s failed: %v", rawURL, err)
	}
	if s.opts.WaitUntil == "load" || s.opts.WaitUntil == "domcontentloaded" {
		settle := min(500*time.Millisecond, s.opts.SettleMax)
		if s.opts.StopScriptsAfterLoad {
			// A long script task would block settling (and every later read):
			// stop scripts when the settle time is up, whatever runs then.
			stop := time.AfterFunc(settle, t.Page.Freeze)
			t.settleDOM(ctx, settle)
			stop.Stop()
			t.Page.Freeze()
		} else {
			t.settleDOM(ctx, settle)
		}
	} else {
		t.settle(ctx)
	}
	return Result{Summary: "[ok] navigated to " + t.Page.URL(), Notes: t.takeNotes(), Changed: true}, nil
}

// Back goes back in the active tab's history.
func (s *Session) Back(ctx context.Context) (Result, error) {
	t := s.Active()
	urls, cur := t.Page.HistoryEntries()
	if cur <= 0 || len(urls) == 0 {
		return Result{}, errors.New("there is no previous page in this tab's history")
	}
	return s.act(ctx, t, "back", func(c *browser.Context) error {
		go t.Page.GoHistory(-1)
		return nil
	})
}

// Forward goes forward in the active tab's history.
func (s *Session) Forward(ctx context.Context) (Result, error) {
	t := s.Active()
	urls, cur := t.Page.HistoryEntries()
	if cur >= len(urls)-1 {
		return Result{}, errors.New("there is no next page in this tab's history")
	}
	return s.act(ctx, t, "forward", func(c *browser.Context) error {
		go t.Page.GoHistory(1)
		return nil
	})
}

// Wait waits until a CSS selector matches or a text appears (either may be
// empty), up to timeout; with both empty it just lets the page settle.
func (s *Session) Wait(ctx context.Context, selector, text string, timeout time.Duration) (Result, error) {
	t := s.Active()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if timeout > 40*time.Second {
		timeout = 40 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		found := false
		err := t.do(func(c *browser.Context) error {
			found = true
			if selector != "" {
				n, err := c.QuerySelector(c.Document(), selector)
				if err != nil {
					return fmt.Errorf("invalid selector %q: %v", selector, err)
				}
				found = n != nil && c.IsVisible(n)
			}
			if found && text != "" {
				found = strings.Contains(strings.ToLower(pageText(c)), strings.ToLower(text))
			}
			return nil
		})
		if err != nil {
			return Result{}, err
		}
		if found && (selector != "" || text != "") {
			return Result{Summary: "[ok] found " + describeWait(selector, text), Notes: t.takeNotes()}, nil
		}
		if time.Now().After(deadline) {
			if selector == "" && text == "" {
				return Result{Summary: fmt.Sprintf("[ok] waited %s", timeout), Notes: t.takeNotes()}, nil
			}
			return Result{Notes: t.takeNotes()}, fmt.Errorf("timed out after %s waiting for %s", timeout, describeWait(selector, text))
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func describeWait(selector, text string) string {
	var parts []string
	if selector != "" {
		parts = append(parts, "selector "+selector)
	}
	if text != "" {
		parts = append(parts, fmt.Sprintf("text %q", text))
	}
	return strings.Join(parts, " and ")
}
