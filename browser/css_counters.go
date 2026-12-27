package browser

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Generated content that depends on what comes before it in the document:
// counters (CSS Lists 3 §4) and quotes (CSS Content 3 §3). Their texts are
// computed ahead of a layout, in one walk of the flat tree, from the first
// time a pseudo-element shows one.

// lyGenerated is the generated content of a document that counts.
type lyGenerated struct {
	used   bool // a pseudo-element has some
	missed bool // one was laid out without its texts: the layout is redone
	stale  bool // the texts are computed anew though nothing changed
	items  bool // one shows the list-item counter, which lists count with
	// the texts of the counters and quotes in the content of a
	// pseudo-element, in order
	texts map[cssStyleKey][]string
}

// again reports whether the last layout missed texts, to do it again.
func (g *lyGenerated) again() bool {
	if !g.missed {
		return false
	}
	g.missed, g.used, g.stale = false, true, true
	return true
}

// cssCounts reports whether a computed content value has counters or quotes.
func cssCounts(content string) bool {
	return strings.Contains(content, "counter") || strings.Contains(content, "-quote")
}

// cssCounterOp is one item of a counter-* property.
type cssCounterOp struct {
	name string
	n    int
}

func cssParseCounterOps(v string) []cssCounterOp {
	if v == "none" || v == "" {
		return nil
	}
	var out []cssCounterOp
	for _, x := range cssParseComponents(v) {
		switch {
		case x.isToken(tkIdent):
			out = append(out, cssCounterOp{name: x.tok.value})
		case x.isToken(tkNumber) && len(out) > 0:
			out[len(out)-1].n = int(x.tok.num)
		}
	}
	return out
}

// cssNormalizeCounterOps parses the value of a counter-* property.
func cssNormalizeCounterOps(name string, vals []cssValue) (string, bool) {
	if len(vals) == 1 && vals[0].isIdent("none") {
		return "none", true
	}
	def := "0"
	if name == "counter-increment" {
		def = "1"
	}
	var out []string
	named := false // the last part is a name without its number
	for i := range vals {
		v := &vals[i]
		switch {
		case v.isWS():
		case v.isToken(tkIdent):
			if v.isIdent("none") || v.isIdent("default") || cssIsWideKeyword(v.tok.value) {
				return "", false
			}
			if named {
				out = append(out, def)
			}
			out, named = append(out, cssEscapeIdent(v.tok.value)), true
		case named && v.isToken(tkNumber) && v.tok.isInt:
			out, named = append(out, cssNumberString(v.tok.num)), false
		case named && v.fn:
			cl, ok := cssParseCalc(v)
			if !ok || cl.kind() != "number" {
				return "", false
			}
			out, named = append(out, cl.String()), false
		default:
			return "", false
		}
	}
	if named {
		out = append(out, def)
	}
	return strings.Join(out, " "), len(out) > 0
}

// cssCounter is a counter an element made. Its scope is the element's
// following siblings and their descendants: in is their parent.
type cssCounter struct {
	in *html.Node
	n  int
}

// counterWalk computes the texts of a document.
type counterWalk struct {
	s        *lyStyler
	items    bool                    // lists count (lyGenerated.items)
	missed   bool                    // they didn't, though one shows their counter
	kids     []*html.Node            // the children of the elements the walk is in
	counters map[string][]cssCounter // the innermost last
	made     []cssCounterMade
	quotes   int
	texts    map[cssStyleKey][]string
}

type cssCounterMade struct {
	name string
	in   *html.Node
}

// lyGenerate computes the texts of generated content.
func (s *lyStyler) lyGenerate(root *html.Node) map[cssStyleKey][]string {
	g := &s.c.lyState().generated
	for {
		w := &counterWalk{s: s, items: g.items, counters: map[string][]cssCounter{}, texts: map[cssStyleKey][]string{}}
		w.element(root, nil)
		if !w.missed {
			return w.texts
		}
		g.items = true
		for n, e := range s.styles {
			if e.quiet {
				e.quiet = false
				s.styles[n] = e
			}
		}
	}
}

// reset makes a counter of the children of in, or sets the one a sibling made.
func (w *counterWalk) reset(in *html.Node, name string, n int) {
	l := w.counters[name]
	if len(l) > 0 && l[len(l)-1].in == in {
		l[len(l)-1].n = n
		return
	}
	w.counters[name] = append(l, cssCounter{in, n})
	w.made = append(w.made, cssCounterMade{name, in})
}

func (w *counterWalk) change(in *html.Node, name string, n int, add bool) {
	l := w.counters[name]
	if len(l) == 0 {
		w.reset(in, name, n)
		return
	}
	if add {
		n += l[len(l)-1].n
	}
	l[len(l)-1].n = n
}

// ops applies the counter properties of an element or pseudo-element whose
// siblings are the children of in. It reports whether it has some, and
// whether it increments or sets the list-item counter.
func (w *counterWalk) ops(es *cssElemStyle, in *html.Node) (counts, item bool) {
	if !slices.ContainsFunc(es.matched, func(m cssMatched) bool { return m.block.counts }) {
		return false, false
	}
	c := w.s.c
	for _, op := range cssParseCounterOps(c.cssGet(es, "counter-reset")) {
		w.reset(in, op.name, op.n)
	}
	for _, op := range cssParseCounterOps(c.cssGet(es, "counter-increment")) {
		w.change(in, op.name, op.n, true)
		item = item || op.name == "list-item"
	}
	for _, op := range cssParseCounterOps(c.cssGet(es, "counter-set")) {
		w.change(in, op.name, op.n, false)
		item = item || op.name == "list-item"
	}
	return true, item
}

// element walks an element with its subtree; parent is its parent in the
// flat tree. It reports whether they do nothing to counters and quotes and
// show none. The next walks then pass them by until something in them
// changes: most of a document does not count, and all of it was walked for
// each of its layouts.
func (w *counterWalk) element(n, parent *html.Node) (quiet bool) {
	s := w.s
	ls := s.Style(n)
	if ls == nil || ls.Display == layout.DisplayNone {
		return true
	}
	e := s.styles[n]
	if e.quiet {
		return true
	}
	if contain := ls.Contain != 0 || ls.ContentVisibility != layout.CVVisible; contain && cssContainsStyle(s.c, e.es, ls) {
		// counters and quotes in it don't change those after it
		counters, quotes, made := w.counters, w.quotes, w.made
		w.counters = make(map[string][]cssCounter, len(counters))
		for k, l := range counters {
			w.counters[k] = slices.Clone(l)
		}
		w.made = slices.Clip(made)
		defer func() { w.counters, w.quotes, w.made = counters, quotes, made }()
	}
	// (an element may come to skip its contents without a change)
	quiet = ls.ContentVisibility != layout.CVAuto
	if w.items && isTag(n, "ol", "ul", "menu") {
		w.reset(parent, "list-item", listStart(n))
		quiet = false
	}
	item := false
	if ls.Display != layout.DisplayContents { // (which makes no box, which counts)
		var counts bool
		counts, item = w.ops(e.es, parent)
		quiet = quiet && !counts
	}
	if w.items && ls.Display == layout.DisplayListItem && !item && isTag(n, "li") {
		quiet = false
		by := 1
		if parent != nil && isTag(parent, "ol") && hasAttr(parent, "reversed") {
			by = -1
		}
		if v, err := strconv.Atoi(strings.TrimSpace(attr(n, "value"))); err == nil {
			// (the item's number, which the next ones don't follow)
			w.change(parent, "list-item", 0, true)
			l := w.counters["list-item"]
			i := len(l) - 1
			was := l[i].n
			l[i].n = v
			defer func() { l[i].n = was }()
		} else {
			w.change(parent, "list-item", by, true)
		}
	}
	made := len(w.made)
	if ls.Display == layout.DisplayListItem {
		quiet = w.pseudo(n, "marker") && quiet
	}
	quiet = w.pseudo(n, "before") && quiet
	if w.enters(n, ls) {
		first := len(w.kids)
		w.kids = s.Children(n, w.kids)
		for _, ch := range w.kids[first:] {
			if ch.Type == html.ElementNode {
				quiet = w.element(ch, n) && quiet
			}
		}
		w.kids = w.kids[:first]
	}
	quiet = w.pseudo(n, "after") && quiet
	// the counters made below n end with it
	for _, m := range w.made[min(made, len(w.made)):] {
		if l := w.counters[m.name]; m.in == n && len(l) > 0 {
			w.counters[m.name] = l[:len(l)-1]
		}
	}
	w.made = w.made[:made]
	if quiet {
		e.quiet = true
		s.styles[n] = e
	}
	return quiet
}

// enters reports whether the children of n have boxes.
func (w *counterWalk) enters(n *html.Node, ls *layout.Style) bool {
	if n.Namespace != "" || isTag(n, "select", "video", "audio", "canvas", "iframe", "textarea", "object") {
		return false
	}
	switch ls.ContentVisibility {
	case layout.CVHidden:
		return false
	case layout.CVAuto:
		skipped, _, _ := w.s.ContentVisibility(n)
		return !skipped
	}
	return true
}

func cssContainsStyle(c *Context, es *cssElemStyle, ls *layout.Style) bool {
	if ls.ContentVisibility != layout.CVVisible {
		return true
	}
	for _, v := range strings.Fields(c.cssGet(es, "contain")) {
		if v == "style" || v == "content" || v == "strict" {
			return true
		}
	}
	return false
}

// listStart returns the list-item counter a list starts with.
func listStart(n *html.Node) int {
	if !isTag(n, "ol") {
		return 0
	}
	reversed := hasAttr(n, "reversed")
	start, err := strconv.Atoi(strings.TrimSpace(attr(n, "start")))
	switch {
	case err == nil && reversed:
		return start + 1
	case err == nil:
		return start - 1
	case !reversed:
		return 0
	}
	count := 1
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isTag(c, "li") {
			count++
		}
	}
	return count
}

// pseudo applies the counters of a pseudo-element of n, and evaluates those
// its content shows. It reports whether it has neither.
func (w *counterWalk) pseudo(n *html.Node, which string) (quiet bool) {
	s, c := w.s, w.s.c
	k := cssStyleKey{n, which}
	e, ok := s.pseudo[k]
	if ok && e.ls == nil {
		return true
	}
	es := e.es
	if es == nil {
		es = c.cssStyleOf(n, which)
	}
	if len(es.matched) == 0 {
		return true
	}
	content := c.cssGet(es, "content")
	if content == "none" || content == "normal" {
		return true
	}
	if !ok && c.cssGet(es, "display") == "none" {
		return true
	}
	counts, _ := w.ops(es, n)
	if !cssCounts(content) {
		return !counts
	}
	var out []string
	for _, v := range cssParseComponents(content) {
		if v.isDelim("/") {
			break // (the alternative text)
		}
		switch {
		case v.isIdent("open-quote"):
			out = append(out, c.cssQuote(es, w.quotes, 0))
			w.quotes++
		case v.isIdent("no-open-quote"):
			w.quotes++
		case v.isIdent("close-quote"), v.isIdent("no-close-quote"):
			text := ""
			if w.quotes > 0 {
				w.quotes--
				text = c.cssQuote(es, w.quotes, 1)
			}
			if v.isIdent("close-quote") {
				out = append(out, text)
			}
		case cssIsCounterFn(&v):
			out = append(out, w.counter(&v))
		}
	}
	w.texts[k] = out
	return false
}

func cssIsCounterFn(v *cssValue) bool {
	return v.fn && (strings.EqualFold(v.tok.value, "counter") || strings.EqualFold(v.tok.value, "counters"))
}

// counter returns the text of counter() or counters().
func (w *counterWalk) counter(v *cssValue) string {
	args := cssSplitCommas(v.children)
	arg := func(i int) string {
		if i < len(args) {
			if a := cssTrimWS(args[i]); len(a) == 1 {
				return a[0].tok.value
			}
		}
		return ""
	}
	name := arg(0)
	w.missed = w.missed || name == "list-item" && !w.items
	l := w.counters[name]
	if strings.EqualFold(v.tok.value, "counter") {
		n := 0
		if len(l) > 0 {
			n = l[len(l)-1].n
		}
		return layout.CounterText(arg(1), n)
	}
	if len(l) == 0 {
		return layout.CounterText(arg(2), 0)
	}
	var parts []string
	for _, x := range l {
		parts = append(parts, layout.CounterText(arg(2), x.n))
	}
	return strings.Join(parts, arg(1))
}

// lyRegenerate computes the texts of generated content again and takes the
// pseudo-elements whose texts changed from their entries.
func (s *lyStyler) lyRegenerate(root *html.Node, move func(k cssStyleKey)) {
	g := &s.c.lyState().generated
	old := g.texts
	g.texts, g.stale = s.lyGenerate(root), false
	for k, t := range g.texts {
		if !slices.Equal(t, old[k]) {
			move(k)
		}
	}
	for _, k := range slices.Collect(maps.Keys(old)) {
		if _, ok := g.texts[k]; !ok {
			move(k)
		}
	}
}

// cssQuote returns the opening (side 0) or closing quotation mark of a level
// of nesting.
func (c *Context) cssQuote(es *cssElemStyle, level, side int) string {
	v := c.cssGet(es, "quotes")
	if v == "none" {
		return ""
	}
	var q []string
	if v != "auto" {
		for _, x := range cssParseComponents(v) {
			if x.isToken(tkString) {
				q = append(q, x.tok.value)
			}
		}
	}
	if len(q) < 2 {
		lang, _ := c.selLanguage(es.n)
		for _, r := range cssQuotesOf(lang) {
			q = append(q, string(r))
		}
	}
	return q[2*min(level, len(q)/2-1)+side]
}

// cssQuoteLangs are the quotation marks of the languages whose are not the
// English ones, outer and inner, as Chrome has them.
var cssQuoteLangs = func() map[string]string {
	m := map[string]string{}
	for q, langs := range map[string]string{
		"«»‹›": "am fa fr-ch", "”“’‘": "ar ur", "„“„“": "bg lt", "«»“”": "ca el it pt-pt", "„“‚‘": "cs de et hr sk sl",
		"””’’": "fi he sv", "«»«»": "fr", "«»”“": "fr-ca", "„”»«": "hu", "「」『』": "ja zh-hant", "«»‘’": "nb nn no",
		"‘’‘’": "nl", "„”«»": "pl ro", "«»„“": "ru uk", "„”’’": "sr",
	} {
		for _, l := range strings.Fields(langs) {
			m[l] = q
		}
	}
	return m
}()

func cssQuotesOf(lang string) string {
	for lang = strings.ToLower(lang); lang != ""; {
		if q := cssQuoteLangs[lang]; q != "" {
			return q
		}
		i := strings.LastIndexByte(lang, '-')
		if i < 0 {
			break
		}
		lang = lang[:i]
	}
	return "“”‘’"
}
