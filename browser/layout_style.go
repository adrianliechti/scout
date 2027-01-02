package browser

import (
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/hyphenate"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/paint"
)

// The bridge to scout/layout: computed styles mapped to layout.Style (cached
// per element style: an element's entry is reused while the cascade keeps
// its cssElemStyle), the flat tree, generated content and scroll offsets.

type lyEntry struct {
	es *cssElemStyle
	ls *layout.Style // nil: no box
	// quiet: neither the element nor what is below it counts (counterWalk)
	quiet bool
}

// lyStyler implements layout.Styler, FlatTree, PseudoStyler and Scroller
// for one layout pass.
type lyStyler struct {
	c           *Context
	st          *cssState
	old, styles map[*html.Node]lyEntry // the previous layout's entries, this one's
	oldPseudo   map[cssStyleKey]lyEntry
	pseudo      map[cssStyleKey]lyEntry
	byVals      map[*cssVals]*layout.Style // layout styles by shared values
	// refonts: the document's web fonts changed (a face loaded) since
	// the previous layout, whose styles take the fonts their families
	// resolve to now (refont)
	refonts  bool
	refonted map[*layout.Style]*layout.Style
	// zoom is the effective zoom of the element whose style is computed:
	// layout's lengths are so many times the computed ones (css_zoom.go)
	zoom float64
}

// refont returns a layout style of the previous layout with the font its
// families resolve to now, when it changed: a copy, shared by the
// elements that shared ls.
func (s *lyStyler) refont(ls *layout.Style, es *cssElemStyle) *layout.Style {
	if !s.refonts || ls == nil {
		return ls
	}
	if nl, ok := s.refonted[ls]; ok {
		return nl
	}
	nl := ls
	if f := s.c.refontFace(ls, es); f != ls.Face {
		cp := *ls
		cp.Face = f
		nl = &cp
	}
	if ls.Face == nil {
		return nl // (elements may share the style but not what sets the font)
	}
	if s.refonted == nil {
		s.refonted = map[*layout.Style]*layout.Style{}
	}
	s.refonted[ls] = nl
	return nl
}

func (s *lyStyler) Style(n *html.Node) *layout.Style {
	if n == nil || n.Type != html.ElementNode {
		return nil
	}
	if e, ok := s.styles[n]; ok {
		return e.ls
	}
	es := s.c.cssStyleOf(n, "")
	if e, ok := s.old[n]; ok && e.es == es && !s.bodyOverflows(n, es) {
		e.ls = s.refont(e.ls, e.es)
		if e.ls != nil && (lyHasState(n) || lyIsControl(n) || e.ls.ContentImage != "") {
			if e.ls.AltImage != layout.AltNone {
				// (what it shows may have changed its size)
				if s.refreshReplaced(e.ls, n) != e.ls {
					e.ls = s.compute(es, n, "")
				}
			} else {
				e.ls = s.refreshReplaced(e.ls, n)
			}
		}
		if e.ls != nil && e.ls.ListStyleImage != "" {
			cp := *e.ls
			if s.listImage(&cp, s.c.cssGet(es, "list-style-image")); cp.ListStyleSize != e.ls.ListStyleSize {
				e.ls = &cp
			}
		}
		e.quiet = false
		s.styles[n] = e
		return e.ls
	}
	var ls *layout.Style
	if s.c.generatesBox(n, true, s.st) {
		// elements sharing computed values share their layout style (not
		// out-of-flow ones: their display is their specified one)
		pos := s.c.cssGet(es, "position")
		if es.vals != nil && lyShareable(n) && pos != "absolute" && pos != "fixed" {
			var ok bool
			if ls, ok = s.byVals[es.vals]; !ok {
				ls = s.compute(es, n, "")
				if s.byVals == nil {
					s.byVals = map[*cssVals]*layout.Style{}
				}
				s.byVals[es.vals] = ls
			}
		} else {
			ls = s.compute(es, n, "")
		}
	}
	if e, ok := s.old[n]; ok && ls != nil && e.ls != nil && ls != e.ls {
		if ls.Position != e.ls.Position {
			s.c.anchorPositionChanged(n, e.ls.Position, ls.Position)
		} else if ls.Equal(e.ls) {
			// an equal style is the old one: a box's style pointer changes
			// exactly when its style does (painting and incremental layout
			// tell changes by them)
			ls = e.ls
		}
	}
	s.styles[n] = lyEntry{es: es, ls: ls}
	return ls
}

// bodyOverflows reports whether n is a body whose overflow is the
// viewport's or its own depending on that of the root, which is styled again.
func (s *lyStyler) bodyOverflows(n *html.Node, es *cssElemStyle) bool {
	if !isTag(n, "body") {
		return false
	}
	_, root := s.old[n.Parent]
	return root && (s.c.cssGet(es, "overflow-x") != "visible" || s.c.cssGet(es, "overflow-y") != "visible")
}

// lyShareable reports whether n's layout style depends only on its
// computed values (and its parent's layout style, the same for elements
// that share them), not on replaced() data, a native appearance or its
// tag. Layout never changes a box's style: it makes anonymous boxes
// their own.
func lyShareable(n *html.Node) bool {
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "img", "input", "textarea", "select", "option", "button", "progress", "meter", "iframe":
		return false
	}
	return true
}

// lyHasState reports whether n's layout style depends on state outside
// the cascade (replaced() data).
func lyHasState(n *html.Node) bool {
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "img", "input", "textarea", "select", "option":
		return true
	}
	return false
}

// lyIsControl reports whether n has a native look, which depends on its
// state (controlLook).
func lyIsControl(n *html.Node) bool {
	return isTag(n, "input", "button", "select", "textarea", "progress", "meter")
}

func (s *lyStyler) PseudoStyle(n *html.Node, pseudo string) *layout.Style {
	if n.Type != html.ElementNode {
		return nil
	}
	k := cssStyleKey{n, pseudo}
	if e, ok := s.pseudo[k]; ok {
		return e.ls
	}
	es := s.c.cssStyleOf(n, pseudo)
	if pseudo == "backdrop" {
		s.c.ly.backdrops = true
		ls := s.compute(es, n, pseudo)
		if e, ok := s.oldPseudo[k]; ok && ls != nil && e.ls != nil && ls.Equal(e.ls) {
			ls = e.ls
		}
		s.pseudo[k] = lyEntry{es: es, ls: ls}
		return ls
	}
	if e, ok := s.oldPseudo[k]; ok && e.es == es && !inputPart(pseudo) { // (a part's look depends on more)
		e.ls = s.refont(e.ls, e.es)
		if e.ls != nil && e.ls.ContentImage != "" {
			e.ls = s.refreshReplaced(e.ls, n)
		} else if e.ls != nil && pseudo == "marker" {
			cp := *e.ls
			if s.markerContent(&cp, n, es); cp.Content != e.ls.Content || cp.Display != e.ls.Display {
				e.ls = &cp
			}
		} else if e.ls != nil {
			// the text can depend on attributes and on the list position
			look := e.ls.Control
			if pseudo == fileButton {
				look = s.c.controlLook(n)
			}
			if txt, _ := s.content(n, pseudo, s.c.cssGet(es, "content")); txt != e.ls.Content || look != e.ls.Control {
				cp := *e.ls
				cp.Content, cp.Control = txt, look
				e.ls = &cp
			}
		}
		s.pseudo[k] = e
		return e.ls
	}
	var ls *layout.Style
	if pseudo == "details-content" {
		ls = s.compute(es, n, pseudo)
		if ls == nil {
			ls = &layout.Style{Display: layout.DisplayNone}
		}
	} else if pseudo == "marker" {
		if slices.ContainsFunc(es.matched, func(m cssMatched) bool { return !m.ua }) {
			if ls = s.compute(es, n, pseudo); ls != nil {
				s.markerContent(ls, n, es)
			}
		}
	} else if len(es.matched) > 0 {
		content := s.c.cssGet(es, "content")
		if txt, ok := s.content(n, pseudo, content); ok {
			ls = s.compute(es, n, pseudo)
			if ls != nil {
				if pseudo == "before" || pseudo == "after" {
					ls.ContentImage, ls.ContentDensity = s.contentImage(content)
				}
				if ls.ContentImage != "" {
					s.replaced(ls, n)
				} else {
					ls.Content = txt
				}
			}
		}
	}
	if e, ok := s.oldPseudo[k]; ok && ls != nil && e.ls != nil && ls != e.ls && ls.Equal(e.ls) {
		ls = e.ls
	}
	s.pseudo[k] = lyEntry{es: es, ls: ls}
	return ls
}

// markerContent sets what the ::marker of n with the style ls shows: a text,
// "" for the marker of its list-style, or nothing (display none).
func (s *lyStyler) markerContent(ls *layout.Style, n *html.Node, es *cssElemStyle) {
	v := s.c.cssGet(es, "content")
	ls.Content, _ = s.content(n, "marker", v)
	ls.Display = layout.DisplayInline
	if ls.Content == "" && v != "" && v != "normal" {
		ls.Display = layout.DisplayNone
	}
}

// fileButton is the pseudo-element of the button of a file input.
const fileButton = "file-selector-button"

// content evaluates a computed content value of a pseudo-element: strings,
// counters and quotes; ok false for none/normal (no box).
func (s *lyStyler) content(n *html.Node, pseudo, v string) (string, bool) {
	if inputPart(pseudo) {
		return "", s.c.hasPart(n, pseudo)
	}
	if pseudo == fileButton {
		if hasAttr(n, "multiple") {
			return "Choose Files", isFileInput(n)
		}
		return "Choose File", isFileInput(n)
	}
	switch v {
	case "", "none", "normal":
		return "", false
	}
	var texts []string
	if cssCounts(v) {
		g := &s.c.lyState().generated
		texts = g.texts[cssStyleKey{n, pseudo}]
		g.missed = g.missed || !g.used
	}
	var sb strings.Builder
	for _, x := range cssParseComponents(v) {
		switch {
		case x.isDelim("/"):
			return sb.String(), true // (the alternative text)
		case x.isToken(tkString):
			sb.WriteString(x.tok.value)
		case cssIsCounterFn(&x), x.isIdent("open-quote"), x.isIdent("close-quote"):
			if len(texts) > 0 {
				sb.WriteString(texts[0])
				texts = texts[1:]
			}
		}
	}
	return sb.String(), true
}

func (s *lyStyler) Children(n *html.Node, buf []*html.Node) []*html.Node {
	c := s.c
	add := func(p *html.Node) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			buf = append(buf, ch)
		}
	}
	if root := c.shadowRoots.get(n); root != nil {
		add(root)
		return buf
	}
	if isSlot(n) && c.shadowHosts.get(rootOf(n)) != nil {
		if assigned := c.slottables(n); len(assigned) > 0 {
			return append(buf, assigned...)
		}
	}
	if isTag(n, "template") {
		return buf
	}
	add(n)
	return buf
}

func (s *lyStyler) ScrollOffset(n *html.Node) (float64, float64) {
	if ly := s.c.ly; ly != nil {
		if o, ok := ly.scroll.lookup(n); ok {
			return o[0], o[1]
		}
	}
	return 0, 0
}

// ---------------------------------------------------------------------------
// Mapping computed values

var lyDisplays = map[string]layout.Display{
	"none": layout.DisplayNone, "inline": layout.DisplayInline, "block": layout.DisplayBlock,
	"inline-block": layout.DisplayInlineBlock, "list-item": layout.DisplayListItem, "flow-root": layout.DisplayFlowRoot,
	"contents": layout.DisplayContents, "flex": layout.DisplayFlex, "inline-flex": layout.DisplayInlineFlex,
	"grid": layout.DisplayGrid, "inline-grid": layout.DisplayInlineGrid, "table": layout.DisplayTable,
	"inline-table": layout.DisplayInlineTable, "table-row-group": layout.DisplayTableRowGroup,
	"table-header-group": layout.DisplayTableHeaderGroup, "table-footer-group": layout.DisplayTableFooterGroup,
	"table-row": layout.DisplayTableRow, "table-cell": layout.DisplayTableCell,
	"table-column-group": layout.DisplayTableColumnGroup, "table-column": layout.DisplayTableColumn,
	"table-caption":   layout.DisplayTableCaption,
	"block flow-root": layout.DisplayFlowRoot, "inline flow-root": layout.DisplayInlineBlock,
	"block flex": layout.DisplayFlex, "inline flex": layout.DisplayInlineFlex, "block grid": layout.DisplayGrid,
	"inline grid": layout.DisplayInlineGrid, "block flow": layout.DisplayBlock, "inline flow": layout.DisplayInline,
	"block list-item": layout.DisplayListItem, "list-item block": layout.DisplayListItem, "block table": layout.DisplayTable,
	"inline table": layout.DisplayInlineTable, "-webkit-box": layout.DisplayFlex, "-webkit-inline-box": layout.DisplayInlineFlex,
	"ruby": layout.DisplayRuby, "ruby-text": layout.DisplayRubyText, "block ruby": layout.DisplayBlockRuby,
	"math": layout.DisplayInline, "block math": layout.DisplayBlock,
	"inline-list-item": layout.DisplayInline, "inline list-item": layout.DisplayInline,
}

func lyDisplay(v string) layout.Display {
	if d, ok := lyDisplays[v]; ok {
		return d
	}
	switch {
	case strings.Contains(v, "flex"):
		if strings.Contains(v, "inline") {
			return layout.DisplayInlineFlex
		}
		return layout.DisplayFlex
	case strings.Contains(v, "grid"):
		if strings.Contains(v, "inline") {
			return layout.DisplayInlineGrid
		}
		return layout.DisplayGrid
	case strings.Contains(v, "list-item"):
		return layout.DisplayListItem
	case strings.HasPrefix(v, "inline"):
		return layout.DisplayInline
	}
	return layout.DisplayBlock
}

// Reuse the physical longhand names in shorthand order. These
// properties are read for every box, including ones with no borders.
var (
	lyMargins          = [4]string(cssBlockExpansion("margin"))
	lyPaddings         = [4]string(cssBlockExpansion("padding"))
	lyBorderStyleNames = [4]string(cssBlockExpansion("border-style"))
	lyBorderWidths     = [4]string(cssBlockExpansion("border-width"))
	lyBorderColors     = [4]string(cssBlockExpansion("border-color"))
	lyCornerRadii      = [4]string(cssShorthandLonghands("border-radius"))
)

var lyBorderStyles = map[string]layout.BorderStyle{"none": layout.BorderNone, "hidden": layout.BorderHidden,
	"solid": layout.BorderSolid, "dotted": layout.BorderDotted, "dashed": layout.BorderDashed, "double": layout.BorderDouble,
	"groove": layout.BorderGroove, "ridge": layout.BorderRidge, "inset": layout.BorderInset, "outset": layout.BorderOutset}

// lyBreaks are the values of the break properties that apply to columns.
var lyColumnWraps = map[string]layout.ColumnWrap{"nowrap": layout.ColumnWrapOff, "wrap": layout.ColumnWrapOn}

var lyBreaks = map[string]layout.Break{"avoid": layout.BreakAvoid, "avoid-column": layout.BreakAvoid,
	"column": layout.BreakForce, "always": layout.BreakForce, "all": layout.BreakForce}

var lyOverflows = map[string]layout.Overflow{"visible": layout.OverflowVisible, "hidden": layout.OverflowHidden,
	"clip": layout.OverflowClip, "scroll": layout.OverflowScroll, "auto": layout.OverflowAuto, "overlay": layout.OverflowAuto}

var lyAligns = map[string]layout.Align{
	"normal": layout.AlignNormal, "stretch": layout.AlignStretch, "start": layout.AlignStart, "flex-start": layout.AlignStart,
	"flow-start": layout.AlignStart, "self-start": layout.AlignSelfStart, "end": layout.AlignEnd, "flex-end": layout.AlignEnd,
	"flow-end": layout.AlignEnd, "self-end": layout.AlignSelfEnd,
	"center": layout.AlignCenter, "baseline": layout.AlignBaseline, "first baseline": layout.AlignBaseline,
	"last baseline": layout.AlignLastBaseline, "space-between": layout.AlignSpaceBetween, "space-around": layout.AlignSpaceAround,
	"space-evenly": layout.AlignSpaceEvenly, "left": layout.AlignLeft, "right": layout.AlignRight, "auto": layout.AlignAuto,
	"legacy": layout.AlignNormal, "anchor-center": layout.AlignAnchorCenter,
}

func lyAlign(v string, def layout.Align) layout.Align {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "safe "), "unsafe "))
	v = strings.TrimPrefix(v, "legacy ")
	if a, ok := lyAligns[v]; ok {
		return a
	}
	if f := strings.Fields(v); len(f) > 1 {
		if a, ok := lyAligns[f[len(f)-1]]; ok {
			return a
		}
	}
	return def
}

// compute maps the computed style es of element n (or its pseudo-element)
// to a layout style.
func (s *lyStyler) compute(es *cssElemStyle, n *html.Node, pseudo string) *layout.Style {
	c := s.c
	reads, zoom := c.unitReads, s.zoom
	s.zoom = c.cssZoom(es)
	defer func() {
		s.zoom = zoom
		if c.unitReads != reads {
			es.ofUnits("", c.unitReads.since(reads))
		}
	}()
	get := func(p string) string {
		v := c.cssGet(es, p)
		if v == "currentcolor" {
			// an inherited color property keeps the keyword: the
			// element's own color
			return c.cssGet(es, "color")
		}
		return v
	}
	display := lyDisplay(get("display"))
	if pseudo == layout.PickerIndicator && !isDateInput(n) && !s.overruled(es, "display") {
		display = layout.DisplayListItem
	}
	if display == layout.DisplayNone {
		return nil
	}
	es.computedVals().forLayout(es.matched)
	st := layout.NewStyle()
	st.Display = display
	if st.Display == layout.DisplayFlowRoot || st.Display == layout.DisplayInlineBlock {
		if spec, _, _ := c.cssSpecified(es, "display"); spec != "" {
			st.LineClamp = c.cssLineClamp(es, strings.ToLower(spec))
		}
	}
	fs := c.cssFontSize(es)
	st.Zoom, st.FontSize = s.zoom, fs*s.zoom
	length := func(p string) layout.Length { return s.length(es, get(p), fs) }

	switch get("position") {
	case "relative":
		st.Position = layout.PositionRelative
	case "absolute":
		st.Position = layout.PositionAbsolute
	case "fixed":
		st.Position = layout.PositionFixed
	case "sticky", "-webkit-sticky":
		st.Position = layout.PositionSticky
	}
	if st.Position == layout.PositionAbsolute || st.Position == layout.PositionFixed {
		// layout blockifies it, but places it in its line when it was
		// inline-level (its static position)
		spec, _, _ := c.cssSpecified(es, "display")
		if spec == "" {
			spec = "inline"
		}
		if d := lyDisplay(spec); d.IsInlineLevel() {
			st.Display = d
		}
	}
	// left and right are line-left and line-right; inline-start is
	// line-right right to left (css-logical-1 §2.3)
	rtl := get("direction") == "rtl"
	switch f := get("float"); {
	case f == "left" || f == "inline-start" && !rtl || f == "inline-end" && rtl:
		st.Float = layout.FloatLeft
	case f == "right" || f == "inline-end" || f == "inline-start":
		st.Float = layout.FloatRight
	}
	switch cl := get("clear"); {
	case cl == "left" || cl == "inline-start" && !rtl || cl == "inline-end" && rtl:
		st.Clear = layout.ClearLeft
	case cl == "right" || cl == "inline-end" || cl == "inline-start":
		st.Clear = layout.ClearRight
	case cl == "both":
		st.Clear = layout.ClearBoth
	}
	for i, p := range [4]string{"top", "right", "bottom", "left"} {
		st.Inset[i] = length(p)
	}
	if z := get("z-index"); z != "auto" {
		if v, err := strconv.Atoi(z); err == nil {
			st.ZIndex, st.ZAuto = v, false
		}
	}
	if get("box-sizing") == "border-box" {
		st.BoxSizing = layout.BorderBox
	}
	st.Width = s.size(es, "width", fs)
	st.Height = s.size(es, "height", fs)
	st.MinWidth = length("min-width")
	st.MinHeight = length("min-height")
	st.MaxWidth = length("max-width")
	st.MaxHeight = length("max-height")
	// a table part of a table that collapses its borders
	collapsing := st.Display >= layout.DisplayTable && st.Display <= layout.DisplayTableColumn && get("border-collapse") == "collapse"
	for i := range lyMargins {
		st.Margin[i] = length(lyMargins[i])
		st.Padding[i] = length(lyPaddings[i])
		bs := lyBorderStyles[get(lyBorderStyleNames[i])]
		if collapsing {
			// a collapsed border draws inset as ridge and outset as
			// groove (CSS 2.1 §17.6.3)
			switch bs {
			case layout.BorderInset:
				bs = layout.BorderRidge
			case layout.BorderOutset:
				bs = layout.BorderGroove
			}
		}
		st.BorderSt[i] = bs
		if bs > layout.BorderHidden {
			st.Border[i] = s.line(get(lyBorderWidths[i]))
		}
		st.BorderCol[i] = lyColor(get(lyBorderColors[i]))
		if bs >= layout.BorderGroove && bs <= layout.BorderOutset && !collapsing && c.lyBorderCurrentColor(es, lyBorderColors[i]) {
			// Blink paints a groove, ridge, inset or outset border whose
			// color is currentcolor in the shades of #eeeeee, whatever
			// the text's color (not a collapsed table border)
			st.BorderCol[i] = color.NRGBA{0xee, 0xee, 0xee, 0xff}
		}
	}
	for i, prop := range lyCornerRadii {
		v := get(prop)
		if v == "" || v == "0px" {
			continue
		}
		parts := lyFields(v)
		st.Radius[i].X = s.length(es, parts[0], fs)
		st.Radius[i].Y = st.Radius[i].X
		if len(parts) > 1 {
			st.Radius[i].Y = s.length(es, parts[1], fs)
		}
	}
	st.OverflowX = lyOverflows[get("overflow-x")]
	st.OverflowY = lyOverflows[get("overflow-y")]
	if v := get("resize"); v != "none" {
		st.Resize = lyResizes[v]
	}
	if st.OverflowX == layout.OverflowVisible && st.OverflowY != layout.OverflowVisible && st.OverflowY != layout.OverflowClip {
		st.OverflowX = layout.OverflowAuto
	}
	if st.OverflowY == layout.OverflowVisible && st.OverflowX != layout.OverflowVisible && st.OverflowX != layout.OverflowClip {
		st.OverflowY = layout.OverflowAuto
	}
	switch st.Display {
	case layout.DisplayTableRow, layout.DisplayTableRowGroup, layout.DisplayTableHeaderGroup, layout.DisplayTableFooterGroup,
		layout.DisplayTableColumn, layout.DisplayTableColumnGroup:
		// (overflow does not apply to them)
		st.OverflowX, st.OverflowY = layout.OverflowVisible, layout.OverflowVisible
	}
	if pseudo == "" && (st.OverflowX != layout.OverflowVisible || st.OverflowY != layout.OverflowVisible) && n.Namespace == "" {
		// the overflow of the root (or the body) is the viewport's: the
		// element itself doesn't clip
		if doc := c.ownerDocument(n); doc != nil && (documentElement(doc) == n || isTag(n, "body") && c.viewportOverflowElement(doc) == n) {
			st.OverflowX, st.OverflowY = layout.OverflowVisible, layout.OverflowVisible
		}
	}
	switch get("visibility") {
	case "hidden":
		st.Visibility = layout.Hidden
	case "collapse":
		st.Visibility = layout.Collapse
	}
	if v, err := strconv.ParseFloat(get("opacity"), 64); err == nil {
		st.Opacity = v
	}
	if ar := get("aspect-ratio"); ar != "" && ar != "auto" {
		st.AspectRatio = lyRatio(ar)
		st.AspectRatioAuto = strings.HasPrefix(ar, "auto ")
	}
	st.WritingMode = lyWritingModes[get("writing-mode")]
	if pseudo == "" && n.Parent == c.doc {
		if v := get("scrollbar-gutter"); v == "stable" || v == "stable both-edges" {
			st.GutterBoth = v == "stable both-edges"
			st.Gutter = s.viewportGutter(n, get("scrollbar-width"), st.WritingMode.Vertical(), fs)
		}
	}
	inlineSize := layout.ContainSizeW
	if st.WritingMode.Vertical() {
		inlineSize = layout.ContainSizeH
	}
	for _, v := range strings.Fields(get("contain")) {
		switch v {
		case "layout":
			st.Contain |= layout.ContainLayout
		case "paint":
			st.Contain |= layout.ContainPaint
		case "content":
			st.Contain |= layout.ContainLayout | layout.ContainPaint
		case "strict":
			st.Contain |= layout.ContainLayout | layout.ContainPaint | layout.ContainSizeW | layout.ContainSizeH
		case "size":
			st.Contain |= layout.ContainSizeW | layout.ContainSizeH
		case "inline-size":
			st.Contain |= inlineSize
		}
	}
	// Query units depend on the container. Keep the contents from
	// feeding back into the size of the very axis they query.
	for _, v := range strings.Fields(get("container-type")) {
		switch v {
		case "size":
			st.Contain |= layout.ContainSizeQuery | layout.ContainSizeW | layout.ContainSizeH
		case "inline-size":
			st.Contain |= layout.ContainSizeQuery | inlineSize
		}
	}
	st.RubyUnder = get("ruby-position") == "under"
	st.RubyNoOverhang = get("ruby-overhang") == "none"
	switch get("ruby-align") {
	case "start":
		st.RubyAlign = layout.RubyStart
	case "center":
		st.RubyAlign = layout.RubyCenter
	case "space-between":
		st.RubyAlign = layout.RubySpaceBetween
	}
	switch get("content-visibility") {
	case "auto":
		// layout, paint and style containment; size containment while
		// its contents are skipped (layout/contain.go)
		st.Contain |= layout.ContainLayout | layout.ContainPaint
		st.ContentVisibility = layout.CVAuto
	case "hidden":
		st.Contain |= layout.ContainLayout | layout.ContainPaint
		st.ContentVisibility = layout.CVHidden
		s.c.lyState().hiddenCV = true
	}
	st.IntrinsicW = s.intrinsicSize(es, get("contain-intrinsic-width"), fs)
	st.IntrinsicH = s.intrinsicSize(es, get("contain-intrinsic-height"), fs)
	if st.ContentVisibility == layout.CVAuto {
		// it remembers its size, as contain-intrinsic-size: auto says
		st.IntrinsicW.Auto, st.IntrinsicH.Auto = true, true
	}
	if st.ContentVisibility == layout.CVAuto || st.IntrinsicW.Auto || st.IntrinsicH.Auto {
		s.c.lyState().avStyles = true
	}
	st.Isolated = get("isolation") == "isolate" || get("mix-blend-mode") != "normal" ||
		get("filter") != "none" || get("backdrop-filter") != "none" || get("clip-path") != "none" ||
		get("mask-image") != "none" || get("perspective") != "none" || get("transform-style") == "preserve-3d" ||
		lyWillChangeIsolates(get("will-change"))
	st.FixedCB = get("perspective") != "none" || get("transform-style") == "preserve-3d"
	if pseudo != "" || documentElement(c.ownerDocument(n)) != n {
		st.FixedCB = st.FixedCB || get("filter") != "none" || get("backdrop-filter") != "none" ||
			lyWillChangeContains(get("will-change"), true)
	} else {
		// the root's filters don't contain its fixed descendants; its
		// transform, perspective and containment do (Chrome)
		st.FixedCB = st.FixedCB || lyWillChangeContains(get("will-change"), false)
	}

	// text
	st.FontFamily = lyFamilies(get("font-family"))
	st.IconFont = len(st.FontFamily) > 0 && lyIsIconFont(st.FontFamily[0])
	if w, err := strconv.Atoi(get("font-weight")); err == nil {
		st.FontWeight = w
	}
	fst := get("font-style")
	if fst == "italic" || strings.HasPrefix(fst, "oblique") {
		st.Italic = true
	}
	st.Face = c.styleFont(st, es)
	switch lh := get("line-height"); {
	case lh == "normal" || lh == "":
	case strings.HasSuffix(lh, "px"):
		st.LineHeight = s.px(es, lh, fs)
	default:
		if f, err := strconv.ParseFloat(lh, 64); err == nil {
			st.LineHeightNum = f
		} else if l := s.length(es, lh, fs); l.Kind == layout.LengthFixed {
			st.LineHeight = l.Or(st.FontSize, 0)
		}
		st.LineHeightZero = st.LineHeight <= 0 && st.LineHeightNum <= 0
	}
	if v := get("letter-spacing"); v != "normal" {
		st.LetterSpacing = s.px(es, v, fs)
	}
	if v, k, r, f := get("font-variant-ligatures"), get("font-kerning"), get("text-rendering"), get("font-feature-settings"); v != "normal" || k == "none" || r != "auto" || f != "normal" {
		st.LigaturesOff, st.LigaturesOn = layout.ParseLigatures(v, k, r, f)
	}
	if v := get("font-variant-caps"); v != "normal" && get("font-synthesis-small-caps") != "none" {
		st.Caps = capsOf(v)
		st.CapsScale = font.SmallCapsScale(st.FontSize, c.page.profile().DevicePixelRatio)
	}
	if v := get("font-variant-emoji"); v != "normal" {
		st.EmojiVariant = layout.ParseEmojiVariant(v)
	}
	st.Lang = cssLocale(get("-webkit-locale"))
	if v := get("word-spacing"); v != "normal" {
		st.WordSpacing = s.px(es, v, fs)
	}
	st.TextTransform = cssTextCase(get("text-transform"))
	st.TextSecurity = lyTextSecurity(get("-webkit-text-security"))
	collapse, wrap := get("white-space-collapse"), get("text-wrap-mode")
	switch {
	case collapse == "break-spaces":
		st.WhiteSpace = layout.WhiteSpaceBreakSpaces
	case collapse == "preserve" && wrap == "nowrap":
		st.WhiteSpace = layout.WhiteSpacePre
	case collapse == "preserve" || collapse == "preserve-spaces":
		st.WhiteSpace = layout.WhiteSpacePreWrap
	case collapse == "preserve-breaks":
		st.WhiteSpace = layout.WhiteSpacePreLine
	case wrap == "nowrap":
		st.WhiteSpace = layout.WhiteSpaceNowrap
	}
	switch get("word-break") {
	case "break-all":
		st.WordBreak = layout.WordBreakBreakAll
	case "keep-all":
		st.WordBreak = layout.WordBreakKeepAll
	case "break-word":
		st.WordBreak = layout.WordBreakBreakWord
	}
	switch get("line-break") {
	case "loose":
		st.LineBreak = layout.LineBreakLoose
	case "normal":
		st.LineBreak = layout.LineBreakNormal
	case "strict":
		st.LineBreak = layout.LineBreakStrict
	case "anywhere":
		st.LineBreak = layout.LineBreakAnywhere
	}
	switch get("text-wrap-style") {
	case "balance":
		st.TextWrap = layout.TextWrapBalance
	case "pretty":
		st.TextWrap = layout.TextWrapPretty
	}
	switch get("hyphens") {
	case "none":
		st.NoHyphens = true
	case "auto":
		if st.Hyphens = hyphenate.For(st.Lang); st.Hyphens != nil {
			st.HyphenLimits = cssHyphenLimits(get("hyphenate-limit-chars"))
		}
	}
	if hc := get("hyphenate-character"); strings.HasPrefix(hc, `"`) {
		if v := cssTrimWS(cssParseComponents(hc)); len(v) == 1 && v[0].isToken(tkString) {
			st.HyphenatorSet, st.Hyphenator = true, v[0].tok.value
		}
	}
	switch get("overflow-wrap") {
	case "break-word":
		st.OverflowWrap = layout.OverflowWrapBreakWord
	case "anywhere":
		st.OverflowWrap = layout.OverflowWrapAnywhere
	}
	st.RTL = get("direction") == "rtl"
	ta := get("text-align")
	switch ta {
	case "-webkit-left":
		st.WebkitAlign = layout.WebkitLeft
	case "-webkit-center":
		st.WebkitAlign = layout.WebkitCenter
	case "-webkit-right":
		st.WebkitAlign = layout.WebkitRight
	}
	st.TextAlign = textAlign(ta)
	if v := get("text-align-last"); v != "auto" && v != "" {
		st.TextAlignLast = textAlign(v) + 1
	}
	ti := get("text-indent")
	ti, st.IndentEachLine = strings.CutSuffix(ti, " each-line")
	ti, st.IndentHanging = strings.CutSuffix(ti, " hanging")
	st.TextIndent = s.length(es, ti, fs)
	switch va := get("vertical-align"); va {
	case "baseline":
	case "middle":
		st.VerticalAlign = layout.VAMiddle
	case "sub":
		st.VerticalAlign = layout.VASub
	case "super":
		st.VerticalAlign = layout.VASuper
	case "text-top":
		st.VerticalAlign = layout.VATextTop
	case "text-bottom":
		st.VerticalAlign = layout.VATextBottom
	case "top":
		st.VerticalAlign = layout.VATop
	case "bottom":
		st.VerticalAlign = layout.VABottom
	default:
		st.VerticalAlign = layout.VALength
		st.VerticalLen = s.length(es, va, fs)
	}
	if get("text-overflow") == "ellipsis" {
		st.TextOverflow = 1
	}
	st.Color = lyColor(get("color"))
	switch get("text-orientation") {
	case "upright":
		st.TextOrientation = layout.OrientUpright
	case "sideways", "sideways-right":
		st.TextOrientation = layout.OrientSideways
	}
	st.TextCombine = get("text-combine-upright") == "all"
	if st.WritingMode == layout.VerticalRL || st.WritingMode == layout.VerticalLR {
		// text-underline-position: auto puts it on the right of Japanese
		// and Korean vertical text (css-text-decor-4 §2.3), as Chrome does
		switch tup := get("text-underline-position"); {
		case strings.Contains(tup, "right"):
			st.UnderlineRight = true
		case strings.Contains(tup, "left"):
		default:
			lang := strings.ToLower(st.Lang)
			st.UnderlineRight = lang == "ja" || lang == "ko" || strings.HasPrefix(lang, "ja-") || strings.HasPrefix(lang, "ko-")
		}
	}
	if ems := get("text-emphasis-style"); ems != "none" && ems != "" {
		lyEmphasis(st, cssResolveEmphasisStyle(ems, get("writing-mode")), get("text-emphasis-position"), get("text-emphasis-color"))
	}
	if v := get("-webkit-text-fill-color"); v != "" && v != "currentcolor" {
		if col := lyColor(v); col != st.Color {
			st.TextFill = &col
		}
	}
	if w := s.px(es, get("-webkit-text-stroke-width"), fs); w > 0 {
		k := layout.TextStroke{Width: w, Color: st.Color, First: strings.HasPrefix(get("paint-order"), "stroke")}
		if v := get("-webkit-text-stroke-color"); v != "currentcolor" {
			k.Color = lyColor(v)
		}
		if k.Color.A > 0 {
			st.TextStroke = &k
		}
	}
	st.TextShadow = s.shadows(es, get("text-shadow"), fs, st.Color)
	st.BoxShadow = s.shadows(es, get("box-shadow"), fs, st.Color)
	s.outline(st, es, get, fs)
	if v := get("tab-size"); v != "8" {
		if ts, err := strconv.ParseFloat(v, 64); err == nil {
			st.TabSize = ts
		} else {
			st.TabSize, st.TabLen = s.px(es, v, fs), true
		}
	}
	st.PointerEvents = get("pointer-events") != "none"
	s.decorations(st, es, get, n, pseudo, fs)

	// backgrounds
	st.BgColor = lyColor(get("background-color"))
	img := get("background-image")
	if img != "" && img != "none" {
		st.BgLayers = s.backgrounds(es, img, fs)
	}
	if v := get("background-clip"); v != "border-box" && st.BgColor.A > 0 {
		// (the bottom layer's)
		clips := lySplitComma(v)
		st.BgClip = lyArea(clips[(max(1, len(lySplitComma(img)))-1)%len(clips)])
	}
	if img := get("mask-image"); img != "" && img != "none" {
		st.MaskLayers = s.imageLayers(es, img, fs, true)
	}
	if img := get("border-image-source"); img != "" && img != "none" {
		st.BorderImage = s.borderImage(es, img, fs)
	}
	st.Filter = s.filter(es, get("filter"), fs, st.Color)
	st.BackdropFilter = s.filter(es, get("backdrop-filter"), fs, st.Color)
	st.Blend = layout.ParseBlendMode(get("mix-blend-mode"))

	// lists
	st.ListStyleType = get("list-style-type")
	if get("list-style-position") == "inside" {
		st.ListStylePosition = layout.ListInside
	}
	s.listImage(st, get("list-style-image"))

	// flex and grid
	switch get("flex-direction") {
	case "row-reverse":
		st.FlexDirection = layout.FlexRowReverse
	case "column":
		st.FlexDirection = layout.FlexColumn
	case "column-reverse":
		st.FlexDirection = layout.FlexColumnReverse
	}
	switch get("flex-wrap") {
	case "wrap":
		st.FlexWrap = layout.FlexWrapOn
	case "wrap-reverse":
		st.FlexWrap = layout.FlexWrapReverse
	}
	if v, err := strconv.ParseFloat(get("flex-grow"), 64); err == nil {
		st.FlexGrow = v
	}
	if v, err := strconv.ParseFloat(get("flex-shrink"), 64); err == nil {
		st.FlexShrink = v
	}
	if fb := get("flex-basis"); fb == "content" {
		st.FlexBasis = layout.Length{Kind: layout.LengthContent}
	} else {
		st.FlexBasis = s.length(es, fb, fs)
	}
	if v, err := strconv.Atoi(get("order")); err == nil {
		st.Order = v
	}
	st.JustifyContent = lyAlign(get("justify-content"), layout.AlignNormal)
	st.AlignItems = lyAlign(get("align-items"), layout.AlignNormal)
	st.AlignSelf = lyAlign(get("align-self"), layout.AlignAuto)
	switch get("text-box-trim") {
	case "trim-start":
		st.TextBoxTrim = layout.TrimStart
	case "trim-end":
		st.TextBoxTrim = layout.TrimEnd
	case "trim-both":
		st.TextBoxTrim = layout.TrimStart | layout.TrimEnd
	}
	if st.TextBoxTrim != 0 {
		edges := map[string]layout.TextEdge{"cap": layout.EdgeCap, "ex": layout.EdgeEx, "alphabetic": layout.EdgeAlphabetic}
		e := strings.Fields(get("text-box-edge"))
		if len(e) > 0 {
			st.TextBoxOver = edges[e[0]]
			if len(e) > 1 {
				st.TextBoxUnder = edges[e[1]]
			}
		}
	}
	if v, err := strconv.ParseFloat(get("-webkit-box-flex"), 64); err == nil && v > 0 {
		st.BoxFlex = v
	}
	if v, err := strconv.Atoi(get("-webkit-box-ordinal-group")); err == nil && v > 1 {
		st.BoxOrdinal = v - 1
	}
	if d := get("display"); d == "-webkit-box" || d == "-webkit-inline-box" {
		// Chrome lays out the legacy box as a flex container whose
		// direction, packing and alignment come from -webkit-box-*
		st.LegacyBox = true
		vertical := get("-webkit-box-orient") == "vertical" || get("-webkit-box-orient") == "block-axis"
		reverse := get("-webkit-box-direction") == "reverse"
		switch {
		case vertical && reverse:
			st.FlexDirection = layout.FlexColumnReverse
		case vertical:
			st.FlexDirection = layout.FlexColumn
		case reverse:
			st.FlexDirection = layout.FlexRowReverse
		default:
			st.FlexDirection = layout.FlexRow
		}
		st.FlexWrap = layout.FlexNoWrap
		st.JustifyContent = map[string]layout.Align{"end": layout.AlignEnd, "center": layout.AlignCenter, "justify": layout.AlignSpaceBetween}[get("-webkit-box-pack")]
		if st.JustifyContent == layout.AlignNormal {
			st.JustifyContent = layout.AlignStart
		}
		st.AlignItems = map[string]layout.Align{"start": layout.AlignStart, "end": layout.AlignEnd, "center": layout.AlignCenter, "baseline": layout.AlignBaseline}[get("-webkit-box-align")]
		if st.AlignItems == layout.AlignNormal {
			st.AlignItems = layout.AlignStretch
		}
	}
	st.AlignContent = lyAlign(get("align-content"), layout.AlignNormal)
	st.JustifyItems = lyAlign(get("justify-items"), layout.AlignNormal)
	st.JustifySelf = lyAlign(get("justify-self"), layout.AlignAuto)
	if v := get("justify-self"); strings.HasSuffix(v, "self-start") || strings.HasSuffix(v, "self-end") {
		// the box's own start edge in the (horizontal) inline axis: its
		// direction, or its block start when its writing is vertical
		start := layout.AlignLeft
		switch wm := lyWritingModes[get("writing-mode")]; {
		case wm.FlowRL():
			start = layout.AlignRight
		case wm.Vertical():
		case st.RTL:
			start = layout.AlignRight
		}
		st.JustifySelf = start
		if strings.HasSuffix(v, "self-end") {
			st.JustifySelf = layout.AlignRight
			if start == layout.AlignRight {
				st.JustifySelf = layout.AlignLeft
			}
		}
	}
	safe := func(prop string) bool { return strings.HasPrefix(get(prop), "safe ") }
	st.JustifySelfSafe, st.AlignSelfSafe = safe("justify-self"), safe("align-self")
	st.JustifyItemsSafe, st.AlignItemsSafe = safe("justify-items"), safe("align-items")
	if g := get("row-gap"); g != "normal" {
		st.RowGap = s.length(es, g, fs)
	} else {
		st.RowGap = layout.Auto
	}
	if g := get("column-gap"); g != "normal" {
		st.ColumnGap = s.length(es, g, fs)
	} else {
		st.ColumnGap = layout.Auto
	}
	if n, err := strconv.Atoi(get("column-count")); err == nil && n > 0 {
		st.ColumnCount = n
	}
	if w := get("column-width"); w != "auto" && w != "" {
		st.ColumnWidth = s.length(es, w, fs)
	}
	if h := get("column-height"); h != "auto" && h != "" {
		st.ColumnHeight = s.length(es, h, fs)
	}
	st.ColumnWrap = lyColumnWraps[get("column-wrap")]
	st.ColumnFillAuto = get("column-fill") == "auto"
	st.ColumnSpanAll = get("column-span") == "all"
	if rs := lyBorderStyles[get("column-rule-style")]; rs > layout.BorderHidden {
		st.ColumnRule = layout.Outline{Width: s.line(get("column-rule-width")), Style: rs, Color: lyColor(get("column-rule-color"))}
	}
	st.BreakBefore, st.BreakAfter = lyBreaks[get("break-before")], lyBreaks[get("break-after")]
	st.BreakInside = lyBreaks[get("break-inside")]
	if get("scroll-initial-target") == "nearest" {
		st.InitialScrollTarget = true
		if ly := c.lyState(); ly.initial == nil {
			ly.initial = new(initialScrolls)
		}
	}
	st.NoScrollAnchor = get("overflow-anchor") == "none"
	st.Orphans, _ = strconv.Atoi(get("orphans"))
	st.Widows, _ = strconv.Atoi(get("widows"))
	if st.Display == layout.DisplayGrid || st.Display == layout.DisplayInlineGrid {
		cols, rows := get("grid-template-columns"), get("grid-template-rows")
		st.GridTemplateColumns, st.SubgridColumns = s.tracks(es, cols, fs), strings.HasPrefix(cols, "subgrid")
		st.GridTemplateRows, st.SubgridRows = s.tracks(es, rows, fs), strings.HasPrefix(rows, "subgrid")
		st.GridAutoColumns = s.autoTracks(es, get("grid-auto-columns"), fs)
		st.GridAutoRows = s.autoTracks(es, get("grid-auto-rows"), fs)
		af := get("grid-auto-flow")
		switch {
		case strings.Contains(af, "column") && strings.Contains(af, "dense"):
			st.GridAutoFlow = layout.FlowColumnDense
		case strings.Contains(af, "column"):
			st.GridAutoFlow = layout.FlowColumn
		case strings.Contains(af, "dense"):
			st.GridAutoFlow = layout.FlowRowDense
		}
		if areas := get("grid-template-areas"); areas != "none" && areas != "" {
			st.GridAreas, _ = cssGridAreas(areas)
		}
	}
	st.GridColumnStart = lyGridLine(get("grid-column-start"))
	st.GridColumnEnd = lyGridLine(get("grid-column-end"))
	st.GridRowStart = lyGridLine(get("grid-row-start"))
	st.GridRowEnd = lyGridLine(get("grid-row-end"))

	// tables
	st.BorderCollapse = get("border-collapse") == "collapse"
	st.HideEmptyCells = get("empty-cells") == "hide"
	if bsp := lyFields(get("border-spacing")); len(bsp) > 0 {
		st.BorderSpacingX = s.px(es, bsp[0], fs)
		st.BorderSpacingY = st.BorderSpacingX
		if len(bsp) > 1 {
			st.BorderSpacingY = s.px(es, bsp[1], fs)
		}
	}
	st.TableFixed = get("table-layout") == "fixed"
	st.CaptionBottom = get("caption-side") == "bottom"

	st.Transform = s.transform(es, get, fs)
	s.clip(st, es, get, fs)
	if pseudo == fileButton {
		st.NativeAppearance, st.DarkScheme = s.nativeAppearance(es, n, get), c.cssUsedDark(es)
		st.Control = c.controlLook(n)
	} else if inputPart(pseudo) {
		s.partStyle(st, es, n, pseudo, get)
	}
	if pseudo == "" && (n.Namespace == "" || n.Namespace == "svg" && n.Data == "svg") {
		switch get("object-fit") {
		case "contain":
			st.ObjectFit = layout.ObjectContain
		case "cover":
			st.ObjectFit = layout.ObjectCover
		case "none":
			st.ObjectFit = layout.ObjectNone
		case "scale-down":
			st.ObjectFit = layout.ObjectScaleDown
		}
		// one to four values (object-position: center; right 20px top 10px)
		if op := lyFields(get("object-position")); len(op) > 0 {
			x, y := s.bgPosition(es, op, fs)
			st.ObjectPosition = [2]layout.Length{x, y}
		}
		if n.Namespace == "" {
			if isTag(n, "textarea", "input") {
				st.CaretColor = st.Color
				if col := get("caret-color"); col != "auto" && col != "currentcolor" {
					st.CaretColor = lyColor(col)
				}
			}
			if isTag(n, "textarea", "input", "select") {
				st.FieldSizingContent = get("field-sizing") == "content"
			}
			if !isTag(n, "button", "input", "select", "textarea") { // as in Chrome
				st.ContentImage, st.ContentDensity = s.contentImage(get("content"))
			}
			if isTag(n, "option") {
				if bg, fg, ok := c.chosenColors(es, n); ok {
					st.BgColor, st.Color = bg, fg
				}
			}
			st.NativeAppearance = s.nativeAppearance(es, n, get)
			if isTag(n, "input", "button", "select", "textarea", "progress", "meter", "iframe", "frame") {
				st.DarkScheme = c.cssUsedDark(es) // (their look; a frame's canvas)
			}
			s.replaced(st, n)
			st.MenuList = s.c.cssMenuList(es)
		}
		if n.Parent != nil && n.Parent.Type == html.DocumentNode {
			st.DarkScheme = c.cssUsedDark(es) // (the canvas's color)
		}
	}
	s.anchorStyle(st, es, n, get, fs)
	return st
}

// lyWillChangeContains reports whether a will-change value names a
// property whose non-initial values make the box the containing block of
// its fixed positioned descendants, which makes it one (as in Chrome);
// filters counts filter and backdrop-filter, which don't on the root.
func lyWillChangeContains(v string, filters bool) bool {
	for _, p := range strings.Split(v, ",") {
		switch strings.TrimSpace(p) {
		case "transform", "translate", "rotate", "scale", "perspective", "contain":
			return true
		case "filter", "backdrop-filter":
			if filters {
				return true
			}
		}
	}
	return false
}

// lyWillChangeIsolates reports whether a will-change value names a
// property whose non-initial values make a stacking context, which makes
// one (css-will-change-1).
func lyWillChangeIsolates(v string) bool {
	for _, p := range strings.Split(v, ",") {
		switch strings.TrimSpace(p) {
		case "opacity", "transform", "translate", "rotate", "scale", "filter", "backdrop-filter", "isolation",
			"mix-blend-mode", "clip-path", "mask", "mask-image", "perspective", "contain":
			return true
		}
	}
	return false
}

// nativeAppearance reports whether a form control keeps its native look
// (or an iframe its UA border):
// appearance is not none and the author has set none of the properties
// that make Chrome paint it with CSS instead (background, border, border
// radius).
func (s *lyStyler) nativeAppearance(es *cssElemStyle, n *html.Node, get func(string) string) bool {
	switch n.Data {
	case "input", "button", "select", "textarea", "progress", "meter":
	case "iframe":
		get = func(string) string { return "" } // has no appearance
	default:
		return false
	}
	if get("appearance") == "none" || isFileInput(n) && es.pseudo == "" {
		return false
	}
	if n.Data == "meter" {
		return true
	}
	if n.Data == "input" {
		switch inputType(n) {
		case "checkbox", "radio", "range":
			return true // (their boxes are the control's own)
		}
	}
	return !s.c.cssAuthorStyledControl(es, n.Data == "iframe")
}

// cssAuthorStyledControl reports whether the author gave a control a
// background or border, which end its native look; onlyBorder: whether a
// border.
func (c *Context) cssAuthorStyledControl(es *cssElemStyle, onlyBorder bool) bool {
	for _, p := range authorStyledControlProps {
		if onlyBorder && strings.HasPrefix(p, "background") {
			continue
		}
		if _, _, m, ok := c.cssDeclFor(es, p); ok && (m == nil || !m.ua) {
			return true
		}
	}
	return false
}

// chosenColors returns the colors of an option selected in a list box,
// whatever the author's.
func (c *Context) chosenColors(es *cssElemStyle, n *html.Node) (bg, fg color.NRGBA, ok bool) {
	sel := c.selectOf(n)
	if sel == nil || !layout.ListBox(sel) || !c.optionSelected(n) {
		return bg, fg, false
	}
	dark, off := c.cssUsedDark(es), c.isDisabled(n) || c.isDisabled(sel)
	bg, fg = color.NRGBA{0xce, 0xce, 0xce, 255}, color.NRGBA{0x10, 0x10, 0x10, 255}
	if dark {
		bg, fg = color.NRGBA{0x54, 0x54, 0x54, 255}, color.NRGBA{255, 255, 255, 255}
	}
	if c.focused == sel {
		if fg = (color.NRGBA{255, 255, 255, 255}); off {
			bg = color.NRGBA{0xc8, 0xc8, 0xc8, 255}
		} else if bg = (color.NRGBA{0x19, 0x67, 0xd2, 255}); dark {
			bg, fg = color.NRGBA{0x99, 0xc8, 0xff, 255}, color.NRGBA{0x3b, 0x3b, 0x3b, 255}
		}
	}
	if off && c.focused != sel {
		fg = lyColor(c.cssGet(es, "color"))
	}
	return bg, fg, true
}

var authorStyledControlProps = func() []string {
	ps := []string{"background-color", "background-image"}
	for i := range lyBorderWidths {
		ps = append(ps, lyBorderWidths[i], lyBorderStyleNames[i], lyBorderColors[i])
	}
	return append(ps, lyCornerRadii[:]...)
}()

// size returns width or height without layout (the computed value).
func (s *lyStyler) size(es *cssElemStyle, prop string, fs float64) layout.Length {
	spec, _, inherit := s.c.cssSpecified(es, prop)
	if inherit {
		if ps := s.c.cssParentStyle(es); ps != nil {
			return s.size(ps, prop, s.c.cssFontSize(ps))
		}
		return layout.Auto
	}
	if spec == "" {
		return layout.Auto
	}
	spec = strings.ToLower(strings.TrimSpace(spec))
	switch spec {
	case "initial", "unset", "revert", "revert-layer":
		return layout.Auto
	case "-webkit-fill-available", "stretch":
		return layout.Stretch
	}
	return s.length(es, spec, fs)
}

// lyNatural sets st's natural size to that of the loaded image im: an
// SVG's from its root's width and height alone, else only its viewBox's
// ratio.
func lyNatural(st *layout.Style, im image.Image) {
	st.HasNatural = true
	if sv, ok := im.(*paint.SVG); ok {
		st.NaturalW, st.NaturalH, st.NaturalRatio = sv.NaturalSize()
		return
	}
	b := im.Bounds()
	st.NaturalW, st.NaturalH = float64(b.Dx()), float64(b.Dy())
	if b.Dy() > 0 {
		st.NaturalRatio = st.NaturalW / st.NaturalH
	}
}

// listImage sets st's list-style-image, and its size once it is loaded.
func (s *lyStyler) listImage(st *layout.Style, v string) {
	if v == "none" {
		return
	}
	v, d := s.imageSet(v)
	if !strings.HasPrefix(v, "url(") {
		return
	}
	st.ListStyleImage, st.ListStyleSize = lyURL(v), [2]float64{}
	if ly := s.c.ly; ly != nil {
		if im := ly.images[st.ListStyleImage]; im != nil {
			var n layout.Style
			lyNatural(&n, im)
			lyDensity(&n, d)
			w, h := n.NaturalW, n.NaturalH
			if w == 0 && h == 0 {
				// an image without a size takes the size of a bullet
				f, _ := st.Font()
				w = f.Metrics(st.FontSize).Ascent / 2
				h = w
				if r := n.NaturalRatio; r > 1 {
					h = w / r
				} else if r > 0 {
					w = h * r
				}
			}
			switch {
			case w == 0 && n.NaturalRatio > 0:
				w = h * n.NaturalRatio
			case h == 0 && n.NaturalRatio > 0:
				h = w / n.NaturalRatio
			case w == 0:
				w = h
			case h == 0:
				h = w
			}
			z := st.Zoom
			if z == 0 || n.NaturalW == 0 && n.NaturalH == 0 {
				z = 1 // (the font size is zoomed)
			}
			st.ListStyleSize = [2]float64{w * z, h * z}
		}
	}
}

// lyDensity divides st's natural size by its image's density.
func lyDensity(st *layout.Style, d float64) {
	if d > 0 {
		st.NaturalW, st.NaturalH = dense(st.NaturalW, d), dense(st.NaturalH, d)
	}
}

// placeholderColor returns the color of control n's ::placeholder.
func (s *lyStyler) placeholderColor(n *html.Node) color.NRGBA {
	es := s.c.cssStyleOf(n, "placeholder")
	if v := s.c.cssGet(es, "-webkit-text-fill-color"); v != "" && v != "currentcolor" {
		return lyColor(v)
	}
	return lyColor(s.c.cssGet(es, "color"))
}

// A control's value or an image's size can change without the style
// changing. Keep the old pointer when equal so painting can tell.
func (s *lyStyler) refreshReplaced(st *layout.Style, n *html.Node) *layout.Style {
	cp := *st
	s.replaced(&cp, n)
	if cp.Equal(st) {
		return st
	}
	return &cp
}

// replaced fills in the data of replaced elements and controls.
func (s *lyStyler) replaced(st *layout.Style, n *html.Node) {
	s.replacedData(st, n)
	st.Control = s.c.controlLook(n)
	st.Control.Parts = s.controlParts(st, n)
	if z := st.Zoom; z != 1 {
		st.NaturalW, st.NaturalH = st.NaturalW*z, st.NaturalH*z
	}
}

// density is the density of an image of the element whose style is
// computed: it zooms with it.
func (s *lyStyler) density(d float64) float64 {
	switch {
	case s.zoom == 1:
		return d
	case d <= 0:
		return 1 / s.zoom
	}
	return d / s.zoom
}

// line returns the used width of a computed border, outline or rule width:
// whole pixels of the device.
func (s *lyStyler) line(v string) float64 {
	w, err := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64)
	if err != nil || s.zoom == 1 {
		return w
	}
	return s.c.lineWidth(math.Round(w*s.zoom*1024) / 1024)
}

var lyResizes = map[string]layout.Resize{"both": layout.ResizeBoth, "horizontal": layout.ResizeHorizontal, "vertical": layout.ResizeVertical,
	"block": layout.ResizeBlock, "inline": layout.ResizeInline}

// lyTextSecurity returns the character -webkit-text-security shows for
// every other one (0: none).
func lyTextSecurity(v string) rune {
	switch v {
	case "disc":
		return '•'
	case "circle":
		return '◦'
	case "square":
		return '■'
	}
	return 0
}

// lyAltImage notes how img n shows that it has no image.
func lyAltImage(st *layout.Style, n *html.Node, is *imgState) {
	text, alt := getAttr(n, "alt")
	if !alt {
		text = attr(n, "title")
	}
	given := hasAttr(n, "src") || imgUsesSrcset(n)
	switch {
	case is != nil && is.pending, is == nil && given:
	case is != nil && !is.broken:
		st.AltImage, st.ControlText = layout.AltBlocked, attr(n, "alt")
	case given || text != "":
		st.AltFallback(text, alt, attr(n, "src") == "" && !imgUsesSrcset(n))
	default:
		st.AltImage = layout.AltMissing
	}
}

func (s *lyStyler) replacedData(st *layout.Style, n *html.Node) {
	c := s.c
	st.HasNatural, st.NaturalW, st.NaturalH, st.NaturalRatio = false, 0, 0, 0
	st.ControlText, st.ControlPlaceholder, st.Date = "", false, nil
	st.AltImage = layout.AltNone
	if st.ContentImage != "" {
		if ly := c.ly; ly != nil {
			if im := ly.images[st.ContentImage]; im != nil {
				lyNatural(st, im)
				lyDensity(st, st.ContentDensity)
			}
		}
		return
	}
	switch n.Data {
	case "video":
		// the video's size, once its metadata loaded (else the poster's,
		// or the default object size)
		if m := c.hstate().media.get(n); m != nil && m.videoW > 0 && m.videoH > 0 {
			w, h := float64(m.videoW), float64(m.videoH)
			st.HasNatural, st.NaturalW, st.NaturalH, st.NaturalRatio = true, w, h, w/h
		}
	case "img", "object", "embed":
		is := c.hstate().img.get(n)
		if is != nil && !is.broken && is.natural.w > 0 && is.natural.h > 0 {
			nat := &is.natural
			st.HasNatural, st.NaturalW, st.NaturalH, st.NaturalRatio = true, nat.layoutW, nat.layoutH, nat.ratio
			return
		}
		if n.Data != "img" {
			return
		}
		if ly := c.ly; ly != nil && is != nil && is.url != "" {
			if im := ly.images[is.url]; im != nil {
				lyNatural(st, im)
				lyDensity(st, is.density)
			} else if k := ly.keptImage(n, is.url); k != "" {
				lyNatural(st, ly.images[k]) // (the image it still shows)
				lyDensity(st, ly.kept[n].density)
			}
		}
		if !st.HasNatural {
			lyAltImage(st, n, is)
		}
	case "input":
		t := inputType(n)
		switch t {
		case "submit", "reset", "button":
			v, ok := getAttr(n, "value")
			if !ok {
				switch t {
				case "submit":
					v = "Submit"
				case "reset":
					v = "Reset"
				}
			}
			st.ControlText = v
		case "image":
			if w, h, ok := c.inputImageSize(n); ok && w > 0 && h > 0 {
				st.HasNatural, st.NaturalW, st.NaturalH, st.NaturalRatio = true, w, h, w/h
			}
		case "file":
			s := c.hstate().files.get(n)
			switch st.ControlText = s.first; {
			case s.count > 1:
				st.ControlText = itoa(s.count) + " files"
			case s.count == 0:
				st.ControlText = "No file chosen"
			}
		case "range":
			st.ControlText = c.controlValue(n) // (its thumb's position)
		case "checkbox", "radio", "color", "hidden":
		case "date", "month", "week", "time", "datetime-local":
			st.Date = c.dateText(n)
			s.dateLook(st.Date, st, n)
			st.RTL = false // (Chrome: the direction of the language)
		default:
			st.LineHeightMin = true
			v := c.fieldText(n)
			if v == "" {
				if ph, ok := getAttr(n, "placeholder"); ok {
					st.ControlText, st.ControlPlaceholder = strings.ReplaceAll(ph, "\n", ""), true
					st.PlaceholderColor = s.placeholderColor(n)
				}
				return
			}
			st.ControlText = v
		}
	case "textarea":
		v := c.controlValue(n)
		if v == "" {
			if ph, ok := getAttr(n, "placeholder"); ok {
				st.ControlText, st.ControlPlaceholder = ph, true
				st.PlaceholderColor = s.placeholderColor(n)
			}
			return
		}
		st.ControlText = v
	case "select":
		if _, o := c.firstSelectedOption(n); o != nil {
			st.ControlText = strings.Join(strings.Fields(textContent(o)), " ")
		}
	}
}

// ---------------------------------------------------------------------------
// Values

func lyFields(v string) []string {
	var out []string
	depth := 0
	start := -1
	for i := 0; i < len(v); i++ {
		switch ch := v[i]; {
		case ch == '(' || ch == '[': // [a b]: one list of grid line names
			depth++
		case ch == ')' || ch == ']':
			depth--
			if depth == 0 && start >= 0 && i+1 < len(v) && v[i+1] != ' ' {
				// it ends a token: minmax(0,1fr)max(…)
				out = append(out, v[start:i+1])
				start = -1
				continue
			}
		case ch == ' ' && depth == 0:
			if start >= 0 {
				out = append(out, v[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, v[start:])
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

// lySplitComma splits a list at top-level commas.
func lySplitComma(v string) []string {
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(v); i++ {
		ch := v[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case ch == ',' && depth == 0:
			out = append(out, strings.TrimSpace(v[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(v[start:]))
}

// A stable gutter reserves classic scrollbar space even when the viewport
// doesn't overflow. Only scrollbar-width:auto uses the scrollbar pseudo.
func (s *lyStyler) viewportGutter(n *html.Node, width string, vertical bool, fs float64) float64 {
	switch width {
	case "none":
		return 0
	case "thin":
		return 11
	}
	bar := s.c.cssStyleOf(n, "-webkit-scrollbar")
	if s.c.cssGet(bar, "display") == "none" {
		return 0
	}
	dim := "width"
	if vertical {
		dim = "height"
	}
	// Percentages resolve against zero in the scrollbar's cross axis.
	length := func(name string, def float64) float64 {
		if v, ok := s.length(bar, s.c.cssGet(bar, name), fs).Resolve(0); ok {
			return v
		}
		return def
	}
	size := min(length(dim, 15), length("max-"+dim, math.Inf(1)))
	return math.Trunc(max(length("min-"+dim, 0), size))
}

// length parses a computed length-percentage or keyword.
func (s *lyStyler) length(es *cssElemStyle, v string, fs float64) layout.Length {
	switch v {
	case "auto", "":
		return layout.Auto
	case "none":
		return layout.None
	case "min-content", "-webkit-min-content":
		return layout.MinContent
	case "max-content", "-webkit-max-content":
		return layout.MaxContent
	case "fit-content", "-webkit-fit-content":
		return layout.FitContent
	case "stretch", "-webkit-fill-available":
		return layout.Stretch
	case "0px", "0":
		return layout.Px(0)
	}
	if strings.HasSuffix(v, "px") {
		if f, err := strconv.ParseFloat(v[:len(v)-2], 64); err == nil {
			return layout.Px(f * s.zoom)
		}
	}
	if strings.Contains(v, "anchor") {
		if l, ok := s.anchorLength(es, v, fs); ok {
			return l
		}
	}
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 {
		return layout.Auto
	}
	l, ok := s.lengthVal(es, &vals[0], fs)
	if !ok {
		return layout.Auto
	}
	return l
}

func (s *lyStyler) lengthVal(es *cssElemStyle, v *cssValue, fs float64) (layout.Length, bool) {
	switch {
	case v.isToken(tkPercentage):
		return layout.Pct(v.tok.num), true
	case v.isToken(tkNumber):
		return layout.Px(v.tok.num * s.zoom), true
	case v.fn:
		name := strings.ToLower(v.tok.value)
		if name == "fit-content" {
			return layout.FitContent, true
		}
		cl, ok := cssParseCalc(v)
		if !ok || cl.opaque != "" && cl.node == nil {
			return layout.Length{}, false
		}
		if cl.node != nil {
			return s.calcLength(es, cl, fs)
		}
		var l layout.Length
		for u, x := range cl.terms {
			switch u {
			case "%":
				l.Pct += x
				l.ZeroPct = l.Pct == 0
			case "":
				if x != 0 {
					return layout.Length{}, false
				}
			default:
				d := cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}}
				px, ok := s.c.cssLengthPx(es, &d, fs, -1)
				if !ok {
					return layout.Length{}, false
				}
				l.Px += px * s.zoom
			}
		}
		l.Px = cssClampCalcPx(l.Px)
		return l, true
	}
	px, ok := s.c.cssLengthPx(es, v, fs, -1)
	return layout.Px(px * s.zoom), ok
}

// calcLength maps a math function of a percentage (min(10%, 20px)...): its
// relative units resolve now, the percentages when layout knows their
// basis.
func (s *lyStyler) calcLength(es *cssElemStyle, cl *cssCalc, fs float64) (layout.Length, bool) {
	switch cl.kind() {
	case "length", "percentage", "length-percentage":
	default:
		return layout.Length{}, false
	}
	env := calcEnv{pct: -1, computed: true, unit: func(x float64, u string) (float64, bool) {
		return s.c.cssLengthPx(es, &cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}}, fs, -1)
	}}
	n := env.simplify(cl.node)
	if t, ok := n.linear(); ok {
		var l layout.Length
		for u, x := range t {
			switch u {
			case "%":
				l.Pct += x
				l.ZeroPct = l.Pct == 0
			case "px":
				l.Px += x * s.zoom
			default:
				return layout.Length{}, false
			}
		}
		return l, true
	}
	zoom, text := s.zoom, n.String()
	if zoom != 1 {
		text += "|" + cssNumberString(zoom)
	}
	return layout.Length{Calc: &layout.Calc{Text: text, Eval: func(base float64) float64 {
		v, ok := n.eval(func(x float64, u string) (float64, bool) {
			if u == "%" {
				return x * base / 100 / zoom, true
			}
			return 0, false
		})
		if !ok {
			return 0
		}
		return cssClampCalcPx(v * zoom)
	}}}, true
}

// px parses a computed length in px.
func (s *lyStyler) px(es *cssElemStyle, v string, fs float64) float64 {
	l := s.length(es, v, fs)
	if l.Kind != layout.LengthFixed || l.Calc != nil {
		return 0
	}
	return l.Px
}

func lyColor(v string) color.NRGBA {
	switch v {
	case "", "transparent", "rgba(0, 0, 0, 0)":
		return color.NRGBA{}
	case "rgb(0, 0, 0)":
		return color.NRGBA{A: 255}
	case "rgb(255, 255, 255)":
		return color.NRGBA{255, 255, 255, 255}
	}
	if len(v) > cssMemoKeyMax {
		return lyParseColor(v)
	}
	return lyColorMemo.get(v, func(v string) color.NRGBA { return lyParseColor(v) })
}

var lyColorMemo cssMemo[string, color.NRGBA]

func lyParseColor(v string) color.NRGBA {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 {
		return color.NRGBA{}
	}
	c, _, ok := cssParseColor(&vals[0])
	if !ok {
		return color.NRGBA{}
	}
	cl := func(f float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Round(f)))) }
	return color.NRGBA{cl(c.r), cl(c.g), cl(c.b), cl(c.a * 255)}
}

func lyFamilies(v string) []string {
	var out []string
	for _, f := range lySplitComma(v) {
		f = strings.TrimSpace(f)
		if len(f) >= 2 && (f[0] == '"' || f[0] == '\'') && f[len(f)-1] == f[0] {
			f = f[1 : len(f)-1]
		}
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func lyRatio(v string) float64 {
	v = strings.TrimSpace(strings.TrimPrefix(v, "auto "))
	a, b, ok := strings.Cut(v, "/")
	x, err := strconv.ParseFloat(strings.TrimSpace(a), 64)
	if err != nil {
		return 0
	}
	if !ok {
		return x
	}
	y, err := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if err != nil || y == 0 {
		return 0
	}
	return x / y
}

func lyGridLine(v string) layout.GridLine {
	v = strings.TrimSpace(v)
	if v == "" || v == "auto" {
		return layout.GridLine{Auto: true}
	}
	var g layout.GridLine
	for _, p := range strings.Fields(v) {
		if p == "span" {
			if g.Span == 0 {
				g.Span = 1
			}
			continue
		}
		if n, err := strconv.Atoi(p); err == nil {
			if strings.Contains(v, "span") {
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

// repeatCount resolves the positive integer in a fixed grid repeat().
// Math functions round to an integer before the range is applied.
func (s *lyStyler) repeatCount(es *cssElemStyle, count string) int {
	if n, err := strconv.Atoi(count); err == nil {
		return max(1, n)
	}
	vals := cssTrimWS(cssParseComponents(count))
	if len(vals) == 1 && vals[0].fn {
		if cl, ok := cssParseCalc(&vals[0]); ok && cl.kind() == "number" {
			if n, ok := cl.eval(s.c.cssUnitsOf(es)); ok && n > 1 {
				return int(min(math.Floor(n+.5), math.MaxInt32))
			}
		}
	}
	return 1
}

// tracks parses grid-template-rows/columns: an entry per track, with the
// line names before it, and per repeat(), with the names of its lines.
// Names before a repeat() or after the last track get an entry of their
// own, without tracks, as do a subgrid's line name lists.
func (s *lyStyler) tracks(es *cssElemStyle, v string, fs float64) []layout.TrackEntry {
	if v == "none" || v == "" || v == "masonry" {
		return nil
	}
	var out []layout.TrackEntry
	if names, ok := strings.CutPrefix(v, "subgrid"); ok {
		for _, tok := range lyFields(strings.TrimSpace(names)) {
			if strings.HasPrefix(tok, "[") {
				out = append(out, layout.TrackEntry{Count: 1, Names: [][]string{strings.Fields(strings.Trim(tok, "[]"))}})
			}
		}
		return out
	}
	var names []string
	flush := func() {
		if len(names) > 0 {
			out = append(out, layout.TrackEntry{Count: 1, Names: [][]string{names}})
			names = nil
		}
	}
	for _, tok := range lyFields(v) {
		if tok == "" {
			continue
		}
		if tok[0] == '[' {
			names = append(names, strings.Fields(strings.Trim(tok, "[]"))...)
			continue
		}
		if strings.HasPrefix(tok, "repeat(") && strings.HasSuffix(tok, ")") {
			args := lySplitComma(tok[7 : len(tok)-1])
			if len(args) != 2 {
				continue
			}
			flush()
			e := layout.TrackEntry{Count: 1}
			switch args[0] {
			case "auto-fill":
				e.Repeat = layout.RepeatAutoFill
			case "auto-fit":
				e.Repeat = layout.RepeatAutoFit
			default:
				e.Count = s.repeatCount(es, args[0])
			}
			// the repeated list's entries: one track each, but for the
			// names after its last track
			for _, sub := range s.tracks(es, args[1], fs) {
				e.Sizes = append(e.Sizes, sub.Sizes...)
				e.Names = append(e.Names, sub.Names...)
				for len(e.Names) < len(e.Sizes) {
					e.Names = append(e.Names, nil)
				}
			}
			out = append(out, e)
			continue
		}
		e := layout.TrackEntry{Count: 1, Sizes: []layout.TrackSize{s.trackSize(es, tok, fs)}}
		if len(names) > 0 {
			e.Names = [][]string{names}
			names = nil
		}
		out = append(out, e)
	}
	flush()
	return out
}

func (s *lyStyler) autoTracks(es *cssElemStyle, v string, fs float64) []layout.TrackSize {
	if v == "" || v == "auto" {
		return nil
	}
	var out []layout.TrackSize
	for _, tok := range lyFields(v) {
		out = append(out, s.trackSize(es, tok, fs))
	}
	return out
}

func (s *lyStyler) breadth(es *cssElemStyle, t string, fs float64) layout.TrackBreadth {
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
	return layout.TrackBreadth{Kind: layout.TrackLength, Len: s.length(es, t, fs)}
}

func (s *lyStyler) trackSize(es *cssElemStyle, t string, fs float64) layout.TrackSize {
	if strings.HasPrefix(t, "minmax(") && strings.HasSuffix(t, ")") {
		// the arguments may be math functions: split at the top-level comma
		if ab := lySplitComma(t[7 : len(t)-1]); len(ab) == 2 {
			return layout.TrackSize{Min: s.breadth(es, ab[0], fs), Max: s.breadth(es, ab[1], fs)}
		}
	}
	if strings.HasPrefix(t, "fit-content(") && strings.HasSuffix(t, ")") {
		return layout.Track(layout.TrackBreadth{Kind: layout.TrackFitContent, Len: s.length(es, strings.TrimSpace(t[12:len(t)-1]), fs)})
	}
	return layout.Track(s.breadth(es, t, fs))
}

// lyURL extracts the URL of a computed url("...") value.
func lyURL(v string) string {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) == 0 {
		return ""
	}
	x := vals[0]
	if x.isToken(tkURL) {
		return x.tok.value
	}
	if x.fn && strings.EqualFold(x.tok.value, "url") {
		for _, a := range x.children {
			if a.isToken(tkString) {
				return a.tok.value
			}
		}
	}
	return ""
}

// contentImage returns the URL and density of the image the content value v of an
// element replaces its content with: a url(), alone or with "/ alt text";
// "" for other values.
func (s *lyStyler) contentImage(v string) (u string, density float64) {
	if !strings.HasPrefix(v, "url(") && !strings.HasPrefix(v, "image-set(") {
		return "", 0
	}
	vals := cssTrimWS(cssParseComponents(v))
	for _, x := range vals[1:] {
		if !x.isWS() {
			if !x.isDelim("/") {
				return "", 0
			}
			break
		}
	}
	v, density = s.imageSet(cssSerializeValues(vals[:1]))
	if !strings.HasPrefix(v, "url(") {
		return "", 0
	}
	return lyURL(v), density
}

// backgrounds maps the background-* lists to layers (top layer first).
func (s *lyStyler) backgrounds(es *cssElemStyle, images string, fs float64) []layout.BackgroundLayer {
	return s.imageLayers(es, images, fs, false)
}

// imageLayers parses the layers of background-image, or with mask of
// mask-image, with their sizes, positions, repeats and boxes.
func (s *lyStyler) imageLayers(es *cssElemStyle, images string, fs float64, mask bool) []layout.BackgroundLayer {
	get := func(p string) []string { return lySplitComma(s.c.cssGet(es, p)) }
	imgs := lySplitComma(images)
	pre := "background-"
	if mask {
		pre = "mask-"
	}
	sizes := get(pre + "size")
	var posX, posY, pos []string
	if mask {
		pos = get("mask-position")
	} else {
		posX, posY = get("background-position-x"), get("background-position-y")
	}
	repeats, clips, origins := get(pre+"repeat"), get(pre+"clip"), get(pre+"origin")
	var blends, attachments, composites, modes []string
	if mask {
		composites, modes = get("mask-composite"), get("mask-mode")
	} else {
		blends = get("background-blend-mode")
		attachments = get("background-attachment")
	}
	at := func(l []string, i int) string {
		if len(l) == 0 {
			return ""
		}
		return l[i%len(l)]
	}
	var out []layout.BackgroundLayer
	for i, im := range imgs {
		var l layout.BackgroundLayer
		l.Fixed = at(attachments, i) == "fixed"
		im, l.Density = s.imageSet(im)
		l.Density = s.density(l.Density)
		if mask {
			switch at(composites, i) {
			case "subtract", "source-out":
				l.Composite = layout.MaskSubtract
			case "intersect", "source-in", "destination-in":
				l.Composite = layout.MaskIntersect
			case "exclude", "xor":
				l.Composite = layout.MaskExclude
			}
			l.Luminance = at(modes, i) == "luminance"
		}
		switch {
		case im == "none" || im == "":
			continue
		case strings.HasPrefix(im, "url("):
			l.URL = lyURL(im)
			if l.URL == "" {
				continue
			}
			if id, ok := strings.CutPrefix(l.URL, "#"); ok {
				if !mask {
					continue // (no image)
				}
				l.URL, l.Ref = "", id
			}
		case strings.Contains(im, "gradient("):
			l.Gradient = s.gradient(es, im, fs)
			if l.Gradient == nil {
				continue
			}
		default:
			continue
		}
		switch sz := at(sizes, i); sz {
		case "", "auto", "auto auto":
		case "cover":
			l.SizeKind = layout.SizeCover
		case "contain":
			l.SizeKind = layout.SizeContain
		default:
			l.SizeKind = layout.SizeExplicit
			f := lyFields(sz)
			l.W = s.length(es, f[0], fs)
			l.H = layout.Auto
			if len(f) > 1 {
				l.H = s.length(es, f[1], fs)
			}
		}
		if mask {
			l.X, l.Y = s.bgPosition(es, lyFields(at(pos, i)), fs)
		} else {
			l.X = s.position(es, at(posX, i), fs)
			l.Y = s.position(es, at(posY, i), fs)
		}
		l.RepeatX, l.RepeatY = layout.RepeatTile, layout.RepeatTile
		switch rep := strings.Fields(at(repeats, i)); {
		case len(rep) == 1 && rep[0] == "repeat-x":
			l.RepeatY = layout.RepeatNone
		case len(rep) == 1 && rep[0] == "repeat-y":
			l.RepeatX = layout.RepeatNone
		case len(rep) == 1 || len(rep) == 2:
			l.RepeatX, l.RepeatY = lyRepeat(rep[0]), lyRepeat(rep[len(rep)-1])
		}
		l.Clip = lyArea(at(clips, i))
		if !mask {
			l.Blend = layout.ParseBlendMode(at(blends, i))
		}
		l.Origin = layout.AreaPadding // mask-origin is border-box
		if o := at(origins, i); o != "" || mask {
			l.Origin = lyArea(o)
		}
		out = append(out, l)
	}
	return out
}

// lyRepeat maps a keyword of background-repeat.
func lyRepeat(v string) layout.Repeat {
	switch v {
	case "no-repeat":
		return layout.RepeatNone
	case "round":
		return layout.RepeatRound
	case "space":
		return layout.RepeatSpace
	}
	return layout.RepeatTile
}

// lyArea maps a value of background-clip or background-origin (or of
// mask-clip and mask-origin: a box without SVG geometry has its content
// box as fill-box, and its border box as stroke-box and view-box).
func lyArea(v string) uint8 {
	switch v {
	case "padding-box", "padding":
		return layout.AreaPadding
	case "content-box", "fill-box", "content":
		return layout.AreaContent
	case "no-clip":
		return layout.AreaNone
	case "text":
		return layout.AreaText
	case "border-area":
		return layout.AreaBorderLines
	case "border-area text":
		return layout.AreaTextAndLines
	}
	return layout.AreaBorder
}

// position parses a background-position-x/y value.
func (s *lyStyler) position(es *cssElemStyle, v string, fs float64) layout.Length {
	switch v {
	case "", "left", "top":
		return layout.Pct(0)
	case "center":
		return layout.Pct(50)
	case "right", "bottom":
		return layout.Pct(100)
	}
	f := strings.Fields(v)
	if len(f) == 2 {
		off := s.length(es, f[1], fs)
		switch f[0] {
		case "right", "bottom":
			return layout.Length{Px: -off.Px, Pct: 100 - off.Pct}
		case "center":
			return layout.Length{Px: off.Px, Pct: 50 + off.Pct}
		}
		return off
	}
	l := s.length(es, v, fs)
	if l.Kind != layout.LengthFixed {
		return layout.Pct(0)
	}
	return l
}

// gradient parses a computed linear, radial or conic gradient.
func (s *lyStyler) gradient(es *cssElemStyle, v string, fs float64) *layout.Gradient {
	// v is already a serialized, computed image. Only the function name
	// is needed here: the arguments are read by lySplitComma below.
	name, argsText, found := strings.Cut(strings.TrimSpace(v), "(")
	if !found || !strings.HasSuffix(argsText, ")") {
		return nil
	}
	name = strings.TrimPrefix(strings.ToLower(name), "-webkit-")
	g := &layout.Gradient{Angle: 180}
	switch name {
	case "linear-gradient":
	case "repeating-linear-gradient":
		g.Repeating = true
	case "radial-gradient":
		g.Radial = true
	case "repeating-radial-gradient":
		g.Radial, g.Repeating = true, true
	case "conic-gradient":
		g.Conic, g.Angle = true, 0
	case "repeating-conic-gradient":
		g.Conic, g.Repeating, g.Angle = true, true, 0
	default:
		return nil
	}
	args := lySplitComma(argsText[:len(argsText)-1])
	// A computed gradient keeps currentcolor, including in color-mix().
	// Its used color belongs to the element painting the gradient.
	current := lyColor(s.c.cssGet(es, "color"))
	var space cssColorSpace
	var hue cssHueMethod
	var explicit bool
	var colors *cssGradientColors
	for i, a := range args {
		f := lyFields(a)
		if len(f) == 0 {
			continue
		}
		value, isColor := cssParsePaintColor(f[0], current)
		if i == 0 && !isColor {
			f, space, hue, explicit = lyGradientGeometry(f)
			switch {
			case g.Radial:
				s.radialShape(es, g, f, fs)
			case g.Conic:
				s.conicShape(es, g, f, fs)
			default:
				g.Angle, g.ToX, g.ToY = lyGradientAngle(f)
			}
			continue
		}
		if !isColor {
			continue
		}
		if colors == nil && (space != csSRGB || !explicit && !value.legacy) {
			if !explicit {
				space = csOklab
			}
			colors = &cssGradientColors{space: space, hue: hue, stops: make([]cssColor, 0, len(args))}
			for _, stop := range g.Stops {
				colors.stops = append(colors.stops, cssPaintColor(stop.Color).toForInterpolation(space))
			}
			g.Colors = colors
		}
		col := value.nrgba()
		positions := f[1:]
		if len(positions) > 2 {
			positions = positions[:2]
		}
		if colors != nil {
			color := value.toForInterpolation(space)
			colors.stops = append(colors.stops, color)
			if len(positions) == 2 {
				colors.stops = append(colors.stops, color)
			}
		}
		if len(positions) == 0 {
			g.Stops = append(g.Stops, layout.GradientStop{Color: col, Pos: -1})
		}
		for _, pos := range positions {
			stop := layout.GradientStop{Color: col, Pos: -1}
			if g.Conic {
				stop.Pos = lyConicStop(pos)
			} else if l := s.length(es, pos, fs); l.Kind == layout.LengthFixed {
				// Keep both terms of calc(100% - 1em) until the painter
				// knows the length of the gradient line.
				stop.Pos, stop.Px, stop.Calc = l.Pct/100, l.Px, l.Calc
				stop.IsPx = true
			}
			g.Stops = append(g.Stops, stop)
		}
	}
	if len(g.Stops) == 0 {
		return nil
	}
	return g
}

// lyGradientGeometry separates an optional interpolation method from
// the geometry of an already computed gradient.
func lyGradientGeometry(f []string) ([]string, cssColorSpace, cssHueMethod, bool) {
	for i, t := range f {
		if t != "in" || i+1 >= len(f) {
			continue
		}
		space, ok := cssColorSpaceByName(f[i+1], false)
		hue := hueShorter
		j := i + 2
		if j+1 < len(f) && f[j+1] == "hue" {
			for k, h := range cssHueMethodNames {
				if f[j] == h {
					hue = cssHueMethod(k)
					break
				}
			}
			j += 2
		}
		return append(f[:i], f[j:]...), space, hue, ok
	}
	return f, csSRGB, hueShorter, false
}

// radialShape parses a radial gradient's first argument: shape, size and
// position.
func (s *lyStyler) radialShape(es *cssElemStyle, g *layout.Gradient, f []string, fs float64) {
	var lens []layout.Length
	explicitShape := false
	for i := 0; i < len(f); i++ {
		switch t := f[i]; t {
		case "circle":
			g.Circle, explicitShape = true, true
		case "ellipse":
			g.Circle, explicitShape = false, true
		case "closest-side", "contain":
			g.Size = layout.ClosestSide
		case "farthest-side":
			g.Size = layout.FarthestSide
		case "closest-corner":
			g.Size = layout.ClosestCorner
		case "farthest-corner", "cover":
			g.Size = layout.FarthestCorner
		case "at":
			g.Center[0], g.Center[1] = s.bgPosition(es, f[i+1:], fs)
			g.HasCenter = true
			i = len(f)
		default:
			lens = append(lens, s.length(es, t, fs))
		}
	}
	switch len(lens) {
	case 1:
		g.Size, g.RX, g.RY = layout.ExplicitSize, lens[0], lens[0]
		if !explicitShape {
			g.Circle = true
		}
	case 2:
		g.Size, g.RX, g.RY = layout.ExplicitSize, lens[0], lens[1]
	}
}

// conicShape parses a conic gradient's first argument: from angle and
// position.
func (s *lyStyler) conicShape(es *cssElemStyle, g *layout.Gradient, f []string, fs float64) {
	for i := 0; i < len(f); i++ {
		switch f[i] {
		case "from":
			if i+1 < len(f) {
				vals := cssTrimWS(cssParseComponents(f[i+1]))
				if len(vals) == 1 {
					if deg, ok := cssAngleDeg(&vals[0]); ok {
						g.Angle = deg
					}
				}
				i++
			}
		case "at":
			g.Center[0], g.Center[1] = s.bgPosition(es, f[i+1:], fs)
			g.HasCenter = true
			i = len(f)
		}
	}
}

// bgPosition parses a <position> (one to four values) into x and y.
func (s *lyStyler) bgPosition(es *cssElemStyle, f []string, fs float64) (x, y layout.Length) {
	kw := func(t string) (layout.Length, int, bool) {
		switch t {
		case "left", "top":
			return layout.Pct(0), lyAxisOf(t), true
		case "right", "bottom":
			return layout.Pct(100), lyAxisOf(t), true
		case "center":
			return layout.Pct(50), 0, true
		}
		return layout.Length{}, 0, false
	}
	x, y = layout.Pct(50), layout.Pct(50)
	switch len(f) {
	case 1:
		if l, axis, ok := kw(f[0]); ok {
			if axis == 2 {
				y = l
			} else {
				x = l
			}
			return
		}
		return s.length(es, f[0], fs), y
	case 2:
		lx, ax, okx := kw(f[0])
		ly, ay, oky := kw(f[1])
		if okx && oky && (ax == 2 || ay == 1) {
			return ly, lx
		}
		if !okx {
			lx = s.length(es, f[0], fs)
		}
		if !oky {
			ly = s.length(es, f[1], fs)
		}
		if okx && ax == 2 && !oky {
			return ly, lx
		}
		return lx, ly
	case 3, 4:
		// edge offsets: "right 10px bottom 20px"
		var out [2]layout.Length
		out[0], out[1] = layout.Pct(50), layout.Pct(50)
		for i := 0; i < len(f); i++ {
			l, axis, ok := kw(f[i])
			if !ok {
				continue
			}
			idx := 0
			if axis == 2 {
				idx = 1
			}
			if i+1 < len(f) {
				if _, _, isKw := kw(f[i+1]); !isKw {
					off := s.length(es, f[i+1], fs)
					if l.Pct == 100 {
						l = layout.Length{Px: -off.Px, Pct: 100 - off.Pct}
					} else {
						l = off
					}
					i++
				}
			}
			out[idx] = l
		}
		return out[0], out[1]
	}
	return
}

// lyAxisOf returns 1 for a horizontal keyword, 2 for a vertical one.
func lyAxisOf(t string) int {
	if t == "top" || t == "bottom" {
		return 2
	}
	return 1
}

func lyIsColor(v string) bool {
	if v == "transparent" {
		return true
	}
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 {
		return false
	}
	_, _, ok := cssParseColor(&vals[0])
	return ok
}

// lyConicStop returns a percentage or an angle as a fraction of a turn.
func lyConicStop(v string) float64 {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 {
		return -1
	}
	if vals[0].isToken(tkPercentage) {
		return vals[0].tok.num / 100
	}
	if vals[0].isToken(tkNumber) && vals[0].tok.num == 0 {
		return 0
	}
	if deg, ok := cssAngleDeg(&vals[0]); ok {
		return deg / 360
	}
	return -1
}

// lyGradientAngle parses a linear gradient's direction: an angle, a side
// or a corner (whose angle the painter computes from the box).
func lyGradientAngle(f []string) (float64, int8, int8) {
	if len(f) > 0 && f[0] == "to" {
		var x, y int8
		for _, d := range f[1:] {
			switch d {
			case "top":
				y = -1
			case "bottom":
				y = 1
			case "left":
				x = -1
			case "right":
				x = 1
			}
		}
		a := math.Mod(math.Atan2(float64(x), -float64(y))*180/math.Pi+360, 360)
		if x != 0 && y != 0 {
			return a, x, y
		}
		return a, 0, 0
	}
	if len(f) == 0 {
		return 180, 0, 0
	}
	vals := cssTrimWS(cssParseComponents(f[0]))
	if len(vals) == 1 {
		if deg, ok := cssAngleDeg(&vals[0]); ok {
			return deg, 0, 0
		}
	}
	return 180, 0, 0
}

// transform maps the transform, translate, scale and rotate properties.
func (s *lyStyler) transform(es *cssElemStyle, get func(string) string, fs float64) *layout.Transform {
	var list []string
	if v := get("translate"); v != "" && v != "none" {
		list = append(list, "translate("+strings.Join(lyFields(v)[:min(2, len(lyFields(v)))], ", ")+")")
	}
	if v := get("rotate"); v != "" && v != "none" {
		if f := lyFields(v); len(f) == 1 {
			list = append(list, "rotate("+f[0]+")")
		}
	}
	if v := get("scale"); v != "" && v != "none" {
		list = append(list, "scale("+strings.Join(lyFields(v)[:min(2, len(lyFields(v)))], ", ")+")")
	}
	if v := get("transform"); v != "" && v != "none" {
		list = append(list, v)
	}
	if len(list) == 0 {
		return nil
	}
	spec := strings.Join(list, " ")
	t := &layout.Transform{A: 1, D: 1}
	m0, ok := s.c.cssTransformCompose(es, spec, 0, 0)
	if !ok {
		return t // still a stacking context and containing block
	}
	mx, _ := s.c.cssTransformCompose(es, spec, 100, 0)
	my, _ := s.c.cssTransformCompose(es, spec, 0, 100)
	t.A, t.B, t.C, t.D, t.E, t.F = m0[0][0], m0[1][0], m0[0][1], m0[1][1], m0[0][3]*s.zoom, m0[1][3]*s.zoom
	t.PctX, t.PctY = mx[0][3]-m0[0][3], my[1][3]-m0[1][3]
	t.PctXY, t.PctYX = mx[1][3]-m0[1][3], my[0][3]-m0[0][3]
	if o := lyFields(get("transform-origin")); len(o) > 0 {
		x, y := o[0], "center"
		if len(o) > 1 {
			y = o[1]
		}
		if x == "top" || x == "bottom" || y == "left" || y == "right" {
			x, y = y, x
		}
		t.Origin = [2]layout.Length{s.position(es, x, fs), s.position(es, y, fs)}
		if t.Origin == ([2]layout.Length{}) {
			t.Origin[0] = layout.Px(0.0001) // 0 0 (zero means the center)
		}
	}
	return t
}

// shadows maps a box-shadow or text-shadow list: per layer an optional
// color (currentcolor by default), two to four lengths and, for
// box-shadow, inset, in any order.
func (s *lyStyler) shadows(es *cssElemStyle, v string, fs float64, cur color.NRGBA) []layout.Shadow {
	if v == "" || v == "none" {
		return nil
	}
	var out []layout.Shadow
	for _, layer := range cssSplitCommas(cssParseComponents(v)) {
		sh := layout.Shadow{Color: cur}
		var lens []float64
		for _, t := range cssTrimWS(layer) {
			switch {
			case t.isWS():
			case t.isIdent("inset"):
				sh.Inset = true
			case t.isToken(tkDimension) || t.isToken(tkNumber) || t.fn && cssMathFunctions[strings.ToLower(t.tok.value)]:
				l, ok := s.lengthVal(es, &t, fs)
				if !ok || l.Kind != layout.LengthFixed {
					return nil
				}
				lens = append(lens, l.Px)
			default:
				if t.isIdent("currentcolor") {
					sh.Color = cur
				} else if lyIsColor(cssSerializeValues([]cssValue{t})) {
					sh.Color = lyColor(cssSerializeValues([]cssValue{t}))
				} else {
					return nil
				}
			}
		}
		if len(lens) < 2 || len(lens) > 4 {
			return nil
		}
		sh.X, sh.Y = lens[0], lens[1]
		if len(lens) > 2 {
			sh.Blur = math.Max(0, lens[2])
		}
		if len(lens) > 3 {
			sh.Spread = lens[3]
		}
		out = append(out, sh)
	}
	return out
}

// outline maps the outline properties (auto draws a solid ring).
func (s *lyStyler) outline(st *layout.Style, es *cssElemStyle, get func(string) string, fs float64) {
	style := get("outline-style")
	bs, ok := lyBorderStyles[style]
	if style == "auto" {
		bs, ok = layout.BorderSolid, true
	}
	if !ok || bs <= layout.BorderHidden {
		return
	}
	w := s.line(get("outline-width"))
	if w <= 0 {
		return
	}
	c := get("outline-color")
	col := lyColor(c)
	switch c {
	case "", "currentcolor":
		col = st.Color
	}
	st.Outline = layout.Outline{Auto: style == "auto", Dark: style == "auto" && s.c.cssUsedDark(es), Width: w, Offset: s.px(es, get("outline-offset"), fs), Style: bs, Color: col}
}

// clip maps the clip property (absolutely positioned boxes) and
// clip-path: inset().
func (s *lyStyler) clip(st *layout.Style, es *cssElemStyle, get func(string) string, fs float64) {
	st.ClipKind = layout.ClipNone
	if v := get("clip"); strings.HasPrefix(v, "rect(") && strings.HasSuffix(v, ")") {
		args := strings.FieldsFunc(v[5:len(v)-1], func(r rune) bool { return r == ',' || r == ' ' })
		if len(args) == 4 {
			st.ClipKind = layout.ClipRectKind
			for i, a := range args {
				if a == "auto" {
					st.ClipBox[i] = layout.Auto
				} else {
					st.ClipBox[i] = s.length(es, a, fs)
				}
			}
			return
		}
	}
	if v := get("clip-path"); v != "" && v != "none" {
		if id, ok := strings.CutPrefix(lyURL(v), "#"); ok {
			st.ClipRef = id
			return
		}
		st.ClipShape = s.clipShape(es, v, fs, st.Radius)
		if g := st.ClipShape; g != nil {
			st.ClipKind = layout.ClipShapeKind
			if g.Kind == layout.ShapeInset && g.Box == layout.AreaBorder && g.Radius == ([4]layout.Corner{}) {
				// a rectangle: the clip of the box and its descendants
				st.ClipKind, st.ClipBox, st.ClipShape = layout.ClipInset, g.Inset, nil
			}
		}
	}
}

// clipShape maps a clip-path value: a basic shape and its reference box,
// or a reference box alone (the box with its border radii); nil for none,
// url() references and what scout doesn't parse.
func (s *lyStyler) clipShape(es *cssElemStyle, v string, fs float64, radius [4]layout.Corner) *layout.ClipShape {
	var g *layout.ClipShape
	box, boxSet := layout.AreaBorder, false
	for _, t := range cssParseComponents(v) {
		switch {
		case t.isWS():
		case t.fn && g == nil:
			g = s.basicShape(es, &t, fs)
			if g == nil {
				return nil
			}
		case t.isToken(tkIdent) && !boxSet:
			switch strings.ToLower(t.tok.value) {
			case "border-box", "stroke-box", "view-box":
				box = layout.AreaBorder
			case "half-border-box":
				box = layout.AreaHalfBorder
			case "padding-box":
				box = layout.AreaPadding
			case "content-box", "fill-box":
				box = layout.AreaContent
			case "margin-box":
				box = layout.AreaMargin
			default:
				return nil
			}
			boxSet = true
		default:
			return nil // url(), or invalid
		}
	}
	if g == nil {
		if !boxSet {
			return nil
		}
		// the reference box with its rounded corners (CSS Masking 1 §6.1)
		g = &layout.ClipShape{Kind: layout.ShapeInset, Radius: radius, BoxCorners: true}
	}
	g.Box = box
	return g
}

// basicShape maps a basic shape function (CSS Shapes 1 §3.1); xywh() and
// rect() become the inset() they compute to.
func (s *lyStyler) basicShape(es *cssElemStyle, f *cssValue, fs float64) *layout.ClipShape {
	name := strings.ToLower(f.tok.value)
	if name == "shape" {
		return s.shapeOutline(es, f, fs)
	}
	var args []cssValue
	if name != "polygon" && name != "path" {
		args = cssFilterArgs(f)
	}
	length := func(v *cssValue) (layout.Length, bool) {
		l, ok := s.lengthVal(es, v, fs)
		return l, ok && l.Kind == layout.LengthFixed
	}
	// the arguments before and after a keyword (at, round)
	cut := func(kw string) (before, after []cssValue, found bool) {
		for i := range args {
			if args[i].isIdent(kw) {
				return args[:i], args[i+1:], true
			}
		}
		return args, nil, false
	}
	center := [2]layout.Length{layout.Pct(50), layout.Pct(50)}
	position := func(vals []cssValue) ([2]layout.Length, bool) {
		return s.shapePosition(es, vals, fs)
	}
	switch name {
	case "circle", "ellipse":
		g := &layout.ClipShape{Kind: layout.ShapeCircle, RXKind: layout.ClosestSide, RYKind: layout.ClosestSide, Center: center}
		if strings.EqualFold(f.tok.value, "ellipse") {
			g.Kind = layout.ShapeEllipse
		}
		radii, at, hasAt := cut("at")
		if hasAt {
			c, ok := position(at)
			if !ok {
				return nil
			}
			g.Center = c
		}
		n := 1
		if g.Kind == layout.ShapeEllipse {
			n = 2
		}
		if len(radii) != 0 && len(radii) != n {
			return nil
		}
		for i := range radii {
			kind, l := layout.ExplicitSize, layout.Length{}
			switch {
			case radii[i].isIdent("closest-side"):
				kind = layout.ClosestSide
			case radii[i].isIdent("farthest-side"):
				kind = layout.FarthestSide
			case radii[i].isIdent("closest-corner"):
				kind = layout.ClosestCorner
			case radii[i].isIdent("farthest-corner"):
				kind = layout.FarthestCorner
			default:
				var ok bool
				if l, ok = length(&radii[i]); !ok {
					return nil
				}
			}
			if i == 0 {
				g.RXKind, g.RX = kind, l
			} else {
				g.RYKind, g.RY = kind, l
			}
		}
		return g
	case "inset", "xywh", "rect":
		vals, round, hasRound := cut("round")
		g := &layout.ClipShape{Kind: layout.ShapeInset}
		if hasRound {
			r, ok := s.shapeRadii(es, round, fs)
			if !ok {
				return nil
			}
			g.Radius = r
		}
		var l []layout.Length
		for i := range vals {
			if vals[i].isIdent("auto") && strings.EqualFold(f.tok.value, "rect") {
				l = append(l, layout.Auto)
				continue
			}
			x, ok := length(&vals[i])
			if !ok {
				return nil
			}
			l = append(l, x)
		}
		// the edges from the far sides: 100% less a length
		from := func(a ...layout.Length) layout.Length {
			r := layout.Pct(100)
			for _, x := range a {
				if x.Calc != nil {
					return layout.Length{} // (approximated)
				}
				r.Px -= x.Px
				r.Pct -= x.Pct
			}
			return r
		}
		switch strings.ToLower(f.tok.value) {
		case "inset":
			switch len(l) {
			case 1:
				g.Inset = [4]layout.Length{l[0], l[0], l[0], l[0]}
			case 2:
				g.Inset = [4]layout.Length{l[0], l[1], l[0], l[1]}
			case 3:
				g.Inset = [4]layout.Length{l[0], l[1], l[2], l[1]}
			case 4:
				g.Inset = [4]layout.Length{l[0], l[1], l[2], l[3]}
			default:
				return nil
			}
		case "xywh":
			if len(l) != 4 {
				return nil
			}
			g.Inset = [4]layout.Length{l[1], from(l[0], l[2]), from(l[1], l[3]), l[0]}
		case "rect":
			if len(l) != 4 {
				return nil
			}
			auto := func(x, def layout.Length) layout.Length {
				if x.IsAuto() {
					return def
				}
				return x
			}
			t, r := auto(l[0], layout.Px(0)), auto(l[1], layout.Pct(100))
			b, lf := auto(l[2], layout.Pct(100)), auto(l[3], layout.Px(0))
			g.Inset = [4]layout.Length{t, from(r), from(b), lf}
		}
		return g
	case "polygon", "path":
		values, radius, evenOdd, ok := cssPathArgs(f.children)
		if !ok {
			return nil
		}
		if name == "path" {
			if radius != nil || len(values) != 1 || !values[0].isToken(tkString) {
				return nil
			}
			return &layout.ClipShape{Kind: layout.ShapePath, EvenOdd: evenOdd, Path: values[0].tok.value}
		}
		g := &layout.ClipShape{Kind: layout.ShapePolygon, EvenOdd: evenOdd}
		if radius != nil {
			if g.RX, ok = length(radius); !ok {
				return nil
			}
		}
		// Count first so even large polygons need just the slice of
		// coordinates, without temporary lists of tokens per point.
		n := 1
		for i := range values {
			if values[i].isToken(tkComma) {
				n++
			}
		}
		g.Points = make([][2]layout.Length, n)
		point, axis := 0, 0
		for i := range values {
			v := &values[i]
			switch {
			case v.isWS():
			case v.isToken(tkComma):
				if axis != 2 {
					return nil
				}
				point++
				axis = 0
			default:
				if axis == 2 {
					return nil
				}
				if g.Points[point][axis], ok = length(v); !ok {
					return nil
				}
				axis++
			}
		}
		if axis != 2 {
			return nil
		}
		return g
	}
	return nil
}

// Leave the percentages in shape() unresolved until the clip is painted.
// The outline has no links back to the style tree or its document.
func (s *lyStyler) shapeOutline(es *cssElemStyle, f *cssValue, fs float64) *layout.ClipShape {
	parts, even := cssShapeCommands(f)
	if parts == nil {
		return nil
	}
	start, ok := s.shapePosition(es, parts[0], fs)
	if !ok {
		return nil
	}
	out := &layout.ShapeOutline{Start: start, Commands: make([]layout.ShapeCommand, len(parts)-1)}
	for i, part := range parts[1:] {
		cmd, ok := cssReadShapeCommand(part)
		if !ok {
			return nil
		}
		op := &out.Commands[i]
		op.Relative = cmd.by
		if cmd.kind == "close" {
			op.Verb = 'Z'
			continue
		}
		switch cmd.kind {
		case "hline", "vline":
			if len(cmd.end) != 1 {
				return nil
			}
			axis := 0
			op.Verb = 'H'
			if cmd.kind == "vline" {
				axis = 1
				op.Verb = 'V'
			}
			v := &cmd.end[0]
			if v.isToken(tkIdent) {
				switch strings.ToLower(v.tok.value) {
				case "left", "top", "x-start", "y-start":
					op.End[axis] = layout.Pct(0)
				case "center":
					op.End[axis] = layout.Pct(50)
				case "right", "bottom", "x-end", "y-end":
					op.End[axis] = layout.Pct(100)
				default:
					return nil
				}
			} else if op.End[axis], ok = s.lengthVal(es, v, fs); !ok {
				return nil
			}
			continue
		case "move":
			op.Verb = 'M'
		case "line":
			op.Verb = 'L'
		case "curve":
			op.Verb = 'Q'
			if len(cmd.controls[1]) != 0 {
				op.Verb = 'C'
			}
		case "smooth":
			op.Verb = 'T'
			if len(cmd.controls[0]) != 0 {
				op.Verb = 'S'
			}
		case "arc":
			op.Verb = 'A'
			op.Large, op.Sweep = cmd.size == "large", cmd.sweep == "cw"
			op.Circular = len(cmd.radii) == 1
			for j := range cmd.radii {
				if op.Control[0][j], ok = s.lengthVal(es, &cmd.radii[j], fs); !ok {
					return nil
				}
			}
			if cmd.angle != nil {
				if op.Angle, ok = cssAngleOnly(cmd.angle); !ok {
					return nil
				}
			}
		default:
			return nil
		}
		if op.End, ok = s.shapePosition(es, cmd.end, fs); !ok {
			return nil
		}
		for j, cp := range cmd.controls {
			if len(cp) == 0 {
				break
			}
			pt, origin, ok := cssControlOrigin(cp)
			if !ok {
				return nil
			}
			if op.Control[j], ok = s.shapePosition(es, pt, fs); !ok {
				return nil
			}
			if origin == "end" {
				op.Anchor[j] = layout.ShapeEnd
			} else if origin == "start" || origin == "" && cmd.by {
				op.Anchor[j] = layout.ShapeStart
			}
		}
	}
	return &layout.ClipShape{Kind: layout.ShapePath, Outline: out, EvenOdd: even}
}

// shapePosition maps a basic shape's <position> (1 to 4 values).
func (s *lyStyler) shapePosition(es *cssElemStyle, vals []cssValue, fs float64) ([2]layout.Length, bool) {
	kw := func(v *cssValue) (string, bool) {
		if v.isToken(tkIdent) {
			return strings.ToLower(v.tok.value), true
		}
		return "", false
	}
	edge := map[string]layout.Length{"left": layout.Pct(0), "top": layout.Pct(0), "center": layout.Pct(50),
		"right": layout.Pct(100), "bottom": layout.Pct(100)}
	horiz := func(k string) bool { return k == "left" || k == "right" }
	vert := func(k string) bool { return k == "top" || k == "bottom" }
	one := func(v *cssValue) (layout.Length, string, bool) {
		if k, ok := kw(v); ok {
			l, ok := edge[k]
			return l, k, ok
		}
		l, ok := s.lengthVal(es, v, fs)
		return l, "", ok && l.Kind == layout.LengthFixed
	}
	c := [2]layout.Length{layout.Pct(50), layout.Pct(50)}
	switch len(vals) {
	case 1:
		l, k, ok := one(&vals[0])
		if !ok {
			return c, false
		}
		if vert(k) {
			c[1] = l
		} else {
			c[0] = l
		}
		return c, true
	case 2:
		a, ka, ok1 := one(&vals[0])
		b, kb, ok2 := one(&vals[1])
		if !ok1 || !ok2 {
			return c, false
		}
		if vert(ka) || horiz(kb) {
			a, b = b, a
		}
		return [2]layout.Length{a, b}, true
	case 3, 4:
		// keyword offset pairs: the offsets from those edges
		i := 0
		for i < len(vals) {
			k, ok := kw(&vals[i])
			if !ok {
				return c, false
			}
			l := edge[k]
			i++
			if i < len(vals) {
				if _, isKw := kw(&vals[i]); !isKw {
					off, ok := s.lengthVal(es, &vals[i], fs)
					if !ok || off.Calc != nil {
						return c, false
					}
					if k == "right" || k == "bottom" {
						off.Px, off.Pct = -off.Px, 100-off.Pct
					}
					l = off
					i++
				}
			}
			if vert(k) {
				c[1] = l
			} else {
				c[0] = l
			}
		}
		return c, true
	}
	return c, false
}

// shapeRadii maps the <border-radius> of an inset() (round ...).
func (s *lyStyler) shapeRadii(es *cssElemStyle, vals []cssValue, fs float64) ([4]layout.Corner, bool) {
	var out [4]layout.Corner
	var h, v []layout.Length
	cur := &h
	for i := range vals {
		if vals[i].isDelim("/") {
			if cur == &v {
				return out, false
			}
			cur = &v
			continue
		}
		l, ok := s.lengthVal(es, &vals[i], fs)
		if !ok || l.Kind != layout.LengthFixed {
			return out, false
		}
		*cur = append(*cur, l)
	}
	expand := func(l []layout.Length) ([4]layout.Length, bool) {
		switch len(l) {
		case 1:
			return [4]layout.Length{l[0], l[0], l[0], l[0]}, true
		case 2:
			return [4]layout.Length{l[0], l[1], l[0], l[1]}, true
		case 3:
			return [4]layout.Length{l[0], l[1], l[2], l[1]}, true
		case 4:
			return [4]layout.Length{l[0], l[1], l[2], l[3]}, true
		}
		return [4]layout.Length{}, false
	}
	hx, ok := expand(h)
	if !ok {
		return out, false
	}
	vy := hx
	if v != nil {
		if vy, ok = expand(v); !ok {
			return out, false
		}
	}
	for i := range out {
		out[i] = layout.Corner{X: hx[i], Y: vy[i]}
	}
	return out, true
}

// lyIsIconFont identifies families that use words as icon ligatures.
// "Glyph" is also a text typeface. Glyphicons still matches "icon".
func lyIsIconFont(f string) bool {
	f = strings.ToLower(f)
	for _, k := range []string{"icon", "material symbols", "awesome", "fontello", "feather"} {
		if strings.Contains(f, k) {
			return true
		}
	}
	return false
}

// filter maps a filter or backdrop-filter value: its functions, in order
// (Filter Effects 1 §13), their arguments' defaults applied and amounts
// clamped as Chrome clamps them; url() references are left out. cur is
// the color a drop-shadow without one has.
func (s *lyStyler) filter(es *cssElemStyle, v string, fs float64, cur color.NRGBA) []layout.FilterOp {
	if v == "" || v == "none" {
		return nil
	}
	var out []layout.FilterOp
	for _, f := range cssParseComponents(v) {
		if f.isToken(tkURL) {
			if id, ok := strings.CutPrefix(f.tok.value, "#"); ok {
				out = append(out, layout.FilterOp{Fn: "url", Ref: id})
			}
			continue
		}
		if !f.fn {
			continue
		}
		name := strings.ToLower(f.tok.value)
		if name == "url" {
			if len(f.children) > 0 && f.children[0].isToken(tkString) {
				if id, ok := strings.CutPrefix(f.children[0].tok.value, "#"); ok {
					out = append(out, layout.FilterOp{Fn: "url", Ref: id})
				}
			}
			continue
		}
		var args []cssValue
		for _, a := range f.children {
			if !a.isWS() {
				args = append(args, a)
			}
		}
		switch name {
		case "invert", "brightness", "grayscale", "sepia", "saturate", "contrast", "opacity":
			amt := 1.0
			if len(args) == 1 {
				switch a := &args[0]; {
				case a.isToken(tkNumber):
					amt = a.tok.num
				case a.isToken(tkPercentage):
					amt = a.tok.num / 100
				case a.fn:
					cl, ok := cssParseCalc(a)
					if !ok || cl.opaque != "" {
						continue
					}
					amt = cl.terms[""] + cl.terms["%"]/100
				default:
					continue
				}
			}
			amt = math.Max(0, amt)
			switch name {
			case "invert", "grayscale", "sepia", "opacity":
				amt = math.Min(1, amt)
			}
			out = append(out, layout.FilterOp{Fn: name, V: amt})
		case "hue-rotate":
			deg := 0.0
			if len(args) == 1 {
				d, ok := cssAngleDeg(&args[0])
				if !ok {
					continue
				}
				deg = d
			}
			out = append(out, layout.FilterOp{Fn: name, V: deg})
		case "blur":
			r := 0.0
			if len(args) == 1 {
				l, ok := s.lengthVal(es, &args[0], fs)
				if !ok || l.Kind != layout.LengthFixed || l.Pct != 0 || l.Calc != nil {
					continue
				}
				r = math.Max(0, l.Px)
			}
			out = append(out, layout.FilterOp{Fn: name, V: r})
		case "drop-shadow":
			sh := layout.Shadow{Color: cur}
			var lens []float64
			for i := range args {
				t := &args[i]
				switch {
				case t.isToken(tkDimension) || t.isToken(tkNumber) || t.fn && cssMathFunctions[strings.ToLower(t.tok.value)]:
					l, ok := s.lengthVal(es, t, fs)
					if !ok || l.Kind != layout.LengthFixed || l.Pct != 0 || l.Calc != nil {
						lens = nil
					} else {
						lens = append(lens, l.Px)
					}
				case t.isIdent("currentcolor"):
				default:
					if c := cssSerializeValues([]cssValue{*t}); lyIsColor(c) {
						sh.Color = lyColor(c)
					}
				}
			}
			if len(lens) < 2 || len(lens) > 3 {
				continue
			}
			sh.X, sh.Y = lens[0], lens[1]
			if len(lens) == 3 {
				sh.Blur = math.Max(0, lens[2])
			}
			out = append(out, layout.FilterOp{Fn: name, Shadow: sh})
		}
	}
	return out
}

// lyEmphasisMarks are the marks of text-emphasis-style's shapes, filled
// and open (Chrome's ComputedStyle::TextEmphasisMarkString).
var lyEmphasisMarks = map[string][2]string{
	"dot": {"\u2022", "\u25e6"}, "circle": {"\u25cf", "\u25cb"}, "double-circle": {"\u25c9", "\u25ce"},
	"triangle": {"\u25b2", "\u25b3"}, "sesame": {"\ufe45", "\ufe46"},
}

// lyEmphasis sets the text-emphasis of st, whose writing mode is set,
// from the resolved text-emphasis-style (a shape, "open" and a shape, or
// a string), text-emphasis-position and text-emphasis-color: the mark
// and the side of the line it is on (in vertical writing modes, right is
// the over side, but left in sideways-lr).
func lyEmphasis(st *layout.Style, style, pos, color string) {
	if strings.HasPrefix(style, `"`) {
		if v := cssTrimWS(cssParseComponents(style)); len(v) == 1 && v[0].isToken(tkString) {
			st.Emphasis = v[0].tok.value
		}
	} else {
		shape, open := strings.CutPrefix(style, "open ")
		st.Emphasis = lyEmphasisMarks[shape][boolIndex(open)]
	}
	switch {
	case !st.WritingMode.Vertical():
		st.EmphasisUnder = strings.HasPrefix(pos, "under")
	case st.WritingMode == layout.SidewaysLR:
		st.EmphasisUnder = !strings.HasSuffix(pos, "left")
	default:
		st.EmphasisUnder = strings.HasSuffix(pos, "left")
	}
	st.EmphasisColor = st.Color
	if color != "currentcolor" {
		st.EmphasisColor = lyColor(color)
	}
}

func boolIndex(b bool) int {
	if b {
		return 1
	}
	return 0
}

// lyWritingModes are the writing modes by computed writing-mode (the
// SVG 1.1 values compute to these).
var lyWritingModes = map[string]layout.WritingMode{"vertical-rl": layout.VerticalRL, "vertical-lr": layout.VerticalLR,
	"sideways-rl": layout.SidewaysRL, "sideways-lr": layout.SidewaysLR, "tb": layout.VerticalRL, "tb-rl": layout.VerticalRL}

// cssGridAreas parses a grid-template-areas value into its rows of cell
// names, "." for null cells (CSS Grid §7.3): within each string, runs of
// name code points are named cells and runs of "." null cells, so
// "menu.main.aside" has five. false for none or an invalid value (other
// characters, rows of unequal length).
func cssGridAreas(v string) ([][]string, bool) {
	var rows [][]string
	for _, x := range cssParseComponents(v) {
		if x.isToken(tkWhitespace) {
			continue
		}
		if !x.isToken(tkString) {
			return nil, false
		}
		row, ok := cssGridAreaRow(x.tok.value)
		if !ok || len(row) == 0 || len(rows) > 0 && len(row) != len(rows[0]) {
			return nil, false
		}
		rows = append(rows, row)
	}
	return rows, len(rows) > 0
}

// cssGridAreaRow tokenizes one grid-template-areas string.
func cssGridAreaRow(s string) ([]string, bool) {
	isName := func(r rune) bool {
		return r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= 0x80
	}
	var out []string
	rs := []rune(s)
	for i := 0; i < len(rs); {
		switch r := rs[i]; {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f':
			i++
		case r == '.':
			for i < len(rs) && rs[i] == '.' {
				i++
			}
			out = append(out, ".")
		case isName(r):
			j := i
			for j < len(rs) && isName(rs[j]) {
				j++
			}
			out = append(out, string(rs[i:j]))
			i = j
		default:
			return nil, false
		}
	}
	return out, true
}

// lyBorderCurrentColor reports whether the border color prop of es is
// used as currentcolor: not declared, initial, inherited from a parent
// whose border color is, or a value that takes currentcolor (directly,
// through var(), mixed, or as the branch light-dark() picks).
func (c *Context) lyBorderCurrentColor(es *cssElemStyle, prop string) bool {
	for range 64 {
		v, _, inherit := c.cssSpecified(es, prop)
		if v == "" && inherit {
			if es = c.cssParentStyle(es); es != nil {
				continue
			}
			return true // the root inherits the initial currentcolor
		}
		if v == "" {
			return true
		}
		if !strings.Contains(strings.ToLower(v), "currentcolor") {
			return false
		}
		return strings.Contains(strings.ToLower(cssResolveScheme(v, c.cssUsedDark(es))), "currentcolor")
	}
	return false
}

// decorations sets the lines drawn along the text: those of the parent,
// which floats, positioned boxes, atomic inline boxes and ruby
// annotations don't take over (css-text-decor-3 §2.1), and its own.
func (s *lyStyler) decorations(st *layout.Style, es *cssElemStyle, get func(string) string, n *html.Node, pseudo string, fs float64) {
	c := s.c
	switch st.Display {
	case layout.DisplayInlineBlock, layout.DisplayInlineFlex, layout.DisplayInlineGrid, layout.DisplayInlineTable, layout.DisplayRubyText:
	default:
		if st.Float != layout.FloatNone || st.Position == layout.PositionAbsolute || st.Position == layout.PositionFixed || pseudo == "marker" {
			break
		}
		p := n
		if pseudo == "" {
			p = c.cssInheritParent(n)
		}
		if p != nil && p.Type == html.ElementNode {
			if ps := s.Style(p); ps != nil {
				st.Decorations = ps.Decorations
			}
		}
	}
	d := layout.TextDecoration{Thickness: layout.DecoAuto, OffsetAuto: true}
	for _, l := range strings.Fields(get("text-decoration-line")) {
		switch l {
		case "underline":
			d.Lines |= layout.DecoUnderline
		case "overline":
			d.Lines |= layout.DecoOverline
		case "line-through":
			d.Lines |= layout.DecoLineThrough
		}
	}
	if d.Lines != 0 {
		d.Color = lyColor(get("text-decoration-color"))
		if (st.TextFill != nil || st.TextStroke != nil) && c.cssIsCurrentColor(es, "text-decoration-color") {
			d.Color = st.TextColor()
			if k := st.TextStroke; k != nil && k.Color.A > 0 {
				d.Color = k.Color
			}
		}
		switch get("text-decoration-style") {
		case "double":
			d.Style = layout.DecoDouble
		case "dotted":
			d.Style = layout.DecoDotted
		case "dashed":
			d.Style = layout.DecoDashed
		case "wavy":
			d.Style = layout.DecoWavy
		}
		px := func(v string) (float64, bool) {
			return s.length(es, v, fs).Resolve(fs)
		}
		switch v := get("text-decoration-thickness"); v {
		case "", "auto":
		case "from-font":
			d.Thickness = layout.DecoFromFont
		default:
			if t, ok := px(v); ok {
				d.Thickness = max(0, t)
			}
		}
		if o, ok := px(get("text-underline-offset")); ok {
			d.Offset, d.OffsetAuto = o, false
		}
		st.Decorations = append(slices.Clip(st.Decorations), d)
	}
	if len(st.Decorations) > 0 {
		st.InkOverlap = get("text-decoration-skip-ink") == "none"
		switch up := get("text-underline-position"); {
		case strings.Contains(up, "under"):
			st.UnderlinePos = layout.UnderlineUnder
		case strings.Contains(up, "from-font"):
			st.UnderlinePos = layout.UnderlineFromFont
		}
	}
}

// textAlign returns the layout value of a computed text-align.
func textAlign(v string) layout.TextAlign {
	switch v {
	case "left", "-webkit-left":
		return layout.TextAlignLeft
	case "right", "-webkit-right":
		return layout.TextAlignRight
	case "center", "-webkit-center", "-internal-center":
		return layout.TextAlignCenter
	case "justify":
		return layout.TextAlignJustify
	case "end":
		return layout.TextAlignEnd
	}
	return layout.TextAlignStart
}

// cssHyphenLimits returns the limits of a computed hyphenate-limit-chars:
// the characters of a word, before and after its hyphen; the last is that
// before it when left out.
func cssHyphenLimits(v string) hyphenate.Limits {
	l := hyphenate.Default
	if v == "auto" {
		return l
	}
	parts := strings.Fields(v)
	for i, to := range []*uint8{&l.Word, &l.Before, &l.After} {
		if i == 2 && len(parts) == 2 {
			i = 1
		}
		if i < len(parts) {
			if n, err := strconv.Atoi(parts[i]); err == nil && n >= 0 {
				*to = uint8(min(n, 255))
			}
		}
	}
	return l
}
