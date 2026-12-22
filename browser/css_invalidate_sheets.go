package browser

// Which styles other sheets of a tree change. Sites add sheets as they go
// (each lazy component its own, a rule at a time from scripts), a few rules
// to thousands: the compiled rules of before and after tell which came and
// which went, and only the elements that these match are styled again.

import (
	"cmp"
	"slices"

	"github.com/adrianliechti/scout/html"
)

// cssSheetsChanged drops the styles that the sheets which changed since the
// last style was read decide otherwise.
func (c *Context) cssSheetsChanged(st *cssState) {
	var roots []*html.Node
	for root, sc := range st.scopes {
		if sc.stale {
			roots = append(roots, root)
		}
	}
	for _, root := range roots {
		if st.dropAll {
			return
		}
		host := c.shadowHosts.get(root)
		if host != nil && !c.isConnected(host) {
			continue // (it has no styles)
		}
		if len(st.styles) == 0 && len(st.pseudoStyles) == 0 {
			c.cssTreeDropped(root) // (those dropped before are matched again)
			continue
		}
		old := st.scopes[root]
		sc := c.cssTreeScope(st, root)
		if sc == old {
			continue
		}
		if host == nil && old.otherValues(sc) || !cssSameFunctions(old, sc) {
			st.dropValues()
			return
		}
		if !slices.Equal(old.keyframes, sc.keyframes) {
			st.changedAll()
		}
		if !slices.Equal(old.tryRules, sc.tryRules) || !c.cssRulesChanged(st, root, old, sc) {
			c.cssTreeDropped(root)
		}
	}
}

// otherValues reports whether the declarations of a tree may be computed to
// other values with the rules of x: @property and @function ones differ.
func (sc *cssScope) otherValues(x *cssScope) bool {
	return !slices.Equal(sc.properties, x.properties) || !cssSameFunctions(sc, x)
}

func cssSameFunctions(a, b *cssScope) bool {
	return slices.EqualFunc(a.functions, b.functions, func(x, y cssLayeredRule) bool {
		return x.rule == y.rule && x.layer.rank == y.layer.rank
	})
}

// dropValues drops every style, with its computed values: other @property
// rules give the same declarations other ones.
func (st *cssState) dropValues() {
	st.dropForRules()
	st.styles = map[*html.Node]*cssElemStyle{}
	st.pseudoStyles = map[*html.Node]map[string]*cssElemStyle{}
	st.share = nil
	st.droppedAll = true
	st.changedAll()
}

// cssRulesChanged drops the styles of the elements that a rule matches of
// those that only one of the scopes old and sc of a tree has. It reports
// false when it cannot follow them: when they are all or most of them, or
// match in other trees.
func (c *Context) cssRulesChanged(st *cssState, root *html.Node, old, sc *cssScope) bool {
	added, removed, ok := cssScopeDiff(old, sc)
	if !ok {
		return false
	}
	entries := make([]*cssEntry, 0, len(added)+len(removed))
	for _, i := range added {
		entries = append(entries, sc.entries[i])
	}
	for _, i := range removed {
		entries = append(entries, old.entries[i])
	}
	if len(entries) == 0 {
		return true
	}
	var tree, host, slotted []int
	for i, e := range entries {
		switch {
		case e.part != nil:
			return false
		case e.slotted != nil:
			slotted = append(slotted, i)
			continue
		case e.host:
			host = append(host, i)
		}
		tree = append(tree, i)
	}
	defer st.hold()()
	st.looked = 0
	inv := cssInvalidator{c: c, st: st, budget: 2*len(st.styles) + 1024}
	walk := func(ref *html.Node, in string) *cssRuleWalk {
		w := inv.ruleWalk(sc, ref, in)
		w.entries, w.diff, w.added = entries, true, len(added)
		return w
	}
	if len(tree) > 0 {
		w := walk(root, "")
		w.below(root, w.index(tree))
	}
	if h := c.shadowHosts.get(root); h != nil {
		if len(host) > 0 {
			walk(h, cssRefHost).check(h, host)
		}
		if len(slotted) > 0 {
			w := walk(h, cssRefSlotted)
			for ch := h.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.ElementNode {
					w.check(ch, slotted)
				}
			}
		}
	}
	return !inv.all
}

// hold has the styles stay valid until the function it returns is called:
// matching rules reads no style that would validate them.
func (st *cssState) hold() func() {
	pinned, roots := st.pinned, st.startRoots
	st.pinned, st.startRoots = true, nil
	return func() { st.pinned, st.startRoots = pinned, roots }
}

// same reports whether two compiled rules are one of the same sheet, in the
// same place.
func (e *cssEntry) same(x *cssEntry) bool {
	if e.block != x.block || e.sel != x.sel {
		return false
	}
	a, b := e.scope, x.scope
	for a != nil && b != nil && a.owner == b.owner {
		a, b = a.parent, b.parent
	}
	return a == nil && b == nil
}

// cssScopeDiff returns the entries of b that a does not have, and those of a
// that b does not. ok is false when the order in the cascade of those they
// share is another: that of their layers.
func cssScopeDiff(a, b *cssScope) (added, removed []int, ok bool) {
	x, y := a.entries, b.entries
	start := 0
	for start < len(x) && start < len(y) && x[start].same(y[start]) {
		start++
	}
	end := 0
	for end < len(x)-start && end < len(y)-start && x[len(x)-1-end].same(y[len(y)-1-end]) {
		end++
	}
	// at[i] is the entry of a that start+i of b is, or -1
	at := make([]int, len(y)-end-start)
	if len(at) > 0 {
		type key struct {
			block *cssDeclBlock
			sel   *cssComplexSel
		}
		in := make(map[key][]int, len(x)-end-start)
		for i := start; i < len(x)-end; i++ {
			k := key{x[i].block, x[i].sel}
			in[k] = append(in[k], i)
		}
		for j := range at {
			e := y[start+j]
			k := key{e.block, e.sel}
			at[j] = -1
			if l := in[k]; len(l) > 0 && x[l[0]].same(e) {
				at[j], in[k] = l[0], l[1:]
			}
		}
		cssKeepRising(at)
	}
	kept := make([]bool, len(x)-end-start)
	rank := map[int]int{} // the ranks in b of the layers of a
	var la, lb *cssLayer  // the last ones looked at
	shared := func(i, j int) {
		if x[i].layer == la && y[j].layer == lb {
			return
		}
		la, lb = x[i].layer, y[j].layer
		ra, rb := la.rank, lb.rank
		if r, seen := rank[ra]; seen && r != rb {
			ok = false
		}
		rank[ra] = rb
	}
	ok = true
	for i := range start {
		shared(i, i)
	}
	for j, i := range at {
		if i < 0 {
			added = append(added, start+j)
			continue
		}
		kept[i-start] = true
		shared(i, start+j)
	}
	for i := range end {
		shared(len(x)-1-i, len(y)-1-i)
	}
	for i, k := range kept {
		if !k {
			removed = append(removed, start+i)
		}
	}
	ranks := make([][2]int, 0, len(rank))
	for ra, rb := range rank {
		ranks = append(ranks, [2]int{ra, rb})
	}
	slices.SortFunc(ranks, func(p, q [2]int) int { return cmp.Compare(p[0], q[0]) })
	for i := 1; i < len(ranks); i++ {
		ok = ok && ranks[i-1][1] < ranks[i][1]
	}
	return added, removed, ok
}

// cssKeepRising keeps a longest rising sequence of the values of at that are
// not negative, and sets the others to -1.
func cssKeepRising(at []int) {
	var ends []int // ends[n] is the index of the least last value of a sequence of n+1
	prev := make([]int, len(at))
	for j, v := range at {
		if v < 0 {
			continue
		}
		n, _ := slices.BinarySearchFunc(ends, v, func(e, v int) int { return cmp.Compare(at[e], v) })
		prev[j] = -1
		if n > 0 {
			prev[j] = ends[n-1]
		}
		if n == len(ends) {
			ends = append(ends, j)
		} else {
			ends[n] = j
		}
	}
	keep := make(map[int]bool, len(ends))
	if len(ends) > 0 {
		for j := ends[len(ends)-1]; j >= 0; j = prev[j] {
			keep[j] = true
		}
	}
	for j := range at {
		if !keep[j] {
			at[j] = -1
		}
	}
}
