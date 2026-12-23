package layout

import "image/color"

// What an <img> shows in place of an image that is not there, as in Chrome:
// its text beside the icon of a broken image. An img with a size and no
// alternative text keeps the size and has a frame; one without a size takes
// that of its text (HTML §15.4.2).

// AltImage says how an <img> shows that its image is missing.
type AltImage uint8

const (
	AltNone  AltImage = iota
	AltEmpty          // shows nothing: the image is decoration, or none was given
	AltText           // its text (Style.ControlText) after the icon
	AltFrame          // the same in a frame of the img's size
	AltSmall          // of the img's size, too small for the frame and the icon
	// AltBlocked: images aren't loaded. The img is as large as its
	// attributes say, or its text.
	AltBlocked
	// AltMissing: it has no source. An empty image, outlined.
	AltMissing
)

// BrokenImage is the ContentImage of the icon of a broken image.
const BrokenImage = "about:broken-image"

const altIcon = 16 // the icon's width and height

// fallsBack reports whether the img is a block container with its text, not
// a replaced element.
func (a AltImage) fallsBack() bool { return a >= AltEmpty && a <= AltSmall }

// AltFallback decides how an img without an image shows it: text is its
// alternative text or title, alt says whether it has the former, and nothing
// whether it had no source.
func (st *Style) AltFallback(text string, alt, nothing bool) {
	w, h := !st.Width.IsAuto(), !st.Height.IsAuto()
	sized := w && h || (w || h) && st.AspectRatio > 0
	switch {
	case sized && (!alt || text == ""):
		st.AltImage = AltFrame
		if z := st.zoom(); small(st.Width, z) || small(st.Height, z) {
			st.AltImage = AltSmall
		}
	case text == "" && (alt || nothing):
		st.AltImage = AltEmpty
	default:
		st.AltImage = AltText
	}
	if st.ControlText = text; st.AltImage != AltFrame && st.AltImage != AltSmall && st.Display == DisplayInline && !st.isOutOfFlow() && st.Float == FloatNone {
		st.Width, st.Height, st.AspectRatio, st.AspectRatioAuto = Length{Kind: LengthAuto}, Length{Kind: LengthAuto}, 0, false
	}
}

// small reports whether a length of an img is less than the icon and the
// frame's border need.
func small(l Length, z float64) bool { return l.Fixed() && !l.HasPct() && l.Px < (altIcon+2)*z }

// fillAlt adds what an img without its image shows.
func (bd *builder) fillAlt(b *Box, st *Style) {
	z := st.zoom()
	cs := anonymousStyle(st, kBlock)
	c := &Box{Style: cs, kind: kBlock, anonymous: true}
	b.bfcRoot = true
	if st.AltImage == AltFrame || st.AltImage == AltSmall {
		c.bfcRoot = true
		cs.OverflowX, cs.OverflowY = OverflowHidden, OverflowHidden
		cs.BoxSizing = BorderBox
		cs.Width, cs.Height = st.Width, st.Height
		if st.AltImage == AltFrame {
			for i := range 4 {
				cs.Border[i], cs.BorderSt[i], cs.BorderCol[i] = z, BorderSolid, color.NRGBA{0xc0, 0xc0, 0xc0, 0xff}
				cs.Padding[i] = Px(z)
			}
		}
	}
	if st.AltImage == AltText || st.AltImage == AltFrame {
		is := anonymousStyle(st, kBlock)
		is.Display, is.Float = DisplayBlock, FloatLeft
		is.ContentImage = BrokenImage
		is.HasNatural, is.NaturalW, is.NaturalH, is.NaturalRatio = true, altIcon*z, altIcon*z, 1
		c.add(&Box{Style: is, kind: kReplaced, bfcRoot: true, anonymous: true})
	}
	if st.ControlText != "" {
		c.add(&Box{Style: cs, kind: kText, inlineLevel: true, text: &textData{generated: st.ControlText}})
	}
	bd.fixup(c)
	b.add(c)
	bd.fixup(b)
}
