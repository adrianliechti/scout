package webdriver

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/browser/ax"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
)

// ctxArg resolves a browsing context parameter.
func (ss *Session) ctxArg(r *bidiRequest, key string) (*bctx, error) {
	id, err := r.str(key, true)
	if err != nil {
		return nil, err
	}
	b := ss.contextByID(id)
	if b == nil {
		ss.refreshContexts()
		b = ss.contextByID(id)
	}
	if b == nil {
		return nil, errorf(errNoSuchFrame, "no such frame: browsing context %s not found", id)
	}
	return b, nil
}

func topLevel(b *bctx) error {
	if b.parent != nil {
		return errorf(errInvalidArgument, "browsing context %s is not top-level", b.id)
	}
	return nil
}

// inCtx runs fn with b's current document on its page loop. Unlike classic
// commands it waits through user prompts: BiDi clients answer them with
// browsingContext.handleUserPrompt.
func (ss *Session) inCtx(b *bctx, fn func(c *browser.Context) error) error {
	var ferr error
	gone := false
	err := b.ps.page.Do(func(*browser.Context) {
		c := b.frame.Context()
		if c == nil || b.frame.Discarded() {
			gone = true
			return
		}
		ferr = fn(c)
	})
	if errors.Is(err, browser.ErrPageClosed) || gone {
		return errorf(errNoSuchFrame, "no such frame: browsing context %s is gone", b.id)
	}
	if err != nil {
		return asError(err)
	}
	return ferr
}

// refreshContexts registers browsing contexts the events missed.
func (ss *Session) refreshContexts() {
	ss.mu.Lock()
	pages := append([]*pageState(nil), ss.pages...)
	ss.mu.Unlock()
	for _, ps := range pages {
		if ps.page.Closed() {
			continue
		}
		type found struct {
			f   browser.Frame
			url string
		}
		var all []found
		_ = ps.page.Do(func(*browser.Context) {
			var walk func(f browser.Frame)
			walk = func(f browser.Frame) {
				c := f.Context()
				if c == nil {
					return
				}
				all = append(all, found{f, c.URL().String()})
				for _, k := range c.ChildFrames() {
					walk(k)
				}
			}
			walk(ps.page.TopFrame())
			for _, p := range ps.page.Popups() {
				walk(p)
			}
		})
		ss.mu.Lock()
		for i, x := range all {
			def := ""
			if i == 0 {
				def = ps.page.ID
			}
			if _, known := ss.frameIDs[x.f]; known && ss.bidi.ctxs[ss.frameIDs[x.f]] != nil {
				continue
			}
			b := ss.registerLocked(ps, x.f, def)
			b.url = x.url
		}
		ss.mu.Unlock()
	}
}

func init() {
	bidiHandlers["browsingContext.activate"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		return nil, topLevel(b)
	}
	bidiHandlers["browsingContext.create"] = func(ss *Session, r *bidiRequest) (any, error) {
		typ, err := r.str("type", true)
		if err != nil {
			return nil, err
		}
		if typ != "tab" && typ != "window" {
			return nil, errorf(errInvalidArgument, "type must be tab or window")
		}
		user, err := r.str("userContext", false)
		if err != nil {
			return nil, err
		}
		if r.has("referenceContext") {
			ref, err := ss.ctxArg(r, "referenceContext")
			if err != nil {
				return nil, err
			}
			if err := topLevel(ref); err != nil {
				return nil, err
			}
			if user == "" {
				user = ref.ps.user
			}
		}
		ps, err := ss.openPage(user)
		if err != nil {
			return nil, err
		}
		ss.syncWindows()
		return map[string]any{"context": ps.page.ID, "userContext": ps.user}, nil
	}
	bidiHandlers["browsingContext.close"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		if err := topLevel(b); err != nil {
			return nil, err
		}
		if b.frame.IsPopup() {
			return nil, ss.inCtx(b, func(*browser.Context) error { b.frame.Close(); return nil })
		}
		ss.closePage(b.ps)
		ss.syncWindows()
		return nil, nil
	}
	bidiHandlers["browsingContext.getTree"] = func(ss *Session, r *bidiRequest) (any, error) {
		depth := -1
		if r.has("maxDepth") {
			if err := r.decode("maxDepth", &depth, false); err != nil || depth < 0 {
				return nil, errorf(errInvalidArgument, "maxDepth must be a non-negative integer")
			}
		}
		ss.refreshContexts()
		var roots []*bctx
		if r.has("root") {
			b, err := ss.ctxArg(r, "root")
			if err != nil {
				return nil, err
			}
			roots = []*bctx{b}
		}
		ss.mu.Lock()
		defer ss.mu.Unlock()
		if roots == nil {
			for _, b := range ss.bidi.ctxOrder() {
				if b.parent == nil && !b.closed {
					roots = append(roots, b)
				}
			}
		}
		out := []any{}
		for _, b := range roots {
			out = append(out, ss.contextInfoLocked(b, depth, true))
		}
		return map[string]any{"contexts": out}, nil
	}
	bidiHandlers["browsingContext.handleUserPrompt"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		accept := true
		if err := r.decode("accept", &accept, false); err != nil {
			return nil, err
		}
		pr := b.ps.openPrompt()
		if pr == nil {
			return nil, errorf(errNoSuchAlert, "no such alert")
		}
		if r.has("userText") {
			text, err := r.str("userText", false)
			if err != nil {
				return nil, err
			}
			if pr.typ == "prompt" {
				pr.text = &text
			}
		}
		return nil, b.ps.answer(accept)
	}
	bidiHandlers["browsingContext.navigate"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		raw, err := r.str("url", true)
		if err != nil {
			return nil, err
		}
		wait, err := waitArg(r)
		if err != nil {
			return nil, err
		}
		var base *url.URL
		_ = ss.inCtx(b, func(c *browser.Context) error { base = c.URL(); return nil })
		u, err := url.Parse(raw)
		if err == nil && base != nil {
			u = base.ResolveReference(u)
		}
		if err != nil || u.Scheme == "" {
			return nil, errorf(errInvalidArgument, "invalid argument: %q is not a valid URL", raw)
		}
		return ss.navigateCtx(b, wait, func(committed chan<- error) error {
			if b.parent == nil && !b.frame.IsPopup() {
				b.ps.page.StartNavigation(u.String(), "", func(_ string, err error) { committed <- err })
				return nil
			}
			return ss.inCtx(b, func(*browser.Context) error { b.frame.Navigate(u); return nil })
		})
	}
	bidiHandlers["browsingContext.reload"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		wait, err := waitArg(r)
		if err != nil {
			return nil, err
		}
		return ss.navigateCtx(b, wait, func(committed chan<- error) error {
			if b.parent == nil && !b.frame.IsPopup() {
				b.ps.page.Reload(func(_ string, err error) { committed <- err })
				return nil
			}
			return ss.inCtx(b, func(*browser.Context) error { b.frame.Reload(); return nil })
		})
	}
	bidiHandlers["browsingContext.traverseHistory"] = func(ss *Session, r *bidiRequest) (any, error) {
		b, err := ss.ctxArg(r, "context")
		if err != nil {
			return nil, err
		}
		if err := topLevel(b); err != nil {
			return nil, err
		}
		var delta int
		if err := r.decode("delta", &delta, true); err != nil {
			return nil, err
		}
		ok := false
		if err := ss.inCtx(b, func(*browser.Context) error {
			// A zero delta selects the current entry without a reload.
			ok = delta == 0 || b.frame.GoHistory(delta)
			return nil
		}); err != nil {
			return nil, err
		}
		if !ok {
			return nil, errorf("no such history entry", "no such history entry: delta %d", delta)
		}
		return nil, nil
	}
	bidiHandlers["browsingContext.setViewport"] = func(ss *Session, r *bidiRequest) (any, error) {
		var vp *struct{ Width, Height int }
		if err := r.decode("viewport", &vp, false); err != nil {
			return nil, err
		}
		if vp != nil && (vp.Width <= 0 || vp.Height <= 0) {
			return nil, errorf(errInvalidArgument, "the viewport size must be positive")
		}
		var dpr *float64
		if err := r.decode("devicePixelRatio", &dpr, false); err != nil {
			return nil, err
		}
		if dpr != nil && *dpr <= 0 {
			return nil, errorf(errInvalidArgument, "devicePixelRatio must be positive")
		}
		var pages []*pageState
		if r.has("context") {
			b, err := ss.ctxArg(r, "context")
			if err != nil {
				return nil, err
			}
			if err := topLevel(b); err != nil {
				return nil, err
			}
			if b.frame.IsPopup() {
				return nil, errorf(errUnsupportedOperation, "the viewport of a popup cannot be set")
			}
			pages = []*pageState{b.ps}
		} else {
			var users []string
			if err := r.decode("userContexts", &users, true); err != nil {
				return nil, err
			}
			want := map[string]bool{}
			for _, u := range users {
				if ss.userContext(u) == nil {
					return nil, errorf(errNoSuchUserContext, "no such user context: %s", u)
				}
				want[u] = true
			}
			ss.mu.Lock()
			for _, ps := range ss.pages {
				if want[ps.user] {
					pages = append(pages, ps)
				}
			}
			ss.mu.Unlock()
		}
		for _, ps := range pages {
			w, h := ss.bopts.ViewportWidth, ss.bopts.ViewportHeight
			if vp != nil {
				w, h = vp.Width, vp.Height
			}
			if w > 0 && h > 0 {
				ps.page.SetViewport(w, h)
			}
			if r.has("devicePixelRatio") || string(r.params["devicePixelRatio"]) == "null" {
				scale := 0.0
				if dpr != nil {
					scale = *dpr
				}
				ps.page.SetDeviceScaleFactor(scale)
			}
		}
		return nil, nil
	}
	bidiHandlers["browsingContext.captureScreenshot"] = bidiScreenshot
	bidiHandlers["browsingContext.print"] = func(ss *Session, r *bidiRequest) (any, error) {
		return nil, errorf(errUnsupportedOperation, "unsupported operation: scout cannot print to PDF")
	}
	bidiHandlers["browsingContext.locateNodes"] = bidiLocateNodes
}

func waitArg(r *bidiRequest) (string, error) {
	wait, err := r.str("wait", false)
	if err != nil {
		return "", err
	}
	switch wait {
	case "":
		return "none", nil
	case "none", "interactive", "complete":
		return wait, nil
	}
	return "", errorf(errInvalidArgument, "wait must be none, interactive or complete")
}

// navigateCtx starts a navigation of b and waits as wait says. start may
// report the commit of a top-level navigation (or an early failure) on
// committed.
func (ss *Session) navigateCtx(b *bctx, wait string, start func(committed chan<- error) error) (any, error) {
	w := ss.watchNav(b.id)
	defer ss.unwatchNav(w)
	committed := make(chan error, 1)
	if err := start(committed); err != nil {
		return nil, err
	}
	t := ss.timeoutsNow()
	ctx, cancel := context.WithTimeout(context.Background(), ms(max(t.pageLoad, 1000)))
	defer cancel()
	nav, navURL := "", ""
	result := func() (any, error) { return map[string]any{"navigation": nav, "url": navURL}, nil }
	for {
		select {
		case err := <-committed:
			if err != nil && nav == "" {
				return nil, navError(err)
			}
		case e := <-w.ch:
			switch e.Kind {
			case browser.FrameNavigating:
				if nav == "" {
					nav, navURL = e.LoaderID, e.URL
					if wait == "none" {
						return result()
					}
				}
			case browser.FrameFragment:
				if nav == "" {
					nav, navURL = e.LoaderID, e.URL
					return result()
				}
			case browser.FrameFailed:
				if e.LoaderID == nav {
					return nil, navError(e.Err)
				}
			case browser.FrameAborted:
				if e.LoaderID == nav {
					return nil, errorf(errUnknown, "navigation canceled by concurrent navigation")
				}
			case browser.FrameCommitted:
				if e.LoaderID == nav {
					navURL = e.URL
				}
			case browser.FrameDOMContentLoaded:
				if e.LoaderID == nav && wait == "interactive" {
					return result()
				}
			case browser.FrameLoaded:
				if e.LoaderID == nav {
					return result()
				}
			case browser.FrameDestroyed:
				return nil, errorf(errNoSuchFrame, "no such frame: the browsing context was closed while navigating")
			}
		case <-b.ps.page.Done():
			return nil, errorf(errNoSuchFrame, "no such frame: the browsing context was closed while navigating")
		case <-ctx.Done():
			if nav != "" {
				return nil, errorf(errTimeout, "timeout: navigation to %s did not finish in %.0f seconds", navURL, float64(t.pageLoad)/1000)
			}
			return nil, errorf(errTimeout, "timeout: the navigation did not start")
		}
	}
}

func navError(err error) error {
	txt := netErrorText(err)
	if txt == "" {
		txt = err.Error()
	}
	return errorf(errUnknown, "%s", txt)
}

// ---------------------------------------------------------------------------
// Screenshots

func bidiScreenshot(ss *Session, r *bidiRequest) (any, error) {
	b, err := ss.ctxArg(r, "context")
	if err != nil {
		return nil, err
	}
	if b.parent != nil || b.frame.IsPopup() {
		return nil, errorf(errUnsupportedOperation, "unsupported operation: scout captures the top-level document of a tab only")
	}
	origin, err := r.str("origin", false)
	if err != nil {
		return nil, err
	}
	if origin == "" {
		origin = "viewport"
	}
	if origin != "viewport" && origin != "document" {
		return nil, errorf(errInvalidArgument, "origin must be viewport or document")
	}
	var format struct {
		Type    string
		Quality *float64
	}
	if err := r.decode("format", &format, false); err != nil {
		return nil, err
	}
	o := browser.ScreenshotOptions{Format: "png"}
	switch format.Type {
	case "", "image/png":
	case "image/jpeg":
		o.Format, o.Quality = "jpeg", 80
		if format.Quality != nil {
			if *format.Quality < 0 || *format.Quality > 1 {
				return nil, errorf(errInvalidArgument, "quality must be between 0 and 1")
			}
			o.Quality = int(*format.Quality * 100)
		}
	default:
		return nil, errorf(errUnsupportedOperation, "unsupported image format %s", format.Type)
	}
	var clip map[string]jsontext.Value
	if err := r.decode("clip", &clip, false); err != nil {
		return nil, err
	}
	var sx, sy float64
	err = ss.inCtx(b, func(c *browser.Context) error {
		v, _, err := helperEval(c, `[scrollX, scrollY]`)
		if err == nil {
			if f := numbers(v); len(f) == 2 {
				sx, sy = f[0], f[1]
			}
		}
		if clip == nil {
			return nil
		}
		var typ string
		_ = json.Unmarshal(clip["type"], &typ, wire.Decode)
		switch typ {
		case "box":
			var x, y, w, h float64
			for k, p := range map[string]*float64{"x": &x, "y": &y, "width": &w, "height": &h} {
				if err := json.Unmarshal(clip[k], p, wire.Decode); err != nil {
					return errorf(errInvalidArgument, "clip.%s must be a number", k)
				}
			}
			if w < 0 {
				x, w = x+w, -w
			}
			if h < 0 {
				y, h = y+h, -h
			}
			if origin == "viewport" {
				x, y = x+sx, y+sy
			}
			o.Clip = &browser.Rect{X: x, Y: y, Width: w, Height: h}
		case "element":
			n, err := ss.nodeRef(c, clip["element"])
			if err != nil {
				return err
			}
			v, _, err := helperCall(c, `function () { const r = this.getBoundingClientRect(); return [r.left + scrollX, r.top + scrollY, r.width, r.height]; }`, n)
			if err != nil {
				return asError(err)
			}
			f := numbers(v)
			if len(f) == 4 {
				o.Clip = &browser.Rect{X: f[0], Y: f[1], Width: f[2], Height: f[3]}
			}
		default:
			return errorf(errInvalidArgument, "clip.type must be box or element")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if o.Clip == nil && origin == "document" {
		o.FullPage = true
	}
	if o.Clip != nil {
		if origin == "viewport" {
			vw, vh := b.ps.page.Viewport()
			x0, y0 := max(o.Clip.X, sx), max(o.Clip.Y, sy)
			x1, y1 := min(o.Clip.X+o.Clip.Width, sx+float64(vw)), min(o.Clip.Y+o.Clip.Height, sy+float64(vh))
			o.Clip = &browser.Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
		}
		if o.Clip.Width <= 0 || o.Clip.Height <= 0 {
			return nil, errorf(errUnableToCaptureScreen, "unable to capture screen: the clip area is empty")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	data, err := b.ps.page.Screenshot(ctx, o)
	if err != nil {
		return nil, errorf(errUnableToCaptureScreen, "unable to capture screen: %v", err)
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(data)}, nil
}

// ---------------------------------------------------------------------------
// browsingContext.locateNodes

const locateTextJS = `function (roots, text, full, ignoreCase, maxDepth, max) {
	const norm = s => ignoreCase ? s.toLowerCase() : s;
	const want = norm(text);
	const out = [];
	const visit = (el, depth) => {
		if (max > 0 && out.length >= max) return;
		const t = norm(el.innerText || '');
		const hit = full ? t === want : t.includes(want);
		if (!hit) return;
		let child = false;
		if (maxDepth < 0 || depth < maxDepth) {
			for (const c of el.children) {
				const n = out.length;
				visit(c, depth + 1);
				child = child || out.length > n;
			}
		}
		if (!child && !(max > 0 && out.length >= max)) out.push(el);
	};
	for (const r of roots) {
		if (r.nodeType === 9) { if (r.documentElement) visit(r.documentElement, 0); }
		else if (r.nodeType === 11) { for (const c of r.children) visit(c, 0); }
		else visit(r, 0);
	}
	return out;
}`

const locateCSSJS = `function (roots, sel, max) {
	const out = [];
	for (const r of roots) {
		for (const el of r.querySelectorAll(sel)) {
			if (max > 0 && out.length >= max) return out;
			if (!out.includes(el)) out.push(el);
		}
	}
	return out;
}`

const locateXPathJS = `function (roots, expr, max) {
	const out = [];
	for (const r of roots) {
		const doc = r.nodeType === 9 ? r : r.ownerDocument;
		const res = doc.evaluate(expr, r, null, XPathResult.ORDERED_NODE_SNAPSHOT_TYPE, null);
		for (let i = 0; i < res.snapshotLength; i++) {
			if (max > 0 && out.length >= max) return out;
			out.push(res.snapshotItem(i));
		}
	}
	return out;
}`

func bidiLocateNodes(ss *Session, r *bidiRequest) (any, error) {
	b, err := ss.ctxArg(r, "context")
	if err != nil {
		return nil, err
	}
	var loc struct {
		Type  string
		Value jsontext.Value
		// innerText options
		IgnoreCase bool
		MatchType  string
		MaxDepth   *int
	}
	if err := r.decode("locator", &loc, true); err != nil {
		return nil, err
	}
	maxCount := 0
	if r.has("maxNodeCount") {
		if err := r.decode("maxNodeCount", &maxCount, false); err != nil || maxCount < 1 {
			return nil, errorf(errInvalidArgument, "maxNodeCount must be a positive integer")
		}
	}
	var starts []jsontext.Value
	if err := r.decode("startNodes", &starts, false); err != nil {
		return nil, err
	}
	if r.has("startNodes") && len(starts) == 0 {
		return nil, errorf(errInvalidArgument, "startNodes must not be empty")
	}
	sopts, err := serializationOpts(r)
	if err != nil {
		return nil, err
	}
	if sopts.maxDom < 0 {
		sopts.maxDom = 0
	}
	var out []any
	err = ss.inCtx(b, func(c *browser.Context) error {
		// the locators run in the private world (private.go)
		w := c.PrivateWorld()
		vm := w.VM()
		var roots []js.Value
		for _, s := range starts {
			n, err := ss.nodeRef(c, s)
			if err != nil {
				return err
			}
			roots = append(roots, w.Wrap(n))
		}
		if roots == nil {
			roots = []js.Value{w.Wrap(c.Document())}
		}
		rootArr := jsport.NewArray(vm, roots).Value()
		var res js.Value
		switch loc.Type {
		case "css":
			var sel string
			if json.Unmarshal(loc.Value, &sel, wire.Decode) != nil {
				return errorf(errInvalidArgument, "the css locator needs a string")
			}
			res, err = w.CallFunction(locateCSSJS, js.Undefined, rootArr, js.Str(sel), js.Int(int64(maxCount)))
		case "xpath":
			var expr string
			if json.Unmarshal(loc.Value, &expr, wire.Decode) != nil {
				return errorf(errInvalidArgument, "the xpath locator needs a string")
			}
			res, err = w.CallFunction(locateXPathJS, js.Undefined, rootArr, js.Str(expr), js.Int(int64(maxCount)))
		case "innerText":
			var text string
			if json.Unmarshal(loc.Value, &text, wire.Decode) != nil || text == "" {
				return errorf(errInvalidArgument, "the innerText locator needs a non-empty string")
			}
			depth := -1
			if loc.MaxDepth != nil {
				depth = *loc.MaxDepth
			}
			res, err = w.CallFunction(locateTextJS, js.Undefined, rootArr, js.Str(text), js.Bool(loc.MatchType != "partial"),
				js.Bool(loc.IgnoreCase), js.Int(int64(depth)), js.Int(int64(maxCount)))
		case "accessibility":
			var v struct{ Role, Name string }
			if json.Unmarshal(loc.Value, &v, wire.Decode) != nil || (v.Role == "" && v.Name == "") {
				return errorf(errInvalidArgument, "the accessibility locator needs a role or a name")
			}
			res, err = ss.locateAX(w, rootArr, v.Role, v.Name, maxCount)
		case "context":
			var v struct{ Context string }
			if json.Unmarshal(loc.Value, &v, wire.Decode) != nil {
				return errorf(errInvalidArgument, "the context locator needs a context")
			}
			child := ss.contextByID(v.Context)
			if child == nil || child.parent != b {
				return errorf(errNoSuchFrame, "no such frame: %s is not a child of %s", v.Context, b.id)
			}
			var nodes []js.Value
			if el := child.frame.Element(); el != nil {
				nodes = append(nodes, w.Wrap(el))
			}
			res = jsport.NewArray(vm, nodes).Value()
		default:
			return errorf(errInvalidArgument, "unknown locator type %q", loc.Type)
		}
		if err != nil {
			return locatorErr(err)
		}
		re := ss.realmOf(c, "", b)
		for _, v := range arrayItems(res) {
			if n := w.NodeOf(v); n != nil {
				v = c.Wrap(n) // the page's node, as the client sees it
			}
			x, err := ss.serialize(c, re, v, sopts, "none")
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []any{}
	}
	return map[string]any{"nodes": out}, nil
}

func locatorErr(err error) error {
	var ex *js.Exception
	if errors.As(err, &ex) {
		txt := exceptionText(ex)
		if strings.Contains(txt, "SyntaxError") || strings.Contains(txt, "not a valid") || strings.Contains(txt, "XPath") {
			return errorf(errInvalidSelector, "invalid selector: %s", txt)
		}
	}
	return asError(err)
}

// locateAX finds elements by computed role and accessible name.
func (ss *Session) locateAX(c *browser.Context, roots js.Value, role, name string, max int) (js.Value, error) {
	all, err := c.CallFunction(`function (roots) {
		const out = [];
		for (const r of roots) {
			if (r.nodeType === 1) out.push(r);
			for (const el of r.querySelectorAll('*')) out.push(el);
		}
		return out;
	}`, js.Undefined, roots)
	if err != nil {
		return js.Undefined, err
	}
	var hits []js.Value
	m := axMatcher{ax.NewBuilder(c)}
	for _, v := range arrayItems(all) {
		if max > 0 && len(hits) >= max {
			break
		}
		n := c.NodeOf(v)
		if n == nil || n.Type != html.ElementNode {
			continue
		}
		if role != "" && m.role(n) != role {
			continue
		}
		if name != "" && m.name(n) != name {
			continue
		}
		hits = append(hits, v)
	}
	return jsport.NewArray(c.VM(), hits).Value(), nil
}
