package webdriver

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/browser/ax"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// ---------------------------------------------------------------------------
// log

var consoleLevels = map[string]string{
	"log": "info", "info": "info", "warning": "warn", "warn": "warn", "error": "error", "debug": "debug",
	"assert": "error", "trace": "debug", "dir": "info", "dirxml": "info", "table": "info", "count": "info",
	"timeEnd": "info", "timeLog": "info", "group": "info", "groupCollapsed": "info", "groupEnd": "info", "clear": "info",
}

// ctxOfDoc returns the browsing context showing document c (on its loop).
func (ss *Session) ctxOfDoc(c *browser.Context) *bctx {
	if c == nil {
		return nil
	}
	f := c.Frame()
	ss.mu.Lock()
	defer ss.mu.Unlock()
	id, ok := ss.frameIDs[f]
	if !ok {
		return nil
	}
	return ss.bidi.ctxs[id]
}

func (ss *Session) onConsole(ps *pageState, e browser.ConsoleEvent) {
	if !ss.subscribed("log.entryAdded") {
		return
	}
	b := ss.ctxOfDoc(e.Context)
	if b == nil || e.Context.Disposed() {
		return
	}
	re := ss.realmOfWorld(e.Context, b)
	args := []any{}
	for _, a := range e.Args {
		v, err := ss.serialize(e.Context, re, a, serOpts{maxDom: 0, maxObj: 1, shadow: "none"}, "none")
		if err != nil {
			v = map[string]any{"type": "undefined"}
		}
		args = append(args, v)
	}
	method := e.Level
	switch method {
	case "warning":
		method = "warn"
	case "startGroup", "startGroupCollapsed", "endGroup":
		method = map[string]string{"startGroup": "group", "startGroupCollapsed": "groupCollapsed", "endGroup": "groupEnd"}[method]
	}
	level := consoleLevels[e.Level]
	if level == "" {
		level = "info"
	}
	ss.emit("log.entryAdded", b.id, map[string]any{
		"type":       "console",
		"method":     method,
		"level":      level,
		"source":     map[string]any{"realm": re.id, "context": b.id},
		"text":       e.Text,
		"timestamp":  e.Time.UnixMilli(),
		"args":       args,
		"stackTrace": map[string]any{"callFrames": []any{}},
	})
}

func (ss *Session) onException(ps *pageState, e browser.ExceptionEvent) {
	if !ss.subscribed("log.entryAdded") {
		return
	}
	b := ss.ctxOfDoc(e.Context)
	if b == nil {
		return
	}
	src := map[string]any{"context": b.id}
	if !e.Context.Disposed() {
		src["realm"] = ss.realmOfWorld(e.Context, b).id
	}
	ss.emit("log.entryAdded", b.id, map[string]any{
		"type":       "javascript",
		"level":      "error",
		"source":     src,
		"text":       uncaught(e.Message),
		"timestamp":  timestamp(),
		"stackTrace": map[string]any{"callFrames": parseStack(e.Stack)},
	})
}

// uncaught words an uncaught exception's text as Chrome does.
func uncaught(msg string) string {
	if strings.HasPrefix(msg, "Uncaught") {
		return msg
	}
	return "Uncaught " + msg
}

// ---------------------------------------------------------------------------
// network

// netReq is a request seen by the session.
type netReq struct {
	id       string
	ctx      string
	nav      any
	ps       *pageState
	request  map[string]any
	response map[string]any
	reqBody  []byte
	resBody  []byte
	done     bool
	started  time.Time
}

type collector struct {
	id    string
	types map[string]bool
	max   int
}

const maxKeptBodies = 64 << 20

func headerList(h http.Header) ([]any, int) {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	out := []any{}
	size := 0
	for _, k := range names {
		for _, v := range h[k] {
			out = append(out, map[string]any{"name": k, "value": map[string]any{"type": "string", "value": v}})
			size += len(k) + len(v) + 4
		}
	}
	return out, size
}

func cookieList(h http.Header) []any {
	out := []any{}
	for _, c := range (&http.Request{Header: h}).Cookies() {
		out = append(out, map[string]any{"name": c.Name, "value": map[string]any{"type": "string", "value": c.Value},
			"domain": "", "path": "/", "size": len(c.Name) + len(c.Value), "httpOnly": false, "secure": false, "sameSite": "none"})
	}
	return out
}

var destinations = map[string]string{"Document": "document", "Script": "script", "Stylesheet": "style", "Image": "image", "Font": "font", "Media": "video"}

func timings(start time.Time) map[string]any {
	t := float64(start.UnixMilli())
	return map[string]any{"timeOrigin": t, "requestTime": t, "redirectStart": 0, "redirectEnd": 0, "fetchStart": t,
		"dnsStart": t, "dnsEnd": t, "connectStart": t, "connectEnd": t, "tlsStart": t, "requestStart": t,
		"responseStart": t, "responseEnd": t}
}

func (ss *Session) onRequest(ps *pageState, e browser.RequestEvent) {
	ss.mu.Lock()
	ctx := ss.bidi.loaders[e.LoaderID]
	if ctx == "" {
		if b := ss.bidi.ctxs[ps.page.ID]; b != nil {
			ctx = b.id
		}
	}
	nav := any(nil)
	if e.Type == "Document" && e.LoaderID != "" {
		nav = e.LoaderID
	}
	headers, hsize := headerList(e.Headers)
	req := map[string]any{
		"request": e.ID, "url": e.URL, "method": e.Method, "headers": headers, "cookies": cookieList(e.Headers),
		"headersSize": hsize, "bodySize": len(e.PostData), "destination": destinations[e.Type], "initiatorType": nil,
		"timings": timings(e.Time),
	}
	nr := &netReq{id: e.ID, ctx: ctx, nav: nav, ps: ps, request: req, started: e.Time}
	if e.PostData != "" {
		nr.reqBody = []byte(e.PostData)
	}
	ss.keepRequestLocked(nr)
	ss.mu.Unlock()
	if ctx == "" {
		return
	}
	ss.emit("network.beforeRequestSent", ctx, map[string]any{
		"context": ctx, "isBlocked": false, "navigation": nav, "redirectCount": 0, "request": req,
		"timestamp": e.Time.UnixMilli(), "initiator": map[string]any{"type": "other"}, "intercepts": []any{},
	})
}

func (ss *Session) keepRequestLocked(nr *netReq) {
	b := ss.bidi
	b.requests[nr.id] = nr
	b.reqOrder = append(b.reqOrder, nr.id)
	for len(b.reqOrder) > 2000 || b.reqBytes > maxKeptBodies {
		old := b.requests[b.reqOrder[0]]
		if old != nil {
			b.reqBytes -= len(old.resBody) + len(old.reqBody)
		}
		delete(b.requests, b.reqOrder[0])
		b.reqOrder = b.reqOrder[1:]
	}
}

func (ss *Session) onResponse(ps *pageState, e browser.ResponseEvent) {
	ss.mu.Lock()
	nr := ss.bidi.requests[e.ID]
	if nr == nil {
		ss.mu.Unlock()
		return
	}
	headers, hsize := headerList(e.Headers)
	nr.response = map[string]any{
		"url": e.URL, "protocol": "http/1.1", "status": e.Status, "statusText": e.StatusText, "fromCache": false,
		"headers": headers, "mimeType": e.MimeType, "bytesReceived": 0, "headersSize": hsize, "bodySize": 0,
		"content": map[string]any{"size": 0},
	}
	params := ss.netParamsLocked(nr, e.Time)
	ss.mu.Unlock()
	if nr.ctx != "" {
		ss.emit("network.responseStarted", nr.ctx, params)
	}
}

func (ss *Session) netParamsLocked(nr *netReq, t time.Time) map[string]any {
	m := map[string]any{
		"context": nr.ctx, "isBlocked": false, "navigation": nr.nav, "redirectCount": 0, "request": nr.request,
		"timestamp": t.UnixMilli(), "intercepts": []any{},
	}
	if nr.response != nil {
		m["response"] = nr.response
	}
	return m
}

func (ss *Session) onRequestFinished(ps *pageState, e browser.RequestFinishedEvent) {
	ss.mu.Lock()
	nr := ss.bidi.requests[e.ID]
	if nr == nil || nr.done {
		ss.mu.Unlock()
		return
	}
	nr.done = true
	if e.Err != nil || nr.response == nil {
		params := ss.netParamsLocked(nr, e.Time)
		txt := "net::ERR_FAILED"
		if e.Err != nil {
			if t := netErrorText(e.Err); t != "" {
				txt = t
			}
		}
		params["errorText"] = txt
		delete(params, "response")
		ss.mu.Unlock()
		if nr.ctx != "" {
			ss.emit("network.fetchError", nr.ctx, params)
		}
		return
	}
	res := map[string]any{}
	for k, v := range nr.response {
		res[k] = v
	}
	res["bytesReceived"], res["bodySize"] = e.Size, e.Size
	res["content"] = map[string]any{"size": e.Size}
	nr.response = res
	if len(ss.bidi.collect) > 0 && e.Body != nil {
		nr.resBody = append([]byte(nil), e.Body...)
		ss.bidi.reqBytes += len(nr.resBody)
	}
	params := ss.netParamsLocked(nr, e.Time)
	ss.mu.Unlock()
	if nr.ctx != "" {
		ss.emit("network.responseCompleted", nr.ctx, params)
	}
}

func init() {
	bidiHandlers["network.addDataCollector"] = func(ss *Session, r *bidiRequest) (any, error) {
		var types []string
		if err := r.decode("dataTypes", &types, true); err != nil {
			return nil, err
		}
		var size int
		if err := r.decode("maxEncodedDataSize", &size, true); err != nil {
			return nil, err
		}
		c := &collector{id: newID(), types: map[string]bool{}, max: size}
		for _, t := range types {
			if t != "request" && t != "response" {
				return nil, errorf(errInvalidArgument, "unknown data type %q", t)
			}
			c.types[t] = true
		}
		ss.mu.Lock()
		ss.bidi.collect[c.id] = c
		ss.mu.Unlock()
		return map[string]any{"collector": c.id}, nil
	}
	bidiHandlers["network.removeDataCollector"] = func(ss *Session, r *bidiRequest) (any, error) {
		id, err := r.str("collector", true)
		if err != nil {
			return nil, err
		}
		ss.mu.Lock()
		defer ss.mu.Unlock()
		if ss.bidi.collect[id] == nil {
			return nil, errorf("no such network collector", "no such network collector: %s", id)
		}
		delete(ss.bidi.collect, id)
		return nil, nil
	}
	bidiHandlers["network.getData"] = func(ss *Session, r *bidiRequest) (any, error) {
		typ, err := r.str("dataType", true)
		if err != nil {
			return nil, err
		}
		id, err := r.str("request", true)
		if err != nil {
			return nil, err
		}
		ss.mu.Lock()
		defer ss.mu.Unlock()
		nr := ss.bidi.requests[id]
		if nr == nil {
			return nil, errorf(errNoSuchNetworkData, "no such network data for request %s", id)
		}
		var data []byte
		switch typ {
		case "response":
			if !nr.done {
				return nil, errorf(errUnavailableData, "the response of request %s is not complete", id)
			}
			data = nr.resBody
		case "request":
			data = nr.reqBody
		default:
			return nil, errorf(errInvalidArgument, "unknown data type %q", typ)
		}
		if data == nil && typ == "response" {
			return nil, errorf(errNoSuchNetworkData, "no data collected for request %s", id)
		}
		return map[string]any{"bytes": map[string]any{"type": "base64", "value": base64.StdEncoding.EncodeToString(data)}}, nil
	}
	bidiHandlers["network.disownData"] = func(ss *Session, r *bidiRequest) (any, error) { return nil, nil }
	bidiHandlers["network.setCacheBehavior"] = func(ss *Session, r *bidiRequest) (any, error) { return nil, nil }
	bidiHandlers["network.setExtraHeaders"] = func(ss *Session, r *bidiRequest) (any, error) {
		var hs []struct {
			Name  string
			Value struct{ Type, Value string }
		}
		if err := r.decode("headers", &hs, true); err != nil {
			return nil, err
		}
		h := http.Header{}
		for _, x := range hs {
			h.Add(x.Name, x.Value.Value)
		}
		pages, err := ss.pagesFor(r)
		if err != nil {
			return nil, err
		}
		for _, ps := range pages {
			ps.page.SetExtraHeaders(h)
		}
		return nil, nil
	}
	for _, m := range []string{"network.addIntercept", "network.continueWithAuth", "network.provideResponse"} {
		bidiHandlers[m] = func(ss *Session, r *bidiRequest) (any, error) {
			return nil, errorf(errUnsupportedOperation, "unsupported operation: scout does not intercept requests")
		}
	}
	bidiHandlers["network.removeIntercept"] = func(ss *Session, r *bidiRequest) (any, error) {
		return nil, errorf(errNoSuchIntercept, "no such intercept")
	}
	for _, m := range []string{"network.continueRequest", "network.continueResponse", "network.failRequest"} {
		bidiHandlers[m] = func(ss *Session, r *bidiRequest) (any, error) {
			return nil, errorf(errNoSuchRequest, "no such request: no request is blocked")
		}
	}
}

// pagesFor resolves optional contexts / userContexts parameters to pages
// (all pages if neither is given).
func (ss *Session) pagesFor(r *bidiRequest) ([]*pageState, error) {
	var ctxs, users []string
	if err := r.decode("contexts", &ctxs, false); err != nil {
		return nil, err
	}
	if err := r.decode("userContexts", &users, false); err != nil {
		return nil, err
	}
	want := map[*pageState]bool{}
	for _, id := range ctxs {
		b := ss.contextByID(id)
		if b == nil {
			return nil, errorf(errNoSuchFrame, "no such frame: %s", id)
		}
		want[b.ps] = true
	}
	userSet := map[string]bool{}
	for _, u := range users {
		if ss.userContext(u) == nil {
			return nil, errorf(errNoSuchUserContext, "no such user context: %s", u)
		}
		userSet[u] = true
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var out []*pageState
	for _, ps := range ss.pages {
		if (len(ctxs) == 0 && len(users) == 0) || want[ps] || userSet[ps.user] {
			out = append(out, ps)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// storage

// partition resolves a storage partition to a user context's browser and
// an optional source origin.
func (ss *Session) partition(r *bidiRequest) (*userCtx, *url.URL, map[string]any, error) {
	var p struct {
		Type         string
		Context      string
		UserContext  string
		SourceOrigin string
	}
	if err := r.decode("partition", &p, false); err != nil {
		return nil, nil, nil, err
	}
	user := "default"
	var origin *url.URL
	key := map[string]any{}
	switch p.Type {
	case "context":
		b := ss.contextByID(p.Context)
		if b == nil {
			return nil, nil, nil, errorf(errNoSuchFrame, "no such frame: %s", p.Context)
		}
		user = b.ps.user
		_ = ss.inCtx(b, func(c *browser.Context) error { u := *c.URL(); origin = &u; return nil })
	case "storageKey", "":
		if p.UserContext != "" {
			user = p.UserContext
		}
		if p.SourceOrigin != "" {
			u, err := url.Parse(p.SourceOrigin)
			if err != nil {
				return nil, nil, nil, errorf(errInvalidArgument, "invalid sourceOrigin")
			}
			origin = u
			key["sourceOrigin"] = p.SourceOrigin
		}
	default:
		return nil, nil, nil, errorf(errInvalidArgument, "unknown partition type %q", p.Type)
	}
	u := ss.userContext(user)
	if u == nil {
		return nil, nil, nil, errorf(errNoSuchUserContext, "no such user context: %s", user)
	}
	key["userContext"] = user
	return u, origin, key, nil
}

func bidiCookie(r browser.CookieRecord) map[string]any {
	c := cookieJSON(r)
	m := map[string]any{
		"name":     r.Name,
		"value":    map[string]any{"type": "string", "value": r.Value},
		"domain":   c["domain"],
		"path":     r.Path,
		"size":     len(r.Name) + len(r.Value),
		"httpOnly": r.HttpOnly,
		"secure":   r.Secure,
		"sameSite": strings.ToLower(c["sameSite"].(string)),
	}
	if !r.Expires.IsZero() {
		m["expiry"] = r.Expires.Unix()
	}
	return m
}

type cookieFilter struct {
	Name     *string
	Value    *struct{ Type, Value string }
	Domain   *string
	Path     *string
	Size     *int
	HTTPOnly *bool `json:"httpOnly"`
	Secure   *bool
	SameSite *string
	Expiry   *int64
}

func (f *cookieFilter) match(r browser.CookieRecord) bool {
	if f == nil {
		return true
	}
	c := bidiCookie(r)
	switch {
	case f.Name != nil && *f.Name != r.Name,
		f.Value != nil && f.Value.Value != r.Value,
		f.Domain != nil && strings.TrimPrefix(*f.Domain, ".") != strings.TrimPrefix(c["domain"].(string), "."),
		f.Path != nil && *f.Path != r.Path,
		f.Size != nil && *f.Size != c["size"],
		f.HTTPOnly != nil && *f.HTTPOnly != r.HttpOnly,
		f.Secure != nil && *f.Secure != r.Secure,
		f.SameSite != nil && *f.SameSite != c["sameSite"],
		f.Expiry != nil && (r.Expires.IsZero() || *f.Expiry != r.Expires.Unix()):
		return false
	}
	return true
}

func init() {
	bidiHandlers["storage.getCookies"] = func(ss *Session, r *bidiRequest) (any, error) {
		u, origin, key, err := ss.partition(r)
		if err != nil {
			return nil, err
		}
		var f *cookieFilter
		if err := r.decode("filter", &f, false); err != nil {
			return nil, err
		}
		recs := u.b.Jar().All()
		if origin != nil && !cookieAverse(origin) {
			recs = u.b.Jar().ForURL(origin)
		}
		out := []any{}
		for _, rec := range recs {
			if f.match(rec) {
				out = append(out, bidiCookie(rec))
			}
		}
		return map[string]any{"cookies": out, "partitionKey": key}, nil
	}
	bidiHandlers["storage.setCookie"] = func(ss *Session, r *bidiRequest) (any, error) {
		u, _, key, err := ss.partition(r)
		if err != nil {
			return nil, err
		}
		var c struct {
			Name     string
			Value    struct{ Type, Value string }
			Domain   string
			Path     string
			HTTPOnly bool `json:"httpOnly"`
			Secure   bool
			SameSite string
			Expiry   *int64
		}
		if err := r.decode("cookie", &c, true); err != nil {
			return nil, err
		}
		if c.Name == "" && c.Value.Value == "" || c.Domain == "" {
			return nil, errorf(errInvalidArgument, "a cookie needs a name and a domain")
		}
		if c.Value.Type == "base64" {
			b, err := base64.StdEncoding.DecodeString(c.Value.Value)
			if err != nil {
				return nil, errorf(errInvalidArgument, "invalid base64 cookie value")
			}
			c.Value.Value = string(b)
		}
		host := strings.TrimPrefix(c.Domain, ".")
		scheme := "http"
		if c.Secure {
			scheme = "https"
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		hc := &http.Cookie{Name: c.Name, Value: c.Value.Value, Path: path, HttpOnly: c.HTTPOnly, Secure: c.Secure}
		if strings.HasPrefix(c.Domain, ".") || strings.Count(host, ".") > 0 && c.Domain != host {
			hc.Domain = host
		}
		hc.Domain = c.Domain
		switch strings.ToLower(c.SameSite) {
		case "strict":
			hc.SameSite = http.SameSiteStrictMode
		case "lax":
			hc.SameSite = http.SameSiteLaxMode
		case "none":
			hc.SameSite = http.SameSiteNoneMode
		}
		if c.Expiry != nil {
			hc.Expires = time.Unix(*c.Expiry, 0)
		}
		before := len(u.b.Jar().All())
		u.b.Jar().SetCookies(&url.URL{Scheme: scheme, Host: host, Path: path}, []*http.Cookie{hc})
		found := false
		for _, rec := range u.b.Jar().All() {
			found = found || (rec.Name == c.Name && strings.EqualFold(rec.Domain, host))
		}
		if !found && c.Expiry == nil {
			return nil, errorf(errUnableToSetCookie, "unable to set cookie (%d cookies)", before)
		}
		return map[string]any{"partitionKey": key}, nil
	}
	bidiHandlers["storage.deleteCookies"] = func(ss *Session, r *bidiRequest) (any, error) {
		u, origin, key, err := ss.partition(r)
		if err != nil {
			return nil, err
		}
		var f *cookieFilter
		if err := r.decode("filter", &f, false); err != nil {
			return nil, err
		}
		recs := u.b.Jar().All()
		if origin != nil && !cookieAverse(origin) {
			recs = u.b.Jar().ForURL(origin)
		}
		for _, rec := range recs {
			if f.match(rec) {
				u.b.Jar().Delete(rec.Name, rec.Domain, rec.Path)
			}
		}
		return map[string]any{"partitionKey": key}, nil
	}
}

// ---------------------------------------------------------------------------
// input

func (ss *Session) bidiInput(b *bctx) *inputState {
	top := b.top().id
	ss.mu.Lock()
	defer ss.mu.Unlock()
	in := ss.bidi.inputs[top]
	if in == nil {
		in = newInputState()
		ss.bidi.inputs[top] = in
	}
	return in
}

func init() {
	bidiHandlers["input.performActions"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		raw, ok := r.params["actions"]
		if !ok {
			return nil, errorf(errInvalidArgument, "missing parameter \"actions\"")
		}
		seqs, err := parseActions(raw)
		if err != nil {
			return nil, err
		}
		return nil, ss.runActions(ss.bidiInput(b), seqs, func(fn func(c *browser.Context) error) error { return ss.inCtx(b, fn) })
	}
	bidiHandlers["input.releaseActions"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		return nil, ss.release(ss.bidiInput(b), func(fn func(c *browser.Context) error) error { return ss.inCtx(b, fn) })
	}
	bidiHandlers["input.setFiles"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		var files []string
		if err := r.decode("files", &files, true); err != nil {
			return nil, err
		}
		return nil, ss.inCtx(b, func(c *browser.Context) error {
			n, err := ss.nodeRef(c, r.params["element"])
			if err != nil {
				return err
			}
			if !isTag(n, "input") || !strings.EqualFold(attr(n, "type"), "file") {
				return errorf("unable to set file input", "unable to set file input: the element is not a file input")
			}
			if len(files) > 1 && !hasAttr(n, "multiple") {
				return errorf("unable to set file input", "unable to set file input: the input does not accept multiple files")
			}
			// the selection replaces the input's files (none clears it)
			sel := make([]browser.InputFile, 0, len(files))
			for _, p := range files {
				f, err := browser.ReadInputFile(p)
				if err != nil {
					return errorf(errInvalidArgument, "invalid argument: File not found: %s", p)
				}
				sel = append(sel, f)
			}
			return asError(c.SetInputFiles(n, sel, false))
		})
	}
}

// ---------------------------------------------------------------------------
// emulation

func init() {
	bidiHandlers["emulation.setUserAgentOverride"] = func(ss *Session, r *bidiRequest) (any, error) {
		var ua *string
		if err := r.decode("userAgent", &ua, false); err != nil {
			return nil, err
		}
		pages, err := ss.pagesFor(r)
		if err != nil {
			return nil, err
		}
		for _, ps := range pages {
			if ua == nil {
				ps.page.SetUserAgent("")
			} else {
				ps.page.SetUserAgent(*ua)
			}
		}
		return nil, nil
	}
	bidiHandlers["emulation.setScriptingEnabled"] = func(ss *Session, r *bidiRequest) (any, error) {
		var on *bool
		if err := r.decode("enabled", &on, false); err != nil {
			return nil, err
		}
		pages, err := ss.pagesFor(r)
		if err != nil {
			return nil, err
		}
		for _, ps := range pages {
			ps.page.SetScriptsEnabled(on == nil || *on)
		}
		return nil, nil
	}
	// scout's screen has no orientation to change: accepted and ignored
	// (Puppeteer sets it with every viewport)
	bidiHandlers["emulation.setScreenOrientationOverride"] = func(ss *Session, r *bidiRequest) (any, error) {
		if _, err := ss.pagesFor(r); err != nil {
			return nil, err
		}
		return nil, nil
	}
	bidiHandlers["emulation.setTimezoneOverride"] = func(ss *Session, r *bidiRequest) (any, error) {
		var tz *string // required, null resets
		if _, ok := r.params["timezone"]; !ok {
			return nil, errorf(errInvalidArgument, "missing parameter %q", "timezone")
		}
		if err := r.decode("timezone", &tz, false); err != nil {
			return nil, err
		}
		pages, err := ss.pagesFor(r)
		if err != nil {
			return nil, err
		}
		name := ""
		if tz != nil {
			name = *tz
		}
		for _, ps := range pages {
			if err := ps.page.SetTimeZone(name); err != nil {
				return nil, errorf(errInvalidArgument, "invalid argument: invalid timezone %q", name)
			}
		}
		return nil, nil
	}
	for _, m := range []string{"emulation.setGeolocationOverride", "emulation.setLocaleOverride",
		"emulation.setNetworkConditions", "emulation.setTouchOverride",
		"emulation.setForcedColorsModeThemeOverride", "emulation.setScreenSettingsOverride", "permissions.setPermission"} {
		bidiHandlers[m] = func(ss *Session, r *bidiRequest) (any, error) {
			return nil, errorf(errUnsupportedOperation, "unsupported operation: %s is not supported by scout", r.method)
		}
	}
}

// ---------------------------------------------------------------------------
// helpers

// axMatcher computes roles and names with one accessibility builder.
type axMatcher struct{ b *ax.Builder }

func (m axMatcher) role(n *html.Node) string {
	if a := m.b.Node(n); a != nil {
		return a.Role
	}
	return ""
}

func (m axMatcher) name(n *html.Node) string {
	if a := m.b.Node(n); a != nil {
		return a.Name
	}
	return ""
}

// exceptionValue returns the thrown value of a script error.
func exceptionValue(err error) (js.Value, bool) {
	var ex *js.Exception
	if errors.As(err, &ex) {
		return ex.Value(), true
	}
	var th *rejection
	if errors.As(err, &th) {
		return th.v, true
	}
	return js.Undefined, false
}

// rejection is a rejected promise's reason.
type rejection struct{ v js.Value }

func (r *rejection) Error() string { return valueText(r.v) }
