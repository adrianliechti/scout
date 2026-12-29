package office

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Run is a part of a text document whose pages have the same size and
// margins. Its text is in Flow, a multi-column container whose rows of
// columns are the pages (column-wrap): the layout breaks it. Sizes are CSS
// pixels at 100%, in the elements shares of the page's width.
type Run struct {
	Width, Height            float64
	Top, Right, Bottom, Left float64
	HeaderAt, FooterAt       float64 // from the page's edges
	Fixed                    bool    // a tall header does not move the text
	Columns                  int
	Gap                      float64
	Rule                     bool // between columns
	First                    int  // the number of its first page, 0: goes on
	Background               string
	Flow                     []*html.Node
	// Anchored are drawings at a place of the page their paragraph is on.
	Anchored []Anchored

	first   int // the number of its first page, 0: goes on
	format  string
	title   bool // the first page has a header of its own
	evenOdd bool
	headers map[string]string // parts by type
	footers map[string]string
	word    *word
}

// Anchored is a drawing that goes Y below the top of the page its
// paragraph is on.
type Anchored struct {
	Node *html.Node
	Y    float64
}

type word struct {
	*Document
	main       string
	pal        *palette
	styles     map[string]*elem
	defaults   map[string]string // the default style of a type
	docP, docR *elem
	nums       map[string]*numbering
	counts     map[string][]int
	tabStop    float64
	oldTables  bool // tables start a cell's padding further left
	bodies     map[string]*elem
	notes      map[string]map[string]*elem
	noteList   []*html.Node
	noteCount  int
	run        *Run
}

type numbering struct {
	abstract string
	levels   [9]*elem
	start    [9]int
}

// scope is where a paragraph is: what properties it gets from around, and
// how wide the text is.
type scope struct {
	part  string
	w     float64
	pPr   []*elem // of a table's style
	rPr   []*elem
	page  int // in headers and footers
	total int
	cell  bool
	run   *Run
}

func (d *Document) openWord(main string) error {
	x := d.pack.xml(main)
	body := x.child("body")
	if body == nil {
		return d.pack.fail()
	}
	d.theme = d.pack.theme(d.pack.related(main, "theme"))
	w := &word{Document: d, main: main, styles: map[string]*elem{}, defaults: map[string]string{}, nums: map[string]*numbering{}, counts: map[string][]int{},
		tabStop: 48, bodies: map[string]*elem{}, notes: map[string]map[string]*elem{}}
	settings := d.pack.xml(d.pack.related(main, "settings"))
	remap := map[string]string{}
	for _, a := range settings.child("clrSchemeMapping").children2() {
		remap[a.name] = a.val
	}
	delete(remap, "t1")
	w.pal = &palette{theme: d.theme, remap: remap}
	w.tabStop = twip(settings.child("defaultTabStop").num("val", 720))
	mode := 12.0
	for _, c := range settings.child("compat").list("compatSetting") {
		if c.attr("name") == "compatibilityMode" {
			mode = c.num("val", 12)
		}
	}
	w.oldTables = mode < 15
	st := d.pack.xml(d.pack.related(main, "styles"))
	w.docP, w.docR = st.at("docDefaults/pPrDefault/pPr"), st.at("docDefaults/rPrDefault/rPr")
	for _, s := range st.list("style") {
		w.styles[s.attr("styleId")] = s
		if s.flag("default") {
			w.defaults[s.attr("type")] = s.attr("styleId")
		}
	}
	w.readNumbering(d.pack.xml(d.pack.related(main, "numbering")))
	for _, k := range []string{"footnotes", "endnotes"} {
		m := map[string]*elem{}
		for _, n := range d.pack.xml(d.pack.related(main, k)).children() {
			m[n.attr("id")] = n
		}
		w.notes[k] = m
	}
	bg := ""
	if c, ok := hexColor(x.child("background").attr("color")); ok && settings.child("displayBackgroundShape").on() {
		bg = c.css()
	}

	// sections: the properties of one are in its last paragraph
	type part struct {
		kids []*elem
		pr   *elem
	}
	var parts []part
	cur := part{}
	var walk func(kids []*elem)
	walk = func(kids []*elem) {
		for _, k := range kids {
			switch k.name {
			case "sectPr":
				cur.pr = k
				continue
			case "sdt":
				walk(k.child("sdtContent").children())
				continue
			case "customXml", "ins", "moveTo":
				walk(k.kids)
				continue
			}
			cur.kids = append(cur.kids, k)
			if s := k.at("pPr/sectPr"); s != nil {
				cur.pr = s
				parts = append(parts, cur)
				cur = part{}
			}
		}
	}
	walk(body.kids)
	parts = append(parts, cur)
	evenOdd := settings.child("evenAndOddHeaders").on()
	var prev *Run
	headers, footers := map[string]string{}, map[string]string{}
	for i := 0; i < len(parts); {
		r := w.section(parts[i].pr)
		r.evenOdd, r.Background = evenOdd, bg
		rels := d.pack.relations(main)
		h2, f2 := map[string]string{}, map[string]string{}
		for k, v := range headers {
			h2[k] = v
		}
		for k, v := range footers {
			f2[k] = v
		}
		for _, e := range parts[i].pr.children() {
			t := e.attr("type")
			switch e.name {
			case "headerReference":
				h2[t] = rels[e.attr("r:id")].target
			case "footerReference":
				f2[t] = rels[e.attr("r:id")].target
			}
		}
		headers, footers = h2, f2
		r.headers, r.footers = headers, footers
		// Sections that go on on the same page share its columns: those
		// with a single one span them.
		group := []*Run{r}
		sizes := []int{weight(parts[i].kids)}
		j := i + 1
		for ; j < len(parts) && parts[j].pr.child("type").val() == "continuous"; j++ {
			n := w.section(parts[j].pr)
			if n.Width != r.Width || n.Height != r.Height || n.Left != r.Left || n.Right != r.Right {
				break
			}
			group = append(group, n)
			sizes = append(sizes, weight(parts[j].kids))
		}
		most := map[int]int{}
		columns := make([]int, len(group))
		for k, g := range group {
			most[g.Columns] += sizes[k]
			columns[k] = g.Columns
		}
		for k, g := range group {
			if most[g.Columns] > most[r.Columns] || most[g.Columns] == most[r.Columns] && g.Columns > r.Columns && k > 0 {
				r.Columns, r.Gap, r.Rule = g.Columns, g.Gap, g.Rule
			}
		}
		w.run = r
		for k, g := range group {
			sc := &scope{part: main, w: r.columnWidth(), run: r}
			if columns[k] == r.Columns {
				r.Flow = append(r.Flow, w.blocks(parts[i+k].kids, sc)...)
				continue
			}
			sc.w = r.Width - r.Left - r.Right
			if columns[k] == 1 {
				// (each by itself, so that pages can end between them)
				for _, n := range w.blocks(parts[i+k].kids, sc) {
					addStyle(n, "column-span:all")
					r.Flow = append(r.Flow, n)
				}
				continue
			}
			sc.w = g.columnWidth()
			st := "columns:" + strconv.Itoa(g.Columns) + ";column-gap:" + r.u(g.Gap) + ";"
			if r.Columns > 1 {
				st += "column-span:all;"
			}
			r.Flow = append(r.Flow, node("div", st, w.blocks(parts[i+k].kids, sc)...))
		}
		if prev != nil && parts[i].pr.child("pgNumType").attr("start") == "" {
			r.First = 0
		}
		prev = r
		if j >= len(parts) {
			r.Flow = append(r.Flow, w.noteList...)
		}
		d.Runs = append(d.Runs, r.split()...)
		i = j
	}
	return nil
}

// split starts another run at each page break between columns: there, a
// break in the flow only goes to the next column.
func (r *Run) split() []*Run {
	out := []*Run{r}
	if r.Columns == 1 {
		return out
	}
	flow, anchored := r.Flow, r.Anchored
	r.Flow, r.Anchored = nil, nil
	cur := r
	for i, n := range flow {
		if i > 0 && pageBreaks(n) {
			next := *r
			next.Flow, next.Anchored = nil, nil
			next.title, next.First = false, 0
			cur = &next
			out = append(out, cur)
		}
		cur.Flow = append(cur.Flow, n)
		for _, a := range anchored {
			for k := a.Node; k != nil; k = k.Parent {
				if k == n {
					cur.Anchored = append(cur.Anchored, a)
				}
			}
		}
	}
	return out
}

func pageBreaks(n *html.Node) bool {
	for i, a := range n.Attr {
		if a.Key == "data-break" {
			n.Attr = append(n.Attr[:i:i], n.Attr[i+1:]...)
			return true
		}
	}
	return false
}

func weight(kids []*elem) int {
	n := 0
	for _, k := range kids {
		n += len(k.text) + weight(k.kids)
	}
	return n
}

// U returns a length of the page, as its elements have them.
func (r *Run) U(px float64) string { return r.u(px) }

func (r *Run) u(px float64) string { return f(100*px/r.Width) + "cqw" }

func (r *Run) columnWidth() float64 {
	return max(20, (r.Width-r.Left-r.Right-r.Gap*float64(r.Columns-1))/float64(r.Columns))
}

func (w *word) section(pr *elem) *Run {
	size, m := pr.child("pgSz"), pr.child("pgMar")
	n := func(e *elem, k string, def, lo, hi float64) float64 { return max(lo, min(hi, twip(e.num(k, def)))) }
	r := &Run{Width: n(size, "w", 12240, 100, 8000), Height: n(size, "h", 15840, 100, 8000), Columns: 1, word: w}
	r.Top, r.Bottom = twip(m.num("top", 1440)), twip(m.num("bottom", 1440))
	r.Fixed = r.Top < 0
	r.Top, r.Bottom = math.Abs(r.Top), math.Abs(r.Bottom)
	r.Left, r.Right = n(m, "left", 1440, 0, r.Width/2-10), n(m, "right", 1440, 0, r.Width/2-10)
	r.Left += min(n(m, "gutter", 0, 0, 400), r.Width/4)
	if r.Top+r.Bottom > r.Height-40 {
		r.Top, r.Bottom = 20, 20
	}
	r.HeaderAt, r.FooterAt = n(m, "header", 720, 0, r.Height/2), n(m, "footer", 720, 0, r.Height/2)
	if c := pr.child("cols"); c != nil {
		r.Columns = int(max(1, min(12, c.num("num", 1))))
		r.Gap = twip(c.num("space", 720))
		if l := c.list("col"); len(l) > 1 && !truth(c.attr("equalWidth"), true) {
			r.Columns, r.Gap = min(12, len(l)), twip(l[0].num("space", 0))
		}
		if r.Columns == 1 {
			r.Gap = 0
		}
		r.Rule = c.flag("sep")
	}
	r.title = pr.child("titlePg").on()
	p := pr.child("pgNumType")
	r.First, r.format = int(p.num("start", 1)), p.attr("fmt")
	return r
}

// Header returns the header or the footer of a page, the i-th of the run
// (from 0) with the number n in a document of total pages, and the drawings
// it puts elsewhere on the page.
func (r *Run) Header(ctx context.Context, footer bool, i, n, total int) (text, drawings []*html.Node) {
	parts := r.headers
	if footer {
		parts = r.footers
	}
	part := parts["default"]
	if r.title && i == 0 {
		part = parts["first"]
	} else if r.evenOdd && n%2 == 0 {
		part = parts["even"]
	}
	if part == "" {
		return nil, nil
	}
	w := r.word
	w.pack.ctx = ctx // (layout asks for it, after the document was opened)
	x, ok := w.bodies[part]
	if !ok {
		x = w.pack.xml(part)
		w.bodies[part] = x
	}
	counts := w.counts // (lists in headers don't count on)
	w.counts = map[string][]int{}
	anchored := len(r.Anchored)
	w.run = r
	out := w.blocks(x.children(), &scope{part: part, w: r.Width - r.Left - r.Right, page: n, total: total, run: r})
	w.counts = counts
	for _, a := range r.Anchored[anchored:] {
		if a.Node.Parent != nil {
			a.Node.Parent.RemoveChild(a.Node)
		}
		addStyle(a.Node, "top:"+r.u(a.Y))
		drawings = append(drawings, a.Node)
	}
	r.Anchored = r.Anchored[:anchored]
	return out, drawings
}

func (w *word) readNumbering(x *elem) {
	abstract := map[string]*elem{}
	for _, a := range x.list("abstractNum") {
		abstract[a.attr("abstractNumId")] = a
	}
	level := func(n *numbering, l *elem) {
		if i := int(l.num("ilvl", -1)); i >= 0 && i < 9 {
			n.levels[i] = l
			n.start[i] = int(l.child("start").num("val", 1))
		}
	}
	for _, e := range x.list("num") {
		n := &numbering{abstract: e.child("abstractNumId").val()}
		a := abstract[n.abstract]
		if s := a.child("numStyleLink").val(); s != "" {
			for _, b := range abstract {
				if b.child("styleLink").val() == s {
					a = b
				}
			}
		}
		for i := range n.start {
			n.start[i] = 1
		}
		for _, l := range a.list("lvl") {
			level(n, l)
		}
		for _, o := range e.list("lvlOverride") {
			if l := o.child("lvl"); l != nil {
				level(n, l)
			}
			if s := o.child("startOverride"); s != nil {
				if i := int(o.num("ilvl", -1)); i >= 0 && i < 9 {
					n.start[i] = int(s.num("val", 1))
					n.abstract = "num" + e.attr("numId") // (it counts for itself)
				}
			}
		}
		w.nums[e.attr("numId")] = n
	}
}

// chain returns a style and what it is based on, the most basic first.
func (w *word) chain(id string) []*elem {
	var out []*elem
	for n := 0; id != "" && n < 30; n++ {
		s := w.styles[id]
		if s == nil {
			break
		}
		out = append([]*elem{s}, out...)
		id = s.child("basedOn").val()
	}
	return out
}

func pick(chain []*elem, name string) []*elem {
	var out []*elem
	for _, s := range chain {
		if k := s.child(name); k != nil {
			out = append(out, k)
		}
	}
	return out
}

// prop returns an attribute of a child of the strongest element that has
// it.
func prop(chain []*elem, child, name string) (string, bool) {
	for i := len(chain) - 1; i >= 0; i-- {
		if v, ok := chain[i].child(child).get(name); ok {
			return v, true
		}
	}
	return "", false
}

func propNum(chain []*elem, child, name string) (float64, bool) {
	v, ok := prop(chain, child, name)
	return number(v, 0), ok
}

func toggle(chain []*elem, name string) bool { return last(chain, name).on() }

func (w *word) typeface(chain []*elem, slot string) string {
	for i := len(chain) - 1; i >= 0; i-- {
		e := chain[i].child("rFonts")
		if v := e.attr(slot + "Theme"); v != "" {
			ea := strings.HasSuffix(v, "EastAsia")
			switch {
			case strings.HasPrefix(v, "major") && ea:
				return w.theme.majorEA
			case strings.HasPrefix(v, "major"):
				return w.theme.major
			case ea:
				return w.theme.minorEA
			}
			return w.theme.minor
		}
		if v := e.attr(slot); v != "" {
			return v
		}
	}
	return ""
}

func (w *word) color(e *elem, val, themeName string) (rgba, bool) {
	c, ok := rgba{}, false
	if t := e.attr(themeName); t != "" {
		c, ok = w.pal.scheme(t)
		if v, has := e.get(strings.TrimSuffix(themeName, "Color") + "Tint"); has && themeName != "themeColor" {
			c = tinted(c, v, true)
		} else if v, has := e.get("themeTint"); has && themeName == "themeColor" {
			c = tinted(c, v, true)
		}
		if v, has := e.get(strings.TrimSuffix(themeName, "Color") + "Shade"); has && themeName != "themeColor" {
			c = tinted(c, v, false)
		} else if v, has := e.get("themeShade"); has && themeName == "themeColor" {
			c = tinted(c, v, false)
		}
	}
	if x, has := hexColor(e.attr(val)); has {
		return x, true // (what Word made of the theme's)
	}
	return c, ok
}

func tinted(c rgba, v string, tint bool) rgba {
	n, err := strconv.ParseUint(v, 16, 8)
	if err != nil {
		return c
	}
	k := float64(n) / 255
	h, s, l := c.hsl()
	if tint {
		return fromHSL(h, s, l*k+1-k, c.a)
	}
	return fromHSL(h, s, l*k, c.a)
}

var highlights = map[string]string{"yellow": "#ff0", "green": "#0f0", "cyan": "#0ff", "magenta": "#f0f", "blue": "#00f", "red": "#f00", "darkBlue": "#000080", "darkCyan": "#008080",
	"darkGreen": "#008000", "darkMagenta": "#800080", "darkRed": "#800000", "darkYellow": "#808000", "darkGray": "#808080", "lightGray": "#c0c0c0", "black": "#000", "white": "#fff"}

// runCSS returns the style of text with the run properties of a chain.
func (w *word) runCSS(chain []*elem, r *Run) (css, font string, size float64) {
	size = 10
	if v, ok := propNum(chain, "sz", "val"); ok && v > 0 {
		size = v / 2
	}
	size = pt(size)
	font = w.typeface(chain, "ascii")
	if font == "" {
		font = "Times New Roman"
	}
	fs := size
	switch v, _ := prop(chain, "vertAlign", "val"); v {
	case "superscript":
		fs *= 0.65
		css += "position:relative;top:-.5em;line-height:0;"
	case "subscript":
		fs *= 0.65
		css += "position:relative;top:.2em;line-height:0;"
	}
	if v, _ := propNum(chain, "position", "val"); v != 0 {
		css += "position:relative;top:" + r.u(-pt(v/2)) + ";"
	}
	css = "font-size:" + r.u(fs) + ";font-family:" + family(font, w.typeface(chain, "eastAsia")) + ";line-height:" + f(lineOf(font)) + ";" + css
	if toggle(chain, "b") {
		css += "font-weight:700;"
	}
	if toggle(chain, "i") {
		css += "font-style:italic;"
	}
	var deco []string
	if v, ok := prop(chain, "u", "val"); ok && v != "none" {
		deco = append(deco, "underline")
		switch {
		case strings.HasPrefix(v, "wav"):
			deco = append(deco, "wavy")
		case strings.HasPrefix(v, "dot"):
			deco = append(deco, "dotted")
		case strings.HasPrefix(v, "dash"):
			deco = append(deco, "dashed")
		case v == "double":
			deco = append(deco, "double")
		}
		if c, ok := hexColor(last(chain, "u").attr("color")); ok {
			deco = append(deco, c.css())
		}
	}
	if toggle(chain, "strike") || toggle(chain, "dstrike") {
		deco = append([]string{"line-through"}, deco...)
	}
	if deco != nil {
		css += "text-decoration:" + strings.Join(deco, " ") + ";"
	}
	if toggle(chain, "caps") {
		css += "text-transform:uppercase;"
	} else if toggle(chain, "smallCaps") {
		css += "font-variant-caps:small-caps;"
	}
	if v, _ := propNum(chain, "spacing", "val"); v != 0 {
		css += "letter-spacing:" + r.u(twip(v)) + ";"
	}
	if c, ok := w.color(last(chain, "color"), "val", "themeColor"); ok {
		css += "color:" + c.css() + ";"
	}
	if s := last(chain, "shd"); s != nil {
		if c, ok := w.color(s, "fill", "themeFill"); ok {
			css += "background:" + c.css() + ";"
		}
	}
	if c := highlights[last(chain, "highlight").val()]; c != "" {
		css += "background:" + c + ";"
	}
	if b := last(chain, "bdr"); b != nil {
		if s := w.border(b, r); s != "" {
			css += "border:" + s + ";"
		}
	}
	return css, font, size
}

func (w *word) border(e *elem, r *Run) string {
	v := e.val()
	if e == nil || v == "" || v == "nil" || v == "none" {
		return ""
	}
	kind := "solid"
	size := pt(max(2, e.num("sz", 4)) / 8)
	switch {
	case v == "double" || strings.HasPrefix(v, "thinThick") || strings.HasPrefix(v, "thickThin"):
		kind, size = "double", max(3, size*3)
	case v == "triple":
		kind, size = "double", max(3, size*5)
	case strings.HasPrefix(v, "dot"):
		kind = "dotted"
		if v == "dotDash" || v == "dotDotDash" {
			kind = "dashed"
		}
	case strings.HasPrefix(v, "dash"):
		kind = "dashed"
	case v == "inset" || v == "outset":
		kind = v
	}
	c, ok := w.color(e, "color", "themeColor")
	if !ok {
		c = rgba{a: 1}
	}
	return r.u(size) + " " + kind + " " + c.css()
}

// blocks returns the paragraphs and tables of a body, a cell, a header...
func (w *word) blocks(kids []*elem, sc *scope) []*html.Node {
	var flat []*elem
	var walk func(kids []*elem)
	walk = func(kids []*elem) {
		for _, k := range kids {
			switch k.name {
			case "p", "tbl", "m:oMathPara", "m:oMath":
				flat = append(flat, k)
			case "sdt":
				walk(k.child("sdtContent").children())
			case "customXml", "ins", "moveTo", "smartTag":
				walk(k.kids)
			}
		}
	}
	walk(kids)
	var out []*html.Node
	paras := make([]*para, len(flat))
	for i, k := range flat {
		if k.name == "p" {
			paras[i] = w.resolve(k, sc)
		}
	}
	for i, k := range flat {
		switch k.name {
		case "tbl":
			out = append(out, w.table(k, sc)...)
		case "p":
			var prev, next *para
			if i > 0 {
				prev = paras[i-1]
			}
			if i+1 < len(flat) {
				next = paras[i+1]
			}
			// a cell ends with an empty paragraph after a table
			if sc.cell && next == nil && i == len(flat)-1 && i > 0 && prev == nil && len(k.kids) <= 1 {
				continue
			}
			out = append(out, w.paragraph(paras[i], prev, next, sc)...)
		default:
			out = append(out, node("div", "margin:"+sc.run.u(8)+" 0;", mathNode(k)))
		}
	}
	return out
}

type para struct {
	e          *elem
	style      string
	name       string // of the style
	pPr, rPr   []*elem
	num        *numbering
	numID      string
	lvl        int
	left       float64
	right      float64
	indent     float64
	borders    string // what they are, to compare them
	contextual bool
	frame      *elem
}

func (w *word) resolve(e *elem, sc *scope) *para {
	pr := e.child("pPr")
	p := &para{e: e, style: pr.child("pStyle").val()}
	if p.style == "" || w.styles[p.style] == nil {
		p.style = w.defaults["paragraph"]
	}
	ch := w.chain(p.style)
	p.name = strings.ToLower(w.styles[p.style].child("name").val())
	if w.docP != nil {
		p.pPr = append(p.pPr, w.docP)
	}
	if w.docR != nil {
		p.rPr = append(p.rPr, w.docR)
	}
	p.pPr, p.rPr = append(p.pPr, sc.pPr...), append(p.rPr, sc.rPr...)
	styled := pick(ch, "pPr")
	if s := styled; len(sc.pPr) > 0 && p.style == w.defaults["paragraph"] {
		// (the default style gives way to a table's)
		p.pPr = append(append(append([]*elem{}, p.pPr[:len(p.pPr)-len(sc.pPr)]...), s...), sc.pPr...)
	} else {
		p.pPr = append(p.pPr, styled...)
	}
	p.rPr = append(p.rPr, pick(ch, "rPr")...)
	chain := p.pPr
	if pr != nil {
		chain = append(chain[:len(chain):len(chain)], pr)
	}
	if np := last(chain, "numPr"); np != nil {
		id, _ := "", 0
		for i := len(chain) - 1; i >= 0 && id == ""; i-- {
			id = chain[i].at("numPr/numId").val()
		}
		p.lvl = -1
		for i := len(chain) - 1; i >= 0 && p.lvl < 0; i-- {
			if l := chain[i].at("numPr/ilvl"); l != nil {
				p.lvl = int(l.num("val", 0))
			}
		}
		n := w.nums[id]
		if p.lvl < 0 {
			p.lvl = 0
			if n != nil { // (a heading's level: the one that names its style)
				for i, l := range n.levels {
					if l.child("pStyle").val() == p.style && l != nil {
						p.lvl = i
					}
				}
			}
		}
		if n != nil && id != "0" && p.lvl < 9 && n.levels[p.lvl] != nil {
			p.num, p.numID = n, id
			if l := n.levels[p.lvl].child("pPr"); l != nil {
				// between the style's indents and the paragraph's own; a
				// style's own indents win over its list's
				at := len(p.pPr)
				if pr.child("numPr") == nil {
					for i, s := range p.pPr {
						if s.child("numPr") != nil {
							at = i
							break
						}
					}
				}
				p.pPr = append(p.pPr[:at:at], append([]*elem{l}, p.pPr[at:]...)...)
			}
		}
	}
	if pr != nil {
		p.pPr = append(p.pPr[:len(p.pPr):len(p.pPr)], pr)
	}
	ind := func(names ...string) float64 {
		for i := len(p.pPr) - 1; i >= 0; i-- {
			for _, n := range names {
				if v, ok := p.pPr[i].child("ind").get(n); ok {
					return twip(number(v, 0))
				}
			}
		}
		return 0
	}
	p.left, p.right = ind("left", "start"), ind("right", "end")
	for i := len(p.pPr) - 1; i >= 0; i-- {
		e := p.pPr[i].child("ind")
		if v, ok := e.get("hanging"); ok {
			p.indent = -twip(number(v, 0))
			break
		}
		if v, ok := e.get("firstLine"); ok {
			p.indent = twip(number(v, 0))
			break
		}
	}
	if p.left+p.right > sc.w-10 || p.left < -sc.run.Width || math.Abs(p.indent) > sc.run.Width {
		p.left, p.right, p.indent = 0, 0, 0 // (they leave no room for text)
	}
	p.contextual = toggle(p.pPr, "contextualSpacing")
	if b := last(p.pPr, "pBdr"); b != nil {
		for _, k := range b.kids {
			p.borders += k.name
			for _, a := range k.attrs {
				p.borders += a.name + a.val
			}
		}
		p.borders += f(p.left) + f(p.right)
	}
	p.frame = last(p.pPr, "framePr")
	return p
}

var headingName = regexp.MustCompile(`^heading ([1-6])$`)

func (w *word) paragraph(p, prev, next *para, sc *scope) []*html.Node {
	r := sc.run
	_, font, size := w.runCSS(append(p.rPr[:len(p.rPr):len(p.rPr)], p.lead()...), r)
	tag, css := "p", "position:static;font-weight:400;"
	if m := headingName.FindStringSubmatch(p.name); m != nil {
		tag = "h" + m[1]
	} else if p.name == "title" {
		tag = "h1"
	} else {
		css = ""
	}
	css += "font-size:" + r.u(size) + ";"

	// spacing: that between two paragraphs is the larger of theirs, as
	// margins collapse
	space := func(name string) float64 {
		if v, ok := prop(p.pPr, "spacing", name+"Autospacing"); ok && truth(v, false) {
			return pt(14)
		}
		if v, ok := propNum(p.pPr, "spacing", name); ok {
			return twip(v)
		}
		if v, ok := propNum(p.pPr, "spacing", name+"Lines"); ok {
			return v / 100 * 16
		}
		return 0
	}
	before, after := space("before"), space("after")
	if auto := func(name string) bool {
		v, ok := prop(p.pPr, "spacing", name+"Autospacing")
		return ok && truth(v, false)
	}; auto("before") || auto("after") {
		// as in HTML: none at the start of a cell or between list items
		same := func(q *para) bool { return q != nil && p.num != nil && q.num != nil && q.numID == p.numID }
		if auto("before") && (prev == nil || same(prev)) {
			before = 0
		}
		if auto("after") && (next == nil && sc.cell || same(next)) {
			after = 0
		}
	}
	if p.contextual && prev != nil && prev.style == p.style {
		before = 0
	}
	if p.contextual && next != nil && next.style == p.style {
		after = 0
	}
	line := lineOf(font)
	height := f(line)
	if v, ok := propNum(p.pPr, "spacing", "line"); ok && v > 0 {
		switch rule, _ := prop(p.pPr, "spacing", "lineRule"); rule {
		case "exact", "exactly":
			height = r.u(twip(v))
		case "atLeast":
			height = "max(" + r.u(twip(v)) + "," + f(line) + "em)"
		default:
			height = f(line * v / 240)
		}
	}
	css += "line-height:" + height + ";"

	pad := ""
	joined := func(q *para) bool { return q != nil && p.borders != "" && q.borders == p.borders }
	if b := last(p.pPr, "pBdr"); b != nil {
		for _, s := range []string{"top", "right", "bottom", "left"} {
			if s == "top" && joined(prev) || s == "bottom" && joined(next) {
				if s == "bottom" {
					if v := w.border(b.child("between"), r); v != "" {
						pad += "border-bottom:" + v + ";padding-bottom:" + r.u(pt(b.child("between").num("space", 0))) + ";"
						continue
					}
					// (the frame goes on through the space between)
					pad += "padding-bottom:" + r.u(after) + ";"
					after = 0
				}
				continue
			}
			if v := w.border(b.child(s), r); v != "" {
				at := pt(b.child(s).num("space", 0))
				pad += "border-" + s + ":" + v + ";padding-" + s + ":" + r.u(at) + ";"
				if s == "left" {
					p.left -= at
				} else if s == "right" {
					p.right -= at
				}
			}
		}
		if joined(prev) {
			before = 0
		}
	}
	css += pad
	css += "margin:" + r.u(before) + " " + r.u(p.right) + " " + r.u(after) + " " + r.u(p.left) + ";"
	if s := last(p.pPr, "shd"); s != nil {
		if c, ok := w.color(s, "fill", "themeFill"); ok {
			css += "background:" + c.css() + ";"
		}
	}
	rtl := toggle(p.pPr, "bidi")
	switch v, _ := prop(p.pPr, "jc", "val"); v {
	case "center":
		css += "text-align:center;"
	case "right", "end":
		if v == "right" && rtl {
			break
		}
		css += "text-align:end;"
	case "both", "distribute":
		css += "text-align:justify;"
	}
	if rtl {
		css += "direction:rtl;"
	}
	if toggle(p.pPr, "keepNext") && !sc.cell {
		css += "break-after:avoid;"
	}
	if toggle(p.pPr, "keepLines") {
		css += "break-inside:avoid;"
	}
	if k := last(p.pPr, "widowControl"); k != nil && !k.on() {
		css += "orphans:1;widows:1;"
	}
	breaks := ""
	if toggle(p.pPr, "pageBreakBefore") && !sc.cell {
		breaks = "break-before:column;"
	}

	c := &content{word: w, sc: sc, p: p, size: size}
	c.start()
	marker := w.marker(p, sc)
	if marker != nil {
		c.cur.AppendChild(marker)
	}
	c.walk(p.e.kids, nil)
	c.finish()
	var out []*html.Node
	for i, n := range c.lines {
		st := css + breaks
		if i > 0 || c.cut {
			// after a page or column break
			st += "break-before:column;margin-top:0;"
		} else if p.indent != 0 {
			st += "text-indent:" + r.u(p.indent) + ";"
		}
		if i+1 < len(c.lines) {
			st += "margin-bottom:0;"
		}
		el := node(tag, st+"white-space:pre-wrap;overflow-wrap:break-word;tab-size:"+r.u(w.tabStop)+";")
		for k := n.FirstChild; k != nil; k = n.FirstChild {
			n.RemoveChild(k)
			el.AppendChild(k)
		}
		if r.Columns > 1 && (i == 0 && breaks != "" || i < len(c.pages) && c.pages[i]) {
			set(el, "data-break", "")
		}
		w.tabs(el, p, sc)
		if !filled(el) {
			el.AppendChild(node("br", ""))
		}
		if i == 0 {
			for j := len(c.floats) - 1; j >= 0; j-- {
				el.InsertBefore(c.floats[j], el.FirstChild)
			}
		}
		out = append(out, el)
	}
	if fr := p.frame; fr != nil && (fr.attr("dropCap") == "drop" || fr.attr("dropCap") == "margin") {
		// beside the lines of the next paragraph
		for _, n := range out {
			addStyle(n, "float:left;margin:0 "+r.u(twip(fr.num("hSpace", 0)))+" 0 0")
		}
		return out
	} else if fr != nil && fr.attr("dropCap") == "" && fr.num("w", 0) > 0 {
		// a text frame
		x := node("div", "float:left;width:"+r.u(twip(fr.num("w", 0)))+";margin-right:"+r.u(twip(fr.num("hSpace", 0)))+";", out...)
		if fr.attr("xAlign") == "right" {
			addStyle(x, "float:right")
		}
		return []*html.Node{x}
	}
	return out
}

// lead returns the properties of the first text of a paragraph, or of its
// mark when it is empty: they give it its line height.
func (p *para) lead() []*elem {
	for _, k := range p.e.kids {
		if k.name == "r" && (k.child("t") != nil || k.child("tab") != nil) {
			if e := k.child("rPr"); e != nil {
				return []*elem{e}
			}
			return nil
		}
	}
	if e := p.e.at("pPr/rPr"); e != nil {
		return []*elem{e}
	}
	return nil
}

func filled(n *html.Node) bool {
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == html.TextNode && k.Data != "" || k.Data == "img" || k.Data == "br" || k.Data == "svg" || strings.Contains(styleOf(k), "inline-block") || filled(k) {
			return true
		}
	}
	return false
}

func styleOf(n *html.Node) string {
	for _, a := range n.Attr {
		if a.Key == "style" {
			return a.Val
		}
	}
	return ""
}

var levelText = regexp.MustCompile(`%[1-9]`)

// marker returns the number or bullet of a list item.
func (w *word) marker(p *para, sc *scope) *html.Node {
	if p.num == nil {
		return nil
	}
	l := p.num.levels[p.lvl]
	count := w.counts[p.num.abstract]
	if count == nil {
		count = make([]int, 9)
		for i := range count {
			count[i] = p.num.start[i] - 1
		}
		w.counts[p.num.abstract] = count
	}
	count[p.lvl]++
	for i := p.lvl + 1; i < 9; i++ {
		if v := p.num.levels[i].child("lvlRestart"); v == nil || v.val() != "0" {
			count[i] = p.num.start[i] - 1
		}
	}
	format := l.child("numFmt").val()
	chain := append(p.rPr[:len(p.rPr):len(p.rPr)], p.e.at("pPr/rPr"))
	if e := l.child("rPr"); e != nil {
		chain = append(chain, e)
	}
	s := l.child("lvlText").val()
	if format == "bullet" {
		s, _ = symbol(w.typeface(chain, "ascii"), s)
		if s == "" {
			s = "•"
		}
	} else {
		legal := l.child("isLgl").on()
		s = levelText.ReplaceAllStringFunc(s, func(m string) string {
			i := int(m[1] - '1')
			fm := p.num.levels[i].child("numFmt").val()
			if legal {
				fm = "decimal"
			}
			return counter(max(count[i], p.num.start[i]), fm)
		})
	}
	if s == "" {
		return nil
	}
	css, _, size := w.runCSS(chain, sc.run)
	css = strings.ReplaceAll(css, "text-decoration:underline;", "")
	switch l.child("suff").val() {
	case "nothing":
		return node("span", css, text(s))
	case "space":
		return node("span", css, text(s+" "))
	}
	// a tab: to the hanging indent, or the next stop
	width := -p.indent
	if width <= 0 {
		if t := stops(p); len(t) > 0 && t[0].at > p.left+p.indent {
			width = t[0].at - p.left - p.indent
		} else {
			width = max(24, math.Ceil(float64(len(s))*size*0.55/24)*24)
		}
	}
	css += "display:inline-block;text-indent:0;white-space:pre;text-align:start;min-width:" + sc.run.u(width) + ";"
	switch l.child("lvlJc").val() {
	case "right", "end":
		return node("span", "display:inline-block;text-indent:0;white-space:pre;min-width:"+sc.run.u(width)+";",
			node("span", css+"min-width:0;transform:translateX(-100%);", text(s)))
	}
	if est := float64(len([]rune(s))) * size * 0.6; est > width {
		s += " "
	}
	return node("span", css, text(s))
}

type stop struct {
	at     float64
	kind   string
	leader string
}

func stops(p *para) []stop {
	m := map[float64]stop{}
	for _, e := range p.pPr {
		for _, t := range e.child("tabs").children() {
			at := twip(t.num("pos", 0))
			if t.val() == "clear" {
				delete(m, at)
			} else if t.val() != "bar" {
				m[at] = stop{at, t.val(), t.attr("leader")}
			}
		}
	}
	var out []stop
	for _, s := range m {
		i := len(out)
		out = append(out, s)
		for ; i > 0 && out[i-1].at > s.at; i-- {
			out[i-1], out[i] = out[i], out[i-1]
		}
	}
	return out
}

// tabs lays out text with tab stops of its own. Each piece between two tabs
// becomes a box: to a left stop as wide as the way there, to a right or
// centered one at its side.
func (w *word) tabs(n *html.Node, p *para, sc *scope) {
	var lines [][]*html.Node
	var cur []*html.Node
	tabs := false
	for k := n.FirstChild; k != nil; k = n.FirstChild {
		n.RemoveChild(k)
		if tabs = tabs || isTab(k); k.Data == "br" && k.Type == html.ElementNode {
			lines, cur = append(lines, append(cur, k)), nil
			continue
		}
		cur = append(cur, k)
	}
	for i, l := range append(lines, cur) {
		if tabs {
			w.tabLine(n, l, p, sc, i > 0)
			continue
		}
		for _, k := range l {
			n.AppendChild(k)
		}
	}
}

// tabLine lays out a line, up to a line break in the text. next: it is not
// the first of the paragraph.
func (w *word) tabLine(n *html.Node, kids []*html.Node, p *para, sc *scope, next bool) {
	indent := p.indent
	if next {
		indent = 0
	}
	var end *html.Node
	if k := len(kids); k > 0 && kids[k-1].Data == "br" && kids[k-1].Type == html.ElementNode {
		end, kids = kids[k-1], kids[:k-1]
	}
	var pieces [][]*html.Node
	var cur []*html.Node
	tabs := 0
	for _, k := range kids {
		if isTab(k) {
			pieces, cur = append(pieces, cur), nil
			tabs++
			continue
		}
		cur = append(cur, k)
	}
	pieces = append(pieces, cur)
	put := func(to *html.Node, kids []*html.Node) {
		for _, k := range kids {
			to.AppendChild(k)
		}
	}
	all := stops(p)
	if tabs == 0 || tabs > 60 {
		for i, x := range pieces {
			if i > 0 {
				n.AppendChild(text("\t"))
			}
			put(n, x)
		}
		if end != nil {
			n.AppendChild(end)
		}
		return
	}
	r := sc.run
	inner := sc.w - p.right
	// where the text before the first tab starts
	at := p.left + indent
	var use []stop
	for _, s := range all {
		if s.at > at+0.5 {
			use = append(use, s)
		}
	}
	if indent < 0 || next && p.indent < 0 {
		// (a hanging indent is a stop)
		i := 0
		for i < len(use) && use[i].at < p.left-0.5 {
			i++
		}
		if i == len(use) || use[i].at > p.left+0.5 {
			use = append(use[:i:i], append([]stop{{p.left, "left", ""}}, use[i:]...)...)
		}
	}
	// text that is already past a stop takes the next one
	var to []stop
	pos := at
	for i := range tabs {
		pos += measure(pieces[i]) * r.Width / 100
		s := stop{at: (math.Floor(pos/w.tabStop+0.01) + 1) * w.tabStop, kind: "left"}
		for _, u := range use {
			if u.at > pos+0.5 {
				s = u
				break
			}
		}
		to = append(to, s)
		pos = s.at
	}
	aligned := false
	for _, s := range to {
		aligned = aligned || s.kind == "right" || s.kind == "end" || s.kind == "center" || s.kind == "decimal"
	}
	if !aligned {
		from := at
		for i, x := range pieces {
			if i == tabs {
				put(n, x)
				break
			}
			b := node("span", "display:inline-block;text-indent:0;white-space:pre;min-width:"+r.u(max(1, to[i].at-from))+";", x...)
			if to[i].leader != "" && to[i].leader != "none" {
				b = node("span", "display:inline-flex;text-indent:0;white-space:pre;min-width:"+r.u(max(1, to[i].at-from))+";", append(x, leader(to[i].leader))...)
			}
			if len(x) == 0 {
				b.AppendChild(text("\u200b"))
			}
			n.AppendChild(b)
			from = to[i].at
		}
		if end != nil {
			n.AppendChild(end)
		}
		return
	}
	// a line of boxes: what is centered or on the right gets its place
	// from the space around it
	line := node("span", "display:flex;text-indent:0;align-items:baseline;")
	from := at
	if at > p.left {
		addStyle(line, "margin-left:"+r.u(at-p.left))
	}
	if at < p.left {
		addStyle(line, "margin-left:"+r.u(at-p.left))
	}
	line.AppendChild(node("span", "min-width:0;", pieces[0]...))
	for i, s := range to {
		x := pieces[i+1]
		gap := leader(s.leader)
		switch s.kind {
		case "right", "end", "decimal":
			line.AppendChild(gap)
			line.AppendChild(node("span", "flex:none;max-width:80%;", x...))
			if i == len(to)-1 && s.at < inner-1 {
				line.AppendChild(node("span", "flex:none;width:"+r.u(inner-s.at)+";"))
			}
		case "center":
			w := measure(x) * r.Width / 100
			prev := line.LastChild
			addStyle(prev, "flex:none;box-sizing:border-box;width:"+r.u(max(0, s.at-from-w/2)))
			line.AppendChild(node("span", "flex:none;text-align:center;min-width:"+r.u(w)+";", x...))
			from = s.at + w/2
			continue
		default:
			prev := line.LastChild
			addStyle(prev, "flex:none;min-width:"+r.u(max(1, s.at-from)))
			line.AppendChild(node("span", "min-width:0;", x...))
		}
		from = s.at
	}
	n.AppendChild(line)
}

func isTab(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key == "data-tab" {
			return true
		}
	}
	return false
}

func leader(kind string) *html.Node {
	st := "flex:1;min-width:.5em;"
	switch kind {
	case "dot", "middleDot":
		st += "border-bottom:.08em dotted;margin:0 .2em;"
	case "hyphen":
		st += "border-bottom:.06em dashed;margin:0 .2em;"
	case "underscore", "heavy":
		st += "border-bottom:.06em solid;"
	}
	return node("span", st)
}

// measure estimates how wide text is, in the unit its size has.
func measure(kids []*html.Node) float64 {
	total := 0.0
	var walk func(n *html.Node, size float64)
	walk = func(n *html.Node, size float64) {
		if n.Type == html.TextNode {
			for _, c := range n.Data {
				switch {
				case c > 0x2e80:
					total += size
				case strings.ContainsRune("iljtf.,:;|' !()[]", c):
					total += size * 0.29
				case c >= 'A' && c <= 'Z' || c == 'm' || c == 'w':
					total += size * 0.67
				default:
					total += size * 0.52
				}
			}
			return
		}
		st := styleOf(n)
		if v := cssValue(st, "font-size"); strings.HasSuffix(v, "cqw") {
			size = number(strings.TrimSuffix(v, "cqw"), size)
		}
		if v := cssValue(st, "min-width"); strings.HasSuffix(v, "cqw") {
			total += number(strings.TrimSuffix(v, "cqw"), 0)
			return
		}
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			walk(k, size)
		}
	}
	for _, k := range kids {
		walk(k, 1.5)
	}
	return total
}

// content collects the text of a paragraph. A page break ends an element
// and starts another.
type content struct {
	*word
	sc     *scope
	p      *para
	size   float64
	lines  []*html.Node
	pages  []bool // the break before a line is one of pages
	cur    *html.Node
	into   *html.Node // a link in cur
	floats []*html.Node
	cut    bool // it starts with a break
	fields []*field
}

type field struct {
	code   string
	result bool
	link   string
}

func (c *content) start() { c.cur, c.into = node("span", ""), nil }

func (c *content) finish() { c.lines = append(c.lines, c.cur) }

func (c *content) add(n *html.Node) {
	if c.into != nil {
		c.into.AppendChild(n)
		return
	}
	for i := len(c.fields) - 1; i >= 0; i-- {
		if u := c.fields[i].link; u != "" && c.fields[i].result {
			a := node("a", "color:inherit;text-decoration:inherit;", n)
			set(a, "href", u)
			n = a
			break
		}
	}
	c.cur.AppendChild(n)
}

func (c *content) walk(kids []*elem, extra *elem) {
	for _, k := range kids {
		switch k.name {
		case "r":
			c.text(k)
		case "hyperlink":
			u := ""
			if r, ok := c.pack.relations(c.sc.part)[k.attr("r:id")]; ok && r.external {
				u = safeLink(r.target)
			} else if a := k.attr("anchor"); a != "" {
				u = "#" + bookmark(a)
			}
			if u == "" || c.into != nil {
				c.walk(k.kids, nil)
				continue
			}
			a := node("a", "color:inherit;text-decoration:inherit;")
			set(a, "href", u)
			// (a tab in a link splits it: tabs are the paragraph's)
			c.into = a
			c.walk(k.kids, nil)
			c.into = nil
			for _, n := range splitTabs(a) {
				c.cur.AppendChild(n)
			}
		case "ins", "moveTo", "smartTag", "customXml", "dir", "bdo":
			c.walk(k.kids, nil)
		case "sdt":
			c.walk(k.child("sdtContent").children(), nil)
		case "fldSimple":
			if s, ok := c.fieldText(k.attr("instr")); ok {
				var pr *elem
				if r := k.child("r"); r != nil {
					pr = r.child("rPr")
				}
				css, _, _ := c.runCSS(c.chain(pr), c.sc.run)
				c.add(node("span", css, text(s)))
			} else {
				c.walk(k.kids, nil)
			}
		case "bookmarkStart":
			if name := k.attr("name"); name != "" && name != "_GoBack" && c.sc.page == 0 {
				a := node("span", "")
				set(a, "id", bookmark(name))
				c.cur.AppendChild(a)
			}
		case "m:oMath", "m:oMathPara":
			c.add(mathNode(k))
		}
	}
}

// splitTabs returns a link as one link for each piece between tabs.
func splitTabs(a *html.Node) []*html.Node {
	out := []*html.Node{}
	next := func() *html.Node {
		n := &html.Node{Type: a.Type, Data: a.Data, DataAtom: a.DataAtom, Attr: append([]html.Attribute(nil), a.Attr...)}
		out = append(out, n)
		return n
	}
	var cur *html.Node
	for k := a.FirstChild; k != nil; k = a.FirstChild {
		a.RemoveChild(k)
		if isTab(k) {
			out = append(out, k)
			cur = nil
			continue
		}
		if cur == nil {
			cur = next()
		}
		cur.AppendChild(k)
	}
	return out
}

func bookmark(name string) string { return "bookmark=" + clean(name) }

func (c *content) chain(pr *elem) []*elem {
	out := c.p.rPr[:len(c.p.rPr):len(c.p.rPr)]
	if s := pr.child("rStyle").val(); s != "" {
		out = append(out, pick(c.word.chain(s), "rPr")...)
	}
	if pr != nil {
		out = append(out, pr)
	}
	return out
}

func (c *content) fieldText(code string) (string, bool) {
	f := strings.Fields(code)
	if len(f) == 0 {
		return "", false
	}
	if c.sc.page > 0 {
		switch strings.ToUpper(f[0]) {
		case "PAGE":
			return counter(c.sc.page, c.sc.run.format), true
		case "NUMPAGES", "SECTIONPAGES":
			return strconv.Itoa(c.sc.total), true
		}
	}
	return "", false
}

func (c *content) text(e *elem) {
	pr := e.child("rPr")
	for _, k := range e.kids {
		switch k.name {
		case "fldChar":
			switch k.attr("fldCharType") {
			case "begin":
				c.fields = append(c.fields, &field{})
			case "separate", "end":
				if len(c.fields) == 0 {
					continue
				}
				f := c.fields[len(c.fields)-1]
				if !f.result {
					f.result = true
					if s, ok := c.fieldText(f.code); ok {
						css, _, _ := c.runCSS(c.chain(pr), c.sc.run)
						c.add(node("span", css, text(s)))
						f.code = "-"
					} else if p := strings.Fields(f.code); len(p) > 1 && strings.EqualFold(p[0], "HYPERLINK") {
						if p[1] == `\l` && len(p) > 2 {
							f.link = "#" + bookmark(strings.Trim(p[2], `"`))
						} else {
							f.link = safeLink(strings.Trim(p[1], `"`))
						}
					}
				}
				if k.attr("fldCharType") == "end" {
					c.fields = c.fields[:len(c.fields)-1]
				}
			}
			continue
		case "instrText":
			if n := len(c.fields); n > 0 && !c.fields[n-1].result {
				c.fields[n-1].code += k.text
			}
			continue
		}
		hide := false
		for _, f := range c.fields {
			hide = hide || !f.result || f.code == "-"
		}
		if hide {
			continue
		}
		chain := c.chain(pr)
		if toggle(chain, "vanish") {
			continue
		}
		run := func(kids ...*html.Node) *html.Node {
			css, _, _ := c.runCSS(chain, c.sc.run)
			// (an exact line height is the paragraph's)
			if v, _ := prop(c.p.pPr, "spacing", "line"); v != "" {
				rule, _ := prop(c.p.pPr, "spacing", "lineRule")
				if rule == "exact" || rule == "atLeast" {
					css = strings.Replace(css, "line-height:"+cssValue(css, "line-height")+";", "", 1)
				} else if l := number(cssValue(css, "line-height"), 0); l > 0 {
					css = strings.Replace(css, "line-height:"+cssValue(css, "line-height")+";", "line-height:"+f(l*number(v, 240)/240)+";", 1)
				}
			}
			return node("span", css, kids...)
		}
		switch k.name {
		case "t":
			s := k.text
			if to, ok := symbol(c.typeface(chain, "ascii"), s); ok {
				s = to
			}
			c.add(run(text(s)))
		case "sym":
			if n, err := strconv.ParseUint(k.attr("char"), 16, 32); err == nil {
				s, _ := symbol(k.attr("font"), string(rune(n)))
				c.add(run(text(s)))
			}
		case "tab", "ptab":
			t := node("span", "")
			set(t, "data-tab", "")
			c.add(t)
		case "noBreakHyphen":
			c.add(run(text("\u2011")))
		case "softHyphen":
			c.add(run(text("\u00ad")))
		case "cr":
			c.add(node("br", ""))
		case "br":
			switch t := k.attr("type"); {
			case (t == "page" || t == "column") && !c.sc.cell && c.sc.page == 0:
				if !filled(c.cur) && len(c.lines) == 0 && len(c.floats) == 0 {
					c.cut, c.pages = true, []bool{t == "page"}
				} else {
					if len(c.pages) == 0 {
						c.pages = []bool{false}
					}
					c.finish()
					c.pages = append(c.pages, t == "page")
				}
				c.start()
			default:
				b := node("br", "")
				if t == "textWrapping" && k.attr("clear") != "" && k.attr("clear") != "none" {
					b = node("br", "clear:both;")
				}
				c.add(b)
			}
		case "footnoteReference", "endnoteReference":
			kind := map[string]string{"footnoteReference": "footnotes", "endnoteReference": "endnotes"}[k.name]
			n := c.notes[kind][k.attr("id")]
			if n == nil || c.sc.page > 0 {
				continue
			}
			c.noteCount++
			num := strconv.Itoa(c.noteCount)
			a := node("a", "color:inherit;text-decoration:none;", text(num))
			set(a, "href", "#note="+num)
			set(a, "id", "note-ref="+num)
			c.add(node("sup", "font-size:.65em;line-height:0;", a))
			c.note(n, kind, num)
		case "ruby":
			rb := node("ruby", "")
			for _, x := range k.child("rubyBase").list("r") {
				css, _, _ := c.runCSS(c.chain(x.child("rPr")), c.sc.run)
				rb.AppendChild(node("span", css, text(x.child("t").textOr(""))))
			}
			rt := node("rt", "")
			for _, x := range k.child("rt").list("r") {
				css, _, _ := c.runCSS(c.chain(x.child("rPr")), c.sc.run)
				rt.AppendChild(node("span", css, text(x.child("t").textOr(""))))
			}
			rb.AppendChild(rt)
			c.add(rb)
		case "drawing":
			for _, d := range k.kids {
				c.drawing(d)
			}
		case "pict", "object":
			c.vml(k)
		}
	}
}

// note adds a footnote or an endnote to those after the text.
func (c *content) note(e *elem, kind, num string) {
	w := c.word
	sc := *c.sc
	sc.part = w.pack.related(w.main, kind)
	sc.cell = true
	run := c.sc.run
	kids := w.blocks(e.kids, &sc)
	mark := node("a", "color:inherit;text-decoration:none;", text(num+" "))
	set(mark, "href", "#note-ref="+num)
	if len(kids) > 0 {
		kids[0].InsertBefore(node("sup", "font-size:.65em;line-height:0;", mark), kids[0].FirstChild)
	}
	st := ""
	if len(w.noteList) == 0 {
		w.noteList = append(w.noteList, node("div", "width:33%;border-top:1px solid;margin:"+run.u(16)+" 0 "+run.u(6)+";break-after:avoid;"))
	}
	n := node("div", st, kids...)
	set(n, "id", "note="+num)
	w.noteList = append(w.noteList, n)
}

func (c *content) canvas() *canvas {
	r := c.sc.run
	return &canvas{doc: c.Document, part: c.sc.part, pal: c.pal, u: r.u, styles: func(*elem) []*elem { return nil },
		block: func(e *elem, w float64) []*html.Node {
			sc := *c.sc
			sc.w, sc.cell = w, true
			return c.word.blocks(e.kids, &sc)
		}}
}

func (c *content) drawing(e *elem) {
	d := c.canvas()
	r := c.sc.run
	w, h := emu(e.child("extent").num("cx", 0)), emu(e.child("extent").num("cy", 0))
	if w > 20000 || h > 20000 {
		return
	}
	data := e.at("graphic/graphicData")
	var kids []*html.Node
	for _, k := range data.children() {
		switch k.name {
		case "pic", "wsp":
			x, _ := frameOf(k.at("spPr/xfrm"))
			fr := frame{0, 0, w, h, x.rot, x.flipH, x.flipV}
			if a := math.Mod(math.Abs(x.rot), 180); a > 45 && a < 135 {
				fr.x, fr.y, fr.w, fr.h = (w-h)/2, (h-w)/2, h, w
			}
			if k.name == "pic" {
				kids = append(kids, node("div", d.place(fr), d.picIn(k, fr)...))
				continue
			}
			setFrame(k.at("spPr/xfrm"), fr)
			if n := d.sp(k, group{}, nil); n != nil {
				kids = append(kids, n)
			}
		case "wgp", "wpc":
			t := &elem{name: "t", kids: []*elem{k}}
			if x := k.at("grpSpPr/xfrm"); x != nil {
				fr, _ := frameOf(x)
				fr.x, fr.y, fr.w, fr.h = 0, 0, w, h
				setFrame(x, fr)
				kids = append(kids, d.tree(t, group{}, nil)...)
			} else {
				kids = append(kids, d.tree(k, group{}, nil)...)
			}
		default:
			kids = append(kids, d.graphic(data, w, h)...)
		}
	}
	if len(kids) == 0 {
		return
	}
	if alt := e.child("docPr").attr("descr"); alt != "" {
		for _, k := range kids {
			if img := findTag(k, "img"); img != nil {
				for i := range img.Attr {
					if img.Attr[i].Key == "alt" {
						img.Attr[i].Val = clean(alt)
					}
				}
			}
		}
	}
	size := "width:" + r.u(w) + ";height:" + r.u(h) + ";"
	if e.name == "inline" {
		c.add(node("span", "display:inline-block;position:relative;text-indent:0;white-space:normal;vertical-align:baseline;line-height:normal;"+size, kids...))
		return
	}
	// an anchored drawing
	ph, pv := e.child("positionH"), e.child("positionV")
	margin := func(k string) float64 { return emu(e.num(k, 0)) }
	from, room := 0.0, c.sc.w // relative to the column
	switch ph.attr("relativeFrom") {
	case "page":
		from, room = -r.Left, r.Width
	case "leftMargin", "insideMargin":
		from, room = -r.Left, r.Left
	case "rightMargin", "outsideMargin":
		from, room = r.Width-r.Left-r.Right, r.Right
	}
	x := from + emu(ph.child("posOffset").numText())
	switch ph.child("align").textOr("") {
	case "center":
		x = from + (room-w)/2
	case "right", "outside":
		x = from + room - w
	}
	fromV, roomV, onPage := 0.0, 0.0, true
	switch pv.attr("relativeFrom") {
	case "page":
		roomV = r.Height
	case "margin":
		fromV, roomV = r.Top, r.Height-r.Top-r.Bottom
	case "topMargin":
		roomV = r.Top
	case "bottomMargin":
		fromV, roomV = r.Height-r.Bottom, r.Bottom
	default:
		onPage = false
	}
	y := fromV + emu(pv.child("posOffset").numText())
	switch pv.child("align").textOr("") {
	case "center":
		y = fromV + (roomV-h)/2
	case "bottom", "outside":
		y = fromV + roomV - h
	}
	wrap := ""
	for _, k := range e.kids {
		if strings.HasPrefix(k.name, "wrap") {
			wrap = k.name
		}
	}
	base := "display:block;text-indent:0;white-space:normal;line-height:normal;text-align:left;" + size
	x0 := x - c.p.left // (in the paragraph)
	if c.sc.cell && onPage {
		y, onPage = 0, false // (a cell is not at a known place of the page)
	}
	if onPage && wrap != "" && wrap != "wrapNone" && c.sc.page == 0 && w < 0.9*r.Width {
		// Text has to go around it: it stays with its paragraph.
		y, onPage = 0, false
	}
	inText := !onPage
	switch {
	case (wrap == "wrapSquare" || wrap == "wrapTight" || wrap == "wrapThrough") && inText:
		st := base + "position:relative;"
		top := max(0, y)
		if x+w/2 < c.sc.w/2 {
			st += "float:left;margin:" + r.u(top) + " " + r.u(margin("distR")) + " " + r.u(margin("distB")) + " " + r.u(x0) + ";"
		} else {
			st += "float:right;margin:" + r.u(top) + " " + r.u(c.sc.w-x-w-c.p.right) + " " + r.u(margin("distB")) + " " + r.u(margin("distL")) + ";"
		}
		c.floats = append(c.floats, node("span", st, kids...))
	case wrap == "wrapTopAndBottom" && inText:
		c.floats = append(c.floats, node("span", base+"position:relative;margin:"+r.u(max(0, y)+margin("distT"))+" 0 "+r.u(margin("distB"))+" "+r.u(x0)+";", kids...))
	default:
		z := "1"
		if e.flag("behindDoc") {
			z = "-1"
		}
		st := base + "position:absolute;z-index:" + z + ";"
		n := node("span", st, kids...)
		if onPage && !c.sc.cell {
			// the page is known after layout; the browser sets the top
			addStyle(n, "left:"+r.u(r.Left+x))
			r.Anchored = append(r.Anchored, Anchored{n, y})
		} else {
			switch {
			case c.sc.page > 0:
				addStyle(n, "margin-top:"+r.u(y)+";left:"+r.u(x))
			case !c.sc.cell && r.Columns == 1:
				addStyle(n, "margin-top:"+r.u(y)+";left:"+r.u(r.Left+x))
			default:
				addStyle(n, "margin:"+r.u(y)+" 0 0 "+r.u(x0))
			}
		}
		c.floats = append(c.floats, n)
	}
}

func setFrame(x *elem, fr frame) {
	v := func(x float64) string { return strconv.FormatFloat(x*9525, 'f', 0, 64) }
	for _, c := range x.children() {
		switch c.name {
		case "off":
			c.attrs = []attr{{"x", v(fr.x)}, {"y", v(fr.y)}}
		case "ext":
			c.attrs = []attr{{"cx", v(fr.w)}, {"cy", v(fr.h)}}
		}
	}
}

// vml shows the pictures and text boxes of the format before DrawingML.
func (c *content) vml(e *elem) {
	r := c.sc.run
	for _, s := range e.kids {
		if s.name == "group" {
			c.vml(s)
			continue
		}
		var w, h float64
		for d := range strings.SplitSeq(s.attr("style"), ";") {
			k, v, _ := strings.Cut(d, ":")
			switch strings.TrimSpace(k) {
			case "width":
				w = length(v)
			case "height":
				h = length(v)
			}
		}
		if w <= 0 || h <= 0 || w > 8000 || h > 8000 {
			continue
		}
		size := "display:inline-block;position:relative;text-indent:0;white-space:normal;line-height:normal;width:" + r.u(w) + ";height:" + r.u(h) + ";"
		if im := s.child("imagedata"); im != nil {
			if src := c.image(c.sc.part, im.attr("r:id")); src != "" {
				n := node("img", size)
				set(n, "src", src)
				set(n, "alt", clean(im.attr("title")))
				c.add(n)
			} else {
				c.add(node("span", size+"box-sizing:border-box;border:1px solid #bbb;background:#f3f3f3;"))
			}
		}
		if t := s.at("textbox/txbxContent"); t != nil {
			c.add(node("span", size, c.canvas().block(t, w)...))
		}
	}
}

func length(s string) float64 {
	s = strings.TrimSpace(s)
	for unit, k := range map[string]float64{"pt": 96.0 / 72, "in": 96, "cm": 96 / 2.54, "mm": 9.6 / 2.54, "px": 1} {
		if v, ok := strings.CutSuffix(s, unit); ok {
			return number(v, 0) * k
		}
	}
	return number(s, 0) / 9525
}

// table returns a table. Its columns are as wide as the grid says.
func (w *word) table(t *elem, sc *scope) []*html.Node {
	r := sc.run
	pr := t.child("tblPr")
	style := pr.child("tblStyle").val()
	if style == "" {
		style = w.defaults["table"]
	}
	ch := w.chain(style)
	props := append(pick(ch, "tblPr"), pr)
	var rows []*elem
	var walk func(kids []*elem)
	walk = func(kids []*elem) {
		for _, k := range kids {
			switch k.name {
			case "tr":
				rows = append(rows, k)
			case "sdt":
				walk(k.child("sdtContent").children())
			case "ins", "customXml":
				walk(k.kids)
			}
		}
	}
	walk(t.kids)
	var grid []float64
	for _, c := range t.child("tblGrid").list("gridCol") {
		grid = append(grid, twip(c.num("w", 0)))
	}
	cellsOf := func(tr *elem) []*elem {
		var out []*elem
		var walk func(kids []*elem)
		walk = func(kids []*elem) {
			for _, k := range kids {
				if k.name == "tc" {
					out = append(out, k)
				} else if k.name == "sdt" {
					walk(k.child("sdtContent").children())
				}
			}
		}
		walk(tr.kids)
		return out
	}
	// where the cells are in the grid
	type cell struct {
		e      *elem
		c, n   int
		rows   int
		hidden bool
	}
	table := make([][]*cell, len(rows))
	for i, tr := range rows {
		c := int(tr.at("trPr/gridBefore").num("val", 0))
		for _, e := range cellsOf(tr) {
			k := &cell{e: e, c: c, n: int(max(1, min(200, e.at("tcPr/gridSpan").num("val", 1)))), rows: 1}
			if m := e.at("tcPr/vMerge"); m != nil && m.val() != "restart" && i > 0 {
				for j := i - 1; j >= 0 && !k.hidden; j-- {
					found := false
					for _, up := range table[j] {
						if up.c == k.c {
							found = true
							if !up.hidden {
								up.rows, k.hidden = i-j+1, true
							}
						}
					}
					if !found {
						break
					}
				}
			}
			table[i] = append(table[i], k)
			c += k.n
		}
		for len(grid) < c && len(grid) < 400 {
			grid = append(grid, 0)
		}
	}
	// widths of cells win where the grid has none
	for _, row := range table {
		for _, k := range row {
			if tw := k.e.at("tcPr/tcW"); k.n == 1 && k.c < len(grid) && grid[k.c] == 0 && tw.attr("type") == "dxa" {
				grid[k.c] = twip(tw.num("w", 0))
			}
		}
	}
	total := 0.0
	for i := range grid {
		if grid[i] <= 0 {
			grid[i] = max(20, sc.w/float64(len(grid)))
		}
		total += grid[i]
	}
	if tw := last(props, "tblW"); tw.attr("type") == "pct" {
		k := tw.num("w", 5000) / 5000
		if strings.HasSuffix(tw.attr("w"), "%") {
			k = tw.num("w", 0) / 1e5
		}
		if k > 0 && total > 0 {
			k = k * sc.w / total
			for i := range grid {
				grid[i] *= k
			}
			total *= k
		}
	}
	mar := func(chain []*elem, name string, sides ...string) (float64, bool) {
		for i := len(chain) - 1; i >= 0; i-- {
			for _, s := range sides {
				if e := chain[i].child(name).child(s); e != nil {
					return twip(e.num("w", 0)), true
				}
			}
		}
		return 0, false
	}
	padL, ok := mar(props, "tblCellMar", "left", "start")
	if !ok {
		padL = twip(108)
	}
	padR, ok := mar(props, "tblCellMar", "right", "end")
	if !ok {
		padR = twip(108)
	}
	padT, _ := mar(props, "tblCellMar", "top")
	padB, _ := mar(props, "tblCellMar", "bottom")
	look := last(props, "tblLook")
	flag := func(name string, bit int64) bool {
		if v, ok := look.get(name); ok {
			return truth(v, false)
		}
		n, _ := strconv.ParseInt(look.val(), 16, 32)
		return n&bit != 0
	}
	firstRow, lastRow, firstCol, lastCol := flag("firstRow", 0x20), flag("lastRow", 0x40), flag("firstColumn", 0x80), flag("lastColumn", 0x100)
	hBand, vBand := !flag("noHBand", 0x200), !flag("noVBand", 0x400)
	band := int(max(1, last(props, "tblStyleRowBandSize").num("val", 1)))
	var cond []*elem // the conditional parts of the styles
	for _, s := range ch {
		cond = append(cond, s.list("tblStylePr")...)
	}

	group := node("colgroup", "")
	for _, g := range grid {
		group.AppendChild(node("col", "width:"+r.u(g)+";"))
	}
	head, body := node("thead", ""), node("tbody", "")
	for i, tr := range rows {
		var own []*elem
		if e := tr.child("tblPrEx"); e != nil {
			own = append(own, e)
		}
		tprops := append(props[:len(props):len(props)], own...)
		st := ""
		exact := 0.0
		if h := tr.at("trPr/trHeight"); h != nil {
			st = "height:" + r.u(twip(h.num("val", 0))) + ";"
			if h.attr("hRule") == "exact" {
				exact = twip(h.num("val", 0))
			}
		}
		if tr.at("trPr/cantSplit").on() {
			st += "break-inside:avoid;"
		}
		row := node("tr", st)
		if n := int(tr.at("trPr/gridBefore").num("val", 0)); n > 0 {
			x := node("td", "border:0;padding:0;")
			set(x, "colspan", strconv.Itoa(n))
			row.AppendChild(x)
		}
		for _, k := range table[i] {
			if k.hidden {
				continue
			}
			on := map[string]bool{"wholeTable": true}
			bi := i
			if firstRow {
				bi--
			}
			if hBand && bi >= 0 {
				on[map[bool]string{true: "band1Horz", false: "band2Horz"}[bi/band%2 == 0]] = true
			}
			bc := k.c
			if firstCol {
				bc--
			}
			if vBand && bc >= 0 {
				on[map[bool]string{true: "band1Vert", false: "band2Vert"}[bc%2 == 0]] = true
			}
			top, bottom := i == 0, i+k.rows >= len(rows)
			left, right := k.c == 0, k.c+k.n >= len(grid)
			on["firstCol"], on["lastCol"] = firstCol && left, lastCol && right
			on["firstRow"], on["lastRow"] = firstRow && top, lastRow && bottom
			on["nwCell"], on["neCell"] = firstRow && firstCol && top && left, firstRow && lastCol && top && right
			on["swCell"], on["seCell"] = lastRow && firstCol && bottom && left, lastRow && lastCol && bottom && right
			var parts []*elem
			for _, name := range []string{"wholeTable", "band1Vert", "band2Vert", "band1Horz", "band2Horz", "firstCol", "lastCol", "firstRow", "lastRow", "nwCell", "neCell", "swCell", "seCell"} {
				for _, e := range cond {
					if on[name] && e.attr("type") == name {
						parts = append(parts, e)
					}
				}
			}
			tc := k.e.child("tcPr")
			tcs := append(pick(ch, "tcPr"), pick(parts, "tcPr")...)
			if tc != nil {
				tcs = append(tcs, tc)
			}
			css := "box-sizing:border-box;"
			side := func(name string, edge bool, alt ...string) {
				inner := map[string]string{"top": "insideH", "bottom": "insideH", "left": "insideV", "right": "insideV"}[name]
				var b *elem
				use := func(e *elem, edge bool) {
					n := inner
					if edge {
						n = name
					}
					x := e.child(n)
					if x == nil && edge && len(alt) > 0 {
						x = e.child(alt[0])
					}
					if x != nil {
						b = x
					}
				}
				for _, p := range tprops {
					use(p.child("tblBorders"), edge)
				}
				for _, p := range parts {
					e := p.at("tcPr/tcBorders")
					t := p.attr("type")
					// (a part's outer borders are around all its cells)
					out := edge || name == "top" && strings.HasSuffix(t, "Row") || name == "bottom" && strings.HasSuffix(t, "Row") ||
						(name == "left" || name == "right") && strings.HasSuffix(t, "Col") || (name == "top" || name == "bottom") && strings.HasSuffix(t, "Horz")
					use(e, out)
				}
				use(tc.child("tcBorders"), true)
				if v := w.border(b, r); v != "" {
					css += "border-" + name + ":" + v + ";"
				}
			}
			side("top", top)
			side("right", right, "end")
			side("bottom", bottom)
			side("left", left, "start")
			pad := func(def float64, sides ...string) string {
				if v, ok := mar(tcs, "tcMar", sides...); ok {
					return r.u(v)
				}
				return r.u(def)
			}
			css += "padding:" + pad(padT, "top") + " " + pad(padR, "right", "end") + " " + pad(padB, "bottom") + " " + pad(padL, "left", "start") + ";"
			if s := last(tcs, "shd"); s != nil {
				if c, ok := w.color(s, "fill", "themeFill"); ok {
					css += "background:" + c.css() + ";"
				}
			} else if s := last(tprops, "shd"); s != nil {
				if c, ok := w.color(s, "fill", "themeFill"); ok {
					css += "background:" + c.css() + ";"
				}
			}
			switch last(tcs, "vAlign").val() {
			case "center":
				css += "vertical-align:middle;"
			case "bottom":
				css += "vertical-align:bottom;"
			default:
				css += "vertical-align:top;"
			}
			switch last(tcs, "textDirection").val() {
			case "tbRl", "tbRlV", "rl":
				css += "writing-mode:vertical-rl;"
			case "btLr", "lr":
				css += "writing-mode:sideways-lr;"
			}
			in := *sc
			in.cell = true
			in.pPr = append(pick(ch, "pPr"), pick(parts, "pPr")...)
			in.rPr = append(pick(ch, "rPr"), pick(parts, "rPr")...)
			in.w = -padL - padR
			for c := k.c; c < k.c+k.n && c < len(grid); c++ {
				in.w += grid[c]
			}
			in.w = max(8, in.w)
			kids := w.blocks(k.e.kids, &in)
			if exact > 0 && k.rows == 1 {
				kids = []*html.Node{node("div", "overflow:hidden;height:"+r.u(max(1, exact-padT-padB))+";", kids...)}
			}
			td := node("td", css, kids...)
			if k.n > 1 {
				set(td, "colspan", strconv.Itoa(k.n))
			}
			if k.rows > 1 {
				set(td, "rowspan", strconv.Itoa(k.rows))
			}
			row.AppendChild(td)
		}
		if tr.at("trPr/tblHeader").on() && body.FirstChild == nil {
			head.AppendChild(row)
		} else {
			body.AppendChild(row)
		}
	}
	mode := "fixed"
	if last(props, "tblLayout").attr("type") != "fixed" {
		mode = "auto" // columns grow for long words
	}
	st := "border-collapse:collapse;table-layout:" + mode + ";font-size:" + r.u(pt(10)) + ";width:" + r.u(total) + ";"
	if s := last(props, "tblCellSpacing"); s != nil && s.num("w", 0) > 0 {
		st = strings.Replace(st, "collapse;", "separate;border-spacing:"+r.u(2*twip(s.num("w", 0)))+";", 1)
	}
	shift := twip(last(props, "tblInd").num("w", 0))
	if w.oldTables && !sc.cell {
		shift -= padL
	}
	if fl := pr.child("tblpPr"); fl != nil && total < sc.w*0.8 && !sc.cell {
		side := "left"
		if fl.attr("tblpXSpec") == "right" || twip(fl.num("tblpX", 0)) > sc.w/2 {
			side = "right"
		}
		st += "float:" + side + ";margin:0 " + r.u(twip(fl.num("rightFromText", 0))) + " " + r.u(twip(fl.num("bottomFromText", 0))) + " " + r.u(twip(fl.num("leftFromText", 0))) + ";"
	} else {
		switch v, _ := prop(props, "jc", "val"); v {
		case "center":
			st += "margin:0 auto;"
			if total > sc.w {
				st += "margin-left:" + r.u((sc.w-total)/2) + ";"
			}
		case "right", "end":
			st += "margin:0 0 0 auto;"
		default:
			st += "margin:0 0 0 " + r.u(shift) + ";"
		}
	}
	if pr.child("bidiVisual").on() {
		st += "direction:rtl;"
	}
	n := node("table", st, group)
	if head.FirstChild != nil {
		n.AppendChild(head)
	}
	n.AppendChild(body)
	return []*html.Node{n}
}
