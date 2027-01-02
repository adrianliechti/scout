package layout

import (
	"slices"
	"strconv"
	"strings"

	hatom "golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
)

// Box tree construction (CSS 2.1 §9.2, css-display-3): boxes for elements,
// text runs and generated content; blockification of flex/grid items,
// floats and absolutely positioned boxes; anonymous block boxes around
// inline runs among blocks (splitting inlines that contain blocks);
// anonymous table parts.

type builder struct {
	t       *Tree
	s       Styler
	ft      FlatTree
	ps      PseudoStyler
	counter map[*html.Node]int

	// Relayout: the previous layout, whose boxes of unchanged elements
	// are reused (reuse), and what changed since
	prev    *Tree
	dirty   func(*html.Node) bool
	pending map[*html.Node]markerSrc // marker sources a reuse check computed
	// the previous boxes of the nodes whose entries the build replaced
	// (the map of boxes is the previous layout's)
	replaced map[*html.Node]*Box

	// vertical: a box built has a vertical writing mode
	vertical bool
	// annot: a box built has ruby or emphasis marks
	annot bool
	// the elements of the top layer (toplayer.go)
	top []*html.Node
}

// markerSrc is what a list item's marker is made from.
type markerSrc struct {
	text string
	st   *Style
}

func (bd *builder) children(n *html.Node) []*html.Node {
	if bd.ft != nil {
		return bd.ft.Children(n, nil)
	}
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

func (bd *builder) build(root *html.Node) *Box {
	st := bd.s.Style(root)
	if st == nil || st.Display == DisplayNone {
		return nil
	}
	contents := st.Display == DisplayContents
	if contents {
		st = contentsRootStyle(st)
	}
	pst := bd.principalStyle(root, st)
	b := bd.newBox(root, pst, nil)
	if b == nil {
		return nil
	}
	if contents {
		b.styleMod |= modContents
	}
	if pst != st {
		b.styleMod |= modPrincipal
		st = pst
	}
	b.inlineLevel = false
	b.bfcRoot = true
	bd.setSkip(b, root)
	bd.collectTopLayer(root)
	bd.fill(b, root, st)
	bd.addTopLayer(b)
	return b
}

// principalStyle returns the style an HTML root's box is laid out with:
// its writing mode and direction are its body's, the document's
// principal writing mode (css-writing-modes-4 §8), as in Chrome. The
// style is the previous layout's while the root's and the body's are.
func (bd *builder) principalStyle(root *html.Node, st *Style) *Style {
	if !isTag(root, "html") {
		return st
	}
	var bs *Style
	for _, c := range bd.children(root) {
		if isTag(c, "body") {
			bs = bd.s.Style(c)
			break
		}
	}
	if bs == nil || bs.WritingMode == st.WritingMode && bs.RTL == st.RTL && bs.TextOrientation == st.TextOrientation {
		return st
	}
	if p := bd.prev; p != nil && p.principal[0] == st && p.principal[1] == bs {
		bd.t.principal = p.principal
		return p.principal[2]
	}
	u := principalRootStyle(st, bs)
	bd.t.principal = [3]*Style{st, bs, u}
	return u
}

// principalRootStyle is a root's style with its body's writing mode and
// direction.
func principalRootStyle(st, body *Style) *Style {
	u := *st
	u.twins = nil
	u.WritingMode, u.TextOrientation, u.RTL = body.WritingMode, body.TextOrientation, body.RTL
	return &u
}

func isReplacedTag(n *html.Node) bool {
	if n.Namespace == "svg" {
		return n.Data == "svg"
	}
	if n.Namespace != "" {
		return false
	}
	switch n.DataAtom {
	case hatom.Select:
		return !ListBox(n)
	case hatom.Input:
		switch InputType(n) {
		case "file", "checkbox", "radio":
			return false // containers for generated content
		}
		return true
	case hatom.Img, hatom.Video, hatom.Canvas, hatom.Iframe, hatom.Embed, hatom.Textarea,
		hatom.Meter, hatom.Progress, hatom.Audio, hatom.Frame:
		return true
	case hatom.Object:
		return hasAttr(n, "data") || hasAttr(n, "width")
	}
	return false
}

// fileInput reports whether n is a file input: a block container with its
// button, a generated box, and the names of the files chosen.
func fileInput(n *html.Node) bool {
	return isTag(n, "input") && strings.EqualFold(strings.TrimSpace(attr(n, "type")), "file")
}

// fileButton is the pseudo-element of the button of a file input.
const fileButton = "file-selector-button"

// isButton reports whether b is the box of a button, which lays out its
// content on its own, centers it and is as wide as it.
func isButton(b *Box) bool {
	return b.Node != nil && (b.Pseudo == "" && !b.anonymous && isTag(b.Node, "button") || b.Pseudo == fileButton)
}

// pseudoNames are the pseudo-elements with boxes before and after n's
// children.
func pseudoNames(n *html.Node) [2]string {
	switch {
	case fileInput(n):
		return [2]string{fileButton, ""}
	case isTag(n, "input") && isReplacedTag(n):
		return InputParts(n)
	}
	return [2]string{"before", "after"}
}

// ListBox reports whether a select shows its options as a list: its box is
// a scroller with theirs, as high as its size says.
func ListBox(n *html.Node) bool {
	return n.Data == "select" && n.Namespace == "" && (hasAttr(n, "multiple") || intAttr(n, "size", 0) > 1)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return true
		}
	}
	return false
}

func isTag(n *html.Node, tag string) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data == tag
}

// formattingContain is the containment that makes a box an independent
// formatting context: layout and paint containment, size containers (not
// size containment alone).
const formattingContain = ContainLayout | ContainPaint | ContainSizeQuery

// newBox makes the box of element n; parent is the box it goes into.
func (bd *builder) newBox(n *html.Node, st *Style, parent *Box) *Box {
	drawn := n.Namespace == "svg" && n.Data != "svg"
	if drawn && (parent == nil || parent.kind != kReplaced) {
		return nil // SVG content outside an <svg> renders nothing
	}
	b := &Box{Node: n, Style: st, made: madeIn(parent)}
	disp := st.Display
	// a box in another writing mode than its parent is an independent
	// formatting context, an inline one an inline-block
	// (css-writing-modes-4 §3.3)
	wmRoot := parent != nil && parent.Style != nil && st.WritingMode != parent.Style.WritingMode
	if wmRoot && disp == DisplayInline && !isReplacedTag(n) {
		disp = DisplayInlineBlock
	}
	if st.WritingMode.Vertical() {
		bd.vertical = true
	}
	if st.Emphasis != "" || disp == DisplayRuby || disp == DisplayBlockRuby {
		bd.annot = true
	}
	blockify := parent == nil || st.isOutOfFlow() || st.Float != FloatNone || parent.blockifiesItems()
	if blockify {
		disp = blockified(disp)
	}
	switch {
	case drawn:
		bd.drawnBox(b, st) // (foreign.go)
	case st.AltImage.fallsBack():
		b.kind, b.inlineLevel = kBlock, disp.IsInlineLevel()
	case isReplacedTag(n) || st.ContentImage != "":
		b.kind = kReplaced
		b.inlineLevel = disp.IsInlineLevel()
		if disp.isTablePart() || disp == DisplayFlex || disp == DisplayGrid || disp == DisplayTable {
			b.inlineLevel = false
		}
	case isTag(n, "fieldset"):
		// a block container (fieldset.go)
		b.kind, b.inlineLevel = kBlock, disp.IsInlineLevel()
		b.fs, b.fsSrc, b.styleMod = fsBox, st, modFieldset
		b.Style = fieldsetStyle(st, b.inlineLevel)
		if old := bd.oldBox(n); bd.prev != nil && old != nil && old.fs == fsBox && old.fsSrc == st && old.inlineLevel == b.inlineLevel {
			b.Style = old.Style // (its children's boxes may be the previous ones)
		}
	case isTag(n, "br"):
		b.kind = kBreak // (also in a flex or grid container: fixupItems)
		b.inlineLevel = true
	case fileInput(n):
		b.kind, b.inlineLevel = kBlock, disp.IsInlineLevel() // (whatever its display)
	case isTag(n, "wbr"):
		b.kind, b.inlineLevel = kInline, true
	default:
		switch disp {
		case DisplayInline, DisplayRuby:
			b.kind = kInline
			b.inlineLevel = true
			if isTag(n, "button") {
				b.kind = kBlock // buttons are inline-blocks
			}
		case DisplayRubyText:
			// an annotation of a ruby container (fixupRuby); elsewhere an
			// inline box
			b.kind, b.inlineLevel = kInline, true
			if parent != nil && parent.isRuby() {
				b.kind = kBlock
			}
		case DisplayInlineBlock:
			b.kind, b.inlineLevel = kBlock, true
		case DisplayFlex:
			b.kind = kFlex
		case DisplayInlineFlex:
			b.kind, b.inlineLevel = kFlex, true
		case DisplayGrid:
			b.kind = kGrid
		case DisplayInlineGrid:
			b.kind, b.inlineLevel = kGrid, true
		case DisplayTable:
			b.kind = kTable
		case DisplayInlineTable:
			b.kind, b.inlineLevel = kTable, true
		case DisplayTableRowGroup, DisplayTableHeaderGroup, DisplayTableFooterGroup:
			b.kind = kRowGroup
		case DisplayTableRow:
			b.kind = kRow
		case DisplayTableCell:
			b.kind = kCell
		case DisplayTableColumn, DisplayTableColumnGroup:
			b.kind = kColumn
		default: // block, list-item, flow-root, table-caption
			b.kind = kBlock
		}
	}
	b.bfcRoot = b.kind != kBlock && b.kind != kInline || b.inlineLevel || st.Float != FloatNone ||
		st.isOutOfFlow() || st.Display == DisplayFlowRoot || st.clips() || st.Contain&formattingContain != 0 || disp == DisplayTableCaption ||
		b.kind == kCell || (parent != nil && (parent.kind == kFlex || parent.kind == kGrid)) ||
		b.kind == kBlock && fitsContent(b) || // a form control lays out its content on its own
		b.kind == kBlock && (st.multicol() || st.AlignContent != AlignNormal) || // a multi-column container; aligned content
		wmRoot || b.fs == fsBox || drawn
	if b.kind == kInline {
		b.bfcRoot = false
	}
	bd.register(n, b)
	return b
}

// register makes b the box of node n: its first one in a layout of its
// own, its new one in a relayout, whose map has the previous boxes.
func (bd *builder) register(n *html.Node, b *Box) {
	if bd.prev != nil {
		if _, ok := bd.replaced[n]; !ok {
			bd.replaced[n] = bd.t.boxes[n]
		}
		bd.t.boxes[n] = b
	} else if _, ok := bd.t.boxes[n]; !ok {
		bd.t.boxes[n] = b
	}
}

// oldBox returns the box node n had in the previous layout.
func (bd *builder) oldBox(n *html.Node) *Box {
	if b, ok := bd.replaced[n]; ok {
		return b
	}
	return bd.t.boxes[n]
}

// discard notes that a fixup left out the text run c of b's children
// (white space): it is still its node's box, which a relayout that
// rebuilds b forgets (cleanup).
func (b *Box) discard(c *Box) {
	if c.kind == kText && c.Node != nil {
		b.discarded = append(b.discarded, c)
	}
}

// madeIn returns what of the parent box newBox (and the parent's fixup)
// reads to make a box: a box made in another kind of parent is made
// otherwise.
func madeIn(parent *Box) uint8 {
	if parent == nil {
		return 1
	}
	m := uint8(2)
	if parent.blockifiesItems() {
		m |= 4
	}
	if parent.kind == kFlex || parent.kind == kGrid {
		m |= 8
	}
	if parent.kind == kFlex && parent.Style.LegacyBox {
		m |= 16
	}
	return m
}

// reuse returns the box element c had in the previous layout when it,
// with its subtree, stands for the box c gets now in parent: nothing in
// c's flat subtree changed (dirty), and what building it read besides
// its style is the same (the kind of its parent box, its pseudo-elements'
// styles, its list marker). Split inlines are built anew (their pieces
// are their parent's). nil: c is built anew.
func (bd *builder) reuse(c *html.Node, cs *Style, parent *Box, kidsOK bool) *Box {
	if !kidsOK || bd.dirty(c) {
		return nil
	}
	old := bd.oldBox(c)
	if old == nil || old.Node != c || old.Pseudo != "" || old.kind == kInline || old.cont != nil ||
		old.made != madeIn(parent) || bd.reused(old) {
		return nil
	}
	if parent.kind == kInline && old.isBlockLevelInFlow() {
		// splitInline will lift this block out of its inline parents.
		// Intrinsic sizes (e.g. a percentage-height image in a
		// picture) can depend on that outer block's style.
		p := parent.Parent
		for p != nil && p.kind == kInline {
			p = p.Parent
		}
		if p == nil || old.Parent == nil || old.Parent.Style != p.Style {
			return nil
		}
	}
	if old.fsSrc != nil {
		// the box of a fieldset or in a drawing: made from its computed
		// style (fieldset.go, foreign.go)
		if old.fsSrc != cs || old.styleMod&^(modFieldset|modDrawn) != 0 {
			return nil
		}
	} else if old.Style != cs || old.styleMod != 0 {
		return nil
	}
	if parent.fs == fsContent && isTag(c, "legend") {
		return nil // (which legend is the rendered one is the fieldset's)
	}
	if bd.ps != nil {
		for i, name := range pseudoNames(c) {
			if name != "" && bd.ps.PseudoStyle(c, name) != old.pseudoSt[i] {
				return nil
			}
		}
	}
	if cs.Display == DisplayListItem && old.kind == kBlock {
		// (the item counts in its list now: its marker is made from this)
		m := bd.markerSource(c, cs)
		if m != (markerSrc{old.mkText, old.mkStyle}) {
			bd.pending[c] = m
			return nil
		}
	}
	old.pass = bd.t.pass
	return old
}

// reused reports whether this layout has b from the previous one.
func (bd *builder) reused(b *Box) bool { return bd.prev != nil && b.pass == bd.t.pass }

// kidsReusable reports whether the boxes of b's children may be the
// previous layout's: b's style is the one its previous box had (laying
// out a child reads its parent's style here and there).
func (bd *builder) kidsReusable(b *Box) bool {
	if b.fs == fsContent && b.Parent != nil {
		// a fieldset's content box: the fieldset's style and its content
		// box's are the previous ones (fillFieldset)
		f := b.Parent
		old := bd.oldBox(f.Node)
		if bd.prev == nil || old == nil || old.Style != f.Style || old.fs != fsBox {
			return false
		}
		_, oc := old.fieldsetParts()
		return oc != nil && oc.Style == b.Style
	}
	if bd.prev == nil || b.Node == nil {
		return false
	}
	old := bd.oldBox(b.Node)
	return old != nil && old.Style == b.Style && old.Pseudo == "" && b.Pseudo == ""
}

// cleanup forgets the boxes of the previous layout below old that are
// not in the new one: their nodes have no box now, or another.
func (bd *builder) cleanup(old *Box) {
	for _, d := range old.discarded {
		if bd.t.boxes[d.Node] == d {
			delete(bd.t.boxes, d.Node)
		}
	}
	for _, ch := range old.Children {
		if bd.reused(ch) {
			continue
		}
		if ch.Node != nil && bd.t.boxes[ch.Node] == ch {
			delete(bd.t.boxes, ch.Node)
		}
		bd.cleanup(ch)
	}
}

// blockifiesItems reports whether b is a flex or grid container, whose
// children are blockified; a legacy -webkit-box keeps them as they are
// and wraps its inline-level ones (fixupItems).
func (b *Box) blockifiesItems() bool {
	return b != nil && (b.kind == kGrid || b.kind == kFlex && !b.Style.LegacyBox)
}

// blockified returns the block-level equivalent of a display (css-display-3
// §2.7).
func blockified(d Display) Display {
	switch d {
	case DisplayInline, DisplayInlineBlock:
		return DisplayBlock
	case DisplayInlineFlex:
		return DisplayFlex
	case DisplayInlineGrid:
		return DisplayGrid
	case DisplayInlineTable:
		return DisplayTable
	case DisplayTableRowGroup, DisplayTableHeaderGroup, DisplayTableFooterGroup, DisplayTableRow,
		DisplayTableCell, DisplayTableColumn, DisplayTableColumnGroup, DisplayTableCaption, DisplayRubyText:
		return DisplayBlock
	case DisplayRuby:
		return DisplayBlockRuby
	}
	return d
}

// fill adds the boxes of n's children (and generated content) to b and
// fixes up the child list for b's formatting context.
func (bd *builder) fill(b *Box, n *html.Node, st *Style) {
	if b.kind == kReplaced || b.kind == kBreak {
		switch {
		case b.kind != kReplaced:
		case isTag(n, "input"):
			bd.fillParts(b, n)
		default:
			bd.fillDrawn(b, n)
		}
		return
	}
	if b.fs == fsBox {
		bd.fillFieldset(b, n, st)
		return
	}
	if b.kind == kInline && isTag(n, "wbr") {
		// a zero width space, a place to break the line at
		b.add(&Box{Style: st, kind: kText, inlineLevel: true, text: &textData{generated: "\u200b"}})
		return
	}
	if st.AltImage.fallsBack() {
		bd.fillAlt(b, st)
		return
	}
	if fileInput(n) {
		b.pseudoSt[0] = bd.pseudo(b, n, fileButton)
		b.add(&Box{Style: st, kind: kText, inlineLevel: true, text: &textData{generated: st.ControlText}})
		bd.fixup(b)
		return
	}
	if st.Display == DisplayListItem && b.kind == kBlock {
		bd.marker(b, n, st)
	}
	b.pseudoSt[0] = bd.pseudo(b, n, "before")
	if !isTag(n, "input") { // inputs expose generated content only
		bd.addChildren(b, n, st)
	}
	b.pseudoSt[1] = bd.pseudo(b, n, "after")
	bd.fixup(b)
}

// summaryFirst returns the children of a <details> as it shows them: its
// first <summary>, then the rest.
func summaryFirst(kids []*html.Node) []*html.Node {
	i := slices.IndexFunc(kids, func(c *html.Node) bool {
		return c.Type == html.ElementNode && c.Namespace == "" && c.Data == "summary"
	})
	if i <= 0 {
		return kids
	}
	out := make([]*html.Node, 0, len(kids))
	out = append(out, kids[i])
	out = append(out, kids[:i]...)
	return append(out, kids[i+1:]...)
}

func (bd *builder) addChildren(b *Box, n *html.Node, st *Style) {
	kids := bd.children(n)
	if isTag(n, "details") {
		kids = summaryFirst(kids)
		if len(kids) > 0 && isTag(kids[0], "summary") {
			bd.addNodes(b, n, st, kids[:1])
			kids = kids[1:]
		}
		// The rest of the children are in a single ::details-content
		// box. While closed it has size containment, so their geometry
		// remains available without contributing height or painting.
		var cs *Style
		if bd.ps != nil {
			cs = bd.ps.PseudoStyle(n, "details-content")
		}
		switch {
		case cs == nil:
			if !hasAttr(n, "open") {
				return
			}
		case cs.Display == DisplayNone:
			return
		case cs.Display != DisplayContents:
			pb := pseudoBox(b, n, "details-content", cs)
			pb.skip = cs.ContentVisibility == CVHidden
			bd.addNodes(pb, n, cs, kids)
			bd.fixup(pb)
			b.add(pb)
			return
		}
	}
	bd.addNodes(b, n, st, kids)
}

func (bd *builder) addNodes(b *Box, n *html.Node, st *Style, kids []*html.Node) {
	kidsOK := bd.kidsReusable(b)
	for _, c := range kids {
		switch c.Type {
		case html.TextNode:
			if c.Data == "" {
				continue
			}
			t := &Box{Node: c, Style: st, kind: kText, inlineLevel: true, styleOf: n}
			bd.register(c, t)
			b.add(t)
		case html.ElementNode:
			if len(bd.top) > 0 && slices.Contains(bd.top, c) {
				continue // (addTopLayer)
			}
			cs := bd.s.Style(c)
			if cs == nil || cs.Display == DisplayNone {
				continue
			}
			if cs.Display == DisplayContents && !isReplacedTag(c) {
				bd.pseudo(b, c, "before")
				bd.addChildren(b, c, cs)
				bd.pseudo(b, c, "after")
				continue
			}
			if old := bd.reuse(c, cs, b, kidsOK); old != nil {
				b.add(old)
				continue
			}
			cb := bd.newBox(c, cs, b)
			if cb == nil {
				continue
			}
			bd.setSkip(cb, c)
			b.add(cb)
			bd.fill(cb, c, cs)
		}
	}
}

func pseudoBox(b *Box, n *html.Node, which string, st *Style) *Box {
	pb := &Box{Node: n, Style: st, Pseudo: which}
	disp := st.Display
	if st.isOutOfFlow() || st.Float != FloatNone || b.blockifiesItems() || b.kind == kReplaced {
		disp = blockified(disp)
	}
	if which == fileButton && (disp == DisplayInline || disp == DisplayContents) {
		disp = DisplayInlineBlock
	}
	switch disp {
	case DisplayInline, DisplayContents:
		pb.kind, pb.inlineLevel = kInline, true
	case DisplayInlineBlock:
		pb.kind, pb.inlineLevel, pb.bfcRoot = kBlock, true, true
	case DisplayFlex, DisplayInlineFlex:
		pb.kind, pb.inlineLevel, pb.bfcRoot = kFlex, disp == DisplayInlineFlex, true
	case DisplayGrid, DisplayInlineGrid:
		pb.kind, pb.inlineLevel, pb.bfcRoot = kGrid, disp == DisplayInlineGrid, true
	case DisplayTable, DisplayInlineTable:
		// (the clearfix's ::after { display: table }: an empty table
		// never collapses through)
		pb.kind, pb.inlineLevel, pb.bfcRoot = kTable, disp == DisplayInlineTable, true
	default:
		pb.kind = kBlock
		pb.bfcRoot = st.isOutOfFlow() || st.Float != FloatNone || st.clips() || st.Contain&formattingContain != 0 || st.AlignContent != AlignNormal || b.kind == kFlex || b.kind == kGrid || b.kind == kReplaced || which == fileButton
	}
	return pb
}

// pseudo adds the box of n's ::before or ::after to b, and returns the
// pseudo-element's style (nil: it has none).
func (bd *builder) pseudo(b *Box, n *html.Node, which string) *Style {
	if bd.ps == nil {
		return nil
	}
	st := bd.ps.PseudoStyle(n, which)
	if st == nil || st.Display == DisplayNone || st.Display == DisplayContents && st.Content == "" && st.ContentImage == "" {
		return st
	}
	pb := pseudoBox(b, n, which, st)
	if st.ContentImage != "" {
		// A generated image is an inline child of the pseudo-element.
		// The pseudo-element's own width and height don't resize it.
		pb.add(&Box{Style: anonymousStyle(st, kReplaced), kind: kReplaced, inlineLevel: true, anonymous: true})
	} else if st.Content != "" {
		pb.add(&Box{Style: st, kind: kText, inlineLevel: true, text: &textData{generated: st.Content}})
	}
	if pb.kind != kInline {
		bd.fixup(pb)
	}
	b.add(pb)
	return st
}

// Anonymous boxes inherit from their parent. A generated image also
// takes its source and natural size from the pseudo-element.
func anonymousStyle(parent *Style, k kind) *Style {
	st := Inherit(parent)
	if k == kReplaced {
		st.ContentImage, st.ContentDensity, st.HasNatural = parent.ContentImage, parent.ContentDensity, parent.HasNatural
		st.NaturalW, st.NaturalH, st.NaturalRatio = parent.NaturalW, parent.NaturalH, parent.NaturalRatio
	}
	return st
}

// ordinal returns a list item's number: <ol start>, reversed and <li value>.
func (bd *builder) ordinal(n *html.Node) int {
	list := n.Parent
	if bd.counter == nil {
		bd.counter = map[*html.Node]int{}
	}
	reversed := list != nil && isTag(list, "ol") && hasAttr(list, "reversed")
	next, ok := bd.counter[list]
	if !ok {
		next = 1
		if list != nil && isTag(list, "ol") {
			if reversed {
				next = 0
				for c := list.FirstChild; c != nil; c = c.NextSibling {
					if isTag(c, "li") {
						next++
					}
				}
			}
			if s, err := strconv.Atoi(strings.TrimSpace(attr(list, "start"))); err == nil {
				next = s
			}
		}
	}
	if isTag(n, "li") {
		if v, err := strconv.Atoi(strings.TrimSpace(attr(n, "value"))); err == nil {
			next = v
		}
	}
	if reversed {
		bd.counter[list] = next - 1
	} else {
		bd.counter[list] = next + 1
	}
	return next
}

func roman(v int) string {
	if v <= 0 || v >= 4000 {
		return strconv.Itoa(v)
	}
	vals := []int{1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1}
	syms := []string{"M", "CM", "D", "CD", "C", "XC", "L", "XL", "X", "IX", "V", "IV", "I"}
	var sb strings.Builder
	for i, x := range vals {
		for v >= x {
			sb.WriteString(syms[i])
			v -= x
		}
	}
	return sb.String()
}

// fixup restructures b's children for its formatting context.
func (bd *builder) fixup(b *Box) {
	switch b.kind {
	case kFlex, kGrid:
		bd.fixupItems(b)
	case kTable:
		bd.fixupTable(b)
	case kRowGroup:
		bd.fixupRowGroup(b)
	case kRow:
		bd.fixupRow(b)
	case kBlock, kCell:
		bd.fixupBlock(b)
	case kInline:
		// inline children are fine; blocks inside are split out by the
		// enclosing block container's fixup
		if b.isRuby() {
			bd.fixupRuby(b)
		}
	}
}

func isWhitespaceText(b *Box) bool {
	if b.kind != kText || b.Style.TextSecurity != 0 {
		return false
	}
	if b.Style.WhiteSpace != WhiteSpaceNormal && b.Style.WhiteSpace != WhiteSpaceNowrap {
		if b.Style.WhiteSpace == WhiteSpacePreLine {
			return strings.Trim(b.textString(), " \t") == ""
		}
		return b.textString() == ""
	}
	return strings.Trim(b.textString(), " \t\n\r\f") == ""
}

func (b *Box) textString() string {
	if b.text != nil && b.text.generated != "" {
		return b.text.generated
	}
	if b.Node != nil {
		return b.Node.Data
	}
	return ""
}

func (b *Box) isBlockLevelInFlow() bool {
	return !b.inlineLevel && b.kind != kText && b.kind != kBreak && !b.Style.isOutOfFlow() && b.Style.Float == FloatNone
}

func containsBlock(b *Box) bool {
	for _, c := range b.Children {
		if c.isBlockLevelInFlow() && c.kind != kColumn {
			return true
		}
		if c.kind == kInline && containsBlock(c) {
			return true
		}
	}
	return false
}

func (bd *builder) fixupBlock(b *Box) {
	if b.Style.Display == DisplayBlockRuby && !b.anonymous {
		// block ruby: a block box holding an inline ruby container
		rs := Inherit(b.Style)
		rs.Display = DisplayRuby
		r := &Box{Style: rs, kind: kInline, anonymous: true, inlineLevel: true}
		for _, c := range b.origChildren() {
			r.add(c)
		}
		bd.fixupRuby(r)
		b.add(r)
		b.inlineFC = true
		return
	}
	// Stray table parts get an anonymous table.
	bd.wrapTableParts(b)
	hasBlock := b.kind == kBlock && b.Style.multicol() // (columns hold blocks)
	for _, c := range b.Children {
		if c.isBlockLevelInFlow() || c.kind == kInline && containsBlock(c) {
			hasBlock = true
			break
		}
	}
	if !hasBlock {
		b.inlineFC = len(b.Children) > 0
		return
	}
	old := b.Children
	b.Children = make([]*Box, 0, len(old))
	var run []*Box
	flush := func() {
		content := false
		for _, c := range run {
			if !isWhitespaceText(c) && c.inFlowInline() {
				content = true
				break
			}
		}
		if !content {
			for _, c := range run { // floats and positioned boxes stay
				if c.kind != kText {
					b.add(c)
				} else {
					b.discard(c)
				}
			}
			run = run[:0]
			return
		}
		a := &Box{Style: Inherit(b.Style), kind: kBlock, anonymous: true, inlineFC: true}
		a.Style.Display = DisplayBlock
		for _, c := range run {
			a.add(c)
		}
		b.add(a)
		run = run[:0]
	}
	var place func(c *Box)
	place = func(c *Box) {
		switch {
		case c.isBlockLevelInFlow():
			flush()
			b.add(c)
		case c.kind == kInline && containsBlock(c):
			for _, p := range splitInline(c) {
				if p.isBlockLevelInFlow() {
					flush()
					b.add(p)
				} else {
					run = append(run, p)
				}
			}
		default:
			run = append(run, c)
		}
	}
	for _, c := range old {
		place(c)
	}
	flush()
}

// inFlowInline reports whether a box in an inline run is in-flow content.
func (b *Box) inFlowInline() bool {
	return b.Style == nil || !(b.Style.isOutOfFlow() || b.Style.Float != FloatNone) || b.kind == kText
}

// splitInline splits an inline box containing block-level boxes into
// inline pieces (continuations sharing its element) and the blocks.
func splitInline(ib *Box) []*Box {
	var out []*Box
	cur := ib
	children := ib.origChildren()
	newPiece := func() {
		cur.noEnd = true
		cur = &Box{Node: ib.Node, Style: ib.Style, Pseudo: ib.Pseudo, kind: kInline, inlineLevel: true, cont: ib, noStart: true}
		out = append(out, cur)
	}
	out = append(out, cur)
	for _, c := range children {
		switch {
		case c.isBlockLevelInFlow():
			out = append(out, c)
			newPiece()
		case c.kind == kInline && containsBlock(c):
			for _, p := range splitInline(c) {
				if p.isBlockLevelInFlow() {
					out = append(out, p)
					newPiece()
				} else {
					cur.add(p)
				}
			}
		default:
			cur.add(c)
		}
	}
	return out
}

func (b *Box) origChildren() []*Box {
	ch := make([]*Box, len(b.Children))
	copy(ch, b.Children)
	b.Children = b.Children[:0]
	return ch
}

func (bd *builder) wrapTableParts(b *Box) {
	need := false
	for _, c := range b.Children {
		if c.kind == kRowGroup || c.kind == kRow || c.kind == kCell || c.kind == kColumn {
			need = true
			break
		}
	}
	if !need {
		return
	}
	old := b.Children
	b.Children = nil
	var tbl *Box
	for _, c := range old {
		if c.kind == kRowGroup || c.kind == kRow || c.kind == kCell || c.kind == kColumn ||
			tbl != nil && isWhitespaceText(c) {
			if tbl == nil {
				tbl = &Box{Style: Inherit(b.Style), kind: kTable, anonymous: true, bfcRoot: true}
				tbl.Style.Display = DisplayTable
				b.add(tbl)
			}
			tbl.add(c)
			continue
		}
		if tbl != nil {
			bd.fixupTable(tbl)
			tbl = nil
		}
		b.add(c)
	}
	if tbl != nil {
		bd.fixupTable(tbl)
	}
}

func (bd *builder) fixupItems(b *Box) {
	old := b.Children
	b.Children = make([]*Box, 0, len(old))
	var run []*Box
	flush := func() {
		if len(run) == 0 {
			return
		}
		content := false
		for _, c := range run {
			if !isWhitespaceText(c) {
				content = true
			}
		}
		if !content {
			for _, c := range run {
				b.discard(c)
			}
		}
		if content {
			a := &Box{Style: Inherit(b.Style), kind: kBlock, anonymous: true, inlineFC: true, bfcRoot: true}
			a.Style.Display = DisplayBlock
			for _, c := range run {
				a.add(c)
			}
			if b.Style.LegacyBox {
				bd.fixupBlock(a) // its inlines may hold blocks
			}
			b.add(a)
		}
		run = run[:0]
	}
	for _, c := range old {
		// A -webkit-box doesn't blockify its children: in Chrome a run of
		// inline-level ones (and text) is one anonymous item, as in a
		// block container.
		// Line breaks and word breaks are text, not elements that become
		// items.
		if c.kind == kText || c.kind == kBreak || c.kind == kInline && isTag(c.Node, "wbr") && c.Pseudo == "" ||
			b.Style.LegacyBox && c.inlineLevel && !c.isOutOfFlow() {
			if len(run) == 0 && c.kind == kText && !b.Style.LegacyBox && c.Style.TextSecurity == 0 &&
				strings.Trim(c.textString(), " \t\n\r\f") == "" {
				b.discard(c) // (preserved spaces too, as in Chrome)
				continue
			}
			run = append(run, c)
			continue
		}
		flush()
		if c.kind == kInline { // a blockified generated box
			c.kind = kBlock
			c.inlineLevel = false
			c.bfcRoot = true
			bd.fixupBlock(c)
		}
		c.inlineLevel = false
		c.bfcRoot = true
		b.add(c)
	}
	flush()
	if b.Style.LegacyBox {
		// as Chrome lays out a -webkit-box's children: -webkit-box-flex is
		// their grow and shrink factor, the ordinal group their order
		for _, c := range b.Children {
			c.Style = legacyItemStyle(c.Style)
			c.styleMod |= modLegacy
		}
	}
}

func (bd *builder) fixupTable(b *Box) {
	old := b.Children
	b.Children = nil
	var rows *Box // anonymous row group for stray rows/cells
	for _, c := range old {
		switch {
		case c.kind == kRowGroup || c.kind == kColumn || c.Style.Display == DisplayTableCaption:
			rows = nil
			b.add(c)
		case c.kind == kRow || c.kind == kCell || !isWhitespaceText(c) && c.kind != kText || c.kind == kText && !isWhitespaceText(c):
			if c.isOutOfFlow() {
				b.add(c)
				continue
			}
			if rows == nil {
				rows = &Box{Style: Inherit(b.Style), kind: kRowGroup, anonymous: true}
				rows.Style.Display = DisplayTableRowGroup
				b.add(rows)
			}
			rows.add(c)
		default:
			b.discard(c)
		}
	}
	for _, c := range b.Children {
		if c.kind == kRowGroup && c.anonymous {
			bd.fixupRowGroup(c)
		}
	}
}

func (bd *builder) fixupRowGroup(b *Box) {
	old := b.Children
	b.Children = nil
	var row *Box
	for _, c := range old {
		if c.kind == kRow {
			row = nil
			b.add(c)
			continue
		}
		if isWhitespaceText(c) {
			b.discard(c)
			continue
		}
		if row == nil {
			row = &Box{Style: Inherit(b.Style), kind: kRow, anonymous: true}
			row.Style.Display = DisplayTableRow
			b.add(row)
		}
		row.add(c)
	}
	for _, c := range b.Children {
		if c.anonymous {
			bd.fixupRow(c)
		}
	}
}

func (bd *builder) fixupRow(b *Box) {
	old := b.Children
	b.Children = nil
	var cell *Box
	for _, c := range old {
		if c.kind == kCell {
			cell = nil
			b.add(c)
			continue
		}
		if isWhitespaceText(c) && cell == nil {
			b.discard(c)
			continue
		}
		if cell == nil {
			cell = &Box{Style: Inherit(b.Style), kind: kCell, anonymous: true, bfcRoot: true}
			cell.Style.Display = DisplayTableCell
			b.add(cell)
		}
		cell.add(c)
	}
	for _, c := range b.Children {
		if c.anonymous {
			bd.fixupBlock(c)
		}
	}
}
