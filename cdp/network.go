package cdp

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adrianliechti/scout/browser"
)

func init() {
	handlers["Network.enable"] = func(r *request) (any, error) { r.s.setEnabled("Network", true); return nil, nil }
	handlers["Network.disable"] = func(r *request) (any, error) { r.s.setEnabled("Network", false); return nil, nil }
	handlers["Network.getResponseBody"] = networkGetResponseBody
	handlers["Network.setExtraHTTPHeaders"] = func(r *request) (any, error) {
		var p struct{ Headers map[string]string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		h := http.Header{}
		for k, v := range p.Headers {
			h.Set(k, v)
		}
		r.s.target.page.SetExtraHeaders(h)
		return nil, nil
	}
	handlers["Network.setUserAgentOverride"] = setUserAgent
	handlers["Network.getCookies"] = networkGetCookies
	handlers["Network.getAllCookies"] = func(r *request) (any, error) { return allCookies(r.s.conn.srv) }
	handlers["Network.setCookie"] = func(r *request) (any, error) {
		var p cookieParam
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		err := setCookie(r.s.conn.srv, p, r.s.target.currentURL())
		return map[string]any{"success": err == nil}, nil
	}
	handlers["Network.setCookies"] = setCookies
	handlers["Network.deleteCookies"] = deleteCookies
	handlers["Network.clearBrowserCookies"] = func(r *request) (any, error) {
		if j := r.s.conn.srv.b.Jar(); j != nil {
			j.Clear()
		}
		return nil, nil
	}
	handlers["Network.getRequestPostData"] = func(r *request) (any, error) {
		return nil, serverError("No post data available for the request")
	}

	// Request interception is not implemented; requests are never paused.
	handlers["Fetch.enable"] = func(r *request) (any, error) {
		r.s.conn.srv.log.Warn("cdp: Fetch.enable (request interception) is not supported; requests continue unpaused")
		return nil, nil
	}

	// Browser-level storage
	handlers["Storage.getCookies"] = func(r *request) (any, error) { return allCookies(r.s.conn.srv) }
	handlers["Storage.setCookies"] = setCookies
	handlers["Storage.clearCookies"] = func(r *request) (any, error) {
		if j := r.s.conn.srv.b.Jar(); j != nil {
			j.Clear()
		}
		return nil, nil
	}
	handlers["Storage.getStorageKeyForFrame"] = func(r *request) (any, error) {
		if r.s.target == nil {
			return nil, serverError("Frame tree node for given frame not found")
		}
		u, _ := url.Parse(r.s.target.currentURL())
		if u == nil {
			return map[string]any{"storageKey": ""}, nil
		}
		return map[string]any{"storageKey": originOf(u) + "/"}, nil
	}
}

func (t *target) currentURL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.url
}

func headerMap(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vs := range h {
		sep := ", "
		if strings.EqualFold(k, "Set-Cookie") {
			sep = "\n"
		}
		out[k] = strings.Join(vs, sep)
	}
	return out
}

func (t *target) networkListening() bool {
	for _, s := range t.sessionList() {
		if s.isEnabled("Network") {
			return true
		}
	}
	return false
}

func (t *target) cdpRequestID(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, ok := t.reqIDs[id]; ok {
		return r
	}
	return id
}

func (t *target) requestEvent(e browser.RequestEvent) {
	rid := e.ID
	if e.Type == "Document" && e.LoaderID != "" {
		// Puppeteer recognises navigation requests by requestId == loaderId.
		rid = e.LoaderID
	}
	t.mu.Lock()
	t.reqIDs[e.ID] = rid
	if len(t.reqIDs) > 10000 {
		t.reqIDs = map[string]string{e.ID: rid}
	}
	doc := t.url
	t.mu.Unlock()
	if !t.networkListening() {
		return
	}
	if e.Type == "Document" {
		doc = e.URL
	}
	req := map[string]any{
		"url": e.URL, "method": e.Method, "headers": headerMap(e.Headers), "initialPriority": "High",
		"referrerPolicy": "strict-origin-when-cross-origin", "mixedContentType": "none", "isSameSite": true,
	}
	if e.PostData != "" {
		req["postData"] = e.PostData
		req["hasPostData"] = true
	}
	typ := e.Type
	if typ == "" {
		typ = "Other"
	}
	initiator := "other"
	if typ == "Script" {
		initiator = "parser"
	} else if typ == "XHR" || typ == "Fetch" {
		initiator = "script"
	}
	t.emit("Network", "Network.requestWillBeSent", map[string]any{
		"requestId": rid, "loaderId": e.LoaderID, "documentURL": doc, "request": req,
		"timestamp": t.srv.monotonic(), "wallTime": wallTime(e.Time), "initiator": map[string]any{"type": initiator},
		"redirectHasExtraInfo": false, "type": typ, "frameId": t.id, "hasUserGesture": false,
	})
}

func (t *target) responseEvent(e browser.ResponseEvent) {
	if !t.networkListening() {
		return
	}
	rid := t.cdpRequestID(e.ID)
	typ := e.Type
	if typ == "" {
		typ = "Other"
	}
	port := 80
	if u, err := url.Parse(e.URL); err == nil && u.Scheme == "https" {
		port = 443
	}
	t.emit("Network", "Network.responseReceived", map[string]any{
		"requestId": rid, "loaderId": e.LoaderID, "timestamp": t.srv.monotonic(), "type": typ, "frameId": t.id,
		"hasExtraInfo": false,
		"response": map[string]any{
			"url": e.URL, "status": e.Status, "statusText": e.StatusText, "headers": headerMap(e.Headers),
			"mimeType": e.MimeType, "charset": "", "connectionReused": false, "connectionId": 0,
			"remoteIPAddress": "", "remotePort": port, "fromDiskCache": false, "fromServiceWorker": false,
			"fromPrefetchCache": false, "encodedDataLength": 0, "responseTime": wallTime(e.Time) * 1000,
			"protocol": "http/1.1", "securityState": "unknown", "alternateProtocolUsage": "unspecifiedReason",
		},
	})
}

const (
	maxBodySize  = 10 << 20
	maxBodyTotal = 64 << 20
)

func (t *target) requestFinished(e browser.RequestFinishedEvent) {
	if !t.networkListening() {
		return
	}
	rid := t.cdpRequestID(e.ID)
	if e.Err != nil {
		t.emit("Network", "Network.loadingFailed", map[string]any{
			"requestId": rid, "timestamp": t.srv.monotonic(), "type": "Other", "errorText": netErrorText(e.Err), "canceled": false,
		})
		return
	}
	if len(e.Body) <= maxBodySize && (e.Body != nil || e.Size == 0) {
		t.mu.Lock()
		if _, ok := t.bodies[rid]; !ok {
			t.bodyOrder = append(t.bodyOrder, rid)
		} else {
			t.bodySize -= len(t.bodies[rid])
		}
		t.bodies[rid] = e.Body
		t.bodySize += len(e.Body)
		for t.bodySize > maxBodyTotal && len(t.bodyOrder) > 1 {
			old := t.bodyOrder[0]
			t.bodyOrder = t.bodyOrder[1:]
			t.bodySize -= len(t.bodies[old])
			delete(t.bodies, old)
		}
		t.mu.Unlock()
	}
	t.emit("Network", "Network.loadingFinished", map[string]any{
		"requestId": rid, "timestamp": t.srv.monotonic(), "encodedDataLength": e.Size,
	})
}

func networkGetResponseBody(r *request) (any, error) {
	var p struct{ RequestID string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	t.mu.Lock()
	b, ok := t.bodies[p.RequestID]
	t.mu.Unlock()
	if !ok {
		return nil, serverError("No resource with given identifier found")
	}
	if utf8.Valid(b) {
		return map[string]any{"body": string(b), "base64Encoded": false}, nil
	}
	return map[string]any{"body": base64.StdEncoding.EncodeToString(b), "base64Encoded": true}, nil
}

// ---------------------------------------------------------------------------
// Cookies

type cookieParam struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	URL      string  `json:"url"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Secure   bool    `json:"secure"`
	HTTPOnly bool    `json:"httpOnly"`
	SameSite string  `json:"sameSite"`
	Expires  float64 `json:"expires"`
}

func cookieJSON(c browser.CookieRecord) map[string]any {
	domain := c.Domain
	if !c.HostOnly {
		domain = "." + domain
	}
	expires, session := -1.0, true
	if !c.Expires.IsZero() {
		expires, session = float64(c.Expires.Unix()), false
	}
	scheme, port := "NonSecure", 80
	if c.Secure {
		scheme, port = "Secure", 443
	}
	m := map[string]any{
		"name": c.Name, "value": c.Value, "domain": domain, "path": c.Path, "expires": expires,
		"size": len(c.Name) + len(c.Value), "httpOnly": c.HttpOnly, "secure": c.Secure, "session": session,
		"priority": "Medium", "sameParty": false, "sourceScheme": scheme, "sourcePort": port,
	}
	if c.SameSite != "" {
		m["sameSite"] = c.SameSite
	}
	return m
}

func allCookies(s *Server) (any, error) {
	out := []any{}
	if j := s.b.Jar(); j != nil {
		for _, c := range j.All() {
			out = append(out, cookieJSON(c))
		}
	}
	return map[string]any{"cookies": out}, nil
}

func networkGetCookies(r *request) (any, error) {
	var p struct{ URLs []string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	if len(p.URLs) == 0 {
		p.URLs = []string{r.s.target.currentURL()}
	}
	out := []any{}
	seen := map[string]bool{}
	if j := r.s.conn.srv.b.Jar(); j != nil {
		for _, raw := range p.URLs {
			u, err := url.Parse(raw)
			if err != nil {
				continue
			}
			for _, c := range j.ForURL(u) {
				k := c.Domain + "|" + c.Path + "|" + c.Name
				if !seen[k] {
					seen[k] = true
					out = append(out, cookieJSON(c))
				}
			}
		}
	}
	return map[string]any{"cookies": out}, nil
}

func setCookie(s *Server, p cookieParam, fallbackURL string) error {
	var u *url.URL
	var err error
	switch {
	case p.URL != "":
		u, err = url.Parse(p.URL)
	case p.Domain != "":
		scheme := "http"
		if p.Secure {
			scheme = "https"
		}
		path := p.Path
		if path == "" {
			path = "/"
		}
		u, err = url.Parse(scheme + "://" + strings.TrimPrefix(p.Domain, ".") + path)
	default:
		u, err = url.Parse(fallbackURL)
	}
	if err != nil || u == nil || u.Host == "" {
		return invalidParams("Invalid cookie fields")
	}
	ck := &http.Cookie{Name: p.Name, Value: p.Value, Path: p.Path, Domain: p.Domain, Secure: p.Secure, HttpOnly: p.HTTPOnly}
	if ck.Path == "" {
		ck.Path = "/"
	}
	if p.Expires > 0 {
		ck.Expires = time.Unix(int64(p.Expires), 0)
	}
	switch strings.ToLower(p.SameSite) {
	case "strict":
		ck.SameSite = http.SameSiteStrictMode
	case "lax":
		ck.SameSite = http.SameSiteLaxMode
	case "none":
		ck.SameSite = http.SameSiteNoneMode
	}
	j := s.b.Jar()
	if j == nil {
		return invalidParams("No cookie store")
	}
	j.SetCookies(u, []*http.Cookie{ck})
	return nil
}

func setCookies(r *request) (any, error) {
	var p struct{ Cookies []cookieParam }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	fallback := ""
	if r.s.target != nil {
		fallback = r.s.target.currentURL()
	}
	for _, c := range p.Cookies {
		if err := setCookie(r.s.conn.srv, c, fallback); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func deleteCookies(r *request) (any, error) {
	var p struct {
		Name, URL, Domain, Path string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	j := r.s.conn.srv.b.Jar()
	if j == nil {
		return nil, nil
	}
	domain := p.Domain
	if domain == "" && p.URL != "" {
		if u, err := url.Parse(p.URL); err == nil {
			domain = u.Hostname()
		}
	}
	j.Delete(p.Name, domain, p.Path)
	return nil, nil
}
