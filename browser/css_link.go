package browser

// <link rel=stylesheet> and @import loading.

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// cssMaxSheetSize bounds a fetched style sheet.
const cssMaxSheetSize = 4 << 20

type cssLinkState struct {
	sheet *cssSheet
	href  string // the URL loaded or being loaded
	fetch *cssFetch
	// a synthetic (fetching disabled) load is pending
	synthetic bool
	connected bool
}

// cssFetch is a style sheet download.
type cssFetch struct {
	url     *url.URL
	done    chan struct{}
	text    string
	err     bool
	final   *url.URL
	applied bool
	parser  bool // parser-inserted: blocks scripts
	media   string
}

func cssRelTokens(n *html.Node) map[string]bool {
	m := map[string]bool{}
	for _, t := range strings.Fields(strings.ToLower(attr(n, "rel"))) {
		m[t] = true
	}
	return m
}

// cssLinkSheet returns the loaded sheet of a connected stylesheet link.
func (c *Context) cssLinkSheet(n *html.Node) *cssSheet {
	if !c.isConnected(n) {
		return nil
	}
	c.cssSettle()
	ls := c.cssState().links[n]
	if ls == nil || ls.sheet == nil {
		return nil
	}
	s := ls.sheet
	media, _ := getAttr(n, "media")
	if s.srcMedia != media {
		s.srcMedia = media
		s.media.setText(media)
		c.cssState().version++
	}
	title := ""
	if rootOf(n) == c.doc {
		title = attr(n, "title")
	}
	s.title = title
	return s
}

func (c *Context) cssSkipStylesheets() bool {
	return c.page != nil && c.page.b != nil && c.page.b.opts.SkipStylesheets
}

// cssLinkInserted starts loading a link that was connected: a link that was
// removed and inserted again loads anew.
func (c *Context) cssLinkInserted(n *html.Node) {
	st := c.cssState()
	if ls := st.links[n]; ls != nil && !ls.connected {
		if ls.sheet != nil {
			ls.sheet.ownerNode = nil
			c.cssSheetChanged(ls.sheet)
		}
		delete(st.links, n)
	}
	c.cssLinkUpdate(n)
}

// cssRemoved runs after a connected node was removed: links that left the
// document load anew when inserted again, and style elements that left it
// lose their sheet (a new one is made when they are inserted again).
func (c *Context) cssRemoved(_ *html.Node) {
	if c.css == nil {
		return
	}
	c.cssAnimSchedule()
	for n, ls := range c.css.links {
		if ls.connected && !c.isConnected(n) {
			ls.connected = false
		}
	}
	for n, s := range c.css.elemSheets {
		if !c.inAnyDocument(n) {
			s.ownerNode = nil
			delete(c.css.elemSheets, n)
		}
	}
}

// cssLinkUpdate (re)starts loading a link after it was connected or one of
// its attributes changed.
func (c *Context) cssLinkUpdate(n *html.Node) {
	st := c.cssState()
	ls := st.links[n]
	drop := func() {
		if ls != nil {
			if ls.sheet != nil {
				ls.sheet.ownerNode = nil
				c.cssSheetChanged(ls.sheet)
			}
			delete(st.links, n)
		}
	}
	if !c.isConnected(n) {
		drop()
		return
	}
	rel := cssRelTokens(n)
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" {
		drop()
		return
	}
	u, err := c.resolve(href)
	if !rel["stylesheet"] {
		drop()
		scriptHint := rel["modulepreload"] || (rel["preload"] && strings.EqualFold(strings.TrimSpace(attr(n, "as")), "script"))
		if err == nil && !scriptHint && (rel["preload"] || rel["prefetch"]) { // script hints: linkConnected (scripts.go)
			want := u.String()
			c.cssQueueEvent(n, "load", func() bool { return c.isConnected(n) && c.cssLinkURL(n) == want })
		}
		return
	}
	if t, ok := getAttr(n, "type"); ok && strings.TrimSpace(t) != "" && !strings.EqualFold(strings.TrimSpace(t), "text/css") {
		drop()
		return
	}
	if rel["alternate"] && strings.TrimSpace(attr(n, "title")) == "" {
		drop()
		return
	}
	if err != nil {
		drop()
		c.cssQueueEvent(n, "error", nil)
		return
	}
	if ls != nil && ls.href == u.String() && (ls.fetch != nil || ls.sheet != nil || ls.synthetic) {
		return // same resource: nothing to do (media, title... are read live)
	}
	// The current sheet stays until the new resource is processed, which
	// then reuses the sheet object.
	var prev *cssSheet
	if ls != nil {
		prev = ls.sheet
	}
	ls = &cssLinkState{href: u.String(), connected: true, sheet: prev}
	st.links[n] = ls
	if c.cssSkipStylesheets() {
		// fetching disabled: the load event still fires
		ls.synthetic = true
		c.cssQueueEvent(n, "load", func() bool { return st.links[n] == ls && c.isConnected(n) })
		return
	}
	// Only a sheet the parser inserted blocks scripts (the replay of an XML
	// document has no parser that marks its links).
	parser := c.parsing && (c.mainParser == nil || c.parserLinks.get(n))
	c.noteFetched(u.String())
	cors := scriptCORS(n)
	key := scriptKey(u, cors)
	f := c.cssPreloads[key]
	if f != nil {
		delete(c.cssPreloads, key) // the preload scanner's download
		f.parser = parser
	} else {
		f = c.cssStartFetch(u, cors, nil, parser)
	}
	f.media = attr(n, "media")
	ls.fetch = f
	st.inflight++
	c.cssDelayLoad()
	go func() {
		<-f.done
		c.post(func() {
			if lp := c.mainParser; lp != nil && lp.waiting && f.parser && !c.disposed {
				// The parser waiting for the sheet goes on first, and the
				// load event follows in a task of its own (as in Chrome:
				// scripts after the link run before its load event).
				c.cssLinkFetched(n, ls, f, false)
				lp.kick()
				c.post(func() {
					defer c.cssUndelayLoad()
					if !c.disposed {
						c.cssLinkFetched(n, ls, f, true)
					}
				})
				return
			}
			defer c.cssUndelayLoad()
			if c.disposed {
				return
			}
			c.cssLinkFetched(n, ls, f, true)
		})
	}()
}

// cssPreload starts the preload scanner's download of a style sheet with
// CORS setting cors (scriptCORS), which the first link that asks for it
// takes.
func (c *Context) cssPreload(u *url.URL, cors string) {
	if c.cssSkipStylesheets() || c.page == nil {
		return
	}
	if c.cssPreloads == nil {
		c.cssPreloads = map[string]*cssFetch{}
	}
	if key := scriptKey(u, cors); c.cssPreloads[key] == nil {
		c.cssPreloads[key] = c.cssStartFetch(u, cors, nil, true)
	}
}

func (c *Context) cssLinkURL(n *html.Node) string {
	u, err := c.resolve(strings.TrimSpace(attr(n, "href")))
	if err != nil {
		return ""
	}
	return u.String()
}

// cssStartFetch downloads a style sheet in the background, with CORS
// setting cors (a link's crossorigin attribute, see scriptCORS). importer
// is the sheet that imports it, if one does: the referrer.
func (c *Context) cssStartFetch(u *url.URL, cors string, importer *url.URL, parser bool) *cssFetch {
	f := &cssFetch{url: u, done: make(chan struct{}), parser: parser}
	p := c.page
	if p == nil {
		f.err = true
		close(f.done)
		return f
	}
	p.requestStarted()
	req := resourceRequest{url: u, typ: "Stylesheet", loaderID: c.loaderID, referrer: c.referrerTo(u),
		dest: "style", mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"text/css,*/*;q=0.1"}}, client: c}
	if importer != nil {
		req.referrer = referrerFor(c.referrerPolicy(), importer, u)
	}
	if cors != "" {
		c.corsRequest(&req, cors)
	}
	timeout := p.b.opts.NavigationTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	go func() {
		defer close(f.done)
		defer c.post(p.requestFinished)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		go func() {
			select {
			case <-p.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		res, err := p.doRequest(ctx, req)
		if err != nil || res.status >= 400 || res.status == 0 {
			f.err = true
			return
		}
		body, bad := decodeBody(res)
		if bad || len(body) > cssMaxSheetSize {
			f.err = true
			return
		}
		f.final = res.url
		f.text = cssDecodeSheet(body, res.headers.Get("Content-Type"))
	}()
	return f
}

// cssLinkFetched applies a finished download; event says whether to fire
// load/error now.
func (c *Context) cssLinkFetched(n *html.Node, ls *cssLinkState, f *cssFetch, event bool) {
	st := c.cssState()
	current := st.links[n] == ls && ls.fetch == f && c.isConnected(n)
	if !f.applied {
		f.applied = true
		if st.inflight > 0 {
			st.inflight--
		}
		if current && f.err && ls.sheet != nil {
			s := ls.sheet
			s.ownerNode, ls.sheet = nil, nil
			c.cssSheetChanged(s)
		}
		if current && !f.err {
			s := ls.sheet
			if s == nil {
				s = &cssSheet{c: c}
			}
			s.ownerNode, s.loaded, s.hasHref, s.href = n, true, true, f.url.String()
			if f.final != nil {
				s.base = f.final
			} else {
				s.base = f.url
			}
			media, _ := getAttr(n, "media")
			s.srcMedia = media
			s.media = cssParseMediaListText(media)
			s.media.onChange = func() { setAttrRaw(n, "media", s.media.text()); s.srcMedia = s.media.text() }
			s.disabled = cssRelTokens(n)["alternate"]
			s.quirks = c.cssQuirksMode(n)
			s.rules = cssParseSheetText(c, s, f.text)
			ls.sheet = s
			c.cssLoadImports(s)
			c.cssSheetChanged(s)
		}
	}
	if !event || !current {
		return
	}
	ls.fetch = nil
	typ := "load"
	if f.err {
		typ = "error"
	}
	c.fire(n, typ, false, false)
}

// cssSettle applies the style sheets still loading, waiting for their
// downloads: the CSSOM and the cascade reflect every sheet requested so far
// (load and error events still come from their own tasks).
func (c *Context) cssSettle() {
	if c.css == nil || c.css.inflight == 0 || c.page == nil {
		return
	}
	st := c.css
	for guard := 0; st.inflight > 0 && guard < 8; guard++ {
		type pend struct {
			n  *html.Node
			ls *cssLinkState
			f  *cssFetch
		}
		var list []pend
		for n, ls := range st.links {
			if f := ls.fetch; f != nil && !f.applied {
				list = append(list, pend{n, ls, f})
			}
		}
		for _, imp := range st.imports {
			if !imp.f.applied {
				select {
				case <-imp.f.done:
				case <-c.page.closed:
					return
				}
				c.cssImportFetched(imp)
			}
		}
		st.imports = st.imports[:0]
		for _, x := range list {
			select {
			case <-x.f.done:
			case <-c.page.closed:
				return
			}
			if c.disposed {
				return
			}
			c.cssLinkFetched(x.n, x.ls, x.f, false)
		}
		if len(list) == 0 {
			break
		}
	}
}

// cssBlockingWait waits for the parser-inserted style sheets a parser-blocking
// script must wait for, and applies them.
func (c *Context) cssBlockingWait() {
	if c.css == nil {
		return
	}
	st := c.css
	for n, ls := range st.links {
		f := ls.fetch
		if f == nil || !f.parser || f.applied {
			continue
		}
		if f.media != "" && !c.cssMediaTextMatches(f.media) {
			continue
		}
		select {
		case <-f.done:
		case <-c.page.closed:
			return
		}
		if c.disposed {
			return
		}
		c.cssLinkFetched(n, ls, f, false)
	}
}

// cssScriptBlocking returns the downloads that the parser-inserted style
// sheets blocking scripts still wait for (cssBlockingWait's sheets): a
// parser waits for them without blocking the event loop.
func (c *Context) cssScriptBlocking() []chan struct{} {
	if c.css == nil {
		return nil
	}
	var out []chan struct{}
	for _, ls := range c.css.links {
		f := ls.fetch
		if f == nil || !f.parser || f.applied {
			continue
		}
		if f.media != "" && !c.cssMediaTextMatches(f.media) {
			continue
		}
		select {
		case <-f.done:
		default:
			out = append(out, f.done)
		}
	}
	return out
}

// cssDelayLoad/cssUndelayLoad hold the document's load event while a
// style sheet loads (the frames load-delay counter, frames.go).
func (c *Context) cssDelayLoad() {
	if c.readyState == "complete" {
		return
	}
	c.fx().delayCount++
	c.cssState().delays++
}

func (c *Context) cssUndelayLoad() {
	st := c.cssState()
	if st.delays == 0 {
		return
	}
	st.delays--
	r := c.fx()
	if r.delayCount > 0 {
		r.delayCount--
	}
	if r.delayCount == 0 && r.loadWaiter != nil {
		w := r.loadWaiter
		r.loadWaiter = nil
		c.post(func() {
			if !c.disposed {
				w()
			}
		})
	}
}

// cssDecodeSheet decodes a style sheet: BOM, Content-Type charset, then
// @charset, else UTF-8.
func cssDecodeSheet(body []byte, contentType string) string {
	switch {
	case bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}):
		return cssDecodeWith("utf-8", body[3:])
	case bytes.HasPrefix(body, []byte{0xFE, 0xFF}):
		return cssDecodeWith("utf-16be", body[2:])
	case bytes.HasPrefix(body, []byte{0xFF, 0xFE}):
		return cssDecodeWith("utf-16le", body[2:])
	}
	if _, params, ok := strings.Cut(contentType, ";"); ok {
		for _, p := range strings.Split(params, ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(strings.TrimSpace(k), "charset") {
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				if newTextDecoder(cssCharsetName(v)) != nil {
					return cssDecodeWith(cssCharsetName(v), body)
				}
			}
		}
	}
	if bytes.HasPrefix(body, []byte(`@charset "`)) {
		rest := body[len(`@charset "`):]
		if i := bytes.Index(rest, []byte(`";`)); i >= 0 {
			name := cssCharsetName(string(rest[:i]))
			if name == "utf-16be" || name == "utf-16le" {
				name = "utf-8"
			}
			if newTextDecoder(name) != nil {
				return cssDecodeWith(name, body)
			}
		}
	}
	return cssDecodeWith("utf-8", body)
}

func cssCharsetName(label string) string {
	l := strings.ToLower(strings.TrimSpace(label))
	switch l {
	case "utf-8", "utf8", "unicode-1-1-utf-8":
		return "utf-8"
	case "utf-16", "utf-16le":
		return "utf-16le"
	case "utf-16be":
		return "utf-16be"
	}
	return l
}

func cssDecodeWith(name string, body []byte) string {
	d := newTextDecoder(name)
	if d == nil {
		d = newTextDecoder("utf-8")
	}
	s, _ := d.decode(body, true, false)
	return s
}

// ---------------------------------------------------------------------------
// @import

// cssLoadImports starts loading the @import rules of a sheet.
func (c *Context) cssLoadImports(s *cssSheet) {
	for _, r := range s.rules {
		if r.kind == cssRuleImport {
			c.cssLoadImport(s, r)
		}
	}
}

// cssImportFetch is the download of an @import rule's sheet.
type cssImportFetch struct {
	r     *cssRule
	child *cssSheet
	f     *cssFetch
}

// cssLoadImport loads an @import rule's sheet (bounded depth).
func (c *Context) cssLoadImport(s *cssSheet, r *cssRule) {
	if r.importSheet != nil || s.constructed || c.cssSkipStylesheets() {
		return
	}
	depth := 0
	for p := s; p != nil && p.ownerRule != nil; p = p.ownerRule.sheet {
		depth++
	}
	if depth > 8 {
		return
	}
	base := s.baseURL()
	ref, err := url.Parse(strings.TrimSpace(r.href))
	if err != nil || base == nil {
		return
	}
	u := base.ResolveReference(ref)
	child := &cssSheet{c: c, ownerRule: r, hasHref: true, href: u.String(), base: u, media: r.media, quirks: s.quirks}
	if child.media == nil {
		child.media = &cssMediaList{}
	}
	r.importSheet = child
	imp := &cssImportFetch{r: r, child: child, f: c.cssStartFetch(u, "", base, c.parsing)}
	st := c.cssState()
	st.inflight++
	st.imports = append(st.imports, imp)
	c.cssDelayLoad()
	go func() {
		<-imp.f.done
		c.post(func() {
			defer c.cssUndelayLoad()
			if !c.disposed {
				c.cssImportFetched(imp)
			}
		})
	}()
}

// cssImportFetched applies a finished @import download.
func (c *Context) cssImportFetched(imp *cssImportFetch) {
	f := imp.f
	if f.applied {
		return
	}
	f.applied = true
	st := c.cssState()
	if st.inflight > 0 {
		st.inflight--
	}
	if imp.r.importSheet != imp.child || f.err {
		return
	}
	if f.final != nil {
		imp.child.base = f.final
	}
	imp.child.rules = cssParseSheetText(c, imp.child, f.text)
	imp.child.loaded = true
	c.cssLoadImports(imp.child)
	c.cssSheetChanged(imp.child)
}
