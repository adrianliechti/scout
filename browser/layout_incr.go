package browser

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Incremental layout: after the document changes, the last layout is
// brought up to date with the changes instead of laying out the document
// anew. The changes are the DOM mutations that layout reads (recorded as
// they happen, lyNoteMutation), the state changes of controls
// (lyStateChanged), element scrolling (lyScrolled), and the styles the
// cascade dropped since (cssState.takeDropped; all of them after a
// change of the style sheets), each restyled and compared with its old
// layout style, which it keeps when equal:
//
//   - styles that change only what painting reads are set on the boxes
//     in place (layout.Tree.RestyleNodes);
//   - other changes lay out again the elements whose boxes change and
//     their ancestors, reusing the boxes of the rest and their layouts
//     (layout.Relayout);
//   - scrolling moves the boxes in scroll containers (layout.Tree.Reposition);
//   - another size of the viewport lays out what it gives other
//     constraints, reusing the boxes (layout.Relayout);
//   - a web font that loads gives the styles of the text it sets other
//     fonts (lyStyler.refont), and those elements are laid out again.
//
// What the changes can't describe (the image sizes a
// screenshot loads, an attached shadow root, too many changes, a change
// of state not recorded) lays the document out anew, as does every
// lyMaxIncremental-th layout.

// lyChange is a change of the document since the last layout.
type lyChange struct {
	kind  uint8
	n     *html.Node   // the node changed: the parent of a child list, an element, a text node
	added []*html.Node // nodes inserted in a child list
	slots bool         // slots of a shadow tree were inserted or removed
	attr  string       // the attribute changed
}

const (
	lyChChildren uint8 = iota // a child list (childList)
	lyChAttr                  // an attribute layout reads (attributes)
	lyChData                  // a text node's data (characterData)
	lyChState                 // a control's value, checkedness or selection
)

// lyMaxChanges bounds the changes recorded: past it, the next layout is
// computed anew.
const lyMaxChanges = 4096

// lyMaxCompared bounds the changed layout styles an update compares with
// their old ones for what they change (SameLayout).
const lyMaxCompared = 2048

// lyMaxIncremental is how many layouts in a row are incremental: the next
// one is computed anew, which forgets the layout styles of elements no
// longer in the document.
const lyMaxIncremental = 1000

// lyIncremental turns incremental layout on; lyVerify (the environment
// variable SCOUT_VERIFY_LAYOUT) checks each incremental layout against
// one computed anew, and panics when they differ.
var (
	lyIncremental = true
	lyVerify      = os.Getenv("SCOUT_VERIFY_LAYOUT") != ""
)

// lyNoteMutation records a DOM mutation for the next layout.
func (c *Context) lyNoteMutation(rec *mutationRecord) {
	ly := c.ly
	if ly == nil || ly.last == nil {
		return
	}
	ly.seen++
	t := rec.target
	if ly.full || !c.isConnected(t) || c.lyAttrOnly(rec, true) {
		// (out of the document, or a change of styles only: the
		// cascade drops the styles it changes)
		return
	}
	switch rec.typ {
	case "childList":
		ly.changes = append(ly.changes, lyChange{kind: lyChChildren, n: t, added: rec.added,
			slots: c.shadowHosts.get(rootOf(t)) != nil && (hasSlot(rec.added) || hasSlot(rec.removed))})
	case "attributes":
		ly.changes = append(ly.changes, lyChange{kind: lyChAttr, n: t, attr: rec.attrName})
	case "characterData":
		ly.changes = append(ly.changes, lyChange{kind: lyChData, n: t})
	default:
		ly.full = true
	}
	ly.bound()
}

// hasSlot reports whether there is a <slot> in the trees of nodes.
func hasSlot(nodes []*html.Node) bool {
	found := false
	for _, n := range nodes {
		found = found || isSlot(n)
		walkDescendants(n, func(n *html.Node) bool {
			found = found || isSlot(n)
			return !found
		})
	}
	return found
}

// lyStateChanged notes a change of the state of controls that layout
// reads outside the cascade (a value, checkedness, selection): like a DOM
// change, it bumps the mutation version, and records the elements for
// the next layout.
func (c *Context) lyStateChanged(nodes ...*html.Node) { c.lyBump(true, nodes...) }

// lyImageChanged notes that an image's natural size may have changed
// (it loaded, failed or has another source), which its box's size may
// depend on.
func (c *Context) lyImageChanged(n *html.Node) { c.lyBump(false, n) }

// lyBump bumps the mutation version for a change of state, and records
// the elements for the next layout. The cascade keeps its styles, but for
// those a control's state decides (form, formStateChanged).
func (c *Context) lyBump(form bool, nodes ...*html.Node) {
	c.mutationVersion++
	if form {
		c.autoDirChanged(nodes)
	}
	if form {
		for _, n := range nodes {
			c.formStateChanged(n)
		}
	}
	if st := c.css; st != nil && st.accounted == c.mutationVersion-1 {
		st.accounted = c.mutationVersion
	}
	ly := c.ly
	if ly == nil || ly.last == nil {
		return
	}
	ly.seen++
	for _, n := range nodes {
		if n != nil {
			ly.changes = append(ly.changes, lyChange{kind: lyChState, n: n})
		}
	}
	ly.bound()
}

// autoDirChanged notes the directionality of dir=auto text controls,
// which their values decide: when it changes, so may what :dir() matches
// and the direction the control computes (an element state selectors
// read).
func (c *Context) autoDirChanged(nodes []*html.Node) {
	for _, n := range nodes {
		if n == nil || n.Type != html.ElementNode || !strings.EqualFold(strings.TrimSpace(attr(n, "dir")), "auto") ||
			!isTag(n, "textarea") && !isTextLike(n) {
			continue
		}
		d := c.selAutoDirection(n)
		if old, ok := c.autoDirs.lookup(n); ok && old == d {
			continue
		}
		c.autoDirs.set(n, d)
		c.elemStateVersion++
	}
}

// lyScrolled notes that an element scrolled: the boxes in it move.
func (c *Context) lyScrolled() {
	c.lyState().scrolled++
	c.cvFrame()
}

// lyRelayoutAll makes the next layout one computed anew (a change the
// recorded changes don't describe).
func (c *Context) lyRelayoutAll() {
	if ly := c.ly; ly != nil {
		ly.full = true
		ly.changes = nil
	}
}

func (ly *lyState) bound() {
	if len(ly.changes) > lyMaxChanges {
		ly.full = true
		ly.changes = nil
	}
}

// lyLaidOut makes tree the current layout, the one the next updates.
func (c *Context) lyLaidOut(tree *layout.Tree, st *cssState, vw, vh float64, full bool) {
	c.viewportChanged(vw, vh)
	ly := c.lyState()
	lc := &layoutState{mut: c.mutationVersion, key: st.cacheKey, epoch: ly.epoch, styled: ly.styled, scrolled: ly.scrolled,
		fonts: c.fontsGen(), vw: vw, vh: vh, tree: tree}
	c.layoutCache = lc
	ly.last, ly.lastMut = lc, c.mutationVersion
	clear(ly.changes) // (keep no node that goes)
	ly.changes, ly.seen, ly.full = ly.changes[:0], 0, false
	if full {
		ly.incremental = 0
	} else {
		ly.incremental++
	}
}

// lyUpdate brings the last layout up to date with the changes since (see
// above), nil when it cannot: the document is laid out anew then.
func (c *Context) lyUpdate(st *cssState, vw, vh, sx, sy float64) *layout.Tree {
	ly := c.lyState()
	last := ly.last
	if !lyIncremental || last == nil || ly.full || last.epoch != ly.epoch ||
		c.mutationVersion-ly.lastMut != ly.seen || ly.incremental >= lyMaxIncremental {
		return nil
	}
	dropped, all := st.takeDropped()
	if all {
		// (other sheets, or a change the cascade drops every style for:
		// every element is styled again, and the layout keeps what keeps
		// its layout style)
		dropped = make([]*html.Node, 0, len(ly.styles))
		for n := range ly.styles {
			dropped = append(dropped, n)
		}
		for k := range ly.pseudo {
			if _, ok := ly.styles[k.n]; !ok {
				dropped = append(dropped, k.n)
			}
		}
	}
	// the layout styles of the elements to style again move to old: the
	// styler styles them anew (keeping a style equal to the old one), and
	// answers for the others from their entries
	old := map[*html.Node]lyEntry{}
	oldPseudo := map[cssStyleKey]lyEntry{}
	move := func(n *html.Node) {
		if e, ok := ly.styles[n]; ok {
			old[n] = e
			delete(ly.styles, n)
		}
		for _, p := range [...]string{"before", "after", "marker"} {
			k := cssStyleKey{n, p}
			if e, ok := ly.pseudo[k]; ok {
				oldPseudo[k] = e
				delete(ly.pseudo, k)
			}
		}
		if isTag(n, "details") {
			k := cssStyleKey{n, "details-content"}
			if e, ok := ly.pseudo[k]; ok {
				oldPseudo[k] = e
				delete(ly.pseudo, k)
			}
		}
		if isTag(n, "input") {
			for _, p := range [...]string{fileButton, layout.SpinButton, layout.ClearButton, layout.PickerIndicator, layout.SwatchWrapper, layout.Swatch} {
				k := cssStyleKey{n, p}
				if e, ok := ly.pseudo[k]; ok {
					oldPseudo[k] = e
					delete(ly.pseudo, k)
				}
			}
		}
		if ly.backdrops {
			k := cssStyleKey{n, "backdrop"}
			if e, ok := ly.pseudo[k]; ok {
				oldPseudo[k] = e
				delete(ly.pseudo, k)
			}
		}
	}
	self := map[*html.Node]bool{} // the nodes whose boxes are built anew
	for _, n := range dropped {
		move(n)
		if r := c.lyDrawnIn(n); r != nil {
			self[r] = true // (its drawing may move the HTML it shows)
		}
	}
	for n := range ly.drawn {
		switch {
		case !c.isConnected(n):
			delete(ly.drawn, n)
		case all:
			self[n] = true
		}
	}
	// controls look otherwise under the mouse
	for _, pair := range [...][2]*html.Node{{last.key.hovered, st.cacheKey.hovered}, {last.key.pressed, st.cacheKey.pressed}} {
		for _, n := range pair {
			if pair[0] == pair[1] {
				break
			}
			if n = c.lookedControl(n); n != nil {
				move(n)
			}
		}
	}
	// a control or image is styled again when what it shows may change
	stateful := func(n *html.Node) {
		for p := n; p != nil; p = p.Parent {
			if p.Type == html.ElementNode && lyHasState(p) {
				move(p)
				self[p] = true
			}
		}
	}
	for _, ch := range ly.changes {
		n := ch.n
		self[n] = true
		stateful(n)
		switch ch.kind {
		case lyChChildren:
			for _, a := range ch.added {
				self[a] = true
				move(a)
			}
			if c.shadowRoots.get(n) != nil {
				c.lySlotsChanged(n, self) // other nodes are assigned
			}
			if ch.slots {
				c.lySlotsChanged(c.shadowHosts.get(rootOf(n)), self)
			}
		case lyChAttr:
			move(n)
			// (an attribute can change how the children render: <details
			// open>, list numbering...)
			for k := n.FirstChild; k != nil; k = k.NextSibling {
				if k.Type == html.ElementNode {
					move(k)
				}
			}
			switch {
			case ch.attr == "slot" && n.Parent != nil && c.shadowRoots.get(n.Parent) != nil:
				c.lySlotsChanged(n.Parent, self)
			case ch.attr == "name" && isSlot(n):
				if host := c.shadowHosts.get(rootOf(n)); host != nil {
					c.lySlotsChanged(host, self)
				}
			}
		case lyChState:
			move(n)
		}
	}
	if root := documentElement(c.doc); root != nil {
		if _, ok := old[root]; ok {
			// (whose overflow the viewport takes: bodyOverflows)
			for k := root.FirstChild; k != nil; k = k.NextSibling {
				if isTag(k, "body") {
					move(k)
				}
			}
		}
	}
	s := &lyStyler{c: c, st: st, old: old, oldPseudo: oldPseudo, styles: ly.styles, pseudo: ly.pseudo,
		refonts: last.fonts != c.fontsGen()}
	defer func() { s.old, s.oldPseudo = nil, nil }() // (the tree keeps the styler)
	st.pin()
	defer st.unpin()
	if s.refonts {
		// a web font loaded (or the faces changed): the styles of the
		// elements whose text it sets take their new fonts, and those
		// elements are laid out again (classify)
		for n, e := range ly.styles {
			if nl := s.refont(e.ls, e.es); nl != e.ls {
				old[n] = e
				ly.styles[n] = lyEntry{es: e.es, ls: nl}
			}
		}
		for k, e := range ly.pseudo {
			if nl := s.refont(e.ls, e.es); nl != e.ls {
				oldPseudo[k] = e
				ly.pseudo[k] = lyEntry{es: e.es, ls: nl}
			}
		}
	}
	if g := &ly.generated; g.used && (g.stale || len(ly.changes) > 0 || len(old) > 0 || len(oldPseudo) > 0) {
		// what is above a change may count from now on
		seen := map[*html.Node]bool{}
		changed := func(n *html.Node) {
			for ; n != nil && !seen[n]; n = c.lyFlatParent(n) {
				seen[n] = true
				if e, ok := ly.styles[n]; ok && e.quiet {
					e.quiet = false
					ly.styles[n] = e
				}
			}
		}
		for n := range self {
			changed(n)
		}
		for n := range old {
			changed(n)
		}
		for k := range oldPseudo {
			changed(k.n)
		}
		for _, n := range dropped {
			changed(n)
		}
		s.lyRegenerate(documentElement(c.doc), func(k cssStyleKey) {
			if e, ok := ly.pseudo[k]; ok {
				oldPseudo[k] = e
				delete(ly.pseudo, k)
			}
		})
	}
	// the restyled elements whose new styles change only painting (past
	// lyMaxCompared changed styles, comparing them costs more than laying
	// their elements out again)
	var paint []*html.Node
	same := layout.SameLayouts{}
	compared := 0
	classify := func(n *html.Node, old, ls *layout.Style) {
		switch {
		case ls == old:
		case old == nil || ls == nil || compared >= lyMaxCompared:
			self[n] = true
		default:
			if compared++; same.Same(old, ls) {
				paint = append(paint, n)
			} else {
				self[n] = true
			}
		}
	}
	// When a subtree becomes display:none, only its root needs a
	// layout style to remove its boxes. The entries below it have
	// already been removed by move. Layout will ask for them again
	// when the subtree is shown. Follow only parents being restyled,
	// remembering the result for their other children.
	hidden := make(map[*html.Node]bool)
	var skipped func(*html.Node) bool
	skipped = func(n *html.Node) bool {
		if _, ok := old[n]; !ok {
			return false
		}
		if v, ok := hidden[n]; ok {
			return v
		}
		v := skipped(c.lyFlatParent(n)) || s.Style(n) == nil
		hidden[n] = v
		return v
	}
	for n, e := range old {
		if !c.isConnected(n) || skipped(c.lyFlatParent(n)) {
			continue
		}
		classify(n, e.ls, s.Style(n))
	}
	for k, e := range oldPseudo {
		if !c.isConnected(k.n) || skipped(k.n) {
			continue
		}
		// These pseudo-elements aren't part of the before/after boxes
		// restyled in place.
		if k.pseudo == "backdrop" || k.pseudo == "details-content" {
			if s.PseudoStyle(k.n, k.pseudo) != e.ls {
				self[k.n] = true
			}
			continue
		}
		classify(k.n, e.ls, s.PseudoStyle(k.n, k.pseudo))
	}
	scrolled := last.scrolled != ly.scrolled
	tree := last.tree
	if len(paint) > 0 {
		// restyled in place: a relayout reuses the boxes with their new
		// styles
		if nt := tree.RestyleNodes(s, paint, same); nt != nil {
			tree = nt
		} else {
			for _, n := range paint {
				self[n] = true // their boxes get their styles as they are built anew
			}
		}
	}
	if len(self) == 0 && last.vw == vw && last.vh == vh {
		// (restyled: kept the layout)
		ly.restyles++
		if scrolled {
			tree = tree.Reposition()
		}
		st.clearStale()
		c.lyLaidOut(tree, st, vw, vh, false)
		if lyVerify {
			c.lyCheck(tree, st, vw, vh, sx, sy)
		}
		return tree
	}
	dirty := make(map[*html.Node]bool, 4*len(self))
	for n := range self {
		for p := n; p != nil && !dirty[p]; p = c.lyFlatParent(p) {
			dirty[p] = true
		}
	}
	root := documentElement(c.doc)
	tree = layout.Relayout(tree, root, s, func(n *html.Node) bool { return dirty[n] },
		c.layoutOptions(vw, vh, sx, sy))
	ly.layouts++
	st.clearStale()
	c.lyLaidOut(tree, st, vw, vh, false)
	if lyVerify {
		c.lyCheck(tree, st, vw, vh, sx, sy)
	}
	return tree
}

// lySlotsChanged notes that the nodes assigned to the slots of host's
// shadow tree may have changed: the slots are built anew.
func (c *Context) lySlotsChanged(host *html.Node, self map[*html.Node]bool) {
	root := c.shadowRoots.get(host)
	if root == nil {
		return
	}
	walkDescendants(root, func(n *html.Node) bool {
		if isSlot(n) {
			self[n] = true
		}
		return true
	})
}

// lyFlatParent returns the parent of n in the flat tree layout builds
// boxes from: a shadow root's is its host, a host's child's its slot.
func (c *Context) lyFlatParent(n *html.Node) *html.Node {
	p := n.Parent
	if p == nil {
		return c.shadowHosts.get(n)
	}
	if p.Type == html.ElementNode && c.shadowRoots.get(p) != nil {
		if s := c.assignedSlot(n); s != nil {
			return s
		}
	}
	return p
}

// lyCheck compares an incremental layout with the layout computed anew
// (lyVerify), and panics when they differ.
func (c *Context) lyCheck(tree *layout.Tree, st *cssState, vw, vh, sx, sy float64) {
	ly := c.lyState()
	s := &lyStyler{c: c, st: st, old: ly.styles, oldPseudo: ly.pseudo,
		styles: map[*html.Node]lyEntry{}, pseudo: map[cssStyleKey]lyEntry{}}
	st.pin()
	d := ""
	if g := &ly.generated; g.used && !maps.EqualFunc(g.texts, s.lyGenerate(documentElement(c.doc)), slices.Equal[[]string]) {
		d = "other counters"
	}
	full := layout.Layout(documentElement(c.doc), s, c.layoutOptions(vw, vh, sx, sy))
	st.unpin()
	if d == "" {
		d = layout.Diff(tree, full)
	}
	if d != "" {
		if lyVerifyFailed != nil {
			lyVerifyFailed(d)
			return
		}
		panic(fmt.Sprintf("scout: incremental layout differs from a complete one: %s", d))
	}
}

// lyVerifyFailed, when set, gets the differences lyCheck finds instead of
// a panic (tests).
var lyVerifyFailed func(diff string)
