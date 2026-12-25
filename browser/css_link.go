package browser

// Style sheet links, preloads and @import loading.

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// cssMaxSheetSize bounds a fetched style sheet.
const cssMaxSheetSize = 4 << 20

type cssLinkState struct {
	sheet   *cssSheet
	key     string // URL and CORS setting (scriptKey)
	fetch   *cssFetch
	preload bool // a hint has no sheet and doesn't block scripts or rendering
	// a synthetic (fetching disabled) load is pending
	synthetic bool
}

// cssFetch is a style sheet download.
type cssFetch struct {
	access     hintAccess
	integrity  string
	received   bool // a preload succeeds even for a non-OK HTTP response
	quirksOnly bool // same-origin sheet served with the wrong MIME type
	url        *url.URL
	done       chan struct{}
	text       string
	prepared   *cssSheet
	err        bool
	final      *url.URL
	applied    bool
	parser     bool // parser-inserted: blocks scripts
	renders    bool // rendering waits for it
	media      string
}

// refusedSheet is the download of a style sheet that is not made.
func refusedSheet(u *url.URL) *cssFetch {
	f := &cssFetch{url: u, done: make(chan struct{}), err: true}
	close(f.done)
	return f
}

// cssSubject is what the policy gets to know of the style sheet <link> n.
func cssSubject(n *html.Node) cspSubject {
	return cspSubject{directive: "style-src-elem", nonce: nonceOf(n), node: n}
}

func (f *cssFetch) releaseText() {
	f.prepared = nil
	f.text = ""
}

func linkKey(key string, n *html.Node) string {
	if integrity := attr(n, "integrity"); integrity != "" {
		key += "\x00" + integrity
	}
	return key
}

type linkRelations struct {
	preload, modulepreload, prefetch, stylesheet, alternate bool
}

// Both the scanner and the DOM process these relations. Ignore other
// tokens without allocating a map or normalizing the entire attribute.
func linkRel(n *html.Node) (rel linkRelations) {
	for word := range strings.FieldsSeq(attr(n, "rel")) {
		switch strings.ToLower(word) {
		case "preload":
			rel.preload = true
		case "modulepreload":
			rel.modulepreload = true
		case "prefetch":
			rel.prefetch = true
		case "stylesheet":
			rel.stylesheet = true
		case "alternate":
			rel.alternate = true
		}
	}
	return
}

// cssLinkSheet returns the loaded sheet of a connected stylesheet link.
func (c *Context) cssLinkSheet(n *html.Node) *cssSheet {
	if !c.isConnected(n) {
		return nil
	}
	ls := c.cssState().links[n]
	if ls == nil || ls.sheet == nil {
		return nil
	}
	s := ls.sheet
	if s.constructed {
		return s
	}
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

// cssRemoved runs before disconnection callbacks can reinsert the nodes.
// Look only in the removed subtrees. Walking all the document's links for
// each removal was particularly expensive with many preload hints.
func (c *Context) cssRemoved(nodes ...*html.Node) {
	st := c.css
	if st == nil {
		return
	}
	c.cssAnimSchedule()
	if len(st.links) == 0 && len(st.elemSheets) == 0 {
		return
	}
	for _, node := range nodes {
		if node.Type != html.ElementNode {
			continue
		}
		c.walkShadowIncluding(node, func(n *html.Node) {
			if n.Type != html.ElementNode {
				return
			}
			switch n.Data {
			case "link":
				c.cssForgetLink(n)
			case "style":
				if s := st.elemSheets[n]; s != nil {
					s.ownerNode = nil
					delete(st.elemSheets, n)
				}
			}
		})
	}
}

func (c *Context) cssForgetLink(n *html.Node) *cssSheet {
	ls := c.css.links[n]
	if ls == nil {
		return nil
	}
	delete(c.css.links, n)
	if ls.sheet != nil {
		ls.sheet.ownerNode = nil
	} else if ls.preload && c.prefetchQueue != nil {
		c.prefetchQueue.forget(ls)
	}
	return ls.sheet
}

// cssLinkUpdate (re)starts loading a link after it was connected or one of
// its attributes changed.
func (c *Context) cssLinkUpdate(n *html.Node) {
	st := c.cssState()
	ls := st.links[n]
	drop := func() {
		if s := c.cssForgetLink(n); s != nil {
			c.cssSheetChanged(s)
		}
	}
	if !c.isConnected(n) {
		drop()
		return
	}
	rel := linkRel(n)
	if spec, ok := getAttr(n, "import"); rel.stylesheet && ok {
		if hasAttr(n, "disabled") || c.cssSkipStylesheets() {
			drop()
			return
		}
		key := linkKey("\x00module-sheet\x00"+spec, n)
		if ls != nil && ls.key == key {
			return
		}
		drop()
		c.connectModuleSheet(n, spec, key)
		return
	}
	as := strings.TrimSpace(attr(n, "as"))
	hint := rel.preload && !rel.stylesheet && !rel.modulepreload
	if hint && strings.EqualFold(as, "image") {
		// imagesrcset may supply the URL without an href.
		u := c.imgHintURL(n, nil)
		if u == nil {
			drop()
			return
		}
		key := linkKey("image\x00"+preloadKey(u, n), n)
		if ls != nil && ls.key == key {
			return
		}
		drop()
		ls = &cssLinkState{key: key, preload: true}
		st.links[n] = ls
		c.imgHintEvent(n, u, ls)
		return
	}
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" {
		drop()
		return
	}
	u, err := c.resolve(href)
	if hint && strings.EqualFold(as, "font") {
		if !c.fontHintMatches(n) {
			drop()
			return
		}
		if err == nil && c.preloadFonts() && scriptCORS(n) == "anonymous" {
			key := "font\x00" + u.String()
			if ls != nil && ls.key == key {
				return
			}
			drop()
			ls = &cssLinkState{key: key, preload: true}
			st.links[n] = ls
			c.fontPreload(u, n, func(ld *fontLoad) {
				typ := "load"
				if !ld.ok {
					typ = "error"
				}
				c.cssQueueEvent(n, typ, func() bool { return st.links[n] == ls && c.isConnected(n) })
			})
			return
		}
	}
	if !rel.stylesheet && (rel.modulepreload || hint && strings.EqualFold(as, "script")) {
		r, matches := c.scriptHintRequest(n, rel.modulepreload)
		if !matches || err != nil {
			drop()
			return
		}
		key := linkKey(r.key(u), n)
		if r.kind == scriptModule {
			key = "module\x00" + key
		} else {
			key = "script\x00" + key
		}
		if ls != nil && ls.key == key {
			return
		}
		drop()
		ls = &cssLinkState{key: key, preload: true}
		st.links[n] = ls
		current := func() bool { return st.links[n] == ls && c.isConnected(n) }
		if r.dest == "" {
			c.cssQueueEvent(n, "error", current)
			return
		}
		// Only a consuming script delays the document's load event.
		var f *scriptFetch
		if r.kind == scriptModule {
			f = c.moduleSource(u, r)
		} else {
			f = c.preload(u, r, true)
		}
		c.afterScript(f, func() {
			if c.disposed || !current() {
				return
			}
			typ := "load"
			if !f.received || r.kind == scriptModule && (f.err != nil || !r.acceptsType(f.ctype)) {
				typ = "error"
			}
			c.fire(n, typ, false, false)
			c.microtaskCheckpoint()
		})
		return
	}
	if rel.prefetch && !rel.stylesheet && !hint && err == nil && c.page != nil && c.page.b.cache != nil {
		if ls != nil && !strings.HasPrefix(ls.key, "prefetch\x00") {
			drop()
		}
		if !c.prefetch(n, u, false) {
			drop()
		}
		return
	}
	preload := hint && strings.EqualFold(as, "style")
	if !rel.stylesheet && !preload {
		drop()
		if err == nil && (rel.preload || rel.prefetch) {
			want := u.String()
			c.cssQueueEvent(n, "load", func() bool { return st.links[n] == nil && c.isConnected(n) && c.cssLinkURL(n) == want })
		}
		return
	}
	if hasAttr(n, "disabled") {
		drop() // (loaded once it is enabled)
		return
	}
	if !cssStyleTypeOK(n) || preload && !c.cssMediaTextMatches(attr(n, "media")) {
		drop()
		return
	}
	if rel.alternate && strings.TrimSpace(attr(n, "title")) == "" {
		drop()
		return
	}
	if err != nil {
		drop()
		c.cssQueueEvent(n, "error", nil)
		return
	}
	fetchKey := scriptKey(u, scriptCORS(n))
	key := linkKey(fetchKey, n)
	if ls != nil && ls.key == key && ls.preload == preload &&
		(preload || ls.fetch != nil || ls.sheet != nil || ls.synthetic) {
		return // same resource: nothing to do (media, title... are read live)
	}
	// The current sheet stays until the new resource is processed, which
	// then reuses the sheet object.
	var prev *cssSheet
	if preload || ls != nil && ls.preload {
		drop()
	} else if ls != nil {
		if ls.sheet != nil && ls.sheet.constructed {
			drop()
		} else {
			prev = ls.sheet
		}
	}
	ls = &cssLinkState{key: key, sheet: prev, preload: preload}
	st.links[n] = ls
	if c.cssSkipStylesheets() {
		// fetching disabled: the load event still fires
		ls.synthetic = true
		c.cssQueueEvent(n, "load", func() bool { return st.links[n] == ls && c.isConnected(n) })
		return
	}
	by := cssSubject(n)
	allowed := c.cspAllows(by, c.upgraded(u), true)
	if allowed {
		c.noteFetched(u.String())
	}
	if preload {
		c.cssPreloadEvent(n, ls, c.cssPreload(u, n))
		return
	}
	// Only a sheet the parser inserted blocks scripts (the replay of an XML
	// document has no parser that marks its links).
	parser := c.parsing && (c.mainParser == nil || c.parserLinks.get(n))
	f := c.cssPreloads[fetchKey]
	if !allowed {
		f = refusedSheet(u)
	} else if f != nil && f.access == c.hintAccess(by.nonce, false) && integrityCompatible(f.integrity, attr(n, "integrity")) {
		delete(c.cssPreloads, fetchKey)
	} else {
		f = c.cssStartFetch(u, n, nil, parser, by)
	}
	f.media = attr(n, "media")
	f.parser = parser && !rel.alternate
	ls.fetch = f
	if f.media == "" || c.cssMediaTextMatches(f.media) {
		switch head := docBody(c.doc) == nil; {
		case head:
			f.renders = f.parser || hasToken(attr(n, "blocking"), "render")
		case f.parser:
			c.cssPauseParser()
		}
	}
	st.inflight++
	c.cssDelayLoad()
	go func() {
		<-f.done
		c.post(func() {
			if c.disposed {
				c.cssUndelayLoad()
				return
			}
			c.cssLinkFetched(n, ls, f, false)
			c.cssArrived(func() {
				c.cssWhenImported(ls.sheet, func(bool) {
					defer c.cssUndelayLoad()
					if !c.disposed {
						c.cssLinkFetched(n, ls, f, true)
					}
				})
			})
		})
	}()
}

// cssPreload shares a download between the preload scanner, style hints
// and the first stylesheet link with the same URL and CORS setting.
func (c *Context) cssPreload(u *url.URL, n *html.Node) *cssFetch {
	if c.cssSkipStylesheets() || c.page == nil {
		return nil
	}
	by := cssSubject(n)
	if !c.cspAllows(by, c.upgraded(u), false) {
		return refusedSheet(u)
	}
	if c.cssPreloads == nil {
		c.cssPreloads = map[string]*cssFetch{}
	}
	key := scriptKey(u, scriptCORS(n))
	if f := c.cssPreloads[key]; f == nil || f.access != c.hintAccess(by.nonce, false) || !integrityCompatible(f.integrity, attr(n, "integrity")) {
		c.cssPreloads[key] = c.cssStartFetch(u, n, nil, true, by)
	}
	return c.cssPreloads[key]
}

// cssPreloadEvent reports the result without applying the sheet or
// delaying window.load. The load handler may set rel to stylesheet to
// take the download. If it already changed, only the new link fires.
func (c *Context) cssPreloadEvent(n *html.Node, ls *cssLinkState, f *cssFetch) {
	if f == nil {
		return
	}
	go func() {
		<-f.done
		c.post(func() {
			if c.disposed || c.css.links[n] != ls || !c.isConnected(n) {
				return
			}
			typ := "load"
			if !f.received {
				typ = "error"
			}
			c.fire(n, typ, false, false)
		})
	}()
}

func (c *Context) cssLinkURL(n *html.Node) string {
	u, err := c.resolve(strings.TrimSpace(attr(n, "href")))
	if err != nil {
		return ""
	}
	return u.String()
}

// Bound concurrent parses of large external sheets. A speculative link
// that only preloads bytes need not create a rule tree.
var cssParseSlots = make(chan struct{}, 2)

func prepareCSS(text string, base *url.URL) *cssSheet {
	if len(text) < 32<<10 {
		return nil
	}
	select {
	case cssParseSlots <- struct{}{}:
		defer func() { <-cssParseSlots }()
	default:
		return nil
	}
	s := &cssSheet{base: base}
	s.rules = cssParseSheetText(s, text)
	return s
}

// cssStartFetch downloads a style sheet using the link's fetch options.
// For @import the importer is the referrer.
func (c *Context) cssStartFetch(u *url.URL, n *html.Node, importer *url.URL, parser bool, by cspSubject) *cssFetch {
	f := &cssFetch{url: u, done: make(chan struct{}), parser: parser, integrity: attr(n, "integrity"), access: c.hintAccess(by.nonce, false)}
	p := c.page
	if p == nil {
		f.err = true
		close(f.done)
		return f
	}
	requests := c.resourceStarted()
	ref := c.navigationReferrer(n)
	req := resourceRequest{url: u, typ: "Stylesheet", loaderID: c.loaderID, referrer: referrerFor(ref.policy, ref.source, u),
		dest: "style", mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"text/css,*/*;q=0.1"}}, client: c, csp: by}
	if importer != nil {
		req.referrer = referrerFor(c.referrerPolicy(), importer, u)
	}
	if cors := scriptCORS(n); cors != "" {
		c.corsRequest(&req, cors)
		c.elementCORS(&req)
	}
	c.bindBlob(&req)
	parse := importer != nil || n != nil && linkRel(n).stylesheet
	origin := c.origin()
	ctx, cancel := context.WithTimeout(c.resourceContext(), p.resourceTimeout())
	go func() {
		defer close(f.done)
		defer c.post(requests.finished)
		defer cancel()
		defer p.b.recoverLoad("stylesheet", nil)
		f.err = true
		res, err := p.doRequest(ctx, req)
		if err != nil || res.status == 0 {
			return
		}
		opaque, err := p.elementResponse(res, req.cors, origin)
		if err != nil {
			return
		}
		body, bad := decodeBody(res)
		if bad || len(body) > cssMaxSheetSize {
			return
		}
		if err := checkIntegrity(f.integrity, res.url, body, opaque); err != nil {
			c.post(func() { c.consoleError(err.Error()) })
			return
		}
		mime := extractedMIME(res.headers)
		if mime != "text/css" && headerNosniff(res.headers) {
			return
		}
		f.received = true
		if res.status < 200 || res.status >= 300 {
			return
		}
		if mime != "" && mime != "text/css" {
			if opaque {
				return
			}
			f.quirksOnly = true
		}
		f.final = res.url
		f.text = cssDecodeSheet(body, res.headers.Get("Content-Type"))
		if parse && !f.quirksOnly && ctx.Err() == nil {
			f.prepared = prepareCSS(f.text, f.final)
		}
		f.err = false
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
		defer f.releaseText()
		if f.quirksOnly && !c.cssQuirksMode(n) {
			f.err = true
		}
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
			s.media.onChange = s.reflectMedia
			s.disabled = linkRel(n).alternate
			s.quirks = c.cssQuirksMode(n)
			c.cssInstallText(s, f.text, f.prepared)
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
	if f.err || ls.sheet != nil && ls.sheet.importFailed {
		typ = "error"
	}
	c.fire(n, typ, false, false)
}

// Until a style sheet has loaded, the CSSOM and the cascade do without it,
// as in browsers: a script that measures then sees the page without it. What
// waits are the scripts after a parser-inserted sheet, the parser itself
// after one in the body, and rendering (render_blocking.go) for one in the
// head. Each goes on in a task as the last sheet it waits for arrives.

// cssBlocking visits the downloads of the style sheets that block scripts,
// and of those they import, not applied yet, until visit returns false.
func (c *Context) cssBlocking(visit func(f *cssFetch, apply func()) bool) {
	if c.css == nil || c.css.inflight == 0 {
		return
	}
	blocks := func(f *cssFetch) bool {
		return f != nil && f.parser && !f.applied && (f.media == "" || c.cssMediaTextMatches(f.media))
	}
	for n, ls := range c.css.links {
		if f := ls.fetch; blocks(f) && !visit(f, func() { c.cssLinkFetched(n, ls, f, false) }) {
			return
		}
	}
	for _, imp := range slices.Clone(c.css.imports) {
		if blocks(imp.f) && !visit(imp.f, func() { c.cssImportFetched(imp) }) {
			return
		}
	}
}

// cssBlocksScripts reports whether scripts wait for a style sheet.
func (c *Context) cssBlocksScripts() (blocks bool) {
	c.cssBlocking(func(*cssFetch, func()) bool {
		blocks = true
		return false
	})
	return blocks
}

// cssBlockingWait waits for the style sheets that block scripts, and applies
// them: where a script can't run later (the replay of an XML document).
func (c *Context) cssBlockingWait() {
	for c.cssBlocksScripts() {
		c.cssBlocking(func(f *cssFetch, apply func()) bool {
			select {
			case <-f.done:
				apply()
				return true
			case <-c.page.closed:
				return false
			}
		})
		select {
		case <-c.page.closed:
			return
		default:
		}
	}
}

// cssWhenUnblocked calls fn once no style sheet blocks scripts: at once, or
// from a task.
func (c *Context) cssWhenUnblocked(fn func()) {
	if !c.cssBlocksScripts() {
		fn()
		return
	}
	c.css.waiting = append(c.css.waiting, fn)
}

// cssArrived has what waited for a style sheet that was applied, or failed,
// go on, and loaded run: both from tasks.
func (c *Context) cssArrived(loaded func()) {
	lp := c.mainParser
	if c.cssBlocksScripts() {
		c.post(loaded)
		return
	}
	waiting := c.css.waiting
	c.css.waiting = nil
	for _, fn := range waiting {
		c.post(func() {
			if !c.disposed {
				c.cssWhenUnblocked(fn)
			}
		})
	}
	switch {
	case lp == nil || !lp.waiting:
		c.post(loaded)
	case lp.blocking != nil:
		// The script that waits runs before the load event, and the rest
		// of the document is parsed after it.
		lp.yields = true
		lp.kick()
		c.post(loaded)
	default:
		c.post(loaded)
		lp.kick()
	}
}

// cssRenderBlocking reports whether a style sheet that rendering waits for
// is still loading.
func (c *Context) cssRenderBlocking() bool {
	if c.css == nil || c.css.inflight == 0 {
		return false
	}
	for _, ls := range c.css.links {
		if f := ls.fetch; f != nil && f.renders && !f.applied {
			return true
		}
	}
	for _, imp := range c.css.imports {
		if imp.f.renders && imp.r.importSheet == imp.child {
			return true
		}
	}
	return false
}

// cssPauseParser has the document's parser wait for a style sheet it
// inserted in the body: the content before it may show, what follows would
// show without its styles.
func (c *Context) cssPauseParser() {
	if lp := c.mainParser; lp != nil {
		lp.sheetWait = true
		lp.ps.Pause()
	}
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
	root  *cssSheet // of the element
	r     *cssRule
	child *cssSheet
	f     *cssFetch
}

// cssWhenImported calls fn, once the sheets that s imports have loaded, with
// whether all did: at once, or from a task.
func (c *Context) cssWhenImported(s *cssSheet, fn func(ok bool)) {
	if s == nil {
		fn(true)
		return
	}
	for _, imp := range c.css.imports {
		if imp.root == s {
			s.onImported = append(s.onImported, fn)
			return
		}
	}
	fn(!s.importFailed)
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
	// (it blocks what the sheet blocks that imports it)
	root := s
	for root.ownerRule != nil {
		root = root.ownerRule.sheet
	}
	st := c.cssState()
	by := cspSubject{directive: "style-src-elem", node: root.ownerNode}
	imp := &cssImportFetch{root: root, r: r, child: child}
	if c.cspAllows(by, c.upgraded(u), true) {
		imp.f = c.cssStartFetch(u, nil, base, false, by)
	} else {
		imp.f = refusedSheet(u)
	}
	if n := root.ownerNode; n != nil {
		if ls := st.links[n]; ls != nil && ls.fetch != nil {
			imp.f.parser, imp.f.renders, imp.f.media = ls.fetch.parser, ls.fetch.renders, ls.fetch.media
		} else if ls == nil && c.parsing && (c.mainParser == nil || c.parserLinks.get(n)) {
			imp.f.parser = true // a <style>'s
			if docBody(c.doc) == nil {
				imp.f.renders = true
			} else {
				c.cssPauseParser()
			}
		}
	}
	st.inflight++
	st.imports = append(st.imports, imp)
	c.cssDelayLoad()
	go func() {
		<-imp.f.done
		c.post(func() {
			if c.disposed {
				c.cssUndelayLoad()
				return
			}
			c.cssImportFetched(imp)
			c.cssArrived(func() {
				defer c.cssUndelayLoad()
				if !c.disposed {
					fns := imp.root.onImported
					imp.root.onImported = nil
					for _, fn := range fns {
						c.cssWhenImported(imp.root, fn)
					}
				}
			})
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
	defer f.releaseText()
	st := c.cssState()
	if st.inflight > 0 {
		st.inflight--
	}
	if i := slices.Index(st.imports, imp); i >= 0 {
		st.imports = slices.Delete(st.imports, i, i+1)
	}
	if f.quirksOnly && !imp.child.quirks {
		f.err = true
	}
	if f.err {
		imp.root.importFailed = true
	}
	if imp.r.importSheet != imp.child || f.err {
		return
	}
	if f.final != nil {
		imp.child.base = f.final
	}
	c.cssInstallText(imp.child, f.text, f.prepared)
	imp.child.loaded = true
	c.cssLoadImports(imp.child)
	c.cssSheetChanged(imp.child)
}
