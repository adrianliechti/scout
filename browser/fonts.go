package browser

// Web fonts (CSS Fonts 4 §4, CSS Font Loading 3): the faces a document
// declares with @font-face rules and the FontFace objects scripts add to
// document.fonts. A face downloads when text asks for it (a canvas's font)
// or document.fonts.load() does; until it has loaded, text set in it falls
// back to the families after it, as in Chrome. Scout reads TrueType,
// OpenType and WOFF fonts: a WOFF2 source is passed over for the next one
// in its src list. Element text keeps the embedded fonts (layout/font).

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout/font"
)

type faceStatus uint8

const (
	faceUnloaded faceStatus = iota
	faceLoading
	faceLoaded
	faceFailed
)

// font-style values of faces and of the fonts text asks for
const (
	styleNormal = iota
	styleItalic
	styleOblique
)

// webFace is one face of a family: an @font-face rule or a FontFace.
type webFace struct {
	family     string // case-folded
	wmin, wmax int    // the font-weight range it covers
	style      int
	ranges     [][2]rune // unicode-range; nil: every character
	srcs       []fontSrc
	status     faceStatus
	font       *font.Font
	waiters    []func()
	// onLoad tells an added FontFace that the face loaded here (a canvas
	// asked for it).
	onLoad func(*font.Font)
}

// fontSrc is one source of a face's src list.
type fontSrc struct {
	url    *url.URL // nil for local()
	format string   // the format() hint, lower case ("" without one)
}

// webFonts is a document's faces and downloads.
type webFonts struct {
	cssKey  [2]int // the style sheet and mutation versions css was read at
	css     []*webFace
	byRule  map[*cssRule]*webFace
	added   []*webFace
	byObj   map[*js.Object]*webFace
	loads   map[string]*fontLoad // downloads by URL, shared by faces
	pending int                  // faces loading
	idle    []func()             // waiting for no face to be loading
	// gen changes when a face loads or the faces change, for the fonts
	// resolved from them (canvas_text.go)
	gen int
}

// fontLoad is the download of a font file.
type fontLoad struct {
	done    bool
	font    *font.Font
	waiters []func(*font.Font)
}

func (c *Context) webFontState() *webFonts {
	if c.webfonts == nil {
		c.webfonts = &webFonts{byRule: map[*cssRule]*webFace{}, byObj: map[*js.Object]*webFace{}, loads: map[string]*fontLoad{}}
	}
	return c.webfonts
}

// webFaces returns the document's faces: its @font-face rules in order,
// then the FontFace objects added to document.fonts.
func (c *Context) webFaces() *webFonts {
	wf := c.webFontState()
	if c.doc == nil || c.css == nil {
		return wf // no style sheet yet
	}
	key := [2]int{c.css.version, c.mutationVersion}
	if key == wf.cssKey && wf.css != nil {
		return wf
	}
	rules := c.cssScopeFor(c.doc).fontFaces
	wf.cssKey = [2]int{c.css.version, c.mutationVersion}
	css := make([]*webFace, 0, len(rules))
	byRule := make(map[*cssRule]*webFace, len(rules))
	for _, r := range rules {
		f := wf.byRule[r]
		if f == nil {
			if f = c.parseFontFaceRule(r); f == nil {
				continue
			}
		}
		css = append(css, f)
		byRule[r] = f
	}
	if !slices.Equal(css, wf.css) {
		wf.gen++
	}
	wf.css, wf.byRule = css, byRule
	if wf.css == nil {
		wf.css = []*webFace{}
	}
	return wf
}

// parseFontFaceRule reads an @font-face rule's descriptors; nil without a
// family or a source.
func (c *Context) parseFontFaceRule(r *cssRule) *webFace {
	if r.decls == nil {
		return nil
	}
	fams := lyFamilies(r.decls.get("font-family"))
	if len(fams) != 1 {
		return nil
	}
	f := &webFace{family: strings.ToLower(fams[0])}
	var base *url.URL
	if r.sheet != nil {
		base = r.sheet.baseURL()
	}
	if base == nil {
		base = c.baseURL()
	}
	f.srcs = parseFontSrc(r.decls.get("src"), base)
	if len(f.srcs) == 0 {
		return nil
	}
	f.wmin, f.wmax = parseFaceWeight(r.decls.get("font-weight"))
	f.style = parseFaceStyle(r.decls.get("font-style"))
	if v := r.decls.get("unicode-range"); v != "" {
		f.ranges, _ = parseUnicodeRange(v)
	}
	return f
}

// parseFontSrc reads a src descriptor: url() sources (resolved against
// base) with their format() hints, and local() ones.
func parseFontSrc(v string, base *url.URL) []fontSrc {
	var out []fontSrc
	for _, part := range cssSplitCommas(cssParseComponents(v)) {
		part = cssTrimWS(part)
		if len(part) == 0 {
			continue
		}
		var s fontSrc
		head := &part[0]
		switch {
		case head.isToken(tkURL):
			s.url = resolveFontURL(base, head.tok.value)
		case head.fn && strings.EqualFold(head.tok.value, "url"):
			if args := cssTrimWS(head.children); len(args) == 1 && args[0].isToken(tkString) {
				s.url = resolveFontURL(base, args[0].tok.value)
			}
		case head.fn && strings.EqualFold(head.tok.value, "local"):
			out = append(out, fontSrc{})
			continue
		}
		if s.url == nil {
			continue
		}
		for _, m := range part[1:] {
			if m.fn && strings.EqualFold(m.tok.value, "format") {
				if args := cssTrimWS(m.children); len(args) == 1 {
					s.format = strings.ToLower(args[0].tok.value)
				}
			}
		}
		out = append(out, s)
	}
	return out
}

func resolveFontURL(base *url.URL, ref string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return nil
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	return u
}

// fontFormatOK reports whether a format() hint names a format scout reads.
func fontFormatOK(f string) bool {
	switch f {
	case "", "woff", "truetype", "opentype", "ttf", "otf", "font/ttf", "font/otf", "font/woff":
		return true
	}
	return false
}

// parseFaceWeight reads a font-weight descriptor: a weight or a range.
func parseFaceWeight(v string) (lo, hi int) {
	w := func(s string) int {
		switch strings.ToLower(s) {
		case "normal", "":
			return 400
		case "bold":
			return 700
		}
		n, err := strconv.ParseFloat(s, 64)
		if err != nil || n < 1 || n > 1000 {
			return 400
		}
		return int(n)
	}
	f := strings.Fields(v)
	switch len(f) {
	case 0:
		return 400, 400
	case 1:
		lo = w(f[0])
		return lo, lo
	}
	lo, hi = w(f[0]), w(f[1])
	return min(lo, hi), max(lo, hi)
}

func parseFaceStyle(v string) int {
	f := strings.Fields(strings.ToLower(v))
	if len(f) == 0 {
		return styleNormal
	}
	switch f[0] {
	case "italic":
		return styleItalic
	case "oblique":
		return styleOblique
	}
	return styleNormal
}

// parseUnicodeRange reads a unicode-range list (U+26, U+0-7F, U+4??).
func parseUnicodeRange(v string) ([][2]rune, bool) {
	var out [][2]rune
	for _, part := range strings.Split(v, ",") {
		s := strings.TrimSpace(part)
		if len(s) < 3 || (s[0] != 'U' && s[0] != 'u') || s[1] != '+' {
			return nil, false
		}
		from, to, isRange := strings.Cut(s[2:], "-")
		lo, ok := wildRange(from, false)
		if !ok {
			return nil, false
		}
		hi, _ := wildRange(from, true)
		if isRange {
			if strings.ContainsRune(from, '?') {
				return nil, false
			}
			if hi, ok = wildRange(to, false); !ok || strings.ContainsRune(to, '?') {
				return nil, false
			}
		}
		hi = min(hi, utf8.MaxRune)
		if lo > hi {
			return nil, false
		}
		out = append(out, [2]rune{lo, hi})
	}
	return out, len(out) > 0
}

// wildRange reads a code point or a wildcard range (4??): its lowest (the
// ?s as 0) or highest (as F) code point.
func wildRange(h string, high bool) (rune, bool) {
	if h == "" || len(h) > 6 {
		return 0, false
	}
	var n rune
	wild := false
	for i := 0; i < len(h); i++ {
		ch := h[i]
		var d rune
		switch {
		case ch == '?':
			wild = true
			if high {
				d = 0xf
			}
		case wild:
			return 0, false
		case ch >= '0' && ch <= '9':
			d = rune(ch - '0')
		case ch >= 'a' && ch <= 'f':
			d = rune(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			d = rune(ch-'A') + 10
		default:
			return 0, false
		}
		n = n<<4 | d
	}
	return n, true
}

// serializeUnicodeRange writes ranges as Chrome serializes them.
func serializeUnicodeRange(rs [][2]rune) string {
	parts := make([]string, len(rs))
	for i, r := range rs {
		if r[0] == r[1] {
			parts[i] = fmt.Sprintf("U+%X", r[0])
		} else {
			parts[i] = fmt.Sprintf("U+%X-%X", r[0], r[1])
		}
	}
	return strings.Join(parts, ", ")
}

func (f *webFace) covers(r rune) bool {
	if f.ranges == nil {
		return true
	}
	for _, rg := range f.ranges {
		if r >= rg[0] && r <= rg[1] {
			return true
		}
	}
	return false
}

// matchFaces returns the faces of a family that text in weight and style
// uses (CSS Fonts 4 §5.2: the style first, then the weight), the last
// declared first: they differ by their unicode-range only. nil when no
// face of the document has the family.
func (wf *webFonts) matchFaces(family string, weight, style int) []*webFace {
	family = strings.ToLower(family)
	var fam []*webFace
	for _, list := range [][]*webFace{wf.css, wf.added} {
		for _, f := range list {
			if f.family == family {
				fam = append(fam, f)
			}
		}
	}
	if len(fam) == 0 {
		return nil
	}
	// font-style: the order styles are tried in
	var order []int
	switch style {
	case styleItalic:
		order = []int{styleItalic, styleOblique, styleNormal}
	case styleOblique:
		order = []int{styleOblique, styleItalic, styleNormal}
	default:
		order = []int{styleNormal, styleOblique, styleItalic}
	}
	var styled []*webFace
	for _, s := range order {
		for _, f := range fam {
			if f.style == s {
				styled = append(styled, f)
			}
		}
		if len(styled) > 0 {
			break
		}
	}
	// font-weight: the faces covering it, else the nearest ones in the
	// direction §5.2 prescribes
	dist := func(f *webFace) int {
		switch {
		case weight >= f.wmin && weight <= f.wmax:
			return 0
		case weight >= 400 && weight <= 500:
			if f.wmin > weight && f.wmin <= 500 {
				return f.wmin - weight
			}
			if f.wmax < weight {
				return 1000 + weight - f.wmax
			}
			return 2000 + f.wmin - weight
		case weight < 400:
			if f.wmax < weight {
				return weight - f.wmax
			}
			return 1000 + f.wmin - weight
		default:
			if f.wmin > weight {
				return f.wmin - weight
			}
			return 1000 + weight - f.wmax
		}
	}
	best := -1
	for _, f := range styled {
		if d := dist(f); best < 0 || d < best {
			best = d
		}
	}
	var out []*webFace
	for i := len(styled) - 1; i >= 0; i-- {
		if dist(styled[i]) == best {
			out = append(out, styled[i])
		}
	}
	return out
}

// loadFace starts downloading a face, trying its sources in order; done,
// if set, runs once the face has loaded or failed.
func (c *Context) loadFace(f *webFace, done func()) {
	if done != nil {
		if f.status == faceLoaded || f.status == faceFailed {
			done()
			return
		}
		f.waiters = append(f.waiters, done)
	}
	if f.status != faceUnloaded {
		return
	}
	f.status = faceLoading
	c.webFontState().pending++
	c.loadFaceSrc(f, 0)
}

func (c *Context) loadFaceSrc(f *webFace, i int) {
	for ; i < len(f.srcs); i++ {
		s := f.srcs[i]
		if s.url == nil || !fontFormatOK(s.format) {
			continue // local() fonts: scout has none but its own
		}
		next := i + 1
		c.fontDownload(s.url, func(fo *font.Font) {
			if fo == nil {
				c.loadFaceSrc(f, next)
				return
			}
			c.faceSettled(f, fo)
		})
		return
	}
	c.faceSettled(f, nil)
}

// faceSettled completes a face's load.
func (c *Context) faceSettled(f *webFace, fo *font.Font) {
	wf := c.webFontState()
	f.font = fo
	f.status = faceFailed
	if fo != nil {
		f.status = faceLoaded
		if f.onLoad != nil {
			f.onLoad(fo)
		}
	}
	wf.gen++
	if wf.pending > 0 {
		wf.pending--
	}
	ws := f.waiters
	f.waiters = nil
	for _, w := range ws {
		w()
	}
	if wf.pending == 0 {
		idle := wf.idle
		wf.idle = nil
		for _, w := range idle {
			w()
		}
	}
}

// maxFontBytes bounds the size of a downloaded font.
const maxFontBytes = 32 << 20

// fontDownload fetches and parses a font file once per document; then
// gets the font, nil when it could not be read. then runs in a task.
func (c *Context) fontDownload(u *url.URL, then func(*font.Font)) {
	wf := c.webFontState()
	key := u.String()
	ld := wf.loads[key]
	if ld != nil && ld.done {
		fo := ld.font
		c.fontTask(func() { then(fo) })
		return
	}
	if ld != nil {
		ld.waiters = append(ld.waiters, then)
		return
	}
	ld = &fontLoad{waiters: []func(*font.Font){then}}
	wf.loads[key] = ld
	settle := func(fo *font.Font) {
		ld.done, ld.font = true, fo
		ws := ld.waiters
		ld.waiters = nil
		for _, w := range ws {
			w(fo)
		}
	}
	p := c.page
	if p == nil {
		c.fontTask(func() { settle(nil) })
		return
	}
	req := resourceRequest{url: u, typ: "Font", loaderID: c.loaderID, referrer: c.url.String(), dest: "font",
		mode: "cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"*/*"}}, client: c}
	if o := c.origin(); o != urlOrigin(u) && (u.Scheme == "http" || u.Scheme == "https") {
		req.headers.Set("Origin", o)
		req.noCookie = true
	}
	c.noteFetched(key)
	timeout := p.resourceTimeout()
	p.requestStarted()
	go func() {
		var fo *font.Font
		defer p.post(p.requestFinished)
		defer p.post(func() {
			if !c.disposed {
				settle(fo)
				c.microtaskCheckpoint()
			}
		})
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
		if err != nil || res.status == 0 || res.status >= 400 || len(res.body) > maxFontBytes {
			return
		}
		fo, _ = font.Parse(res.body, "")
	}()
}

// fontTask runs fn as a task of c's event loop.
func (c *Context) fontTask(fn func()) {
	if p := c.page; p != nil {
		p.post(func() {
			if !c.disposed {
				fn()
				c.microtaskCheckpoint()
			}
		})
		return
	}
	fn()
}

// whenFontsIdle runs fn once no face is loading.
func (c *Context) whenFontsIdle(fn func()) {
	wf := c.webFontState()
	if wf.pending == 0 {
		c.fontTask(fn)
		return
	}
	wf.idle = append(wf.idle, fn)
}

// ---------------------------------------------------------------------------
// Natives for FontFace and FontFaceSet (cssom.js)

// fontHandleClass wraps a parsed font for cssom.js.
var fontHandleClass = js.NewClass(js.ClassSpec{Name: "FontHandle", NoToStringTag: true})

func fontOfHandle(v js.Value) *font.Font {
	if o, ok := asObj(v); ok && o.Class() == fontHandleClass {
		f, _ := o.Host().(*font.Font)
		return f
	}
	return nil
}

// fontQuery is the families, weight and style of a CSS font shorthand
// value (FontFaceSet.load and check).
func (c *Context) fontQuery(s string) (fams []string, weight, style int, ok bool) {
	spec, ok := c.canvasParseFont(s, nil)
	if !ok {
		return nil, 0, 0, false
	}
	return spec.families, spec.weight, spec.style, true
}

// facesFor returns the faces text in a font uses: of each family, those
// matching its weight and style whose unicode-range takes a character of
// text (any when text is empty).
func (c *Context) facesFor(fams []string, weight, style int, text string) []*webFace {
	wf := c.webFaces()
	var out []*webFace
	for _, fam := range fams {
		for _, f := range wf.matchFaces(fam, weight, style) {
			use := f.ranges == nil || text == ""
			for _, r := range text {
				if use {
					break
				}
				use = f.covers(r)
			}
			if use && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

func (c *Context) installFontNatives(n *js.Object) {
	vm := c.realm
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	handle := func(f *font.Font) js.Value {
		if f == nil {
			return js.Null
		}
		return vm.NewInstance(fontHandleClass, f).Value()
	}
	callback := func(v js.Value) func(args ...js.Value) {
		fn, ok := asObj(v)
		if !ok || !fn.IsFunction() {
			return func(...js.Value) {}
		}
		return func(args ...js.Value) {
			if _, err := fn.Call(js.Undefined, args...); err != nil {
				c.reportException(err)
			}
		}
	}
	// fontParse(bytes): a FontFace's font from data, or null.
	def("fontParse", func(call *js.Call) js.Value {
		f, err := font.Parse(append([]byte(nil), bytesOf(call.Arg(0))...), "")
		if err != nil {
			return js.Null
		}
		return handle(f)
	})
	// fontFetch(src, done): loads a FontFace's src list; done(handle or null).
	def("fontFetch", func(call *js.Call) js.Value {
		done := callback(call.Arg(1))
		f := &webFace{srcs: parseFontSrc(call.String(0), c.baseURL())}
		f.waiters = []func(){func() { done(handle(f.font)) }}
		f.status = faceLoading
		c.webFontState().pending++
		c.loadFaceSrc(f, 0)
		return js.Undefined
	})
	// fontAdd(face, family, weight, style, unicodeRange, handle, src,
	// loaded): adds (or updates) a FontFace of document.fonts. Without a
	// handle the face loads from src when text needs it; loaded(handle)
	// tells the FontFace.
	def("fontAdd", func(call *js.Call) js.Value {
		obj, ok := asObj(call.Arg(0))
		if !ok {
			return js.Undefined
		}
		wf := c.webFontState()
		f := wf.byObj[obj]
		if f == nil {
			f = &webFace{}
			wf.byObj[obj] = f
			wf.added = append(wf.added, f)
		}
		f.family = strings.ToLower(strings.Trim(strings.TrimSpace(call.String(1)), `"'`))
		f.wmin, f.wmax = parseFaceWeight(call.String(2))
		f.style = parseFaceStyle(call.String(3))
		f.ranges, _ = parseUnicodeRange(call.String(4))
		if fo := fontOfHandle(call.Arg(5)); fo != nil {
			f.font, f.status = fo, faceLoaded
		} else if f.status != faceLoading {
			f.srcs, f.status = parseFontSrc(call.String(6), c.baseURL()), faceUnloaded
			loaded := callback(call.Arg(7))
			f.onLoad = func(fo *font.Font) { loaded(handle(fo)) }
		}
		wf.gen++
		return js.Undefined
	})
	// fontRemove(face) / fontRemove(): takes a FontFace (all of them) out.
	def("fontRemove", func(call *js.Call) js.Value {
		wf := c.webFontState()
		if obj, ok := asObj(call.Arg(0)); ok {
			if f := wf.byObj[obj]; f != nil {
				delete(wf.byObj, obj)
				wf.added = slices.DeleteFunc(wf.added, func(x *webFace) bool { return x == f })
			}
		} else {
			wf.byObj, wf.added = map[*js.Object]*webFace{}, nil
		}
		wf.gen++
		return js.Undefined
	})
	// fontsLoad(font, text, done): loads the faces text in font uses;
	// done([[family, loaded]...]) once they settled. false: no valid font.
	def("fontsLoad", func(call *js.Call) js.Value {
		fams, weight, style, ok := c.fontQuery(call.String(0))
		if !ok {
			return js.False
		}
		done := callback(call.Arg(2))
		faces := c.facesFor(fams, weight, style, call.String(1))
		left := len(faces) + 1
		finish := func() {
			if left--; left > 0 {
				return
			}
			out := make([]js.Value, len(faces))
			for i, f := range faces {
				out[i] = c.array([]js.Value{js.Str(f.family), js.Bool(f.status == faceLoaded)}).Value()
			}
			done(c.array(out).Value())
		}
		for _, f := range faces {
			c.loadFace(f, finish)
		}
		c.fontTask(finish)
		return js.True
	})
	// fontsCheck(font, text): whether the faces text in font uses have
	// loaded; null: no valid font.
	def("fontsCheck", func(call *js.Call) js.Value {
		fams, weight, style, ok := c.fontQuery(call.String(0))
		if !ok {
			return js.Null
		}
		for _, f := range c.facesFor(fams, weight, style, call.String(1)) {
			if f.status != faceLoaded {
				return js.False
			}
		}
		return js.True
	})
	// fontsLoading(): whether a face is loading (FontFaceSet.status).
	def("fontsLoading", func(call *js.Call) js.Value { return js.Bool(c.webFontState().pending > 0) })
	// fontsIdle(done): done() once no face is loading.
	def("fontsIdle", func(call *js.Call) js.Value {
		done := callback(call.Arg(0))
		c.whenFontsIdle(func() { done() })
		return js.Undefined
	})
}
