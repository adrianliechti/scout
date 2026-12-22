package browser

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Container queries (css-conditional-5 §2, css-contain-3): @container
// rules and the cq* units read the size of the element's query container,
// which only layout gives. Styles use the sizes of the last layout (the
// viewport before the first); a layout that finds other sizes for the
// containers they read makes their styles stale (cssCQ.version), and
// layoutTree lays out again with the new ones. Writing modes are
// horizontal: inline-size is the width.

// cssCQ is the container state of a document's styles.
type cssCQ struct {
	// content-box sizes of query containers in the last layout
	sizes map[*html.Node][2]float64
	// the containers styles read since their sizes last changed
	used map[*html.Node]bool
	// nearest query container of an element (cssNearestContainer)
	nearest map[*html.Node]*html.Node
}

// cssContainerCond is the condition of an @container rule, in the
// @container rules it is nested in (parent).
type cssContainerCond struct {
	name   string    // the container's name ("" any)
	mc     *cssMCond // nil: a name alone
	size   bool      // queries the size: needs an inline-size or size container
	block  bool      // queries the block axis: needs a size container
	styles []string  // the custom properties style() queries
	never  bool      // has a part of a future syntax: matches nothing, negated or not
	parent *cssContainerCond
}

// cssCQEval is the container a condition is evaluated for.
type cssCQEval struct {
	es   *cssElemStyle // its style
	size *[2]float64   // its size, nil when the condition doesn't ask for it
}

// cssParseContainerCond parses an @container prelude: an optional name
// and a size condition. nil when it is invalid (the rule applies to
// nothing).
func cssParseContainerCond(cond string) *cssContainerCond {
	var toks []cssValue
	for _, v := range cssParseOwned(cond) {
		if !v.isWS() {
			toks = append(toks, v)
		}
	}
	cc := &cssContainerCond{}
	if len(toks) > 0 && toks[0].isToken(tkIdent) && !toks[0].isIdent("not") {
		name := toks[0].tok.value
		switch strings.ToLower(name) {
		case "none", "and", "or", "auto", "default", "initial", "inherit", "unset", "revert", "revert-layer":
			return nil
		}
		cc.name = name
		toks = toks[1:]
	}
	if len(toks) == 0 {
		if cc.name == "" {
			return nil
		}
		return cc
	}
	// the logical size features are the physical ones here
	for i := range toks {
		cssContainerFeatureNames(&toks[i])
	}
	g := cssCondGrammar{parens: func(children []cssValue) (*cssMCond, bool) {
		m, ok := cssMediaGrammar.parens(children)
		if ok {
			cc.size = true
			switch m.feat.name {
			case "height", "aspect-ratio", "orientation":
				cc.block = true
			}
		}
		return m, ok
	}, fn: func(v *cssValue) (*cssMCond, bool) {
		if strings.EqualFold(v.tok.value, "style") {
			if m, ok := cssParseStyleQuery(v, &cc.styles); ok && m.op != "unknown" {
				return m, true
			}
		}
		cc.never = true
		return cssEnclosed(v)
	}}
	mc, ok := g.parse(toks, true)
	if !ok {
		return nil
	}
	cc.mc = mc
	return cc
}

// text serializes the condition.
func (cc *cssContainerCond) text() string {
	if cc.mc == nil {
		return cc.name
	}
	return cssJoin(cc.name, cc.mc.text)
}

// cssContainerFeatureNames renames inline-size and block-size (and their
// min-/max- forms) in a condition's tokens to width and height.
func cssContainerFeatureNames(v *cssValue) {
	if v.isToken(tkIdent) {
		l := strings.ToLower(v.tok.value)
		for _, p := range []string{"", "min-", "max-"} {
			switch l {
			case p + "inline-size":
				v.tok.value = p + "width"
			case p + "block-size":
				v.tok.value = p + "height"
			}
		}
	}
	for i := range v.children {
		cssContainerFeatureNames(&v.children[i])
	}
}

// cssContainerCondMatches evaluates the @container conditions of a rule
// for element n (pseudo: for one of its pseudo-elements, whose query
// container may be n itself).
func (c *Context) cssContainerCondMatches(cc *cssContainerCond, n *html.Node, pseudo bool) bool {
	for ; cc != nil; cc = cc.parent {
		cn := c.cssQueryContainer(n, pseudo, cc.name, cc.size, cc.block)
		if cn == nil {
			return false
		}
		if cc.mc == nil {
			continue
		}
		if cc.never {
			return false
		}
		q := &cssCQEval{es: c.cssStyleOf(cn, "")}
		if cc.size {
			w, h, ok := c.cssContainerSize(cn)
			if !ok {
				return false // (unknown, and so is not (...))
			}
			q.size = &[2]float64{w, h}
		}
		saved := c.cqEval
		c.cqEval = q
		r := c.cssEvalMCond(cc.mc)
		c.cqEval = saved
		if r != 1 {
			return false
		}
	}
	return true
}

// cssQueryContainer returns the nearest flat-tree ancestor of n (or n
// itself, with self) that is a query container named name ("" any) able
// to answer the query: any element does that of a style, those with a
// container-type that of a size, on the inline axis or the block axis too.
func (c *Context) cssQueryContainer(n *html.Node, self bool, name string, sized, block bool) *html.Node {
	a := n
	if !self {
		a = c.cssInheritParent(n)
	}
	for ; a != nil && a.Type == html.ElementNode; a = c.cssInheritParent(a) {
		es := c.cssStyleOf(a, "")
		if sized {
			size, inline := false, false
			for _, f := range strings.Fields(c.cssGet(es, "container-type")) {
				size = size || f == "size"
				inline = inline || f == "inline-size"
			}
			if !size && !(inline && !block) {
				continue
			}
		}
		if name != "" {
			found := false
			for _, x := range strings.Fields(c.cssGet(es, "container-name")) {
				if x == name {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		return a
	}
	return nil
}

// cssContainerSize returns the content-box size of query container n in
// the last layout, the viewport's before n was laid out. ok is false when it
// has no box that contains its size: nothing answers queries of it then.
func (c *Context) cssContainerSize(n *html.Node) (w, h float64, ok bool) {
	st := c.cssState()
	if st.cq.used == nil {
		st.cq.used = map[*html.Node]bool{}
	}
	st.cq.used[n] = true
	s, known := st.cq.sizes[n]
	if !known {
		// (a layout that did not read it has it)
		ly := c.lyState()
		if ly.last == nil || ly.last.tree.Box(n) == nil && !c.layoutCurrent() {
			w, h = c.viewport()
			c.viewReads++
			return w, h, true
		}
		s = cssContainerBox(ly.last.tree, n)
		st.cq.put(n, s)
	}
	if s == cssNoContainer {
		return s[0], s[1], false
	}
	z := c.zoomOf(n)
	return s[0] / z, s[1] / z, true
}

// cssNoContainer is the size of a query container without a box, or with
// an inline one.
var cssNoContainer = [2]float64{-1, -1}

// cssContainerBox returns the size a layout gives query container n.
func cssContainerBox(tree *layout.Tree, n *html.Node) [2]float64 {
	b := tree.Box(n)
	if b == nil || b.IsInline() && !b.IsReplaced() {
		return cssNoContainer
	}
	r := b.ContentBox()
	return [2]float64{r.W, r.H}
}

func (cq *cssCQ) put(n *html.Node, size [2]float64) {
	if cq.sizes == nil {
		cq.sizes = map[*html.Node][2]float64{}
	}
	cq.sizes[n] = size
}

// cssCQLength resolves a cq* unit for es: the percentage base of its
// axis, from the query container (the viewport without one).
func (c *Context) cssCQLength(es *cssElemStyle, unit string) float64 {
	size := func(block bool) float64 {
		if cn := c.cssQueryContainer(es.n, es.pseudo != "", "", true, block); cn != nil {
			if w, h, ok := c.cssContainerSize(cn); ok {
				if block {
					return h
				}
				return w
			}
		}
		c.viewReads++
		vw, vh := c.viewport()
		if block {
			return vh
		}
		return vw
	}
	switch unit {
	case "cqw", "cqi":
		return size(false)
	case "cqh", "cqb":
		return size(true)
	case "cqmin":
		return math.Min(size(false), size(true))
	}
	return math.Max(size(false), size(true))
}

// cssUsesContainers reports whether the document's style sheets declare
// query containers or container queries.
func (c *Context) cssUsesContainers(st *cssState) bool {
	for _, sc := range st.scopes {
		if sc.containers {
			return true
		}
	}
	return false
}

// cssNearestContainer returns the nearest flat-tree ancestor of n with a
// container-type (nil if none).
func (c *Context) cssNearestContainer(n *html.Node) *html.Node {
	st := c.cssState()
	if st.cq.nearest == nil {
		st.cq.nearest = map[*html.Node]*html.Node{}
	}
	if v, ok := st.cq.nearest[n]; ok {
		return v
	}
	var out *html.Node
	if p := c.cssInheritParent(n); p != nil && p.Type == html.ElementNode {
		if t := c.cssGet(c.cssStyleOf(p, ""), "container-type"); t != "normal" && t != "" {
			out = p
		} else {
			out = c.cssNearestContainer(p)
		}
	}
	st.cq.nearest[n] = out
	return out
}

// cssUpdateContainerSizes records the sizes tree gives the containers
// styles read and reports whether any changed: the styles below them are
// dropped (like Blink, which restyles a container's subtree after its
// layout, not the document).
func (c *Context) cssUpdateContainerSizes(tree *layout.Tree) bool {
	st := c.cssState()
	if len(st.cq.used) == 0 {
		return false
	}
	var changed []*html.Node
	for n := range st.cq.used {
		if !c.isConnected(n) {
			delete(st.cq.used, n)
			delete(st.cq.sizes, n)
			continue
		}
		size := cssContainerBox(tree, n)
		if old, ok := st.cq.sizes[n]; !ok || math.Abs(old[0]-size[0]) > 0.01 || math.Abs(old[1]-size[1]) > 0.01 {
			st.cq.put(n, size)
			changed = append(changed, n)
		}
	}
	for _, n := range changed {
		c.cssDropContainer(st, n)
	}
	if len(changed) > 0 {
		st.share = nil // keyed by the container, not its size
	}
	return len(changed) > 0
}

// cssDropContainer forgets the styles of the elements that may query
// container n, not keeping them for reuse: their values may read its size
// (cq units). A container in a shadow tree may be the one of elements
// slotted into it: the styles of its outermost host's tree go.
func (c *Context) cssDropContainer(st *cssState, n *html.Node) {
	for {
		h := c.shadowHosts.get(rootOf(n))
		if h == nil {
			break
		}
		n = h
	}
	var walk func(e *html.Node)
	walk = func(e *html.Node) {
		if e.Type == html.ElementNode {
			if st.styles[e] != nil || st.pseudoStyles[e] != nil {
				st.noteDropped(e)
			}
			st.changed(e)
			delete(st.styles, e)
			delete(st.pseudoStyles, e)
			delete(st.staleStyles, e)
			delete(st.stalePseudo, e)
			delete(st.matchKept, e)
			if sr := c.shadowRoots.get(e); sr != nil {
				walk(sr)
			}
		}
		for ch := e.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
}
