package browser

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Sequential focus navigation: where the Tab key moves the focus, as
// Blink's FocusController does. It goes through one tabScope after the
// other, each in the order of its tabindexes: a document, and inside it,
// in the place of the element they belong to, shadow trees, the nodes of
// slots, popovers with their invokers and the documents of frames.

// focusStart is where Tab goes on from while no element has the focus: a
// node, or the place of one that was removed.
type focusStart struct {
	node         *html.Node
	parent, next *html.Node // of the removed one
}

// removed follows the removal of n, a child of parent that was before next.
func (s *focusStart) removed(n, parent, next *html.Node) {
	switch {
	case s.node != nil:
		if containsNode(n, s.node) {
			*s = focusStart{parent: parent, next: next}
		}
	case s.parent == nil:
	case containsNode(n, s.parent):
		s.parent, s.next = parent, next
	case s.next == n:
		s.next = next
	}
}

// element is the element Tab goes on from.
func (c *Context) startElement(backward bool) *html.Node {
	if c.focused != nil {
		return c.focused
	}
	s := c.focus.start
	n := s.node
	if n == nil && s.parent != nil {
		if backward {
			// the first element after the place
			for n = s.next; n == nil || n.Type != html.ElementNode; n = nextInOrder(n) {
				if n == nil {
					return nil
				}
			}
			return n
		}
		// the last one before it
		n = s.parent
		prev := s.parent.LastChild
		if s.next != nil {
			prev = s.next.PrevSibling
		}
		for ; prev != nil; prev = prev.LastChild {
			for prev != nil && prev.Type != html.ElementNode {
				prev = prev.PrevSibling
			}
			if prev == nil {
				break
			}
			n = prev
		}
	}
	for n != nil && n.Type != html.ElementNode {
		n = c.parentOrHost(n)
	}
	if n == nil || !c.isConnected(n) {
		return nil
	}
	return n
}

// nextInOrder is the node after n and what is in it, in tree order.
func nextInOrder(n *html.Node) *html.Node {
	if n.FirstChild != nil {
		return n.FirstChild
	}
	for ; n != nil; n = n.Parent {
		if n.NextSibling != nil {
			return n.NextSibling
		}
	}
	return nil
}

// moveFocus moves the focus to the next element, or the one before. Past
// either end the focus leaves the page, and comes in at that end again
// with the next Tab, there being nothing else that it can go to here.
func (c *Context) moveFocus(backward bool) {
	how := focusHow{keys: true, back: backward}
	doc := c.focusedDoc()
	if n := doc.focused; n != nil && isDateInput(n) && doc.dateTab(n, backward) {
		return
	}
	var start *html.Node
	if !doc.topDoc().focus.away {
		start = doc.startElement(backward)
	}
	to, n := doc.nextFocus(start, backward)
	switch {
	case to == nil:
		if doc.blur(); doc.disposed || doc.focused != nil {
			return
		}
		doc.focus.start = focusStart{}
		if top := doc.topDoc(); !top.focus.away {
			top.focus.away = true
			doc.fireWindow("blur", false, false)
		}
	case n == nil: // a frame with nothing in it to focus
		to.focusInto(how)
	default:
		to.focusTo(n, how)
	}
}

// nextFocus finds the element after start (nil: from the document's
// beginning, or its end), and its document. A nil element is a frame's
// document.
func (c *Context) nextFocus(start *html.Node, backward bool) (*Context, *html.Node) {
	for {
		s := c.documentScope()
		if start != nil {
			s = c.tabScopeOf(start)
		}
		if n := c.tabAcross(s, start, backward); n != nil {
			return c.tabInto(n, backward)
		}
		f := c.bctx()
		if f == nil || f.parent == nil || f.owner == nil || f.element == nil {
			return nil, nil
		}
		c, start = f.owner, f.element
	}
}

// tabInto goes into the documents of a frame element that Tab gets to.
func (c *Context) tabInto(n *html.Node, backward bool) (*Context, *html.Node) {
	f := c.frameOf(n)
	if f == nil || f.ctx == nil || f.ctx.disposed {
		return c, n
	}
	if in := f.ctx.tabAcross(f.ctx.documentScope(), nil, backward); in != nil {
		return f.ctx.tabInto(in, backward)
	}
	return f.ctx, nil
}

// tabScope is elements that Tab goes through in one order.
type tabScope struct {
	c     *Context
	owner *html.Node   // the element of the scope around it that it belongs to
	nodes []*html.Node // in tree order
}

func (c *Context) documentScope() *tabScope { return c.newTabScope(nil, childNodes(c.Document())) }

// shadowScope is the one of a host's shadow tree.
func (c *Context) shadowScope(host *html.Node) *tabScope {
	return c.newTabScope(host, childNodes(c.shadowRoots.get(host)))
}

// slotScope is the one of the nodes in a slot, or of its own content.
func (c *Context) slotScope(slot *html.Node) *tabScope {
	in := c.slottables(slot)
	if len(in) == 0 {
		in = childNodes(slot)
	}
	return c.newTabScope(slot, in)
}

// popoverInvoker is the element that an open popover was opened with.
func (c *Context) popoverInvoker(n *html.Node) *html.Node {
	if c.sel.popovers.some() {
		if st := c.sel.popovers.get(n); st != nil && st.showing && st.invoker != nil && c.isConnected(st.invoker) {
			return st.invoker
		}
	}
	return nil
}

// invokedPopover is the open popover that n opened.
func (c *Context) invokedPopover(n *html.Node) *html.Node {
	for _, p := range c.sel.topLayer {
		if c.popoverInvoker(p) == n {
			return p
		}
	}
	return nil
}

func (c *Context) newTabScope(owner *html.Node, roots []*html.Node) *tabScope {
	s := &tabScope{c: c, owner: owner}
	shadow := owner != nil && !isSlot(owner) || owner != nil && c.shadowHosts.get(rootOf(owner)) != nil
	var walk func(n *html.Node, top bool)
	walk = func(n *html.Node, top bool) {
		if n.Type != html.ElementNode || !top && c.popoverInvoker(n) != nil {
			return
		}
		s.nodes = append(s.nodes, n)
		if c.shadowRoots.get(n) != nil || isSlot(n) && shadow && c.shadowHosts.get(rootOf(n)) != nil {
			return // (scopes of their own)
		}
		if children := c.readingFlow(n); children != nil {
			for _, ch := range children {
				walk(ch, false)
			}
			return
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch, false)
		}
	}
	for _, n := range roots {
		walk(n, owner != nil)
	}
	return s
}

// tabScopeOf is the scope n is in.
func (c *Context) tabScopeOf(n *html.Node) *tabScope {
	for x := n; ; x = x.Parent {
		if inv := c.popoverInvoker(x); inv != nil {
			return c.newTabScope(inv, []*html.Node{x})
		}
		p := x.Parent
		switch {
		case p == nil:
			if host := c.shadowHosts.get(x); host != nil {
				return c.shadowScope(host)
			}
			return c.documentScope()
		case p.Type != html.ElementNode:
		case c.shadowRoots.get(p) != nil:
			if slot := c.assignedSlot(x); slot != nil {
				return c.slotScope(slot)
			}
		case isSlot(p) && c.shadowHosts.get(rootOf(p)) != nil:
			return c.slotScope(p)
		}
	}
}

// tabIndex is the place of an element in its scope's order: 0 and more, or
// less than 0 for what Tab passes by.
func (c *Context) tabIndex(n *html.Node) int64 {
	if v, ok := parseHTMLInt(attr(n, "tabindex")); ok {
		return v
	}
	if c.tabOwner(n) || c.tabStop(n) {
		return 0
	}
	return -1
}

// tabOwner reports whether Tab does not stop at n, but in the scope that
// belongs to it.
func (c *Context) tabOwner(n *html.Node) bool {
	if isSlot(n) {
		return c.shadowHosts.get(rootOf(n)) != nil
	}
	return c.shadowRoots.get(n) != nil && (c.delegatesFocus(n) || !c.tabStop(n))
}

// tabStop reports whether Tab stops at n.
func (c *Context) tabStop(n *html.Node) bool {
	if v, ok := parseHTMLInt(attr(n, "tabindex")); ok && v < 0 {
		return false
	}
	if !c.isFocusable(n) {
		// what scrolls, with nothing in it to go to
		if !c.focusableScroller(n) {
			return false
		}
		in := c.newTabScope(nil, childNodes(n))
		return !slices.ContainsFunc(in.nodes, c.tabStop)
	}
	return !isTag(n, "input") || inputType(n) != "radio" || c.radioStop(n)
}

// radioStop reports whether Tab stops at a radio button: at one of a
// group, the checked one, else the one that had the focus last, and at
// none of the group it comes from.
func (c *Context) radioStop(n *html.Node) bool {
	if attr(n, "name") == "" {
		return true
	}
	last := false
	for _, o := range c.radioGroup(n) {
		if o != n && (o == c.focused || c.isChecked(o) && !c.isDisabled(o)) {
			return false
		}
		last = last || slices.Contains(c.focus.radios, o)
	}
	return !last || c.isChecked(n) || slices.Contains(c.focus.radios, n)
}

// next finds the stop or owner after cur in the scope's order.
func (s *tabScope) next(cur *html.Node, backward bool) *html.Node {
	c, nodes := s.c, s.nodes
	if backward {
		nodes = slices.Clone(nodes)
		slices.Reverse(nodes)
	}
	visit := func(n *html.Node) int64 {
		v, ok := parseHTMLInt(attr(n, "tabindex"))
		if ok && v < 0 || !c.tabOwner(n) && !c.tabStop(n) {
			return -1
		}
		return v
	}
	from, at := int64(-1), -1
	if cur != nil {
		for x := cur; x != nil && at < 0; x = x.Parent {
			at = slices.Index(nodes, x)
		}
		if from = c.tabIndex(cur); from < 0 {
			// what is not in the order: on from its place in the tree
			for _, n := range nodes[at+1:] {
				if visit(n) >= 0 {
					return n
				}
			}
			return nil
		}
	}
	// after cur, those of its tabindex; then of the next one: tabindex 0
	// is the last
	rank := func(i int64) int64 {
		if i == 0 {
			i = 1 << 40
		}
		if backward {
			i = -i
		}
		return i
	}
	var best *html.Node
	var bestRank int64
	for i, n := range nodes {
		v := visit(n)
		if v < 0 {
			continue
		}
		r := rank(v)
		if from >= 0 {
			if r < rank(from) || r == rank(from) && i <= at {
				continue
			}
		}
		if best == nil || r < bestRank {
			best, bestRank = n, r
		}
	}
	return best
}

// tabWithin finds the element after cur in a scope and those in it.
func (c *Context) tabWithin(s *tabScope, cur *html.Node, backward bool) *html.Node {
	for {
		n := s.next(cur, backward)
		if n == nil {
			return nil
		}
		in := c.tabOwned(n)
		if in == nil || !backward && !c.tabOwner(n) {
			return n
		}
		if x := c.tabWithin(in, nil, backward); x != nil {
			return x
		}
		if !c.tabOwner(n) {
			return n
		}
		cur = n
	}
}

// tabOwned is the scope that belongs to n (nil: none).
func (c *Context) tabOwned(n *html.Node) *tabScope {
	switch {
	case c.shadowRoots.get(n) != nil:
		return c.shadowScope(n)
	case isSlot(n) && c.shadowHosts.get(rootOf(n)) != nil:
		return c.slotScope(n)
	}
	if p := c.invokedPopover(n); p != nil {
		return c.newTabScope(n, []*html.Node{p})
	}
	return nil
}

// tabAcross finds the element after cur, in what belongs to it, its scope
// or those around that.
func (c *Context) tabAcross(s *tabScope, cur *html.Node, backward bool) *html.Node {
	if cur != nil && !backward {
		if in := c.tabOwned(cur); in != nil {
			if n := c.tabWithin(in, nil, false); n != nil {
				return n
			}
		}
	}
	for {
		if n := c.tabWithin(s, cur, backward); n != nil {
			return n
		}
		if cur = s.owner; cur == nil {
			return nil
		}
		if backward && !c.tabOwner(cur) && c.tabStop(cur) {
			return cur
		}
		s = c.tabScopeOf(cur)
	}
}

// readingFlow is the children of a box whose reading-flow says in which
// order they are read (nil: that of the tree).
func (c *Context) readingFlow(n *html.Node) []*html.Node {
	if n.FirstChild == nil {
		return nil
	}
	es := c.cssStyleOf(n, "")
	if es == nil {
		return nil
	}
	flow := c.cssGet(es, "reading-flow")
	if flow == "normal" || flow == "" {
		return nil
	}
	b := c.lyBox(n)
	if b == nil || b.Style == nil {
		return nil
	}
	type item struct {
		n         *html.Node
		read, ord float64
		x, y      float64
	}
	var items []item
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		it := item{n: ch}
		if es := c.cssStyleOf(ch, ""); es != nil {
			it.read, _ = strconv.ParseFloat(c.cssGet(es, "reading-order"), 64)
			it.ord, _ = strconv.ParseFloat(c.cssGet(es, "order"), 64)
		}
		if cb := c.lyBox(ch); cb != nil {
			r := cb.BorderBox()
			it.x, it.y = r.X, r.Y
		}
		if b.Style.RTL {
			it.x = -it.x
		}
		items = append(items, it)
	}
	columns := flow == "grid-columns"
	if flow == "flex-visual" {
		columns = b.Style.FlexDirection == layout.FlexColumn || b.Style.FlexDirection == layout.FlexColumnReverse
	}
	slices.SortStableFunc(items, func(p, q item) int {
		if d := cmp.Compare(p.read, q.read); d != 0 {
			return d
		}
		switch flow {
		case "flex-flow", "grid-order":
			return cmp.Compare(p.ord, q.ord)
		case "flex-visual", "grid-rows", "grid-columns":
			if columns {
				return cmp.Or(cmp.Compare(p.x, q.x), cmp.Compare(p.y, q.y))
			}
			return cmp.Or(cmp.Compare(p.y, q.y), cmp.Compare(p.x, q.x))
		}
		return 0
	})
	out := make([]*html.Node, len(items))
	for i, it := range items {
		out[i] = it.n
	}
	return out
}
