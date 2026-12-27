package browser

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// Find in page. The user searches the text that the page shows, in its
// documents one after the other: the page's, then those of its frames. Case
// makes no difference, nor does an accent that the text searched for lacks
// ("uber" finds "Über", "über" not "uber"), as in other browsers. A match
// can go on in another element of the same block.
//
// The matches show in live frames (Context.highlight). While the page
// changes, a frame searches it again.

// FindOptions say what a search finds.
type FindOptions struct {
	// WordStarts finds the text only where a word begins with it.
	WordStarts bool
}

const (
	// maxFindMatches is how many matches a search has at most.
	maxFindMatches = 10000
	// A document that changes all the time is searched again after
	// findPause, and at least findShare times what the search took.
	findPause = 250 * time.Millisecond
	findShare = 20
	// findRoom is what a match has above and below it when the page scrolls
	// to it (CSS px).
	findRoom = 40
)

// finder is the user's search of a page.
type finder struct {
	p     *Page
	top   *Context // the page's document that it searches
	text  string
	opt   FindOptions
	query []findChar
	docs  []*findDoc
	total int
	more  bool
	// the current match: number at of cur's (nil: none)
	cur  *findDoc
	at   int
	told FindEvent
}

// findDoc is a document that a finder searches.
type findDoc struct {
	c       *Context
	element *html.Node   // the frame element that shows it (nil: the page's)
	tree    *layout.Tree // the layout whose text was searched
	text    *findText
	matches [][2]int32 // in text's characters
	when    time.Time  // it was searched
	took    time.Duration

	// what a frame showed last, and of what
	marks    map[*html.Node][]paint.FindMark // none of them the current
	marked   *layout.Tree
	shown    *paint.Highlight
	selected *paint.Highlight
	at       int // the current match, -1 for none
	frames   []*html.Node
}

// Find searches the page for text and shows the matches, from where the page
// is scrolled, or from the current match when there is one. "" shows none.
// FindEvents tell how many there are.
func (c *Context) Find(text string, o FindOptions) {
	p := c.page
	f := p.find
	if f == nil || f.top != p.ctx {
		f = &finder{p: p, top: p.ctx, told: FindEvent{Index: -1}}
		p.find = f
	}
	query := foldQuery(text)
	if f.text == text && f.opt == o && f.cur != nil {
		f.reveal()
		return
	}
	from, at := f.cur, int32(0)
	if from != nil {
		at = from.matches[f.at][0]
	}
	f.text, f.opt, f.query, f.cur = text, o, query, nil
	for _, d := range f.docs {
		d.tree, d.matches = nil, nil
	}
	f.search(true)
	if from != nil && slices.Contains(f.docs, from) {
		f.pick(from, func(m [2]int32) bool { return m[0] >= at })
	} else {
		f.pickShown()
	}
	f.reveal()
	f.tell()
}

// FindNext goes to the next match of the search, or back to the one before,
// around the ends of the page.
func (c *Context) FindNext(back bool) {
	f := c.page.find
	if f == nil || f.top != c.page.ctx {
		return
	}
	f.search(true)
	switch {
	case f.total == 0:
	case f.cur == nil:
		f.pickShown()
	default:
		step := 1
		if back {
			step = -1
		}
		i := slices.Index(f.docs, f.cur)
		for f.at += step; f.at < 0 || f.at >= len(f.cur.matches); {
			i = (i + step + len(f.docs)) % len(f.docs)
			f.cur = f.docs[i]
			if f.at = 0; back {
				f.at = len(f.cur.matches) - 1
			}
		}
	}
	f.reveal()
	f.tell()
}

// FindDone ends the search. The current match becomes the selection, and Tab
// goes on from there.
func (c *Context) FindDone() {
	f := c.page.find
	if f == nil {
		return
	}
	c.page.find = nil
	if f.top != c.page.ctx || f.cur == nil || f.cur.c.disposed {
		return
	}
	d := f.cur
	parts := d.text.parts(d.matches[f.at])
	first, last := parts[0], parts[len(parts)-1]
	if !d.c.isConnected(first.node) || !d.c.isConnected(last.node) || len(first.node.Data) < first.from || len(last.node.Data) < last.to {
		return
	}
	d.c.setSelection(&liveRange{
		start: boundary{first.node, utf16Len(first.node.Data[:first.from])},
		end:   boundary{last.node, utf16Len(last.node.Data[:last.to])},
	}, nil, 1)
	d.c.selectionChanged()
	if el := d.c.flatParentElement(first.node); el != nil {
		d.c.focus.start = focusStart{node: el}
	}
}

// ---------------------------------------------------------------------------
// The search

// search searches the documents whose layout is another than when they were
// searched last: now, or when that is a while ago.
func (f *finder) search(now bool) {
	docs := f.documents(nil, f.top, nil, 0)
	changed := !slices.Equal(docs, f.docs)
	f.docs = docs
	if f.cur != nil && !slices.Contains(docs, f.cur) {
		f.cur = nil
	}
	for _, d := range docs {
		tree := d.c.layoutTree()
		if tree == d.tree || !now && d.tree != nil && time.Since(d.when) < max(findPause, findShare*d.took) {
			continue
		}
		start := time.Now()
		var node *html.Node
		var from int32
		if d == f.cur {
			ch := d.text.chars[d.matches[f.at][0]]
			node, from = d.text.nodes[ch.node], ch.from
		}
		if d.text == nil || d.text.tree != tree {
			if len(f.query) > 0 {
				d.c.completePDF()
				tree = d.c.layoutTree()
			}
			d.text = d.c.findText(tree)
		}
		d.tree, d.matches, d.marks = tree, d.text.search(f.query, f.opt), nil
		if d == f.cur {
			// the same match, or what is in its place
			at := slices.IndexFunc(d.matches, func(m [2]int32) bool {
				ch := d.text.chars[m[0]]
				return d.text.nodes[ch.node] == node && ch.from >= from
			})
			if at < 0 {
				at = min(f.at, len(d.matches)-1)
			}
			if f.at = at; at < 0 {
				f.cur = nil
			}
		}
		d.when, d.took = time.Now(), time.Since(start)
		changed = true
	}
	if !changed {
		return
	}
	f.total, f.more = 0, false
	for _, d := range docs {
		if n := maxFindMatches - f.total; len(d.matches) > n {
			d.matches, f.more = d.matches[:n], true
			if d == f.cur && f.at >= n {
				f.cur = nil
			}
		}
		f.total += len(d.matches)
	}
}

// documents appends the documents that show in c, c's first.
func (f *finder) documents(out []*findDoc, c *Context, element *html.Node, depth int) []*findDoc {
	if c == nil || c.disposed || depth >= maxPaintedFrameDepth || depth > 0 && c.renderBlocked() {
		return out
	}
	i := slices.IndexFunc(f.docs, func(d *findDoc) bool { return d.c == c })
	var d *findDoc
	if i >= 0 {
		d = f.docs[i]
	} else {
		d = &findDoc{c: c, element: element}
	}
	out = append(out, d)
	d.frames = nil
	for _, fr := range c.childFrames() {
		if b := c.lyBox(fr.element); b == nil || b.ContentBox().Empty() {
			continue
		}
		n := len(out)
		if out = f.documents(out, fr.ctx, fr.element, depth+1); len(out) > n {
			d.frames = append(d.frames, fr.element)
		}
	}
	return out
}

// pick makes the first match of d that ok accepts the current one, or else
// the first of the documents after it.
func (f *finder) pick(d *findDoc, ok func(m [2]int32) bool) {
	f.cur = nil
	if at := slices.IndexFunc(d.matches, ok); at >= 0 {
		f.cur, f.at = d, at
		return
	}
	i := slices.Index(f.docs, d)
	for k := range f.docs {
		if d := f.docs[(i+1+k)%len(f.docs)]; len(d.matches) > 0 {
			f.cur, f.at = d, 0
			return
		}
	}
}

// pickShown makes the first match that is not above the viewport the current
// one.
func (f *finder) pickShown() {
	if f.total == 0 {
		f.cur = nil
		return
	}
	d := f.docs[0]
	_, sy := d.c.windowScroll()
	f.pick(d, func(m [2]int32) bool {
		ch := d.text.chars[m[0]]
		b := d.tree.Box(d.text.nodes[ch.node])
		if b == nil {
			return false
		}
		for i := range b.Frags {
			if fr := &b.Frags[i]; int(ch.from) >= fr.Start && int(ch.from) < fr.End {
				return b.Fixed() || fr.Y+fr.H > sy
			}
		}
		return false
	})
}

// tell emits a FindEvent if there are other matches than it told last.
func (f *finder) tell() {
	ev := FindEvent{Count: f.total, More: f.more}
	if f.cur != nil {
		for _, d := range f.docs {
			if d == f.cur {
				break
			}
			ev.Index += len(d.matches)
		}
		ev.Index += f.at + 1
	}
	if ev != f.told {
		f.told = ev
		f.p.emit(ev)
	}
}

// reveal scrolls the current match into view, and from under a header.
func (f *finder) reveal() {
	d := f.cur
	if d == nil {
		return
	}
	c, part := d.c, d.text.parts(d.matches[f.at])[0]
	n := part.node
	el := c.flatParentElement(n)
	from, to := utf16Len(n.Data[:part.from]), utf16Len(n.Data[:part.to])
	place := func() (r rect, ok bool) {
		rs := c.textRects(n, from, to)
		if len(rs) == 0 {
			return r, false
		}
		return rs[0], true
	}
	if _, ok := place(); !ok {
		// in contents that are not laid out out of view (content-visibility)
		for e := el; e != nil; e = c.flatParentElement(e) {
			if c.lyBox(e) != nil && c.cvSkipped(e) {
				c.scrollIntoView(e, "center", "nearest", "instant")
				break
			}
		}
	}
	scroll := func(how string) {
		c.scrollRectIntoView(n, func(*layout.Tree) layout.Rect {
			r, _ := place()
			sx, sy := c.windowScroll()
			return layout.Rect{X: r.x + sx, Y: r.y + sy - findRoom, W: r.w, H: r.h + 2*findRoom}
		}, how, "if-needed", "instant", reachAll)
	}
	scroll("if-needed")
	if r, ok := place(); ok && el != nil {
		if over := c.hitTest(r.x+r.w/2, r.y+r.h/2); over != nil && !c.flatContains(el, over) && !c.flatContains(over, el) {
			scroll("center")
		}
	}
}

// highlight returns what a frame shows of c: the selection sel, and the
// matches in the document.
func (f *finder) highlight(c *Context, sel *paint.Highlight) *paint.Highlight {
	if f.p.ctx != f.top {
		f.p.find = nil
		f.p.emit(FindEvent{Done: true})
		return sel
	}
	if c == f.top {
		f.search(false)
		if f.cur == nil {
			f.pickShown()
		}
		f.tell()
	}
	i := slices.IndexFunc(f.docs, func(d *findDoc) bool { return d.c == c })
	if f.total == 0 || i < 0 {
		return sel
	}
	d, at := f.docs[i], -1
	if d == f.cur {
		at = f.at
	}
	tree := c.layoutTree()
	fresh := d.marks == nil || d.marked != tree
	if !fresh && d.shown != nil && d.selected == sel && d.at == at && len(d.shown.Find.Frames) == len(d.frames) &&
		!slices.ContainsFunc(d.frames, func(n *html.Node) bool { return !d.shown.Find.Frames[n] }) {
		return d.shown
	}
	if fresh {
		d.marks, d.marked = map[*html.Node][]paint.FindMark{}, tree
		for _, m := range d.matches {
			d.mark(d.marks, tree, m)
		}
	}
	h := &paint.Highlight{}
	if sel != nil {
		*h = *sel
	}
	h.Find = &paint.Find{Marks: d.marks, Frames: map[*html.Node]bool{}}
	for _, n := range d.frames {
		h.Find.Frames[n] = true
	}
	if at >= 0 {
		current := map[*html.Node][]paint.FindMark{}
		d.mark(current, tree, d.matches[at])
		h.Find.Marks = maps.Clone(d.marks)
		for n, marks := range current {
			all := slices.Clone(d.marks[n])
			for _, m := range marks {
				if i := slices.Index(all, m); i >= 0 {
					all[i].Current = true
				}
			}
			h.Find.Marks[n] = all
		}
	}
	d.shown, d.selected, d.at = h, sel, at
	return h
}

// mark adds the marks of a match to those of the text nodes.
func (d *findDoc) mark(marks map[*html.Node][]paint.FindMark, tree *layout.Tree, m [2]int32) {
	parts := d.text.parts(m)
	for i, p := range parts {
		b := tree.Box(p.node)
		if b == nil || len(p.node.Data) < p.to {
			continue
		}
		spans := tree.TextSpans(p.node, p.from, p.to)
		for k, sp := range spans {
			fr := &b.Frags[sp.Frag]
			if fr.Vertical {
				sp.Rect.X, sp.Rect.W = 0, fr.W
			} else {
				sp.Rect.Y, sp.Rect.H = 0, fr.H
			}
			mark := paint.FindMark{TextSpan: sp, Before: i > 0 && k == 0, After: i < len(parts)-1 && k == len(spans)-1}
			if fr.RTL {
				mark.Before, mark.After = mark.After, mark.Before
			}
			marks[p.node] = append(marks[p.node], mark)
		}
	}
}

// ---------------------------------------------------------------------------
// The text

// findChar is a character of a text as a search compares it: base without
// its accents, full with them, both in lower case. It is bytes [from, to) of
// a text node.
type findChar struct {
	base, full rune
	node       int32
	from, to   int32
}

const (
	findBreak  = '\n'     // between blocks: no text goes on there
	findObject = '\uFFFC' // an image or a control
)

// findText is the text that a document shows.
type findText struct {
	tree  *layout.Tree
	nodes []*html.Node
	chars []findChar
}

// textPart is bytes [from, to) of a text node.
type textPart struct {
	node     *html.Node
	from, to int
}

// parts returns where a match is, by text nodes.
func (t *findText) parts(m [2]int32) []textPart {
	var out []textPart
	last := int32(-1)
	for _, ch := range t.chars[m[0]:m[1]] {
		if ch.node != last {
			last = ch.node
			out = append(out, textPart{t.nodes[ch.node], int(ch.from), int(ch.to)})
		}
		p := &out[len(out)-1]
		p.to = max(p.to, int(ch.to))
	}
	return out
}

// search returns the places of a query in the text, one after the other.
func (t *findText) search(query []findChar, o FindOptions) [][2]int32 {
	if len(query) == 0 {
		return nil
	}
	var out [][2]int32
	is := func(q, ch *findChar) bool {
		if q.base == q.full {
			return ch.base == q.base
		}
		return ch.full == q.full
	}
	for i := 0; i+len(query) <= len(t.chars); i++ {
		if !is(&query[0], &t.chars[i]) || o.WordStarts && !t.wordStart(i) {
			continue
		}
		k := 1
		for k < len(query) && is(&query[k], &t.chars[i+k]) {
			k++
		}
		if k < len(query) {
			continue
		}
		out = append(out, [2]int32{int32(i), int32(i + k)})
		if len(out) > maxFindMatches {
			break
		}
		i += k - 1
	}
	return out
}

// wordStart reports whether a word can start at character i. Scripts
// without spaces between words have one anywhere.
func (t *findText) wordStart(i int) bool {
	if i == 0 {
		return true
	}
	prev, ch := t.chars[i-1].base, t.chars[i].base
	return !unicode.IsLetter(prev) && !unicode.IsDigit(prev) ||
		unicode.In(ch, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
}

// add appends a character of a text node as the search compares it: a run of
// white space is one space, a ligature its letters, and characters that do
// not show are nothing.
func (t *findText) add(r rune, node, from, to int32) {
	put := func(base, full rune) { t.chars = append(t.chars, findChar{base, full, node, from, to}) }
	n := len(t.chars)
	switch {
	case r < utf8.RuneSelf && r > ' ':
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		put(r, r)
		return
	case unicode.IsSpace(r) || r == '\u00a0':
		if n == 0 || t.chars[n-1].base != ' ' {
			put(' ', ' ')
		}
		return
	case r == '\u00ad' || r == '\u2060' || r >= '\u200b' && r <= '\u200f' || r == '\ufeff' || r < ' ':
		return
	}
	switch r = unicode.ToLower(r); r {
	case 'ß':
		put('s', 's')
		put('s', 's')
		return
	case '‘', '’', '‚', 'ʼ':
		put('\'', '\'')
		return
	case '“', '”', '„':
		put('"', '"')
		return
	case '\u2010', '\u2011':
		put('-', '-')
		return
	}
	if unicode.Is(unicode.Mn, r) {
		// a mark belongs to the letter before it, where that is one
		// without the mark too
		if n > 0 && t.chars[n-1].node == node && r != '\u3099' && r != '\u309a' && findAccents(t.chars[n-1].base) {
			ch := &t.chars[n-1]
			ch.to = to
			if full := uni.Normalize([]rune{ch.full, r}, "NFC"); len(full) == 1 {
				ch.full = full[0]
			} else {
				ch.full = -(ch.full + r) // (no letter's)
			}
			return
		}
		put(r, r)
		return
	}
	full := uni.Normalize([]rune{r}, "NFKC")
	if len(full) == 1 && findAccents(full[0]) {
		if d := uni.Normalize(full, "NFD"); len(d) > 1 {
			put(d[0], full[0])
			return
		}
	}
	for _, r := range full {
		put(r, r)
	}
}

// findAccents reports whether a letter is of a script whose accents a search
// may leave out.
func findAccents(r rune) bool {
	return unicode.In(r, unicode.Latin, unicode.Greek, unicode.Arabic, unicode.Hebrew)
}

// foldQuery returns the characters of a text to search for.
func foldQuery(text string) []findChar {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var t findText
	for _, r := range text {
		t.add(r, 0, 0, 0)
	}
	return t.chars
}

// findText collects the text that the document shows.
func (c *Context) findText(tree *layout.Tree) *findText {
	w := findWalk{c: c, t: &findText{tree: tree}}
	if tree != nil && c.doc != nil {
		w.children(c.doc, false)
	}
	return w.t
}

type findWalk struct {
	c *Context
	t *findText
}

func (w *findWalk) mark(r rune) {
	if n := len(w.t.chars); r == findBreak && (n == 0 || w.t.chars[n-1].base == r) {
		return
	}
	w.t.chars = append(w.t.chars, findChar{base: r, full: r, node: -1})
}

// children visits the children of p in the flat tree. skipped: they are not
// laid out while they are out of view (content-visibility).
func (w *findWalk) children(p *html.Node, skipped bool) {
	c := w.c
	if p.Type == html.ElementNode {
		if root := c.shadowRoots.get(p); root != nil {
			p = root
		} else if isSlot(p) && c.shadowHosts.get(rootOf(p)) != nil {
			if assigned := c.slottables(p); len(assigned) > 0 {
				for _, n := range assigned {
					w.node(n, skipped)
				}
				return
			}
		}
	}
	for n := p.FirstChild; n != nil; n = n.NextSibling {
		w.node(n, skipped)
	}
}

func (w *findWalk) node(n *html.Node, skipped bool) {
	if closedDetailsChild(n) {
		return
	}
	c := w.c
	switch n.Type {
	case html.TextNode:
		w.text(n, skipped)
		return
	case html.ElementNode:
	default:
		return
	}
	display := c.cssDisplay(n)
	switch {
	case display == "none" || c.cssSkipsContents(n):
		return
	case isTag(n, "br"):
		w.mark(findBreak)
		return
	case n.Namespace == "svg" || n.Namespace == "" && cssReplacedTags[n.Data] || isTag(n, "select"):
		w.mark(findObject)
		return
	}
	if b := w.t.tree.Box(n); b != nil && b.Style != nil {
		// what is only for screen readers, or folded away
		clips := func(o layout.Overflow) bool { return o == layout.OverflowHidden || o == layout.OverflowClip }
		if r := b.PaddingBox(); clips(b.Style.OverflowX) && r.W <= 1 || clips(b.Style.OverflowY) && r.H <= 1 {
			return
		}
	}
	block := cssTextIsBlockLevel(display) || strings.HasPrefix(display, "table-")
	if block {
		w.mark(findBreak)
	}
	w.children(n, skipped || c.cvSkipped(n))
	if block {
		w.mark(findBreak)
	}
}

func (w *findWalk) text(n *html.Node, skipped bool) {
	blank := strings.TrimSpace(n.Data) == ""
	if !blank && !skipped && !w.t.tree.HasText(n) {
		return
	}
	if p := w.c.flatParentElement(n); p == nil || w.c.cssProp(p, "visibility") != "visible" {
		return
	}
	node := int32(len(w.t.nodes))
	w.t.nodes = append(w.t.nodes, n)
	for i := 0; i < len(n.Data); {
		r, size := utf8.DecodeRuneInString(n.Data[i:])
		w.t.add(r, node, int32(i), int32(i+size))
		i += size
	}
}
