package layout

// BorderImageRepeat is how border-image fills an edge or the middle.
type BorderImageRepeat uint8

const (
	BorderImageStretch BorderImageRepeat = iota
	BorderImageTile
	BorderImageRound
	BorderImageSpace
)

// BorderImage is border-image: an image cut in nine parts, painted in the
// place of a box's border.
type BorderImage struct {
	Image BackgroundLayer // its URL, Density and Gradient
	// Slice are where the image is cut, from each side: CSS px of the
	// image, or percentages of it.
	Slice [4]Length
	Fill  bool // the middle is painted too
	// WidthTimes are the widths of the parts in the box in border widths;
	// where it is negative, Width is the width (auto: the slice's).
	WidthTimes [4]float64
	Width      [4]Length
	// OutsetTimes, in border widths, and Outset, in CSS px, are how far
	// the image reaches out of the border box.
	OutsetTimes, Outset [4]float64
	RepeatX, RepeatY    BorderImageRepeat
}

// Outsets returns how far the image reaches out of the border box of a
// box with these border widths.
func (b *BorderImage) Outsets(border [4]float64) [4]float64 {
	var o [4]float64
	for i := range o {
		o[i] = b.Outset[i] + b.OutsetTimes[i]*border[i]
	}
	return o
}
