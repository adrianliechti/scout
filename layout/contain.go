package layout

import (
	"math"

	"github.com/adrianliechti/scout/html"
)

// Size containment and content-visibility (css-contain-2). A box with size
// containment on an axis is sized there as if it were empty, its content
// size being its contain-intrinsic-size (or, for auto, the last size its
// content gave it, which the Styler remembers). content-visibility: hidden
// skips the box's contents, as auto does when they are not relevant to the
// user (the browser decides that from where the box is, as Chrome does,
// and tells it through ContentVisibilityStyler): skipped contents are laid
// out, so that their geometry can be read, but neither painted nor hit,
// and the box has size containment then.

// ContentVisibilityStyler lets a Styler supply the state of an element
// with content-visibility: auto, which depends on the layout before:
// whether its contents are skipped, and its last remembered content
// size on each axis (contain-intrinsic-size: auto).
type ContentVisibilityStyler interface {
	ContentVisibility(n *html.Node) (skipped bool, remembered [2]float64, has [2]bool)
}

// setSkip records how content-visibility treats the box of element n.
func (bd *builder) setSkip(b *Box, n *html.Node) {
	b.skip, b.rem, b.hasRem = false, [2]float64{}, [2]bool{}
	st := b.Style
	if st.ContentVisibility == CVVisible && !st.IntrinsicW.Auto && !st.IntrinsicH.Auto || b.Pseudo != "" || !b.CanContainSize() {
		return
	}
	var skipped bool
	if cs, ok := bd.s.(ContentVisibilityStyler); ok {
		skipped, b.rem, b.hasRem = cs.ContentVisibility(n)
	}
	switch st.ContentVisibility {
	case CVHidden:
		b.skip = true
	case CVAuto:
		b.skip = skipped
	}
}

// CanContainSize reports whether size containment applies to b: not to
// inline boxes, tables and the parts of tables (css-contain-2 §3.2).
func (b *Box) CanContainSize() bool {
	switch b.kind {
	case kInline, kText, kBreak, kTable, kRowGroup, kRow, kCell, kColumn:
		return false
	}
	return true
}

// Skipped reports whether content-visibility skips b's contents.
func (b *Box) Skipped() bool { return b.skip }

// skipsContents reports whether content-visibility skips b's contents.
func (b *Box) skipsContents() bool { return b.skip }

// containedSize returns the content size a box with size containment on
// an axis (0: width, 1: height) takes: its contain-intrinsic-size, its
// last remembered size for auto, 0 for none; ok is false when its size
// is not contained on that axis.
func (b *Box) containedSize(axis int) (float64, bool) {
	st := b.Style
	flag, is := ContainSizeW, st.IntrinsicW
	if axis == 1 {
		flag, is = ContainSizeH, st.IntrinsicH
	}
	if !b.skip && st.Contain&flag == 0 || !b.CanContainSize() {
		return 0, false
	}
	// Only skipped contents use remembered dimensions. Visible
	// containers use their current intrinsic fallback on a contained axis.
	if b.skip && is.Auto {
		// The stored content box uses physical axes. The current style
		// is in the outer writing mode, or the box's own for its contents.
		wm := b.owm
		if b.inner {
			wm = st.WritingMode
		}
		if wm.Vertical() {
			axis = 1 - axis
		}
		if b.hasRem[axis] {
			return b.rem[axis], true
		}
	}
	if is.None {
		return 0, true
	}
	return math.Max(0, is.Px), true
}
