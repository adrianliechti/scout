package webdriver

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"sort"

	"github.com/adrianliechti/scout/internal/wire"
)

func init() {
	bidiHandlers["session.status"] = func(ss *Session, r *bidiRequest) (any, error) {
		if ss != nil {
			return map[string]any{"ready": false, "message": "already connected to a session"}, nil
		}
		return map[string]any{"ready": true, "message": "scout is ready to create a session"}, nil
	}
	bidiHandlers["session.new"] = bidiNewSession
	bidiHandlers["session.end"] = func(ss *Session, r *bidiRequest) (any, error) {
		if !ss.bidiOnly {
			return nil, errorf(errUnsupportedOperation, "a session created over HTTP ends with DELETE /session/{id}")
		}
		return nil, nil // the connection ends the session after replying
	}

	bidiHandlers["browser.close"] = func(ss *Session, r *bidiRequest) (any, error) { return nil, nil }
	bidiHandlers["browser.getUserContexts"] = func(ss *Session, r *bidiRequest) (any, error) {
		ss.mu.Lock()
		defer ss.mu.Unlock()
		ids := make([]string, 0, len(ss.bidi.users))
		for id := range ss.bidi.users {
			if id != "default" {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		out := []any{map[string]any{"userContext": "default"}}
		for _, id := range ids {
			out = append(out, map[string]any{"userContext": id})
		}
		return map[string]any{"userContexts": out}, nil
	}
	bidiHandlers["browser.createUserContext"] = func(ss *Session, r *bidiRequest) (any, error) {
		bo := ss.bopts
		var insecure bool
		if err := r.decode("acceptInsecureCerts", &insecure, false); err != nil {
			return nil, err
		}
		var proxy map[string]any
		if err := r.decode("proxy", &proxy, false); err != nil {
			return nil, err
		}
		if insecure || proxy != nil {
			tr, err := transportFor(insecure, proxy)
			if err != nil {
				return nil, err
			}
			bo.Transport, bo.HTTPClient = tr, nil
		}
		u := &userCtx{id: newHexID(), b: newBrowser(bo)}
		ss.mu.Lock()
		ss.bidi.users[u.id] = u
		ss.mu.Unlock()
		return map[string]any{"userContext": u.id}, nil
	}
	bidiHandlers["browser.removeUserContext"] = func(ss *Session, r *bidiRequest) (any, error) {
		id, err := r.str("userContext", true)
		if err != nil {
			return nil, err
		}
		if id == "default" {
			return nil, errorf(errInvalidArgument, "the default user context cannot be removed")
		}
		ss.mu.Lock()
		u := ss.bidi.users[id]
		delete(ss.bidi.users, id)
		var pages []*pageState
		for _, ps := range ss.pages {
			if ps.user == id {
				pages = append(pages, ps)
			}
		}
		ss.mu.Unlock()
		if u == nil {
			return nil, errorf(errNoSuchUserContext, "no such user context: %s", id)
		}
		for _, ps := range pages {
			ss.closePage(ps)
		}
		u.b.Close()
		return nil, nil
	}
	bidiHandlers["browser.getClientWindows"] = func(ss *Session, r *bidiRequest) (any, error) {
		ss.mu.Lock()
		var tops []*bctx
		for _, b := range ss.bidi.ctxOrder() {
			if b.parent == nil && !b.closed {
				tops = append(tops, b)
			}
		}
		ss.mu.Unlock()
		out := []any{}
		for i, b := range tops {
			w, h := b.ps.page.Viewport()
			out = append(out, map[string]any{"clientWindow": b.id, "active": i == 0, "state": "normal", "x": 0, "y": 0, "width": w, "height": h})
		}
		return map[string]any{"clientWindows": out}, nil
	}
	bidiHandlers["browser.setClientWindowState"] = func(ss *Session, r *bidiRequest) (any, error) {
		id, err := r.str("clientWindow", true)
		if err != nil {
			return nil, err
		}
		b := ss.contextByID(id)
		if b == nil || b.parent != nil {
			return nil, errorf("no such client window", "no such client window: %s", id)
		}
		var p struct {
			State         string
			Width, Height *int
		}
		raw, _ := json.Marshal(r.params, wire.Encode)
		_ = json.Unmarshal(raw, &p, wire.Decode)
		if p.State == "normal" && p.Width != nil && p.Height != nil && *p.Width > 0 && *p.Height > 0 {
			b.ps.page.SetViewport(*p.Width, *p.Height)
		}
		w, h := b.ps.page.Viewport()
		return map[string]any{"clientWindow": b.id, "active": true, "state": "normal", "x": 0, "y": 0, "width": w, "height": h}, nil
	}
	bidiHandlers["browser.setDownloadBehavior"] = func(ss *Session, r *bidiRequest) (any, error) { return nil, nil }
}

func bidiNewSession(ss *Session, r *bidiRequest) (any, error) {
	if ss != nil {
		return nil, errorf(errSessionNotCreated, "session not created: this connection already has a session")
	}
	s := r.conn.srv
	if s.opts.MaxSessions > 0 && s.Sessions() >= s.opts.MaxSessions {
		return nil, errorf(errSessionNotCreated, "session not created: the maximum number of active sessions (%d) is reached", s.opts.MaxSessions)
	}
	req := &request{body: r.params}
	if !req.has("capabilities") {
		req.body = map[string]jsontext.Value{"capabilities": jsontext.Value(`{}`)}
		for k, v := range r.params {
			req.body[k] = v
		}
	}
	caps, err := processCapabilities(req)
	if err != nil {
		return nil, err
	}
	nss, err := s.startSession(caps, "", true)
	if err != nil {
		return nil, err
	}
	r.conn.attach(nss)
	out := map[string]any{}
	for k, v := range nss.caps {
		out[k] = v
	}
	delete(out, "webSocketUrl")
	out["webSocketUrl"] = true
	return map[string]any{"sessionId": nss.id, "capabilities": out}, nil
}

// closePage closes a page and forgets it.
func (ss *Session) closePage(ps *pageState) {
	ss.shutdownPage(ps)
	ss.mu.Lock()
	for i, x := range ss.pages {
		if x == ps {
			ss.pages = append(ss.pages[:i:i], ss.pages[i+1:]...)
			break
		}
	}
	ss.mu.Unlock()
}

// shutdownPage closes a page: open prompts are answered first so that the
// loop is free to dispose of the document, and the BiDi state is told
// directly, since shutdown has removed the page's event subscriber.
func (ss *Session) shutdownPage(ps *pageState) {
	ps.shutdown()
	ps.page.Close()
	if ss.bidi != nil {
		ss.onPageClosed(ps)
	}
}
