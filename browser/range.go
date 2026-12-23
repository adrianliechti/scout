package browser

// Ranges: AbstractRange, StaticRange and live Range (DOM §5).
//
// A live range's boundary points are kept in Go so that the DOM mutation
// primitives can update them as the spec's insert, remove, replace data,
// split a Text node and normalize steps require (the rangesOn* hooks called
// from mutation.go, dom_node.go and js_dom.go).
//
// Ranges are registered by weak reference to their JavaScript object: once a
// script drops a Range, its entry disappears from the registry, and a page
// that never creates a range pays nothing on mutations.

import (
	"fmt"
	"strings"
	"unicode/utf8"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

type boundary struct {
	node *html.Node
	off  int
}

type liveRange struct {
	start, end boundary
}

func (r *liveRange) collapsed() bool { return r.start == r.end }

// dataEdit describes the replace data operation in progress, so that the
// setData hook updates ranges by its offset and count (a plain setData is a
// replacement of the whole data).
type dataEdit struct {
	node          *html.Node
	off, cnt, ins int
}

type rangeState struct {
	live      map[weak.Pointer[js.Object]]*liveRange
	static    map[weak.Pointer[js.Object]]*liveRange
	liveMax   int // registry sizes past which dead entries are pruned
	staticMax int
	edit      dataEdit
	sel       *selectionState // the document's selection (selection.go)
}

// rangeObjects are the classes of ranges in one world, and its objects for
// the document's selection.
type rangeObjects struct {
	rangeCls, staticCls *class
	sel                 *js.Object // the Selection
	selRange            *js.Object // the Range of selRangeOf
	selRangeOf          *liveRange
}

func (c *Context) rangeReg() *rangeState {
	if c.ranges == nil {
		c.ranges = &rangeState{
			live:   map[weak.Pointer[js.Object]]*liveRange{},
			static: map[weak.Pointer[js.Object]]*liveRange{},
		}
	}
	return c.ranges
}

// pruneRanges drops the entries of collected objects once a registry has
// grown past its threshold (amortized constant time per registration).
func pruneRanges(m map[weak.Pointer[js.Object]]*liveRange, limit *int) {
	if len(m) < *limit {
		return
	}
	for k := range m {
		if k.Value() == nil {
			delete(m, k)
		}
	}
	*limit = 2*len(m) + 64
}

// registerRange makes o the Range object of r.
func (c *Context) registerRange(o *js.Object, r *liveRange) *js.Object {
	rs := c.rangeReg()
	pruneRanges(rs.live, &rs.liveMax)
	rs.live[weak.Make(o)] = r
	return o
}

// newRangeObject returns a new Range object for r.
func (c *Context) newRangeObject(r *liveRange) *js.Object {
	return c.registerRange(c.rangeObjs.rangeCls.instance(), r)
}

// newStaticRange returns a new StaticRange object for r.
func (c *Context) newStaticRange(r *liveRange) *js.Object {
	rs := c.rangeReg()
	o := c.rangeObjs.staticCls.instance()
	pruneRanges(rs.static, &rs.staticMax)
	rs.static[weak.Make(o)] = r
	return o
}

func (c *Context) liveRangeOf(v js.Value) *liveRange {
	if o, ok := asObj(v); ok && c.ranges != nil {
		return c.ranges.live[weak.Make(o)]
	}
	return nil
}

func (c *Context) thisRange(v js.Value) *liveRange {
	r := c.liveRangeOf(v)
	if r == nil {
		c.throwType("Illegal invocation")
	}
	return r
}

// forEachBoundary calls fn on both boundary points of every live range.
func (c *Context) forEachBoundary(fn func(b *boundary)) {
	sel := c.docSelection().r
	if sel != nil {
		fn(&sel.start)
		fn(&sel.end)
	}
	var seen map[*liveRange]bool // (a range has an object per world)
	for k, r := range c.ranges.live {
		if k.Value() == nil {
			delete(c.ranges.live, k)
			continue
		}
		if r == sel || seen[r] {
			continue
		}
		if len(c.worlds) > 0 || c.mainWorld != nil {
			if seen == nil {
				seen = map[*liveRange]bool{}
			}
			seen[r] = true
		}
		fn(&r.start)
		fn(&r.end)
	}
}

func (c *Context) hasLiveRanges() bool {
	return c.ranges != nil && (len(c.ranges.live) > 0 || c.ranges.sel != nil && c.ranges.sel.r != nil)
}

// ---------------------------------------------------------------------------
// Mutation hooks

// rangesOnInsert runs the insert steps for live ranges: count nodes are
// about to be inserted into parent before ref.
func (c *Context) rangesOnInsert(parent, ref *html.Node, count int) {
	if ref == nil || count == 0 || !c.hasLiveRanges() {
		return
	}
	idx := -1
	c.forEachBoundary(func(b *boundary) {
		if b.node != parent {
			return
		}
		if idx < 0 {
			idx = nodeIndex(ref)
		}
		if b.off > idx {
			b.off += count
		}
	})
}

// rangesOnRemove runs the removing steps for live ranges: node is about to
// be removed from its parent.
func (c *Context) rangesOnRemove(node *html.Node) {
	parent := node.Parent
	if parent == nil || !c.hasLiveRanges() {
		return
	}
	idx := -1
	c.forEachBoundary(func(b *boundary) {
		if b.node == parent {
			if idx < 0 {
				idx = nodeIndex(node)
			}
			if b.off > idx {
				b.off--
			}
		} else if containsNode(node, b.node) {
			if idx < 0 {
				idx = nodeIndex(node)
			}
			*b = boundary{parent, idx}
		}
	})
}

// rangesOnSetData updates live ranges after n's data changed from old to
// data: by the replace data in progress, else as a replacement of it all.
func (c *Context) rangesOnSetData(n *html.Node, old, data string) {
	if c.ranges == nil {
		return
	}
	e := c.ranges.edit
	c.ranges.edit = dataEdit{}
	if !c.hasLiveRanges() {
		return
	}
	off, cnt, ins := 0, utf16Len(old), utf16Len(data)
	if e.node == n {
		off, cnt, ins = e.off, e.cnt, e.ins
	}
	c.forEachBoundary(func(b *boundary) {
		if b.node != n {
			return
		}
		if b.off > off+cnt {
			b.off += ins - cnt
		} else if b.off > off {
			b.off = off
		}
	})
	if s := c.ranges.sel; s != nil && s.r != nil && (s.r.start.node == n || s.r.end.node == n) {
		c.selectionChanged()
	}
}

// replaceData implements "replace data": count code units of n's data at
// offset are replaced by data. offset must not exceed n's length; count is
// clamped.
func (c *Context) replaceData(n *html.Node, off, cnt int, data string) {
	u := toUTF16(n.Data)
	off = min(max(off, 0), len(u))
	if cnt < 0 || off+cnt > len(u) {
		cnt = len(u) - off
	}
	if c.hasLiveRanges() {
		c.ranges.edit = dataEdit{node: n, off: off, cnt: cnt, ins: utf16Len(data)}
		defer func() { c.ranges.edit = dataEdit{} }()
	}
	c.setData(n, fromUTF16(u[:off])+data+fromUTF16(u[off+cnt:]))
}

// splitText implements "split a Text node".
func (c *Context) splitText(n *html.Node, off int) *html.Node {
	u := toUTF16(n.Data)
	if off < 0 || off > len(u) {
		c.throwDOM("IndexSizeError", fmt.Sprintf("The offset %d is larger than the Text node's length.", off))
	}
	nt := c.createdIn(c.ownerDocument(n), newText(fromUTF16(u[off:])))
	if c.cdata.get(n) {
		c.cdata.set(nt, true)
	}
	if parent := n.Parent; parent != nil {
		c.insertBefore(parent, nt, n.NextSibling)
		if c.hasLiveRanges() {
			idx := -1
			c.forEachBoundary(func(b *boundary) {
				if b.node == n && b.off > off {
					b.node, b.off = nt, b.off-off
				} else if b.node == parent {
					if idx < 0 {
						idx = nodeIndex(n)
					}
					if b.off == idx+1 {
						b.off++
					}
				}
			})
		}
	}
	c.replaceData(n, off, len(u)-off, "")
	return nt
}

// rangesOnMerge runs normalize's range steps for the Text node cur, about
// to be merged into node whose data was length code units long.
func (c *Context) rangesOnMerge(node, cur *html.Node, length int) {
	if !c.hasLiveRanges() {
		return
	}
	parent := cur.Parent
	idx := -1
	c.forEachBoundary(func(b *boundary) {
		if b.node == cur {
			b.node, b.off = node, b.off+length
		} else if parent != nil && b.node == parent {
			if idx < 0 {
				idx = nodeIndex(cur)
			}
			if b.off == idx {
				b.node, b.off = node, length
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Tree helpers

func nodeIndex(n *html.Node) int {
	i := 0
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		i++
	}
	return i
}

func childAt(n *html.Node, i int) *html.Node {
	ch := n.FirstChild
	for ; ch != nil && i > 0; i-- {
		ch = ch.NextSibling
	}
	return ch
}

func isCharData(n *html.Node) bool {
	return n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode
}

// nodeLength is the DOM's length of a node, in UTF-16 code units for
// character data.
func nodeLength(n *html.Node) int {
	switch n.Type {
	case html.DoctypeNode:
		return 0
	case html.TextNode, html.CommentNode, html.RawNode:
		return utf16Len(n.Data)
	}
	i := 0
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		i++
	}
	return i
}

// childToward returns the child of a that is an inclusive ancestor of b, or
// nil when a isn't an ancestor of b.
func childToward(a, b *html.Node) *html.Node {
	for x := b; x != nil; x = x.Parent {
		if x.Parent == a {
			return x
		}
	}
	return nil
}

// nextSkip returns the node following n in tree order that isn't one of its
// descendants.
func nextSkip(n *html.Node) *html.Node {
	for ; n != nil; n = n.Parent {
		if n.NextSibling != nil {
			return n.NextSibling
		}
	}
	return nil
}

func nextInTree(n *html.Node) *html.Node {
	if n.FirstChild != nil {
		return n.FirstChild
	}
	return nextSkip(n)
}

func prevInTree(n *html.Node) *html.Node {
	if p := n.PrevSibling; p != nil {
		for p.LastChild != nil {
			p = p.LastChild
		}
		return p
	}
	return n.Parent
}

// precedes reports whether a comes before b in tree order (same root).
func precedes(a, b *html.Node) bool {
	if a == b {
		return false
	}
	var pa, pb []*html.Node
	for x := a; x != nil; x = x.Parent {
		pa = append(pa, x)
	}
	for x := b; x != nil; x = x.Parent {
		pb = append(pb, x)
	}
	i, j := len(pa)-1, len(pb)-1
	for i >= 0 && j >= 0 && pa[i] == pb[j] {
		i--
		j--
	}
	if i < 0 {
		return true // a is an ancestor of b
	}
	if j < 0 {
		return false
	}
	for x := pa[i].NextSibling; x != nil; x = x.NextSibling {
		if x == pb[j] {
			return true
		}
	}
	return false
}

// comparePoints returns the position of boundary point (a, ao) relative to
// (b, bo): -1 before, 0 equal, 1 after. Both have the same root.
func comparePoints(a *html.Node, ao int, b *html.Node, bo int) int {
	if a == b {
		switch {
		case ao < bo:
			return -1
		case ao > bo:
			return 1
		}
		return 0
	}
	if ch := childToward(a, b); ch != nil {
		if nodeIndex(ch) < ao {
			return 1
		}
		return -1
	}
	if ch := childToward(b, a); ch != nil {
		if nodeIndex(ch) < bo {
			return -1
		}
		return 1
	}
	if precedes(a, b) {
		return -1
	}
	return 1
}

func cmpBoundary(a, b boundary) int { return comparePoints(a.node, a.off, b.node, b.off) }

func commonAncestor(a, b *html.Node) *html.Node {
	for x := a; x != nil; x = x.Parent {
		if containsNode(x, b) {
			return x
		}
	}
	return nil
}

// substr16 returns the code units [from, to) of s.
func substr16(s string, from, to int) string {
	u := toUTF16(s)
	from, to = min(max(from, 0), len(u)), min(max(to, 0), len(u))
	if from >= to {
		return ""
	}
	return fromUTF16(u[from:to])
}

// walkRange calls fn, in tree order, for every node after r's start and
// before its end that is contained in r or partially contained (an
// ancestor of the end node). fn returns whether to visit the descendants of
// a contained node.
func walkRange(r *liveRange, fn func(n *html.Node, contained bool) bool) {
	s, e := r.start, r.end
	if r.collapsed() || (s.node == e.node && isCharData(s.node)) {
		return
	}
	var n *html.Node
	if isCharData(s.node) || s.node.Type == html.DoctypeNode {
		n = nextSkip(s.node)
	} else if n = childAt(s.node, s.off); n == nil {
		n = nextSkip(s.node)
	}
	var stop *html.Node
	if isCharData(e.node) || e.node.Type == html.DoctypeNode {
		stop = e.node
	} else if stop = childAt(e.node, e.off); stop == nil {
		stop = nextSkip(e.node)
	}
	var endPath []*html.Node
	for x := e.node; x != nil; x = x.Parent {
		endPath = append(endPath, x)
	}
	for n != nil && n != stop {
		contained := true
		for _, x := range endPath {
			if x == n {
				contained = false
				break
			}
		}
		if fn(n, contained) || !contained {
			n = nextInTree(n)
		} else {
			n = nextSkip(n)
		}
	}
}

// ---------------------------------------------------------------------------
// Range algorithms

func (c *Context) checkBoundary(n *html.Node, off int) {
	if n.Type == html.DoctypeNode {
		c.throwDOM("InvalidNodeTypeError", "The node provided is of type 'DocumentType'.")
	}
	if l := nodeLength(n); off > l {
		c.throwDOM("IndexSizeError", fmt.Sprintf("The offset %d is larger than the node's length (%d).", off, l))
	}
}

// setBoundary implements "set the start or end".
func (c *Context) setBoundary(r *liveRange, n *html.Node, off int, start bool) {
	c.checkBoundary(n, off)
	bp := boundary{n, off}
	sameRoot := rootOf(r.start.node) == rootOf(n)
	if start {
		if !sameRoot || cmpBoundary(bp, r.end) > 0 {
			r.end = bp
		}
		r.start = bp
		return
	}
	if !sameRoot || cmpBoundary(bp, r.start) < 0 {
		r.start = bp
	}
	r.end = bp
}

func (c *Context) parentOrThrow(n *html.Node) *html.Node {
	if n.Parent == nil {
		c.throwDOM("InvalidNodeTypeError", "the given Node has no parent.")
	}
	return n.Parent
}

func (c *Context) selectNode(r *liveRange, n *html.Node) {
	p := c.parentOrThrow(n)
	i := nodeIndex(n)
	r.start, r.end = boundary{p, i}, boundary{p, i + 1}
}

func (c *Context) selectNodeContents(r *liveRange, n *html.Node) {
	if n.Type == html.DoctypeNode {
		c.throwDOM("InvalidNodeTypeError", "The node provided is of type 'DocumentType'.")
	}
	r.start, r.end = boundary{n, 0}, boundary{n, nodeLength(n)}
}

func (c *Context) rangeString(r *liveRange) string { return rangeText(r, nil) }

// rangeText returns the data of the Text nodes in r, those keep accepts.
func rangeText(r *liveRange, keep func(t *html.Node) bool) string {
	s, e := r.start, r.end
	ok := func(t *html.Node) bool { return t.Type == html.TextNode && (keep == nil || keep(t)) }
	if s.node == e.node && s.node.Type == html.TextNode {
		if !ok(s.node) {
			return ""
		}
		return substr16(s.node.Data, s.off, e.off)
	}
	var sb strings.Builder
	if ok(s.node) {
		sb.WriteString(substr16(s.node.Data, s.off, nodeLength(s.node)))
	}
	walkRange(r, func(n *html.Node, contained bool) bool {
		if contained && ok(n) {
			sb.WriteString(n.Data)
		}
		return true
	})
	if ok(e.node) {
		sb.WriteString(substr16(e.node.Data, 0, e.off))
	}
	return sb.String()
}

func (c *Context) intersectsNode(r *liveRange, n *html.Node) bool {
	if rootOf(n) != rootOf(r.start.node) {
		return false
	}
	p := n.Parent
	if p == nil {
		return true
	}
	i := nodeIndex(n)
	return comparePoints(p, i, r.end.node, r.end.off) < 0 && comparePoints(p, i+1, r.start.node, r.start.off) > 0
}

// collapsePoint returns where extract and delete collapse r to.
func collapsePoint(s, e boundary) boundary {
	if containsNode(s.node, e.node) {
		return s
	}
	ref := s.node
	for ref.Parent != nil && !containsNode(ref.Parent, e.node) {
		ref = ref.Parent
	}
	return boundary{ref.Parent, nodeIndex(ref) + 1}
}

// cloneData returns a copy of character data node n with the given data.
func (c *Context) cloneData(n *html.Node, data string) *html.Node {
	cl := c.clone(n, false)
	cl.Data = data
	return cl
}

// extractRange implements "extract" (or, with clone, "clone the contents").
func (c *Context) extractRange(r *liveRange, clone bool) *html.Node {
	s, e := r.start, r.end
	frag := c.createdIn(c.ownerDocument(s.node), c.newFragment())
	if r.collapsed() {
		return frag
	}
	if s.node == e.node && isCharData(s.node) {
		c.appendChild(frag, c.cloneData(s.node, substr16(s.node.Data, s.off, e.off)))
		if !clone {
			c.replaceData(s.node, s.off, e.off-s.off, "")
		}
		return frag
	}
	ca := commonAncestor(s.node, e.node)
	var firstPartial, lastPartial *html.Node
	startIdx, endIdx := s.off, e.off
	if !containsNode(s.node, e.node) {
		firstPartial = childToward(ca, s.node)
		startIdx = nodeIndex(firstPartial) + 1
	}
	if !containsNode(e.node, s.node) {
		lastPartial = childToward(ca, e.node)
		endIdx = nodeIndex(lastPartial)
	}
	var contained []*html.Node
	i := 0
	for ch := ca.FirstChild; ch != nil && i < endIdx; ch = ch.NextSibling {
		if i >= startIdx {
			if ch.Type == html.DoctypeNode {
				c.throwDOM("HierarchyRequestError", "The Range contains a DocumentType.")
			}
			contained = append(contained, ch)
		}
		i++
	}
	newPoint := collapsePoint(s, e)
	if firstPartial != nil && isCharData(firstPartial) {
		c.appendChild(frag, c.cloneData(s.node, substr16(s.node.Data, s.off, nodeLength(s.node))))
		if !clone {
			c.replaceData(s.node, s.off, nodeLength(s.node)-s.off, "")
		}
	} else if firstPartial != nil {
		cl := c.clone(firstPartial, false)
		c.appendChild(frag, cl)
		sub := &liveRange{start: s, end: boundary{firstPartial, nodeLength(firstPartial)}}
		c.appendChild(cl, c.extractRange(sub, clone))
	}
	for _, ch := range contained {
		if clone {
			ch = c.clone(ch, true)
		}
		c.appendChild(frag, ch)
	}
	if lastPartial != nil && isCharData(lastPartial) {
		c.appendChild(frag, c.cloneData(e.node, substr16(e.node.Data, 0, e.off)))
		if !clone {
			c.replaceData(e.node, 0, e.off, "")
		}
	} else if lastPartial != nil {
		cl := c.clone(lastPartial, false)
		c.appendChild(frag, cl)
		sub := &liveRange{start: boundary{lastPartial, 0}, end: e}
		c.appendChild(cl, c.extractRange(sub, clone))
	}
	if !clone {
		r.start, r.end = newPoint, newPoint
	}
	return frag
}

// deleteRange implements deleteContents.
func (c *Context) deleteRange(r *liveRange) {
	if r.collapsed() {
		return
	}
	s, e := r.start, r.end
	if s.node == e.node && isCharData(s.node) {
		c.replaceData(s.node, s.off, e.off-s.off, "")
		return
	}
	var remove []*html.Node
	walkRange(r, func(n *html.Node, contained bool) bool {
		if contained {
			remove = append(remove, n)
		}
		return false
	})
	newPoint := collapsePoint(s, e)
	if isCharData(s.node) {
		c.replaceData(s.node, s.off, nodeLength(s.node)-s.off, "")
	}
	for _, n := range remove {
		c.removeNode(n)
	}
	if isCharData(e.node) {
		c.replaceData(e.node, 0, e.off, "")
	}
	r.start, r.end = newPoint, newPoint
}

// insertIntoRange implements insertNode.
func (c *Context) insertIntoRange(r *liveRange, node *html.Node) {
	s := r.start
	if s.node.Type == html.RawNode || s.node.Type == html.CommentNode || (s.node.Type == html.TextNode && s.node.Parent == nil) || s.node == node {
		c.throwDOM("HierarchyRequestError", "The node can't be inserted at the Range's start.")
	}
	var ref *html.Node
	if s.node.Type == html.TextNode {
		ref = s.node
	} else {
		ref = childAt(s.node, s.off)
	}
	parent := s.node
	if ref != nil {
		parent = ref.Parent
	}
	c.validateInsert(parent, node, ref)
	if s.node.Type == html.TextNode {
		ref = c.splitText(s.node, s.off)
	}
	if node == ref {
		ref = ref.NextSibling
	}
	if node.Parent != nil {
		c.removeNode(node)
	}
	newOff := nodeLength(parent)
	if ref != nil {
		newOff = nodeIndex(ref)
	}
	if c.isFragment(node) {
		newOff += nodeLength(node)
	} else {
		newOff++
	}
	c.insertBefore(parent, node, ref)
	if r.collapsed() {
		r.end = boundary{parent, newOff}
	}
}

func (c *Context) surroundContents(r *liveRange, newParent *html.Node) {
	partial := func(n *html.Node) bool { return n.Type != html.TextNode }
	for x := r.start.node; x != nil; x = x.Parent {
		if !containsNode(x, r.end.node) && partial(x) {
			c.throwDOM("InvalidStateError", "The Range has partially selected a non-Text node.")
		}
	}
	for x := r.end.node; x != nil; x = x.Parent {
		if !containsNode(x, r.start.node) && partial(x) {
			c.throwDOM("InvalidStateError", "The Range has partially selected a non-Text node.")
		}
	}
	if newParent.Type == html.DocumentNode || newParent.Type == html.DoctypeNode {
		c.throwDOM("InvalidNodeTypeError", "The node provided is of an invalid type for surroundContents.")
	}
	frag := c.extractRange(r, false)
	if newParent.FirstChild != nil {
		c.replaceChildren(newParent, nil)
	}
	c.insertIntoRange(r, newParent)
	c.appendChild(newParent, frag)
	c.selectNode(r, newParent)
}

// contextualFragment implements createContextualFragment.
func (c *Context) contextualFragment(r *liveRange, markup string) *html.Node {
	n := r.start.node
	var el *html.Node
	switch n.Type {
	case html.ElementNode:
		el = n
	case html.TextNode, html.CommentNode:
		if p := n.Parent; p != nil && p.Type == html.ElementNode {
			el = p
		}
	}
	if el == nil || (isTag(el, "html") && c.isHTMLDoc(el)) {
		el = c.createdIn(c.ownerDocument(n), newElement("body", ""))
	}
	frag := c.createdIn(c.ownerDocument(n), c.newFragment())
	for _, x := range c.parseFragment(markup, el) {
		frag.AppendChild(x)
	}
	// Unlike innerHTML's, the fragment's scripts run once inserted.
	walkDescendants(frag, func(d *html.Node) bool {
		if isScriptElement(d) {
			c.startedScripts.del(d)
		}
		return true
	})
	return frag
}

// ---------------------------------------------------------------------------
// Geometry (synthetic, see layout.go)

// rangeRects returns the client rects of r: the boxes of the elements it
// selects whose parent it doesn't, and one per line of (partly) selected
// text.
func (c *Context) rangeRects(r *liveRange) []rect {
	var out []rect
	text := func(t *html.Node, from, to int) {
		out = append(out, c.textRects(t, from, to)...)
	}
	s, e := r.start, r.end
	if s.node == e.node && s.node.Type == html.TextNode {
		text(s.node, s.off, e.off)
		return out
	}
	if s.node.Type == html.TextNode {
		text(s.node, s.off, nodeLength(s.node))
	}
	selected := map[*html.Node]bool{}
	walkRange(r, func(n *html.Node, contained bool) bool {
		if !contained {
			return true
		}
		selected[n] = true
		switch n.Type {
		case html.ElementNode:
			if !selected[n.Parent] {
				out = append(out, c.clientRects(n)...)
			}
		case html.TextNode:
			text(n, 0, nodeLength(n))
		}
		return true
	})
	if e.node.Type == html.TextNode {
		text(e.node, 0, e.off)
	}
	return out
}

// textRects returns the boxes of code units [from, to) of Text node t, one
// per line fragment, in viewport coordinates.
func (c *Context) textRects(t *html.Node, from, to int) []rect {
	if !c.isConnected(t) {
		return nil
	}
	tree := c.layoutTree()
	b := tree.Box(t)
	if b == nil {
		return nil
	}
	start, end := byteOffset16(t.Data, from), byteOffset16(t.Data, to)
	if from < to {
		if r, n := utf8.DecodeLastRuneInString(t.Data[:start]); r >= 0x10000 && utf16Len(t.Data[:start]) > from {
			start -= n // (amid a surrogate pair)
		}
	}
	var out []rect
	for _, r := range tree.TextRects(t, start, end) {
		out = append(out, c.toViewport(b, r))
	}
	return out
}

// byteOffset16 converts an offset in UTF-16 code units to a byte offset.
func byteOffset16(s string, off int) int {
	if off <= 0 {
		return 0
	}
	n := 0
	for i, r := range s {
		if n >= off {
			return i
		}
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return len(s)
}

// pxValue parses a computed length in px.
func pxValue(v string, def float64) float64 {
	var f float64
	if _, err := fmt.Sscanf(strings.TrimSuffix(v, "px"), "%g", &f); err != nil {
		return def
	}
	return f
}

func (c *Context) rectList(rs []rect) js.Value {
	items := make([]js.Value, len(rs))
	for i, b := range rs {
		items[i] = c.domRect(b)
	}
	arr := c.array(items)
	if mk, ok := assertFunction(jsGet(c.native(), "makeRectList")); ok {
		if v, err := mk(js.Undefined, arr.Value()); err == nil {
			return v
		}
	}
	return arr.Value()
}

// unionRects implements getBoundingClientRect's union: of the rects with an
// area, else the first one.
func unionRects(rs []rect) rect {
	var u rect
	found := false
	for _, b := range rs {
		if b.w == 0 || b.h == 0 {
			continue
		}
		if !found {
			u, found = b, true
			continue
		}
		x0, y0 := min(u.x, b.x), min(u.y, b.y)
		x1, y1 := max(u.x+u.w, b.x+b.w), max(u.y+u.h, b.y+b.h)
		u = rect{x0, y0, x1 - x0, y1 - y0}
	}
	if !found && len(rs) > 0 {
		return rs[0]
	}
	return u
}

// ---------------------------------------------------------------------------
// Bindings

// rangeNodeArg converts argument i to a node that can be a boundary point
// container (Attr nodes can't in this implementation).
func (c *Context) rangeNodeArg(call *js.Call, i int, method, iface string) *html.Node {
	v := call.Arg(i)
	n := c.nodeArg(v)
	if n == nil {
		if o, ok := asObj(v); ok {
			if _, isAttr := c.attrNamesOf.Lookup(o); isAttr {
				c.throwDOM("InvalidNodeTypeError", "The node provided is of type 'Attr'.")
			}
		}
		c.throwType("Failed to execute '%s' on '%s': parameter %d is not of type 'Node'.", method, iface, i+1)
	}
	return n
}

func (c *Context) needArgs(call *js.Call, n int, method, iface string) {
	if call.Len() < n {
		c.throwType("Failed to execute '%s' on '%s': %d argument%s required, but only %d present.", method, iface, n, plural(n), call.Len())
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (c *Context) installRanges() {
	rs := c.rangeReg()
	abstract := c.defineClass("AbstractRange", nil, nil)
	// Chrome's NodeRange, between AbstractRange and Range or StaticRange,
	// has the containers
	nodeRange := c.defineClass("NodeRange", abstract, nil)
	rng := c.defineClass("Range", nodeRange, func(call *js.Call, this *js.Object) (*js.Object, error) {
		c.registerRange(this, &liveRange{start: boundary{c.doc, 0}, end: boundary{c.doc, 0}})
		return nil, nil
	})
	c.rangeObjs.rangeCls = rng
	static := c.defineClass("StaticRange", nodeRange, func(call *js.Call, this *js.Object) (*js.Object, error) {
		const pre = "Failed to construct 'StaticRange': "
		if call.Len() == 0 {
			return nil, js.TypeError(pre + "1 argument required, but only 0 present.")
		}
		var init *js.Object
		if v := call.Arg(0); !isNullish(v) {
			o, ok := asObj(v)
			if !ok {
				return nil, js.TypeError(pre + "The provided value is not of type 'StaticRangeInit'.")
			}
			init = o
		}
		member := func(k string) js.Value {
			var v js.Value
			if init != nil {
				v = jsGet(init, k)
			}
			if v.IsUndefined() {
				c.throwType(pre + "Failed to read the '" + k + "' property from 'StaticRangeInit': Required member is undefined.")
			}
			return v
		}
		node := func(k string) (*html.Node, bool) {
			v := member(k)
			if n := c.nodeArg(v); n != nil {
				return n, n.Type == html.DoctypeNode
			}
			if o, ok := asObj(v); ok {
				if _, isAttr := c.attrNamesOf.Lookup(o); isAttr {
					return nil, true
				}
			}
			c.throwType(pre + "Failed to read the '" + k + "' property from 'StaticRangeInit': Failed to convert value to 'Node'.")
			return nil, false
		}
		// Dictionary members are converted in lexicographic order.
		ec, badEnd := node("endContainer")
		eo := toUint32(member("endOffset"))
		sc, badStart := node("startContainer")
		so := toUint32(member("startOffset"))
		if badStart || badEnd {
			return nil, js.DOMException("InvalidNodeTypeError", pre+"StaticRange can't have a DocumentType or Attr boundary.")
		}
		pruneRanges(rs.static, &rs.staticMax)
		rs.static[weak.Make(this)] = &liveRange{start: boundary{sc, int(so)}, end: boundary{ec, int(eo)}}
		return nil, nil
	})
	c.rangeObjs.staticCls = static

	anyRange := func(this js.Value) *liveRange {
		if o, ok := asObj(this); ok {
			k := weak.Make(o)
			if r := rs.live[k]; r != nil {
				return r
			}
			if r := rs.static[k]; r != nil {
				return r
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	nodeRange.getter("startContainer", func(this js.Value) (js.Value, error) { return c.wrap(anyRange(this).start.node), nil })
	abstract.getter("startOffset", func(this js.Value) (js.Value, error) { return js.Int(int64(anyRange(this).start.off)), nil })
	nodeRange.getter("endContainer", func(this js.Value) (js.Value, error) { return c.wrap(anyRange(this).end.node), nil })
	abstract.getter("endOffset", func(this js.Value) (js.Value, error) { return js.Int(int64(anyRange(this).end.off)), nil })
	abstract.getter("collapsed", func(this js.Value) (js.Value, error) { return js.Bool(anyRange(this).collapsed()), nil })

	for i, k := range []string{"START_TO_START", "START_TO_END", "END_TO_END", "END_TO_START"} {
		rng.constant(k, i)
	}
	rng.getter("commonAncestorContainer", func(this js.Value) (js.Value, error) {
		r := c.thisRange(this)
		return c.wrap(commonAncestor(r.start.node, r.end.node)), nil
	})
	// changed reports a change of r to the selection holding it.
	changed := func(r *liveRange) {
		if s := rs.sel; s != nil && s.r == r {
			c.selectionChanged()
		}
	}
	setter := func(name string, start bool) {
		rng.method(name, func(call *js.Call) (js.Value, error) {
			r := c.thisRange(call.This())
			c.needArgs(call, 2, name, "Range")
			n := c.rangeNodeArg(call, 0, name, "Range")
			c.setBoundary(r, n, int(toUint32(call.Arg(1))), start)
			changed(r)
			return js.Undefined, nil
		})
	}
	setter("setStart", true)
	setter("setEnd", false)
	relative := func(name string, start bool, after int) {
		rng.method(name, func(call *js.Call) (js.Value, error) {
			r := c.thisRange(call.This())
			c.needArgs(call, 1, name, "Range")
			n := c.rangeNodeArg(call, 0, name, "Range")
			p := c.parentOrThrow(n)
			c.setBoundary(r, p, nodeIndex(n)+after, start)
			changed(r)
			return js.Undefined, nil
		})
	}
	relative("setStartBefore", true, 0)
	relative("setStartAfter", true, 1)
	relative("setEndBefore", false, 0)
	relative("setEndAfter", false, 1)
	rng.method("collapse", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		if call.Bool(0) {
			r.end = r.start
		} else {
			r.start = r.end
		}
		changed(r)
		return js.Undefined, nil
	})
	rng.method("selectNode", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 1, "selectNode", "Range")
		c.selectNode(r, c.rangeNodeArg(call, 0, "selectNode", "Range"))
		changed(r)
		return js.Undefined, nil
	})
	rng.method("selectNodeContents", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 1, "selectNodeContents", "Range")
		c.selectNodeContents(r, c.rangeNodeArg(call, 0, "selectNodeContents", "Range"))
		changed(r)
		return js.Undefined, nil
	})
	rng.method("compareBoundaryPoints", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 2, "compareBoundaryPoints", "Range")
		how := uint16(toUint32(call.Arg(0)))
		src := c.liveRangeOf(call.Arg(1))
		if src == nil {
			return js.Undefined, js.TypeError("Failed to execute 'compareBoundaryPoints' on 'Range': parameter 2 is not of type 'Range'.")
		}
		if how > 3 {
			return js.Undefined, js.DOMException("NotSupportedError", "The comparison method provided must be one of 'START_TO_START', 'START_TO_END', 'END_TO_END', or 'END_TO_START'.")
		}
		if rootOf(r.start.node) != rootOf(src.start.node) {
			return js.Undefined, js.DOMException("WrongDocumentError", "The source range is in a different document than this range.")
		}
		var this, other boundary
		switch how {
		case 0:
			this, other = r.start, src.start
		case 1:
			this, other = r.end, src.start
		case 2:
			this, other = r.end, src.end
		case 3:
			this, other = r.start, src.end
		}
		return js.Int(int64(cmpBoundary(this, other))), nil
	})
	point := func(call *js.Call, method string) (*liveRange, *html.Node, int) {
		r := c.thisRange(call.This())
		c.needArgs(call, 2, method, "Range")
		return r, c.rangeNodeArg(call, 0, method, "Range"), int(toUint32(call.Arg(1)))
	}
	rng.method("comparePoint", func(call *js.Call) (js.Value, error) {
		r, n, off := point(call, "comparePoint")
		if rootOf(n) != rootOf(r.start.node) {
			return js.Undefined, js.DOMException("WrongDocumentError", "The node provided and the Range are not in the same tree.")
		}
		c.checkBoundary(n, off)
		switch {
		case comparePoints(n, off, r.start.node, r.start.off) < 0:
			return js.Int(-1), nil
		case comparePoints(n, off, r.end.node, r.end.off) > 0:
			return js.Int(1), nil
		}
		return js.Int(0), nil
	})
	rng.method("isPointInRange", func(call *js.Call) (js.Value, error) {
		r, n, off := point(call, "isPointInRange")
		if rootOf(n) != rootOf(r.start.node) {
			return js.Bool(false), nil
		}
		c.checkBoundary(n, off)
		in := comparePoints(n, off, r.start.node, r.start.off) >= 0 && comparePoints(n, off, r.end.node, r.end.off) <= 0
		return js.Bool(in), nil
	})
	rng.method("intersectsNode", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 1, "intersectsNode", "Range")
		return js.Bool(c.intersectsNode(r, c.rangeNodeArg(call, 0, "intersectsNode", "Range"))), nil
	})
	rng.method("deleteContents", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.deleteRange(r)
		changed(r)
		return js.Undefined, nil
	})
	rng.method("extractContents", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		f := c.extractRange(r, false)
		changed(r)
		return c.wrap(f), nil
	})
	rng.method("cloneContents", func(call *js.Call) (js.Value, error) {
		return c.wrap(c.extractRange(c.thisRange(call.This()), true)), nil
	})
	rng.method("insertNode", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 1, "insertNode", "Range")
		c.insertIntoRange(r, c.rangeNodeArg(call, 0, "insertNode", "Range"))
		changed(r)
		return js.Undefined, nil
	})
	rng.method("surroundContents", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 1, "surroundContents", "Range")
		c.surroundContents(r, c.rangeNodeArg(call, 0, "surroundContents", "Range"))
		changed(r)
		return js.Undefined, nil
	})
	rng.method("cloneRange", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		cp := *r
		return c.newRangeObject(&cp).Value(), nil
	})
	rng.method("detach", func(call *js.Call) (js.Value, error) {
		c.thisRange(call.This())
		return js.Undefined, nil
	})
	rng.method("toString", func(call *js.Call) (js.Value, error) {
		return js.Str(c.rangeString(c.thisRange(call.This()))), nil
	})
	rng.method("createContextualFragment", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.needArgs(call, 1, "createContextualFragment", "Range")
		return c.wrap(c.contextualFragment(r, htmlString(call.Arg(0)))), nil
	})
	rng.method("getClientRects", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.cssAnimCatchUp(r.start.node, true)
		return c.rectList(c.rangeRects(r)), nil
	})
	rng.method("getBoundingClientRect", func(call *js.Call) (js.Value, error) {
		r := c.thisRange(call.This())
		c.cssAnimCatchUp(r.start.node, true)
		return c.domRect(unionRects(c.rangeRects(r))), nil
	})

	if doc := c.classes()["Document"]; doc != nil {
		doc.method("createRange", func(call *js.Call) (js.Value, error) {
			d := c.thisNode(call.This())
			return c.newRangeObject(&liveRange{start: boundary{d, 0}, end: boundary{d, 0}}).Value(), nil
		})
		c.installCaretFromPoint(doc) // caret.go
	}
	c.installSelection() // selection.go
}
