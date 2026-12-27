package layout

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Replaced elements (CSS 2.1 §10.3.2, §10.6.2) and form controls, sized
// like Chrome's defaults: text fields by their size attribute and the
// font's average character width, textareas by cols and rows, checkboxes
// 13x13 and so on.

// natural returns the natural content size of a replaced element; hasW
// and hasH say which dimensions it has, ratio its aspect ratio (0: none).
func (lc *lctx) natural(b *Box) (w, h float64, hasW, hasH bool, ratio float64) {
	w, h, hasW, hasH, ratio = lc.naturalSize(b)
	if b.Style.WritingMode.Vertical() && !b.Style.HasNatural && physicalSize(b.Node) {
		w, h, hasW, hasH = h, w, hasH, hasW
		if ratio > 0 {
			ratio = 1 / ratio
		}
	}
	cw, inW := b.containedSize(0)
	ch, inH := b.containedSize(1)
	if !inW && !inH {
		return
	}
	// Size containment: the element is sized as if it had no contents.
	// The width and height of a canvas give its aspect-ratio property,
	// those of an svg are its width and height properties.
	if n := b.Node; n == nil || n.Data != "canvas" {
		ratio = 0
	}
	attribute := func(k string) bool { return b.Node != nil && b.Node.Namespace == "svg" && hasAttr(b.Node, k) }
	if inW && !(hasW && attribute("width")) {
		w, hasW = cw, true
	}
	if inH && !(hasH && attribute("height")) {
		h, hasH = ch, true
	}
	return
}

// physicalSize reports whether an element's natural size is one of width
// and height, not of inline and block size as a form control's is.
func physicalSize(n *html.Node) bool {
	if n == nil {
		return false
	}
	if n.Namespace == "svg" {
		return true
	}
	switch n.Data {
	case "img", "canvas", "video", "audio", "iframe", "embed", "object", "frame":
		return true
	}
	return false
}

// naturalSize is natural without containment, of a horizontal box.
func (lc *lctx) naturalSize(b *Box) (w, h float64, hasW, hasH bool, ratio float64) {
	st, z := b.Style, b.Style.zoom()
	n := b.Node
	if st.HasNatural {
		w, h = st.NaturalW, st.NaturalH
		return w, h, w > 0, h > 0, st.NaturalRatio
	}
	if st.ContentImage != "" {
		return 0, 0, true, true, 0 // until its image loads
	}
	attrPx := func(k string) (float64, bool) {
		v := strings.TrimSpace(attr(n, k))
		v = strings.TrimSuffix(v, "px")
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 {
			return 0, false
		}
		return f * z, true
	}
	if n == nil {
		return 300 * z, 150 * z, true, true, 2
	}
	if n.Namespace == "svg" {
		var vbRatio float64
		if vb := strings.Fields(strings.ReplaceAll(attr(n, "viewBox"), ",", " ")); len(vb) == 4 {
			vw, _ := strconv.ParseFloat(vb[2], 64)
			vh, _ := strconv.ParseFloat(vb[3], 64)
			if vw > 0 && vh > 0 {
				vbRatio = vw / vh
			}
		}
		aw, okW := attrPx("width")
		ah, okH := attrPx("height")
		switch {
		case okW && okH:
			return aw, ah, true, true, ratioOf(aw, ah)
		case okW:
			if vbRatio > 0 {
				return aw, aw / vbRatio, true, true, vbRatio
			}
			return aw, 150 * z, true, false, 0
		case okH:
			if vbRatio > 0 {
				return ah * vbRatio, ah, true, true, vbRatio
			}
			return 300 * z, ah, false, true, 0
		case vbRatio > 0:
			return 0, 0, false, false, vbRatio
		}
		return 300 * z, 150 * z, false, false, 0
	}
	switch n.Data {
	case "img":
		if st.AltImage != AltBlocked {
			return 0, 0, true, true, 0 // no image yet
		}
		// the size of its attributes, whose ratio is the aspect-ratio
		// they map to (or a <picture> source's)
		aw, okW := attrPx("width")
		ah, okH := attrPx("height")
		if okW && okH {
			return aw, ah, true, true, 0
		}
		if alt := st.ControlText; alt != "" {
			m := lc.metrics(st)
			return lc.measureText(alt, st) + 16*z, m.lh, true, true, 0
		}
		if okW {
			return aw, 0, true, false, 0
		}
		if okH {
			return 0, ah, false, true, 0
		}
		return 0, 0, true, true, 0
	case "canvas":
		aw, okW := attrPx("width")
		ah, okH := attrPx("height")
		if !okW {
			aw = 300 * z
		}
		if !okH {
			ah = 150 * z
		}
		return aw, ah, true, true, ratioOf(aw, ah)
	case "video":
		// no video data: the default object size, no ratio (Chrome)
		return 300 * z, 150 * z, true, true, 0
	case "audio":
		return 300 * z, 54 * z, true, true, 0
	case "iframe", "embed", "object", "frame":
		return 300 * z, 150 * z, true, true, 0
	case "meter", "progress":
		return 0, 0, true, true, 0 // (the default style sheet sizes them)
	case "textarea":
		m := lc.metrics(st)
		if st.FieldSizingContent {
			for line := range strings.SplitSeq(st.ControlText, "\n") {
				w = math.Max(w, lc.fieldTextWidth(line, st))
			}
			return math.Max(1, w), m.lh, true, true, 0
		}
		avg, _ := lc.charWidths(st)
		cols := intAttr(n, "cols", 20)
		rows := intAttr(n, "rows", 2)
		bar := 16 * z // (room for the scroll bar)
		if st.OverflowY == OverflowHidden || st.OverflowY == OverflowClip {
			bar = 0
		}
		return math.Ceil(float64(cols)*avg) + bar, float64(rows) * m.lh, true, true, 0
	case "select":
		m := lc.metrics(st)
		wmax := 0.0
		walkOptions(n, func(o *html.Node) {
			wmax = math.Max(wmax, lc.measureText(st.inCase(collapseSpace(textContent(o))), st))
		})
		arrow, height := 16*z, m.asc+m.desc+2*z
		if st.FieldSizingContent {
			// (the option chosen, not the widest)
			if wmax, arrow = lc.measureText(st.ShownText(), st), 20*z; st.ControlText == "" {
				height = 2 * z
			}
		} else {
			wmax = math.Ceil(wmax)
		}
		if !st.MenuList {
			// appearance: none: the text on a line box, no arrow
			_, lh := selectLine(st, m)
			return wmax, lh, true, true, 0
		}
		// Chrome's menu list (Mac): 16px beside the text for the arrow
		// and padding, and a line of the font's ascent and descent with
		// 1px above and below
		return wmax + arrow, height, true, true, 0
	case "input":
		return lc.inputSize(b)
	}
	return 300 * z, 150 * z, true, true, 0
}

func ratioOf(w, h float64) float64 {
	if w > 0 && h > 0 {
		return w / h
	}
	return 0
}

func intAttr(n *html.Node, k string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(attr(n, k)))
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// fieldTextWidth is the width of a line of a text field.
func (lc *lctx) fieldTextWidth(s string, st *Style) float64 {
	if st.TextSecurity != 0 && !st.ControlPlaceholder {
		s = MaskText(s, st.TextSecurity)
	} else {
		s = st.inCase(s)
	}
	return lc.measureText(s, st)
}

// listBoxHeight is the content height of a select's list: a row for each
// of its size, as high as its highest option.
func (lc *lctx) listBoxHeight(b *Box) float64 {
	size := intAttr(b.Node, "size", 0)
	if size < 1 {
		size = 4
	}
	if b.Style.FieldSizingContent {
		size = 0
		walkOptions(b.Node, func(*html.Node) { size++ })
	}
	row := 0.0
	var walk func(p *Box)
	walk = func(p *Box) {
		for _, ch := range p.Children {
			if ch.Node != nil && ch.Node.Data == "option" {
				row = math.Max(row, ch.H)
			} else {
				walk(ch)
			}
		}
	}
	if walk(b); row == 0 {
		m := lc.metrics(b.Style)
		row = m.asc + m.desc + 1
	}
	return float64(size) * row
}

func walkOptions(n *html.Node, f func(*html.Node)) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if c.Data == "option" {
			f(c)
		} else if c.Data == "optgroup" {
			walkOptions(c, f)
		}
	}
}

func textContent(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				sb.WriteString(c.Data)
			} else {
				walk(c)
			}
		}
	}
	walk(n)
	return sb.String()
}

// selectLine returns the ascent and the height of the line a drop-down
// <select> shows its option on: the font's, without its line gap, unless
// the author gave it another (LayoutTheme::AdjustMenuListStyle).
func selectLine(st *Style, m *fmetrics) (asc, lh float64) {
	if st.MenuList || st.LineHeight <= 0 && st.LineHeightNum <= 0 && !st.LineHeightZero {
		return m.asc, m.asc + m.desc
	}
	asc, _ = m.leading()
	return asc, m.lh
}

func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// charWidths returns the character width text fields size by and the
// maximum character width that adds to a text input's, as Blink on macOS
// takes them (scout presents as Chrome on a Mac; SimpleFontData's
// PlatformInit and LayoutTextControl's GetAvgCharWidth): the advance of
// "x" (at least its rounded width), and the rounded larger of that
// and the ascent. These are glyph widths before tracking. A font family
// Blink deems to have no valid average width sizes by the width of "0"
// and has no maximum. They are the font's horizontal metrics in any
// writing mode: a vertical field is as long as a horizontal one is wide.
func (lc *lctx) charWidths(st *Style) (avg, max float64) {
	m := lc.metrics(st)
	// Match the size used for platform font metrics. At 13.3333px,
	// sizing a Courier column at the full precision would make each
	// one just over 8px, enough to grow a textarea by a whole pixel.
	size := math.Floor(float64(float32(m.size)*100)) / 100
	if len(st.FontFamily) == 0 || invalidAvgCharWidth[st.FontFamily[0]] {
		return m.f.UntrackedAdvance('0', size), 0
	}
	avg = m.f.UntrackedAdvance('x', size)
	if avg <= 0 {
		avg = m.xh
	}
	asc := m.asc
	if st.CentralBaseline() {
		asc = m.f.Metrics(m.size).Ascent // (m's is the central baseline's)
	}
	return math.Max(avg, math.Round(avg)), math.Round(math.Max(avg, asc))
}

// invalidAvgCharWidth are the font families Blink does not size text
// fields by the average character width of (LayoutTextControl's
// kFontFamiliesWithInvalidCharWidth; case-sensitive, as there).
var invalidAvgCharWidth = map[string]bool{
	"American Typewriter": true, "Arial Hebrew": true, "Chalkboard": true, "Cochin": true,
	"Corsiva Hebrew": true, "Courier": true, "Euphemia UCAS": true, "Geneva": true,
	"Gill Sans": true, "Hei": true, "Helvetica": true, "Hoefler Text": true,
	"InaiMathi": true, "Kokonor": true, "Lucida Grande": true, "Marker Felt": true,
	"Monaco": true, "Mshtakan": true, "New Peninsula Inim": true, "Optima": true,
	"Osaka": true, "Papyrus": true, "PCMyungjo": true, "STHeiti": true,
	"Times": true, "Zapfino": true,
}

func (s *Style) buttonIndent(width float64) float64 {
	if s.IndentHanging {
		return 0
	}
	return s.TextIndent.Or(width, 0)
}

// ButtonLabelOffset aligns an input button's single line like inline
// layout, from the line-left edge of its content box.
func (s *Style) ButtonLabelOffset(width, label float64) float64 {
	indent := s.buttonIndent(width)
	x := alignShift(s, s.align(true), width-label-indent)
	if !s.RTL {
		x += indent
	}
	return x
}

func (lc *lctx) inputSize(b *Box) (w, h float64, hasW, hasH bool, ratio float64) {
	n, st, z := b.Node, b.Style, b.Style.zoom()
	m := lc.metrics(st)
	typ := InputType(n)
	switch typ {
	case "checkbox", "radio":
		if !st.NativeAppearance {
			return 0, 0, true, true, 0
		}
		return 13 * z, 13 * z, true, true, 0
	case "range":
		return 129 * z, sliderHeight(st), true, true, 0
	case "color":
		return 44 * z, 23 * z, true, true, 0
	case "image":
		return 0, 0, true, true, 0
	case "submit", "reset", "button":
		label := st.ControlText
		if label == "" && !hasAttr(n, "value") {
			switch typ {
			case "submit":
				label = "Submit"
			case "reset":
				label = "Reset"
			}
		}
		w = lc.measureText(st.inCase(label), st) + st.buttonIndent(0)
		return max(0, w), m.lh, true, true, 0
	}
	partsW, partsH := lc.partsSize(b)
	if st.Date != nil {
		w, h := lc.dateSize(st.Date, st)
		return math.Ceil((w+partsW)*64) / 64, math.Max(h, partsH), true, true, 0
	}
	if st.FieldSizingContent {
		// the value and the button after it, or the placeholder
		w, end := 0.0, partsW
		if w = lc.fieldTextWidth(st.ControlText, st); st.ControlPlaceholder {
			w = math.Max(w, 1+end)
		} else {
			w = math.Max(w, 1) + end
		}
		return w, math.Max(m.lh, partsH), true, true, 0
	}
	avg, maxc := lc.charWidths(st)
	size, stepper := 20, 0.0
	if typ != "number" { // (the attribute does not apply there)
		size = intAttr(n, "size", 20)
	} else if s, ok := numberSize(n); ok {
		size = s
		if p := b.Part(SpinButton); p != nil {
			stepper = p.Style.Width.Or(0, 0) + fixedBP(p.Style)
		}
	}
	cw := avg * float64(size)
	if maxc > 0 {
		// (Blink: "IE adds some extra width")
		cw += maxc - avg
	}
	return math.Ceil(cw) + stepper, m.lh, true, true, 0
}

// numberSize returns the characters a number input with a min and a max is
// wide: enough for each of its min, max and step (Blink's
// NumberInputType::SizeShouldIncludeDecoration).
func numberSize(n *html.Node) (int, bool) {
	step := strings.TrimSpace(attr(n, "step"))
	if strings.EqualFold(step, "any") {
		return 0, false
	}
	b0, a0, ok0 := digitsOf(attr(n, "min"))
	b1, a1, ok1 := digitsOf(attr(n, "max"))
	if !ok0 || !ok1 {
		return 0, false
	}
	b2, a2, ok := digitsOf(step)
	if !ok {
		b2, a2 = 1, 0
	}
	size := max(b0, b1, b2)
	if after := max(a0, a1, a2); after > 0 {
		size += 1 + after
	}
	return size, true
}

// digitsOf returns the characters number s takes before and after its
// decimal point.
func digitsOf(s string) (before, after int, ok bool) {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) || strings.HasPrefix(s, "+") {
		return 0, 0, false
	}
	i, f, _ := strings.Cut(strconv.FormatFloat(v, 'f', -1, 64), ".")
	return len(i), len(f), true
}

// controlBaseline reports whether a replaced element aligns by its text
// (text fields, selects, buttons) rather than its bottom edge.
func controlBaseline(b *Box) bool {
	n := b.Node
	if n == nil || n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "select":
		return true
	case "input":
		switch strings.ToLower(attr(n, "type")) {
		case "checkbox", "radio", "range", "image", "color":
			return false
		}
		return true
	}
	return false
}

// formControl reports whether a replaced box here is a form control, a
// block to Blink: as a grid item of auto size it fills its area.
func formControl(b *Box) bool {
	n := b.Node
	if n == nil || n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "input":
		return !strings.EqualFold(strings.TrimSpace(attr(n, "type")), "image")
	case "select", "textarea", "meter", "progress":
		return true
	}
	return false
}

// fillsBlock reports whether a block-level replaced box of auto width is as
// wide as its containing block: one aligned by justify-self: stretch, and a
// meter or progress bar, plain blocks to Blink.
func fillsBlock(b *Box, c cons) bool {
	if b.inlineLevel || c.shrink || c.cbW < 0 || b.Style.Width.Kind != LengthAuto {
		return false
	}
	return isTag(b.Node, "meter") || isTag(b.Node, "progress") || blockJustify(b) == AlignStretch
}

// tickBox reports whether b is a checkbox or a radio button in the
// platform's look.
func tickBox(b *Box) bool {
	if n := b.Node; b.Style.NativeAppearance && n != nil && n.Namespace == "" && n.Data == "input" {
		switch strings.ToLower(strings.TrimSpace(attr(n, "type"))) {
		case "checkbox", "radio":
			return true
		}
	}
	return false
}

// sizing returns the natural size and the aspect ratio a replaced box
// sizes by: its aspect-ratio, unless that is "auto && <ratio>" and the box
// has a natural ratio. A ratio of its own goes with the natural width,
// not height (an 80x40 image with aspect-ratio: 1/1 is 80x80).
func (lc *lctx) sizing(b *Box) (nw, nh float64, hasW, hasH bool, ratio float64) {
	nw, nh, hasW, hasH, ratio = lc.natural(b)
	if ar := b.Style.AspectRatio; ar > 0 && !tickBox(b) && !(b.Style.AspectRatioAuto && ratio > 0) {
		ratio, hasH = ar, hasH && !hasW
	}
	return nw, nh, hasW, hasH, ratio
}

// toUnit rounds a size got by an aspect ratio down to a 64th of a pixel, as
// Chrome does.
func toUnit(v float64) float64 { return math.Floor(v*64+1e-6) / 64 }

// autoSize returns the content size of a replaced box with auto width and
// height, before min and max sizes (CSS 2.1 §10.3.2, §10.6.2); ok is false
// for one with a ratio and no natural size, whose width comes from its
// containing block.
func autoSize(nw, nh float64, hasW, hasH bool, ratio, zoom float64) (w, h float64, ok bool) {
	switch {
	case hasW && hasH:
		return nw, nh, true
	case hasW && ratio > 0:
		return nw, toUnit(nw / ratio), true
	case hasH && ratio > 0:
		return toUnit(nh * ratio), nh, true
	case ratio > 0:
		return 0, 0, false
	}
	w, h = 300*zoom, 150*zoom
	if hasW {
		w = nw
	}
	if hasH {
		h = nh
	}
	return w, h, true
}

// constrain applies min and max sizes to the auto size w x h of a replaced
// box with a ratio, keeping it as far as they allow (the table of
// CSS 2.1 §10.4).
func constrain(w, h, ratio, minW, maxW, minH, maxH float64) (float64, float64) {
	maxW, maxH = math.Max(minW, maxW), math.Max(minH, maxH)
	switch {
	case w > maxW && h > maxH:
		if maxW <= maxH*ratio {
			return maxW, math.Max(minH, toUnit(maxW/ratio))
		}
		return math.Max(minW, toUnit(maxH*ratio)), maxH
	case w < minW && h < minH:
		if minW <= minH*ratio {
			return math.Min(maxW, toUnit(minH*ratio)), minH
		}
		return minW, math.Min(maxH, toUnit(minW/ratio))
	case w < minW && h > maxH:
		return minW, maxH
	case w > maxW && h < minH:
		return maxW, minH
	case w > maxW:
		return maxW, math.Max(minH, toUnit(maxW/ratio))
	case w < minW:
		return minW, math.Min(maxH, toUnit(minW/ratio))
	case h > maxH:
		return math.Max(minW, toUnit(maxH*ratio)), maxH
	case h < minH:
		return math.Min(maxW, toUnit(minH*ratio)), minH
	}
	return w, h
}

// hasNaturalSize reports whether a replaced box has a natural width or
// height, not only a ratio.
func (lc *lctx) hasNaturalSize(b *Box) bool {
	_, _, hasW, hasH, ratio := lc.sizing(b)
	return hasW || hasH || ratio <= 0
}

// replacedIntrinsicW returns the content width of a replaced box with an
// auto width: the width a definite height gives through its ratio, else
// its auto size's, with the min and max sizes of a known length applied
// (an 80x40 image with max-height: 20px is 40 wide). One with a ratio and
// no natural size has none (0), as in Chrome.
func (lc *lctx) replacedIntrinsicW(b *Box) float64 {
	st := b.Style
	nw, nh, hasW, hasH, ratio := lc.sizing(b)
	// a definite height and a ratio give the width (CSS 2.1 §10.3.2)
	if h, ok := lc.replacedDefiniteH(b); ok && ratio > 0 {
		return h * ratio
	}
	w, h, ok := autoSize(nw, nh, hasW, hasH, ratio, b.Style.zoom())
	if !ok {
		// only a ratio: no width of its own, or for a percentage the
		// default object's
		if w, h = 0, 0; st.Width.HasPct() {
			return 300 * st.zoom()
		}
	}
	if ratio > 0 {
		minW, maxW := fixedLimits(st.MinWidth, st.MaxWidth, fixedBP(st), st.BoxSizing)
		minH, maxH := fixedLimits(st.MinHeight, st.MaxHeight, fixedBPV(st), st.BoxSizing)
		w, _ = constrain(w, h, ratio, minW, maxW, minH, maxH)
	}
	return w
}

// fixedLimits returns the content-box min and max sizes of the lengths
// min and max, percentages left out.
func fixedLimits(min, max Length, bp float64, bs BoxSizing) (lo, hi float64) {
	toContent := func(v float64) float64 {
		if bs == BorderBox {
			return math.Max(0, v-bp)
		}
		return v
	}
	hi = math.Inf(1)
	if v, ok := min.Resolve(-1); ok {
		lo = toContent(v)
	}
	if v, ok := max.Resolve(-1); ok {
		hi = toContent(v)
	}
	return lo, hi
}

// stretchedH returns the height of an auto-height item stretched on the
// only line of a row flex container of fixed height, definite before
// layout.
func stretchedH(b *Box) (float64, bool) {
	st, p := b.Style, b.Parent
	if p == nil || p.Style == nil || p.kind != kFlex || !st.Height.IsAuto() || st.isOutOfFlow() ||
		p.Style.FlexDirection != FlexRow && p.Style.FlexDirection != FlexRowReverse || p.Style.FlexWrap != FlexNoWrap ||
		st.Margin[Top].IsAuto() || st.Margin[Bottom].IsAuto() {
		return 0, false
	}
	a := st.AlignSelf
	if a == AlignAuto {
		a = p.Style.AlignItems
	}
	h, ok := p.Style.Height.Resolve(-1)
	if !ok || a != AlignNormal && a != AlignStretch {
		return 0, false
	}
	if p.Style.BoxSizing == BorderBox {
		h -= fixedBPV(p.Style)
	}
	return math.Max(0, h-st.Margin[Top].Or(-1, 0)-st.Margin[Bottom].Or(-1, 0)), true
}

// replacedDefiniteH returns the content height of a replaced box when it
// is definite before layout: a length, or a percentage of a parent with a
// fixed height (an <img style="height:100%"> in a 28px link), clamped by
// min- and max-height.
func (lc *lctx) replacedDefiniteH(b *Box) (float64, bool) {
	st := b.Style
	cbH := -1.0
	if p := b.Parent; p != nil && p.Style != nil && st.Height.HasPct() {
		if p == lc.crossItem {
			cbH = lc.crossHeight
		} else if ph, ok := p.Style.Height.Resolve(-1); ok {
			if p.Style.BoxSizing == BorderBox {
				ph -= fixedBPV(p.Style)
			}
			cbH = math.Max(0, ph)
		}
	}
	h, ok := st.Height.Resolve(cbH)
	if ok && st.BoxSizing == BorderBox {
		h -= fixedBPV(st)
	}
	if !ok {
		if h, ok = stretchedH(b); !ok {
			return 0, false
		}
		h -= fixedBPV(st)
	}
	toContent := func(v float64) float64 {
		if st.BoxSizing == BorderBox {
			return v - fixedBPV(st)
		}
		return v
	}
	if v, ok := st.MaxHeight.Resolve(cbH); ok {
		h = math.Min(h, toContent(v))
	}
	if v, ok := st.MinHeight.Resolve(cbH); ok {
		h = math.Max(h, toContent(v))
	}
	return math.Max(0, h), true
}

// limits returns b's content-box min- and max-width and -height in a
// containing block of cbW x cbH: what clampW and clampH apply.
func (b *Box) limits(cbW, cbH float64) (minW, maxW, minH, maxH float64) {
	bpH, bpV := b.bpH(), b.bpV()
	return b.clampW(0, cbW) - bpH, b.clampW(math.Inf(1), cbW) - bpH,
		b.clampH(0, cbH) - bpV, b.clampH(math.Inf(1), cbH) - bpV
}

func (lc *lctx) layoutReplaced(b *Box, c cons) {
	st := b.Style
	nw, nh, hasW, hasH, ratio := lc.sizing(b)
	w, wok := b.specW(c.cbW)
	h, hok := b.specH(c.cbH)
	if c.w >= 0 {
		w, wok = c.w, true
	}
	if c.h >= 0 {
		h, hok = c.h, true
	}
	if !wok && fillsBlock(b, c) {
		w, wok = math.Max(b.bpH(), c.cbW-b.mH()), true
	}
	bpH, bpV := b.bpH(), b.bpV()
	clampW := func(cw float64) float64 {
		w := math.Max(0, cw) + bpH
		if mn, mx := st.MinWidth.contentKeyword(), st.MaxWidth.contentKeyword(); mn || mx {
			own := nw // its content's width
			switch {
			case ratio > 0 && hok:
				own = (h - bpV) * ratio
			case !hasW:
				own = 300 * st.zoom()
			}
			if mx {
				w = math.Min(w, own+bpH)
			}
			if mn {
				w = math.Max(w, own+bpH)
			}
		}
		return b.clampW(w, c.cbW) - bpH
	}
	clampH := func(ch float64) float64 { return b.clampH(math.Max(0, ch)+bpV, c.cbH) - bpV }
	// a specified size is clamped by its min and max; an auto one follows
	// the other's used size through the ratio, then is clamped itself
	// (CSS 2.1 §10.3.2, §10.6.2)
	var cw, ch float64
	switch {
	case wok && hok:
		cw, ch = clampW(w-bpH), clampH(h-bpV)
	case wok:
		cw = clampW(w - bpH)
		switch {
		case ratio > 0:
			ch = toUnit(cw / ratio)
		case hasH:
			ch = nh
		default:
			ch = 150 * st.zoom()
		}
		ch = clampH(ch)
	case hok:
		ch = clampH(h - bpV)
		switch {
		case ratio > 0:
			cw = toUnit(ch * ratio)
		case hasW:
			cw = nw
		default:
			cw = 300 * st.zoom()
		}
		cw = clampW(cw)
	default:
		var ok bool
		if cw, ch, ok = autoSize(nw, nh, hasW, hasH, ratio, b.Style.zoom()); !ok {
			// only a ratio: as wide as a block in the containing block
			avail := c.cbW
			if c.shrink && c.availW > 0 {
				avail = c.availW
			}
			if avail < 0 {
				avail = 300 * st.zoom()
			}
			cw = math.Max(0, avail-b.mH()-bpH)
			ch = toUnit(cw / ratio)
		}
		if ratio > 0 {
			minW, maxW, minH, maxH := b.limits(c.cbW, c.cbH)
			cw, ch = constrain(cw, ch, ratio, minW, maxW, minH, maxH)
		} else {
			cw, ch = clampW(cw), clampH(ch)
		}
	}
	if !hok && ratio > 0 && st.AspectRatio > 0 && st.MinHeight.IsAuto() && formControl(b) {
		ch = math.Max(ch, clampH(nh)) // (its content: a block to Blink)
	}
	b.Field = lc.textField(b, lc.layoutParts(b, cw, ch))
	if !hok && st.FieldSizingContent && b.Field != nil && b.Node.Data == "textarea" {
		ch = clampH(float64(len(b.Field.Lines)) * b.Field.LineHeight)
	}
	b.W, b.H = cw+bpH, ch+bpV
	lc.layoutDrawn(b)
	if !b.inlineLevel && c.w < 0 && c.cbW >= 0 && !c.shrink {
		b.alignBlock(c.cbW-b.W-b.mH(), blockJustify(b))
	}
	b.hasBaseline = false
	if !st.CentralBaseline() && (tickBox(b) || b.Node != nil && b.Node.Namespace == "" && b.Node.Data == "input" &&
		strings.EqualFold(strings.TrimSpace(attr(b.Node, "type")), "range")) {
		// (Chrome: its bottom, without the margin)
		b.baseline, b.hasBaseline = b.H, true
		b.firstBL, b.hasFirstBL = b.H, true
	} else if controlBaseline(b) {
		m := lc.metrics(st)
		inner := b.H - b.bpV()
		a, _ := m.leading()
		free := (inner - m.lh) / 2 // (less than 0: on both sides of it)
		if b.Node.Data == "select" {
			var lh float64
			a, lh = selectLine(st, m)
			free = math.Max(0, (inner-lh)/2)
			if st.MenuList {
				free = math.Max(st.zoom(), free)
			}
		}
		top := b.Border[Top] + b.Padding[Top] + free
		b.baseline, b.hasBaseline = top+a, true
		if st.WritingMode == VerticalLR {
			// the line-over side of its text, and of the line it sits
			// on, is its block end (mirrorLine)
			b.baseline = b.H - (b.Border[Bottom] + b.Padding[Bottom] + free + a)
		}
		b.firstBL, b.hasFirstBL = b.baseline, true
	} else if isTag(b.Node, "textarea") {
		// its text's, to a flex or grid row (on a line, its bottom)
		a, _ := lc.metrics(st).leading()
		b.firstBL, b.hasFirstBL = b.Border[Top]+b.Padding[Top]+a, true
	} else if n := b.Node; n != nil && n.Namespace == "" && n.Data == "input" && !st.CentralBaseline() &&
		strings.EqualFold(strings.TrimSpace(attr(n, "type")), "color") {
		// Chrome: the bottom of the color swatch (on vertical lines, the
		// middle of its margin box)
		b.baseline, b.hasBaseline = b.H, true
		if p := b.Part(Swatch); p != nil {
			b.baseline = p.Parent.y + p.y + p.H
		}
		b.firstBL, b.hasFirstBL = b.baseline, true
	}
}
