package markdown

import (
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Tables either hold data, rendered as Markdown tables, or lay out the page
// (Hacker News is tables in tables), rendered as rows of text.

// dataTable reports whether a table holds data. It makes the checks of
// Firefox's and Chrome's accessibility code (which Readability borrows
// too), with the layout's borders and row colors, and one of its own:
// without other signs, a table whose rows don't line up (cells spanning
// columns, rows of different lengths) lays out content.
func (w *writer) dataTable(t *html.Node) bool {
	switch strings.ToLower(strings.TrimSpace(attr(t, "role"))) {
	case "presentation", "none":
		return false
	case "table", "grid", "treegrid":
		return true
	}
	if attr(t, "datatable") == "0" {
		return false
	}
	if strings.TrimSpace(attr(t, "summary")) != "" {
		return true
	}
	var rows [][]*html.Node
	var rowEls []*html.Node
	semantic, nested := false, false
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			switch strings.ToLower(ch.Data) {
			case "caption":
				if strings.TrimSpace(textContent(ch)) != "" {
					semantic = true
				}
			case "thead", "tfoot", "col", "colgroup":
				semantic = true
				walk(ch)
			case "tbody":
				walk(ch)
			case "tr":
				var cells []*html.Node
				for td := ch.FirstChild; td != nil; td = td.NextSibling {
					if !isCell(td) {
						continue
					}
					cells = append(cells, td)
					if strings.EqualFold(td.Data, "th") || hasAttr(td, "scope") || hasAttr(td, "headers") || hasAttr(td, "abbr") || hasAttr(td, "axis") {
						semantic = true
					}
					if hasElementChild(td, "table") {
						nested = true
					}
				}
				if len(cells) > 0 {
					rows = append(rows, cells)
					rowEls = append(rowEls, ch)
				}
			}
		}
	}
	walk(t)
	switch {
	case semantic:
		return true
	case nested:
		return false
	}
	cols, even := 0, true
	for _, r := range rows {
		n := 0
		for _, td := range r {
			span := max(1, atoi(attr(td, "colspan")))
			if span > 1 || atoi(attr(td, "rowspan")) > 1 {
				even = false
			}
			n += span
		}
		if cols != 0 && n != cols {
			even = false
		}
		cols = max(cols, n)
	}
	if len(rows) <= 1 || cols <= 1 {
		return false
	}
	if w.f != nil && (w.bordered(rows) || w.striped(rowEls, rows)) {
		return true
	}
	if !even {
		return false
	}
	return cols >= 5 || len(rows) >= 20 || cols*len(rows) > 10
}

func isCell(n *html.Node) bool {
	return n.Type == html.ElementNode && (strings.EqualFold(n.Data, "td") || strings.EqualFold(n.Data, "th"))
}

// bordered reports whether most cells have visible borders.
func (w *writer) bordered(rows [][]*html.Node) bool {
	cells, withBorder := 0, 0
	for _, r := range rows {
		for _, td := range r {
			cells++
			b := w.f.t.Box(td)
			if b == nil {
				continue
			}
			for side, width := range b.Style.Border {
				if width >= 0.5 && b.Style.BorderCol[side].A > 0 {
					withBorder++
					break
				}
			}
		}
	}
	return cells > 0 && withBorder*2 > cells
}

// striped reports whether the rows' backgrounds alternate.
func (w *writer) striped(rowEls []*html.Node, rows [][]*html.Node) bool {
	if len(rowEls) < 4 {
		return false
	}
	bg := make([]uint32, len(rowEls))
	for i, tr := range rowEls {
		bg[i] = w.background(tr)
		if bg[i] == 0 && len(rows[i]) > 0 {
			bg[i] = w.background(rows[i][0])
		}
	}
	alternating := 0
	for i := 0; i+2 < len(bg); i++ {
		if bg[i] != bg[i+1] && bg[i] == bg[i+2] {
			alternating++
		}
	}
	return alternating*4 >= (len(bg)-2)*3
}

// background returns an element's background color as RGBA (0: none).
func (w *writer) background(n *html.Node) uint32 {
	b := w.f.t.Box(n)
	if b == nil {
		return 0
	}
	c := b.Style.BgColor
	if c.A == 0 {
		return 0
	}
	return uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | uint32(c.A)
}

// layoutTable renders a table that lays out the page as its content: a
// line for each row, its cells side by side.
func (w *writer) layoutTable(t *html.Node) {
	w.newlines(1)
	var rows func(x *html.Node)
	rows = func(x *html.Node) {
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode || !w.visible(ch) || attr(ch, "aria-hidden") == "true" {
				continue
			}
			switch strings.ToLower(ch.Data) {
			case "thead", "tbody", "tfoot":
				rows(ch)
			case "colgroup", "col":
			case "caption":
				w.newlines(1)
				w.children(ch)
				w.newlines(1)
			case "tr":
				w.newlines(1)
				for td := ch.FirstChild; td != nil; td = td.NextSibling {
					if !isCell(td) || !w.visible(td) || attr(td, "aria-hidden") == "true" {
						continue
					}
					w.text(" ")
					w.children(td)
					w.text(" ")
				}
				w.newlines(1)
			default:
				w.node(ch)
			}
		}
	}
	rows(t)
	w.newlines(1)
}

// table renders a table of data as a Markdown table.
func (w *writer) table(n *html.Node) {
	var rows [][]string
	var header = -1
	var walk func(x *html.Node, inHead bool)
	walk = func(x *html.Node, inHead bool) {
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode || !w.visible(ch) {
				continue
			}
			switch strings.ToLower(ch.Data) {
			case "thead":
				walk(ch, true)
			case "tbody", "tfoot":
				walk(ch, false)
			case "caption":
				sub := w.sub()
				sub.o.Images = false
				sub.children(ch)
				w.newlines(2)
				w.raw(strings.Join(strings.Fields(sub.sb.String()), " "))
				w.newlines(1)
			case "tr":
				var cells []string
				allTH, empty := true, true
				for td := ch.FirstChild; td != nil; td = td.NextSibling {
					if !isCell(td) {
						continue
					}
					if !strings.EqualFold(td.Data, "th") {
						allTH = false
					}
					sub := w.sub()
					sub.inCell = true
					sub.children(td)
					cell := strings.Join(strings.Fields(sub.sb.String()), " ")
					if cell != "" {
						empty = false
					}
					cells = append(cells, strings.ReplaceAll(cell, "|", "\\|"))
					if span := attr(td, "colspan"); span != "" {
						for k := 1; k < atoi(span) && k < 50; k++ {
							cells = append(cells, "")
						}
					}
				}
				if len(cells) == 0 || empty && !inHead {
					continue
				}
				if header < 0 && (inHead || (allTH && len(rows) == 0)) {
					header = len(rows)
				}
				rows = append(rows, cells)
			}
		}
	}
	walk(n, false)
	if len(rows) == 0 {
		return
	}
	// leave out the columns empty in every row (icons, controls)
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	used := make([]bool, cols)
	for _, r := range rows {
		for i, c := range r {
			if c != "" {
				used[i] = true
			}
		}
	}
	for i, r := range rows {
		var kept []string
		for j := range cols {
			if used[j] {
				c := ""
				if j < len(r) {
					c = r[j]
				}
				kept = append(kept, c)
			}
		}
		rows[i] = kept
	}
	cols = 0
	for _, u := range used {
		if u {
			cols++
		}
	}
	if cols == 0 {
		return
	}
	// A single column reads better as text.
	if cols == 1 {
		w.newlines(2)
		for _, r := range rows {
			if r[0] != "" {
				w.raw(r[0])
				w.newlines(1)
			}
		}
		w.newlines(2)
		return
	}
	if header < 0 {
		header = 0
	}
	w.newlines(2)
	emit := func(r []string) {
		for len(r) < cols {
			r = append(r, "")
		}
		w.raw("| " + strings.Join(r, " | ") + " |")
		w.newlines(1)
	}
	emit(rows[header])
	sep := make([]string, cols)
	for i := range sep {
		sep[i] = "---"
	}
	w.raw("| " + strings.Join(sep, " | ") + " |")
	w.newlines(1)
	for i, r := range rows {
		if i != header {
			emit(r)
		}
	}
	w.newlines(2)
}
