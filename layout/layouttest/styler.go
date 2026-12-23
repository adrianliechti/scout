// Package layouttest is a minimal CSS styler for tests, benchmarks and
// tools: a user-agent sheet of tag defaults, <style> rules with simple
// selectors (tag, .class, #id, and compounds of them; descendant
// combinators) and style attributes, with inheritance. It is not a CSS
// engine: the browser supplies real computed styles.
package layouttest

import (
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// Styler computes styles for a parsed document.
type Styler struct {
	rules  []rule
	styles map[*html.Node]*layout.Style
	pseudo map[*html.Node]map[string]*layout.Style
	VW, VH float64
}

// Faces are fonts tests load, as web fonts, by family name (lower case):
// a font-family whose first family has one sets the style's Face.
var Faces = map[string]*font.Font{}

type rule struct {
	sel   [][]simpleSel // descendant chain, last is the subject
	decls []decl
	spec  int
	order int
}

type simpleSel struct {
	tag, id string
	classes []string
	pseudo  string
}

type decl struct{ name, value string }

// Parse parses an HTML document and returns it with a styler for it.
func Parse(src string) (*html.Node, *Styler) {
	doc, err := htmlparse.Parse(strings.NewReader(src))
	if err != nil {
		panic(err)
	}
	return doc, New(doc)
}

// New returns a styler for a document, reading its <style> elements.
func New(doc *html.Node) *Styler {
	s := &Styler{styles: map[*html.Node]*layout.Style{}, pseudo: map[*html.Node]map[string]*layout.Style{}, VW: 1280, VH: 720}
	s.addSheet(uaSheet, -1000000)
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "style" && n.FirstChild != nil {
			s.addSheet(n.FirstChild.Data, 0)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return s
}

const uaSheet = `
html, body, div, p, section, header, footer, nav, article, main, aside, form, h1, h2, h3, h4, h5, h6, ul, ol, dl, dt, dd,
blockquote, figure, figcaption, pre, address, center, hr, fieldset, legend, details, summary, menu, dialog { display: block }
head, script, style, title, meta, link, template, noscript, base { display: none }
li { display: list-item }
body { margin: 8px }
p, ul, ol, dl, blockquote, figure, pre { margin-top: 1em; margin-bottom: 1em }
h1 { font-size: 2em; margin-top: 0.67em; margin-bottom: 0.67em; font-weight: bold }
h2 { font-size: 1.5em; margin-top: 0.83em; margin-bottom: 0.83em; font-weight: bold }
h3 { font-size: 1.17em; margin-top: 1em; margin-bottom: 1em; font-weight: bold }
h4 { font-weight: bold; margin-top: 1.33em; margin-bottom: 1.33em }
h5 { font-size: 0.83em; font-weight: bold; margin-top: 1.67em; margin-bottom: 1.67em }
h6 { font-size: 0.67em; font-weight: bold; margin-top: 2.33em; margin-bottom: 2.33em }
ul, ol, menu { padding-left: 40px }
ul { list-style-type: disc }
ol { list-style-type: decimal }
blockquote, figure { margin-left: 40px; margin-right: 40px }
dd { margin-left: 40px }
pre, code, kbd, samp, tt { font-family: monospace }
pre { white-space: pre; font-size: 13px }
code, kbd, samp, tt { font-size: 13px }
b, strong, th { font-weight: bold }
i, em, cite, var, dfn { font-style: italic }
center { text-align: center }
a { color: #0000ee; text-decoration: underline }
sub { vertical-align: sub; font-size: 13.333px }
sup { vertical-align: super; font-size: 13.333px }
small { font-size: 13.333px }
table { display: table; border-spacing: 2px; border-collapse: separate }
thead { display: table-header-group; vertical-align: middle }
tbody { display: table-row-group; vertical-align: middle }
tfoot { display: table-footer-group; vertical-align: middle }
tr { display: table-row; vertical-align: middle }
td, th { display: table-cell; padding: 1px; vertical-align: middle }
caption { display: table-caption; text-align: center }
col { display: table-column }
colgroup { display: table-column-group }
hr { border: 1px inset gray; margin-top: 8px; margin-bottom: 8px }
input, select, textarea, button { display: inline-block; font-size: 13.333px; font-family: Arial }
input { padding: 1px 2px; border: 2px inset #767676 }
input[checkbox], input[radio] { padding: 0; border: 0; margin: 3px 3px 3px 4px }
input[submit], input[reset], input[button] { padding: 1px 6px; border: 2px outset #767676; background-color: #efefef }
textarea { padding: 2px; border: 1px solid #767676; font-family: monospace }
select { border: 1px solid #767676 }
button { padding: 1px 6px; border: 2px outset #767676; text-align: center; background-color: #efefef }
iframe { border: 2px inset #767676 }
img, video, canvas, svg, iframe, embed, object { display: inline }
`

func (s *Styler) addSheet(css string, base int) {
	// strip comments
	for {
		i := strings.Index(css, "/*")
		if i < 0 {
			break
		}
		j := strings.Index(css[i+2:], "*/")
		if j < 0 {
			css = css[:i]
			break
		}
		css = css[:i] + css[i+2+j+2:]
	}
	for {
		i := strings.IndexByte(css, '{')
		if i < 0 {
			return
		}
		j := strings.IndexByte(css[i:], '}')
		if j < 0 {
			return
		}
		sels, body := css[:i], css[i+1:i+j]
		css = css[i+j+1:]
		decls := parseDecls(body)
		for _, sel := range strings.Split(sels, ",") {
			sel = strings.TrimSpace(sel)
			if sel == "" || strings.HasPrefix(sel, "@") {
				continue
			}
			r := rule{decls: decls, order: base + len(s.rules)}
			for _, part := range strings.Fields(sel) {
				ss := parseSimple(part)
				r.sel = append(r.sel, []simpleSel{ss})
				if ss.id != "" {
					r.spec += 100
				}
				r.spec += 10 * len(ss.classes)
				if ss.tag != "" && ss.tag != "*" {
					r.spec++
				}
			}
			if base < 0 {
				r.spec -= 100000
			}
			s.rules = append(s.rules, r)
		}
	}
}

func parseSimple(p string) simpleSel {
	var ss simpleSel
	if i := strings.Index(p, "::"); i >= 0 {
		ss.pseudo = p[i+2:]
		p = p[:i]
	} else if i := strings.Index(p, ":before"); i >= 0 {
		ss.pseudo = "before"
		p = p[:i]
	} else if i := strings.Index(p, ":after"); i >= 0 {
		ss.pseudo = "after"
		p = p[:i]
	}
	if i := strings.IndexByte(p, '['); i >= 0 {
		// input[type] shorthand: input[checkbox] means type=checkbox
		ss.classes = append(ss.classes, "\x00type="+strings.Trim(p[i:], "[]"))
		p = p[:i]
	}
	cur := ""
	kind := byte('t')
	flush := func() {
		switch kind {
		case 't':
			ss.tag = strings.ToLower(cur)
		case '.':
			ss.classes = append(ss.classes, cur)
		case '#':
			ss.id = cur
		}
		cur = ""
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '.' || c == '#' {
			flush()
			kind = c
			continue
		}
		cur += string(c)
	}
	flush()
	return ss
}

func parseDecls(body string) []decl {
	var out []decl
	for _, d := range strings.Split(body, ";") {
		i := strings.IndexByte(d, ':')
		if i < 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(d[:i]))
		val := strings.TrimSpace(d[i+1:])
		val = strings.TrimSpace(strings.TrimSuffix(val, "!important"))
		out = append(out, decl{name, val})
	}
	return out
}

func attr(n *html.Node, k string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val, true
		}
	}
	return "", false
}

func (ss simpleSel) matches(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if ss.tag != "" && ss.tag != "*" && ss.tag != n.Data {
		return false
	}
	if ss.id != "" {
		if v, _ := attr(n, "id"); v != ss.id {
			return false
		}
	}
	cls, _ := attr(n, "class")
	fields := strings.Fields(cls)
	for _, c := range ss.classes {
		if strings.HasPrefix(c, "\x00type=") {
			t, _ := attr(n, "type")
			if !strings.EqualFold(t, c[6:]) {
				return false
			}
			continue
		}
		found := false
		for _, f := range fields {
			if f == c {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (r *rule) matches(n *html.Node, pseudo string) bool {
	last := r.sel[len(r.sel)-1][0]
	if last.pseudo != pseudo || !last.matches(n) {
		return false
	}
	i := len(r.sel) - 2
	for p := n.Parent; p != nil && i >= 0; p = p.Parent {
		if r.sel[i][0].matches(p) {
			i--
		}
	}
	return i < 0
}

// Style implements layout.Styler.
func (s *Styler) Style(n *html.Node) *layout.Style {
	if n == nil || n.Type != html.ElementNode {
		return nil
	}
	if st, ok := s.styles[n]; ok {
		return st
	}
	var parent *layout.Style
	if n.Parent != nil && n.Parent.Type == html.ElementNode {
		parent = s.Style(n.Parent)
	}
	st := s.compute(n, "", parent)
	st.NativeAppearance = n.Data == "input"
	s.styles[n] = st
	return st
}

// PseudoStyle implements layout.PseudoStyler.
func (s *Styler) PseudoStyle(n *html.Node, pseudo string) *layout.Style {
	if m, ok := s.pseudo[n]; ok {
		if st, ok := m[pseudo]; ok {
			return st
		}
	}
	parent := s.Style(n)
	var st *layout.Style
	if parent != nil && s.hasPseudo(n, pseudo) {
		st = s.compute(n, pseudo, parent)
		if st.Content == "" {
			st = nil
		}
	}
	if s.pseudo[n] == nil {
		s.pseudo[n] = map[string]*layout.Style{}
	}
	s.pseudo[n][pseudo] = st
	return st
}

func (s *Styler) hasPseudo(n *html.Node, pseudo string) bool {
	for i := range s.rules {
		if s.rules[i].matches(n, pseudo) {
			return true
		}
	}
	return false
}

func (s *Styler) compute(n *html.Node, pseudo string, parent *layout.Style) *layout.Style {
	st := layout.Inherit(parent)
	if parent == nil {
		st.FontFamily = []string{"Times New Roman"}
	}
	var matched []*rule
	for i := range s.rules {
		if s.rules[i].matches(n, pseudo) {
			matched = append(matched, &s.rules[i])
		}
	}
	// stable sort by specificity then order
	for i := 1; i < len(matched); i++ {
		for j := i; j > 0 && (matched[j].spec < matched[j-1].spec || matched[j].spec == matched[j-1].spec && matched[j].order < matched[j-1].order); j-- {
			matched[j], matched[j-1] = matched[j-1], matched[j]
		}
	}
	var decls []decl
	for _, r := range matched {
		decls = append(decls, r.decls...)
	}
	if pseudo == "" {
		if v, ok := attr(n, "style"); ok {
			decls = append(decls, parseDecls(v)...)
		}
	} else {
		st.Display = layout.DisplayInline
	}
	// font-size first: em units depend on it
	for _, d := range decls {
		if d.name == "font-size" {
			base := 16.0
			if parent != nil {
				base = parent.FontSize
			}
			if v, ok := s.length(d.value, base); ok {
				st.FontSize = v.Px + v.Pct*base/100
			}
		}
		if d.name == "font" {
			s.font(st, d.value, parent)
		}
	}
	for _, d := range decls {
		s.apply(st, d.name, d.value, parent)
	}
	if st.Float != layout.FloatNone || st.Position == layout.PositionAbsolute || st.Position == layout.PositionFixed {
		if st.Display == layout.DisplayInline || st.Display == layout.DisplayInlineBlock {
			st.Display = layout.DisplayBlock
		}
	}
	if pseudo == "" && n.Data == "img" && st.Display == layout.DisplayInline {
		// presentational hints
		if v, ok := attr(n, "width"); ok && st.Width.IsAuto() {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				st.Width = layout.Px(f)
			}
		}
		if v, ok := attr(n, "height"); ok && st.Height.IsAuto() {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				st.Height = layout.Px(f)
			}
		}
	}
	return st
}

// length parses a CSS length; em is relative to fs.
func (s *Styler) length(v string, fs float64) (layout.Length, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	switch v {
	case "auto":
		return layout.Auto, true
	case "none":
		return layout.None, true
	case "min-content":
		return layout.MinContent, true
	case "max-content":
		return layout.MaxContent, true
	case "fit-content":
		return layout.FitContent, true
	case "0":
		return layout.Px(0), true
	}
	if strings.HasPrefix(v, "anchor(") || strings.HasPrefix(v, "anchor-size(") {
		return anchorLength(v, s, fs)
	}
	if strings.HasPrefix(v, "calc(") && strings.HasSuffix(v, ")") {
		inner := v[5 : len(v)-1]
		var total layout.Length
		sign := 1.0
		for _, tok := range strings.Fields(inner) {
			switch tok {
			case "+":
				sign = 1
				continue
			case "-":
				sign = -1
				continue
			}
			l, ok := s.length(tok, fs)
			if !ok {
				return layout.Length{}, false
			}
			total.Px += sign * l.Px
			total.Pct += sign * l.Pct
		}
		return total, true
	}
	if name, args, ok := strings.Cut(v, "("); ok && (name == "min" || name == "max") && strings.HasSuffix(args, ")") {
		// min()/max() of two lengths: a Calc length resolved against the
		// percentage basis at layout time.
		a, b, ok := strings.Cut(args[:len(args)-1], ",")
		la, oka := s.length(a, fs)
		lb, okb := s.length(b, fs)
		if !ok || !oka || !okb || la.Calc != nil || lb.Calc != nil {
			return layout.Length{}, false
		}
		pick := math.Min
		if name == "max" {
			pick = math.Max
		}
		return layout.Length{Calc: &layout.Calc{Text: v, Eval: func(base float64) float64 {
			return pick(la.Px+la.Pct*base/100, lb.Px+lb.Pct*base/100)
		}}}, true
	}
	units := []struct {
		suf string
		f   func(float64) layout.Length
	}{
		{"px", func(x float64) layout.Length { return layout.Px(x) }},
		{"rem", func(x float64) layout.Length { return layout.Px(x * 16) }},
		{"em", func(x float64) layout.Length { return layout.Px(x * fs) }},
		{"%", func(x float64) layout.Length { return layout.Pct(x) }},
		{"vw", func(x float64) layout.Length { return layout.Px(x * s.VW / 100) }},
		{"vh", func(x float64) layout.Length { return layout.Px(x * s.VH / 100) }},
		{"pt", func(x float64) layout.Length { return layout.Px(x * 4 / 3) }},
	}
	for _, u := range units {
		if strings.HasSuffix(v, u.suf) {
			f, err := strconv.ParseFloat(strings.TrimSuffix(v, u.suf), 64)
			if err != nil {
				return layout.Length{}, false
			}
			return u.f(f), true
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return layout.Px(f), true
	}
	return layout.Length{}, false
}

func (s *Styler) px(v string, fs float64) float64 {
	l, _ := s.length(v, fs)
	return l.Px
}

var named = map[string]color.NRGBA{
	"black": {0, 0, 0, 255}, "white": {255, 255, 255, 255}, "red": {255, 0, 0, 255}, "green": {0, 128, 0, 255},
	"blue": {0, 0, 255, 255}, "gray": {128, 128, 128, 255}, "grey": {128, 128, 128, 255}, "yellow": {255, 255, 0, 255},
	"orange": {255, 165, 0, 255}, "purple": {128, 0, 128, 255}, "silver": {192, 192, 192, 255}, "lime": {0, 255, 0, 255},
	"navy": {0, 0, 128, 255}, "teal": {0, 128, 128, 255}, "maroon": {128, 0, 0, 255}, "transparent": {},
	"lightgray": {211, 211, 211, 255}, "pink": {255, 192, 203, 255}, "cyan": {0, 255, 255, 255}, "magenta": {255, 0, 255, 255},
}

// Color parses a CSS color (#rgb, #rrggbb, rgb(), rgba(), names).
func Color(v string) (color.NRGBA, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	if c, ok := named[v]; ok {
		return c, true
	}
	if strings.HasPrefix(v, "#") {
		h := v[1:]
		if len(h) == 3 || len(h) == 4 {
			var b []byte
			for i := 0; i < len(h); i++ {
				b = append(b, h[i], h[i])
			}
			h = string(b)
		}
		if len(h) != 6 && len(h) != 8 {
			return color.NRGBA{}, false
		}
		x, err := strconv.ParseUint(h, 16, 64)
		if err != nil {
			return color.NRGBA{}, false
		}
		if len(h) == 6 {
			return color.NRGBA{uint8(x >> 16), uint8(x >> 8), uint8(x), 255}, true
		}
		return color.NRGBA{uint8(x >> 24), uint8(x >> 16), uint8(x >> 8), uint8(x)}, true
	}
	if strings.HasPrefix(v, "rgb") {
		i, j := strings.IndexByte(v, '('), strings.LastIndexByte(v, ')')
		if i < 0 || j < i {
			return color.NRGBA{}, false
		}
		parts := strings.FieldsFunc(v[i+1:j], func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
		if len(parts) < 3 {
			return color.NRGBA{}, false
		}
		var c [4]float64
		c[3] = 1
		for k := 0; k < len(parts) && k < 4; k++ {
			p := parts[k]
			f, _ := strconv.ParseFloat(strings.TrimSuffix(p, "%"), 64)
			if strings.HasSuffix(p, "%") {
				if k < 3 {
					f = f * 255 / 100
				} else {
					f /= 100
				}
			}
			c[k] = f
		}
		cl := func(x float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Round(x)))) }
		return color.NRGBA{cl(c[0]), cl(c[1]), cl(c[2]), cl(c[3] * 255)}, true
	}
	return color.NRGBA{}, false
}

func boxSides(v string) []string {
	f := strings.Fields(v)
	switch len(f) {
	case 1:
		return []string{f[0], f[0], f[0], f[0]}
	case 2:
		return []string{f[0], f[1], f[0], f[1]}
	case 3:
		return []string{f[0], f[1], f[2], f[1]}
	case 4:
		return f
	}
	return nil
}

func (s *Styler) font(st *layout.Style, v string, parent *layout.Style) {
	// [style] [weight] size[/line-height] family
	f := strings.Fields(v)
	for i, p := range f {
		switch p {
		case "bold":
			st.FontWeight = 700
			continue
		case "italic":
			st.Italic = true
			continue
		case "normal":
			continue
		}
		size := p
		if k := strings.IndexByte(p, '/'); k >= 0 {
			size = p[:k]
			lh := p[k+1:]
			s.apply(st, "line-height", lh, parent)
		}
		base := 16.0
		if parent != nil {
			base = parent.FontSize
		}
		if l, ok := s.length(size, base); ok {
			st.FontSize = l.Px + l.Pct*base/100
		}
		st.FontFamily = splitFamilies(strings.Join(f[i+1:], " "))
		return
	}
}

func splitFamilies(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		p = strings.Trim(strings.TrimSpace(p), `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Styler) apply(st *layout.Style, name, v string, parent *layout.Style) {
	fs := st.FontSize
	lv := strings.ToLower(strings.TrimSpace(v))
	L := func(x string) layout.Length {
		l, _ := s.length(x, fs)
		return l
	}
	align := func(x string) layout.Align {
		switch strings.TrimPrefix(strings.TrimPrefix(x, "safe "), "unsafe ") {
		case "stretch":
			return layout.AlignStretch
		case "start", "flex-start", "flow-start", "self-start":
			return layout.AlignStart
		case "end", "flex-end", "flow-end", "self-end":
			return layout.AlignEnd
		case "center":
			return layout.AlignCenter
		case "baseline", "first baseline":
			return layout.AlignBaseline
		case "space-between":
			return layout.AlignSpaceBetween
		case "space-around":
			return layout.AlignSpaceAround
		case "space-evenly":
			return layout.AlignSpaceEvenly
		case "left":
			return layout.AlignLeft
		case "right":
			return layout.AlignRight
		case "auto":
			return layout.AlignAuto
		}
		return layout.AlignNormal
	}
	switch name {
	case "display":
		m := map[string]layout.Display{"none": layout.DisplayNone, "inline": layout.DisplayInline, "block": layout.DisplayBlock,
			"inline-block": layout.DisplayInlineBlock, "list-item": layout.DisplayListItem, "flow-root": layout.DisplayFlowRoot,
			"contents": layout.DisplayContents, "flex": layout.DisplayFlex, "inline-flex": layout.DisplayInlineFlex,
			"grid": layout.DisplayGrid, "inline-grid": layout.DisplayInlineGrid, "table": layout.DisplayTable,
			"inline-table": layout.DisplayInlineTable, "table-row": layout.DisplayTableRow, "table-cell": layout.DisplayTableCell,
			"table-row-group": layout.DisplayTableRowGroup, "table-header-group": layout.DisplayTableHeaderGroup,
			"table-footer-group": layout.DisplayTableFooterGroup, "table-caption": layout.DisplayTableCaption,
			"table-column": layout.DisplayTableColumn, "table-column-group": layout.DisplayTableColumnGroup}
		if d, ok := m[lv]; ok {
			st.Display = d
		}
	case "position":
		st.Position = map[string]layout.Position{"static": layout.PositionStatic, "relative": layout.PositionRelative,
			"absolute": layout.PositionAbsolute, "fixed": layout.PositionFixed, "sticky": layout.PositionSticky}[lv]
	case "float":
		st.Float = map[string]layout.Float{"left": layout.FloatLeft, "right": layout.FloatRight}[lv]
	case "clear":
		st.Clear = map[string]layout.Clear{"left": layout.ClearLeft, "right": layout.ClearRight, "both": layout.ClearBoth}[lv]
	case "top":
		st.Inset[layout.Top] = L(lv)
	case "right":
		st.Inset[layout.Right] = L(lv)
	case "bottom":
		st.Inset[layout.Bottom] = L(lv)
	case "left":
		st.Inset[layout.Left] = L(lv)
	case "inset":
		if p := boxSides(lv); p != nil {
			for i := range p {
				st.Inset[i] = L(p[i])
			}
		}
	case "z-index":
		if lv == "auto" {
			st.ZAuto = true
		} else if z, err := strconv.Atoi(lv); err == nil {
			st.ZIndex, st.ZAuto = z, false
		}
	case "box-sizing":
		if lv == "border-box" {
			st.BoxSizing = layout.BorderBox
		} else {
			st.BoxSizing = layout.ContentBox
		}
	case "width":
		st.Width = L(lv)
	case "height":
		st.Height = L(lv)
	case "min-width":
		st.MinWidth = L(lv)
	case "min-height":
		st.MinHeight = L(lv)
	case "max-width":
		st.MaxWidth = L(lv)
	case "max-height":
		st.MaxHeight = L(lv)
	case "margin", "padding":
		if p := boxSides(lv); p != nil {
			for i := range p {
				if name == "margin" {
					st.Margin[i] = L(p[i])
				} else {
					st.Padding[i] = L(p[i])
				}
			}
		}
	case "margin-top", "margin-right", "margin-bottom", "margin-left", "padding-top", "padding-right", "padding-bottom", "padding-left":
		side := map[string]int{"top": layout.Top, "right": layout.Right, "bottom": layout.Bottom, "left": layout.Left}[name[strings.IndexByte(name, '-')+1:]]
		if strings.HasPrefix(name, "margin") {
			st.Margin[side] = L(lv)
		} else {
			st.Padding[side] = L(lv)
		}
	case "border", "border-top", "border-right", "border-bottom", "border-left":
		sides := []int{0, 1, 2, 3}
		if name != "border" {
			sides = []int{map[string]int{"border-top": 0, "border-right": 1, "border-bottom": 2, "border-left": 3}[name]}
		}
		w, bs, col := 3.0, layout.BorderNone, st.Color
		for _, p := range strings.Fields(lv) {
			if l, ok := s.length(p, fs); ok && l.Kind == layout.LengthFixed {
				w = l.Px
				continue
			}
			switch p {
			case "thin":
				w = 1
				continue
			case "medium":
				w = 3
				continue
			case "thick":
				w = 5
				continue
			}
			if b, ok := borderStyles[p]; ok {
				bs = b
				continue
			}
			if c, ok := Color(p); ok {
				col = c
			}
		}
		for _, i := range sides {
			st.BorderSt[i], st.BorderCol[i] = bs, col
			st.Border[i] = w
			if bs == layout.BorderNone || bs == layout.BorderHidden {
				st.Border[i] = 0
			}
		}
	case "border-width":
		if p := boxSides(lv); p != nil {
			for i := range p {
				if st.BorderSt[i] != layout.BorderNone {
					st.Border[i] = s.px(p[i], fs)
				}
			}
		}
	case "border-style":
		if p := boxSides(lv); p != nil {
			for i := range p {
				st.BorderSt[i] = borderStyles[p[i]]
				if st.Border[i] == 0 && st.BorderSt[i] != layout.BorderNone {
					st.Border[i] = 3
				}
			}
		}
	case "border-color":
		if p := boxSides(lv); p != nil {
			for i := range p {
				st.BorderCol[i], _ = Color(p[i])
			}
		}
	case "border-radius":
		if p := boxSides(lv); p != nil {
			for i := range p {
				st.Radius[i] = layout.Corner{X: L(p[i]), Y: L(p[i])}
			}
		}
	case "overflow":
		o := overflows[lv]
		st.OverflowX, st.OverflowY = o, o
	case "overflow-x":
		st.OverflowX = overflows[lv]
	case "overflow-y":
		st.OverflowY = overflows[lv]
	case "visibility":
		st.Visibility = map[string]layout.Visibility{"hidden": layout.Hidden, "collapse": layout.Collapse}[lv]
	case "opacity":
		st.Opacity, _ = strconv.ParseFloat(lv, 64)
	case "filter", "backdrop-filter":
		ops := s.filter(lv, fs, st.Color)
		if name == "filter" {
			st.Filter = ops
		} else {
			st.BackdropFilter = ops
		}
		st.Isolated = st.Isolated || len(ops) > 0
		st.FixedCB = st.FixedCB || len(ops) > 0
	case "mix-blend-mode":
		st.Blend = blendModes[lv]
		st.Isolated = st.Isolated || st.Blend != layout.BlendNormal
	case "isolation":
		st.Isolated = st.Isolated || lv == "isolate"
	case "clip-path":
		if g := s.clipShape(lv, fs); g != nil {
			st.ClipKind, st.ClipShape, st.Isolated = layout.ClipShapeKind, g, true
		}
	case "aspect-ratio":
		if a, b, ok := strings.Cut(lv, "/"); ok {
			x, _ := strconv.ParseFloat(strings.TrimSpace(a), 64)
			y, _ := strconv.ParseFloat(strings.TrimSpace(b), 64)
			if y > 0 {
				st.AspectRatio = x / y
			}
		} else {
			st.AspectRatio, _ = strconv.ParseFloat(lv, 64)
		}
	case "font-family":
		st.FontFamily = splitFamilies(v)
		st.Face = nil
		if len(st.FontFamily) > 0 {
			st.Face = Faces[strings.ToLower(strings.Trim(st.FontFamily[0], `"'`))]
		}
	case "text-overflow":
		st.TextOverflow = 0
		if lv == "ellipsis" {
			st.TextOverflow = 1
		}
	case "font-variant-ligatures":
		st.LigaturesOff, st.LigaturesOn = layout.ParseLigatures(v, "auto", "auto", "normal")
	case "font-variant-emoji":
		st.EmojiVariant = layout.ParseEmojiVariant(v)
	case "font-feature-settings":
		st.LigaturesOff, st.LigaturesOn = layout.ParseLigatures("normal", "auto", "auto", v)
	case "font-weight":
		switch lv {
		case "bold", "bolder":
			st.FontWeight = 700
		case "normal", "lighter":
			st.FontWeight = 400
		default:
			if w, err := strconv.Atoi(lv); err == nil {
				st.FontWeight = w
			}
		}
	case "font-style":
		st.Italic = lv == "italic" || lv == "oblique"
	case "line-height":
		st.LineHeight, st.LineHeightNum = 0, 0
		if lv == "normal" {
			break
		}
		if f, err := strconv.ParseFloat(lv, 64); err == nil {
			st.LineHeightNum = f
		} else if l, ok := s.length(lv, fs); ok {
			st.LineHeight = l.Px + l.Pct*fs/100
		}
		st.LineHeightZero = st.LineHeight <= 0 && st.LineHeightNum <= 0
	case "letter-spacing":
		st.LetterSpacing = s.px(lv, fs)
	case "word-spacing":
		st.WordSpacing = s.px(lv, fs)
	case "text-indent":
		st.TextIndent = L(lv)
	case "text-transform":
		st.TextTransform = map[string]uni.Case{"uppercase": uni.Uppercase,
			"lowercase": uni.Lowercase, "capitalize": uni.Capitalize}[lv]
	case "white-space":
		st.WhiteSpace = map[string]layout.WhiteSpace{"nowrap": layout.WhiteSpaceNowrap, "pre": layout.WhiteSpacePre,
			"pre-wrap": layout.WhiteSpacePreWrap, "pre-line": layout.WhiteSpacePreLine, "break-spaces": layout.WhiteSpaceBreakSpaces}[lv]
	case "word-break":
		st.WordBreak = map[string]layout.WordBreak{"break-all": layout.WordBreakBreakAll, "keep-all": layout.WordBreakKeepAll,
			"break-word": layout.WordBreakBreakWord}[lv]
	case "overflow-wrap", "word-wrap":
		st.OverflowWrap = map[string]layout.OverflowWrap{"break-word": layout.OverflowWrapBreakWord, "anywhere": layout.OverflowWrapAnywhere}[lv]
	case "writing-mode":
		st.WritingMode = map[string]layout.WritingMode{"vertical-rl": layout.VerticalRL, "vertical-lr": layout.VerticalLR,
			"sideways-rl": layout.SidewaysRL, "sideways-lr": layout.SidewaysLR}[lv]
	case "text-orientation":
		st.TextOrientation = map[string]layout.TextOrientation{"upright": layout.OrientUpright, "sideways": layout.OrientSideways}[lv]
	case "text-combine-upright":
		st.TextCombine = lv == "all"
	case "text-emphasis", "text-emphasis-style":
		// (set writing-mode and color first: a fill alone resolves by the
		// writing mode, the marks take the color)
		st.Emphasis, st.EmphasisColor = "", st.Color
		if q := strings.IndexAny(v, `"'`); q >= 0 {
			if e := strings.IndexByte(v[q+1:], v[q]); e >= 0 {
				st.Emphasis = v[q+1 : q+1+e]
			}
			break
		}
		open, shape := false, ""
		for _, w := range strings.Fields(lv) {
			switch w {
			case "open":
				open = true
			case "filled":
			case "dot", "circle", "double-circle", "triangle", "sesame":
				shape = w
			default:
				if c, ok := Color(w); ok {
					st.EmphasisColor = c
				} else if w != "none" {
					return
				}
			}
		}
		if shape == "" && (open || strings.Contains(lv, "filled")) {
			shape = "dot"
			if st.WritingMode == layout.VerticalRL || st.WritingMode == layout.VerticalLR {
				shape = "sesame"
			}
		}
		marks := map[string][2]string{"dot": {"\u2022", "\u25e6"}, "circle": {"\u25cf", "\u25cb"},
			"double-circle": {"\u25c9", "\u25ce"}, "triangle": {"\u25b2", "\u25b3"}, "sesame": {"\ufe45", "\ufe46"}}
		if m, ok := marks[shape]; ok {
			st.Emphasis = m[0]
			if open {
				st.Emphasis = m[1]
			}
		}
	case "text-emphasis-position":
		switch wm := st.WritingMode; {
		case !wm.Vertical():
			st.EmphasisUnder = strings.HasPrefix(lv, "under")
		case wm == layout.SidewaysLR:
			st.EmphasisUnder = !strings.Contains(lv, "left")
		default:
			st.EmphasisUnder = strings.Contains(lv, "left")
		}
	case "text-emphasis-color":
		st.EmphasisColor, _ = Color(lv)
	case "direction":
		st.RTL = lv == "rtl"
	case "text-align":
		st.TextAlign = map[string]layout.TextAlign{"left": layout.TextAlignLeft, "right": layout.TextAlignRight,
			"center": layout.TextAlignCenter, "justify": layout.TextAlignJustify, "end": layout.TextAlignEnd}[lv]
	case "vertical-align":
		m := map[string]layout.VerticalAlign{"middle": layout.VAMiddle, "sub": layout.VASub, "super": layout.VASuper,
			"text-top": layout.VATextTop, "text-bottom": layout.VATextBottom, "top": layout.VATop, "bottom": layout.VABottom}
		if va, ok := m[lv]; ok {
			st.VerticalAlign = va
		} else if l, ok := s.length(lv, fs); ok && lv != "baseline" {
			st.VerticalAlign, st.VerticalLen = layout.VALength, l
		} else {
			st.VerticalAlign = layout.VABaseline
		}
	case "color":
		st.Color, _ = Color(lv)
	case "background-color", "background":
		if c, ok := Color(lv); ok {
			st.BgColor = c
		}
	case "text-decoration", "text-decoration-line":
		d := layout.TextDecoration{Thickness: layout.DecoAuto, OffsetAuto: true, Color: st.Color}
		if strings.Contains(lv, "underline") {
			d.Lines |= layout.DecoUnderline
		}
		if strings.Contains(lv, "line-through") {
			d.Lines |= layout.DecoLineThrough
		}
		if strings.Contains(lv, "overline") {
			d.Lines |= layout.DecoOverline
		}
		if st.Decorations = nil; d.Lines != 0 {
			st.Decorations = []layout.TextDecoration{d}
		}
	case "list-style-type", "list-style":
		st.ListStyleType = strings.Fields(lv + " disc")[0]
		if strings.Contains(lv, "inside") {
			st.ListStylePosition = layout.ListInside
		}
	case "list-style-position":
		if lv == "inside" {
			st.ListStylePosition = layout.ListInside
		}
	case "flex-direction":
		st.FlexDirection = map[string]layout.FlexDirection{"row-reverse": layout.FlexRowReverse, "column": layout.FlexColumn,
			"column-reverse": layout.FlexColumnReverse}[lv]
	case "flex-wrap":
		st.FlexWrap = map[string]layout.FlexWrap{"wrap": layout.FlexWrapOn, "wrap-reverse": layout.FlexWrapReverse}[lv]
	case "flex-flow":
		for _, p := range strings.Fields(lv) {
			if strings.Contains(p, "wrap") {
				s.apply(st, "flex-wrap", p, parent)
			} else {
				s.apply(st, "flex-direction", p, parent)
			}
		}
	case "flex":
		f := strings.Fields(lv)
		switch {
		case lv == "none":
			st.FlexGrow, st.FlexShrink, st.FlexBasis = 0, 0, layout.Auto
		case lv == "auto":
			st.FlexGrow, st.FlexShrink, st.FlexBasis = 1, 1, layout.Auto
		case len(f) >= 1:
			st.FlexGrow, st.FlexShrink, st.FlexBasis = 1, 1, layout.Px(0)
			if g, err := strconv.ParseFloat(f[0], 64); err == nil {
				st.FlexGrow = g
			} else if l, ok := s.length(f[0], fs); ok {
				st.FlexBasis = l
				break
			}
			if len(f) >= 2 {
				if sh, err := strconv.ParseFloat(f[1], 64); err == nil {
					st.FlexShrink = sh
				} else {
					st.FlexBasis = L(f[1])
				}
			}
			if len(f) >= 3 {
				st.FlexBasis = L(f[2])
			}
		}
	case "flex-grow":
		st.FlexGrow, _ = strconv.ParseFloat(lv, 64)
	case "flex-shrink":
		st.FlexShrink, _ = strconv.ParseFloat(lv, 64)
	case "flex-basis":
		if lv == "content" {
			st.FlexBasis = layout.Length{Kind: layout.LengthContent}
		} else {
			st.FlexBasis = L(lv)
		}
	case "order":
		st.Order, _ = strconv.Atoi(lv)
	case "justify-content":
		st.JustifyContent = align(lv)
	case "align-items":
		st.AlignItems = align(lv)
	case "align-self":
		st.AlignSelf = align(lv)
		if lv == "anchor-center" {
			st.AlignSelf = layout.AlignAnchorCenter
		}
	case "align-content":
		st.AlignContent = align(lv)
	case "justify-items":
		st.JustifyItems = align(lv)
	case "justify-self":
		st.JustifySelf = align(lv)
		if lv == "anchor-center" {
			st.JustifySelf = layout.AlignAnchorCenter
		}
	case "anchor-name":
		st.AnchorNames = strings.Fields(strings.ReplaceAll(v, ",", " "))
	case "position-anchor":
		st.PositionAnchor = strings.TrimSpace(v)
	case "position-area":
		st.PositionArea = positionArea(lv)
	case "position-try-fallbacks":
		for _, o := range strings.Split(lv, ",") {
			var opt layout.TryOption
			if a := positionArea(o); a != nil {
				opt.Area = a
			}
			for _, w := range strings.Fields(o) {
				switch w {
				case "flip-block":
					opt.Tactics = append(opt.Tactics, layout.FlipBlock)
				case "flip-inline":
					opt.Tactics = append(opt.Tactics, layout.FlipInline)
				case "flip-start":
					opt.Tactics = append(opt.Tactics, layout.FlipStart)
				}
			}
			st.PositionTry = append(st.PositionTry, opt)
		}
	case "position-visibility":
		st.PositionVisibility = 0
		if strings.Contains(lv, "anchor") {
			st.PositionVisibility |= layout.VisAnchorVisible
		}
		if strings.Contains(lv, "no-overflow") {
			st.PositionVisibility |= layout.VisNoOverflow
		}
	case "contain":
		for _, w := range strings.Fields(lv) {
			switch w {
			case "size":
				st.Contain |= layout.ContainSizeW | layout.ContainSizeH
			case "inline-size":
				st.Contain |= layout.ContainSizeW
			case "layout":
				st.Contain |= layout.ContainLayout
			case "paint":
				st.Contain |= layout.ContainPaint
			case "content", "strict":
				st.Contain |= layout.ContainLayout | layout.ContainPaint
				if w == "strict" {
					st.Contain |= layout.ContainSizeW | layout.ContainSizeH
				}
			}
		}
	case "content-visibility":
		if lv == "hidden" {
			st.ContentVisibility = layout.CVHidden
			st.Contain |= layout.ContainLayout | layout.ContainPaint
		}
	case "contain-intrinsic-size", "contain-intrinsic-width", "contain-intrinsic-height":
		var sizes []layout.IntrinsicSize
		auto := false
		for _, w := range strings.Fields(lv) {
			if w == "auto" {
				auto = true
				continue
			}
			is := layout.IntrinsicSize{Auto: auto, None: w == "none"}
			if !is.None {
				is.Px = L(w).Px
			}
			sizes, auto = append(sizes, is), false
		}
		if len(sizes) == 1 {
			sizes = append(sizes, sizes[0])
		}
		if len(sizes) == 2 {
			switch name {
			case "contain-intrinsic-width":
				st.IntrinsicW = sizes[0]
			case "contain-intrinsic-height":
				st.IntrinsicH = sizes[0]
			default:
				st.IntrinsicW, st.IntrinsicH = sizes[0], sizes[1]
			}
		}
	case "gap", "grid-gap":
		f := strings.Fields(lv)
		if len(f) >= 1 {
			st.RowGap, st.ColumnGap = L(f[0]), L(f[0])
		}
		if len(f) >= 2 {
			st.ColumnGap = L(f[1])
		}
	case "row-gap":
		st.RowGap = L(lv)
	case "column-gap":
		st.ColumnGap = L(lv)
	case "grid-template-columns":
		st.GridTemplateColumns = s.tracks(lv, fs)
		st.SubgridColumns = strings.HasPrefix(lv, "subgrid")
	case "grid-template-rows":
		st.GridTemplateRows = s.tracks(lv, fs)
		st.SubgridRows = strings.HasPrefix(lv, "subgrid")
	case "grid-auto-rows":
		for _, e := range s.tracks(lv, fs) {
			st.GridAutoRows = append(st.GridAutoRows, e.Sizes...)
		}
	case "grid-auto-columns":
		for _, e := range s.tracks(lv, fs) {
			st.GridAutoColumns = append(st.GridAutoColumns, e.Sizes...)
		}
	case "grid-auto-flow":
		if strings.Contains(lv, "column") {
			st.GridAutoFlow = layout.FlowColumn
		}
	case "grid-template-areas":
		var rows [][]string
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == '"' || r == '\'' }) {
			if strings.TrimSpace(part) == "" {
				continue
			}
			rows = append(rows, strings.Fields(part))
		}
		st.GridAreas = rows
	case "grid-column", "grid-row":
		a, b, _ := strings.Cut(lv, "/")
		sa, sb := gridLine(a), gridLine(b)
		if strings.TrimSpace(b) == "" {
			sb = layout.GridLine{Auto: true}
			if sa.Name != "" {
				sb = sa
			}
		}
		if name == "grid-column" {
			st.GridColumnStart, st.GridColumnEnd = sa, sb
		} else {
			st.GridRowStart, st.GridRowEnd = sa, sb
		}
	case "grid-column-start":
		st.GridColumnStart = gridLine(lv)
	case "grid-column-end":
		st.GridColumnEnd = gridLine(lv)
	case "grid-row-start":
		st.GridRowStart = gridLine(lv)
	case "grid-row-end":
		st.GridRowEnd = gridLine(lv)
	case "grid-area":
		g := gridLine(lv)
		st.GridRowStart, st.GridColumnStart, st.GridRowEnd, st.GridColumnEnd = g, g, g, g
	case "border-collapse":
		st.BorderCollapse = lv == "collapse"
	case "border-spacing":
		f := strings.Fields(lv)
		if len(f) >= 1 {
			st.BorderSpacingX = s.px(f[0], fs)
			st.BorderSpacingY = st.BorderSpacingX
		}
		if len(f) >= 2 {
			st.BorderSpacingY = s.px(f[1], fs)
		}
	case "content":
		st.Content = strings.Trim(v, `"'`)
		if lv == "none" || lv == "normal" {
			st.Content = ""
		}
	case "pointer-events":
		st.PointerEvents = lv != "none"
	}
}

func gridLine(v string) layout.GridLine {
	v = strings.TrimSpace(v)
	if v == "" || v == "auto" {
		return layout.GridLine{Auto: true}
	}
	f := strings.Fields(v)
	var g layout.GridLine
	for _, p := range f {
		if p == "span" {
			g.Span = 1
			continue
		}
		if n, err := strconv.Atoi(p); err == nil {
			if g.Span > 0 {
				g.Span = n
			} else {
				g.Line = n
			}
			continue
		}
		g.Name = p
	}
	return g
}

func (s *Styler) tracks(v string, fs float64) []layout.TrackEntry {
	var out []layout.TrackEntry
	v = strings.TrimSpace(v)
	if rest, ok := strings.CutPrefix(v, "subgrid"); ok {
		// a subgrid's line names: an entry per line
		for _, ns := range strings.Split(rest, "[")[1:] {
			ns, _, _ = strings.Cut(ns, "]")
			out = append(out, layout.TrackEntry{Count: 1, Names: [][]string{strings.Fields(ns)}})
		}
		return out
	}
	var names []string
	for len(v) > 0 {
		v = strings.TrimSpace(v)
		if v == "" {
			break
		}
		if v[0] == '[' {
			j := strings.IndexByte(v, ']')
			names = append(names, strings.Fields(v[1:j])...)
			v = v[j+1:]
			continue
		}
		tok, rest := nextToken(v)
		v = rest
		if strings.HasPrefix(tok, "repeat(") {
			inner := tok[7 : len(tok)-1]
			cnt, list, _ := strings.Cut(inner, ",")
			e := layout.TrackEntry{Count: 1}
			switch strings.TrimSpace(cnt) {
			case "auto-fill":
				e.Repeat = layout.RepeatAutoFill
			case "auto-fit":
				e.Repeat = layout.RepeatAutoFit
			default:
				e.Count, _ = strconv.Atoi(strings.TrimSpace(cnt))
			}
			for _, sub := range s.tracks(list, fs) {
				e.Sizes = append(e.Sizes, sub.Sizes...)
			}
			out = append(out, e)
			continue
		}
		e := layout.TrackEntry{Count: 1, Sizes: []layout.TrackSize{s.trackSize(tok, fs)}}
		if len(names) > 0 {
			e.Names = [][]string{names}
			names = nil
		}
		out = append(out, e)
	}
	if len(names) > 0 {
		// the names after the last track (a repeat()'s own trailing names
		// recur after each repetition)
		out = append(out, layout.TrackEntry{Count: 1, Names: [][]string{names}})
	}
	return out
}

func nextToken(v string) (string, string) {
	depth := 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ' ':
			if depth == 0 {
				return v[:i], v[i:]
			}
		}
	}
	return v, ""
}

func (s *Styler) breadth(t string, fs float64) layout.TrackBreadth {
	t = strings.TrimSpace(t)
	switch t {
	case "auto":
		return layout.TrackBreadth{Kind: layout.TrackAuto}
	case "min-content":
		return layout.TrackBreadth{Kind: layout.TrackMinContent}
	case "max-content":
		return layout.TrackBreadth{Kind: layout.TrackMaxContent}
	}
	if strings.HasSuffix(t, "fr") {
		f, _ := strconv.ParseFloat(strings.TrimSuffix(t, "fr"), 64)
		return layout.TrackBreadth{Kind: layout.TrackFr, Fr: f}
	}
	l, _ := s.length(t, fs)
	return layout.TrackBreadth{Kind: layout.TrackLength, Len: l}
}

func (s *Styler) trackSize(t string, fs float64) layout.TrackSize {
	if strings.HasPrefix(t, "minmax(") {
		a, b, _ := strings.Cut(t[7:len(t)-1], ",")
		return layout.TrackSize{Min: s.breadth(a, fs), Max: s.breadth(b, fs)}
	}
	if strings.HasPrefix(t, "fit-content(") {
		l, _ := s.length(t[12:len(t)-1], fs)
		return layout.Track(layout.TrackBreadth{Kind: layout.TrackFitContent, Len: l})
	}
	return layout.Track(s.breadth(t, fs))
}

var borderStyles = map[string]layout.BorderStyle{"none": layout.BorderNone, "hidden": layout.BorderHidden,
	"solid": layout.BorderSolid, "dotted": layout.BorderDotted, "dashed": layout.BorderDashed, "double": layout.BorderDouble,
	"groove": layout.BorderGroove, "ridge": layout.BorderRidge, "inset": layout.BorderInset, "outset": layout.BorderOutset}

var overflows = map[string]layout.Overflow{"visible": layout.OverflowVisible, "hidden": layout.OverflowHidden,
	"clip": layout.OverflowClip, "scroll": layout.OverflowScroll, "auto": layout.OverflowAuto}

// Find returns the first element with an id.
func Find(n *html.Node, id string) *html.Node {
	if n.Type == html.ElementNode {
		if v, _ := attr(n, "id"); v == id {
			return n
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := Find(c, id); f != nil {
			return f
		}
	}
	return nil
}

var blendModes = map[string]layout.BlendMode{
	"multiply": layout.BlendMultiply, "screen": layout.BlendScreen, "overlay": layout.BlendOverlay,
	"darken": layout.BlendDarken, "lighten": layout.BlendLighten, "color-dodge": layout.BlendColorDodge,
	"color-burn": layout.BlendColorBurn, "hard-light": layout.BlendHardLight, "soft-light": layout.BlendSoftLight,
	"difference": layout.BlendDifference, "exclusion": layout.BlendExclusion, "hue": layout.BlendHue,
	"saturation": layout.BlendSaturation, "color": layout.BlendColor, "luminosity": layout.BlendLuminosity,
	"plus-lighter": layout.BlendPlusLighter,
}

// filter parses filter functions: amounts as numbers or percentages,
// blur(<px>), hue-rotate(<deg>), drop-shadow(<x> <y> [<blur>] [<color>]).
func (s *Styler) filter(v string, fs float64, cur color.NRGBA) []layout.FilterOp {
	var out []layout.FilterOp
	for _, f := range strings.SplitAfter(v, ")") {
		name, arg, ok := strings.Cut(strings.TrimSpace(f), "(")
		if !ok {
			continue
		}
		arg = strings.TrimSpace(strings.TrimSuffix(arg, ")"))
		switch name {
		case "blur":
			out = append(out, layout.FilterOp{Fn: name, V: s.px(arg, fs)})
		case "hue-rotate":
			d, _ := strconv.ParseFloat(strings.TrimSuffix(arg, "deg"), 64)
			out = append(out, layout.FilterOp{Fn: name, V: d})
		case "drop-shadow":
			sh := layout.Shadow{Color: cur}
			var lens []float64
			for _, a := range strings.Fields(arg) {
				if c, ok := Color(a); ok {
					sh.Color = c
					continue
				}
				lens = append(lens, s.px(a, fs))
			}
			if len(lens) < 2 {
				continue
			}
			sh.X, sh.Y = lens[0], lens[1]
			if len(lens) > 2 {
				sh.Blur = lens[2]
			}
			out = append(out, layout.FilterOp{Fn: name, Shadow: sh})
		default:
			n, err := strconv.ParseFloat(strings.TrimSuffix(arg, "%"), 64)
			if err != nil {
				n = 1
			} else if strings.HasSuffix(arg, "%") {
				n /= 100
			}
			out = append(out, layout.FilterOp{Fn: name, V: n})
		}
	}
	return out
}

// clipShape parses circle(<r> [at <x> <y>]) and polygon(<x> <y>, ...)
// clip-path shapes of the border box.
func (s *Styler) clipShape(v string, fs float64) *layout.ClipShape {
	name, arg, ok := strings.Cut(v, "(")
	if !ok {
		return nil
	}
	arg = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(arg), ")"))
	L := func(x string) layout.Length {
		l, _ := s.length(x, fs)
		return l
	}
	switch name {
	case "circle":
		g := &layout.ClipShape{Kind: layout.ShapeCircle, RXKind: layout.ClosestSide, Center: [2]layout.Length{layout.Pct(50), layout.Pct(50)}}
		r, at, _ := strings.Cut(arg, "at")
		if r = strings.TrimSpace(r); r != "" {
			g.RXKind, g.RX = layout.ExplicitSize, L(r)
		}
		if f := strings.Fields(at); len(f) == 2 {
			g.Center = [2]layout.Length{L(f[0]), L(f[1])}
		}
		return g
	case "polygon":
		g := &layout.ClipShape{Kind: layout.ShapePolygon}
		for _, pt := range strings.Split(arg, ",") {
			if f := strings.Fields(pt); len(f) == 2 {
				g.Points = append(g.Points, [2]layout.Length{L(f[0]), L(f[1])})
			}
		}
		return g
	}
	return nil
}

// anchorLength parses anchor([<dashed-ident>] <side>[, <length>]) or
// anchor-size([<dashed-ident>] [<size>][, <length>]), without math
// functions around or in them.
func anchorLength(v string, s *Styler, fs float64) (layout.Length, bool) {
	open := strings.IndexByte(v, '(')
	if !strings.HasSuffix(v, ")") {
		return layout.Auto, false
	}
	args := v[open+1 : len(v)-1]
	head, fb, comma := strings.Cut(args, ",")
	fn := layout.AnchorFn{Size: strings.HasPrefix(v, "anchor-size(")}
	if fn.Size {
		fn.Side = layout.SizeAxis
	}
	sides := map[string]layout.AnchorSide{"top": layout.AnchorTop, "right": layout.AnchorRight, "bottom": layout.AnchorBottom,
		"left": layout.AnchorLeft, "start": layout.AnchorStart, "end": layout.AnchorEnd, "self-start": layout.AnchorSelfStart,
		"self-end": layout.AnchorSelfEnd, "center": layout.AnchorCenter, "inside": layout.AnchorInside, "outside": layout.AnchorOutside,
		"width": layout.SizeWidth, "height": layout.SizeHeight, "block": layout.SizeBlock, "inline": layout.SizeInline}
	for _, w := range strings.Fields(head) {
		switch {
		case strings.HasPrefix(w, "--"):
			fn.Name = w
		case strings.HasSuffix(w, "%"):
			fn.Side = layout.AnchorPct
			fn.Pct, _ = strconv.ParseFloat(strings.TrimSuffix(w, "%"), 64)
		default:
			fn.Side = sides[w]
		}
	}
	var fallback layout.Length
	if comma {
		fallback, _ = s.length(fb, fs)
	}
	eval := func(base float64, res func(layout.AnchorFn) (float64, bool)) (float64, bool) {
		if res != nil {
			if x, ok := res(fn); ok {
				return x, true
			}
		}
		if !comma {
			return 0, false
		}
		return fallback.Resolve(base)
	}
	return layout.Length{Anchor: &layout.AnchorExpr{Text: v, Eval: eval}}, true
}

// positionArea parses a position-area of physical keywords (top, center,
// bottom, left, right, span-*, span-all); nil for none or others.
func positionArea(v string) *layout.PositionArea {
	tracks := map[string][2]int8{"left": {0, 0}, "top": {0, 0}, "center": {1, 1}, "right": {2, 2}, "bottom": {2, 2},
		"span-left": {0, 1}, "span-top": {0, 1}, "span-right": {1, 2}, "span-bottom": {1, 2}, "span-all": {0, 2}}
	f := strings.Fields(v)
	if len(f) == 0 || len(f) > 2 {
		return nil
	}
	a := &layout.PositionArea{X: [2]int8{0, 2}, Y: [2]int8{0, 2}}
	isY := func(w string) bool { return strings.Contains(w, "top") || strings.Contains(w, "bottom") }
	isX := func(w string) bool { return strings.Contains(w, "left") || strings.Contains(w, "right") }
	for i, w := range f {
		t, ok := tracks[w]
		if !ok {
			return nil
		}
		switch {
		case isY(w):
			a.Y = t
		case isX(w):
			a.X = t
		case len(f) == 1:
			a.X, a.Y = t, t
		case isY(f[1-i]):
			a.X = t
		default:
			a.Y = t
		}
	}
	return a
}
