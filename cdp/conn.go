package cdp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/wire"
)

// Conn is one WebSocket client connection.
type Conn struct {
	srv  *Server
	ws   *websocket.Conn
	seq  int64
	ctx  context.Context
	stop context.CancelFunc

	outMu  sync.Mutex
	outC   *sync.Cond
	out    [][]byte
	closed bool

	mu              sync.Mutex
	root            *Session
	sessions        map[string]*Session
	discover        bool
	autoAttach      bool
	waitForDebugger bool
}

var connSeq atomic.Int64

func newConn(s *Server, ws *websocket.Conn) *Conn {
	c := &Conn{srv: s, ws: ws, seq: connSeq.Add(1), sessions: map[string]*Session{}}
	c.outC = sync.NewCond(&c.outMu)
	return c
}

// Session is a CDP session: the root session of a connection or a flattened
// session attached to a target.
type Session struct {
	conn   *Conn
	id     string
	target *target // nil for a browser session

	mu        sync.Mutex
	enabled   map[string]bool
	lifecycle bool
	detached  bool

	// DOM node ids (per session, like Chrome)
	nodeIDs  map[*html.Node]int64
	nodes    map[int64]*html.Node
	nextNode int64

	// Commands of a session run in order on the session's worker, so a
	// blocked command (e.g. one that opened a dialog) only stalls its own
	// session.
	qmu     sync.Mutex
	qc      *sync.Cond
	q       []*request
	qclosed bool
}

func (c *Conn) newSession(id string, t *target) *Session {
	s := &Session{conn: c, id: id, target: t, enabled: map[string]bool{}}
	s.qc = sync.NewCond(&s.qmu)
	s.resetNodes()
	go s.work()
	if id != "" {
		c.mu.Lock()
		c.sessions[id] = s
		c.mu.Unlock()
	}
	if t != nil {
		t.attach(s)
	}
	return s
}

func (s *Session) enqueue(r *request) {
	s.qmu.Lock()
	if s.qclosed {
		s.qmu.Unlock()
		r.reply(nil, errorf(-32001, "Session with given id not found."))
		return
	}
	s.q = append(s.q, r)
	s.qc.Signal()
	s.qmu.Unlock()
}

func (s *Session) work() {
	for {
		s.qmu.Lock()
		for len(s.q) == 0 && !s.qclosed {
			s.qc.Wait()
		}
		if len(s.q) == 0 {
			s.qmu.Unlock()
			return
		}
		r := s.q[0]
		s.q = s.q[1:]
		s.qmu.Unlock()
		res, err := s.conn.handle(r)
		if !errors.Is(err, errAsync) {
			r.reply(res, err)
		}
	}
}

func (s *Session) resetNodes() {
	s.mu.Lock()
	s.nodeIDs = map[*html.Node]int64{}
	s.nodes = map[int64]*html.Node{}
	s.mu.Unlock()
}

func (s *Session) isEnabled(domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled[domain] && !s.detached
}

func (s *Session) setEnabled(domain string, on bool) {
	s.mu.Lock()
	s.enabled[domain] = on
	s.mu.Unlock()
}

// event sends an event on this session.
func (s *Session) event(method string, params any) {
	if params == nil {
		params = struct{}{}
	}
	m := map[string]any{"method": method, "params": params}
	if s.id != "" {
		m["sessionId"] = s.id
	}
	s.conn.send(m)
}

func (s *Session) detach() {
	s.mu.Lock()
	if s.detached {
		s.mu.Unlock()
		return
	}
	s.detached = true
	s.mu.Unlock()
	s.qmu.Lock()
	s.qclosed = true
	s.qc.Broadcast()
	s.qmu.Unlock()
	if s.target != nil {
		s.target.detach(s)
	}
	s.conn.mu.Lock()
	delete(s.conn.sessions, s.id)
	s.conn.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Messages

type inMessage struct {
	ID        int64          `json:"id"`
	Method    string         `json:"method"`
	Params    jsontext.Value `json:"params"`
	SessionID string         `json:"sessionId"`
}

// Error is a protocol error.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func errorf(code int, msg string) *Error { return &Error{Code: code, Message: msg} }

func serverError(msg string) *Error { return &Error{Code: -32000, Message: msg} }

func invalidParams(msg string) *Error { return &Error{Code: -32602, Message: msg} }

// errAsync tells the dispatcher that the handler replies later.
var errAsync = errors.New("async reply")

type request struct {
	id      int64
	method  string
	params  jsontext.Value
	s       *Session
	replied atomic.Bool
}

func (r *request) decode(v any) error {
	if len(r.params) == 0 || string(r.params) == "null" {
		return nil
	}
	if err := json.Unmarshal(r.params, v, wire.Decode); err != nil {
		return invalidParams("Invalid parameters: " + err.Error())
	}
	return nil
}

func (r *request) reply(result any, err error) {
	if r.replied.Swap(true) {
		return
	}
	m := map[string]any{"id": r.id}
	if r.s != nil && r.s.id != "" {
		m["sessionId"] = r.s.id
	}
	if err != nil {
		var pe *Error
		if !errors.As(err, &pe) {
			pe = serverError(err.Error())
		}
		m["error"] = pe
	} else {
		if result == nil {
			result = struct{}{}
		}
		m["result"] = result
	}
	r.s.conn.send(m)
}

func (c *Conn) send(v any) {
	b, err := json.Marshal(v, wire.Encode)
	if err != nil {
		c.srv.log.Error("cdp: marshal", "err", err)
		return
	}
	c.outMu.Lock()
	if !c.closed {
		c.out = append(c.out, b)
		c.outC.Signal()
	}
	c.outMu.Unlock()
}

func (c *Conn) writer() {
	for {
		c.outMu.Lock()
		for len(c.out) == 0 && !c.closed {
			c.outC.Wait()
		}
		if c.closed && len(c.out) == 0 {
			c.outMu.Unlock()
			return
		}
		batch := c.out
		c.out = nil
		c.outMu.Unlock()
		for _, b := range batch {
			if tr := c.srv.opts.Trace; tr != nil {
				tr("->", b)
			}
			if err := c.ws.Write(c.ctx, websocket.MessageText, b); err != nil {
				c.stop()
				return
			}
		}
	}
}

func (c *Conn) run(parent context.Context) {
	c.ctx, c.stop = context.WithCancel(context.Background())
	go func() {
		select {
		case <-parent.Done():
		case <-c.ctx.Done():
		}
	}()
	done := make(chan struct{})
	go func() { c.writer(); close(done) }()
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			break
		}
		if tr := c.srv.opts.Trace; tr != nil {
			tr("<-", data)
		}
		var m inMessage
		if err := json.Unmarshal(data, &m, wire.Decode); err != nil {
			c.send(map[string]any{"id": m.ID, "error": errorf(-32700, "Message must be a valid JSON")})
			continue
		}
		c.dispatch(&m)
	}
	c.shutdown()
	c.outMu.Lock()
	c.closed = true
	c.outC.Broadcast()
	c.outMu.Unlock()
	<-done
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *Conn) shutdown() {
	c.mu.Lock()
	sessions := make([]*Session, 0, len(c.sessions)+1)
	for _, s := range c.sessions {
		sessions = append(sessions, s)
	}
	root := c.root
	c.mu.Unlock()
	for _, s := range sessions {
		s.detach()
	}
	if root != nil {
		root.detach()
	}
	c.stop()
}

func (c *Conn) dispatch(m *inMessage) {
	s := c.root
	if m.SessionID != "" {
		c.mu.Lock()
		s = c.sessions[m.SessionID]
		c.mu.Unlock()
		if s == nil {
			c.send(map[string]any{"id": m.ID, "sessionId": m.SessionID,
				"error": errorf(-32001, "Session with given id not found.")})
			return
		}
	}
	r := &request{id: m.ID, method: m.Method, params: m.Params, s: s}
	if immediate[m.Method] {
		res, err := c.handle(r)
		if !errors.Is(err, errAsync) {
			r.reply(res, err)
		}
		return
	}
	s.enqueue(r)
}

// immediate methods bypass the session queue (they must not wait behind a
// command that is blocked on them).
var immediate = map[string]bool{"Page.handleJavaScriptDialog": true}

func (c *Conn) handle(r *request) (res any, err error) {
	defer func() {
		if p := recover(); p != nil {
			c.srv.log.Error("cdp: handler panic", "method", r.method, "panic", p)
			res, err = nil, serverError("Internal error")
		}
	}()
	domain, _, _ := strings.Cut(r.method, ".")
	if h := handlers[r.method]; h != nil {
		if r.s.target == nil && pageDomains[domain] {
			return nil, errorf(-32601, "'"+r.method+"' wasn't found")
		}
		return h(r)
	}
	// Generic enable/disable and setters for domains we do not model.
	_, name, _ := strings.Cut(r.method, ".")
	switch {
	case name == "enable":
		r.s.setEnabled(domain, true)
		return struct{}{}, nil
	case name == "disable":
		r.s.setEnabled(domain, false)
		return struct{}{}, nil
	case noopDomains[domain] || strings.HasPrefix(name, "set"):
		return struct{}{}, nil
	}
	return nil, errorf(-32601, "'"+r.method+"' wasn't found")
}

type handler func(r *request) (any, error)

// handlers is filled by the domain files' init functions.
var handlers = map[string]handler{}

// pageDomains are only available on target sessions.
var pageDomains = map[string]bool{
	"Page": true, "Runtime": true, "DOM": true, "Input": true, "Network": true, "Emulation": true,
	"Log": true, "Performance": true, "CSS": true, "Accessibility": true, "Overlay": true, "Fetch": true,
}

// noopDomains accept every method with an empty result.
var noopDomains = map[string]bool{
	"Inspector": true, "Overlay": true, "Security": true, "ServiceWorker": true, "Profiler": true,
	"HeapProfiler": true, "Audits": true, "Autofill": true, "Animation": true, "LayerTree": true,
	"DOMStorage": true, "Database": true, "IndexedDB": true, "CacheStorage": true, "BackgroundService": true,
	"Media": true, "WebAuthn": true, "DeviceAccess": true, "Preload": true, "FedCm": true, "PWA": true,
	"Tracing": true, "Memory": true, "DOMDebugger": true, "EventBreakpoints": true, "DOMSnapshot": true,
}

func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

// ---------------------------------------------------------------------------
// Target announcements to connections

func (c *Conn) targetCreated(t *target) {
	c.mu.Lock()
	discover, auto, wait := c.discover, c.autoAttach, c.waitForDebugger
	root := c.root
	c.mu.Unlock()
	if root == nil || root.target != nil {
		return
	}
	if discover {
		root.event("Target.targetCreated", map[string]any{"targetInfo": t.info()})
	}
	if auto {
		c.attach(root, t, wait)
	}
}

func (c *Conn) targetDestroyed(t *target) {
	c.mu.Lock()
	var gone []*Session
	for _, s := range c.sessions {
		if s.target == t {
			gone = append(gone, s)
		}
	}
	discover := c.discover
	root := c.root
	c.mu.Unlock()
	for _, s := range gone {
		s.detach()
		if root != nil && root.target == nil {
			root.event("Target.detachedFromTarget", map[string]any{"sessionId": s.id, "targetId": t.id})
		}
	}
	if discover && root != nil && root.target == nil {
		root.event("Target.targetDestroyed", map[string]any{"targetId": t.id})
	}
}

func (c *Conn) targetInfoChanged(t *target) {
	c.mu.Lock()
	discover := c.discover
	root := c.root
	c.mu.Unlock()
	if discover && root != nil && root.target == nil {
		root.event("Target.targetInfoChanged", map[string]any{"targetInfo": t.info()})
	}
}

// attach creates a flattened session for t and announces it on parent.
func (c *Conn) attach(parent *Session, t *target, waiting bool) *Session {
	s := c.newSession(randomID(), t)
	info := t.info()
	info["attached"] = true
	parent.event("Target.attachedToTarget", map[string]any{
		"sessionId":          s.id,
		"targetInfo":         info,
		"waitingForDebugger": waiting,
	})
	return s
}
