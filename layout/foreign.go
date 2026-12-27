package layout

import (
	"slices"

	"github.com/adrianliechti/scout/html"
)

// HTML in drawings: the content of the <foreignObject>s of an inline <svg>
// is laid out in boxes below the replaced box of the <svg>. Each is a block
// container of the size the drawing gives it, transformed to its place
// there, and paints as a stacking context between the shapes before and
// after it.

// Drawer is a Styler that knows the drawings of inline <svg>s.
type Drawer interface {
	// Drawn returns the <foreignObject>s an <svg> shows, in tree order.
	Drawn(svg *html.Node) []*html.Node
	// Place returns where they are when its content box is w×h.
	Place(svg *html.Node, w, h float64) []Drawn
}

// A drawer can test the clip paths of a box it placed. The point is in
// the box's coordinates, before its transform.
type drawnClipTester interface {
	InDrawnClip(b *Box, x, y float64) bool
}

// Drawn is where a drawing puts the box of one of its elements.
type Drawn struct {
	Node *html.Node
	W, H float64 // of the border box
	// To maps it, with its corner at the origin, to the content box of the
	// <svg>.
	To Xform
	// Opacity is that of the elements it is in.
	Opacity float64
	// Inset is how far in from its edges (top, right, bottom, left) what
	// it is in clips it, nil for no clip.
	Inset *[4]float64
	// Clips are the clip paths of the elements it is in.
	Clips []DrawnClip
	// Over: something of the drawing that follows it is over it.
	Over bool
}

// DrawnClip is a clip path applied to an ancestor in the drawing. To maps
// the ancestor's user space to the box's, before zoom. Box and Viewport
// are the ancestor's object bounding box and viewport in that user space.
type DrawnClip struct {
	Ref      string
	To       Xform
	Box      Rect
	Viewport [2]float64
}

// drawnStyle is the style of the box of an element of a drawing, whose
// computed style is st.
func drawnStyle(st *Style, d *Drawn) *Style {
	s := *st
	s.twins = nil
	s.Display = DisplayBlock
	s.Position, s.Float = PositionStatic, FloatNone
	s.ZIndex, s.ZAuto, s.FixedCB = 0, true, true
	s.Margin = [4]Length{}
	s.Opacity *= d.Opacity
	s.DrawnClips = d.Clips
	corner := Length{ZeroPct: true}
	s.Transform = &Transform{A: d.To.A, B: d.To.B, C: d.To.C, D: d.To.D, E: d.To.E, F: d.To.F, Origin: [2]Length{corner, corner}}
	if d.Inset != nil && s.ClipKind == ClipNone && s.ClipShape == nil {
		s.ClipKind = ClipInset
		for i, v := range d.Inset {
			s.ClipBox[i] = Px(v)
		}
	}
	return &s
}

// fillDrawn adds the boxes of the elements that the drawing n shows.
func (bd *builder) fillDrawn(b *Box, n *html.Node) {
	d, ok := bd.s.(Drawer)
	if !ok || n == nil || n.Namespace != "svg" || b.Style.ContentImage != "" {
		return
	}
	kidsOK := bd.kidsReusable(b)
	for _, c := range d.Drawn(n) {
		cs := bd.s.Style(c)
		if cs == nil || cs.Display == DisplayNone {
			continue
		}
		if old := bd.reuse(c, cs, b, kidsOK); old != nil {
			b.add(old)
			continue
		}
		cb := bd.newBox(c, cs, b)
		bd.setSkip(cb, c)
		b.add(cb)
		bd.fill(cb, c, cs)
	}
}

// drawnBox makes b the box of an element of a drawing with the computed
// style st. It is placed as in the previous layout until it is laid out.
func (bd *builder) drawnBox(b *Box, st *Style) {
	b.kind, b.fsSrc, b.styleMod = kBlock, st, modDrawn
	if old := bd.oldBox(b.Node); bd.prev != nil && old != nil && old.styleMod == modDrawn && old.fsSrc == st {
		b.Style = old.Style
		return
	}
	b.Style = drawnStyle(st, &Drawn{To: Identity, Opacity: 1})
}

// layoutDrawn lays out what the drawing b shows in boxes, b's own size being
// known.
func (lc *lctx) layoutDrawn(b *Box) {
	if len(b.Children) == 0 || b.hasParts() || lc.drawer == nil {
		return
	}
	at := lc.drawer.Place(b.Node, b.W-b.bpH(), b.H-b.bpV())
	for _, ch := range b.Children {
		var d Drawn // (nowhere)
		for i := range at {
			if at[i].Node == ch.Node {
				d = at[i]
				break
			}
		}
		if st := drawnStyle(ch.fsSrc, &d); st.Opacity != ch.Style.Opacity || !st.sameTransform(ch.Style) ||
			st.ClipKind != ch.Style.ClipKind || st.ClipBox != ch.Style.ClipBox || !slices.Equal(st.DrawnClips, ch.Style.DrawnClips) {
			ch.Style = st
		}
		ch.col = 0
		if d.Over {
			ch.col = 1
		}
		lc.layout(ch, cons{cbW: d.W, cbH: d.H, w: d.W, h: d.H}, nil, 0, 0)
		ch.x, ch.y = b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	}
}

// Over returns the elements of the drawing b that something of it is painted
// over: b's image is painted in parts between them (DisplayItem.Frag).
func (b *Box) Over() []*html.Node {
	if b.kind != kReplaced {
		return nil
	}
	var out []*html.Node
	for _, ch := range b.Children {
		if ch.col > 0 {
			out = append(out, ch.Node)
		}
	}
	return out
}

// replaced emits the content of a replaced element, with the boxes of an
// <svg> between the parts of its drawing.
func (pb *plBuilder) replaced(b *Box) {
	pb.emit(ItemReplaced, b, 0)
	part := 0
	for _, ch := range b.Children {
		pb.stackingContext(ch)
		if ch.col > 0 {
			part++
			pb.emit(ItemReplaced, b, part)
		}
	}
}
