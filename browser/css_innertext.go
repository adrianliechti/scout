package browser

// innerText: the HTML "rendered text collection steps", driven by the
// cascade (display, visibility, content-visibility, white-space,
// text-transform).

import (
	"strings"
	"unicode"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// cssSkipsContents reports whether n's content-visibility: hidden skips
// its contents (it applies to boxes with size containment: not to inline
// boxes or the inner boxes of a table).
func (c *Context) cssSkipsContents(n *html.Node) bool {
	if n.Type != html.ElementNode || c.cssProp(n, "content-visibility") != "hidden" {
		return false
	}
	switch c.cssDisplay(n) {
	case "inline", "contents", "none", "table", "inline-table", "table-row-group", "table-header-group",
		"table-footer-group", "table-row", "table-column", "table-column-group", "table-caption",
		"ruby", "ruby-text", "ruby-base", "ruby-text-container", "ruby-base-container":
		return false
	}
	return true
}

// cssInSkippedContents reports whether n is inside contents an ancestor
// skips.
func (c *Context) cssInSkippedContents(n *html.Node) bool {
	for p := c.cssInheritParent(n); p != nil; p = c.cssInheritParent(p) {
		if c.cssSkipsContents(p) {
			return true
		}
	}
	return false
}

// cssInnerText returns the innerText of an element.
func (c *Context) cssInnerText(n *html.Node) string {
	if c.isConnected(n) && c.cssInSkippedContents(n) {
		return ""
	}
	if !c.isRendered(n) {
		return textContent(n)
	}
	// content-visibility skips the contents (hidden, or auto off screen:
	// Chrome's innerText leaves them out too)
	for p := n; p != nil; p = c.cssInheritParent(p) {
		if c.cvSkipped(p) {
			return ""
		}
	}
	t := &cssTextCollector{c: c, lineStart: true, prev: '\n'}
	t.children(n)
	return t.result()
}

// cssTextItem is a string or a required line break count.
type cssTextItem struct {
	s     string
	count int
}

type cssTextCollector struct {
	c            *Context
	items        []cssTextItem
	sb           strings.Builder // the current string item
	lineStart    bool            // no content on the current line yet
	pendingSpace bool            // a collapsed space waits for more text
	prev, prev2  rune            // the last rendered characters (capitalize)

	// ranged: only the bytes [from, to) of the text are wanted; mute is
	// whether the character now is, spaceMute the space that waits
	ranged          bool
	from, to        int
	mute, spaceMute bool
}

func (t *cssTextCollector) flush() {
	if t.sb.Len() > 0 {
		t.items = append(t.items, cssTextItem{s: t.sb.String()})
		t.sb.Reset()
	}
}

func (t *cssTextCollector) breakCount(k int) {
	t.pendingSpace = false
	t.lineStart = true
	t.prev, t.prev2 = '\n', t.prev
	t.flush()
	t.items = append(t.items, cssTextItem{count: k})
}

// literal appends text that is not subject to white-space processing (the
// \n of a br, the \t and \n of table cells and rows).
func (t *cssTextCollector) literal(s string) {
	t.pendingSpace = false
	t.sb.WriteString(s)
	t.lineStart = true
	t.prev, t.prev2 = rune(s[len(s)-1]), t.prev
}

func (t *cssTextCollector) put(r rune) {
	if !t.mute {
		t.sb.WriteRune(r)
	}
	t.prev2, t.prev = t.prev, r
}

func (t *cssTextCollector) flushSpace() {
	if t.pendingSpace {
		t.pendingSpace = false
		if !t.lineStart {
			mute := t.mute
			t.mute = t.spaceMute
			t.put(' ')
			t.mute = mute
		}
	}
}

func (t *cssTextCollector) result() string {
	t.flush()
	items := t.items
	// required line break counts at the start and end go away
	for len(items) > 0 && (items[0].count > 0 || items[0].s == "") {
		items = items[1:]
	}
	for len(items) > 0 && (items[len(items)-1].count > 0 || items[len(items)-1].s == "") {
		items = items[:len(items)-1]
	}
	var sb strings.Builder
	run := 0
	for _, it := range items {
		if it.count > 0 {
			if it.count > run {
				run = it.count
			}
			continue
		}
		if it.s == "" {
			continue
		}
		if run > 0 {
			sb.WriteString(strings.Repeat("\n", run))
			run = 0
		}
		sb.WriteString(it.s)
	}
	return sb.String()
}

func (t *cssTextCollector) children(n *html.Node) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		t.node(ch, n)
	}
}

// cssTextIsBlockLevel reports whether a display value makes a block-level
// box.
func cssTextIsBlockLevel(d string) bool {
	switch {
	case d == "" || d == "none" || d == "contents":
		return false
	case strings.HasPrefix(d, "inline"), strings.HasPrefix(d, "ruby"), strings.HasPrefix(d, "table-"), d == "math":
		return false
	}
	return true
}

var cssReplacedTags = map[string]bool{
	"img": true, "input": true, "textarea": true, "video": true, "audio": true, "canvas": true,
	"iframe": true, "embed": true, "object": true, "meter": true, "progress": true, "frame": true,
}

// cssFlatRendered reports whether a child of parent takes part in the flat
// tree: a shadow host's children only through a rendered slot, a slot's
// children only as its fallback.
func (c *Context) cssFlatRendered(n, parent *html.Node) bool {
	if parent.Type != html.ElementNode {
		return true
	}
	if c.shadowRoots.get(parent) != nil {
		slot := c.cssAssignedSlot(n)
		return slot != nil && c.isRendered(slot)
	}
	if parent.Namespace == "" && parent.Data == "slot" {
		if host := c.shadowHosts.get(rootOf(parent)); host != nil {
			for ch := host.FirstChild; ch != nil; ch = ch.NextSibling {
				if (ch.Type == html.ElementNode || ch.Type == html.TextNode) && c.cssAssignedSlot(ch) == parent {
					return false
				}
			}
		}
	}
	return true
}

func cssIsFlexOrGrid(d string) bool {
	switch d {
	case "flex", "inline-flex", "grid", "inline-grid", "block flex", "inline flex", "block grid", "inline grid":
		return true
	}
	return false
}

func (t *cssTextCollector) node(n, parent *html.Node) {
	c := t.c
	if !c.cssFlatRendered(n, parent) {
		return
	}
	switch n.Type {
	case html.TextNode:
		if parent.Type != html.ElementNode {
			t.text(n.Data, "collapse", "none")
			return
		}
		if isTag(parent, "details") && !hasAttr(parent, "open") {
			return // only the summary of a closed details is shown
		}
		if v := c.cssProp(parent, "visibility"); v != "visible" && v != "" {
			// (it takes its place among the spaces)
			t.ranged, t.from, t.to = true, 0, 0
			defer func() { t.ranged = false }()
		}
		ws, data := c.cssWhiteSpaceCollapse(parent), n.Data
		if mask := lyTextSecurity(c.cssProp(parent, "-webkit-text-security")); mask != 0 {
			ws, data = "preserve", layout.MaskText(data, mask)
		}
		if cssIsFlexOrGrid(c.cssDisplay(parent)) {
			// a run of text in a flex or grid container is an anonymous
			// block item; white space alone makes none
			if strings.TrimLeft(data, " \t\n\r\f") == "" && ws == "collapse" {
				return
			}
			t.breakCount(1)
			t.text(data, ws, c.cssProp(parent, "text-transform"))
			t.breakCount(1)
			return
		}
		t.text(data, ws, c.cssProp(parent, "text-transform"))
		return
	case html.ElementNode:
	default:
		return
	}
	if !c.isRenderedSelf(n) {
		return
	}
	display := c.cssDisplay(n)
	if display == "none" || n.Namespace == "svg" && !c.svgTextRendered(n) {
		return
	}
	if n.Namespace == "" && n.Data == "br" {
		if v := c.cssProp(n, "visibility"); v == "visible" || v == "" {
			t.literal("\n")
		}
		return
	}
	if n.Namespace == "" && cssReplacedTags[n.Data] {
		// an atomic inline: no text, but it separates words
		t.flushSpace()
		t.lineStart = false
		t.prev2, t.prev = t.prev, '￼'
		if cssTextIsBlockLevel(display) {
			t.breakCount(1)
		}
		return
	}
	skip := c.cvSkipped(n)
	block := cssTextIsBlockLevel(display)
	atomic := !block && display != "inline" && display != "contents" && !strings.HasPrefix(display, "table-") &&
		!strings.HasPrefix(display, "ruby")
	isP := n.Namespace == "" && n.Data == "p"
	switch {
	case isP:
		t.breakCount(2)
	case block || display == "table-caption":
		t.breakCount(1)
	case display == "table-cell" || display == "table-row":
		t.pendingSpace = false
		t.lineStart = true
	case atomic:
		t.flushSpace()
		t.lineStart = true
	}
	if !skip {
		t.children(n)
	}
	switch {
	case isP:
		t.breakCount(2)
	case block || display == "table-caption":
		t.breakCount(1)
	case display == "table-cell":
		t.pendingSpace = false
		if !t.c.cssLastCell(n) {
			t.literal("\t")
		}
	case display == "table-row":
		t.pendingSpace = false
		if !t.c.cssLastRow(n) {
			t.literal("\n")
		}
	case atomic:
		t.pendingSpace = false
		t.lineStart = false
		t.prev2, t.prev = t.prev, '￼'
	}
}

// cssWhiteSpaceCollapse returns how an element's text collapses white
// space: collapse, preserve, preserve-breaks or preserve-spaces.
func (c *Context) cssWhiteSpaceCollapse(n *html.Node) string {
	if v := c.cssProp(n, "white-space-collapse"); v != "" {
		if v == "break-spaces" {
			return "preserve"
		}
		return v
	}
	switch c.cssProp(n, "white-space") {
	case "pre", "pre-wrap", "break-spaces":
		return "preserve"
	case "pre-line":
		return "preserve-breaks"
	}
	return "collapse"
}

func cssIsCollapsibleSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f'
}

// space has a collapsible space wait for more text: the first of a run is
// the one that shows.
func (t *cssTextCollector) space() {
	if !t.pendingSpace {
		t.pendingSpace, t.spaceMute = true, t.mute
	}
}

// text appends the text of a text node after white-space processing and
// text-transform.
func (t *cssTextCollector) text(s, collapse, transform string) {
	if s == "" {
		return
	}
	for i, r := range s {
		if t.ranged {
			t.mute = i < t.from || i >= t.to
		}
		switch collapse {
		case "preserve":
			if r == '\r' {
				continue
			}
			t.flushSpace()
			t.emit(r, transform)
			t.lineStart = r == '\n'
			continue
		case "preserve-breaks":
			if r == '\n' {
				t.pendingSpace = false
				t.emit('\n', transform)
				t.lineStart = true
				continue
			}
			if cssIsCollapsibleSpace(r) {
				t.space()
				continue
			}
		case "preserve-spaces":
			if r == '\n' || r == '\t' || r == '\r' || r == '\f' {
				r = ' '
			}
			t.flushSpace()
			t.emit(r, transform)
			t.lineStart = false
			continue
		default:
			if cssIsCollapsibleSpace(r) {
				t.space()
				continue
			}
		}
		t.flushSpace()
		t.emit(r, transform)
		t.lineStart = false
	}
	t.mute = false
}

// emit writes one character with text-transform applied.
func (t *cssTextCollector) emit(r rune, transform string) {
	switch transform {
	case "uppercase":
		for _, u := range strings.ToUpper(string(r)) {
			t.put(u)
		}
		return
	case "lowercase":
		for _, u := range strings.ToLower(string(r)) {
			t.put(u)
		}
		return
	case "capitalize":
		if unicode.IsLetter(r) && cssWordStart(t.prev, t.prev2) {
			t.put(unicode.ToTitle(r))
			return
		}
	}
	t.put(r)
}

// cssWordChar reports whether r continues a word (capitalize).
func cssWordChar(r rune) bool {
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '_' ||
		unicode.Is(unicode.Pc, r)
}

// cssWordStart reports whether a letter after prev (and prev2 before it)
// starts a word: apostrophes, a middle dot, a soft hyphen and ZWNJ only
// join letters.
func cssWordStart(prev, prev2 rune) bool {
	if unicode.Is(unicode.Han, prev) || unicode.Is(unicode.Hiragana, prev) {
		return true
	}
	if cssWordChar(prev) {
		return false
	}
	switch prev {
	case '\'', '’', '·', '­', '‌', '‍':
		return !cssWordChar(prev2)
	}
	return true
}

// cssLastCell reports whether a table cell is the last of its row.
func (c *Context) cssLastCell(n *html.Node) bool {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == html.ElementNode && c.isRenderedSelf(s) && c.cssDisplay(s) == "table-cell" {
			return false
		}
	}
	return true
}

// cssLastRow reports whether a table row is the last of its table.
func (c *Context) cssLastRow(n *html.Node) bool {
	isRow := func(e *html.Node) bool {
		return e.Type == html.ElementNode && c.isRenderedSelf(e) && c.cssDisplay(e) == "table-row"
	}
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if isRow(s) {
			return false
		}
	}
	p := n.Parent
	if p == nil || p.Type != html.ElementNode {
		return true
	}
	switch c.cssDisplay(p) {
	case "table-row-group", "table-header-group", "table-footer-group":
	default:
		return true
	}
	for g := p.NextSibling; g != nil; g = g.NextSibling {
		if g.Type != html.ElementNode || !c.isRenderedSelf(g) {
			continue
		}
		if isRow(g) {
			return false
		}
		switch c.cssDisplay(g) {
		case "table-row-group", "table-header-group", "table-footer-group":
			for r := g.FirstChild; r != nil; r = r.NextSibling {
				if isRow(r) {
					return false
				}
			}
		}
	}
	return true
}

// cssOffsetParent implements HTMLElement.offsetParent: the nearest
// ancestor that is positioned (or a containing block for positioned
// boxes), the body, or a td, th or table for a static element.
func (c *Context) cssOffsetParent(n *html.Node) *html.Node {
	if !c.isRendered(n) || isTag(n, "body", "html") {
		return nil
	}
	if c.inTopLayer(n) {
		return nil
	}
	t := c.layoutTree()
	static, fixed := c.cssProp(n, "position") == "static", c.cssProp(n, "position") == "fixed"
	b := t.Box(n)
	if b == nil || b.Style == nil {
		return nil
	}
	zoom := c.zoomOf(n)
	// the trees n is in (shadow-including ancestors' roots)
	trees := map[*html.Node]bool{}
	for r := rootOf(n); r != nil && !trees[r]; {
		trees[r] = true
		h := c.shadowHosts.get(r)
		if h == nil {
			break
		}
		r = rootOf(h)
	}
	for p := c.cssInheritParent(n); p != nil; p = c.cssInheritParent(p) {
		if p.Type != html.ElementNode {
			continue
		}
		if !trees[rootOf(p)] {
			// an ancestor in a shadow tree n isn't part of is not exposed
			continue
		}
		if c.cssDisplay(p) == "contents" {
			continue
		}
		if pb := t.Box(p); pb != nil && pb.Contains(fixed) {
			return p
		}
		if fixed {
			continue
		}
		if isTag(p, "body") || static && isTag(p, "td", "th", "table") {
			return p
		}
		if c.zoomOf(p) != zoom {
			return p // (Chrome)
		}
	}
	return nil
}
