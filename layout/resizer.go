package layout

// The corner of a box that the user drags to resize it (the resize
// property), as Blink's: at the end of its lines, in its padding box.

// resizerSize is as wide as a scroll bar.
const resizerSize = 15

// resizable reports whether the user can resize b.
func (b *Box) resizable() bool {
	return b.Style != nil && b.Style.Resize != ResizeNone && !b.IsInline() && !b.anonymous && b.Pseudo == "" &&
		(b.IsScrollContainer() || isTag(b.Node, "iframe"))
}

// Resizer returns the corner that resizes b, in its layout coordinates, and
// which of its sizes change; ok is false if there is none.
func (b *Box) Resizer() (r Rect, width, height, ok bool) {
	if !b.resizable() {
		return Rect{}, false, false, false
	}
	switch vertical := b.Style.WritingMode.Vertical(); b.Style.Resize {
	case ResizeBoth:
		width, height = true, true
	case ResizeHorizontal:
		width = true
	case ResizeVertical:
		height = true
	case ResizeInline:
		width, height = !vertical, vertical
	case ResizeBlock:
		width, height = vertical, !vertical
	}
	pb := b.PaddingBox()
	r = Rect{X: pb.X, Y: pb.Bottom() - resizerSize, W: resizerSize, H: resizerSize}
	if !b.ResizerAtLeft() {
		r.X = pb.Right() - resizerSize
	}
	return r, width, height, true
}

// ResizerAtLeft reports whether b's Resizer is in its left corner: where
// lines run right to left.
func (b *Box) ResizerAtLeft() bool { return b.Style.RTL && !b.Style.WritingMode.Vertical() }
