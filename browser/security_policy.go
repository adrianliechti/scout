package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// What the security policy of a document (or worker) allows: its Content
// Security Policies (csp.go), mixed content and
// upgrade-insecure-requests. Every request goes through admit, before a
// service worker, a preflight or a cache can answer it, and again for each
// redirect; inline code and eval ask here before they run.

// securityPolicy is HTML's policy container. It does not change (network
// goroutines read it): a <meta> that adds a policy makes a new one.
type securityPolicy struct {
	csp      []*cspPolicy
	required *cspPolicy // the embedder's requirement, inherited by nested navigations
	// upgrade is upgrade-insecure-requests: subresources, frames and forms
	// go to https, and so do links to upgradeHosts (host:port).
	upgrade      bool
	upgradeHosts []string
	// secure is set for a document that came over https, or is in one that
	// did: it loads no mixed content.
	secure bool
}

var noSecurityPolicy securityPolicy

// Errors of requests that a page's policy refuses.
var (
	errCSP          = errors.New("net::ERR_BLOCKED_BY_CSP")
	errMixedContent = errors.New("net::ERR_BLOCKED_BY_CLIENT (mixed content)")
	errFraming      = errors.New("net::ERR_BLOCKED_BY_RESPONSE")
)

// policy is the security policy of c's document. Any goroutine may ask.
func (c *Context) policy() *securityPolicy {
	if c.security != nil {
		if s := c.security.Load(); s != nil {
			return s
		}
	}
	return &noSecurityPolicy
}

// cspList is the policies that apply to c: the scripts of isolated worlds
// are an automation client's, not the page's.
func (c *Context) cspList() []*cspPolicy {
	if c.mainWorld != nil || c.page == nil || c.page.tab().bypassCSP.Load() {
		return nil
	}
	return c.policy().csp
}

// SetBypassCSP turns the Content-Security-Policy of the page's documents
// off, for automation clients that add scripts to them.
func (p *Page) SetBypassCSP(on bool) { p.bypassCSP.Store(on) }

// responsePolicy is what a document's response says about its security.
type responsePolicy struct {
	csp          []*cspPolicy
	required     *cspPolicy
	referrer     string
	frameOptions []string // X-Frame-Options, split at commas
	fullscreen   []string // Permissions-Policy allowlist
	capture      permissionsPolicy
}

func parseResponsePolicy(u *url.URL, h http.Header) *responsePolicy {
	r := &responsePolicy{referrer: responseReferrerPolicy(h, "")}
	if v := h.Values("Content-Security-Policy"); len(v) > 0 {
		r.csp = parseCSP(v, u, false)
	}
	if v := h.Values("Content-Security-Policy-Report-Only"); len(v) > 0 {
		r.csp = append(r.csp, parseCSP(v, u, true)...)
	}
	for _, v := range h.Values("X-Frame-Options") {
		for _, t := range strings.Split(v, ",") {
			if t = strings.ToLower(strings.TrimSpace(t)); !slices.Contains(r.frameOptions, t) {
				r.frameOptions = append(r.frameOptions, t)
			}
		}
	}
	return r
}

// cspSandbox is the flags that the sandbox directives of csp set.
func cspSandbox(csp []*cspPolicy) (flags sandboxFlags) {
	for _, p := range csp {
		if d := p.directive("sandbox"); d != nil && !p.reportOnly {
			flags |= d.sandbox
		}
	}
	return flags
}

// inheritsPolicy reports whether a document at u comes from no server, and
// has the policy of the document that made it.
func inheritsPolicy(u *url.URL) bool {
	return u.Scheme == "about" || u.Scheme == "data" || u.Scheme == "blob"
}

// isPolicyError reports whether err is that of a document that must not be
// shown where it was asked for.
func isPolicyError(err error) bool {
	return errors.Is(err, errCSP) || errors.Is(err, errMixedContent) || errors.Is(err, errFraming) || errors.Is(err, ErrBlocked)
}

// makerPolicy is the policy of a document that comes from no server, shown
// for req: the one it had when it was shown before (cur is the document to
// load again), or that of maker, which makes it, or of the one it is in.
func (req *navRequest) makerPolicy(maker, in, cur *Context) *securityPolicy {
	switch {
	case req.histEntry != nil && req.histEntry.policy != nil:
		return req.histEntry.policy
	case req.reload && cur != nil && inheritsPolicy(cur.url):
		return cur.policy()
	case maker != nil:
		return maker.policy()
	case in != nil:
		return in.policy()
	}
	return nil
}

// setPolicy gives the new document (or worker) c its policy: what its
// response had, and for one that comes from no server (about:blank, srcdoc,
// data:, blob:), from (makerPolicy). embedder is the document it is in, if
// any.
func (c *Context) setPolicy(res *responsePolicy, from *securityPolicy, embedder *Context) {
	s := &securityPolicy{secure: c.url.Scheme == "https"}
	if res != nil {
		s.csp = res.csp
		s.required = res.required
		c.headerReferrer = res.referrer
		c.fullscreen.allow = res.fullscreen
		c.captureAllow = res.capture
	}
	if from != nil {
		s.csp = append(slices.Clone(from.csp), s.csp...)
		s.upgrade, s.upgradeHosts = from.upgrade, from.upgradeHosts
		s.secure = s.secure || from.secure
	}
	if embedder != nil {
		e := embedder.policy()
		s.secure = s.secure || e.secure
		if e.upgrade {
			s.upgrade = true
			for _, h := range e.upgradeHosts {
				if !slices.Contains(s.upgradeHosts, h) {
					s.upgradeHosts = append(slices.Clip(s.upgradeHosts), h)
				}
			}
		}
	}
	s.findUpgrade(c.siteURL())
	c.security.Store(s)
	c.sandbox |= cspSandbox(s.csp)
}

// findUpgrade notes an upgrade-insecure-requests directive.
func (s *securityPolicy) findUpgrade(u *url.URL) {
	if !slices.ContainsFunc(s.csp, func(p *cspPolicy) bool {
		return !p.reportOnly && p.directive("upgrade-insecure-requests") != nil
	}) {
		return
	}
	s.upgrade = true
	if h := u.Host; h != "" && !slices.Contains(s.upgradeHosts, h) {
		s.upgradeHosts = append(slices.Clip(s.upgradeHosts), h)
	}
}

// metaPolicy adds the policy of a <meta http-equiv=Content-Security-Policy>
// in the head to its document, for what follows it.
func (c *Context) metaPolicy(n *html.Node) {
	if head := docHead(c.doc); head == nil || n.Parent != head {
		return
	}
	add := parseCSP([]string{attr(n, "content")}, c.siteURL(), false)
	for _, p := range add {
		p.directives = slices.DeleteFunc(p.directives, func(d *cspDirective) bool {
			return d.name == "frame-ancestors" || d.name == "report-uri" || d.name == "sandbox"
		})
		p.reportURIs = nil
	}
	if len(add) == 0 {
		return
	}
	// (it does not decide about the styles before it)
	walkDescendants(c.doc, func(d *html.Node) bool {
		if s := c.styleAttr(d); s != "" {
			c.styleAttrs.set(d, styleVerdict{s, true})
		}
		if isTag(d, "style") {
			c.cssStyleSheetFor(d)
		}
		return true
	})
	s := *c.policy()
	s.csp = append(slices.Clip(s.csp), add...)
	s.findUpgrade(c.siteURL())
	c.security.Store(&s)
	c.baseCache = nil
}

// ---------------------------------------------------------------------------
// Requests

// navLimits is who a navigation answers to: the document that it is
// embedded in, the one that submits the form, and the one that started it.
type navLimits struct {
	embedder, submitter, initiator *Context
	required                       *cspPolicy // snapshot of the frame's required CSP
	embedderOrigin                 string
}

// policyOwner is the document or worker whose policy limits r, nil for what
// the user or the browser asks for.
func (r *resourceRequest) policyOwner() *Context {
	switch {
	case r.nav != nil:
		return r.nav.embedder
	case r.owner != nil:
		return r.owner
	}
	return r.client
}

// cspDirective is the directive that decides about r, "" for none.
func (r *resourceRequest) cspDirective() string {
	switch r.typ {
	case "Document":
		if r.dest == "object" || r.dest == "embed" {
			return "object-src"
		}
		return "frame-src"
	case "Script":
		switch r.dest {
		case "style":
			return "style-src-elem"
		case "worker", "sharedworker", "serviceworker":
			return "worker-src"
		}
		return "script-src-elem"
	case "Prefetch":
		return "default-src"
	case "Stylesheet":
		return "style-src-elem"
	case "Image":
		if r.dest == "object" || r.dest == "embed" {
			return "object-src"
		}
		return "img-src"
	case "Font":
		return "font-src"
	case "Media":
		return "media-src"
	case "XHR", "Fetch", "EventSource", "Ping", "Beacon", "WebSocket":
		return "connect-src"
	}
	return ""
}

// admit decides about the request r for u, its URL or one that it was
// redirected to: it returns the URL to ask, which may be a secure version of
// u, or why the request must not be made. It is safe to call from any
// goroutine.
func (p *Page) admit(r *resourceRequest, u *url.URL, redirected bool) (*url.URL, error) {
	if r.typ == "Preflight" {
		return u, nil // (part of a request that was admitted)
	}
	if u.Scheme == "blob" && r.client != nil && r.blob == nil {
		return u, errBlobNotFound
	}
	c := r.policyOwner()
	if c != nil {
		s := c.policy()
		if s.upgrade {
			u = upgradeInsecure(u)
		}
		if s.secure && r.typ != "CSPReport" {
			var err error
			if u, err = c.mixedContent(r, u); err != nil {
				return u, err
			}
		}
		// (a script or style sheet element asked before its request was
		// made, with what the element says: scripts.go, css_link.go)
		if d := r.cspDirective(); d != "" && (redirected || r.csp.directive == "") {
			sub := r.csp
			sub.directive, sub.redirected = d, redirected
			if redirected {
				sub.reported = r.url
			}
			if !c.cspAllows(sub, u, true) {
				return u, errCSP
			}
		}
	}
	if n := r.nav; n != nil {
		if i := n.initiator; i != nil {
			if s := i.policy(); s.upgrade && (n.submitter != nil || slices.Contains(s.upgradeHosts, u.Host)) {
				u = upgradeInsecure(u)
			}
		}
		if f := n.submitter; f != nil {
			sub := cspSubject{directive: "form-action", redirected: redirected}
			if redirected {
				sub.reported = r.url
			}
			if !f.cspAllows(sub, u, true) {
				return u, errCSP
			}
		}
	}
	u = p.b.hsts.upgrade(u)
	return u, p.allowRequest(r, u, redirected) // hooks.go, blocker.go
}

// upgradeInsecure is upgrade-insecure-requests: u over https, unless it is
// of this computer.
func upgradeInsecure(u *url.URL) *url.URL {
	if u.Scheme != "http" && u.Scheme != "ws" || potentiallyTrustworthy(u) {
		return u
	}
	return secureURL(u)
}

// upgraded is u as upgrade-insecure-requests has c request it.
func (c *Context) upgraded(u *url.URL) *url.URL {
	if c.policy().upgrade {
		return upgradeInsecure(u)
	}
	return u
}

// insecureURL reports whether what u has may have been changed on the way.
func insecureURL(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "ws") && !potentiallyTrustworthy(u)
}

var mixedNames = map[string]string{
	"Script": "script", "Stylesheet": "stylesheet", "Font": "font", "Document": "frame",
	"XHR": "XMLHttpRequest endpoint", "EventSource": "EventSource endpoint", "WebSocket": "WebSocket endpoint",
	"Image": "element", "Media": "element",
}

// mixedContent keeps the secure document c from loading u insecurely:
// images, audio and video go to https, the rest fails.
func (c *Context) mixedContent(r *resourceRequest, u *url.URL) (*url.URL, error) {
	if !insecureURL(u) {
		return u, nil
	}
	name := mixedNames[r.typ]
	if name == "" {
		name = "resource"
	}
	say := func(level, s string) {
		c.post(func() {
			c.consoleMessage(level, "Mixed Content: The page at '"+c.href()+"' was loaded over HTTPS, but requested an insecure "+name+" '"+u.String()+"'. "+s)
		})
	}
	switch r.dest {
	case "image", "audio", "video":
		if net.ParseIP(u.Hostname()) != nil {
			return u, nil // (Chrome shows these)
		}
		say("warning", "This request was automatically upgraded to HTTPS.")
		return secureURL(u), nil
	}
	say("error", "This request has been blocked; the content must be served over HTTPS.")
	return u, errMixedContent
}

// ---------------------------------------------------------------------------
// Violations

// cspViolation is something that a policy does not allow.
type cspViolation struct {
	policy    *cspPolicy
	by        *cspDirective
	directive string // the effective directive
	blocked   string // blockedURI
	sample    string
	refused   string // "load the script 'https://...'": for the console
	note      string // added to the message
	node      *html.Node
}

// refusals say what a directive refuses, for the console.
var refusals = map[string]string{
	"default-src":     "prefetch the resource '%'",
	"script-src-elem": "load the script '%'",
	"style-src-elem":  "load the stylesheet '%'",
	"img-src":         "load the image '%'",
	"font-src":        "load the font '%'",
	"media-src":       "load media from '%'",
	"object-src":      "load plugin data from '%'",
	"manifest-src":    "load manifest from '%'",
	"connect-src":     "connect to '%'",
	"frame-src":       "frame '%'",
	"worker-src":      "create a worker from '%'",
	"form-action":     "send form data to '%'",
	"base-uri":        "set the document's base URI to '%'",
	"frame-ancestors": "frame '%'",
}

// reportURL is a URL as reports show it.
func reportURL(u *url.URL) string {
	if defaultPorts[u.Scheme] == "" {
		return u.Scheme
	}
	v := *u
	v.User, v.Fragment, v.RawFragment = nil, "", ""
	return v.String()
}

// cspAllows reports whether c's policies allow the request s for u, and
// with report set, tells the page what they refuse. It is safe to call from
// any goroutine.
func (c *Context) cspAllows(s cspSubject, u *url.URL, report bool) bool {
	ok := true
	for _, p := range c.cspList() {
		by, allowed := p.allows(s, u)
		if allowed {
			continue
		}
		ok = ok && p.reportOnly
		if !report {
			continue
		}
		about := u
		if s.reported != nil {
			about = s.reported // (not where another site redirects)
		}
		v := cspViolation{policy: p, by: by, directive: s.directive, blocked: reportURL(about), node: s.node,
			refused: strings.Replace(refusals[s.directive], "%", about.String(), 1)}
		if preload := s.preload; preload != nil {
			// The decision above is immediate. The scanner can encounter
			// a redirect before the parser reaches the script element.
			c.post(func() { preload.report(c, v) })
		} else {
			c.queueViolation(v)
		}
	}
	return ok
}

// inlineCode is code in the document itself.
type inlineCode struct {
	directive string // script-src-elem, script-src-attr, style-src-elem or style-src-attr
	refused   string // what does not happen, for the console
	src       string
	node      *html.Node // its element
	nonce     string     // of a script or style element
	element   bool       // a script or style element, not an attribute or URL
	dynamic   bool       // an inline script not inserted by the parser
}

// inlineAllowed reports whether c's policies allow inline code, and tells
// the page if not.
func (c *Context) inlineAllowed(i inlineCode) bool {
	ok := true
	for _, p := range c.cspList() {
		by, allowed := p.allowsInline(i)
		if allowed {
			continue
		}
		ok = ok && p.reportOnly
		v := cspViolation{policy: p, by: by, directive: i.directive, blocked: "inline", node: i.node, refused: i.refused,
			note: " Either the 'unsafe-inline' keyword, a hash ('sha256-" + hashOf("sha256", []byte(i.src)) + "'), or a nonce ('nonce-...') is required to enable inline execution."}
		if by.sources.sample {
			v.sample = i.src
		}
		c.queueViolation(v)
	}
	return ok
}

// evalAllowed reports whether c's policies allow code from strings (eval),
// or with wasm set, WebAssembly; else what to throw.
func (c *Context) evalAllowed(src string, wasm bool) (why string, ok bool) {
	if c.evalFree > 0 {
		return "", true // an automation client's
	}
	ok = true
	for _, p := range c.cspList() {
		d := p.deciding("script-src")
		if d == nil || d.sources.eval || wasm && d.sources.wasmEval {
			continue
		}
		v := cspViolation{policy: p, by: d, directive: "script-src", blocked: "eval"}
		if wasm {
			v.blocked = "wasm-eval"
			v.refused = "compile or instantiate WebAssembly module"
		} else {
			v.refused = "evaluate a string as JavaScript"
			if d.sources.sample {
				v.sample = src
			}
		}
		if !p.reportOnly {
			if ok {
				need := "'unsafe-eval' is not"
				if wasm {
					need = "neither 'wasm-unsafe-eval' nor 'unsafe-eval' is"
				}
				why = "Refused to " + v.refused + " because " + need + " an allowed source of script in the following Content Security Policy directive: \"" + d.text + "\"."
			}
			ok = false
		}
		c.queueViolation(v)
	}
	return why, ok
}

// javascriptURLAllowed reports whether the script of a javascript: URL may
// run in c, where the document by navigates to it.
func (c *Context) javascriptURLAllowed(src string, by *Context) bool {
	if c.scriptsSandboxed("script execution") {
		return false
	}
	i := inlineCode{directive: "script-src-elem", refused: "run the JavaScript URL", src: src}
	if by != nil && by != c && by.policy() != c.policy() && !by.inlineAllowed(i) {
		return false
	}
	return c.inlineAllowed(i)
}

// queueViolation reports v from a task.
func (c *Context) queueViolation(v cspViolation) { c.post(func() { c.reportViolation(v) }) }

// reportViolation tells the console, the page's securitypolicyviolation
// listeners and the policy's report-uri about v.
func (c *Context) reportViolation(v cspViolation) {
	if c.disposed {
		return
	}
	// A redirect or a response Link can be refused before HTML arrives.
	// The incoming document has no event classes or window yet. Keep
	// its reports with the response so a canceled load drops them too.
	if f := c.page.fetching; f != nil && f.links != nil && f.links.provisional == c {
		f.links.violations = append(f.links.violations, v)
		return
	}
	msg := "Refused to " + v.refused + " because it violates the following Content Security Policy directive: \"" + v.by.text + "\"." + v.note
	if v.by.name != v.directive && cspFallbacks[v.directive] != nil {
		msg += " Note that '" + v.directive + "' was not explicitly set, so '" + v.by.name + "' is used as a fallback."
	}
	disposition := "enforce"
	if v.policy.reportOnly {
		msg = "[Report Only] " + msg
		disposition = "report"
	}
	c.consoleError(msg)

	doc := *c.url
	doc.Fragment, doc.RawFragment = "", ""
	status := 0
	if doc.Scheme == "http" || doc.Scheme == "https" {
		status = http.StatusOK
	}
	source, line, col := "", 0, 0
	if v.node != nil {
		if p, ok := c.scriptPos.lookup(v.node); ok && v.blocked == "inline" {
			source, line, col = doc.String(), p[0], p[1]
		}
	}
	if r := []rune(v.sample); len(r) > 40 {
		v.sample = string(r[:40])
	}
	if !c.unheard() {
		ev := c.newEventObject("SecurityPolicyViolationEvent", "securitypolicyviolation", true, false)
		c.events.Get(ev).composed = true
		for k, val := range map[string]any{
			"documentURI": doc.String(), "referrer": c.referrer, "blockedURI": v.blocked,
			"violatedDirective": v.directive, "effectiveDirective": v.directive, "originalPolicy": v.policy.text,
			"sourceFile": source, "sample": v.sample, "disposition": disposition,
			"statusCode": status, "lineNumber": line, "columnNumber": col,
		} {
			c.setEventField(ev, k, val)
		}
		target := c.window()
		if c.worker == nil {
			n := v.node
			if n == nil || !c.isConnected(n) {
				n = c.doc
			}
			target = c.wrap(n).Object()
		}
		c.dispatch(target, ev)
		c.microtaskCheckpoint()
	}
	c.sendViolation(v, map[string]any{"csp-report": map[string]any{
		"document-uri": doc.String(), "referrer": c.referrer, "violated-directive": v.directive,
		"effective-directive": v.directive, "original-policy": v.policy.text, "disposition": disposition,
		"blocked-uri": v.blocked, "status-code": status, "script-sample": v.sample,
		"source-file": source, "line-number": line, "column-number": col,
	}})
}

// sendViolation posts a report to the policy's report-uri, each once.
func (c *Context) sendViolation(v cspViolation, report any) {
	if len(v.policy.reportURIs) == 0 || c.disposed {
		return
	}
	body, err := json.Marshal(report)
	if err != nil || c.violationsSent[string(body)] || len(c.violationsSent) >= 100 {
		return
	}
	if c.violationsSent == nil {
		c.violationsSent = map[string]bool{}
	}
	c.violationsSent[string(body)] = true
	for _, to := range v.policy.reportURIs {
		u, err := c.resolveAgainst(to, c.url)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		r := resourceRequest{url: u, method: http.MethodPost, typ: "CSPReport", loaderID: c.loaderID, referrer: c.referrerTo(u),
			dest: "report", mode: "no-cors", initiator: c.siteURL(), client: c, body: body, noWorker: true,
			headers: http.Header{"Content-Type": {"application/csp-report"}}}
		r.sameOriginCookies(c.origin())
		p := c.page
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), p.resourceTimeout())
			defer cancel()
			_, _ = p.doRequest(ctx, r)
		}()
	}
}

// consoleError tells the console what the browser refuses. (On the loop.)
func (c *Context) consoleError(text string) { c.consoleMessage("error", text) }

func (c *Context) consoleMessage(level, text string) {
	if c.page == nil || c.disposed {
		return
	}
	c.page.emit(ConsoleEvent{Context: c, Level: level, Args: []js.Value{js.Str(text)}, Text: text, Time: time.Now()})
}

// ---------------------------------------------------------------------------
// Framing

// framingAllowed reports whether the response res may be shown in f, as its
// frame-ancestors, or without one its X-Frame-Options, say.
func (f *frame) framingAllowed(res *fetchedDocument) bool {
	if f.parent == nil || res.policy == nil || f.parent.ctx == nil {
		return true
	}
	in := f.parent.ctx
	ok, decided := true, false
	for _, p := range res.policy.csp {
		d := p.deciding("frame-ancestors")
		if d == nil {
			continue
		}
		decided = decided || !p.reportOnly
		for a := f.parent; a != nil; a = a.parent {
			if a.ctx != nil {
				if o, err := url.Parse(a.ctx.origin() + "/"); err == nil && o.Host != "" && d.sources.allowsURL(o, p.self, true) {
					continue
				}
			}
			msg := "Refused to frame '" + res.url.String() + "' because an ancestor violates the following Content Security Policy directive: \"" + d.text + "\"."
			if p.reportOnly {
				msg = "[Report Only] " + msg
			} else {
				ok = false
			}
			in.consoleError(msg)
			break
		}
	}
	if decided || len(res.policy.frameOptions) == 0 {
		return ok
	}
	refuse := func(why string) bool {
		in.consoleError("Refused to display '" + res.url.String() + "' in a frame because it set " + why)
		return false
	}
	if o := res.policy.frameOptions; len(o) > 1 {
		if slices.Contains(o, "deny") || slices.Contains(o, "sameorigin") || slices.Contains(o, "allowall") {
			return refuse("multiple 'X-Frame-Options' headers with conflicting values ('" + strings.Join(o, ", ") + "'). Falling back to 'deny'.")
		}
		return true
	}
	switch res.policy.frameOptions[0] {
	case "deny":
		return refuse("'X-Frame-Options' to 'deny'.")
	case "sameorigin":
		for a := f.parent; a != nil; a = a.parent {
			if a.ctx == nil || a.ctx.origin() != urlOrigin(res.url) {
				return refuse("'X-Frame-Options' to 'sameorigin'.")
			}
		}
	}
	return true
}
