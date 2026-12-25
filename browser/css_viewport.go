package browser

// What another size of the viewport changes: the rules in the @media that
// now match otherwise, and the values computed from viewport units. Someone
// who drags the edge of the window resizes the page for each frame, and
// most of its styles do not depend on that: they are kept.

import "github.com/adrianliechti/scout/html"

// cssMediaUse is a media query that decided which rules a scope has.
type cssMediaUse struct {
	list    *cssMediaList
	matches bool
}

// mediaMatches is cssMediaMatches for the rules of the scope compiled.
func (cc *cssCompiler) mediaMatches(ml *cssMediaList) bool {
	ok := cc.c.cssMediaMatches(ml)
	if ml != nil && len(ml.queries) > 0 {
		cc.sc.media = append(cc.sc.media, cssMediaUse{ml, ok})
	}
	return ok
}

// mediaChanged reports whether a media query of the scope matches otherwise
// now.
func (c *Context) cssMediaChanged(sc *cssScope) bool {
	for _, m := range sc.media {
		if c.cssMediaMatches(m.list) != m.matches {
			return true
		}
	}
	return false
}

// A computed value may use viewport units or the metrics of a font
// (ch, ex, cap, lh), directly or by reading an already computed value.
// Count each kind while computing a property, including inherited values.
type cssUnits uint8

const (
	cssViewUnits cssUnits = 1 << iota
	cssFontUnits
)

type cssUnitReads struct {
	view, font uint64
}

func (r *cssUnitReads) read(units cssUnits) {
	if units&cssViewUnits != 0 {
		r.view++
	}
	if units&cssFontUnits != 0 {
		r.font++
	}
}

func (r cssUnitReads) since(prev cssUnitReads) cssUnits {
	var u cssUnits
	if r.view != prev.view {
		u |= cssViewUnits
	}
	if r.font != prev.font {
		u |= cssFontUnits
	}
	return u
}

// ofUnits marks a value of the style as depending on the units read
// while computing it (an empty prop is what layout reads of the style).
func (es *cssElemStyle) ofUnits(prop string, units cssUnits) {
	v := es.computedVals()
	v.uses |= units
	if prop != "" {
		if v.units == nil {
			v.units = map[string]cssUnits{}
		}
		v.units[prop] |= units
	}
}

// cssViewportChanged drops the styles that the viewport's size vw x vh
// changes.
func (c *Context) cssViewportChanged(st *cssState, vw, vh float64) {
	st.cacheKey.vw, st.cacheKey.vh = vw, vh
	// the rules: cssSheetsChanged compares them
	changed := map[string]bool{}
	for key, sc := range st.compiled {
		if c.cssMediaChanged(sc) {
			changed[key] = true
			delete(st.compiled, key)
		}
	}
	for _, sc := range st.scopes {
		if changed[sc.key] {
			sc.key, sc.stale, st.stale = "", true, true
		}
	}
	c.cssUnitsChanged(st, cssViewUnits)
}

// cssUnitsChanged drops only the styles that read a unit whose basis
// changed. Their declarations still match.
func (c *Context) cssUnitsChanged(st *cssState, units cssUnits) {
	st.share = nil
	outdate := func(es *cssElemStyle) bool {
		if es.vals == nil || es.vals.uses&units == 0 {
			return false
		}
		if es.changed == nil {
			// Values read below carry the same dependencies.
			es.changed = map[string]bool{}
		}
		return true
	}
	for _, es := range st.staleStyles {
		outdate(es)
	}
	for _, m := range st.stalePseudo {
		for _, es := range m {
			outdate(es)
		}
	}
	drop := map[*html.Node]bool{}
	for n, es := range st.styles {
		if outdate(es) {
			drop[n] = true
		}
	}
	for n, m := range st.pseudoStyles {
		for _, es := range m {
			if outdate(es) {
				drop[n] = true
			}
		}
	}
	if a := st.anim; a != nil {
		// effects keep values they computed
		a.inherited = nil
		reset := func(e *cssEffect) {
			e.cBase, e.cParent = nil, nil
			for _, f := range e.frames {
				f.es = nil
			}
		}
		for _, l := range a.anims {
			for _, an := range l {
				reset(&an.eff)
			}
		}
		for _, l := range a.webOf {
			for _, wa := range l {
				reset(&wa.eff)
			}
		}
		for _, ae := range a.elems {
			ae.base = nil
		}
		defer func() {
			for k := range a.elems {
				c.cssAnimDrop(st, k) // (with the elements that inherit the effects' values)
			}
		}()
	}
	if len(drop) == 0 {
		return
	}
	outdated := func(n *html.Node) {
		if es := st.styles[n]; es != nil {
			es.kept = true // the elements that inherit from n keep their styles
		}
		st.dropKept(n)
	}
	if st.anim == nil {
		for n := range drop {
			outdated(n)
		}
		return
	}
	// (transitions start in the order of the tree)
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if drop[n] {
			outdated(n)
			delete(drop, n)
		}
		if sr := c.shadowRoots.get(n); sr != nil {
			walk(sr)
		}
		for ch := n.FirstChild; ch != nil && len(drop) > 0; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(c.doc)
	for n := range drop {
		outdated(n)
	}
}
