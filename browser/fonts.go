package browser

// Web fonts (CSS Fonts 4 §4, CSS Font Loading 3): the faces a document
// declares with @font-face rules and the FontFace objects scripts add to
// document.fonts. A face downloads when text asks for it or
// document.fonts.load() does; until it has loaded, text set in it falls
// back to the families after it, as in Chrome. Scout reads TrueType,
// OpenType, their collections, WOFF and WOFF2 fonts (layout/font), and
// instances variable ones at the weight and width text asks for.
//
// A canvas's text loads its faces at once. Element text resolves its
// font-family list to a composite font (font.NewComposite, webFont): the
// faces font matching picks (§5.2), one part per unicode-range, then the
// embedded font the list maps to; a face lacking the weight or slant asked
// for is emboldened or slanted when painted. Layout asks for a face the
// first time it sets a character of its ranges. With Options.LoadFonts the
// face downloads then, as in Chrome, and the document's load event waits
// for it; otherwise faces download when something paints the page
// (screenshots, the compositor and the renderer), like images. When faces
// load or change, the layout styles are made anew and the document is laid
// out again (fontsRefresh).
//
// As in Chrome, @font-face rules in shadow roots are ignored. local()
// sources match the fonts the embedded faces stand in for (Arial, Times
// New Roman, Courier New), as if installed, and with Options.SystemFonts
// the computer's, which font-family lists find too (systemFace).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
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
	overrides    *font.Overrides
	adjusted     map[*font.Font]*font.Font // by instance of a face with metric overrides
	family       string                    // case-folded
	wmin, wmax   int                       // the font-weight range it covers
	weightAuto   bool                      // no font-weight: a variable font's own range
	optional     bool                      // font-display:optional
	keepFallback bool                      // text already painted while this optional face was loading
	stretch      [2]float64
	style        int
	ranges       [][2]rune // unicode-range; nil: every character
	srcs         []fontSrc
	referrer     string // the style sheet's URL, or the document's
	status       faceStatus
	font         *font.Font
	waiters      []func()
	wanted       bool     // queued in webFonts.wanted (under wantMu)
	rule         *cssRule // an @font-face rule's
	version      int      // of the rule's declarations, as read
	// obj is the FontFace of a face added to document.fonts, and of a
	// rule's once document.fonts listed it (faceObject). It follows the
	// face's loading (webFonts.watch).
	obj *js.Object
}

// fontSrc is one source of a face's src list.
type fontSrc struct {
	url    *url.URL // nil for local()
	local  string   // the name local() gives
	format string   // the format() hint, lower case ("" without one)
}

type localFace struct {
	class  font.Class
	weight int
	italic bool
}

// localFaces are the local() names the embedded faces answer to: the
// full and PostScript names of the fonts they stand in for.
var localFaces = map[string]localFace{
	"arial": {font.Sans, 400, false}, "arial bold": {font.Sans, 700, false}, "arial italic": {font.Sans, 400, true},
	"arial bold italic": {font.Sans, 700, true}, "arialmt": {font.Sans, 400, false}, "arial-boldmt": {font.Sans, 700, false},
	"arial-italicmt": {font.Sans, 400, true}, "arial-bolditalicmt": {font.Sans, 700, true},
	"helvetica": {font.Sans, 400, false}, "helvetica bold": {font.Sans, 700, false}, "liberation sans": {font.Sans, 400, false},
	"liberationsans": {font.Sans, 400, false}, "liberation sans bold": {font.Sans, 700, false}, "arimo": {font.Sans, 400, false},
	"times new roman": {font.Serif, 400, false}, "times new roman bold": {font.Serif, 700, false},
	"times new roman italic": {font.Serif, 400, true}, "timesnewromanpsmt": {font.Serif, 400, false},
	"timesnewromanps-boldmt": {font.Serif, 700, false}, "times": {font.Serif, 400, false},
	"liberation serif": {font.Serif, 400, false}, "tinos": {font.Serif, 400, false},
	"courier new": {font.Mono, 400, false}, "courier new bold": {font.Mono, 700, false}, "couriernewpsmt": {font.Mono, 400, false},
	"courier": {font.Mono, 400, false}, "liberation mono": {font.Mono, 400, false}, "cousine": {font.Mono, 400, false},
}

// webFonts is a document's faces and downloads.
type webFonts struct {
	system     bool                    // text takes the computer's fonts (Context.systemFonts)
	sys        map[sysFontKey]*sysFont // systemFace's
	sysOptical map[string]bool         // systemSized's
	cssKey     [2]int                  // the style sheet and mutation versions css was read at
	css        []*webFace
	byRule     map[*cssRule]*webFace
	added      []*webFace
	// from cssom.js, once document.fonts was used: makeFace makes the
	// FontFace of a rule; watch(face, status, font) hears of its loading
	makeFace, watch func(...js.Value) js.Value
	byObj           js.ObjectMap[*webFace]
	loads           map[string]*fontLoad // downloads by URL, shared by faces
	preloads        int                  // font hints still waiting for their download
	pending         int                  // faces loading
	idle            []func()             // waiting for no face to be loading
	afterLoad       func()               // check FontFaceSet readiness again when the document loads
	// gen changes when a face loads or the faces change, for the fonts
	// resolved from them (canvas_text.go, webFont)
	gen int

	// element text: the composite fonts resolved (webFont), by what they
	// resolve and by font. A composite outlives the gen it was made at
	// while the faces it holds do, so that text whose faces did not change
	// keeps its font, and its layout (lyStyler.refont).
	comps map[fontCompKey]*compEntry
	keyOf map[*font.Font]fontCompKey
	// the families with a font that has an axis for the optical size
	// (opticalSizes)
	optical map[string]bool
	// the faces layout or painting asked for, from their goroutines
	// (wantFace)
	wantMu sync.Mutex
	wanted []*webFace
	posted bool // a task starting them is queued
}

// fontLoad is the download of a font file.
type fontLoad struct {
	policies int
	done     bool
	ok       bool // downloaded and allowed, even if the font parser rejected it
	font     *font.Font
	waiters  []func(*fontLoad)
}

func (c *Context) webFontState() *webFonts {
	if c.webfonts == nil {
		c.webfonts = &webFonts{byRule: map[*cssRule]*webFace{}, loads: map[string]*fontLoad{}, system: c.systemFonts()}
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
	c.updateWebFaces(wf, c.cssScopeFor(c.doc).fontFaces)
	return wf
}

func (c *Context) updateWebFaces(wf *webFonts, rules []*cssRule) {
	wf.cssKey = [2]int{c.css.version, c.mutationVersion}
	// Most DOM mutations leave the rules and their descriptors alone.
	if len(rules) == len(wf.css) && wf.css != nil && slices.EqualFunc(rules, wf.css, func(r *cssRule, f *webFace) bool {
		return r == f.rule && r.decls != nil && r.decls.version == f.version
	}) {
		return
	}
	css := make([]*webFace, 0, len(rules))
	byRule := make(map[*cssRule]*webFace, len(rules))
	for _, r := range rules {
		f := wf.byRule[r]
		if f == nil || r.decls != nil && r.decls.version != f.version {
			if f = c.parseFontFaceRule(r); f == nil {
				continue
			}
		}
		css = append(css, f)
		byRule[r] = f
	}
	if !slices.Equal(css, wf.css) {
		c.fontsMoved()
	}
	wf.css, wf.byRule = css, byRule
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
	f := &webFace{family: strings.ToLower(fams[0]), stretch: [2]float64{100, 100}, rule: r, version: r.decls.version}
	var base *url.URL
	if r.sheet != nil {
		base = r.sheet.baseURL()
		if r.sheet.hasHref {
			f.referrer = r.sheet.href
		}
	}
	if base == nil {
		base = c.baseURL()
	}
	f.srcs = parseFontSrc(r.decls.get("src"), base)
	if len(f.srcs) == 0 {
		return nil
	}
	w := strings.TrimSpace(r.decls.get("font-weight"))
	f.wmin, f.wmax = parseFaceWeight(w)
	f.weightAuto = w == "" || strings.EqualFold(w, "auto")
	if v := strings.TrimSpace(r.decls.get("font-stretch")); v != "" && !strings.EqualFold(v, "auto") {
		if st, ok := parseFontRange(v, fontStretchValue); ok {
			f.stretch = st
		}
	}
	f.style = parseFaceStyle(r.decls.get("font-style"))
	f.optional = strings.EqualFold(strings.TrimSpace(r.decls.get("font-display")), "optional")
	f.overrides = fontOverrides(r.decls.get("size-adjust"), r.decls.get("ascent-override"),
		r.decls.get("descent-override"), r.decls.get("line-gap-override"))
	if v := r.decls.get("unicode-range"); v != "" {
		f.ranges, _ = parseUnicodeRange(v)
	}
	return f
}

// fontOverrides parses the four percentage descriptors of a CSS or
// script-created face. Zero is a valid override, distinct from normal.
func fontOverrides(size, ascent, descent, gap string) *font.Overrides {
	percent := func(s string, fallback float64) float64 {
		if v, ok := strings.CutSuffix(strings.TrimSpace(s), "%"); ok {
			if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 && !math.IsInf(n, 0) {
				return n / 100
			}
		}
		return fallback
	}
	o := font.Overrides{Size: percent(size, 1), Ascent: percent(ascent, -1), Descent: percent(descent, -1), LineGap: percent(gap, -1)}
	if o.Size == 1 && o.Ascent < 0 && o.Descent < 0 && o.LineGap < 0 {
		return nil
	}
	return &o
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
			name := ""
			if fams := lyFamilies(cssSerializeValues(cssTrimWS(head.children))); len(fams) == 1 {
				name = fams[0]
			}
			out = append(out, fontSrc{local: name})
			continue
		}
		if s.url == nil {
			continue
		}
		techOK := true
		for _, m := range part[1:] {
			switch {
			case m.fn && strings.EqualFold(m.tok.value, "format"):
				if args := cssTrimWS(m.children); len(args) == 1 {
					s.format = strings.ToLower(args[0].tok.value)
				}
			case m.fn && strings.EqualFold(m.tok.value, "tech"):
				// every technology listed must be one scout has
				for _, a := range cssSplitCommas(m.children) {
					a = cssTrimWS(a)
					if len(a) != 1 || !a[0].isToken(tkIdent) {
						techOK = false
						continue
					}
					if !fontTechs[strings.ToLower(a[0].tok.value)] {
						techOK = false
					}
				}
			}
		}
		if techOK {
			out = append(out, s)
		}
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

// fontFormats are the names of the formats scout reads.
var fontFormats = map[string]bool{"woff": true, "woff2": true, "truetype": true, "opentype": true, "collection": true}

// fontFormatOK reports whether a format() hint, "" for none, names a format
// scout reads.
func fontFormatOK(f string) bool {
	f, variable := strings.CutSuffix(f, "-variations")
	return f == "" && !variable || fontFormats[f] && !(variable && f == "collection")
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
	return wf.match(family, weight, style, 100)
}

// match is matchFaces for a font-stretch too, which picks first: the
// faces of the stretch nearest to it.
func (wf *webFonts) match(family string, weight, style int, stretch float64) []*webFace {
	family = strings.ToLower(family)
	var fam []*webFace
	for _, list := range [][]*webFace{wf.css, wf.added} {
		for _, f := range list {
			if f.family == family {
				fam = append(fam, f)
			}
		}
	}
	return matchFaces(fam, weight, style, stretch)
}

// matchFaces picks the faces of a family for match. It changes fam.
func matchFaces(fam []*webFace, weight, style int, stretch float64) []*webFace {
	if len(fam) == 0 {
		return nil
	}
	nearest := math.Inf(1)
	for _, f := range fam {
		nearest = min(nearest, stretchDistance(f.stretch, stretch))
	}
	fam = slices.DeleteFunc(fam, func(f *webFace) bool { return stretchDistance(f.stretch, stretch) != nearest })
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
	// A CSS rule may have appeared after the page first read document.fonts.
	// Connect its FontFace before announcing the change to loading.
	if wf := c.webFontState(); wf.watch != nil {
		c.faceObject(f)
	}
	f.status = faceLoading
	c.webfonts.pending++
	c.faceMoved(f, "loading")
	c.loadFaceSrc(f, 0)
}

// faceMoved tells f's FontFace what became of its loading.
func (c *Context) faceMoved(f *webFace, status string) {
	if wf := c.webfonts; f.obj != nil && wf.watch != nil {
		wf.watch(f.obj.Value(), js.Str(status), c.fontHandle(f.font))
	}
}

// fontHandle wraps a parsed font for cssom.js; null for nil.
func (c *Context) fontHandle(f *font.Font) js.Value {
	if f == nil {
		return js.Null
	}
	return c.realm().NewInstance(fontHandleClass, f).Value()
}

func (c *Context) loadFaceSrc(f *webFace, i int) {
	for ; i < len(f.srcs); i++ {
		s := f.srcs[i]
		if s.url == nil {
			// local(): the fonts the embedded faces stand in for (Arial,
			// Times New Roman, Courier New), as if installed
			if c.systemFonts() {
				if in := font.InstalledNamed(s.local); in != nil {
					if fo := in.Font(); fo != nil {
						c.fontTask(func() { c.faceSettled(f, fo) })
						return
					}
				}
			}
			if l, ok := localFaces[strings.ToLower(s.local)]; ok {
				fo, _ := font.Face(l.class, l.weight, l.italic)
				c.fontTask(func() { c.faceSettled(f, fo) })
				return
			}
			continue
		}
		if !fontFormatOK(s.format) {
			continue
		}
		// Layout may ask for a CSS face for the first time after its
		// preload has finished. Make it available for this frame.
		if f.rule != nil {
			if ld := c.fontLoadFor(s.url.String()); ld != nil && ld.font != nil {
				c.faceSettled(f, ld.font)
				return
			}
		}
		next := i + 1
		ref := f.referrer
		if ref == "" {
			ref = c.url.String()
		}
		// A hint alone never delays window.load. When a face uses the
		// download it waits even if the preload started it earlier.
		delayed := c.page != nil && c.page.b.opts.LoadFonts && c.delayLoad()
		c.fontDownload(s.url, ref, func(ld *fontLoad) {
			if delayed {
				defer c.undelayLoad()
			}
			if ld.font == nil {
				c.loadFaceSrc(f, next)
				return
			}
			c.faceSettled(f, ld.font)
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
		wf.opticalSizes(f)
	}
	c.fontsMoved()
	if fo != nil {
		c.faceMoved(f, "loaded")
	} else {
		c.faceMoved(f, "error")
	}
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

// A new content security policy can change whether a font is allowed.
func (c *Context) fontLoadFor(key string) *fontLoad {
	ld := c.webfonts.loads[key]
	if ld != nil && ld.policies == len(c.cspList()) {
		return ld
	}
	return nil
}

// fontDownload fetches and parses a font file once per document, shared
// between anonymous CORS preloads and @font-face. If supplied, then runs
// in a task once the download has settled.
func (c *Context) fontDownload(u *url.URL, referrer string, then func(*fontLoad)) {
	wf := c.webFontState()
	key := u.String()
	ld := c.fontLoadFor(key)
	if ld != nil {
		if then != nil {
			if ld.done {
				c.fontTask(func() { then(ld) })
			} else {
				ld.waiters = append(ld.waiters, then)
			}
		}
		return
	}
	ld = &fontLoad{policies: len(c.cspList())}
	if then != nil {
		ld.waiters = append(ld.waiters, then)
	}
	wf.loads[key] = ld
	settle := func(fo *font.Font, ok bool) {
		ld.done, ld.font, ld.ok = true, fo, ok
		ws := ld.waiters
		ld.waiters = nil
		for _, w := range ws {
			w(ld)
		}
	}
	p := c.page
	if p == nil {
		c.fontTask(func() { settle(nil, false) })
		return
	}
	// An empty referrer on a link can be an explicit no-referrer.
	req := resourceRequest{url: u, typ: "Font", loaderID: c.loaderID, referrer: referrer, dest: "font",
		mode: "cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"*/*"}}, client: c}
	// A CORS approval belongs to the origin that requested the font.
	origin := c.origin()
	cacheKey := origin + "\x00" + fontCacheKey(u)
	allowAll := p.b.corsDisabled()
	if allowAll {
		cacheKey = "\x00" + cacheKey
	}
	c.corsRequest(&req, "anonymous")
	c.bindBlob(&req)
	if fo := p.b.fonts.get(cacheKey); fo != nil {
		// (another page's: this one may not be allowed to have it)
		if _, err := p.admit(&req, u, false); err != nil {
			fo = nil
		}
		c.fontTask(func() { settle(fo, fo != nil) })
		return
	}
	c.noteFetched(key)
	ctx, cancel := context.WithTimeout(c.resourceContext(), p.resourceTimeout())
	requests := c.resourceStarted()
	go func() {
		var fo *font.Font
		var ok bool
		defer c.post(requests.finished)
		defer c.post(func() {
			if !c.disposed {
				settle(fo, ok)
				c.microtaskCheckpoint()
			}
		})
		defer cancel()
		defer p.b.recoverLoad("font", nil)
		res, err := p.doRequest(ctx, req)
		if err != nil || res.status == 0 || res.status >= 400 || len(res.body) > maxFontBytes || !allowAll && !fontAllowed(origin, res) {
			return
		}
		ok = true
		if fo, err = font.Parse(res.body, ""); fo != nil {
			p.b.fonts.put(cacheKey, fo)
		} else if p.b.log != nil {
			p.b.log.Debug("font", "url", key, "err", err)
		}
	}()
}

// fontTask runs fn as a task of c's event loop.
func (c *Context) fontTask(fn func()) {
	if p := c.page; p != nil {
		c.post(func() {
			if !c.disposed {
				fn()
				c.microtaskCheckpoint()
			}
		})
		return
	}
	fn()
}

// ---------------------------------------------------------------------------
// Natives for FontFace and FontFaceSet (cssom.js)

// fontHandleClass wraps a parsed font for cssom.js.
var fontHandleClass = js.NewClass(js.ClassSpec{Name: "FontHandle", NoToStringTag: true})

// faceDescriptors are the descriptors of FontFace's attributes, in the
// order of cssom.js's FACE_DEFAULTS.
var faceDescriptors = []string{"ascent-override", "descent-override", "font-display", "font-feature-settings",
	"line-gap-override", "size-adjust", "font-stretch", "font-style", "unicode-range", "font-variant",
	"font-variation-settings", "font-weight"}

var faceStatusNames = [...]string{faceUnloaded: "unloaded", faceLoading: "loading", faceLoaded: "loaded", faceFailed: "error"}

// faceObject returns f's FontFace; a rule's is made when first asked for,
// nil before document.fonts was used.
func (c *Context) faceObject(f *webFace) *js.Object {
	wf := c.webfonts
	if f.obj != nil || f.rule == nil || wf.makeFace == nil {
		return f.obj
	}
	family := f.rule.decls.get("font-family")
	if v := cssParseComponents(family); len(v) == 1 && v[0].isToken(tkString) {
		family = v[0].tok.value
	}
	args := []js.Value{js.Str(family), js.Str(faceStatusNames[f.status])}
	for _, d := range faceDescriptors {
		v := f.rule.decls.get(d)
		if d == "unicode-range" && f.ranges != nil {
			v = serializeUnicodeRange(f.ranges)
		}
		args = append(args, js.Str(v))
	}
	if o, ok := asObj(wf.makeFace(args...)); ok {
		f.obj = o
		wf.byObj.Set(o, f)
	}
	return f.obj
}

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
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	handle := c.fontHandle
	callback := func(v js.Value) func(args ...js.Value) js.Value {
		fn, ok := asObj(v)
		if !ok || !fn.IsFunction() {
			return func(...js.Value) js.Value { return js.Undefined }
		}
		return func(args ...js.Value) js.Value {
			r, err := fn.Call(js.Undefined, args...)
			if err != nil {
				c.reportException(err)
			}
			return r
		}
	}
	// fontsWatch(make, watch): document.fonts is in use (webFonts.makeFace,
	// watch).
	def("fontsWatch", func(call *js.Call) js.Value {
		wf := c.webFontState()
		wf.makeFace, wf.watch = callback(call.Arg(0)), callback(call.Arg(1))
		return js.Undefined
	})
	// fontsCSS(): the FontFaces of the document's @font-face rules.
	def("fontsCSS", func(call *js.Call) js.Value {
		wf := c.webFaces()
		out := make([]js.Value, 0, len(wf.css))
		for _, f := range wf.css {
			if o := c.faceObject(f); o != nil {
				out = append(out, o.Value())
			}
		}
		return c.array(out).Value()
	})
	// fontLoadFace(face): loads the face of a rule's FontFace.
	def("fontLoadFace", func(call *js.Call) js.Value {
		if obj, ok := asObj(call.Arg(0)); ok {
			if f := c.webFontState().byObj.Get(obj); f != nil {
				c.loadFace(f, nil)
			}
		}
		return js.Undefined
	})
	// fontsTask(fn): runs fn in a task.
	def("fontsTask", func(call *js.Call) js.Value {
		fn := callback(call.Arg(0))
		c.fontTask(func() { fn() })
		return js.Undefined
	})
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
		f := &webFace{srcs: parseFontSrc(call.String(0), c.baseURL()), stretch: [2]float64{100, 100}}
		f.waiters = []func(){func() { done(handle(f.font)) }}
		f.status = faceLoading
		c.webFontState().pending++
		c.loadFaceSrc(f, 0)
		return js.Undefined
	})
	// fontAdd(face, family, weight, style, unicodeRange, handle, src, size, ascent, descent, gap, display): adds
	// (or updates) a FontFace of document.fonts. Without a handle the face
	// loads from src when text needs it.
	def("fontAdd", func(call *js.Call) js.Value {
		obj, ok := asObj(call.Arg(0))
		if !ok {
			return js.Undefined
		}
		wf := c.webFontState()
		f := wf.byObj.Get(obj)
		if f == nil {
			f = &webFace{stretch: [2]float64{100, 100}, obj: obj}
			wf.byObj.Set(obj, f)
			wf.added = append(wf.added, f)
		}
		f.family = strings.ToLower(strings.Trim(strings.TrimSpace(call.String(1)), `"'`))
		f.wmin, f.wmax = parseFaceWeight(call.String(2))
		f.style = parseFaceStyle(call.String(3))
		f.ranges, _ = parseUnicodeRange(call.String(4))
		f.overrides = fontOverrides(call.String(7), call.String(8), call.String(9), call.String(10))
		f.adjusted = nil
		f.optional = strings.EqualFold(strings.TrimSpace(call.String(11)), "optional")
		if fo := fontOfHandle(call.Arg(5)); fo != nil {
			f.font, f.status = fo, faceLoaded
			wf.opticalSizes(f)
		} else if f.status != faceLoading {
			f.srcs, f.status = parseFontSrc(call.String(6), c.baseURL()), faceUnloaded
		}
		c.fontsMoved()
		return js.Undefined
	})
	// fontRemove(face): takes a FontFace out.
	def("fontRemove", func(call *js.Call) js.Value {
		wf := c.webFontState()
		if obj, ok := asObj(call.Arg(0)); ok {
			if f := wf.byObj.Get(obj); f != nil {
				wf.byObj.Delete(obj)
				wf.added = slices.DeleteFunc(wf.added, func(x *webFace) bool { return x == f })
			}
		}
		c.fontsMoved()
		return js.Undefined
	})
	// fontsLoad(font, text, done): loads the faces text in font uses;
	// done(their FontFaces, whether all loaded) once they settled. false: no
	// valid font.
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
			out, all := make([]js.Value, 0, len(faces)), true
			for _, f := range faces {
				if o := c.faceObject(f); o != nil {
					out = append(out, o.Value())
				}
				all = all && f.status == faceLoaded
			}
			done(c.array(out).Value(), js.Bool(all))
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
	// fontsLayout(check): start the faces needed by layout, even without
	// LoadFonts. If the document is still loading, recheck once it finishes.
	def("fontsLayout", func(call *js.Call) js.Value {
		if c.doc == nil || c.page == nil {
			return js.Undefined
		}
		if wf := c.webFaces(); len(wf.css)+len(wf.added) > 0 {
			c.layoutTree()
			c.fontsStart()
		}
		if c.readyState != "complete" && !call.Arg(0).IsUndefined() {
			wf := c.webFontState()
			if wf.afterLoad == nil {
				check := callback(call.Arg(0))
				wf.afterLoad = func() { check() }
			}
			return js.True
		}
		return js.False
	})
}

// ---------------------------------------------------------------------------
// Element text (layout)

// fontsMoved notes that faces loaded or the document's faces changed:
// the fonts resolved from them follow (gen), and computed values in ex, ch
// or cap units against a web font are computed again.
func (c *Context) fontsMoved() {
	wf := c.webFontState()
	wf.gen++
	if st := c.css; st != nil && c.unitReads.font != 0 {
		st.fontUnits = true
	}
}

// fontsGen reads the document's faces before a layout and returns their
// version (webFonts.gen): the layout styles of a layout made at another
// take the fonts their families resolve to now (lyStyler.refont).
func (c *Context) fontsGen() int {
	if c.webfonts == nil && !c.systemFonts() && (c.css == nil || len(c.cssScopeFor(c.doc).fontFaces) == 0) {
		return 0 // no web fonts
	}
	return c.webFaces().gen
}

// refontFace returns the font a layout style's font-family list
// resolves to now (webFont).
func (c *Context) refontFace(ls *layout.Style, es *cssElemStyle) *font.Font {
	wf := c.webfonts
	if wf == nil {
		return nil
	}
	if ls.Face != nil {
		if k, ok := wf.keyOf[ls.Face]; ok {
			if e := wf.comps[k]; e != nil {
				if k.optical {
					k.axes.size = ls.FontSize
				}
				return c.resolveFont(k, e.families)
			}
		}
	}
	return c.styleFont(ls, es)
}

// styleFont returns the font of a layout style whose families, weight and
// size are set, that of the computed style es (webFont).
func (c *Context) styleFont(ls *layout.Style, es *cssElemStyle) *font.Font {
	get := func(p string) string { return c.cssGet(es, p) }
	adjust := parseSizeAdjustment(get("font-size-adjust"))
	if c.webfonts == nil && !c.systemFonts() && adjust.metric == "" {
		return nil
	}
	ff := fontFeaturesOf(get)
	ff.adjust = adjust
	if v := get("font-variant-alternates"); strings.Contains(v, "(") && c.css != nil {
		ff.values = c.cssScopeFor(c.doc).fontValues
		if ff.values != nil {
			ff.alternates, ff.settings = v, get("font-feature-settings")
		}
	}
	return c.webFont(ls.FontFamily, cssLocale(get("-webkit-locale")), ls.FontWeight, get("font-style"), get("font-stretch"), c.fontSynthesis(es),
		c.fontAxesOf(es, ls.FontSize), ff)
}

// compEntry is a composite font and what it was made of.
type compEntry struct {
	font     *font.Font // nil: no web font applies
	gen      int        // the faces' version it was resolved at
	sig      []partSig
	families []string
}

// partSig is what a part of a composite font is made of.
type partSig struct {
	face          *webFace // nil for the fallback
	sys           *sysFont // a font of the computer
	font          *font.Font
	bold, oblique bool
}

// maxFontComps bounds the composite fonts a document keeps.
const maxFontComps = 4096

type fontCompKey struct {
	families string
	han      string // preferred system fallback for Han characters
	weight   int
	style    string
	stretch  float64
	synth    string
	optical  bool // with optical sizing: axes has the size if it matters
	axes     fontAxes
	features fontFeatures
}

// webFont returns the composite font of a font-family list that names a
// web font family, nil when none applies. style and stretch are computed
// font-style and font-stretch values, synthesis font-synthesis.
func (c *Context) webFont(families []string, lang string, weight int, style, stretch, synthesis string, axes fontAxes, features fontFeatures) *font.Font {
	wf := c.webfonts
	if c.systemFonts() || features.adjust.metric != "" {
		c.webFontState()
	} else if wf == nil || len(wf.css) == 0 && len(wf.added) == 0 || len(families) == 0 {
		return nil
	}
	k := fontCompKey{families: strings.Join(families, "\x00"), weight: weight, style: style, synth: synthesis,
		optical: axes.size > 0, axes: axes, features: features}
	if c.systemFonts() {
		k.han = font.HanFallback(families, lang)
	}
	k.stretch, _ = fontStretchValue(strings.TrimSpace(stretch))
	if k.stretch == 0 {
		k.stretch = 100
	}
	return c.resolveFont(k, families)
}

// resolveFont returns the composite font of k, the key of families: the
// one made before while its faces hold.
func (c *Context) resolveFont(k fontCompKey, families []string) *font.Font {
	wf := c.webfonts
	if k.axes.size != 0 && !wf.sized(families) {
		k.axes.size = 0
	}
	old := wf.comps[k]
	if old != nil && old.gen == wf.gen {
		return old.font
	}
	weight, style, synthesis := k.weight, k.style, k.synth
	wantStyle := parseFaceStyle(style)
	synthBold, synthStyle := true, true
	if s := strings.ToLower(synthesis); s != "" {
		synthBold, synthStyle = strings.Contains(s, "weight"), strings.Contains(s, "style")
	}
	var parts []font.Part
	var sig []partSig
	ownCaps := false // (the first font's)
	features := k.features
	own := func(p *font.Part, family string) {
		if features == (fontFeatures{}) {
			return
		}
		if features.adjust.ratio < 0 && p.Font != nil {
			features.adjust.ratio = features.adjust.aspect(p.Font)
		}
		ff := features.forFamily(family)
		if dyn := p.Dynamic; dyn != nil {
			p.Dynamic = func(r rune) *font.Font {
				f, _ := ff.featured(dyn(r))
				return f
			}
		}
		f, caps := ff.featured(p.Font)
		if p.Font = f; len(parts) == 0 {
			ownCaps = caps
		}
	}
	var rest []string // the families without web fonts, for the fallback
	seen := map[string]bool{}
	known, loading := false, false
	system := c.systemFonts()
	want := sysFontKey{weight: weight, style: wantStyle, stretch: k.stretch, axes: k.axes}
	var first *sysFont // the first family the computer has
	for _, name := range families {
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		faces := wf.match(name, weight, wantStyle, k.stretch) // the last declared first
		if faces == nil {
			rest = append(rest, name)
			if system {
				if f := c.systemFace(name, want); f != nil {
					p := font.Part{Bold: synthBold && f.bold, Oblique: synthStyle && f.oblique}
					if first == nil {
						first, p.Font = f, f.font()
					} else {
						p.Dynamic = f.fontOf
					}
					own(&p, key)
					parts = append(parts, p)
					sig = append(sig, partSig{sys: f, font: p.Font, bold: p.Bold, oblique: p.Oblique})
				} else if p, ok := font.EmojiPart(name, false); ok {
					parts = append(parts, p)
					sig = append(sig, partSig{font: p.Font})
				}
				continue
			}
			if _, ok := font.Known(name); ok {
				known = true // the embedded fallback stands for it and the rest
			} else if p, ok := font.EmojiPart(name, known); ok {
				// an installed emoji font ("Noto Color Emoji", emoji)
				parts = append(parts, p)
				sig = append(sig, partSig{font: p.Font})
			}
			continue
		}
		if known {
			continue
		}
		for _, f := range faces {
			if f.status == faceFailed {
				continue
			}
			if f.keepFallback && f.optional {
				loading = true
				continue
			}
			p := font.Part{Ranges: fontRanges(f.ranges)}
			if f.status == faceLoaded {
				p.Font = c.fontInstance(f, float64(weight), k.stretch, k.axes)
			} else {
				p.Load = c.wantFace(f)
				loading = true
			}
			own(&p, key)
			p.Bold = synthBold && weight >= 600 && !fontReaches(f, 600)
			p.Oblique = synthStyle && wantStyle != styleNormal && f.style == styleNormal && (f.font == nil || !f.font.Italic())
			parts = append(parts, p)
			sig = append(sig, partSig{face: f, font: p.Font, bold: p.Bold, oblique: p.Oblique})
		}
	}
	var comp *font.Font
	if system {
		if k.han != "" && !seen[k.han] {
			if f := c.systemFace(k.han, want); f != nil {
				// Only after the requested families and the standard font.
				p := font.Part{Dynamic: f.fontOf, After: true, Ranges: hanRanges,
					Bold: synthBold && f.bold, Oblique: synthStyle && f.oblique}
				parts = append(parts, p)
				sig = append(sig, partSig{sys: f, bold: p.Bold, oblique: p.Oblique})
			}
		}
		std := c.systemFace("", want) // (the standard font, for what the others lack)
		fb, _ := features.featured(std.font())
		sig = append(sig, partSig{sys: std, font: fb, oblique: std.oblique})
		if old != nil && old.font != nil && slices.Equal(old.sig, sig) {
			old.gen = wf.gen
			return old.font
		}
		comp = font.NewComposite(parts, fb, std.oblique)
	} else if len(parts) > 0 || loading || features.adjust.metric != "" {
		// Until a web font loads, Chrome sets its text in the families
		// after it ("Roboto, 'Courier New'": Courier New; no other family:
		// the default serif), and scout does too. Without LoadFonts the fonts
		// load only when something paints: the embedded font of a name
		// font.Lookup knows (Roboto: sans-serif), else sans-serif, stands in
		// for them better meanwhile.
		fams := rest
		if loading && (c.page == nil || !c.page.b.opts.LoadFonts) {
			fams = append(slices.Clone(families), "sans-serif")
		}
		fb, obl := font.Lookup(fams, weight, wantStyle != styleNormal)
		fb = features.adjust.apply(fb)
		sig = append(sig, partSig{font: fb, oblique: obl})
		if old != nil && old.font != nil && slices.Equal(old.sig, sig) {
			old.gen = wf.gen
			return old.font
		}
		comp = font.NewComposite(parts, fb, obl)
	}
	if wf.comps == nil || len(wf.comps) >= maxFontComps {
		wf.comps, wf.keyOf = map[fontCompKey]*compEntry{}, map[*font.Font]fontCompKey{}
	}
	wf.comps[k] = &compEntry{font: comp, gen: wf.gen, sig: sig, families: families}
	if comp != nil {
		if ownCaps {
			comp.SetOwnCaps()
		}
		wf.keyOf[comp] = k
	}
	return comp
}

// Han ideographs, radicals and their punctuation. Other scripts keep
// their own fallback even when the preferred face also covers them.
var hanRanges = []font.Range{
	{Lo: 0x2e80, Hi: 0x303f}, {Lo: 0x3400, Hi: 0x4dbf}, {Lo: 0x4e00, Hi: 0x9fff},
	{Lo: 0xf900, Hi: 0xfaff}, {Lo: 0xff01, Hi: 0xff60}, {Lo: 0x20000, Hi: 0x323af},
}

// sysFontKey is a family and the text it is to set.
type sysFontKey struct {
	family        string
	weight, style int
	stretch       float64
	axes          fontAxes
}

// sysFont is the face of the computer's fonts that sets a sysFontKey.
type sysFont struct {
	font          func() *font.Font // loads it
	has           func(r rune) bool // whether it has r, without loading it; nil: load it
	bold, oblique bool              // synthesized
}

// fontOf returns the face if it has r (font.Part.Dynamic).
func (s *sysFont) fontOf(r rune) *font.Font {
	if s.has != nil && !s.has(r) {
		return nil
	}
	return s.font()
}

// systemFonts reports whether text takes the computer's fonts
// (Options.SystemFonts).
func (c *Context) systemFonts() bool { return c.page != nil && c.page.b.opts.SystemFonts }

// systemFace returns the installed font that text in a family is set in,
// nil if the computer does not have the family; k says how the text is. ""
// is the standard font, which there always is. The embedded fonts stand in
// for those they have the metrics of.
func (c *Context) systemFace(family string, k sysFontKey) *sysFont {
	k.family = strings.ToLower(family)
	wf := c.webFontState()
	if s, ok := wf.sys[k]; ok {
		return s
	}
	if wf.sys == nil {
		wf.sys = map[sysFontKey]*sysFont{}
	}
	s := findSystemFace(k)
	wf.sys[k] = s
	return s
}

func findSystemFace(k sysFontKey) *sysFont {
	k.axes.size = math.Round(k.axes.size) // (few instances of a font for its optical sizes)
	names, generic := font.GenericFamilies(k.family)
	if !generic {
		names = []string{k.family}
	}
	if len(names) > 0 {
		if a := font.FamilyAlias(names[len(names)-1]); a != "" {
			names = append(slices.Clone(names), a)
		}
	}
	for _, name := range names {
		var fam []*webFace
		of := map[*webFace]*font.InstalledFace{}
		for _, in := range font.Installed(name) {
			w := &webFace{wmin: in.Weight[0], wmax: in.Weight[1], stretch: in.Stretch}
			if in.Italic {
				w.style = styleItalic
			}
			fam, of[w] = append(fam, w), in
		}
		for _, w := range matchFaces(fam, k.weight, k.style, k.stretch) {
			in := of[w]
			if in.Font() == nil {
				continue // (scout cannot read it)
			}
			return &sysFont{
				font: sync.OnceValue(func() *font.Font {
					w.font = in.Font()
					return instanceOf(w, float64(k.weight), k.stretch, k.axes)
				}),
				has:     in.Has,
				bold:    k.weight > w.wmax+200, // (as Chrome decides it)
				oblique: k.style != styleNormal && w.style == styleNormal,
			}
		}
		class, ok := font.Embedded(name)
		if generic && name == names[len(names)-1] {
			class, ok = font.ClassOf([]string{k.family}), true
		}
		if ok {
			f, oblique := font.Face(class, k.weight, k.style != styleNormal)
			return &sysFont{font: func() *font.Font { return f }, oblique: oblique}
		}
	}
	return nil
}

func fontRanges(rs [][2]rune) []font.Range {
	if rs == nil {
		return nil
	}
	out := make([]font.Range, len(rs))
	for i, r := range rs {
		out[i] = font.Range{Lo: r[0], Hi: r[1]}
	}
	return out
}

// fontReaches reports whether face f sets text at weight w or bolder: its
// weight range, or its font's weight axis or weight when the rule left the
// weight to the font.
func fontReaches(f *webFace, w int) bool {
	if f.weightAuto && f.font != nil {
		for _, a := range f.font.Axes() {
			if a.Tag == "wght" {
				return a.Max >= float64(w)
			}
		}
		return f.font.Bold()
	}
	return f.wmax >= w
}

// fontInstance returns the font of a loaded face for a weight and width:
// a variable font instanced at them, clamped to the face's ranges (its
// font's axes when the rule left the weight to the font), the optical size
// at the text's size, and the axes that font-variation-settings sets at
// these values.
func (c *Context) fontInstance(f *webFace, weight, stretch float64, set fontAxes) *font.Font {
	if f.overrides == nil {
		return instanceOf(f, weight, stretch, set)
	}
	set.size *= f.overrides.Size
	base := instanceOf(f, weight, stretch, set)
	if a := f.adjusted[base]; a != nil {
		return a
	}
	if f.adjusted == nil || len(f.adjusted) >= maxFontComps {
		f.adjusted = make(map[*font.Font]*font.Font)
	}
	a := base.Adjusted(*f.overrides)
	f.adjusted[base] = a
	return a
}

func instanceOf(f *webFace, weight, stretch float64, set fontAxes) *font.Font {
	axes := f.font.Axes()
	if len(axes) == 0 {
		return f.font
	}
	coords := map[string]float64{}
	for _, a := range axes {
		switch a.Tag {
		case "wght":
			lo, hi := float64(f.wmin), float64(f.wmax)
			if f.weightAuto {
				lo, hi = a.Min, a.Max
			}
			coords["wght"] = min(max(weight, lo), hi)
		case "wdth":
			coords["wdth"] = min(max(stretch, f.stretch[0]), f.stretch[1])
		case "opsz":
			if set.size > 0 {
				coords["opsz"] = set.size
			}
		}
	}
	maps.Copy(coords, fontVariations(set.values))
	return f.font.Instance(coords)
}

// wantFace returns the function a composite font calls, from layout or a
// painting goroutine, to ask for face f: it queues the face, and with
// Options.LoadFonts a task that starts loading it.
func (c *Context) wantFace(f *webFace) func() {
	wf, p := c.webfonts, c.page
	eager := p != nil && p.b.opts.LoadFonts
	return func() {
		wf.wantMu.Lock()
		if f.wanted {
			wf.wantMu.Unlock()
			return
		}
		f.wanted = true
		wf.wanted = append(wf.wanted, f)
		post := eager && !wf.posted
		if post {
			wf.posted = true
		}
		wf.wantMu.Unlock()
		if post {
			c.post(func() {
				if !c.disposed {
					c.fontsStart()
				}
			})
		}
	}
}

// fontsStart starts loading the faces layout or painting asked for.
func (c *Context) fontsStart() {
	wf := c.webfonts
	if wf == nil {
		return
	}
	wf.wantMu.Lock()
	wanted := wf.wanted
	wf.wanted, wf.posted = nil, false
	for _, f := range wanted {
		f.wanted = false
	}
	wf.wantMu.Unlock()
	for _, f := range wanted {
		if f.status == faceUnloaded {
			c.loadFace(f, nil)
		}
	}
}

// fontsAfterLayout starts loading the faces a layout asked for, with
// LoadFonts: before the load event, which waits for them.
func (c *Context) fontsAfterLayout() {
	wf := c.webfonts
	if wf == nil || c.page == nil || !c.page.b.opts.LoadFonts {
		return
	}
	wf.wantMu.Lock()
	n := len(wf.wanted)
	wf.wantMu.Unlock()
	if n > 0 {
		c.fontsStart()
	}
}

// keepOptionalFallbacks remembers optional faces whose text was painted
// with a fallback. A later download still fulfills FontFace.loaded, but
// cannot move that text. Measuring a box or preloading a face alone does
// not count as painting.
func (c *Context) keepOptionalFallbacks() {
	wf := c.webfonts
	if wf == nil || wf.pending == 0 || c.layoutCache == nil {
		return
	}
	pending := func(f *webFace) bool {
		return f != nil && f.optional && !f.keepFallback && f.status == faceLoading
	}
	if !slices.ContainsFunc(wf.css, pending) && !slices.ContainsFunc(wf.added, pending) {
		return
	}
	vw, vh := c.viewport()
	for _, it := range c.layoutCache.tree.DisplayList() {
		if it.Kind != layout.ItemText || it.Box.Style == nil {
			continue
		}
		k, ok := wf.keyOf[it.Box.Style.Face]
		if !ok {
			continue
		}
		e := wf.comps[k]
		if e == nil {
			continue
		}
		r := it.Xform.Rect(it.Rect())
		if it.Clipped {
			r = r.Intersect(it.Clip)
		}
		v := c.toViewport(it.Box, r)
		if r.Empty() || v.x >= vw || v.y >= vh || v.x+v.w <= 0 || v.y+v.h <= 0 {
			continue
		}
		for _, part := range e.sig {
			f := part.face
			if !pending(f) {
				continue
			}
			for _, ch := range it.Box.Frags[it.Frag].Text {
				if f.covers(ch) {
					f.keepFallback = true
					break
				}
			}
		}
	}
}

// fontsPending starts loading the faces c's document and its frames asked
// for, for painting, and returns a channel per document whose faces are
// loading, closed once none is.
func (c *Context) fontsPending() []<-chan struct{} {
	var out []<-chan struct{}
	var walk func(c *Context, depth int)
	walk = func(c *Context, depth int) {
		c.fontsStart()
		if wf := c.webfonts; wf != nil && wf.pending > 0 {
			ch := make(chan struct{})
			wf.idle = append(wf.idle, func() { close(ch) })
			out = append(out, ch)
		}
		if depth+1 >= maxPaintedFrameDepth {
			return
		}
		for _, f := range c.childFrames() {
			if f.ctx != nil && !f.ctx.disposed && c.lyBox(f.element) != nil {
				walk(f.ctx, depth+1)
			}
		}
	}
	walk(c, 0)
	return out
}

// waitFonts waits until the channels close or ctx is done.
func waitFonts(ctx context.Context, waits []<-chan struct{}) {
	for _, w := range waits {
		select {
		case <-w:
		case <-ctx.Done():
			return
		}
	}
}

var stretchKeywords = map[string]float64{
	"ultra-condensed": 50, "extra-condensed": 62.5, "condensed": 75, "semi-condensed": 87.5, "normal": 100,
	"semi-expanded": 112.5, "expanded": 125, "extra-expanded": 150, "ultra-expanded": 200,
}

func fontStretchValue(v string) (float64, bool) {
	if s, ok := stretchKeywords[strings.ToLower(v)]; ok {
		return s, true
	}
	if p, ok := strings.CutSuffix(v, "%"); ok {
		s, err := strconv.ParseFloat(p, 64)
		return s, err == nil && s >= 0
	}
	return 0, false
}

// parseFontRange reads a descriptor of one value or two (a range).
func parseFontRange(v string, value func(string) (float64, bool)) ([2]float64, bool) {
	fields := strings.Fields(v)
	if len(fields) == 0 || len(fields) > 2 {
		return [2]float64{}, false
	}
	a, ok := value(fields[0])
	if !ok {
		return [2]float64{}, false
	}
	b := a
	if len(fields) == 2 {
		if b, ok = value(fields[1]); !ok {
			return [2]float64{}, false
		}
	}
	return [2]float64{min(a, b), max(a, b)}, true
}

// stretchDistance orders stretch ranges for a desired width (§5.2): ranges
// that hold it, then narrower ones (wider for widths over 100%), nearest
// first, then the others.
func stretchDistance(r [2]float64, want float64) float64 {
	switch {
	case want >= r[0] && want <= r[1]:
		return 0
	case want <= 100 && r[1] < want, want > 100 && r[0] > want:
		return math.Min(math.Abs(want-r[1]), math.Abs(r[0]-want))
	}
	return 1e4 + math.Min(math.Abs(want-r[1]), math.Abs(r[0]-want))
}

// fontAllowed reports whether a response passes the CORS check of a font
// request: one from another origin must allow the document's.
func fontAllowed(origin string, res *resourceResponse) bool {
	u := res.url
	if u == nil || u.Scheme != "http" && u.Scheme != "https" {
		return true
	}
	if urlOrigin(u) == origin {
		return true
	}
	a := strings.TrimSpace(res.headers.Get("Access-Control-Allow-Origin"))
	return a == "*" || a == origin
}

// fontCacheKey keys a font file in the browser's cache (a data: URL by
// its hash).
func fontCacheKey(u *url.URL) string {
	s := u.String()
	if len(s) > 512 {
		h := sha256.Sum256([]byte(s))
		return "sha256:" + hex.EncodeToString(h[:])
	}
	return s
}

// maxCachedFonts bounds the fonts a browser keeps between documents.
const maxCachedFonts = 64

// fontCache keeps the fonts the browser's pages loaded, by URL.
type fontCache struct {
	mu    sync.Mutex
	m     map[string]*font.Font
	order []string
}

func (fc *fontCache) get(k string) *font.Font {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.m[k]
}

func (fc *fontCache) put(k string, f *font.Font) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if fc.m == nil {
		fc.m = map[string]*font.Font{}
	}
	if _, ok := fc.m[k]; ok {
		return
	}
	if len(fc.order) >= maxCachedFonts {
		delete(fc.m, fc.order[0])
		fc.order = fc.order[1:]
	}
	fc.m[k] = f
	fc.order = append(fc.order, k)
}
