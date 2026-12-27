package paint

import (
	"image"
	"image/color"
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Find is how a document shows what the user searches it for: the matches
// as they are, in an outline, the current one marked in yellow, and all else
// dimmed.
type Find struct {
	// Marks has the matches in text nodes.
	Marks map[*html.Node][]FindMark
	// Frames has the frame elements whose documents show their own matches:
	// what they show is dimmed already.
	Frames map[*html.Node]bool
}

// FindMark is a match, or a part of one, in a text fragment
// (layout.TextSpan).
type FindMark struct {
	layout.TextSpan
	Current bool
	// Before and After: the match goes on there, in another fragment.
	Before, After bool
}

const (
	findPad     = 2   // around a match (CSS px)
	findRadius  = 3   // of its corners
	findOutline = 1   // around that
	findDim     = 0.6 // what is left of the light
)

var (
	findCurrent = color.NRGBA{255, 247, 72, 255}
	findInk     = color.NRGBA{0, 0, 0, 255}
)

// dimmed are the levels of a color component where the page is dimmed.
var dimmed = func() (out [256]uint8) {
	for i := range out {
		out[i] = uint8(float64(i)*findDim + 0.5)
	}
	return out
}()

// DimColor returns what c looks like where h dims the page.
func (h *Highlight) DimColor(c color.NRGBA) color.NRGBA {
	if !h.Dims() {
		return c
	}
	return color.NRGBA{dimmed[c.R], dimmed[c.G], dimmed[c.B], c.A}
}

// Dims reports whether h dims the page around what it marks.
func (h *Highlight) Dims() bool { return h != nil && h.Find != nil }

// MarksIn returns the matches in a text node's fragment.
func (h *Highlight) MarksIn(n *html.Node, frag int) []FindMark {
	if !h.Dims() {
		return nil
	}
	marks := h.Find.Marks[n]
	i, _ := slices.BinarySearchFunc(marks, frag, func(m FindMark, frag int) int { return m.Frag - frag })
	j := i
	for j < len(marks) && marks[j].Frag == frag {
		j++
	}
	return marks[i:j]
}

// shape returns the area of a mark in a fragment at (x, y), with a margin
// where the match ends, and its corners' radii in CSS px.
func (m *FindMark) shape(x, y float64, vertical bool) (layout.Rect, radii) {
	r := relRect(m.Rect).at(x, y)
	r.X, r.Y, r.W, r.H = r.X-findPad, r.Y-findPad, r.W+2*findPad, r.H+2*findPad
	rad := radii{}
	for i := range rad {
		rad[i] = [2]float64{findRadius, findRadius}
	}
	if m.Before {
		if vertical {
			r.Y, r.H = r.Y+findPad, r.H-findPad
			rad[0], rad[1] = [2]float64{}, [2]float64{}
		} else {
			r.X, r.W = r.X+findPad, r.W-findPad
			rad[0], rad[3] = [2]float64{}, [2]float64{}
		}
	}
	if m.After {
		if vertical {
			r.H -= findPad
			rad[2], rad[3] = [2]float64{}, [2]float64{}
		} else {
			r.W -= findPad
			rad[1], rad[2] = [2]float64{}, [2]float64{}
		}
	}
	return r, rad
}

func (r radii) scaled(s float64) radii {
	for i := range r {
		r[i][0] *= s
		r[i][1] *= s
	}
	return r
}

func pixels(r image.Rectangle) frect {
	return frect{float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)}
}

// currentMark paints the current match over a fragment's text.
func (p *painter) currentMark(dst *image.RGBA, b *layout.Box, fr *layout.Frag, m *FindMark) {
	r, rad := m.shape(fr.X, fr.Y, fr.Vertical)
	all := p.boxRect(b, r)
	p.fillRounded(dst, pixels(all), rad.scaled(p.s), p.col(findCurrent))
	part := func(r image.Rectangle, c *color.NRGBA) {
		if r = r.Intersect(all).Intersect(dst.Rect); !r.Empty() {
			p.text(dst.SubImage(r).(*image.RGBA), b, fr, c)
		}
	}
	// the letters next to it reach into its margin
	in := p.boxRect(b, relRect(m.Rect).at(fr.X, fr.Y))
	before, after := all, all
	if fr.Vertical {
		before.Max.Y, after.Min.Y = in.Min.Y, in.Max.Y
		in.Min.X, in.Max.X = all.Min.X, all.Max.X
	} else {
		before.Max.X, after.Min.X = in.Min.X, in.Max.X
		in.Min.Y, in.Max.Y = all.Min.Y, all.Max.Y
	}
	part(before, nil)
	part(in, &findInk)
	part(after, nil)
}

// dimming is what a painter that dims its picture knows of it.
type dimming struct {
	items []layout.DisplayItem // all that it paints
	// done has the areas of the frames painted: what they show is dimmed
	// already, and so was what is under them (dimUnder)
	done []image.Rectangle
}

// dimUnder dims what is painted where a frame that dims its own document is
// about to: that may show through.
func (p *painter) dimUnder(it *layout.DisplayItem) {
	b := it.Box
	if p.dimming == nil || it.Kind != layout.ItemReplaced || b.Pseudo != "" || !p.opt.Highlight.Find.Frames[b.Node] {
		return
	}
	area := p.placed(it, b.ContentBox(), 0)
	before := p.dimming.items
	for i := range before {
		if &before[i] == it {
			before = before[:i]
			break
		}
	}
	// (a group paints into a layer of its own, over the picture)
	dsts := []*image.RGBA{p.dst}
	for _, f := range p.stack {
		if f.fx != nil {
			dsts = append(dsts, f.fx.dst)
		}
	}
	for _, dst := range dsts {
		if r := area.Intersect(dst.Rect).Intersect(p.dst.Rect); !r.Empty() {
			p.dim(dst.SubImage(r).(*image.RGBA), before)
		}
	}
	p.dimming.done = append(p.dimming.done, area.Intersect(p.dst.Rect))
}

// placed returns where a rectangle of an item's box shows, grown by so many
// pixels.
func (p *painter) placed(it *layout.DisplayItem, r layout.Rect, grow int) image.Rectangle {
	if !it.Xform.IsIdentity() {
		r = it.Xform.Rect(r)
	}
	d := p.boxRect(it.Box, r).Inset(-grow)
	if it.Clipped {
		d = d.Intersect(p.boxRect(it.Box, it.Clip))
	}
	return d
}

// dim darkens a picture of items, but for the matches in them and what is
// dimmed already.
func (p *painter) dim(dst *image.RGBA, items []layout.DisplayItem) {
	area := dst.Rect
	var shown, ringed *image.Alpha // the matches, and with their outlines
	defer func() { giveMask(shown); giveMask(ringed) }()
	cover := func(m **image.Alpha, r image.Rectangle, rad radii) {
		in := r.Intersect(area)
		if in.Empty() {
			return
		}
		if *m == nil {
			*m = takeMask(area)
		}
		shape := p.roundedMask(in, pixels(r), rad)
		for y := in.Min.Y; y < in.Max.Y; y++ {
			to, from := (*m).Pix[(*m).PixOffset(in.Min.X, y):], shape.Pix[shape.PixOffset(in.Min.X, y):]
			for x := range in.Dx() {
				to[x] = max(to[x], from[x])
			}
		}
	}
	line := max(1, SnapPixel(findOutline*p.s))
	for i := range items {
		it := &items[i]
		b := it.Box
		if it.Kind != layout.ItemText || b.Node == nil || b.Style.Visibility != layout.Visible || it.Frag >= len(b.Frags) {
			continue
		}
		marks := p.opt.Highlight.MarksIn(b.Node, it.Frag)
		for k := range marks {
			fr := &b.Frags[it.Frag]
			r, rad := marks[k].shape(fr.X, fr.Y, fr.Vertical)
			rad = rad.scaled(p.s)
			cover(&shown, p.placed(it, r, 0), rad)
			if !marks[k].Current {
				cover(&ringed, p.placed(it, r, line), rad)
			}
		}
	}
	for _, r := range p.dimming.done {
		cover(&shown, r, radii{})
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		row := dst.Pix[dst.PixOffset(area.Min.X, y):][:4*area.Dx()]
		if shown == nil && ringed == nil {
			for i := 0; i < len(row); i += 4 {
				row[i], row[i+1], row[i+2] = dimmed[row[i]], dimmed[row[i+1]], dimmed[row[i+2]]
			}
			continue
		}
		for x := range area.Dx() {
			var in, ring uint32
			if shown != nil {
				in = uint32(shown.Pix[(y-area.Min.Y)*shown.Stride+x])
			}
			if ringed != nil {
				ring = max(uint32(ringed.Pix[(y-area.Min.Y)*ringed.Stride+x]), in) - in
			}
			px := row[4*x:][:4]
			for k := range 3 {
				v := (uint32(dimmed[px[k]])*(255-in) + uint32(px[k])*in + 127) / 255
				px[k] = uint8((v*(255-ring) + 255*ring + 127) / 255)
			}
			px[3] = uint8((uint32(px[3])*(255-ring) + 255*ring + 127) / 255)
		}
	}
}

// drawMarks paints the current match where a fragment has some of it.
func (p *painter) drawMarks(dst *image.RGBA, b *layout.Box, i int) {
	marks := p.opt.Highlight.MarksIn(b.Node, i)
	for k := range marks {
		if marks[k].Current {
			p.currentMark(dst, b, &b.Frags[i], &marks[k])
		}
	}
}
