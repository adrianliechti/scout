package browser

// What a change of an element's style attribute may change below it. A
// script that writes one property of the body, or a custom property of the
// root (--vh, --scroll-y), and measures changes few styles: those of the
// elements whose declarations read it. The others keep theirs, without
// being looked at again when the page is laid out.

import (
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/html"
)

// varNames returns the custom properties the declarations of a block read
// with var().
func (b *cssDeclBlock) varNames() []string {
	if !b.varsKnown {
		b.varsKnown, b.vars, b.declVars = true, nil, nil
		for i, e := range b.longhands() {
			names := e.varNames()
			if len(names) > 0 {
				if b.declVars == nil {
					b.declVars = map[int][]string{}
				}
				b.declVars[i] = names
			}
			for _, v := range names {
				if !slices.Contains(b.vars, v) {
					b.vars = append(b.vars, v)
				}
			}
		}
	}
	return b.vars
}

// varNames returns the custom properties a declaration reads.
func (e *cssDecl) varNames() []string {
	text := e.value
	if e.pending != nil {
		text = e.pending.text
	}
	if !cssHasSubstText(text) {
		return nil
	}
	var out []string
	var scan func(vals []cssValue)
	scan = func(vals []cssValue) {
		for i := range vals {
			v := &vals[i]
			switch {
			case !v.fn:
			case strings.HasPrefix(v.tok.value, "--"):
				out = append(out, cssAnyVar) // (its body may read any)
			case strings.EqualFold(v.tok.value, "if"):
				branches, _ := cssParseIf(v.children)
				for _, b := range branches {
					out = append(out, b.names...)
				}
			case strings.EqualFold(v.tok.value, "var"), strings.EqualFold(v.tok.value, "inherit"):
				if args := cssTrimWS(v.children); len(args) > 0 && args[0].isToken(tkIdent) {
					out = append(out, args[0].tok.value)
				}
			}
			scan(v.children)
		}
	}
	scan(cssParseComponents(text))
	return out
}

// cssAnyVar stands for every custom property in the names a declaration
// reads.
const cssAnyVar = "--*"

func cssAnyIn(list, names []string) bool {
	for _, v := range list {
		if v == cssAnyVar && len(names) > 0 || slices.Contains(names, v) {
			return true
		}
	}
	return false
}

// cssVarProps returns the properties of an element whose values may change
// with those of the custom properties names: its own custom ones, and the
// others.
func cssVarProps(matched []cssMatched, names []string) (props, own []string) {
	for again := true; again; {
		again, props = false, props[:0]
		for i := range matched {
			m := &matched[i]
			vars := m.block.varNames()
			if m.ua || !cssAnyIn(vars, names) && !cssAnyIn(vars, own) {
				continue
			}
			for i, e := range m.block.longhands() {
				if vars := m.block.declVars[i]; !cssAnyIn(vars, names) && !cssAnyIn(vars, own) {
					continue
				}
				if !strings.HasPrefix(e.name, "--") {
					props = append(props, e.name)
				} else if !slices.Contains(own, e.name) {
					own = append(own, e.name)
					again = true
				}
			}
		}
	}
	return props, own
}

// cssUnion returns the names of a and b.
func cssUnion(a, b []string) []string {
	a = a[:len(a):len(a)]
	for _, v := range b {
		if !slices.Contains(a, v) {
			a = append(a, v)
		}
	}
	return a
}

// cssInlineOf returns the block of the style attribute among matched
// declarations, nil without one.
func cssInlineOf(matched []cssMatched) *cssDeclBlock {
	for i := range matched {
		if m := &matched[i]; m.inline && m.anim == 0 {
			return m.block
		}
	}
	return nil
}

// cssBlockDiff lists the properties to which two blocks (nil: none) give
// other values. ok is false when it cannot tell: those they share are in
// another order, which decides between a property and its logical twin.
func cssBlockDiff(a, b *cssDeclBlock) (names []string, ok bool) {
	var as, bs []cssDecl
	if a != nil {
		as = a.longhands()
	}
	if b != nil {
		bs = b.longhands()
	}
	last := -1
	for i := range as {
		j := -1
		if b != nil {
			j = b.index(as[i].name)
		}
		if j < 0 {
			names = append(names, as[i].name)
			continue
		}
		if j < last {
			return nil, false
		}
		last = j
		if x, y := &as[i], &bs[j]; x.value != y.value || x.important != y.important || !x.pending.equal(y.pending) {
			names = append(names, x.name)
		}
	}
	for i := range bs {
		if a != nil && a.index(bs[i].name) >= 0 {
			continue
		}
		names = append(names, bs[i].name)
	}
	return names, true
}

// cssFamilies has the family of the properties one of which can set or
// change the computed value of another: the sides of a box, by their
// physical and logical names, a border's style and its width, the two
// overflows.
var cssFamilies = sync.OnceValue(func() map[string]string {
	sides := strings.NewReplacer("-block-start", "", "-block-end", "", "-inline-start", "", "-inline-end", "",
		"-top", "", "-right", "", "-bottom", "", "-left", "", "-start-start", "", "-start-end", "", "-end-start", "", "-end-end", "",
		"inline-size", "size", "block-size", "size", "width", "size", "height", "size", "-style", "-size", "-x", "", "-y", "")
	m := map[string]string{}
	for name := range cssProps {
		f := sides.Replace(name)
		if name == "top" || name == "right" || name == "bottom" || name == "left" {
			f = "inset"
		}
		if f != name {
			m[name] = f
		}
	}
	return m
})

func cssFamily(name string) string {
	if f, ok := cssFamilies()[name]; ok {
		return f
	}
	return name
}

// cssDeclChange is what a change of an element's declarations changes for
// its children.
type cssDeclChange struct {
	names []string        // custom properties with other values
	blind map[string]bool // the families of properties children read only when they inherit them explicitly
}

// add notes other values of props. It reports false when children read one
// of them.
func (d *cssDeclChange) add(props []string) bool {
	for _, p := range props {
		if !cssChildBlind(p) {
			return false
		}
		if d.blind == nil {
			d.blind = map[string]bool{}
		}
		d.blind[cssFamily(p)] = true
	}
	return true
}

// styleAttr drops the styles that a change of the style attribute of t may
// change. It reports false, having dropped none, when they may be any of
// those below it.
func (inv *cssInvalidator) styleAttr(t *html.Node) bool {
	c, st := inv.c, inv.st
	old := st.styles[t]
	if old == nil {
		// (dropped before: nothing below was styled since)
		old = st.staleStyles[t]
	}
	if old == nil {
		return false
	}
	was := cssInlineOf(old.baseMatched())
	inline := c.cssInlineBlock(t)
	diff, ok := cssBlockDiff(was, inline)
	if !ok {
		return false
	}
	var blocks []*cssDeclBlock
	if inline != nil {
		blocks = []*cssDeclBlock{inline}
	}
	return inv.declsChanged(t, old, diff, blocks)
}

// declsChanged drops the styles that a change of the declarations of t may
// change: those of the properties diff, by blocks that apply now or did when
// its style old was computed. It reports false, having dropped none, when
// they may be any of those below it.
func (inv *cssInvalidator) declsChanged(t *html.Node, old *cssElemStyle, diff []string, blocks []*cssDeclBlock) bool {
	st := inv.st
	var d cssDeclChange
	var props []string
	for _, name := range diff {
		if strings.HasPrefix(name, "--") {
			d.names = append(d.names, name)
		} else {
			props = append(props, name)
		}
	}
	if len(d.names) > 0 {
		matched := slices.Clip(old.baseMatched())
		for _, b := range blocks {
			matched = append(matched, cssMatched{block: b})
		}
		more, own := cssVarProps(matched, d.names)
		props, d.names = append(props, more...), cssUnion(d.names, own)
		if inv.registered(d.names) || inv.st.styleQueried(d.names) {
			return false // (they may not be inherited, or transition; or decide which rules match)
		}
	}
	if !d.add(props) {
		inv.containersChanged(props)
		return false
	}
	w := cssDeclWalk{inv: inv}
	cached := st.styles[t]
	st.styles[t] = old // (what the elements below inherited: cssDeclWalk.look)
	ok := w.children(t, d, &cssEnv{})
	if cached == nil {
		delete(st.styles, t)
	}
	if !ok {
		return false
	}
	old.kept = true
	// nothing was changed so far: the values of the dropped styles that
	// transitions start from are still theirs
	st.dropStyles(t)
	inv.visits++
	for _, f := range w.drops {
		f()
	}
	if a := st.anim; a != nil {
		a.inherited = nil
	}
	return true
}

// containersChanged has the @container rules matched again below an element
// whose properties props change, when it may become a query container or no
// longer be one.
func (inv *cssInvalidator) containersChanged(props []string) {
	if slices.ContainsFunc(props, func(p string) bool { return strings.HasPrefix(p, "container") }) {
		inv.st.rematch, inv.st.cq.nearest = true, nil
	}
}

// registered reports whether one of the names is a registered property.
func (inv *cssInvalidator) registered(names []string) bool {
	st := inv.st
	for _, n := range names {
		if st.registered[n] != nil {
			return true
		}
	}
	for _, sc := range st.scopes {
		for _, r := range sc.properties {
			if slices.Contains(names, r.name) {
				return true
			}
		}
	}
	return false
}

// cssDeclWalk looks for the styles that depend on a changed declaration of
// an ancestor, and collects what drops them.
type cssDeclWalk struct {
	inv   *cssInvalidator
	drops []func()
}

// children looks at the elements that inherit from n. It reports false when
// the change cannot be followed.
func (w *cssDeclWalk) children(n *html.Node, d cssDeclChange, env *cssEnv) bool {
	if len(d.names) == 0 && len(d.blind) == 0 {
		return true
	}
	c := w.inv.c
	if sr := c.shadowRoots.get(n); sr != nil {
		for ch := sr.FirstChild; ch != nil; ch = ch.NextSibling {
			if !w.element(ch, d, env) {
				return false
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode && c.cssAssignedSlot(ch) == nil && !w.element(ch, d, env) {
				return false
			}
		}
		return true
	}
	if isSlot(n) {
		for _, s := range c.slottables(n) {
			if !w.element(s, d, env) {
				return false
			}
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !w.element(ch, d, env) {
			return false
		}
	}
	return true
}

func (w *cssDeclWalk) element(n *html.Node, d cssDeclChange, env *cssEnv) bool {
	if n.Type != html.ElementNode {
		return true
	}
	inv, st := w.inv, w.inv.st
	styles := make([]*cssElemStyle, 0, 8)
	for _, es := range [...]*cssElemStyle{st.styles[n], st.staleStyles[n]} {
		if es != nil {
			styles = append(styles, es)
		}
	}
	if len(styles) == 0 {
		// not styled: animations may still start with its first style
		w.drops = append(w.drops, func() { st.changed(n) })
	}
	for _, m := range [...]map[string]*cssElemStyle{st.pseudoStyles[n], st.stalePseudo[n]} {
		for _, es := range m {
			styles = append(styles, es)
		}
	}
	below := cssDeclChange{names: d.names}
	open := true // the elements below read no other property that changes
	closed := func(props []string) {
		open = false
		w.drops = append(w.drops, func() { inv.containersChanged(props) })
	}
	hit := false
	for _, es := range styles {
		matched := es.baseMatched()
		props := cssInherited(matched, d.blind)
		if len(d.names) > 0 {
			more, own := cssVarProps(matched, d.names)
			props = append(props, more...)
			if es.pseudo == "" {
				below.names = cssUnion(below.names, own)
				if len(own) > 0 || cssDeclaresAny(matched, d.names) {
					env = &cssEnv{} // what the elements below inherit changes in another way
				}
			}
			if es.pseudo == "" && !below.add(props) {
				closed(props)
			}
			props = append(props, own...)
		} else if es.pseudo == "" && !below.add(props) {
			closed(props)
		}
		if len(props) == 0 {
			if len(d.names) > 0 {
				w.drops = append(w.drops, func() { es.forget(d.names, st.missingCustom); es.env = env })
			}
			continue
		}
		hit = true
		if st.transRules && len(d.names) > 0 {
			// what transitions start from: the values before the change
			was := st.pinned
			st.pinned = true
			for _, v := range d.names {
				inv.c.cssCustom(es, v)
			}
			st.pinned = was
		}
		w.drops = append(w.drops, func() {
			if es.changed == nil {
				es.changed = map[string]bool{}
			}
			for _, p := range props {
				es.changed[p] = true
			}
		})
	}
	if len(below.names) > len(d.names) && inv.registered(below.names[len(d.names):]) {
		return false
	}
	if a := st.anim; a != nil && len(d.names) > 0 && !w.effects(a, n, below.names) {
		return false
	}
	if hit {
		w.drops = append(w.drops, func() {
			if es := st.styles[n]; es != nil {
				es.kept = open
			}
			st.dropKept(n)
			inv.visits++
			if !open {
				inv.dropInheritedBelow(n)
			}
		})
	}
	return !open || w.children(n, below, env)
}

// cssDeclaresAny reports whether a declaration sets one of the names.
func cssDeclaresAny(matched []cssMatched, names []string) bool {
	for i := range matched {
		for _, n := range names {
			if _, ok := matched[i].block.lookup(n); ok {
				return true
			}
		}
	}
	return false
}

// effects has the effects of n compute the values of their keyframes anew.
// It reports false when one reads one of the names.
func (w *cssDeclWalk) effects(a *cssAnimState, n *html.Node, names []string) bool {
	reset := func(e *cssEffect) bool {
		for _, f := range e.frames {
			if f.block != nil && cssAnyIn(f.block.varNames(), names) {
				return false
			}
		}
		w.drops = append(w.drops, func() {
			e.cBase, e.cParent = nil, nil
			for _, f := range e.frames {
				f.es = nil
			}
		})
		return true
	}
	for _, p := range [...]string{"", "before", "after"} {
		k := cssStyleKey{n, p}
		for _, an := range a.anims[k] {
			if !reset(&an.eff) {
				return false
			}
		}
		if ae := a.elems[k]; ae != nil {
			w.drops = append(w.drops, func() { ae.base = nil })
		}
	}
	for _, wa := range a.webOf[n] {
		if !reset(&wa.eff) {
			return false
		}
	}
	return true
}

// forget drops the values of custom properties es inherited.
func (es *cssElemStyle) forget(names []string, missing map[string]uint32) {
	for _, n := range names {
		delete(es.inherited, n)
		if es.missing != 0 {
			es.missing &^= missing[n]
		}
	}
}

// cssInherited returns the properties of the families props that the
// declarations may give the parent's value: inherit, or a var() that may
// give inherit.
func cssInherited(matched []cssMatched, props map[string]bool) []string {
	if len(props) == 0 {
		return nil
	}
	var out []string
	for i := range matched {
		for _, e := range matched[i].block.longhands() {
			if props[cssFamily(e.name)] &&
				(e.pending != nil || cssHasSubstText(e.value) || strings.Contains(cssLowerASCII(e.value), "inherit")) {
				out = append(out, e.name)
			}
		}
	}
	return out
}

// dropInheritedBelow drops the styles of the elements that inherit from n,
// keeping their matched rules.
func (inv *cssInvalidator) dropInheritedBelow(n *html.Node) {
	c := inv.c
	if sr := c.shadowRoots.get(n); sr != nil {
		for ch := sr.FirstChild; ch != nil; ch = ch.NextSibling {
			inv.dropInheritedAll(ch)
		}
	}
	if isSlot(n) {
		for _, s := range c.slottables(n) {
			inv.dropInheritedAll(s)
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		inv.dropInheritedAll(ch)
	}
}

// dropInheritedAll is dropInherited for an element whose matched rules hold
// too.
func (inv *cssInvalidator) dropInheritedAll(n *html.Node) {
	if n.Type != html.ElementNode || inv.all {
		return
	}
	inv.st.dropKept(n)
	if inv.visits++; inv.visits > inv.budget {
		inv.all = true
		return
	}
	inv.dropInheritedBelow(n)
}
