package layout

import "github.com/adrianliechti/scout/html"

// Scroll anchoring (css-scroll-anchoring-1): when something above what a
// scroller shows changes its size, the scroller moves with its content,
// so that the user goes on seeing the same.

// ScrollAnchors finds the box to keep in place in view, the part of its
// content a scroller shows (scroller nil: the viewport, and view in
// document coordinates): the first in the tree that is all in view, or
// the innermost first that is partly, as Chrome chooses it. ok excludes
// boxes, of nodes that are gone. A box chosen before (last) comes first as
// long as it is in view. After it come those (n boxes in all) that
// take its place if the next layout has no box for it.
func (t *Tree) ScrollAnchors(scroller *Box, view Rect, last *Box, n int, ok func(*html.Node) bool) []*Box {
	root := scroller
	if root == nil {
		root = t.Root
	}
	if root == nil || root.Style.NoScrollAnchor {
		return nil
	}
	t.UpdateScrollSizes()
	var found []*Box
	var walk func(b *Box, xf Xform)
	walk = func(b *Box, xf Xform) {
		if b.Style.NoScrollAnchor && b.kind != kText {
			return
		}
		if b.transformed() {
			xf = xf.Then(b.ownXform())
		}
		partly := false
		if b != root && (!b.IsInline() || b.kind == kText) && !b.anonymous && b.Pseudo == "" {
			if b.Style.Position == PositionSticky && b.kind != kText || b.fixed && !root.fixed || scroller != nil && escapesScroller(b) {
				return
			}
			r := xf.Rect(b.anchorRect())
			if !overlap(r, view) || b.Node == nil || !ok(b.Node) {
				return
			}
			partly = true
			if r.X >= view.X && r.Right() <= view.Right() && r.Y >= view.Y && r.Bottom() <= view.Bottom() {
				found = append(found, b)
				return
			}
		}
		for _, ch := range b.Children {
			if walk(ch, xf); len(found) >= n {
				return
			}
		}
		if partly {
			found = append(found, b)
		}
	}
	if last != nil && last != root {
		for p := last; p != nil; p = p.Parent {
			if p.kind != kText && p.Style.NoScrollAnchor {
				last = nil
				break
			}
		}
		if last != nil && ok(last.Node) && overlap(last.Xform().Rect(last.anchorRect()), view) {
			found = append(found, last)
		}
	}
	xf := root.Xform()
	if root.transformed() { // (walk adds it)
		xf = Identity
		if root.Parent != nil {
			xf = root.Parent.Xform()
		}
	}
	walk(root, xf)
	return found
}

func overlap(r, o Rect) bool {
	return r.W > 0 && r.H > 0 && r.X < o.Right() && r.Right() > o.X && r.Y < o.Bottom() && r.Bottom() > o.Y
}

// anchorRect is the area a box covers for scroll anchoring: with what
// overflows it.
func (b *Box) anchorRect() Rect {
	r := b.bounds()
	if !b.IsInline() && !b.Style.clips() {
		pb := b.PaddingBox()
		r = r.Union(Rect{pb.X, pb.Y, b.ScrollW, b.ScrollH})
	}
	return r
}

// AnchorTop returns where a box starts in the document, for scroll
// anchoring.
func (b *Box) AnchorTop() float64 { return b.Xform().Rect(b.anchorRect()).Y }

// MovesAnchor reports whether a change of a box's style from s to o may
// move it, or what is in it, by itself: scroll anchoring does not make up
// for that.
func (s *Style) MovesAnchor(o *Style) bool {
	return s != o && (s.Position != o.Position || s.Inset != o.Inset || s.Margin != o.Margin || s.Padding != o.Padding ||
		s.Width != o.Width || s.Height != o.Height || s.MinWidth != o.MinWidth || s.MinHeight != o.MinHeight ||
		s.MaxWidth != o.MaxWidth || s.MaxHeight != o.MaxHeight || !s.sameTransform(o))
}
