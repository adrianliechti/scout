package paint

import (
	"image"

	"github.com/adrianliechti/scout/layout"
)

// partBackgrounds paints the backgrounds of the column group, column, row
// group and row a cell is in behind it, where it is: between the cells
// the table's shows (CSS 2.1 §17.5.1).
func (p *painter) partBackgrounds(dst *image.RGBA, b *layout.Box, r layout.Rect) {
	for _, part := range b.BehindCell() {
		if part == nil || !hasBackground(part.Style) || part.Style.Visibility != layout.Visible {
			continue
		}
		cell := p.frect(b, r).snap().Intersect(dst.Bounds())
		if cell.Empty() {
			return
		}
		sub := dst.SubImage(cell).(*image.RGBA)
		if st := part.Style; len(st.BgLayers) == 0 {
			fillRect(sub, cell, p.col(st.BgColor)) // (the cell may span more rows and columns)
			continue
		}
		pr := p.frect(part, part.BorderBox()).snap()
		o := frect{float64(pr.Min.X), float64(pr.Min.Y), float64(pr.Max.X), float64(pr.Max.Y)}
		p.background(sub, part, p.bgArea(part, o, radii{}, [4]float64{}, -1))
	}
}

// tableBorders paints the collapsed borders above and in row r of a table.
func (p *painter) tableBorders(dst *image.RGBA, b *layout.Box, r int) {
	b.TableBorders(r, func(t layout.TableBorder) {
		q := p.frect(b, t.Rect).snap()
		if q.Empty() {
			// (at least one device pixel)
			if q.Dx() == 0 {
				q.Max.X++
			}
			if q.Dy() == 0 {
				q.Max.Y++
			}
		}
		if q.Overlaps(dst.Bounds()) {
			p.tableBorder(dst, q, t)
		}
	})
}

// tableBorder paints a collapsed border in r, inset and outset ones as
// ridges and grooves (CSS 2.1 §17.6.3).
func (p *painter) tableBorder(dst *image.RGBA, r image.Rectangle, t layout.TableBorder) {
	along := t.Side == layout.Top
	thick := r.Dx()
	if along {
		thick = r.Dy()
	}
	// strip returns the part [from, to) of r across it
	strip := func(from, to int) image.Rectangle {
		if along {
			return image.Rect(r.Min.X, r.Min.Y+from, r.Max.X, r.Min.Y+to)
		}
		return image.Rect(r.Min.X+from, r.Min.Y, r.Min.X+to, r.Max.Y)
	}
	c := p.col(t.Color)
	switch t.Style {
	case layout.BorderInset, layout.BorderRidge, layout.BorderOutset, layout.BorderGroove:
		first, second := insetShades(t.Color) // dark, light: a groove's
		if t.Style == layout.BorderInset || t.Style == layout.BorderRidge {
			first, second = second, first
		}
		half := (thick + 1) / 2
		fillRect(dst, strip(0, half), p.col(first))
		fillRect(dst, strip(half, thick), p.col(second))
	case layout.BorderDouble:
		if thick < 3 {
			fillRect(dst, r, c)
			return
		}
		third := (thick + 1) / 3
		fillRect(dst, strip(0, third), c)
		fillRect(dst, strip(thick-third, thick), c)
	case layout.BorderDashed, layout.BorderDotted:
		if c.A == 0 {
			return
		}
		o := frect{float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)}
		var pa path
		pa.dashedLine(o, along, t.Style == layout.BorderDotted, dst.Bounds())
		p.fillPath(dst, &pa, c)
	default:
		fillRect(dst, r, c)
	}
}

// columnRules paints the lines between the columns of a multi-column
// container, over its background.
func (p *painter) columnRules(dst *image.RGBA, b *layout.Box) {
	b.ColumnRules(func(r layout.Rect) {
		q := p.frect(b, r).snap()
		if !q.Overlaps(dst.Bounds()) {
			return
		}
		t := layout.TableBorder{Rect: r, Side: layout.Left, Style: b.Style.ColumnRule.Style, Color: b.Style.ColumnRule.Color}
		if b.Style.WritingMode.Vertical() {
			t.Side = layout.Top
		}
		p.tableBorder(dst, q, t)
	})
}
