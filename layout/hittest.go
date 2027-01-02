package layout

import (
	"math"
	"slices"
	"sort"
	"sync"
)

// Paint order (CSS 2.1 Appendix E) as a display list, shared by painting
// and hit testing: stacking contexts with negative z-index, block
// backgrounds, floats, inline content, positioned descendants (z-index
// auto/0, painted as if they made stacking contexts) and positive z-index.

// ItemKind is the kind of a display item.
type ItemKind uint8

const (
	ItemBox      ItemKind = iota // a box's background and borders
	ItemInline                   // an inline box fragment's background and borders
	ItemText                     // a text fragment
	ItemReplaced                 // a replaced element's content (image, control)
	ItemMarker                   // a list marker
	ItemPushOpacity
	ItemPopOpacity
	// the collapsed borders above and in row Frag of a table (or below its
	// last row; Box.TableBorders)
	ItemTableBorders
	ItemOutline // a box's outline, over its content (Box.OutlineRects)
	ItemResizer // the corner that resizes a box, over its content (Box.Resizer)
	ItemMark    // the ellipsis of line Frag of a block container (Box.MarkRect)
	ItemMask    // a box's mask layers (the painter's own: in no display list)
)

// DisplayItem is one thing to paint.
type DisplayItem struct {
	Kind    ItemKind
	Box     *Box
	Frag    int  // fragment index for ItemInline and ItemText, line index for ItemMark
	Clip    Rect // the clip (from overflow, clip and clip-path), if Clipped, transformed
	Clipped bool
	Opacity float64 // for ItemPushOpacity
	// Effects: an ItemPushOpacity group is painted offscreen, then through
	// its box's filter, clip-path shape and masks, over its backdrop-filtered
	// backdrop, blended as its mix-blend-mode says (Filter Effects 1 and
	// 2, CSS Masking 1, Compositing and Blending 1); or it is an isolated
	// group a descendant blends with. Its Clip, Xform and Clips are
	// its box's, which clip and transform what it paints as a whole.
	Effects bool
	// Escapes: something in the Effects group isn't under all the clips the
	// group is under (what is positioned in a box further out). These clip
	// each item in it then, not the group as a whole.
	Escapes bool
	Xform   Xform // the box's transform (Identity if none)
	// Clips are the clips the item is under, from the innermost out: Clip
	// is their intersection, as far as an upright rectangle can be. nil:
	// none.
	Clips *Clipping
}

// UsesBackdrop reports whether the group filters or blends with what
// was painted below it. A hidden box can still have visible descendants
// that blend, but its own backdrop-filter does not run.
func (it *DisplayItem) UsesBackdrop() bool {
	if it.Kind != ItemPushOpacity || !it.Effects || it.Opacity == 0 {
		return false
	}
	st := it.Box.Style
	return st.Blend != BlendNormal || len(st.BackdropFilter) > 0 && st.Visibility == Visible
}

// Clipping is a clip of a box: of the descendants it contains, or
// (clip, clip-path) of itself too.
type Clipping struct {
	Box    *Box // whose clip it is
	Rect   Rect // where Xform maps
	Round  bool // the padding box of Box, with the curve of its corners
	Xform  Xform
	Bounds Rect      // of the transformed Rect
	Up     *Clipping // the next further out
	// Shaped is the first clip, from this one out, that isn't an upright
	// rectangle: it has rounded corners, or its transform turns or slants
	// it. nil: none.
	Shaped *Clipping
}

// Under reports whether c is o or a clip under it.
func (c *Clipping) Under(o *Clipping) bool {
	for ; c != o; c = c.Up {
		if c == nil {
			return false
		}
	}
	return true
}

type clipInfo struct {
	r     Rect
	ok    bool
	xf    Xform // the transform of the boxes below
	clips *Clipping
}

// clipSlab is how many clips are allocated at once: those of a display list
// live and die together.
const clipSlab = 32

// clip clips what is below to r of box b (round: to the curve of its
// padding box). The Clipping comes from slab.
func (c *clipInfo) clip(b *Box, r Rect, round bool, slab *[]Clipping) {
	up := c.clips
	if len(*slab) == 0 {
		*slab = make([]Clipping, clipSlab)
	}
	c.clips, *slab = &(*slab)[0], (*slab)[1:]
	*c.clips = Clipping{Box: b, Rect: r, Round: round, Xform: c.xf, Bounds: c.xf.Rect(r), Up: up}
	if upright := c.xf.B == 0 && c.xf.C == 0 || c.xf.A == 0 && c.xf.D == 0; round || !upright {
		c.clips.Shaped = c.clips
	} else if up != nil {
		c.clips.Shaped = up.Shaped
	}
	r = c.clips.Bounds
	if c.ok {
		r = c.r.Intersect(r)
	}
	c.r, c.ok = r, true
}

type plBuilder struct {
	items []DisplayItem
	clips []clipInfo // by Box.clip
	slab  []Clipping // spare ones
	root  *Box
	// blends: a box blends (mix-blend-mode) with the stacking context
	// being built, which is an isolated group then
	blends bool
	// the boxes with an outline in the contexts being built, not painted yet
	outlined []*Box
}

// takeDisplayBuffer transfers the storage of a consumed tree, never the
// items: they refer to its old boxes, clips and transforms. Clear once
// even if there are several layout changes between paints.
func (t *Tree) takeDisplayBuffer(prev *Tree) {
	t.paint, prev.paint = prev.paint, nil
	t.paintValid, prev.paintValid = false, false
	if cap(t.paint) > max(1024, 4*prev.painted) {
		t.paint = nil // a much larger page was replaced
		return
	}
	clear(t.paint)
	t.paint = t.paint[:0]
}

// DisplayList returns the document's display items in paint order. They
// belong to the tree and cannot be retained after it has been consumed by
// a Relayout, Restyle or Reposition.
func (t *Tree) DisplayList() []DisplayItem {
	if t == nil || t.Root == nil {
		return nil
	}
	if !t.paintValid {
		clips := clipBufs.Get().(*[]clipInfo)
		pb := &plBuilder{clips: (*clips)[:0], root: t.Root, items: t.paint[:0]}
		if cap(pb.items) == 0 {
			// Most boxes contribute at least one item on first paint.
			n := t.painted
			if n == 0 {
				n = len(t.boxes)
			}
			if n > 0 {
				pb.items = make([]DisplayItem, 0, n+n/8+8)
			}
		}
		pb.addClip(clipInfo{xf: Identity}) // 0: the viewport
		pb.computeClips(t.Root, 0, 0, 0)
		pb.stackingContext(t.Root)
		t.paint, t.painted, t.paintValid = pb.items, len(pb.items), true
		clear(pb.clips) // (their boxes)
		*clips = pb.clips
		clipBufs.Put(clips)
	}
	return t.paint
}

// clipBufs holds the clips of a display list built before, for the next.
var clipBufs = sync.Pool{New: func() any { return new([]clipInfo) }}

// Boxes with no new clipping or transform share their ancestor's entry.
// Indices stay valid when appending to the clip buffer grows it.
func (pb *plBuilder) addClip(c clipInfo) int32 {
	i := int32(len(pb.clips))
	pb.clips = append(pb.clips, c)
	return i
}

// computeClips records the clip of each box: the intersection of the
// clipping padding boxes of the ancestors in its containing block chain
// (an absolutely positioned box escapes the clips of ancestors below its
// containing block, a fixed one all of them but those of its containing
// block, if not the viewport), and its own clip or clip-path. abs and fix
// are the clips for absolutely and fixed positioned descendants.
func (pb *plBuilder) computeClips(b *Box, flow, abs, fix int32) {
	c := flow
	switch b.Style.Position {
	case PositionAbsolute:
		c = abs
	case PositionFixed:
		c = fix // the viewport's, or a transformed (filtered...) ancestor's
	}
	if b.top {
		c = 0
	}
	// clip and clip-path clip the box itself and its descendants
	if transformed := b.transformed(); transformed || b.Style.ClipKind != ClipNone {
		x := pb.clips[c]
		if transformed {
			x.xf = b.ownXform().Then(x.xf)
		}
		if r, ok := b.ownClip(); ok {
			x.clip(b, r, false, &pb.slab)
		}
		c = pb.addClip(x)
	}
	b.clip = c
	if len(b.Children) == 0 {
		return
	}
	cc := c
	if cx, cy := b.Style.clipsAxes(); (cx || cy) && !b.IsInline() {
		r := b.clipArea()
		if b.IsReplaced() && !b.hasParts() {
			r = b.ContentBox()
		}
		if !cx {
			r.X, r.W = -1e9, 2e9
		}
		if !cy {
			r.Y, r.H = -1e9, 2e9
		}
		x := pb.clips[c]
		x.clip(b, r, b.Style.HasRadius() && cx && cy, &pb.slab)
		cc = pb.addClip(x)
	}
	ca, cf := abs, fix
	if st := b.Style; st.ClipKind == ClipInset || st.ClipShape != nil || st.HasClipRefs() || len(st.MaskLayers) > 0 {
		ca, cf = c, c // a mask is a clip of all in the box, under those of the box
	}
	if b.containsAbs() || b == pb.root {
		ca = cc // b is its absolutely positioned descendants' containing block
	} else if ca != cc && pb.clips[ca].xf != pb.clips[cc].xf {
		x := pb.clips[ca]
		x.xf = pb.clips[cc].xf
		ca = pb.addClip(x)
	}
	if b.containsFixed() && b != pb.root {
		cf = cc // and its fixed positioned descendants'
	}
	for _, ch := range b.Children {
		pb.computeClips(ch, cc, ca, cf)
	}
}

func (pb *plBuilder) emit(kind ItemKind, b *Box, frag int) {
	c := &pb.clips[b.clip]
	pb.items = append(pb.items, DisplayItem{Kind: kind, Box: b, Frag: frag, Clip: c.r, Clipped: c.ok, Xform: c.xf, Clips: c.clips})
}

// isLayer reports whether a descendant box paints as its own (pseudo)
// stacking context in the enclosing stacking context's positioned phases.
func isLayer(b *Box) bool {
	if b.kind == kText {
		return false // a text run shares its element's style
	}
	return b.Style.isPositioned() || createsSC(b)
}

// createsSC reports whether b establishes a stacking context (css-position
// 4, css-contain, Chrome): its positioned descendants and stacking contexts
// are painted in it, not in the enclosing one.
func createsSC(b *Box) bool {
	st := b.Style
	switch {
	case b.top:
		return true
	case st.Opacity < 1 || b.transformed() || st.Isolated:
		return true
	case st.Position == PositionFixed || st.Position == PositionSticky:
		return true
	case !st.ZAuto && (st.isPositioned() || b.inFlexOrGrid()):
		return true
	case st.contained() && !b.IsInline():
		return true
	}
	return false
}

func zOf(b *Box) int {
	if b.top {
		return math.MaxInt // above the document, in tree order
	}
	if b.Style.ZAuto {
		return 0
	}
	return b.Style.ZIndex
}

// hasEffects reports whether a stacking context paints through effects
// that need it painted offscreen first (DisplayItem.Effects).
func hasEffects(b *Box) bool {
	st := b.Style
	return st.hasEffects() || len(st.MaskLayers) > 0 && !b.MasksDecorations()
}

func (st *Style) hasEffects() bool {
	return len(st.Filter) > 0 || len(st.BackdropFilter) > 0 || st.Blend != BlendNormal || st.ClipShape != nil || st.HasClipRefs()
}

// HasClipRefs reports whether any SVG clip paths apply to the box.
func (st *Style) HasClipRefs() bool {
	return st.ClipRef != "" || len(st.DrawnClips) > 0
}

// Refs calls f with the ids of the SVG elements of the document that the
// box's effects reference: masks, clip paths and filters.
func (st *Style) Refs(f func(id string)) {
	if st.ClipRef != "" {
		f(st.ClipRef)
	}
	for i := range st.DrawnClips {
		f(st.DrawnClips[i].Ref)
	}
	for i := range st.MaskLayers {
		if id := st.MaskLayers[i].Ref; id != "" {
			f(id)
		}
	}
	for _, ops := range [2][]FilterOp{st.Filter, st.BackdropFilter} {
		for i := range ops {
			if id := ops[i].Ref; id != "" {
				f(id)
			}
		}
	}
}

// MasksDecorations reports whether b has masks and shows nothing but its
// background, borders and inner shadows (an icon: a color masked by a
// picture): masking these does what masking the box and all in it does.
func (b *Box) MasksDecorations() bool {
	st := b.Style
	if len(st.MaskLayers) == 0 || len(b.Children) > 0 || len(b.Frags) > 0 || b.IsReplaced() || b.IsInline() || b.split != nil ||
		b.Marker != nil || st.hasEffects() || st.NativeAppearance || st.Resize != ResizeNone || st.Outline.Auto || st.Outline.Width > 0 {
		return false
	}
	for i := range st.MaskLayers {
		if st.MaskLayers[i].Clip == AreaNone || st.MaskLayers[i].Ref != "" {
			return false
		}
	}
	return true
}

// stackingContext paints a stacking context (or a positioned box or float
// painted as if it were one).
func (pb *plBuilder) stackingContext(b *Box) {
	if b.anchorHidden {
		return // position-visibility hides it and its subtree
	}
	if b.cutOff && b.inlineLevel && !b.IsInline() && !b.isOutOfFlow() && !b.isFloat() {
		return // a line's ellipsis took its place
	}
	op := b.Style.Opacity
	start := len(pb.items)
	fx := hasEffects(b)
	if b == pb.root && len(b.Style.Filter) == 0 && len(b.Style.BackdropFilter) == 0 && b.Style.ClipShape == nil && !b.Style.HasClipRefs() && len(b.Style.MaskLayers) == 0 {
		fx = false // the root blends with nothing
	}
	group := op < 1 || fx
	if group {
		c := &pb.clips[b.clip]
		pb.items = append(pb.items, DisplayItem{Kind: ItemPushOpacity, Box: b, Opacity: math.Max(0, math.Min(1, op)), Effects: fx,
			Clip: c.r, Clipped: c.ok, Xform: c.xf, Clips: c.clips})
	}
	sc := b == pb.root || createsSC(b)
	outer := pb.blends
	if sc {
		pb.blends = false
	}
	pb.emitBox(b)
	outlined := len(pb.outlined)
	// the outlines of what is painted so far
	outlines := func() {
		for _, o := range pb.outlined[outlined:] {
			pb.over(o)
		}
		pb.outlined = pb.outlined[:outlined]
		pb.over(b)
	}
	if b.skip {
		outlines()
	} else { // (content-visibility skips its contents: not painted, nor hit)
		// A box painted as if it made a stacking context (a positioned box with
		// z-index auto, a float, an atomic inline) leaves its positioned
		// descendants and stacking contexts to the enclosing stacking context
		// (CSS 2.1 Appendix E), which collects them through it.
		var layers []*Box
		var collect func(p *Box)
		collect = func(p *Box) {
			if p.kind == kReplaced {
				return // (what is in a drawing paints with it)
			}
			for _, ch := range p.Children {
				if isLayer(ch) {
					layers = append(layers, ch)
					if createsSC(ch) {
						continue
					}
				}
				collect(ch)
			}
		}
		if b == pb.root || createsSC(b) {
			collect(b)
		}
		var neg, zero, pos []*Box
		for _, l := range layers {
			switch z := zOf(l); {
			case z < 0:
				neg = append(neg, l)
			case z > 0:
				pos = append(pos, l)
			default:
				zero = append(zero, l)
			}
		}
		sort.SliceStable(neg, func(i, j int) bool { return zOf(neg[i]) < zOf(neg[j]) })
		sort.SliceStable(pos, func(i, j int) bool { return zOf(pos[i]) < zOf(pos[j]) })
		for _, l := range neg {
			pb.stackingContext(l)
		}
		if b.kind != kReplaced { // (what is in it painted with it)
			pb.blocks(b)
			pb.tableBorders(b)
			pb.floats(b)
			pb.inlines(b)
		}
		outlines()
		for _, l := range zero {
			pb.stackingContext(l)
		}
		for _, l := range pos {
			pb.stackingContext(l)
		}
	}
	if sc {
		// what blends in a stacking context blends with what it paints
		// alone: it is an isolated group (Compositing and Blending 1 §3.3);
		// the root's is the canvas
		if pb.blends && b != pb.root {
			if group {
				pb.items[start].Effects = true
			} else {
				c := &pb.clips[b.clip]
				pb.items = slices.Insert(pb.items, start, DisplayItem{Kind: ItemPushOpacity, Box: b, Opacity: 1, Effects: true,
					Clip: c.r, Clipped: c.ok, Xform: c.xf, Clips: c.clips})
				group = true
			}
		}
		pb.blends = outer
	}
	if b.Style.Blend != BlendNormal && b != pb.root {
		pb.blends = true
	}
	if group {
		if g := &pb.items[start]; g.Effects && g.Clips != nil {
			under := g.Clips // (the last seen: items next to each other share them)
			for i := start + 1; i < len(pb.items) && !g.Escapes; i++ {
				if c := pb.items[i].Clips; c != under && pb.items[i].Kind != ItemPopOpacity {
					under, g.Escapes = c, !c.Under(g.Clips)
				}
			}
		}
		pb.items = append(pb.items, DisplayItem{Kind: ItemPopOpacity, Box: b})
	}
}

// emitBox emits a box's own background (and replaced content, marker).
func (pb *plBuilder) emitBox(b *Box) {
	if b.IsInline() {
		// a positioned inline box (or <br>): its content follows in the
		// inline phase
		if b.kind == kInline {
			for i := range b.Frags {
				pb.emit(ItemInline, b, i)
			}
		}
		return
	}
	pb.box(b)
	if b.kind == kReplaced {
		pb.replaced(b)
	}
	if b.Marker != nil {
		pb.emit(ItemMarker, b, 0)
	}
}

// over emits what paints over a box's content.
func (pb *plBuilder) over(b *Box) {
	if b.resizable() {
		pb.emit(ItemResizer, b, 0)
	}
	if b.outlined() {
		pb.emit(ItemOutline, b, 0)
	}
}

// box emits a box's background and borders: in each column it is in.
func (pb *plBuilder) box(b *Box) {
	for i := range max(1, len(b.Pieces())) {
		pb.emit(ItemBox, b, i)
	}
	if tickBox(b) {
		pb.emit(ItemReplaced, b, 0) // native check mark underneath any generated content
	}
}

// blocks emits the backgrounds of in-flow block-level descendants.
func (pb *plBuilder) blocks(p *Box) {
	for _, ch := range p.Children {
		if isLayer(ch) || ch.isFloat() || ch.IsInline() || ch.inlineLevel {
			continue
		}
		pb.box(ch)
		if ch.outlined() || ch.resizable() {
			pb.outlined = append(pb.outlined, ch)
		}
		if ch.Marker != nil {
			pb.emit(ItemMarker, ch, 0)
		}
		if ch.kind == kReplaced {
			continue // (what is in it paints with it)
		}
		pb.blocks(ch)
		pb.tableBorders(ch)
	}
}

// tableBorders emits the collapsed borders of a table, over its cells'
// backgrounds.
func (pb *plBuilder) tableBorders(b *Box) {
	if b.kind != kTable || b.tb == nil || b.tb.edges == nil {
		return
	}
	// (the table's own overflow clips them)
	clip := b.clip
	for _, ch := range b.Children {
		if ch.kind == kRowGroup && !isLayer(ch) {
			clip = ch.clip
			break
		}
	}
	c := &pb.clips[clip]
	for r := 0; r <= b.tb.edges.rows; r++ {
		if b.rowBorders(r) {
			pb.items = append(pb.items, DisplayItem{Kind: ItemTableBorders, Box: b, Frag: r, Clip: c.r, Clipped: c.ok, Xform: c.xf, Clips: c.clips})
		}
	}
}

// floats paints non-positioned floats as pseudo stacking contexts.
func (pb *plBuilder) floats(p *Box) {
	for _, ch := range p.Children {
		if isLayer(ch) {
			continue
		}
		if ch.isFloat() {
			pb.stackingContext(ch)
			continue
		}
		if ch.kind == kReplaced || ch.inlineLevel && !ch.IsInline() {
			continue // atomic inlines paint their floats themselves
		}
		pb.floats(ch)
	}
}

// inlines emits the inline content of block containers in tree order.
func (pb *plBuilder) inlines(p *Box) {
	for _, ch := range p.Children {
		if isLayer(ch) || ch.isFloat() {
			continue
		}
		if ch.IsInline() {
			pb.inlineBox(ch)
			continue
		}
		if ch.inlineLevel {
			pb.stackingContext(ch) // atomic inline
			continue
		}
		if ch.kind == kReplaced {
			pb.replaced(ch)
			continue
		}
		pb.inlines(ch)
	}
	for i := range p.Lines {
		if m := p.Lines[i].Mark; m != nil && m.W > 0 && len(p.Children) > 0 {
			// (clipped as what is in p is)
			c := &pb.clips[p.Children[0].clip]
			pb.items = append(pb.items, DisplayItem{Kind: ItemMark, Box: p, Frag: i, Clip: c.r, Clipped: c.ok, Xform: c.xf, Clips: c.clips})
		}
	}
}

// FlowText calls f for the fragments of the text in b that clips its
// background (background-clip: text): that in its flow, except in
// transformed boxes and positioned floats, as in Chrome.
func (b *Box) FlowText(f func(t *Box, frag int)) {
	if b.kind == kText {
		for i := range b.Frags {
			f(b, i)
		}
		return
	}
	for _, ch := range b.Children {
		if ch.isOutOfFlow() || ch.isFloat() && isLayer(ch) || ch.kind != kText && ch.transformed() {
			continue
		}
		ch.FlowText(f)
	}
}

func (pb *plBuilder) inlineBox(b *Box) {
	switch b.kind {
	case kText:
		for i := range b.Frags {
			pb.emit(ItemText, b, i)
		}
		return
	case kBreak:
		return
	}
	for i := range b.Frags {
		pb.emit(ItemInline, b, i)
	}
	if b.Marker != nil {
		pb.emit(ItemMarker, b, 0)
	}
	if b.outlined() {
		pb.outlined = append(pb.outlined, b)
	}
	for _, ch := range b.Children {
		if isLayer(ch) || ch.isFloat() {
			continue
		}
		if ch.IsInline() {
			pb.inlineBox(ch)
		} else {
			pb.stackingContext(ch)
		}
	}
}

// itemRect returns the area an item covers, in document coordinates.
func (it *DisplayItem) Rect() Rect {
	switch it.Kind {
	case ItemInline, ItemText:
		if it.Frag < len(it.Box.Frags) {
			return it.Box.Frags[it.Frag].Rect
		}
		return Rect{}
	case ItemMarker:
		return Rect{}
	case ItemMark:
		r, _ := it.Box.MarkRect(it.Frag)
		return r
	case ItemTableBorders:
		return it.Box.RowBorders(it.Frag)
	case ItemBox:
		if part, _, ok := it.Box.Piece(it.Frag); ok {
			return part
		}
	}
	return it.Box.BorderBox()
}

// HitTest returns the topmost box at a point in viewport coordinates, the
// viewport scrolled by (sx, sy): the deepest box in paint order whose
// border box (or line fragment) the pixel there touches. Text runs are returned as
// such; their element is their parent. nil: nothing (outside the
// document).
func (t *Tree) HitTest(x, y, sx, sy float64) *Box {
	hits := t.hitTest(x, y, sx, sy, true)
	if len(hits) == 0 {
		return nil
	}
	return hits[0].Box
}

// Hit is a box at a point, or the part of the drawing of an <svg> whose box
// is there.
type Hit struct {
	Box *Box
	// Part is -1 for the box, else the number of the part (Box.Over).
	Part int
}

// HitTestAll returns all boxes at a point, topmost first, each <svg>'s after
// the parts of its drawing.
func (t *Tree) HitTestAll(x, y, sx, sy float64) []Hit {
	return t.hitTest(x, y, sx, sy, false)
}

// pixelIn reports whether the pixel with its top left corner at a point
// touches r: what Chrome tests boxes with, so that one from 20.5 is under
// the mouse at 20.
func pixelIn(r Rect, x, y float64) bool {
	return x+1 > r.X && x < r.X+r.W && y+1 > r.Y && y < r.Y+r.H
}

// pixelIn is pixelIn for a rectangle that m transforms. Two parallelograms
// touch if they do along the axes of both.
func (m Xform) pixelIn(r Rect, x, y float64) bool {
	if m.IsIdentity() {
		return pixelIn(r, x, y)
	}
	if !pixelIn(m.Rect(r), x, y) {
		return false
	}
	if m.B == 0 && m.C == 0 {
		return true
	}
	in, ok := m.Invert()
	if !ok {
		return false
	}
	q := in.Rect(Rect{x, y, 1, 1})
	return q.X+q.W > r.X && q.X < r.X+r.W && q.Y+q.H > r.Y && q.Y < r.Y+r.H
}

// pixelTouches reports whether the pixel at a point touches a rounded
// rectangle that m transforms.
func (m Xform) pixelTouches(g *Shape, x, y float64) bool {
	px := Rect{x, y, 1, 1}
	if !m.IsIdentity() {
		in, ok := m.Invert()
		if !ok {
			return false
		}
		px = in.Rect(px)
	}
	return g.touches(px)
}

// inShapes reports whether a pixel is in the curves and shapes that clip an
// item whose rectangle it touches: rounded and turned clips, the rounded
// corners of its box, and the clip-path of the boxes it is in. The page is
// scrolled to (sx, sy).
func (t *Tree) inShapes(it *DisplayItem, x, y, sx, sy float64) bool {
	for c := it.Clips; c != nil; c = c.Up {
		if c = c.Shaped; c == nil {
			break
		}
		if c.Round {
			if g := c.Box.curve(AreaPadding); !c.Xform.pixelTouches(&g, x, y) {
				return false
			}
		} else if !c.Xform.pixelIn(c.Rect, x, y) {
			return false
		}
	}
	b := it.Box
	if it.Kind == ItemBox && b.split == nil && b.Style.HasRadius() {
		if g := b.curve(AreaBorder); !it.Xform.pixelTouches(&g, x, y) {
			return false
		}
	}
	for ; b != nil; b = b.Parent {
		if b.kind == kText || b.Style.ClipShape == nil && len(b.Style.DrawnClips) == 0 {
			continue
		}
		px, py := x, y
		if it.Box.fixed && !b.fixed {
			px, py = x+sx, y+sy
		}
		px, py, ok := b.Xform().Inverse(px, py)
		if !ok {
			return false
		}
		if g, ok := b.ClipPath(); ok && !g.contains(px, py) {
			return false
		}
		if len(b.Style.DrawnClips) > 0 && t.lc != nil {
			if d, ok := t.lc.drawer.(drawnClipTester); ok && !d.InDrawnClip(b, px, py) {
				return false
			}
		}
	}
	return true
}

func (t *Tree) hitTest(x, y, sx, sy float64, first bool) []Hit {
	if math.IsNaN(x) || math.IsNaN(y) {
		return nil
	}
	x, y = math.Floor(x*64)/64, math.Floor(y*64)/64 // (as precise as boxes)
	items := t.DisplayList()
	var out []Hit
	seen := map[*Box]bool{}
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		b := it.Box
		part := -1
		switch it.Kind {
		case ItemPushOpacity, ItemPopOpacity, ItemMarker, ItemTableBorders, ItemOutline, ItemResizer, ItemMark:
			continue
		case ItemReplaced:
			if first || b.Node == nil || b.Node.Namespace != "svg" {
				continue
			}
			part = it.Frag
		}
		if !b.Style.PointerEvents || b.Style.Visibility != Visible {
			continue
		}
		px, py := x, y
		if !b.fixed {
			px, py = x+sx, y+sy
		}
		if it.Clipped && !pixelIn(it.Clip, px, py) {
			continue
		}
		r := it.Rect()
		if r.W <= 0 && r.H <= 0 || !it.Xform.pixelIn(r, px, py) {
			continue
		}
		if part < 0 {
			if seen[b] {
				continue
			}
		}
		if !t.inShapes(it, px, py, sx, sy) {
			continue
		}
		if part < 0 {
			seen[b] = true
		}
		out = append(out, Hit{b, part})
		if first {
			return out
		}
	}
	return out
}
