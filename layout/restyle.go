package layout

import (
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout/font"
)

// Restyling a laid-out tree: when styles change only in what painting
// and hit testing read (colors, backgrounds, borders' styles and colors,
// radii, shadows, outlines, opacity, visibility, z-index, transforms...),
// the geometry stays, and Restyle copies the tree with the new styles
// instead of laying the document out again.

// How a box's style was made from its source's style (Box.styleMod).
// Besides these, anonymous boxes inherit from their parent box's style
// (Inherit), generated text takes its parent box's, and markers have a style
// made from their item's and its ::marker's (marker.go).
const (
	modContents  uint8 = 1 << iota // a display: contents root, laid out as a block
	modLegacy                      // an item of a -webkit-box (legacyItemStyle)
	modPrincipal                   // a root with its body's writing mode and direction (principalStyle)
	modFieldset                    // a fieldset's box or its content box (fieldset.go)
	modDrawn                       // what an <svg> shows in a box (foreign.go)
)

// contentsRootStyle is the style of a root element with display:
// contents: it generates a block box all the same.
func contentsRootStyle(st *Style) *Style {
	c := *st
	c.Display = DisplayBlock
	return &c
}

// legacyItemStyle is the style a child of a -webkit-box is laid out with,
// as Chrome lays them out: -webkit-box-flex is its grow and shrink
// factor, its ordinal group its order.
func legacyItemStyle(st *Style) *Style {
	s := *st
	s.FlexGrow, s.FlexShrink, s.Order = s.BoxFlex, s.BoxFlex, s.BoxOrdinal
	s.AlignSelf = AlignAuto
	return &s
}

// layoutFields lists the Style fields layout reads, apart from the
// special cases in SameLayout. Skip paint and hit-testing fields rather
// than copying and clearing two entire styles for every animated box.
// New fields participate in layout comparisons by default.
var layoutFields = func() []int {
	t := reflect.TypeFor[Style]()
	var fields []int
	for i := range t.NumField() {
		switch t.Field(i).Name {
		case "BorderSt", "Control", "Transform": // compared separately
		case "HideEmptyCells", "ColumnRule", "NoScrollAnchor",
			"BorderCol", "Radius", "Visibility", "Opacity", "Isolated", "ZIndex", "ZAuto",
			"Color", "Decorations", "UnderlinePos", "InkOverlap", "EmphasisColor",
			"PointerEvents", "TextFill", "TextStroke", "TextShadow",
			"BgColor", "BgClip", "BgLayers", "MaskLayers", "BorderImage",
			"Filter", "BackdropFilter", "Blend", "ClipShape", "ClipRef", "DrawnClips",
			"BoxShadow", "Outline", "Resize", "ListStyleImage", "ObjectFit",
			"ObjectPosition", "PlaceholderColor", "CaretColor", "NativeAppearance",
			"DarkScheme", "transformOriginIgnore", "ClipKind", "ClipBox", "twins":
		default:
			fields = append(fields, i)
		}
	}
	return fields
}()

// SameLayouts memoizes SameLayout for pairs of styles (many boxes share
// their styles).
type SameLayouts map[[2]*Style]bool

// Same reports s.SameLayout(o).
func (m SameLayouts) Same(s, o *Style) bool {
	if s == o {
		return true
	}
	k := [2]*Style{s, o}
	same, ok := m[k]
	if !ok {
		same = s.SameLayout(o)
		m[k] = same
	}
	return same
}

// SameLayout reports whether boxes with the styles s and o lay out the
// same: the styles differ at most in what only painting and hit testing
// read.
func (s *Style) SameLayout(o *Style) bool {
	if s == o {
		return true
	}
	if s == nil || o == nil {
		return false
	}
	// A transform makes the box a containing block. Border has the
	// used widths unless the table's borders collapse.
	if (s.Transform == nil) != (o.Transform == nil) || s.BorderCollapse && s.BorderSt != o.BorderSt {
		return false
	}
	// A slider's height depends on its parts.
	if p, q := s.Control.Parts, o.Control.Parts; p != q {
		if p == nil || q == nil || p.NativeThumb != q.NativeThumb ||
			!p.Track.SameLayout(q.Track) || !p.Value.SameLayout(q.Value) {
			return false
		}
	}
	a, b := reflect.ValueOf(s).Elem(), reflect.ValueOf(o).Elem()
	for _, i := range layoutFields {
		if !deepEqual(a.Field(i), b.Field(i)) {
			return false
		}
	}
	return true
}

// Equal reports whether s and o are the same style, field by field
// (calc() lengths by their text).
func (s *Style) Equal(o *Style) bool {
	if s == o {
		return true
	}
	if s == nil || o == nil {
		return false
	}
	// The common paint-only changes often come late in a Style.
	if s.Color != o.Color || s.BgColor != o.BgColor || math.Float64bits(s.Opacity) != math.Float64bits(o.Opacity) ||
		s.Transform != o.Transform && !deepEqual(reflect.ValueOf(s.Transform), reflect.ValueOf(o.Transform)) {
		return false
	}
	return deepEqual(reflect.ValueOf(s).Elem(), reflect.ValueOf(o).Elem())
}

var (
	calcPtr   = reflect.TypeFor[*Calc]()
	anchorPtr = reflect.TypeFor[*AnchorExpr]()
	fontPtr   = reflect.TypeFor[*font.Font]()
	twinsPtr  = reflect.TypeFor[*styleTwins]()
)

// deepEqual compares two values of a style field. Unlike
// reflect.DeepEqual it compares font faces by identity, calc() and
// anchor() lengths by their text (a computed value makes one function), floats by their
// bits (NaN is itself) and nil slices as empty ones.
func deepEqual(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Struct:
		for i := range a.NumField() {
			if !deepEqual(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Array:
		for i := range a.Len() {
			if !deepEqual(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		if a.Len() == 0 || a.Pointer() == b.Pointer() {
			return true
		}
		for i := range a.Len() {
			if !deepEqual(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Pointer:
		if a.Type() == twinsPtr {
			return true // (a cache)
		}
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		if a.Pointer() == b.Pointer() {
			return true
		}
		if a.Type() == fontPtr {
			return false // fonts are equal when they are the same
		}
		if a.Type() == calcPtr || a.Type() == anchorPtr {
			return a.Elem().FieldByName("Text").String() == b.Elem().FieldByName("Text").String()
		}
		return deepEqual(a.Elem(), b.Elem())
	case reflect.Func:
		return a.IsNil() && b.IsNil()
	case reflect.String:
		return a.String() == b.String()
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.Float32, reflect.Float64:
		return math.Float64bits(a.Float()) == math.Float64bits(b.Float())
	}
	return false // (a Style has no other kinds)
}

// Restyle returns t with the styles s gives its boxes now. When they
// change only what painting and hit testing read (SameLayout), that is
// a copy of t with t's geometry, in which a box has a new style pointer
// exactly when its style changed, the others keeping theirs; t itself
// when no style changed. When a style changes the layout, or an element
// with a box has no style, Restyle returns nil: the document is to be
// laid out again.
//
// s must give the styles of the same flat tree, and no style to the
// elements that had none: Restyle only sees the elements that have
// boxes. t is not changed.
func (t *Tree) Restyle(s Styler) *Tree {
	if t == nil || t.Root == nil || t.lc == nil {
		return t
	}
	r := &restyler{t: t, s: s, same: map[[2]*Style]bool{}, elems: map[*html.Node]*Style{}}
	r.ps, _ = s.(PseudoStyler)
	if !r.restyle(t.Root, nil, nil, nil) {
		return nil
	}
	if !r.changed {
		return t
	}
	return r.copyTree()
}

// restyler is the state of one Restyle.
type restyler struct {
	t       *Tree
	s       Styler
	ps      PseudoStyler
	changed bool
	moved   bool // a transform changed
	// styles are the new styles of the boxes in tree order (pre-order),
	// bases the styles their generated text and outside markers take
	// (before modLegacy)
	styles, bases []*Style
	same          map[[2]*Style]bool    // SameLayout of an old and a new style
	elems         map[*html.Node]*Style // new styles of elements (for text runs)
	root          *html.Node            // a display: contents root element
	rootStyle     *Style                // and the new style of its box
	counts        struct{ frags, lines, texts, children, markers, results int }

	// copying
	n        int // boxes copied
	boxes    []Box
	frags    []Frag
	lines    []Line
	texts    []textData
	results  []result
	children []*Box
	markers  []Marker
	marks    []*Style            // the markers' new styles
	path     [][2]*Box           // the old and new ancestors of the box being copied
	firsts   map[*Box]*Box       // copies of the first boxes of split inlines
	index    map[*html.Node]*Box // the copy's boxes by node
	pending  [][2]*Box           // boxes whose copy's cont or container is not found yet, and the copy
}

// elemStyle returns the new style of an element, as its text runs take
// it.
func (r *restyler) elemStyle(n *html.Node) *Style {
	if n == r.root && r.rootStyle != nil {
		return r.rootStyle
	}
	st, ok := r.elems[n]
	if !ok {
		st = r.s.Style(n)
		r.elems[n] = st
	}
	return st
}

// markerSource returns the new style of an item's ::marker, nil when no
// rule sets any.
func (r *restyler) markerSource(n *html.Node) *Style {
	if r.ps == nil {
		return nil
	}
	return r.ps.PseudoStyle(n, "marker")
}

// check notes that a box's style old becomes st, reporting whether that
// keeps the layout.
func (r *restyler) check(old, st *Style) bool {
	if old == st {
		return true
	}
	if st == nil {
		return false
	}
	r.changed = true
	k := [2]*Style{old, st}
	same, ok := r.same[k]
	if !ok {
		same = old.SameLayout(st)
		r.same[k] = same
	}
	return same
}

// derived returns a style made anew from its source's, or old when it
// is equal to it: the box keeps its style pointer.
func derived(old, st *Style) *Style {
	if old.Equal(st) {
		return old
	}
	return st
}

// restyle finds the new styles of b's subtree, given the old and new
// styles of b's parent box (pold, pnew) and the base its generated text
// takes (pbase). It reports false when one changes the layout.
func (r *restyler) restyle(b *Box, pold, pnew, pbase *Style) bool {
	old := b.Style
	var base *Style
	switch {
	case b.fs == fsContent:
		// made from the fieldset's computed style
		if pbase == nil {
			return false
		}
		base = derived(old, fieldsetContentStyle(pbase))
	case b.Pseudo == "marker" && b.kind == kInline:
		base = derived(old, insideMarkerStyle(pbase, r.markerSource(b.Node)))
	case b.anonymous:
		// an anonymous box: Inherit(parent's style)
		base = old
		if pnew != pold {
			st := anonymousStyle(pnew, b.kind)
			st.Display = old.Display
			if b.styleMod&modLegacy != 0 {
				base = st
			} else {
				base = derived(old, st)
			}
		}
	case b.kind == kText && b.Node == nil:
		base = pbase // generated text: its pseudo-element's or marker's style
	case b.kind == kText:
		base = r.elemStyle(b.styleOf)
	case b.Pseudo != "":
		if r.ps == nil {
			return false
		}
		base = r.ps.PseudoStyle(b.Node, b.Pseudo)
	default:
		base = r.s.Style(b.Node)
		r.elems[b.Node] = base
		if base != nil && b.styleMod&modContents != 0 {
			r.root = b.Node
			r.rootStyle = derived(old, contentsRootStyle(base))
			base = r.rootStyle
		}
		if base != nil && b.styleMod&modPrincipal != 0 {
			// (the body's writing mode and direction: a body that changes
			// them changes the layout, which check tells)
			var bs *Style
			for c := b.Node.FirstChild; c != nil; c = c.NextSibling {
				if isTag(c, "body") {
					bs = r.s.Style(c)
					break
				}
			}
			if bs == nil {
				return false
			}
			r.root = b.Node
			r.rootStyle = derived(old, principalRootStyle(base, bs))
			base = r.rootStyle
		}
	}
	if base == nil {
		return false
	}
	st := base
	if b.styleMod&modLegacy != 0 && (base != old || !b.anonymous) {
		st = derived(old, legacyItemStyle(base))
	}
	if b.fs == fsBox {
		st = derived(old, fieldsetStyle(base, b.inlineLevel))
	}
	if b.styleMod&modDrawn != 0 {
		if base != b.fsSrc {
			return false
		}
		st = old
	}
	if !r.check(old, st) {
		return false
	}
	if b.mkText != "" && !sameMarker(b.mkStyle, r.markerSource(b.Node)) {
		return false
	}
	if b.Marker != nil {
		st := base // an inside marker's bullet
		if b.kind != kInline {
			st = derived(b.Marker.Style, markerStyle(base, r.markerSource(b.Node)))
		}
		if !r.check(b.Marker.Style, st) {
			return false
		}
		r.marks = append(r.marks, st)
	}
	r.styles = append(r.styles, st)
	r.bases = append(r.bases, base)
	r.counts.frags += len(b.Frags)
	r.counts.lines += len(b.Lines)
	r.counts.children += len(b.Children)
	if b.cur != nil {
		r.counts.results++
	}
	if b.text != nil {
		r.counts.texts++
	}
	if b.Marker != nil {
		r.counts.markers++
	}
	for _, ch := range b.Children {
		if !r.restyle(ch, old, st, base) {
			return false
		}
	}
	return true
}

// copyTree copies t with the new styles. The copy shares nothing that
// laying out or positioning boxes changes (a sticky box's scrolling
// positions them again).
func (r *restyler) copyTree() *Tree {
	t := r.t
	r.boxes = make([]Box, len(r.styles))
	r.frags = make([]Frag, 0, r.counts.frags)
	r.lines = make([]Line, 0, r.counts.lines)
	r.texts = make([]textData, 0, r.counts.texts)
	r.results = make([]result, 0, r.counts.results)
	r.children = make([]*Box, 0, r.counts.children)
	r.markers = make([]Marker, 0, r.counts.markers)
	r.firsts = map[*Box]*Box{}
	r.index = make(map[*html.Node]*Box, len(t.boxes))
	nt := &Tree{Viewport: t.Viewport, Width: t.Width, Height: t.Height, Left: t.Left, boxes: r.index, vertical: t.vertical, annot: t.annot, principal: t.principal, pass: t.pass}
	nt.Root = r.copyBox(t.Root, nil)
	nt.unsized = t.unsized || r.moved
	if len(r.pending) > 0 {
		r.resolvePending()
	}
	lc := *t.lc
	lc.t = nt
	lc.fm = maps.Clone(t.lc.fm)
	lc.results = nil
	nt.lc = &lc
	return nt
}

func (r *restyler) copyBox(b, parent *Box) *Box {
	i := r.n
	r.n++
	nb := &r.boxes[i]
	*nb = *b
	nb.Style = r.styles[i]
	nb.Parent = parent
	r.moved = r.moved || b.transformed() && !b.Style.sameTransform(nb.Style)
	if b.Node != nil && r.t.boxes[b.Node] == b {
		r.index[b.Node] = nb
	}
	if b.cur != nil {
		r.results = append(r.results, *b.cur)
		nb.cur = &r.results[len(r.results)-1]
	}
	if len(b.earlier) > 0 {
		nb.earlier = slices.Clone(b.earlier)
	}
	if b.text != nil {
		r.texts = append(r.texts, *b.text)
		nb.text = &r.texts[len(r.texts)-1]
	}
	if len(b.Lines) > 0 {
		k := len(r.lines)
		r.lines = append(r.lines, b.Lines...)
		nb.Lines = r.lines[k:len(r.lines):len(r.lines)]
	}
	if len(b.Frags) > 0 {
		k := len(r.frags)
		r.frags = append(r.frags, b.Frags...)
		nb.Frags = r.frags[k:len(r.frags):len(r.frags)]
	}
	if b.mkText != "" {
		nb.mkStyle = r.markerSource(b.Node)
	}
	if b.Marker != nil {
		r.markers = append(r.markers, *b.Marker)
		nb.Marker = &r.markers[len(r.markers)-1]
		nb.Marker.Style = r.marks[len(r.markers)-1]
	}
	if b.kind == kInline && b.noEnd && b.cont == nil {
		r.firsts[b] = nb // the first box of a split inline
	}
	if b.cont != nil || b.container != nil {
		nb.cont, nb.container = r.firsts[b.cont], r.ancestor(b.container)
		if b.cont != nil && nb.cont == nil || b.container != nil && nb.container == nil {
			r.pending = append(r.pending, [2]*Box{b, nb})
		}
	}
	r.path = append(r.path, [2]*Box{b, nb})
	if len(b.Children) > 0 {
		k := len(r.children)
		r.children = r.children[:k+len(b.Children)]
		cs := r.children[k : k+len(b.Children) : k+len(b.Children)]
		for j, ch := range b.Children {
			cs[j] = r.copyBox(ch, nb)
		}
		nb.Children = cs
	}
	r.path = r.path[:len(r.path)-1]
	if b.kind == kTable && b.tb != nil && (b.tb.edges != nil || b.tb.columns != nil) {
		copies := map[*Box]*Box{nil: nil, b: nb}
		tableParts(b, nb, copies)
		nb.tb = b.tb.clone(func(o *Box) *Box { return copies[o] })
	}
	return nb
}

// tableParts adds the boxes of the rows, cells and columns of a table b to
// copies, with those of its copy nb.
func tableParts(b, nb *Box, copies map[*Box]*Box) {
	for i, ch := range b.Children {
		if ch.TablePart() || ch.kind == kCell {
			copies[ch] = nb.Children[i]
			if ch.kind != kCell {
				tableParts(ch, nb.Children[i], copies)
			}
		}
	}
}

// ancestor returns the copy of an ancestor of the box being copied.
func (r *restyler) ancestor(old *Box) *Box {
	if old == nil {
		return nil
	}
	for i := len(r.path) - 1; i >= 0; i-- {
		if r.path[i][0] == old {
			return r.path[i][1]
		}
	}
	return nil
}

// resolvePending sets the continuations and containers that were not
// found among the copies made before (layout makes none such: a split
// inline's first box comes first, a container is an ancestor).
func (r *restyler) resolvePending() {
	copies := make(map[*Box]*Box, len(r.boxes))
	i := 0
	var walk func(b *Box)
	walk = func(b *Box) {
		copies[b] = &r.boxes[i]
		i++
		for _, ch := range b.Children {
			walk(ch)
		}
	}
	walk(r.t.Root)
	for _, p := range r.pending {
		p[1].cont, p[1].container = copies[p[0].cont], copies[p[0].container]
	}
}

// RestyleNodes is Restyle for the boxes of some elements alone, whose
// styles, or their pseudo-elements', changed only in what painting and
// hit testing read: it gives the new styles to their boxes, generated
// content and markers, and to the anonymous boxes and text runs that
// take their styles, in t, and returns a tree with t's boxes and
// geometry (another *Tree: frames tell changed layouts by their trees).
// t is not to be used after. It returns nil, and leaves t as it was,
// when a new style changes the layout, or when an element's boxes were
// made in a way Restyle handles: from a style of its own (display:
// contents, -webkit-box items), or with a text-overflow marker or line
// clamp, which take a block container's style into its descendants'.
// Elements without a box are skipped (as long as they lay out nothing).
func (t *Tree) RestyleNodes(s Styler, nodes []*html.Node, same SameLayouts) *Tree {
	if t == nil || t.Root == nil || t.lc == nil {
		return nil
	}
	if same == nil {
		same = SameLayouts{}
	}
	ps, _ := s.(PseudoStyler)
	type update struct {
		b  *Box
		st *Style
	}
	var ups []update
	var marks []*Marker
	var markSt []*Style
	type source struct {
		b  *Box
		ms *Style
	}
	var sources []source // of the items' markers
	ok := true
	set := func(b *Box, st *Style) {
		if !ok || st == b.Style {
			return
		}
		if st == nil || b.Style == nil || !same.Same(b.Style, st) || b.styleMod&^modFieldset != 0 ||
			b.Style.TextOverflow != 0 || b.Style.LineClamp > 0 || st.TextOverflow != 0 || st.LineClamp > 0 {
			ok = false
			return
		}
		ups = append(ups, update{b, st})
	}
	// region gives the new styles to the boxes below b that take theirs
	// from n's: its anonymous boxes, text runs and generated content.
	// pnew is b's new style (b has its old one), base what generated
	// text below takes, est n's new style.
	var n *html.Node
	var est *Style
	var region func(b *Box, pnew, base *Style)
	region = func(b *Box, pnew, base *Style) {
		for _, ch := range b.Children {
			if !ok {
				return
			}
			switch {
			case ch.kind == kText && ch.Node == nil:
				set(ch, base) // generated text
			case ch.kind == kText:
				if ch.styleOf == n {
					set(ch, est)
				}
			case ch.fs == fsContent:
				// a fieldset's content box: made from its computed style
				st := derived(ch.Style, fieldsetContentStyle(est))
				set(ch, st)
				region(ch, st, base)
			case ch.Pseudo == "marker" && ch.kind == kInline:
				var ms *Style
				if ps != nil {
					ms = ps.PseudoStyle(n, "marker")
				}
				st := derived(ch.Style, insideMarkerStyle(base, ms))
				set(ch, st)
				if ch.Marker != nil {
					marks, markSt = append(marks, ch.Marker), append(markSt, st)
				}
				region(ch, st, st)
			case ch.anonymous:
				// Inherit(parent's style), as built
				st := ch.Style
				if pnew != b.Style {
					in := anonymousStyle(pnew, ch.kind)
					in.Display = ch.Style.Display
					st = derived(ch.Style, in)
				}
				set(ch, st)
				region(ch, st, base)
			case ch.Pseudo != "" && ch.Node == n:
				if ps == nil {
					ok = false
					return
				}
				st := ps.PseudoStyle(n, ch.Pseudo)
				set(ch, st)
				region(ch, st, st)
			}
			// other elements' boxes keep their styles
		}
	}
	seen := map[*html.Node]bool{}
	for _, x := range nodes {
		if seen[x] || x == nil || x.Type != html.ElementNode {
			continue
		}
		seen[x] = true
		n, est = x, s.Style(x)
		var buf [1]*Box
		boxes := t.appendBoxes(buf[:0], n)
		if len(boxes) == 0 {
			if est != nil && est.Display == DisplayContents {
				return nil // its text runs and pseudo-elements are in an ancestor's box
			}
			continue
		}
		if est == nil {
			return nil
		}
		for _, b := range boxes {
			if b.fs == fsBox {
				// a fieldset's box: made from its computed style
				fst := derived(b.Style, fieldsetStyle(est, b.inlineLevel))
				set(b, fst)
				region(b, fst, est)
				continue
			}
			set(b, est)
			if b.mkText != "" {
				var ms *Style
				if ps != nil {
					ms = ps.PseudoStyle(n, "marker")
				}
				if !sameMarker(b.mkStyle, ms) {
					return nil
				}
				if m := b.Marker; m != nil {
					st := derived(m.Style, markerStyle(est, ms))
					if st != m.Style && !same.Same(m.Style, st) {
						return nil
					}
					marks, markSt = append(marks, m), append(markSt, st)
				}
				sources = append(sources, source{b, ms})
			}
			region(b, est, est)
		}
		if len(boxes) > 1 {
			// splitInline lifts in-flow blocks out of the inline. A
			// block ::before or ::after now lies between two pieces,
			// outside the regions walked above.
			for i, name := range pseudoNames(n) {
				if name == "" || boxes[0].pseudoSt[i] == nil {
					continue
				}
				b := t.PseudoBox(n, name)
				if b == nil || !b.isBlockLevelInFlow() {
					continue
				}
				if ps == nil {
					return nil
				}
				st := ps.PseudoStyle(n, name)
				set(b, st)
				region(b, st, st)
			}
		}
		if !ok {
			return nil
		}
	}
	unsized := false
	for _, u := range ups {
		unsized = unsized || u.b.transformed() && !u.b.Style.sameTransform(u.st)
		u.b.Style = u.st
	}
	for i, m := range marks {
		m.Style = markSt[i]
	}
	for _, s := range sources {
		s.b.mkStyle = s.ms
	}
	nt := t.shallow()
	nt.unsized = nt.unsized || unsized
	return nt
}

// sameTransform reports whether two styles that lay out the same transform
// their boxes alike.
func (s *Style) sameTransform(o *Style) bool {
	return s.Transform == o.Transform || s.Transform != nil && o.Transform != nil && *s.Transform == *o.Transform
}

// Reposition returns t with the document positions of its boxes computed
// anew, for other scroll offsets of scroll containers (Scroller): the
// layout stays. t is not to be used after.
func (t *Tree) Reposition() *Tree {
	if t == nil || t.Root == nil || t.lc == nil {
		return t
	}
	nt := t.shallow()
	nt.lc.position()
	return nt
}

// shallow returns another Tree with t's boxes, without t's display list.
func (t *Tree) shallow() *Tree {
	nt := *t
	nt.takeDisplayBuffer(t)
	lc := *t.lc
	lc.t = &nt
	nt.lc = &lc
	return &nt
}
