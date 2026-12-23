package paint

import (
	"image"
	"image/color"
	"math"
	"strings"

	"github.com/adrianliechti/scout/layout"
)

// partLook draws the native look of a part of an input (layout.InputParts)
// over its background: Chrome's.
func (p *painter) partLook(dst *image.RGBA, b *layout.Box) {
	st := b.Style
	r := p.frect(b, b.ContentBox())
	if r.empty() {
		return
	}
	switch b.Pseudo {
	case layout.SpinButton:
		p.spinButton(dst, r.snap(), st)
	case layout.ClearButton:
		p.clearButton(dst, r, st)
	case layout.PickerIndicator:
		typ, _ := attr(b.Node, "type")
		switch strings.ToLower(strings.TrimSpace(typ)) {
		case "date", "month", "week", "datetime-local":
			p.dateIcon(dst, r, false, st)
		case "time":
			p.dateIcon(dst, r, true, st)
		default:
			p.suggestIcon(dst, b, st)
		}
	}
}

// spinButton draws the arrows of a number: one in each half, that under
// the mouse darker.
func (p *painter) spinButton(dst *image.RGBA, r image.Rectangle, st *layout.Style) {
	face, arrow, hover := gray(0xfc), gray(0x8b), gray(0x63)
	if st.DarkScheme {
		face, arrow, hover = gray(0x2c), gray(0x9f), gray(0xd1)
	}
	w, half := r.Dx(), r.Dy()/2
	r.Max.Y = r.Min.Y + 2*half
	fillRect(dst, r, p.col(face))
	// the triangle fits between margins of a quarter of the longer side
	long := max(w, half)
	size := min(w, half, long-2*((long+3)/4)) + max(1, int(math.Round(p.zs(st))))
	if (w-size)%2 != 0 && size < w && size < half {
		size++
	}
	rows := (size + 1) / 2
	if rows <= 0 {
		return
	}
	state := st.Control.State
	for up := range 2 {
		c := arrow
		if state&(layout.ControlHovered|layout.ControlPressed) != 0 && (state&layout.ControlUp != 0) == (up == 0) {
			c = hover
		}
		for i := range rows {
			in := (rows - 1 - i) // (how much shorter than the longest)
			row := image.Rect(r.Min.X+(w-size)/2+in, 0, r.Min.X+(w-size)/2+size-in, 1)
			y := r.Min.Y + (half-rows)/2 + i
			if up == 1 {
				y = r.Max.Y - 1 - (half-rows)/2 - i
			}
			fillRect(dst, row.Add(image.Pt(0, y)), p.col(c))
		}
	}
}

// clearShades are the colors of the button that clears a search, from its
// top to its bottom, and those when it is pressed.
var clearShades = [2][]color.NRGBA{
	{{0x3f, 0x79, 0xbc, 255}, {0x3f, 0x71, 0xb6, 255}, {0x3c, 0x66, 0xab, 255}, {0x37, 0x5c, 0x9c, 255}, {0x30, 0x52, 0x8c, 255}, {0x28, 0x48, 0x7c, 255}, {0x22, 0x40, 0x70, 255}},
	{{0x33, 0x61, 0x9b, 255}, {0x33, 0x5a, 0x95, 255}, {0x30, 0x52, 0x8b, 255}, {0x2c, 0x4a, 0x7e, 255}, {0x26, 0x42, 0x70, 255}, {0x20, 0x3a, 0x63, 255}, {0x1c, 0x34, 0x59, 255}},
}

// clearButton draws the cross that clears a search.
func (p *painter) clearButton(dst *image.RGBA, r frect, st *layout.Style) {
	size := math.Min(r.w(), r.h())
	x, y, k := r.x0+(r.w()-size)/2, r.y0+(r.h()-size)/2, size/36
	var pa path
	for i, v := range [...][2]float64{{6.5, .5}, {18, 12}, {29.5, .5}, {35.5, 6.5}, {24, 18}, {35.5, 29.5}, {29.5, 35.5}, {18, 24}, {6.5, 35.5}, {.5, 29.5}, {12, 18}, {.5, 6.5}} {
		if i == 0 {
			pa.moveTo(x+v[0]*k, y+v[1]*k)
		} else {
			pa.lineTo(x+v[0]*k, y+v[1]*k)
		}
	}
	pa.close()
	if st.DarkScheme {
		p.fillPath(dst, &pa, p.col(white))
		return
	}
	shades := clearShades[0]
	if st.Control.State&layout.ControlPressed != 0 {
		shades = clearShades[1]
	}
	// a gradient: row by row
	y0, y1 := int(math.Floor(y)), int(math.Ceil(y+size))
	for row := y0; row < y1; row++ {
		clip := dst.SubImage(image.Rect(int(math.Floor(x)), row, int(math.Ceil(x+size)), row+1)).(*image.RGBA)
		if clip.Rect.Empty() {
			continue
		}
		at := math.Max(0, math.Min(1, (float64(row)+0.5-y)/size)) * float64(len(shades)-1)
		i := min(int(at), len(shades)-2)
		a, b, f := shades[i], shades[i+1], at-float64(i)
		mix := func(a, b uint8) uint8 { return uint8(math.Round(float64(a) + (float64(b)-float64(a))*f)) }
		p.fillPath(clip, &pa, p.col(color.NRGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 255}))
	}
}

// suggestIcon draws the triangle at the end of an input with suggestions,
// the marker of an open disclosure.
func (p *painter) suggestIcon(dst *image.RGBA, b *layout.Box, st *layout.Style) {
	r := p.frect(b, b.PartMarker())
	p.disclosure(dst, r, &layout.Marker{Bullet: '▾', Style: st}, p.col(st.Color))
}
