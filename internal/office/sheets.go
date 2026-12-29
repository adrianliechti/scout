package office

import (
	"encoding/xml"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// A sheet can have more than a billion cells. These are how many a page
// shows of one, and of all sheets.
const (
	maxCells   = 120_000
	maxAll     = 300_000
	maxRows    = 1 << 20
	maxCols    = 1 << 14
	headWidth  = 46.0
	headHeight = 22.0
)

type xcell struct {
	col   int
	style int
	typ   string
	v     string
	rich  *elem
}

type xrow struct {
	n      int // from 1
	height float64
	custom bool
	hidden bool
	style  int
	cells  []xcell
}

type area struct{ c0, r0, c1, r1 int }

func (a area) has(c, r int) bool { return c >= a.c0 && c <= a.c1 && r >= a.r0 && r <= a.r1 }

func cellRef(s string) (col, row int) {
	s = strings.ReplaceAll(s, "$", "")
	i := 0
	for i < len(s) && (s[i]|32) >= 'a' && (s[i]|32) <= 'z' && col < maxCols {
		col = col*26 + int(s[i]|32-'a') + 1
		i++
	}
	row, _ = strconv.Atoi(s[i:])
	return col, row
}

func areaRef(s string) (area, bool) {
	a, b, ok := strings.Cut(s, ":")
	if !ok {
		b = a
	}
	var x area
	x.c0, x.r0 = cellRef(a)
	x.c1, x.r1 = cellRef(b)
	if x.c0 == 0 {
		x.c0, x.c1 = 1, maxCols
	}
	if x.r0 == 0 {
		x.r0, x.r1 = 1, maxRows
	}
	return x, x.c0 > 0 && x.r0 > 0 && x.c1 >= x.c0 && x.r1 >= x.r0
}

func areas(s string) []area {
	var out []area
	for r := range strings.FieldsSeq(s) {
		if a, ok := areaRef(r); ok {
			out = append(out, a)
		}
	}
	return out
}

func colName(n int) string {
	s := ""
	for ; n > 0; n = (n - 1) / 26 {
		s = string(rune('A'+(n-1)%26)) + s
	}
	return s
}

type book struct {
	*Document
	pal       *palette
	strings   []*elem
	formats   map[int]string
	fonts     []*elem
	fills     []*elem
	borders   []*elem
	xfs       []*elem
	dxfs      []*elem
	indexed   []rgba
	looks     map[int]*cellLook
	epoch1904 bool
	digit     float64 // how wide a digit of the default font is
	shown     int     // cells
}

type cellLook struct {
	css     string
	fill    string
	color   string
	border  [4]string // left, right, top, bottom
	format  string
	align   string
	wrap    bool
	indent  float64
	turn    int
	valign  string
	size    float64
	shrinks bool
}

type tab struct {
	name, part string
}

func (d *Document) openSheets(main string) error {
	x := d.pack.xml(main)
	if x == nil {
		return d.pack.fail()
	}
	b := &book{Document: d, formats: map[int]string{}, looks: map[int]*cellLook{}, epoch1904: x.child("workbookPr").flag("date1904")}
	d.theme = d.pack.theme(d.pack.related(main, "theme"))
	b.pal = &palette{theme: d.theme}
	if s := d.pack.xml(d.pack.related(main, "sharedStrings")); s != nil {
		b.strings = s.list("si")
	}
	b.readStyles(d.pack.xml(d.pack.related(main, "styles")))
	rels := d.pack.relations(main)
	var tabs []tab
	for _, s := range x.child("sheets").list("sheet") {
		r, ok := rels[s.attr("r:id")]
		if st := s.attr("state"); !ok || st == "hidden" || st == "veryHidden" || len(tabs) >= 500 {
			continue
		}
		tabs = append(tabs, tab{s.attr("name"), r.target})
		d.Pages = append(d.Pages, Page{Name: clean(s.attr("name"))})
	}
	names := map[string]int{}
	for i, t := range tabs {
		names[strings.ToLower(t.name)] = i + 1
	}
	d.jump = func(ref string) string {
		name, _, _ := strings.Cut(ref, "!")
		if n := names[strings.ToLower(strings.Trim(name, "'"))]; n > 0 {
			return "#page=" + strconv.Itoa(n)
		}
		return ""
	}
	d.load = func(i int) []*html.Node { return b.sheet(tabs[i]) }
	return nil
}

var indexedColors = strings.Fields("000000 ffffff ff0000 00ff00 0000ff ffff00 ff00ff 00ffff 000000 ffffff ff0000 00ff00 0000ff ffff00 ff00ff 00ffff 800000 008000 000080 808000 800080 008080 c0c0c0 808080 9999ff 993366 ffffcc ccffff 660066 ff8080 0066cc ccccff 000080 ff00ff ffff00 00ffff 800080 800000 008080 0000ff 00ccff ccffff ccffcc ffff99 99ccff ff99cc cc99ff ffcc99 3366ff 33cccc 99cc00 ffcc00 ff9900 ff6600 666699 969696 003366 339966 003300 333300 993300 993366 333399 333333")

func (b *book) readStyles(s *elem) {
	for _, c := range indexedColors {
		v, _ := hexColor(c)
		b.indexed = append(b.indexed, v)
	}
	for i, c := range s.at("colors/indexedColors").list("rgbColor") {
		if v, ok := hexColor(c.attr("rgb")); ok && i < len(b.indexed) {
			b.indexed[i] = v
		}
	}
	for _, e := range s.child("numFmts").children() {
		b.formats[int(e.num("numFmtId", 0))] = e.attr("formatCode")
	}
	b.fonts, b.fills, b.borders = s.child("fonts").children(), s.child("fills").children(), s.child("borders").children()
	b.xfs, b.dxfs = s.child("cellXfs").children(), s.child("dxfs").children()
	size := 11.0
	if len(b.fonts) > 0 {
		size = b.fonts[0].child("sz").num("val", 11)
	}
	b.digit = max(5, math.Round(size*96/72*0.507))
}

// color resolves a color of a style: a theme's, an indexed or a plain one.
func (b *book) color(e *elem) (rgba, bool) {
	if e == nil {
		return rgba{}, false
	}
	var c rgba
	ok := false
	if v, has := e.get("theme"); has {
		names := []string{"lt1", "dk1", "lt2", "dk2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink"}
		if i := int(number(v, -1)); i >= 0 && i < len(names) {
			c, ok = b.pal.scheme(names[i])
		}
	} else if v, has := e.get("rgb"); has {
		c, ok = hexColor(v)
	} else if v, has := e.get("indexed"); has {
		switch i := int(number(v, -1)); {
		case i >= 0 && i < len(b.indexed):
			c, ok = b.indexed[i], true
		case i == 64:
			c, ok = rgba{a: 1}, true
		case i == 65:
			c, ok = rgba{1, 1, 1, 1}, true
		}
	}
	if t := e.num("tint", 0); ok && t != 0 {
		h, s, l := c.hsl()
		if t < 0 {
			l *= 1 + t
		} else {
			l = l*(1-t) + t
		}
		c = fromHSL(h, s, l, c.a)
	}
	return c, ok
}

func (b *book) font(e *elem, l *cellLook) string {
	css := ""
	if s := e.child("sz"); s != nil {
		css += "font-size:" + px(pt(s.num("val", 11))) + ";"
		if l != nil {
			l.size = pt(s.num("val", 11))
		}
	}
	name := e.child("name")
	if name == nil {
		name = e.child("rFont")
	}
	if name != nil {
		css += "font-family:" + family(name.val()) + ";"
	}
	if k := e.child("b"); k != nil {
		css += map[bool]string{true: "font-weight:700;", false: "font-weight:400;"}[k.on()]
	}
	if k := e.child("i"); k != nil {
		css += map[bool]string{true: "font-style:italic;", false: "font-style:normal;"}[k.on()]
	}
	deco := ""
	if u := e.child("u"); u != nil && u.val() != "none" {
		deco = "underline"
		if strings.HasPrefix(u.val(), "double") {
			deco += " double"
		}
	}
	if e.child("strike").on() {
		deco = strings.TrimSpace("line-through " + deco)
	}
	if deco != "" {
		css += "text-decoration:" + deco + ";"
	}
	switch e.child("vertAlign").val() {
	case "superscript":
		css += "vertical-align:super;font-size:.7em;"
	case "subscript":
		css += "vertical-align:sub;font-size:.7em;"
	}
	if c, ok := b.color(e.child("color")); ok {
		if l != nil {
			l.color = c.css()
		} else {
			css += "color:" + c.css() + ";"
		}
	}
	return css
}

func (b *book) fillOf(e *elem, dxf bool) string {
	if g := e.child("gradientFill"); g != nil {
		var stops []string
		for _, s := range g.list("stop") {
			if c, ok := b.color(s.child("color")); ok {
				stops = append(stops, c.css()+" "+f(100*s.num("position", 0))+"%")
			}
		}
		if len(stops) > 1 {
			return "linear-gradient(" + f(g.num("degree", 0)+90) + "deg," + strings.Join(stops, ",") + ")"
		}
		return ""
	}
	p := e.child("patternFill")
	fg, okF := b.color(p.child("fgColor"))
	bg, okB := b.color(p.child("bgColor"))
	switch t := p.attr("patternType"); {
	case p == nil || t == "none":
		return ""
	case t == "" && !dxf:
		return ""
	case dxf && okB: // (a conditional format's solid color is the background's)
		return bg.css()
	case t == "solid" || t == "":
		if okF {
			return fg.css()
		}
		return ""
	default:
		if !okB {
			bg = rgba{1, 1, 1, 1}
		}
		k := map[string]float64{"darkGray": 0.75, "mediumGray": 0.5, "lightGray": 0.25, "gray125": 0.125, "gray0625": 0.0625}[t]
		if k == 0 {
			k = 0.4
		}
		return mix(bg, fg, k).css()
	}
}

func (b *book) line(e *elem) string {
	s := e.attr("style")
	if s == "" || s == "none" {
		return ""
	}
	c, ok := b.color(e.child("color"))
	if !ok {
		c = rgba{a: 1}
	}
	kind := "1px solid "
	switch s {
	case "medium":
		kind = "2px solid "
	case "thick":
		kind = "3px solid "
	case "double":
		kind = "3px double "
	case "dotted", "hair":
		kind = "1px dotted "
	case "dashed", "dashDot", "dashDotDot":
		kind = "1px dashed "
	case "mediumDashed", "mediumDashDot", "mediumDashDotDot", "slantDashDot":
		kind = "2px dashed "
	}
	return kind + c.css()
}

func at(l []*elem, i int) *elem {
	if i < 0 || i >= len(l) {
		return nil
	}
	return l[i]
}

func (b *book) look(style int) *cellLook {
	if l := b.looks[style]; l != nil {
		return l
	}
	l := &cellLook{size: pt(11), valign: "bottom"}
	xf := at(b.xfs, style)
	l.css = b.font(at(b.fonts, int(xf.num("fontId", 0))), l)
	l.fill = b.fillOf(at(b.fills, int(xf.num("fillId", 0))), false)
	bd := at(b.borders, int(xf.num("borderId", 0)))
	for i, names := range [4][2]string{{"left", "start"}, {"right", "end"}, {"top"}, {"bottom"}} {
		if l.border[i] = b.line(bd.child(names[0])); l.border[i] == "" && names[1] != "" {
			l.border[i] = b.line(bd.child(names[1]))
		}
	}
	id := int(xf.num("numFmtId", 0))
	if v, ok := b.formats[id]; ok {
		l.format = v
	} else {
		l.format = builtin[id]
	}
	a := xf.child("alignment")
	l.align, l.wrap = a.attr("horizontal"), a.flag("wrapText")
	l.indent = a.num("indent", 0) * 9
	l.turn = int(a.num("textRotation", 0))
	switch a.attr("vertical") {
	case "top":
		l.valign = "top"
	case "center", "distributed", "justify":
		l.valign = "middle"
	}
	b.looks[style] = l
	return l
}

type sheetPart struct {
	rows      []*xrow
	head      map[string][]*elem // everything but the rows
	truncated bool
}

func (b *book) read(part string) *sheetPart {
	s := &sheetPart{head: map[string][]*elem{}}
	r := b.pack.open(part)
	if r == nil {
		return s
	}
	defer r.Close()
	d := b.pack.decoder(r)
	depth, cells := 0, 0
	var row *xrow
	n := 0
	for {
		t, err := d.Token()
		if err != nil {
			return s
		}
		switch t := t.(type) {
		case xml.EndElement:
			depth--
		case xml.StartElement:
			switch {
			case depth == 0, t.Name.Local == "sheetData" && depth == 1:
				depth++
			case t.Name.Local == "row" && depth == 2:
				e := newElem(t)
				n = int(e.num("r", float64(n+1)))
				row = &xrow{n: n, height: pt(e.num("ht", 0)), custom: e.flag("customHeight"), hidden: e.flag("hidden"), style: -1}
				if e.flag("customFormat") {
					row.style = int(e.num("s", 0))
				}
				if s.truncated || n > maxRows {
					s.truncated = true
					if d.Skip() != nil {
						return s
					}
					continue
				}
				s.rows = append(s.rows, row)
				depth++
			case t.Name.Local == "c" && depth == 3:
				e, err := b.pack.tree(d, t, 0)
				if err != nil {
					return s
				}
				b.pack.elems -= 1 + len(e.kids) // (they are not kept)
				c := xcell{typ: e.attr("t"), style: int(e.num("s", 0)), v: e.child("v").textOr(""), rich: e.child("is")}
				if c.col, _ = cellRef(e.attr("r")); c.col == 0 {
					c.col = 1
					if k := len(row.cells); k > 0 {
						c.col = row.cells[k-1].col + 1
					}
				}
				if c.col <= maxCols {
					row.cells = append(row.cells, c)
				}
				if cells++; cells >= maxCells || b.shown+cells >= maxAll {
					s.truncated = true
				}
			default:
				e, err := b.pack.tree(d, t, 0)
				if depth == 1 {
					s.head[e.name] = append(s.head[e.name], e)
				}
				if err != nil {
					return s
				}
			}
		}
	}
}

func (s *sheetPart) one(name string) *elem { return at(s.head[name], 0) }

func richString(b *book, e *elem) []*html.Node {
	var out []*html.Node
	if t := e.child("t"); t != nil {
		out = append(out, text(t.text))
	}
	for _, r := range e.list("r") {
		out = append(out, node("span", b.font(r.child("rPr"), nil), text(r.child("t").textOr(""))))
	}
	return out
}

func plain(e *elem) string {
	s := e.child("t").textOr("")
	for _, r := range e.list("r") {
		s += r.child("t").textOr("")
	}
	return s
}

func (b *book) sheet(t tab) []*html.Node {
	s := b.read(t.part)
	form := s.one("sheetFormatPr")
	view := s.one("sheetViews").child("sheetView")
	gridOn := truth(view.attr("showGridLines"), true)

	// where the cells end
	lastCol, lastRow := 0, 0
	for _, r := range s.rows {
		b.shown += len(r.cells)
		for _, c := range r.cells {
			l := b.look(c.style)
			if c.v != "" || c.rich != nil || l.fill != "" || l.border != [4]string{} {
				lastCol, lastRow = max(lastCol, c.col), max(lastRow, r.n)
			}
		}
	}
	if r, ok := b.pack.relations(t.part)[s.one("drawing").attr("r:id")]; ok { // the cells go on under pictures and charts
		for _, a := range b.pack.xml(r.target).children() {
			if to := a.child("to"); to != nil {
				c, n := int(to.child("col").numText()), int(to.child("row").numText())
				if c < 256 && n < 2000 {
					lastCol, lastRow = max(lastCol, c+1), max(lastRow, n+1)
				}
			}
		}
	}
	merged := map[[2]int]area{}
	covered := map[[2]int]bool{}
	for _, m := range s.one("mergeCells").children() {
		a, ok := areaRef(m.attr("ref"))
		if !ok || a.c0 > lastCol || a.r0 > lastRow {
			continue
		}
		a.c1, a.r1 = min(a.c1, max(lastCol, a.c0)), min(a.r1, max(lastRow, a.r0))
		if (a.c1-a.c0+1)*(a.r1-a.r0+1) > maxCells {
			continue
		}
		merged[[2]int{a.c0, a.r0}] = a
		for r := a.r0; r <= a.r1; r++ {
			for c := a.c0; c <= a.c1; c++ {
				covered[[2]int{c, r}] = true
			}
		}
		delete(covered, [2]int{a.c0, a.r0})
	}
	// Far empty rows and columns would only make the page long.
	lastCol = min(lastCol, 1024)
	if lastRow > len(s.rows)+20000 {
		lastRow = len(s.rows) + 20000
		s.truncated = true
	}
	full := 0
	for _, r := range s.rows {
		full += len(r.cells)
	}
	if most := max(maxCells/2, 4*full); lastCol*lastRow > most { // mostly empty
		lastRow = max(1, most/lastCol)
		s.truncated = true
	}

	base := form.num("baseColWidth", 8)
	def := math.Trunc((base*b.digit+5)/8+1) * 8
	if v := form.num("defaultColWidth", 0); v > 0 {
		def = math.Trunc(v*b.digit + 0.5)
	}
	type span struct {
		from, to int
		w        float64
		style    int
	}
	var spans []span
	for _, c := range s.one("cols").children() {
		w := math.Trunc(c.num("width", base)*b.digit + 0.5)
		if c.flag("hidden") {
			w = 0
		}
		spans = append(spans, span{int(c.num("min", 1)), int(c.num("max", 1)), min(w, 4000), int(c.num("style", -1))})
	}
	colOf := func(c int) (float64, int) {
		for _, x := range spans {
			if c >= x.from && c <= x.to {
				return x.w, x.style
			}
		}
		return def, -1
	}
	rowH := pt(form.num("defaultRowHeight", 15))
	if form.flag("zeroHeight") {
		rowH = 0
	}
	byRow := map[int]*xrow{}
	for _, r := range s.rows {
		byRow[r.n] = r
	}
	heightOf := func(r int) float64 {
		if x := byRow[r]; x != nil {
			if x.hidden {
				return 0
			}
			if x.height > 0 {
				return min(x.height, 600)
			}
		}
		return rowH
	}
	// the edges of columns and rows, for frozen panes and drawings
	colX := func(c int) float64 {
		x := 0.0
		for i := 1; i < min(c, 2000); i++ {
			w, _ := colOf(i)
			x += w
		}
		return x
	}
	rowY := func(r int) float64 {
		y := rowH * float64(max(0, r-1))
		for _, x := range s.rows {
			if x.n < r {
				y += heightOf(x.n) - rowH
			}
		}
		return y
	}
	froze := view.child("pane")
	frozenC, frozenR := 0, 0
	if strings.HasPrefix(froze.attr("state"), "frozen") {
		frozenC, frozenR = int(froze.num("xSplit", 0)), int(froze.num("ySplit", 0))
		if frozenC > 20 || frozenR > 50 {
			frozenC, frozenR = 0, 0
		}
	}

	rules := b.rules(s)
	styles := b.tables(t.part, s)
	links := map[[2]int]string{}
	for _, h := range s.one("hyperlinks").children() {
		u := ""
		if r, ok := b.pack.relations(t.part)[h.attr("r:id")]; ok && r.external {
			u = safeLink(r.target)
		} else if l := h.attr("location"); l != "" {
			u = b.jump(l)
		}
		if a, ok := areaRef(h.attr("ref")); ok && u != "" {
			links[[2]int{a.c0, a.r0}] = u
		}
	}

	const headCSS = "position:sticky;box-sizing:border-box;background:#f3f3f3;color:#555;font:12px/1 Arial,sans-serif;font-weight:400;text-align:center;vertical-align:middle;padding:0;border:0 solid #c8c8c8;"
	cols := node("colgroup", "", node("col", "width:"+px(headWidth)+";"))
	corner := node("th", headCSS+"top:0;left:0;z-index:4;border-width:0 1px 1px 0;height:"+px(headHeight)+";")
	top := node("tr", "", corner)
	total := headWidth
	for c := 1; c <= lastCol; c++ {
		w, _ := colOf(c)
		if w == 0 {
			continue
		}
		total += w
		cols.AppendChild(node("col", "width:"+px(w)+";"))
		st := headCSS + "top:0;border-width:0 1px 1px 0;z-index:3;"
		if c <= frozenC {
			st += "left:" + px(headWidth+colX(c)) + ";z-index:4;"
		}
		th := node("th", st, text(colName(c)))
		set(th, "scope", "col")
		top.AppendChild(th)
	}
	body := node("tbody", "")
	line := "#e1e1e1"
	if !gridOn {
		line = "transparent"
	}
	for r := 1; r <= lastRow; r++ {
		h := heightOf(r)
		if h == 0 {
			continue
		}
		x := byRow[r]
		tr := node("tr", "height:"+px(h)+";")
		th := node("th", headCSS+"left:0;border-width:0 1px 1px 0;z-index:2;", text(strconv.Itoa(r)))
		set(th, "scope", "row")
		if r <= frozenR {
			addStyle(th, "top:"+px(headHeight+rowY(r))+";z-index:3")
		}
		tr.AppendChild(th)
		cells := map[int]*xcell{}
		if x != nil {
			for i := range x.cells {
				cells[x.cells[i].col] = &x.cells[i]
			}
		}
		lookAt := func(c, r int, x *xrow, cells map[int]*xcell) *cellLook {
			style := -1
			if k := cells[c]; k != nil {
				style = k.style
			} else if x != nil && x.style >= 0 {
				style = x.style
			} else if _, st := colOf(c); st >= 0 {
				style = st
			}
			if style < 0 {
				style = 0
			}
			return b.look(style)
		}
		below := map[int]*xcell{}
		next := byRow[r+1]
		if next != nil {
			for i := range next.cells {
				below[next.cells[i].col] = &next.cells[i]
			}
		}
		for c := 1; c <= lastCol; c++ {
			w, _ := colOf(c)
			at := [2]int{c, r}
			if w == 0 || covered[at] {
				continue
			}
			m, isMerged := merged[at]
			if !isMerged {
				m = area{c, r, c, r}
			}
			l := lookAt(c, r, x, cells)
			k := cells[c]
			td := node("td", "")
			if m.c1 > c {
				n := 0
				for i := c; i <= m.c1; i++ {
					if cw, _ := colOf(i); cw > 0 {
						if n++; i > c {
							w += cw
						}
					}
				}
				set(td, "colspan", strconv.Itoa(n))
			}
			if m.r1 > r {
				n := 0
				for i := r; i <= m.r1; i++ {
					if rh := heightOf(i); rh > 0 {
						if n++; i > r {
							h += rh
						}
					}
				}
				set(td, "rowspan", strconv.Itoa(n))
			}
			cf := b.condition(rules, styles, c, r, k)
			fill := l.fill
			if cf.table.fill != "" && fill == "" {
				fill = cf.table.fill
			}
			if cf.fill != "" {
				fill = cf.fill
			}
			// every cell draws its right and bottom edges, which are also
			// its neighbors' left and top ones
			edge := func(own, other string) string {
				switch {
				case own != "":
					return own
				case other != "":
					return other
				case fill != "" && !strings.Contains(fill, "("):
					return "1px solid " + fill
				}
				return "1px solid " + line
			}
			var rowNext *cellLook
			if m.r1 == r {
				rowNext = lookAt(c, r+1, next, below)
			} else {
				rowNext = &cellLook{}
			}
			right := l.border[1]
			if m.c1 > c {
				if e := cells[m.c1]; e != nil && right == "" {
					right = b.look(e.style).border[1]
				}
			}
			bottom := l.border[3]
			if m.r1 > r && bottom == "" {
				if e := byRow[m.r1]; e != nil {
					for i := range e.cells {
						if e.cells[i].col == c {
							bottom = b.look(e.cells[i].style).border[3]
						}
					}
				}
			}
			st := "box-sizing:border-box;padding:0;border:0;border-right:" + edge(right, lookAt(m.c1+1, r, x, cells).border[0]) + ";border-bottom:" + edge(bottom, rowNext.border[2]) + ";vertical-align:" + l.valign + ";"
			if fill != "" {
				st += "background:" + fill + ";"
			}
			if c == 1 && l.border[0] != "" {
				st += "border-left:" + l.border[0] + ";"
			}
			if r <= frozenR || c <= frozenC {
				st += "position:sticky;"
				z := 0
				if r <= frozenR {
					st += "top:" + px(headHeight+rowY(r)) + ";"
					z++
				}
				if c <= frozenC {
					st += "left:" + px(headWidth+colX(c)) + ";"
					z++
				}
				st += "z-index:" + strconv.Itoa(z) + ";"
				if fill == "" {
					st += "background:#fff;"
				}
			}
			content, align, color := b.value(k, l)
			if len(content) > 0 && !cf.hide {
				if l.align != "" && l.align != "general" {
					align = map[string]string{"center": "center", "centerContinuous": "center", "right": "right", "justify": "justify", "distributed": "center"}[l.align]
				}
				in := "box-sizing:border-box;padding:0 3px;line-height:1.22;max-height:" + px(h-1) + ";" + cf.table.css + l.css + cf.css
				if color == "" {
					color = l.color
				}
				if cf.color != "" {
					color = cf.color
				} else if color == "" {
					color = cf.table.color
				}
				if color != "" {
					in += "color:" + color + ";"
				}
				if align != "" && align != "left" {
					in += "text-align:" + align + ";"
				}
				if l.indent > 0 {
					side := "left"
					if align == "right" {
						side = "right"
					}
					in += "padding-" + side + ":" + px(3+l.indent) + ";"
				}
				room := w
				switch {
				case l.turn == 90 || l.turn == 180:
					in += map[int]string{90: "writing-mode:sideways-lr;", 180: "writing-mode:vertical-rl;"}[l.turn] + "margin:auto;"
				case l.turn == 255:
					in += "writing-mode:vertical-rl;text-orientation:upright;margin:auto;"
				case l.wrap:
					in += "white-space:pre-wrap;overflow-wrap:break-word;overflow:hidden;"
				default:
					in += "white-space:pre;overflow:hidden;"
					// text goes on over empty cells
					if (align == "" || align == "left") && !isMerged {
						for i := c + 1; i <= lastCol+1 && i < c+40; i++ {
							if n := cells[i]; n != nil && (n.v != "" || n.rich != nil) || covered[[2]int{i, r}] || merged[[2]int{i, r}] != (area{}) {
								break
							}
							cw, _ := colOf(i)
							if i > lastCol {
								cw = 600
							}
							room += cw
						}
						if room > w {
							in += "position:relative;z-index:1;width:max-content;max-width:" + px(room) + ";"
						}
					}
				}
				if l.turn != 0 && l.turn != 90 && l.turn != 180 && l.turn != 255 {
					a := l.turn
					if a > 90 {
						a = 90 - a
					}
					in += "transform:rotate(" + strconv.Itoa(-a) + "deg);overflow:visible;"
				}
				div := node("div", in, content...)
				if cf.icon != nil {
					div.InsertBefore(cf.icon, div.FirstChild)
				}
				if u := links[at]; u != "" {
					a := node("a", "color:inherit;text-decoration:inherit;")
					set(a, "href", u)
					for n := div.FirstChild; n != nil; n = div.FirstChild {
						div.RemoveChild(n)
						a.AppendChild(n)
					}
					div.AppendChild(a)
				}
				td.AppendChild(div)
			}
			set(td, "style", strings.TrimSuffix(st, ";"))
			tr.AppendChild(td)
			h = heightOf(r)
		}
		body.AppendChild(tr)
	}
	out := []*html.Node{}
	if lastCol > 0 && lastRow > 0 {
		out = append(out, node("table", "border-collapse:separate;border-spacing:0;table-layout:fixed;grid-area:1/1;font:"+px(pt(11))+" "+family(b.theme.minor)+";color:#000;background:#fff;width:"+px(total)+";", cols, node("thead", "", top), body))
	}
	out = append(out, b.drawings(t.part, s, colX, rowY, lastCol > 0)...)
	if len(out) > 0 {
		out = []*html.Node{node("div", "position:relative;display:inline-grid;align-items:start;justify-items:start;", out...)}
	}
	if s.truncated {
		out = append(out, node("p", "margin:12px;font:13px Arial,sans-serif;color:#555;", text("This sheet is too large to show in full. The rows after row "+strconv.Itoa(lastRow)+" are left out.")))
	}
	if len(out) == 0 {
		out = append(out, node("p", "margin:12px;font:13px Arial,sans-serif;color:#555;", text("This sheet is empty.")))
	}
	return out
}

// value returns what a cell shows, its alignment by default and the color
// its number format gives it.
func (b *book) value(c *xcell, l *cellLook) (out []*html.Node, align, color string) {
	if c == nil {
		return nil, "", ""
	}
	switch c.typ {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(c.v))
		if err != nil || i < 0 || i >= len(b.strings) {
			return nil, "", ""
		}
		if b.strings[i].child("r") == nil {
			s := formatText(plain(b.strings[i]), l.format)
			if s == "" {
				return nil, "", ""
			}
			return []*html.Node{text(s)}, "", ""
		}
		return richString(b, b.strings[i]), "", ""
	case "inlineStr":
		return richString(b, c.rich), "", ""
	case "str":
		if c.v == "" {
			return nil, "", ""
		}
		return []*html.Node{text(formatText(c.v, l.format))}, "", ""
	case "b":
		return []*html.Node{text(map[bool]string{true: "TRUE", false: "FALSE"}[c.v == "1"])}, "center", ""
	case "e":
		return []*html.Node{text(c.v)}, "center", ""
	case "d":
		return []*html.Node{text(c.v)}, "right", ""
	}
	if c.v == "" {
		return nil, "", ""
	}
	v := number(c.v, math.NaN())
	if math.IsNaN(v) {
		return []*html.Node{text(c.v)}, "", ""
	}
	s, color := formatNumber(v, l.format, b.epoch1904)
	return []*html.Node{text(s)}, "right", color
}

func (b *book) str(c *xcell) string {
	if c == nil {
		return ""
	}
	if c.typ == "s" {
		if i, err := strconv.Atoi(strings.TrimSpace(c.v)); err == nil && i >= 0 && i < len(b.strings) {
			return plain(b.strings[i])
		}
	}
	if c.typ == "inlineStr" {
		return plain(c.rich)
	}
	return c.v
}

// Conditional formats.

type rule struct {
	e        *elem
	areas    []area
	dxf      *elem
	values   []float64 // of its cells, in order
	avg      float64
	priority float64
	count    map[string]int
}

func numeric(c *xcell) (float64, bool) {
	if c == nil || c.typ != "" && c.typ != "n" || c.v == "" {
		return 0, false
	}
	v := number(c.v, math.NaN())
	return v, !math.IsNaN(v)
}

func (b *book) rules(s *sheetPart) []*rule {
	var out []*rule
	for _, f := range s.head["conditionalFormatting"] {
		as := areas(f.attr("sqref"))
		for _, e := range f.list("cfRule") {
			if len(out) >= 200 {
				return out
			}
			r := &rule{e: e, areas: as, priority: e.num("priority", 0)}
			if v, ok := e.get("dxfId"); ok {
				r.dxf = at(b.dxfs, int(number(v, -1)))
			}
			r.count = map[string]int{}
			for _, x := range s.rows {
				for i := range x.cells {
					if !r.covers(x.cells[i].col, x.n) {
						continue
					}
					if v, ok := numeric(&x.cells[i]); ok {
						r.values = append(r.values, v)
						r.avg += v
					}
					if t := e.attr("type"); t == "duplicateValues" || t == "uniqueValues" {
						if v := strings.ToLower(b.str(&x.cells[i])); v != "" {
							r.count[v]++
						}
					}
				}
			}
			if len(r.values) > 0 {
				r.avg /= float64(len(r.values))
			}
			sort.Float64s(r.values)
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b *rule) int { return int(a.priority - b.priority) })
	return out
}

func (r *rule) covers(c, n int) bool {
	for _, a := range r.areas {
		if a.has(c, n) {
			return true
		}
	}
	return false
}

// point is the value of a cfvo: where a color or a bar begins.
func (r *rule) point(e *elem) float64 {
	n := len(r.values)
	if n == 0 {
		return 0
	}
	v := e.num("val", 0)
	lo, hi := r.values[0], r.values[n-1]
	switch e.attr("type") {
	case "min", "autoMin":
		return lo
	case "max", "autoMax":
		return hi
	case "percent":
		return lo + (hi-lo)*v/100
	case "percentile":
		k := v / 100 * float64(n-1)
		i := max(0, min(n-1, int(k)))
		return r.values[i] + (r.values[min(n-1, i+1)]-r.values[i])*(k-float64(i))
	}
	return v
}

type tableLook struct{ fill, color, css string }

type cond struct {
	fill, color, css string
	icon             *html.Node
	hide             bool
	table            tableLook
}

func (b *book) condition(rules []*rule, tables []*tableRange, c, r int, k *xcell) cond {
	var out cond
	for _, t := range tables {
		if t.has(c, r) {
			out.table = t.look(r)
		}
	}
	v, isNum := numeric(k)
	for _, x := range rules {
		if !x.covers(c, r) {
			continue
		}
		hit := false
		arg := func(i int) (float64, string, bool) {
			fs := x.e.list("formula")
			if i >= len(fs) {
				return 0, "", false
			}
			s := strings.TrimSpace(fs[i].text)
			if q := strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`); q != s {
				return 0, q, true
			}
			f := number(s, math.NaN())
			return f, "", !math.IsNaN(f)
		}
		switch x.e.attr("type") {
		case "colorScale":
			if !isNum || out.fill != "" {
				continue
			}
			s := x.e.child("colorScale")
			at, cs := s.list("cfvo"), s.list("color")
			for i := 0; i+1 < len(at) && i+1 < len(cs); i++ {
				p0, p1 := x.point(at[i]), x.point(at[i+1])
				c0, _ := b.color(cs[i])
				c1, _ := b.color(cs[i+1])
				if v <= p1 || i+2 == len(at) {
					t := 1.0
					if p1 > p0 {
						t = max(0, min(1, (v-p0)/(p1-p0)))
					}
					out.fill = mix(c0, c1, t).css()
					break
				}
			}
			continue
		case "dataBar":
			d := x.e.child("dataBar")
			at := d.list("cfvo")
			if !isNum || len(at) < 2 || out.fill != "" {
				continue
			}
			lo, hi := x.point(at[0]), x.point(at[1])
			if at[0].attr("type") == "min" && lo > 0 {
				lo = 0
			}
			if hi > lo {
				col, _ := b.color(d.child("color"))
				w := 100 * max(0, min(1, (v-lo)/(hi-lo)))
				out.fill = "linear-gradient(90deg," + col.css() + " " + f(w) + "%,transparent " + f(w) + "%)"
			}
			out.hide = d.child("x") == nil && d.attr("showValue") == "0"
			continue
		case "iconSet":
			s := x.e.child("iconSet")
			at := s.list("cfvo")
			if !isNum || len(at) < 3 || out.icon != nil {
				continue
			}
			n := 0
			for i := range at {
				if v >= x.point(at[i]) {
					n = i
				}
			}
			if s.flag("reverse") {
				n = len(at) - 1 - n
			}
			glyphs := []rune("▼▶▲")
			icons := s.attr("iconSet")
			switch {
			case strings.Contains(icons, "Traffic") || icons == "" || strings.Contains(icons, "Signs") || strings.Contains(icons, "Symbols"):
				glyphs = []rune("●●●")
			case strings.Contains(icons, "Flags"):
				glyphs = []rune("⚑⚑⚑")
			}
			i := min(2, n*3/len(at))
			out.icon = node("span", "float:left;color:"+[]string{"#d13438", "#eaa300", "#107c41"}[i]+";", text(string(glyphs[i])))
			set(out.icon, "aria-hidden", "true")
			continue
		case "cellIs":
			a, as, ok := arg(0)
			if !ok || k == nil {
				continue
			}
			b2, _, _ := arg(1)
			op := x.e.attr("operator")
			if as != "" {
				same := strings.EqualFold(b.str(k), as)
				hit = op == "equal" && same || op == "notEqual" && !same
				break
			}
			if !isNum {
				continue
			}
			switch op {
			case "between":
				hit = v >= min(a, b2) && v <= max(a, b2)
			case "notBetween":
				hit = v < min(a, b2) || v > max(a, b2)
			default:
				hit = compare(v, map[string]string{"greaterThan": ">", "greaterThanOrEqual": ">=", "lessThan": "<", "lessThanOrEqual": "<=", "equal": "=", "notEqual": "<>"}[op], a)
			}
		case "containsText", "notContainsText", "beginsWith", "endsWith":
			s, t := strings.ToLower(b.str(k)), strings.ToLower(x.e.attr("text"))
			switch x.e.attr("type") {
			case "containsText":
				hit = strings.Contains(s, t)
			case "notContainsText":
				hit = !strings.Contains(s, t)
			case "beginsWith":
				hit = strings.HasPrefix(s, t)
			default:
				hit = strings.HasSuffix(s, t)
			}
			hit = hit && t != ""
		case "containsBlanks":
			hit = strings.TrimSpace(b.str(k)) == ""
		case "notContainsBlanks":
			hit = strings.TrimSpace(b.str(k)) != ""
		case "duplicateValues":
			hit = x.count[strings.ToLower(b.str(k))] > 1
		case "uniqueValues":
			hit = x.count[strings.ToLower(b.str(k))] == 1
		case "aboveAverage":
			hit = isNum && (v > x.avg) == truth(x.e.attr("aboveAverage"), true) && v != x.avg
		case "top10":
			n := x.e.num("rank", 10)
			if x.e.flag("percent") {
				n = math.Max(1, math.Floor(n*float64(len(x.values))/100))
			}
			if i := int(min(n, float64(len(x.values)))); isNum && i > 0 {
				if hit = v >= x.values[len(x.values)-i]; x.e.flag("bottom") {
					hit = v <= x.values[i-1]
				}
			}
		}
		if !hit {
			continue
		}
		if fl := b.fillOf(x.dxf.child("fill"), true); out.fill == "" {
			out.fill = fl
		}
		var l cellLook
		css := b.font(x.dxf.child("font"), &l)
		if out.color == "" {
			out.color = l.color
		}
		out.css = css + out.css
		if x.e.flag("stopIfTrue") {
			break
		}
	}
	return out
}

// Tables with a style of Excel's own: a header and bands in a color.

type tableRange struct {
	area
	head, bands, total bool
	base               rgba
	light              bool
}

func (t *tableRange) look(r int) tableLook {
	white := rgba{1, 1, 1, 1}
	switch {
	case t.head && r == t.r0:
		if t.light {
			return tableLook{css: "font-weight:700;"}
		}
		return tableLook{fill: t.base.css(), color: "#fff", css: "font-weight:700;"}
	case t.total && r == t.r1:
		return tableLook{css: "font-weight:700;"}
	}
	i := r - t.r0
	if t.head {
		i--
	}
	if t.bands && i%2 == 0 {
		return tableLook{fill: mix(t.base, white, 0.8).css()}
	}
	return tableLook{}
}

func (b *book) tables(part string, s *sheetPart) []*tableRange {
	var out []*tableRange
	rels := b.pack.relations(part)
	for _, p := range s.one("tableParts").children() {
		x := b.pack.xml(rels[p.attr("r:id")].target)
		a, ok := areaRef(x.attr("ref"))
		info := x.child("tableStyleInfo")
		name := info.attr("name")
		if !ok || !strings.HasPrefix(name, "TableStyle") {
			continue
		}
		t := &tableRange{area: a, head: x.num("headerRowCount", 1) > 0, total: x.num("totalsRowCount", 0) > 0, bands: info.flag("showRowStripes"), light: strings.Contains(name, "Light")}
		n, _ := strconv.Atoi(strings.TrimLeft(name, "TableStyleLightMediumDark"))
		color := "dk1"
		if k := (n - 1) % 7; k > 0 {
			color = "accent" + strconv.Itoa(k)
		}
		t.base, _ = b.pal.scheme(color)
		out = append(out, t)
	}
	return out
}

func (b *book) drawings(part string, s *sheetPart, colX, rowY func(int) float64, heads bool) []*html.Node {
	ref := s.one("drawing").attr("r:id")
	r, ok := b.pack.relations(part)[ref]
	if !ok {
		return nil
	}
	d := &canvas{doc: b.Document, part: r.target, pal: b.pal, u: px, styles: func(*elem) []*elem { return []*elem{defaultText} }}
	left, top := headWidth, headHeight
	if !heads {
		left, top = 0, 0
	}
	at := func(e *elem) (float64, float64) {
		return left + colX(int(e.child("col").numText())+1) + emu(e.child("colOff").numText()), top + rowY(int(e.child("row").numText())+1) + emu(e.child("rowOff").numText())
	}
	var out []*html.Node
	right, bottom := 0.0, 0.0
	for _, a := range b.pack.xml(r.target).children() {
		var x, y, w, h float64
		switch a.name {
		case "twoCellAnchor":
			x, y = at(a.child("from"))
			x1, y1 := at(a.child("to"))
			w, h = x1-x, y1-y
		case "oneCellAnchor":
			x, y = at(a.child("from"))
			w, h = emu(a.child("ext").num("cx", 0)), emu(a.child("ext").num("cy", 0))
		case "absoluteAnchor":
			x, y = left+emu(a.child("pos").num("x", 0)), top+emu(a.child("pos").num("y", 0))
			w, h = emu(a.child("ext").num("cx", 0)), emu(a.child("ext").num("cy", 0))
		default:
			continue
		}
		w, h = max(w, 0), max(h, 0)
		if w > 20000 || h > 20000 {
			continue
		}
		t := &elem{name: "spTree"}
		var fr frame
		for _, k := range a.kids {
			switch k.name {
			case "sp", "cxnSp", "pic", "graphicFrame", "grpSp":
				t.kids = append(t.kids, k)
				x := k.at("spPr/xfrm")
				if x == nil {
					x = k.at("grpSpPr/xfrm")
				}
				fr, _ = frameOf(x)
				fr.rot = math.Mod(fr.rot, 360)
			}
		}
		if len(t.kids) == 0 {
			continue
		}
		// The anchor counts, not the place the shape has written down.
		k := t.kids[0]
		if k.name == "graphicFrame" {
			n := node("div", d.box(x, y, w, h), d.graphic(k.at("graphic/graphicData"), w, h)...)
			addStyle(n, "z-index:5")
			out = append(out, n)
		} else {
			if a := math.Abs(math.Mod(fr.rot, 180)); a > 45 && a < 135 {
				cx, cy := x+w/2, y+h/2
				w, h = h, w
				x, y = cx-w/2, cy-h/2
			}
			if p := k.child("spPr"); p != nil && p.child("xfrm") == nil { // as in the stand-in for a newer kind of chart
				p.kids = append(p.kids, &elem{name: "xfrm", kids: []*elem{{name: "off"}, {name: "ext"}}})
			}
			for _, p := range []string{"spPr/xfrm", "grpSpPr/xfrm"} {
				if e := k.at(p); e != nil {
					v := func(x float64) string { return strconv.FormatFloat(x*9525, 'f', 0, 64) }
					for _, c := range e.kids {
						switch c.name {
						case "off":
							c.attrs = []attr{{"x", v(x)}, {"y", v(y)}}
						case "ext":
							c.attrs = []attr{{"cx", v(w)}, {"cy", v(h)}}
						}
					}
				}
			}
			for _, n := range d.tree(t, group{}, nil) {
				addStyle(n, "z-index:5")
				out = append(out, n)
			}
		}
		right, bottom = max(right, x+w), max(bottom, y+h)
	}
	if len(out) > 0 { // (a sheet is at least as large as its drawings)
		out = append(out, node("div", "grid-area:1/1;pointer-events:none;width:"+px(right+16)+";height:"+px(bottom+16)+";"))
	}
	return out
}

var defaultText = &elem{name: "lstStyle", kids: []*elem{{name: "defPPr", kids: []*elem{{name: "defRPr", attrs: []attr{{"sz", "1100"}}}}}}}

func (e *elem) numText() float64 {
	if e == nil {
		return 0
	}
	return number(e.text, 0)
}
