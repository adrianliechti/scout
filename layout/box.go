package layout

import (
	"math"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout/font"
)

// Rect is a rectangle in CSS px.
type Rect struct{ X, Y, W, H float64 }

// Right returns the right edge.
func (r Rect) Right() float64 { return r.X + r.W }

// Bottom returns the bottom edge.
func (r Rect) Bottom() float64 { return r.Y + r.H }

// Empty reports whether r has no area.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Contains reports whether the point is inside r (right and bottom edges
// excluded).
func (r Rect) Contains(x, y float64) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Union returns the smallest rectangle containing r and o; an empty-sized
// rectangle with no position counts as nothing.
func (r Rect) Union(o Rect) Rect {
	x0, y0 := math.Min(r.X, o.X), math.Min(r.Y, o.Y)
	x1, y1 := math.Max(r.Right(), o.Right()), math.Max(r.Bottom(), o.Bottom())
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// Intersect returns the intersection of r and o (zero size if disjoint).
func (r Rect) Intersect(o Rect) Rect {
	x0, y0 := math.Max(r.X, o.X), math.Max(r.Y, o.Y)
	x1, y1 := math.Min(r.Right(), o.Right()), math.Min(r.Bottom(), o.Bottom())
	if x1 < x0 {
		x1 = x0
	}
	if y1 < y0 {
		y1 = y0
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// Translate moves r.
func (r Rect) Translate(dx, dy float64) Rect { return Rect{r.X + dx, r.Y + dy, r.W, r.H} }

type kind uint8

const (
	kBlock    kind = iota // block container (flow or flow-root)
	kInline               // inline box
	kText                 // text run
	kBreak                // <br>
	kReplaced             // replaced element or form control
	kFlex
	kGrid
	kTable
	kRowGroup
	kRow
	kCell // a table cell: a block container
	kColumn
	kRubyCol // a ruby column: a base and its annotation (ruby.go)
)

// Box is a box of the box tree. Geometry is in CSS px; positions in the
// document (the initial containing block's origin), after the scroll
// offsets of scroll containers.
type Box struct {
	Node   *html.Node // nil for anonymous boxes; the element for generated ones
	Style  *Style
	Pseudo string // "before", "after" or "marker" for generated content
	Parent *Box
	// Children are the child boxes in tree order (out-of-flow ones
	// included).
	Children []*Box

	kind        kind
	inlineLevel bool // inline-level (atomic unless kInline/kText/kBreak)
	inlineFC    bool // a block container whose children are inline-level
	anonymous   bool
	bfcRoot     bool  // establishes a block formatting context
	styleMod    uint8 // how the box's style was made from its source's (restyle.go)
	// writing modes (writing.go): the writing mode of the coordinates
	// the box is laid out in, and whether its geometry is mapped to
	// physical coordinates (lg: its layout-space geometry, kept for the
	// next layout)
	owm       WritingMode
	phys      bool
	cont      *Box // the first box of a split inline (block-in-inline)
	container *Box // inline-level boxes: the block container of their line
	// styleOf is the element whose style a text run takes: its flat tree
	// parent, which may have no box (display: contents)
	styleOf *html.Node
	clip    int32 // its index in plBuilder.clips
	copied  int32 // the index of its last copy (Tree.copied)
	// col is a cell's column in its table (table.go), and 1 for what is
	// under something else of a drawing (foreign.go)
	col int32
	// ellipsisLine is 1 + the index of the line that ends with an
	// ellipsis because a line clamp ends there (0: none)
	ellipsisLine int32
	fsSrc        *Style // a fieldset box's original computed style (fieldset.go)

	// Used box model values.
	Margin, Border, Padding [4]float64

	x, y   float64 // border box, relative to the containing box (see absPass)
	W, H   float64 // border box size
	ax, ay float64 // document position of the border box

	// Lines are the line boxes of a block container with inline content.
	Lines []Line
	// Frags are the fragments of inline boxes and text runs, one per line.
	Frags []Frag
	// Field is the editable text of an input or textarea.
	Field *TextField

	// Overflow: the scrollable overflow rectangle, relative to the padding
	// box origin (ScrollW/ScrollH are its size, at least the padding box).
	ScrollW, ScrollH float64
	scrollX, scrollY float64

	// used insets of a relatively, absolutely or fixed positioned box
	insets [4]float64
	// used track sizes of a grid container
	tracks *gridTracks
	// the columns of a multi-column container, and the parts of a box in
	// several (columns.go)
	cols  *columnFlow
	split *splitBox
	// what a table's layout keeps of a table, or of a cell (table.go)
	tb *tableBox
	// a cell's: the height its content needs, as a border box, and how far
	// its layout moved the content down since (alignCell)
	cellH, cellD float64
	// what a subgrid takes from its parent grid (gridSetup)
	sub *subgrid
	// a mark (ellipsisLine) is the clamp's of clampedBy, whose clampTarget
	// the box is (one that is no longer its clamp's, of a layout before,
	// doesn't count)
	clampedBy   *Box
	clampTarget *Box

	baseline float64 // distance from the border-box top to the box's baseline
	firstBL  float64 // first line's baseline (flex/grid/table alignment)
	// Keep flags together. A layout box and its cached result are
	// allocated for every element and text run.
	hasBaseline, hasFirstBL bool
	hasInsets               bool
	hDef                    bool // its height was definite when it was laid out
	fixed                   bool // position: fixed, or inside one
	// top: the box is in the top layer (toplayer.go), a child of the root
	top bool
	// anchor positioning (anchor.go): position-visibility hides the box;
	// the position option its layout used (0: its own style), and the
	// last one that fit
	anchorHidden    bool
	cutOff          bool // an atomic inline an ellipsis takes the place of
	tryIdx, lastTry int32
	// content-visibility (contain.go): skip, it skips its contents; the
	// axes with a last remembered content size (rem)
	hasRem  [2]bool
	skip    bool
	inner   bool   // being laid out in its own writing mode (writing.go)
	noStart bool   // a continuation: no start edge
	noEnd   bool   // split before its end: no end edge
	fs      uint8  // what the box is to a fieldset (fieldset.go)
	made    uint8  // the parent box it was made in (madeIn), see pseudoSt
	pass    uint32 // the last layout that reused the box (Tree.pass)
	// intrKey is not 0 when minC and maxC are its content's sizes: what
	// they were measured with (lctx.intrinsic)
	intrKey float32
	// a ruby column's: how far its annotation may overhang the text
	// before and after its ruby container (ruby.go)
	rubyOH [2]float64
	rem    [2]float64        // see hasRem
	stick  *StickyConstraint // a sticky positioned box's (absPass)
	text   *textData

	// wm is what the writing modes keep of the box (writing.go)
	wm *wmState

	// marker of a list item (outside), painted, not laid out
	Marker *Marker

	// layout cache (lctx.layout): the result of the layout the box and
	// its subtree are in, and of earlier ones under other constraints
	cur        *result
	earlier    []result
	minC, maxC float64
	static     staticPos
	endStrut   strut

	// what building the box read besides its element's style, which a
	// later layout compares to reuse it (Relayout): made, its
	// pseudo-elements' styles and its list marker
	pseudoSt [2]*Style // ::before, ::after
	mkStyle  *Style    // ::marker
	mkText   string
	// text runs of white space the box's fixup left out (cleanup)
	discarded []*Box
}

// Line is a line box.
type Line struct {
	X, Y, W, H float64 // document coordinates
	Baseline   float64 // document y of the baseline (x in a vertical writing mode)
	rx, ry, rb float64 // relative to the container's border box
	// shift is how far text-align moved the content from the line's start
	// edge; over: it is wider than the line
	shift float64
	over  bool
	// Mark is where the line shows an ellipsis, if it does.
	Mark *Mark
}

// Mark is the ellipsis of a line that text-overflow or a line clamp cuts, in
// the block container's style: its place on the inline axis, from the line's
// start (its left or upper end), and its length.
type Mark struct{ Off, W float64 }

// Ellipsis is the text of a line's mark.
const Ellipsis = "…"

// MarkRect returns the rectangle of the ellipsis of b's line i.
func (b *Box) MarkRect(i int) (Rect, bool) {
	if i >= len(b.Lines) || b.Lines[i].Mark == nil {
		return Rect{}, false
	}
	ln := &b.Lines[i]
	f, _ := b.Style.Font()
	m := f.Metrics(b.Style.FontSize)
	if b.Style.WritingMode.Vertical() {
		h := m.Ascent + m.Descent
		return Rect{X: ln.Baseline - h/2, Y: ln.Y + ln.Mark.Off, W: h, H: ln.Mark.W}, true
	}
	return Rect{X: ln.X + ln.Mark.Off, Y: ln.Baseline - m.Ascent, W: ln.Mark.W, H: m.Ascent + m.Descent}, true
}

// Frag is a fragment of an inline box or text run on one line. For text,
// Rect is the content area (ascent + descent of its font); for an inline
// box its border box on that line.
type Frag struct {
	Rect
	Line     int     // index in the container's Lines
	Baseline float64 // document y (x when Vertical)
	// Text runs: the rendered (collapsed, transformed) text and its range
	// of the node's data.
	Text       string
	Start, End int
	// WordGap is the extra width of each space of justified text.
	WordGap float64
	// Hang is how much of it, at the end of its line, are spaces that hang
	// (white-space: pre-wrap): nothing scrolls to see them.
	Hang float64
	// Hyphen is the width of the hyphen shown after the text, which is
	// not in its rectangle, for a line broken at a soft hyphen (hyphen.go).
	Hyphen float64
	// RTL text runs right to left: Text is drawn from the right edge
	// (bidi.go).
	RTL bool
	// Context is what the text has before and after it.
	Context font.Context
	// Vertical: the fragment is on a vertical line (a vertical writing
	// mode): its text runs down its rectangle, or up in sideways-lr.
	Vertical bool
	// Inline boxes: whether the fragment has the box's start and end edges.
	First, Last bool
	// Cut is what text-overflow or a line clamp leaves of a text fragment,
	// nil if all of it and no ellipsis is next to it.
	Cut *Cut
	// positions relative to the container's border box, set by layout
	rx, ry, rb float64
}

// Cut is the part of a text fragment that is shown: Text[From:To], which
// starts Off px from the fragment's left (upper) end and is W px long. Mark:
// the line's ellipsis is next to it.
type Cut struct {
	From, To int
	Off, W   float64
	Mark     bool
}

// Shown returns the part of a text fragment that is painted, with its
// context, and where it is on the inline axis: how far from the fragment's
// left (upper) end it starts, and its length.
func (fr *Frag) Shown() (text string, ctx font.Context, off, w float64) {
	c := fr.Cut
	if c == nil || c.From == 0 && c.To == len(fr.Text) {
		if fr.Vertical {
			return fr.Text, fr.Context, 0, fr.H
		}
		return fr.Text, fr.Context, 0, fr.W
	}
	ctx = fr.Context
	if c.From > 0 {
		ctx = ctx.After(fr.Text[:c.From])
	}
	if c.To < len(fr.Text) {
		ctx = ctx.Before(fr.Text[c.To:], fr.Context)
	}
	return fr.Text[c.From:c.To], ctx, c.Off, c.W
}

// IsCut reports whether only a part of the fragment's text is shown.
func (fr *Frag) IsCut() bool {
	return fr.Cut != nil && (fr.Cut.From > 0 || fr.Cut.To < len(fr.Text))
}

// shownRect returns the rectangle of the part of a text fragment that is
// shown.
func (fr *Frag) shownRect() Rect {
	r, c := fr.Rect, fr.Cut
	if fr.Vertical {
		r.Y, r.H = r.Y+c.Off, c.W
	} else {
		r.X, r.W = r.X+c.Off, c.W
	}
	return r
}

// Kind names, for debugging.
func (b *Box) Kind() string {
	switch b.kind {
	case kInline:
		return "inline"
	case kText:
		return "text"
	case kBreak:
		return "br"
	case kReplaced:
		return "replaced"
	case kFlex:
		return "flex"
	case kGrid:
		return "grid"
	case kTable:
		return "table"
	case kRowGroup:
		return "row-group"
	case kRow:
		return "row"
	case kCell:
		return "cell"
	case kColumn:
		return "column"
	case kRubyCol:
		return "ruby-column"
	}
	return "block"
}

// IsText reports whether b is a text run.
func (b *Box) IsText() bool { return b.kind == kText }

// IsInline reports whether b is a non-atomic inline box (or text or a
// line break), whose geometry is its fragments.
func (b *Box) IsInline() bool { return b.kind == kInline || b.kind == kText || b.kind == kBreak }

// IsInlineLevel reports whether b is inline-level: an inline box, text, a
// line break or an atomic inline (inline-block, an image, a control). A
// box laid out as a flex or grid item, a float or an absolutely
// positioned box is block-level, whatever its display.
func (b *Box) IsInlineLevel() bool { return b.inlineLevel }

// UsedInsets returns the used top, right, bottom and left of a
// relatively, absolutely or fixed positioned box (getComputedStyle's
// resolved values); ok is false for other boxes.
func (b *Box) UsedInsets() (insets [4]float64, ok bool) { return b.insets, b.hasInsets }

// GridTracks returns the used sizes of a grid container's columns and
// rows, implicit tracks included (nil for other boxes).
func (b *Box) GridTracks() (cols, rows []float64) {
	if b.tracks == nil {
		return nil, nil
	}
	return b.tracks.cols, b.tracks.rows
}

type gridTracks struct{ cols, rows []float64 }

// IsReplaced reports whether b is a replaced element or form control.
func (b *Box) IsReplaced() bool {
	return b.kind == kReplaced || b.Style != nil && b.Style.AltImage.fallsBack() && !b.anonymous
}

// Anonymous reports whether b was generated without an element.
func (b *Box) Anonymous() bool { return b.anonymous }

// Fixed reports whether b is fixed-positioned or inside such a box: its
// document position is relative to the viewport, which doesn't scroll.
func (b *Box) Fixed() bool { return b.fixed }

// Continuation returns the first box of an inline split by a block, nil
// for others.
func (b *Box) Continuation() *Box { return b.cont }

// Container returns the block container of an inline-level box's line.
func (b *Box) Container() *Box { return b.container }

// FixedBackground reports whether a background image stays anchored to
// the viewport. A transform on the element or an ancestor turns a fixed
// background into a scrolling one (CSS Transforms 1, section 3).
func (b *Box) FixedBackground() bool {
	if b == nil || b.Style == nil {
		return false
	}
	for i := range b.Style.BgLayers {
		if !b.Style.BgLayers[i].Fixed {
			continue
		}
		for p := b; p != nil; p = p.Parent {
			if p.Style != nil && p.Style.Transform != nil {
				return false
			}
		}
		return true
	}
	return false
}

// BorderBox returns the border box in document coordinates. For inline
// boxes, the union of their fragments.
func (b *Box) BorderBox() Rect {
	if b.IsInline() {
		var r Rect
		for i, f := range b.Frags {
			if i == 0 {
				r = f.Rect
			} else {
				r = r.Union(f.Rect)
			}
			if h, ok := b.HyphenRect(&f); ok {
				r = r.Union(h)
			}
		}
		return r
	}
	return Rect{b.ax, b.ay, b.W, b.H}
}

// PaddingBox returns the padding box in document coordinates.
func (b *Box) PaddingBox() Rect {
	r := b.BorderBox()
	return Rect{r.X + b.Border[Left], r.Y + b.Border[Top], math.Max(0, r.W-b.Border[Left]-b.Border[Right]), math.Max(0, r.H-b.Border[Top]-b.Border[Bottom])}
}

// ContentBox returns the content box in document coordinates.
func (b *Box) ContentBox() Rect {
	r := b.PaddingBox()
	return Rect{r.X + b.Padding[Left], r.Y + b.Padding[Top], math.Max(0, r.W-b.Padding[Left]-b.Padding[Right]), math.Max(0, r.H-b.Padding[Top]-b.Padding[Bottom])}
}

// MarginBox returns the margin box in document coordinates.
func (b *Box) MarginBox() Rect {
	r := b.BorderBox()
	return Rect{r.X - b.Margin[Left], r.Y - b.Margin[Top], r.W + b.Margin[Left] + b.Margin[Right], r.H + b.Margin[Top] + b.Margin[Bottom]}
}

// Rects returns the box's border boxes: one per fragment for inline boxes.
func (b *Box) Rects() []Rect { return b.rects(b.Xform()) }

func (b *Box) rects(xf Xform) []Rect {
	if b.IsInline() {
		out := b.inlineRects()
		for i, r := range out {
			out[i] = xf.Rect(r)
		}
		return out
	}
	if ps := b.Pieces(); ps != nil {
		out := make([]Rect, 0, len(ps))
		for _, r := range ps {
			out = append(out, xf.Rect(r))
		}
		return out
	}
	return []Rect{xf.Rect(b.BorderBox())}
}

// ScrollOffset returns the scroll offset applied to b's contents.
func (b *Box) ScrollOffset() (x, y float64) { return b.scrollX, b.scrollY }

// StickyConstraint is what the offset of a sticky positioned box depends
// on, so that a compositor can move the box as the viewport scrolls
// without laying the document out again (css-position-3 §3.4, see
// StickyConstraint.Offset).
type StickyConstraint struct {
	// Rect is the box's border box where it would be without the offset.
	Rect Rect
	// Container is the rectangle its border box stays in: its containing
	// block's content box less its margins.
	Container Rect
	// Inset are the used top, right, bottom and left insets (NaN: auto),
	// percentages resolved against the viewport.
	Inset [4]float64
	// Viewport reports whether its sticky view rectangle is the viewport,
	// scrolled: its offset depends on the viewport's scroll position. Else
	// it is a scroll container's content box, or the viewport of a fixed
	// box, which the viewport's scrolling doesn't move.
	Viewport bool
	// Width and Height are the viewport's size, for Offset.
	Width, Height float64
}

// Offset returns the offset of the box at a scroll position of the
// viewport (for a constraint that is not Viewport, at any position: the
// offset the layout gave it).
func (s *StickyConstraint) Offset(scrollX, scrollY float64) (dx, dy float64) {
	view := Rect{scrollX, scrollY, s.Width, s.Height}
	return stickyShift(s.Rect, s.Container, view, s.Inset)
}

// Sticky returns the constraint of a sticky positioned box, ok false for
// other boxes.
func (b *Box) Sticky() (c StickyConstraint, ok bool) {
	if b.stick == nil {
		return StickyConstraint{}, false
	}
	return *b.stick, true
}

// Baseline returns the document y of b's first or last line's baseline,
// ok false if it has none.
func (b *Box) Baseline() (float64, bool) { return b.ay + b.baseline, b.hasBaseline }

// IsScrollContainer reports whether b clips and scrolls its overflow.
func (b *Box) IsScrollContainer() bool {
	return b.Field != nil || b.Style != nil && b.Style.isScrollContainer() && !b.IsInline()
}

// IsTable reports whether b is a table's box.
func (b *Box) IsTable() bool { return b.kind == kTable }

// clipArea returns the area b's overflow is clipped to: its padding box,
// or the border box of a table whose collapsed borders are inside it
// (Chrome).
func (b *Box) clipArea() Rect {
	if b.IsTable() && b.CollapsedBorders() {
		return b.BorderBox()
	}
	return b.PaddingBox()
}

// ClientSize returns the padding box size without scrollbars.
func (b *Box) ClientSize() (w, h float64) {
	if b.IsInline() {
		return 0, 0
	}
	return math.Max(0, b.W-b.Border[Left]-b.Border[Right]), math.Max(0, b.H-b.Border[Top]-b.Border[Bottom])
}

// Walk calls f for b and its descendants in tree order until f returns
// false for a box (whose descendants are then skipped).
func (b *Box) Walk(f func(*Box) bool) {
	if !f(b) {
		return
	}
	for _, c := range b.Children {
		c.Walk(f)
	}
}

func (b *Box) add(c *Box) {
	c.Parent = b
	b.Children = append(b.Children, c)
}

func (b *Box) isFloat() bool {
	// (a text run has its element's style)
	return b.Style.Float != FloatNone && b.kind != kText && !b.Style.isOutOfFlow() && b.Parent != nil && !b.inFlexOrGrid()
}

func (b *Box) isOutOfFlow() bool { return b.kind != kText && b.Style.isOutOfFlow() }

func (b *Box) inFlexOrGrid() bool {
	p := b.Parent
	return p != nil && (p.kind == kFlex || p.kind == kGrid || p.kind == kReplaced)
}

// isInFlowBlock: a block-level in-flow box.
func (b *Box) inFlow() bool { return !b.isOutOfFlow() && !b.isFloat() }
