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
// viewport before the first). When layout finds other sizes, layoutTree
// lays out again if an answer changed or a length read the size directly.

// cssCQ is the container state of a document's styles.
type cssCQ struct {
	// content-box sizes of query containers in the last layout
	sizes map[*html.Node][2]float64
	// The size conditions and lengths styles read per container.
	used map[*html.Node]cssCQReads
	// nearest query container of an element (cssNearestContainer)
	nearest map[*html.Node]*html.Node
}

// A length depends on its axis even between breakpoints. A change on
// the other axis, e.g. the height of a slide with media sized in cqw,
// only matters if the answer to a condition changes.
type cssCQReads struct {
	queries map[*cssMCond]bool
	units   cssCQAxes
}

type cssCQAxes uint8

const (
	cqWidth cssCQAxes = 1 << iota
	cqHeight
	cqInline
	cqBlock
)

var cssCQRangeFeatures = map[string]bool{
	"width": true, "height": true, "inline-size": true, "block-size": true, "aspect-ratio": true,
}

// cssContainerCond is the condition of an @container rule, in the
// @container rules it is nested in (parent).
type cssContainerCond struct {
	name   string    // the container's name ("" any)
	mc     *cssMCond // nil: a name alone
	axes   cssCQAxes // the size axes the container must support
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
	g := cssCondGrammar{parens: func(children []cssValue) (*cssMCond, bool) {
		f, text, ok := cssParseMFeature(children, cssCQRangeFeatures)
		if !ok {
			return nil, false
		}
		switch f.name {
		case "width":
			cc.axes |= cqWidth
		case "height":
			cc.axes |= cqHeight
		case "inline-size":
			cc.axes |= cqInline
		case "block-size":
			cc.axes |= cqBlock
		case "aspect-ratio", "orientation":
			cc.axes |= cqWidth | cqHeight
		default:
			cc.never = true
		}
		return &cssMCond{op: "feature", feat: f, text: text}, true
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

// cssContainerCondMatches evaluates the @container conditions of a rule
// for element n (pseudo: for one of its pseudo-elements, whose query
// container may be n itself).
func (c *Context) cssContainerCondMatches(cc *cssContainerCond, n *html.Node, pseudo bool) bool {
	for ; cc != nil; cc = cc.parent {
		cn := c.cssQueryContainer(n, pseudo, cc.name, cc.axes)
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
		if cc.axes != 0 {
			w, h, ok := c.cssContainerSize(cn)
			if !ok {
				c.css.cq.read(cn, cc.mc, false)
				return false // (unknown, and so is not (...))
			}
			q.size = &[2]float64{w, h}
		}
		matched := c.cssEvalContainer(q, cc.mc)
		if cc.axes != 0 {
			c.css.cq.read(cn, cc.mc, matched)
		}
		if !matched {
			return false
		}
	}
	return true
}

func (c *Context) cssEvalContainer(q *cssCQEval, m *cssMCond) bool {
	saved := c.cqEval
	c.cqEval = q
	r := c.cssEvalMCond(m)
	c.cqEval = saved
	return r == 1
}

// read records a dependence on the answer to m. Bound the conditions
// retained across sheet changes, falling back to either size.
func (cq *cssCQ) read(n *html.Node, m *cssMCond, matched bool) {
	if cq.used == nil {
		cq.used = make(map[*html.Node]cssCQReads)
	}
	r := cq.used[n]
	if r.units == cqWidth|cqHeight {
		return
	}
	was, seen := r.queries[m]
	switch {
	case seen && was != matched || !seen && len(r.queries) >= 64:
		cq.used[n] = cssCQReads{units: cqWidth | cqHeight}
	case !seen:
		if r.queries == nil {
			r.queries = make(map[*cssMCond]bool)
			cq.used[n] = r
		}
		r.queries[m] = matched
	}
}

func (cq *cssCQ) readUnit(n *html.Node, axis cssCQAxes) {
	if cq.used == nil {
		cq.used = make(map[*html.Node]cssCQReads)
	}
	r := cq.used[n]
	if r.units&axis == 0 {
		r.units |= axis
		cq.used[n] = r
	}
}

// cssQueryContainer returns the nearest flat-tree ancestor of n (or n
// itself, with self) that is a query container named name ("" any) able
// to answer the query: any element does that of a style, those with a
// container-type that of a size, on the inline axis or the block axis too.
func (c *Context) cssQueryContainer(n *html.Node, self bool, name string, axes cssCQAxes) *html.Node {
	a := n
	if !self {
		a = c.cssInheritParent(n)
	}
	for ; a != nil && a.Type == html.ElementNode; a = c.cssInheritParent(a) {
		es := c.cssStyleOf(a, "")
		if axes != 0 {
			size, inline := false, false
			for f := range strings.FieldsSeq(c.cssGet(es, "container-type")) {
				size = size || f == "size"
				inline = inline || f == "inline-size"
			}
			if !size {
				if !inline || axes&cqBlock != 0 {
					continue
				}
				if axes&(cqWidth|cqHeight) != 0 {
					allowed := cqWidth
					if c.cssVerticalWriting(es) {
						allowed = cqHeight
					}
					if axes&^(allowed|cqInline) != 0 {
						continue
					}
				}
			}
		}
		if name != "" {
			found := false
			for x := range strings.FieldsSeq(c.cssGet(es, "container-name")) {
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
	s, known := st.cq.sizes[n]
	if !known {
		// (a layout that did not read it has it)
		ly := c.lyState()
		if ly.last == nil || ly.last.tree.Box(n) == nil && !c.layoutCurrent() {
			w, h = c.viewport()
			c.unitReads.view++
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
	if b == nil || !b.CanContainSize() {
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
	size := func(axis cssCQAxes) float64 {
		// An ineligible box makes a query unknown, but a unit can
		// continue up to an eligible ancestor. Remember both reads in
		// case a display change gives the nearer one a suitable box.
		for cn := c.cssQueryContainer(es.n, es.pseudo != "", "", axis); cn != nil; cn = c.cssQueryContainer(cn, false, "", axis) {
			c.css.cq.readUnit(cn, axis)
			if w, h, ok := c.cssContainerSize(cn); ok {
				if axis == cqHeight {
					return h
				}
				return w
			}
		}
		c.unitReads.view++
		vw, vh := c.viewport()
		if axis == cqHeight {
			return vh
		}
		return vw
	}
	switch unit {
	case "cqw":
		return size(cqWidth)
	case "cqh":
		return size(cqHeight)
	case "cqi", "cqb":
		if (unit == "cqi") == c.cssVerticalWriting(es) {
			return size(cqHeight)
		}
		return size(cqWidth)
	case "cqmin":
		return math.Min(size(cqWidth), size(cqHeight))
	}
	return math.Max(size(cqWidth), size(cqHeight))
}

func (c *Context) cssVerticalWriting(es *cssElemStyle) bool {
	return cssFlow{wm: c.cssGet(es, "writing-mode")}.vertical()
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

// cssUpdateContainerSizes records all new sizes before checking the
// conditions. Only a container whose answers may have changed needs
// another style and layout pass for its subtree.
func (c *Context) cssUpdateContainerSizes(tree *layout.Tree) bool {
	st := c.cssState()
	if len(st.cq.used) == 0 {
		return false
	}
	type change struct {
		n    *html.Node
		axes cssCQAxes
	}
	var changed []change
	for n := range st.cq.used {
		if !c.isConnected(n) {
			delete(st.cq.used, n)
			delete(st.cq.sizes, n)
			continue
		}
		size := cssContainerBox(tree, n)
		old, ok := st.cq.sizes[n]
		var axes cssCQAxes
		if !ok || math.Abs(old[0]-size[0]) > 0.01 {
			axes |= cqWidth
		}
		if !ok || math.Abs(old[1]-size[1]) > 0.01 {
			axes |= cqHeight
		}
		if axes != 0 {
			st.cq.put(n, size)
			changed = append(changed, change{n, axes})
		}
	}
	if len(changed) == 0 {
		return false
	}
	defer st.hold()()
	again := false
	for _, ch := range changed {
		if c.cssContainerAnswersSame(st, ch.n, ch.axes) {
			continue
		}
		// The subtree records its dependencies afresh after the drop.
		r := st.cq.used[ch.n]
		clear(r.queries)
		st.cq.used[ch.n] = cssCQReads{queries: r.queries}
		c.cssDropContainer(st, ch.n)
		again = true
	}
	if again {
		st.share = nil // keyed by the container, not its size
	}
	return again
}

func (c *Context) cssContainerAnswersSame(st *cssState, n *html.Node, axes cssCQAxes) bool {
	reads := st.cq.used[n]
	if reads.units&axes != 0 || st.styles[n] == nil {
		return false
	}
	if len(reads.queries) == 0 {
		return true
	}
	q := &cssCQEval{es: st.styles[n]}
	if w, h, ok := c.cssContainerSize(n); ok {
		q.size = &[2]float64{w, h}
	}
	for m, was := range reads.queries {
		if now := q.size != nil && c.cssEvalContainer(q, m); now != was {
			return false
		}
	}
	return true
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
