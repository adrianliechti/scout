package browser

// Which rules a change of an element's class, id or attributes, or of its
// place among its siblings, makes match other elements than before. An
// index of the selectors tells, for each name they use, where the subjects
// of the rules that use it are: the element that has it, those below, or
// those after. Only these elements are looked at, and of them only those
// for which a rule matches now and did not when they were styled, or the
// other way round, are styled again (with what their other declarations
// change below them, cssInvalidator.declsChanged). So a class on the body
// that one rule for one kind of button reads restyles these buttons, not
// the page (Blink's invalidation sets, with the rules themselves checked).

import (
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// cssReach is where the subjects of a selector are from the element that
// matches one of its compounds.
type cssReach struct {
	// among its siblings: 0 the element itself, n the nth element after it
	sib   int32
	below bool // the descendants of these, not they themselves
}

const (
	cssSibAll = -1 // every following sibling
	cssSibAny = -2 // every sibling, before it too, and the element itself
)

// then is where the reach r leads from the elements a leads to.
func (a cssReach) then(r cssReach) cssReach {
	switch {
	case a.below: // (the siblings of descendants are ones too)
		return a
	case a.sib == cssSibAny || r.sib == cssSibAny:
		a.sib = cssSibAny
	case a.sib == cssSibAll || r.sib == cssSibAll || a.sib > math.MaxInt32-r.sib:
		a.sib = cssSibAll
	default:
		a.sib += r.sib
	}
	a.below = r.below
	return a
}

// cssCombReach is where combinators lead.
func cssCombReach(combs []byte) cssReach {
	var a cssReach
	for _, comb := range combs {
		switch comb {
		case '+':
			a = a.then(cssReach{sib: 1})
		case '~':
			a = a.then(cssReach{sib: cssSibAll})
		default:
			a = a.then(cssReach{below: true})
		}
	}
	return a
}

// cssRef is a place in the selector of a rule (an entry of its scope) where
// a name is.
type cssRef struct {
	entry int
	comp  *compoundSel // the compound there
	reach cssReach     // of the rule's subjects from the element that matches it
}

// cssRefIndex finds the places by what is there: ".class", "#id", "[attr"
// (lowercased), a state (cssStateNames), after cssRefHost or cssRefSlotted in the arguments of
// :host() and ::slotted(), or a dependency on the siblings (cssRefNext...).
type cssRefIndex struct {
	mu   sync.Mutex // (pages share the user agent sheet's)
	n    int        // the entries of the scope that are in it
	refs cssRefBuckets
	has  map[*selectorList][]cssRef // by the arguments of a :has()
	// the names in rules whose subjects are in another tree than the
	// element, or that may match anything when they change
	wide map[string]bool
	// the entries of refs by a name their compound needs, for those that
	// every sibling is looked at for
	byKey map[string]*cssIndex
}

// Keep ordinary names as slices of the compiled selector strings. Only
// cross-tree dependencies need to construct a prefixed name on insertion.
type cssRefBuckets struct {
	classes, ids, attrs, other map[string][]cssRef
}

func (r *cssRefBuckets) get(key string) []cssRef {
	if key != "" {
		switch key[0] {
		case '.':
			return r.classes[key[1:]]
		case '#':
			return r.ids[key[1:]]
		case '[':
			return r.attrs[key[1:]]
		}
	}
	return r.other[key]
}

const (
	cssRefHost    = "h"
	cssRefSlotted = "s"
	cssRefContext = "c"
	// what changes when an element is inserted or removed: for the next
	// one, all the following, the previous, all before
	cssRefNext    = "+"
	cssRefAllNext = "~"
	cssRefPrev    = "-"
	cssRefAllPrev = "-~"
	cssRefEmpty   = ":empty"
	cssRefHas     = ":has" // in wide: a :has() of a rule whose subjects are in another tree
)

// refIndex returns the index of the scope's rules, made when first asked
// for, with those added since (cssExtendScope).
func (sc *cssScope) refIndex() *cssRefIndex {
	ix := sc.ix
	ix.mu.Lock()
	defer ix.mu.Unlock()
	b := cssRefBuilder{ix: ix}
	if ix.refs.other == nil {
		names := sc.refs
		ix.refs = cssRefBuckets{
			classes: make(map[string][]cssRef, len(names.classes)),
			ids:     make(map[string][]cssRef, len(names.ids)),
			attrs:   make(map[string][]cssRef, len(names.attrs)),
			other:   make(map[string][]cssRef),
		}
		ix.has, ix.wide = make(map[*selectorList][]cssRef, names.has), map[string]bool{}
		b.names = names
		b.free = make([]cssRef, names.n+names.has)
	}
	if ix.n < len(sc.entries) {
		ix.byKey = nil
	}
	for ; ix.n < len(sc.entries); ix.n++ {
		i, e := ix.n, sc.entries[ix.n]
		b.entry, b.wide = i, e.slotted != nil || e.part != nil
		b.list(e.compiled, cssReach{}, "")
		for cond := e.scope; cond != nil; cond = cond.parent {
			for _, l := range [...][]*selectorList{cond.start, cond.end} {
				for _, sel := range l {
					// the scoping root may be the subject
					b.list(sel, cssReach{}, "")
					b.list(sel, cssReach{below: true}, "")
				}
			}
		}
		if e.slotArg != nil {
			b.wide = false
			b.list(e.slotArg, cssReach{}, cssRefSlotted)
		}
	}
	return ix
}

type cssRefBuilder struct {
	ix    *cssRefIndex
	entry int
	wide  bool
	names *cssRefs
	free  []cssRef
}

func (b *cssRefBuilder) add(key string, comp *compoundSel, reach cssReach) {
	if b.wide {
		b.ix.wide[key] = true
		return
	}
	other := b.ix.refs.other
	other[key] = append(other[key], cssRef{b.entry, comp, reach})
}

func (b *cssRefBuilder) named(s *simpleSel, comp *compoundSel, reach cssReach, in string) {
	name := cssRefName(s)
	buckets, prefix := b.ix.refs.classes, "."
	switch s.kind {
	case skID:
		buckets, prefix = b.ix.refs.ids, "#"
	case skAttr:
		buckets, prefix = b.ix.refs.attrs, "["
	}
	if b.wide || in != "" {
		b.add(in+prefix+name, comp, reach)
		return
	}
	refs := buckets[name]
	if refs == nil && len(b.free) > 0 {
		// The scope counted these names during compilation. Partition
		// one backing array on first use, with capacity limits so new
		// sheets can extend each bucket independently.
		var n int
		switch s.kind {
		case skClass:
			n = b.names.classes[name]
		case skID:
			n = b.names.ids[name]
		case skAttr:
			n = len(b.names.attrs[name])
		}
		if n > 0 && n <= len(b.free) {
			refs, b.free = b.free[:0:n], b.free[n:]
		}
	}
	buckets[name] = append(refs, cssRef{b.entry, comp, reach})
}

// list adds the names of selectors, whose subjects reach leads on from.
func (b *cssRefBuilder) list(l *selectorList, reach cssReach, in string) {
	if l == nil {
		return
	}
	for _, cs := range l.sels {
		for i, comp := range cs.comps {
			to := cssCombReach(cs.combs[i:]).then(reach)
			if i > 0 {
				switch cs.combs[i-1] {
				case '+':
					b.add(in+cssRefNext, comp, to)
				case '~':
					b.add(in+cssRefAllNext, comp, to)
				}
			}
			for j := range comp.simples {
				b.simple(&comp.simples[j], comp, to, in)
			}
		}
	}
}

func (b *cssRefBuilder) simple(s *simpleSel, comp *compoundSel, to cssReach, in string) {
	switch s.kind {
	case skClass, skID, skAttr:
		b.named(s, comp, to, in)
	case skPseudo:
		if g := cssStateOf(s.pc); g >= 0 {
			b.add(in+cssStateNames[g], comp, to)
			return
		}
		switch s.pc {
		case pcFirstChild:
			b.add(in+cssRefNext, comp, to)
		case pcLastChild:
			b.add(in+cssRefPrev, comp, to)
		case pcOnlyChild:
			b.add(in+cssRefNext, comp, to)
			b.add(in+cssRefPrev, comp, to)
		case pcFirstOfType, pcNthOfType:
			b.add(in+cssRefAllNext, comp, to)
		case pcLastOfType, pcNthLastOfType:
			b.add(in+cssRefAllPrev, comp, to)
		case pcOnlyOfType:
			b.add(in+cssRefAllNext, comp, to)
			b.add(in+cssRefAllPrev, comp, to)
		case pcNthChild, pcNthLastChild:
			pos := cssRefAllNext
			if s.pc == pcNthLastChild {
				pos = cssRefAllPrev
			}
			b.add(in+pos, comp, to)
			b.list(s.list, cssReach{sib: cssSibAny}.then(to), in)
		case pcEmpty:
			b.add(in+cssRefEmpty, comp, to)
		case pcHas:
			if b.wide || in != "" {
				b.ix.wide[cssRefHas] = true
			} else {
				refs := b.ix.has[s.list]
				if refs == nil && len(b.free) > 0 {
					refs, b.free = b.free[:0:1], b.free[1:]
				}
				b.ix.has[s.list] = append(refs, cssRef{b.entry, comp, to})
			}
		case pcHostFn:
			b.list(s.list, to, cssRefHost)
		case pcHostContext:
			b.list(s.list, to, cssRefContext)
		default:
			b.list(s.list, to, in)
		}
	}
}

// key is the index of the places key by a name their compounds need.
func (ix *cssRefIndex) key(key string) *cssIndex {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if k := ix.byKey[key]; k != nil {
		return k
	}
	k := &cssIndex{}
	for i, r := range ix.refs.get(key) {
		k.add(cssCompKey(r.comp), i)
	}
	if ix.byKey == nil {
		ix.byKey = map[string]*cssIndex{}
	}
	ix.byKey[key] = k
	return k
}

// cssCompKey is a name an element needs to match a compound, as
// cssIndex.add takes it.
func cssCompKey(comp *compoundSel) string {
	tag, class, at := "", "", ""
	for i := range comp.simples {
		switch s := &comp.simples[i]; s.kind {
		case skID:
			return "#" + cssLowerASCII(s.name)
		case skClass:
			class = "." + s.lname
		case skType:
			if s.lname != "*" {
				tag = s.lname
			}
		case skAttr:
			at = "[" + s.lname
		}
	}
	switch {
	case class != "":
		return class
	case tag != "":
		return tag
	}
	return at
}

// cssMayMatch reports whether n may match a compound, now or before the
// names in changed did: whether it has the others the compound needs.
func cssMayMatch(comp *compoundSel, n *html.Node, changed []string) bool {
	was := func(kind byte, name string) bool {
		for _, c := range changed {
			if c[0] == kind && strings.EqualFold(c[1:], name) {
				return true
			}
		}
		return false
	}
	for i := range comp.simples {
		switch s := &comp.simples[i]; s.kind {
		case skType:
			if s.lname != "*" && !strings.EqualFold(selLocalName(n), s.lname) {
				return false
			}
		case skID:
			if v, _ := getAttr(n, "id"); !strings.EqualFold(v, s.name) && !was('#', s.name) {
				return false
			}
		case skClass:
			if v, _ := getAttr(n, "class"); !selHasToken(v, s.name, true) && !was('.', s.name) {
				return false
			}
		case skAttr:
			if !hasAttrFold(n, s.name) && !was('[', s.name) {
				return false
			}
		case skPseudo:
			// Utility rules often start with :where(.group):hover.
			// Only the subject of an alternative must match n, and
			// any one of the alternatives is sufficient.
			if (s.pc == pcWhere || s.pc == pcIs) && s.list != nil {
				possible := false
				for _, sel := range s.list.sels {
					if cssMayMatch(sel.comps[len(sel.comps)-1], n, changed) {
						possible = true
						break
					}
				}
				if !possible {
					return false
				}
			}
		}
	}
	return true
}

// cssRuleWalk looks at the elements of one scope's rules.
type cssRuleWalk struct {
	inv     *cssInvalidator
	entries []*cssEntry
	m       selMatcher
	in      string // cssRefHost, cssRefSlotted: the rules are those of the element's shadow tree, or of its parent's
	ua      bool
	buf     []int
	// diff: the first added entries are rules that came, the others went
	diff  bool
	added int
	noted *html.Node // the last subtree without styles noted as changed
}

// lookedAt counts an element or a rule looked at. When the changes since the
// last style read take more of it than styling every element does, every
// style is dropped.
func (inv *cssInvalidator) lookedAt() {
	if inv.st.looked++; inv.st.looked > 64*(len(inv.st.styles)+1024) {
		inv.all = true
	}
}

// ruleWalk returns the walk for the rules of a scope for the elements of
// their tree, or for the host of the tree, or an element in its slots.
func (inv *cssInvalidator) ruleWalk(sc *cssScope, ref *html.Node, in string) *cssRuleWalk {
	c := inv.c
	w := &cssRuleWalk{inv: inv, entries: sc.entries, in: in, ua: sc == c.cssUAScope()}
	w.m.init(c, ref, c.doc)
	if !w.ua {
		if host := c.shadowHosts.get(sc.root); host != nil {
			w.m.host, w.m.hostRoot = host, sc.root
		}
	}
	return w
}

// follow looks at the subjects of the rules at the places refs, from an
// element whose match of their compounds may be another; changed are the
// names on it that did.
func (w *cssRuleWalk) follow(t *html.Node, refs []cssRef, changed []string) {
	type group struct {
		reach   cssReach
		entries []int
	}
	var self []int
	var groups []group
next:
	for i := range refs {
		r := &refs[i]
		if !cssMayMatch(r.comp, t, changed) {
			continue
		}
		if r.reach == (cssReach{}) {
			self = append(self, r.entry)
			continue
		}
		for j := range groups {
			if groups[j].reach == r.reach {
				groups[j].entries = append(groups[j].entries, r.entry)
				continue next
			}
		}
		groups = append(groups, group{r.reach, []int{r.entry}})
	}
	if len(self) > 0 {
		slices.Sort(self)
		w.check(t, slices.Compact(self))
	}
	for _, g := range groups {
		ix := w.index(g.entries)
		base := func(n *html.Node) {
			switch {
			case !g.reach.below:
				w.look(n, ix)
			case w.in == cssRefHost:
				w.below(w.inv.c.shadowRoots.get(n), ix)
			default:
				w.below(n, ix)
			}
		}
		if g.reach.sib == 0 {
			base(t)
			continue
		}
		s := t.NextSibling
		if g.reach.sib == cssSibAny && t.Parent != nil {
			s = t.Parent.FirstChild
		}
		for k := 1; s != nil; s = s.NextSibling {
			if s.Type != html.ElementNode {
				continue
			}
			if g.reach.sib < 0 {
				base(s)
			} else if k == int(g.reach.sib) {
				base(s)
				break
			}
			k++
		}
	}
}

// index finds the entries by the names their subjects need.
func (w *cssRuleWalk) index(entries []int) *cssIndex {
	ix := &cssIndex{}
	for _, i := range entries {
		switch e := w.entries[i]; {
		case e.host:
			ix.add("", i) // the key may not be the element's
		default:
			ix.addAll(e.sel.keys(e.scope != nil), i)
		}
	}
	return ix
}

func (w *cssRuleWalk) look(n *html.Node, ix *cssIndex) {
	w.inv.lookedAt()
	if w.buf = ix.candidates(n, w.buf[:0]); len(w.buf) > 0 {
		w.check(n, w.buf)
	}
}

// below looks at the elements below n in its tree.
func (w *cssRuleWalk) below(n *html.Node, ix *cssIndex) {
	if n == nil {
		return
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		if w.inv.all {
			return
		}
		w.look(ch, ix)
		if !isTag(ch, "template") {
			w.below(ch, ix)
		}
	}
}

// check drops the styles of n that one of the entries idx changes: it
// matches now and did not when they were computed, or the other way round.
func (w *cssRuleWalk) check(n *html.Node, idx []int) {
	inv := w.inv
	st := inv.st
	if inv.all {
		return
	}
	es := st.styles[n]
	if es == nil {
		es = st.staleStyles[n]
	}
	var blocks []*cssDeclBlock // of the changed rules of the element
	pseudo, below := false, false
	for _, i := range idx {
		e := w.entries[i]
		inv.lookedAt()
		now, prox := false, uint16(0)
		if !w.diff || i < w.added {
			now, prox = w.matches(e, n)
		}
		if es == nil {
			if now || len(st.anims(n)) > 0 {
				// not styled: its first style may start animations, as may
				// those below when it was not rendered
				if w.noted == nil || !containsNode(w.noted, n) {
					inv.c.cssChangedTree(n)
					w.noted = n
				}
				return
			}
			continue
		}
		of := es
		if e.pseudo != "" {
			of = st.pseudoStyles[n][e.pseudo]
			if of == nil {
				of = st.stalePseudo[n][e.pseudo]
			}
			if of == nil {
				if now {
					st.changed(n)
				}
				continue
			}
		}
		if w.diff && i < w.added {
			if !now {
				continue
			}
		} else if w.matched(of, n, e, now, prox) == now {
			continue
		}
		if e.pseudo == "" {
			blocks = append(blocks, e.block)
			continue
		}
		pseudo = true
		switch e.pseudo {
		case "before", "after", "marker", "details-content", "placeholder", "backdrop", "file-selector-button":
		case "-webkit-slider-runnable-track", "-webkit-slider-thumb", "-webkit-progress-bar", "-webkit-progress-value",
			"-webkit-meter-bar", "-webkit-meter-optimum-value", "-webkit-meter-suboptimum-value", "-webkit-meter-even-less-good-value",
			layout.SpinButton, layout.ClearButton, layout.PickerIndicator, layout.SwatchWrapper, layout.Swatch:
		default:
			below = true // the text below may read it (::selection, ::first-line)
		}
	}
	switch {
	case len(blocks) > 0:
		var names []string
		for _, b := range blocks {
			for _, d := range b.longhands() {
				if !slices.Contains(names, d.name) {
					names = append(names, d.name)
				}
			}
		}
		if !inv.declsChanged(n, es, names, blocks) {
			inv.dropInherited(n)
		}
	case pseudo:
		if es := st.styles[n]; es != nil {
			es.kept = true
		}
		st.dropStyles(n)
		inv.visits++
	}
	if below {
		inv.dropInheritedBelow(n)
	}
}

// matches reports whether an entry matches n, and its scope proximity. The
// condition of an @container is not evaluated (it takes a layout): it
// matches as far as its selector tells.
func (w *cssRuleWalk) matches(e *cssEntry, n *html.Node) (bool, uint16) {
	c := w.inv.c
	switch {
	case w.in == cssRefSlotted:
		slot := c.cssAssignedSlot(n)
		return slot != nil && c.cssSlottedMatches(&w.m, e, n, slot), 0
	case w.ua && n.Namespace != "":
		return false, 0
	}
	return c.cssEntrySelMatches(&w.m, e, n)
}

// matched reports whether the entry is among the matched rules of a style of
// n; now and prox are its match now.
func (w *cssRuleWalk) matched(es *cssElemStyle, n *html.Node, e *cssEntry, now bool, prox uint16) bool {
	ctx := 0
	if w.in == cssRefSlotted || n == w.m.host {
		ctx = 1 // (the rules are an inner tree's)
	}
	ms := es.baseMatched()
	for i := range ms {
		m := &ms[i]
		if m.block == e.block && m.spec == e.spec && m.ctx == ctx && m.ua == w.ua && !m.inline && (!now || m.prox == prox) {
			return true
		}
	}
	return false
}

// anims returns the CSS animations of n.
func (st *cssState) anims(n *html.Node) []*cssAnimation {
	if st.anim == nil {
		return nil
	}
	return st.anim.anims[cssStyleKey{n, ""}]
}

// cssScopeIn is a scope whose rules may match an element, and what it is to
// them: "", cssRefHost or cssRefSlotted.
type cssScopeIn struct {
	sc *cssScope
	in string
}

// scopesOf returns the scopes compiled so far whose rules read an element of
// tree that is host, and a child of slotted.
func (inv *cssInvalidator) scopesOf(tree, host, slotted *html.Node) []cssScopeIn {
	c, st := inv.c, inv.st
	out := append(make([]cssScopeIn, 0, 4), cssScopeIn{c.cssUAScope(), ""})
	add := func(root *html.Node, in string) {
		if sc := st.scopes[root]; root != nil && sc != nil {
			out = append(out, cssScopeIn{sc, in})
		}
	}
	add(rootOf(tree), "")
	add(c.shadowRoots.get(host), cssRefHost)
	add(c.shadowRoots.get(slotted), cssRefSlotted)
	return out
}

// follows reports whether the changes of the names, for the rules of a
// scope, can be followed.
func (s *cssScopeIn) follows(names ...string) bool {
	if s.sc.stale {
		return false
	}
	for _, name := range names {
		if s.sc.refIndex().wide[s.in+name] {
			return false
		}
	}
	return true
}

// namesChanged drops the styles that rules decide otherwise after the names
// (".class", "#id", "[attr", lowercased, a state) on t changed. It reports
// false, having dropped none, when it cannot follow what does.
func (inv *cssInvalidator) namesChanged(t *html.Node, names []string) bool {
	st := inv.st
	scopes := inv.scopesOf(t, t, t.Parent)
	for i := range scopes {
		if !scopes[i].follows(names...) {
			return false
		}
	}
	for _, sc := range st.scopes {
		if sc.hostCtx {
			for _, name := range names {
				if sc.stale || len(sc.refIndex().refs.get(cssRefContext+name)) > 0 || sc.refIndex().wide[cssRefContext+name] {
					return false
				}
			}
		}
	}
	if hasAttr(t, "part") {
		for _, sc := range st.scopes {
			if sc.partStates {
				inv.dropInherited(t) // (::part(p):hover, of a tree around)
				break
			}
		}
	}
	if slices.ContainsFunc(names, func(n string) bool { return n[0] == '.' || n[0] == '#' }) {
		st.blooms = nil // (the ancestors of those below have other names)
	}
	for _, s := range scopes {
		var w *cssRuleWalk
		for _, name := range names {
			if refs := s.sc.refIndex().refs.get(s.in + name); len(refs) > 0 {
				if w == nil {
					w = inv.ruleWalk(s.sc, t, s.in)
				}
				w.follow(t, refs, names)
			}
		}
	}
	return true
}

// placesChanged drops the styles that depend on where the elements around
// nodes inserted in t or removed from it are: before and after are the
// nodes there now. It reports false when it cannot follow them.
func (inv *cssInvalidator) placesChanged(t, before, after *html.Node) bool {
	scopes := inv.scopesOf(t, nil, t)
	for i := range scopes {
		if !scopes[i].follows(cssRefNext, cssRefAllNext, cssRefPrev, cssRefAllPrev) {
			return false
		}
	}
	for _, s := range scopes {
		ix := s.sc.refIndex()
		var w *cssRuleWalk
		look := func(n *html.Node, key string) {
			refs := ix.refs.get(key)
			if len(refs) == 0 {
				return
			}
			if w == nil {
				w = inv.ruleWalk(s.sc, t, s.in)
			}
			inv.lookedAt()
			var at []cssRef
			for _, i := range ix.key(key).candidates(n, nil) {
				at = append(at, refs[i])
			}
			if len(at) > 0 {
				w.follow(n, at, nil)
			}
		}
		walk := func(n *html.Node, step func(*html.Node) *html.Node, near, all string) {
			near, all = s.in+near, s.in+all
			if len(ix.refs.get(near)) == 0 && len(ix.refs.get(all)) == 0 {
				return
			}
			for first := true; n != nil && !inv.all; n = step(n) {
				if n.Type != html.ElementNode {
					continue
				}
				if first {
					look(n, near)
					first = false
				}
				if len(ix.refs.get(all)) == 0 {
					return
				}
				look(n, all)
			}
		}
		walk(after, func(n *html.Node) *html.Node { return n.NextSibling }, cssRefNext, cssRefAllNext)
		walk(before, func(n *html.Node) *html.Node { return n.PrevSibling }, cssRefPrev, cssRefAllPrev)
	}
	return true
}

// emptyChanged drops the styles that depend on whether an element is
// :empty.
func (inv *cssInvalidator) emptyChanged(t *html.Node) {
	scopes := inv.scopesOf(t, t, t.Parent)
	for i := range scopes {
		if !scopes[i].follows(cssRefEmpty) {
			inv.elementChanged(t)
			return
		}
	}
	for _, s := range scopes {
		if refs := s.sc.refIndex().refs.get(s.in + cssRefEmpty); len(refs) > 0 {
			inv.ruleWalk(s.sc, t, s.in).follow(t, refs, nil)
		}
	}
}
