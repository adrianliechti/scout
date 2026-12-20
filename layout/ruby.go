package layout

import (
	"math"
	"unicode"
)

// Ruby (css-ruby-1, as Chrome 158 lays it out). A ruby container is an
// inline box whose content pairs bases with annotations (its ruby-text
// children, <rt>): each pair is a ruby column, an atomic inline as wide as
// the wider of the two, which lines break between but not inside. The
// base sits in the line like the text around it (its line box is the
// base's), the annotation above it (ruby-position: under, below),
// half-size by the UA style, at the em box of the base's font; a narrower
// base or annotation is centered (ruby-align). An annotation wider than
// its base overhangs the text next to the ruby by up to half its font
// size. Annotations take no room in their line box but push the lines
// apart where they would overlap the next or previous line's text, and
// make room for themselves at the start of a block that has a border or
// its own formatting context, and at the end of one when below.

func (b *Box) isRuby() bool {
	return b != nil && b.kind == kInline && b.Style != nil && b.Style.Display == DisplayRuby
}

// rubyPart reports whether b is the base or the annotation of a ruby
// column, whose lines are those of the ruby's line (lineContent).
func rubyPart(b *Box) bool { return b.Parent != nil && b.Parent.kind == kRubyCol }

// fixupRuby groups a ruby container's children into ruby columns: the
// content before each annotation is its base; consecutive annotations
// have empty bases.
func (bd *builder) fixupRuby(b *Box) {
	old := b.Children
	b.Children = make([]*Box, 0, len(old))
	var base []*Box
	column := func(ann *Box) {
		content := ann != nil
		for _, c := range base {
			if !isWhitespaceText(c) {
				content = true
			}
		}
		if !content {
			for _, c := range base {
				b.discard(c)
			}
			base = base[:0]
			return
		}
		bs := Inherit(b.Style)
		bs.Display = DisplayBlock
		bs.TextIndent = Px(0)
		bs.TextAlign = TextAlignCenter
		if b.Style.RubyAlign == RubyStart || b.Style.RubyAlign == RubySpaceBetween {
			bs.TextAlign = TextAlignStart
		}
		col := &Box{Style: bs, kind: kRubyCol, anonymous: true, inlineLevel: true, bfcRoot: true}
		bb := &Box{Style: bs, kind: kBlock, anonymous: true, inlineLevel: true, bfcRoot: true}
		for _, c := range base {
			bb.add(c)
		}
		bd.fixupBlock(bb)
		col.add(bb)
		if ann != nil {
			ann.inlineLevel, ann.bfcRoot = true, true
			col.add(ann)
		}
		b.add(col)
		base = nil
	}
	for _, c := range old {
		if c.kind == kBlock && c.Style.Display == DisplayRubyText && !c.anonymous {
			column(c)
			continue
		}
		base = append(base, c)
	}
	column(nil)
}

// layoutRubyCol lays out a ruby column: its base and annotation at their
// max-content widths, the column as wide as the wider, the annotation
// over or under the base. It records how far the annotation may overhang
// the text beside the ruby (rubyOverhang).
func (lc *lctx) layoutRubyCol(col *Box, c cons) {
	if len(col.Children) == 0 {
		return
	}
	base := col.Children[0]
	var ann *Box
	if len(col.Children) > 1 {
		ann = col.Children[1]
	}
	free := cons{cbW: c.cbW, cbH: -1, w: -1, h: -1, shrink: true, availW: 1e7}
	lc.layout(base, free, nil, 0, 0)
	bw, aw := base.W, 0.0
	if ann != nil {
		lc.layout(ann, free, nil, 0, 0)
		aw = ann.W + ann.mH()
	}
	w := math.Max(bw, aw)
	lc.layout(base, cons{cbW: c.cbW, cbH: -1, w: w, h: -1}, nil, 0, 0)
	base.x, base.y = 0, 0
	col.W, col.H = w, base.H
	col.baseline, col.hasBaseline = base.baseline, base.hasBaseline
	col.firstBL, col.hasFirstBL = base.firstBL, base.hasFirstBL
	col.rubyOH = [2]float64{}
	if !base.hasBaseline {
		// an empty base: a line of its font
		m := lc.metrics(base.Style)
		a, _ := m.leading()
		col.H = math.Max(col.H, m.lh)
		col.baseline, col.hasBaseline = a, true
		col.firstBL, col.hasFirstBL = a, true
		base.baseline, base.hasBaseline = a, true
	}
	if ann == nil {
		return
	}
	lc.layout(ann, cons{cbW: c.cbW, cbH: -1, w: math.Max(0, w-ann.mH()), h: -1}, nil, 0, 0)
	if st := ann.Style; ann.inlineFC && len(ann.Lines) == 1 && st.Height.IsAuto() {
		// an annotation is as tall as its text's content area, whatever
		// its line-height (Chrome)
		am := lc.metrics(st)
		top := ann.Border[Top] + ann.Padding[Top]
		if dy := top + am.asc - ann.Lines[0].rb; dy != 0 {
			shiftInline(ann, dy)
			ann.Lines[0].ry += dy
			ann.Lines[0].rb += dy
			ann.baseline += dy
		}
		ann.H = am.asc + am.desc + ann.bpV()
	}
	align := col.Style.RubyAlign
	if aw < w && (align == RubySpaceAround || align == RubyCenter) {
		slideInline(ann, (w-aw)/2)
	}
	// the annotation at the base font's em box (Chrome: its ascent and
	// descent in proportion, rounded)
	m := lc.metrics(base.Style)
	emA, emD := m.emBox()
	bl := base.baseline
	if !base.hasBaseline {
		a, _ := m.leading()
		bl = a
	}
	ann.x = ann.Margin[Left]
	if ann.Style.RubyUnder {
		ann.y = bl + emD + ann.Margin[Top]
	} else {
		ann.y = bl - emA - ann.H - ann.Margin[Bottom]
	}
	// what the annotation may overhang on each side: the room a centered
	// base leaves before its first and after its last character (its
	// expansion opportunities, as Chrome spaces them around), up to half
	// the annotation's font size
	if aw > bw && bw > 0 {
		diff := aw - bw
		var gap [2]float64
		switch align {
		case RubySpaceAround, RubyCenter:
			n := rubyOpportunities(base)
			gap = [2]float64{diff / float64(2*n), diff / float64(2*n)}
		case RubyStart:
			gap[1] = diff
		}
		half := ann.Style.FontSize / 2
		col.rubyOH = [2]float64{math.Min(gap[0], half), math.Min(gap[1], half)}
	}
}

// rubyOpportunities counts the base's expansion opportunities for
// space-around: its CJK characters, or 1.
func rubyOpportunities(base *Box) int {
	n := 0
	base.Walk(func(x *Box) bool {
		if x.kind == kText {
			for _, r := range x.textString() {
				if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
					n++
				}
			}
		}
		return true
	})
	return max(n, 1)
}

// rubyOverhang sets the margins of ruby column col, the item at index i
// of d, by which its annotation overhangs the text next to its ruby
// container: not another ruby column, nor nothing (the line's or block's
// edge).
func (lc *lctx) rubyOverhang(d *ifcData, i int, col *Box) {
	ruby := col.Parent
	if !ruby.isRuby() || col.rubyOH == ([2]float64{}) || ruby.Style.RubyNoOverhang {
		return
	}
	text := func(step int) bool {
		for j := i + step; j >= 0 && j < len(d.items); j += step {
			it := &d.items[j]
			switch it.kind {
			case iOpen, iClose:
				if it.box == ruby || it.box.Pseudo == "" && it.box.anonymous {
					continue
				}
				if it.edge > 0 {
					return false
				}
				continue
			case iText:
				return it.text != ""
			}
			return false
		}
		return false
	}
	if ruby.Children[0] == col && text(-1) {
		col.Margin[Left] = -col.rubyOH[0]
	}
	if ruby.Children[len(ruby.Children)-1] == col && text(1) {
		col.Margin[Right] = -col.rubyOH[1]
	}
}

// slideInline moves the inline content of block container b (its lines,
// their fragments and atomic inlines) right by dx.
func slideInline(b *Box, dx float64) {
	for i := range b.Lines {
		b.Lines[i].rx += dx
	}
	var walk func(p *Box)
	walk = func(p *Box) {
		for _, ch := range p.Children {
			if ch.IsInline() {
				for i := range ch.Frags {
					ch.Frags[i].rx += dx
				}
				walk(ch)
			} else if ch.inlineLevel && !ch.isOutOfFlow() {
				ch.x += dx
			}
		}
	}
	walk(b)
}

// annotLines is what laying out the lines of a block container with
// ruby annotations or emphasis marks reads of the line before.
type annotLines struct {
	lower float64 // the block-end edge of the previous line's content and annotations
	prev  bool    // there is a previous line
	annot bool    // its annotations or emphasis marks reach past its block end
}

// annotSpacing returns how far a line (atoms, the line'th of b, at y with
// height h and baseline bl from its top, in the content box at cy in its
// formatting context f) moves down so that its annotations and emphasis
// marks clear the content of the line before, in the block or before it
// in the formatting context, and that line's clear its own, and updates
// rs. At the start of a block they may overlap its padding and the
// margins above, not its border; at the start of a formatting context
// they make room.
func (lc *lctx) annotSpacing(d *ifcData, b *Box, atoms []atom, line int, rs *annotLines, f *floats, y, h, bl, oy, cy float64) float64 {
	top := oy + y
	upper, lower, endAnnot := lc.lineContent(d, b, atoms, line, top, h, bl)
	var dy float64
	if rs.prev {
		dy = math.Max(0, rs.lower-upper)
	} else {
		// the block's first line: the room above it
		dy = math.Max(0, top-upper-annotStart(b, f))
	}
	rs.lower, rs.prev, rs.annot = lower+dy, true, endAnnot
	return dy
}

// annotStart returns the room for the annotations over the first line
// of block b in formatting context f: its padding and, unless a border or
// the start of the formatting context is above it, the margins collapsing
// at its top and the room the block before it leaves below its content
// (layoutBlockChildren), as Chrome's ComputeInitialBlockStartAnnotationSpace
// counts them.
func annotStart(b *Box, f *floats) float64 {
	pad := b.Padding[Top]
	if f == nil || b.Border[Top] != 0 || b.bfcRoot {
		return pad
	}
	return math.Max(pad, pad+f.room.margins+math.Max(0, f.room.prev))
}

// annotEnd sets the room block b (not a formatting context's root, its
// content contentH high) leaves below its content for the annotations of
// the line after it, from what its content leaves (f.endSpace): with
// some, it also has its padding, as Chrome's BlockLayoutAlgorithm counts
// it; with none, or a border below, none.
func (lc *lctx) annotEnd(b *Box, f *floats, contentH float64) {
	if f.endSpace <= 0 || b.Border[Bottom] != 0 {
		f.endSpace = 0
		return
	}
	f.endSpace += b.H - b.Border[Bottom] - b.Border[Top] - b.Padding[Top] - contentH
}

// lineContent returns the block-start and block-end edges of the content
// of a line (the line'th of b, its atoms, at top, h high, its baseline bl
// below the top) and whether annotations or emphasis marks set the
// block-end one, as Chrome's ComputeAnnotationOverflow takes them: the
// em boxes of its text (EmphasisEm), with the emphasis marks beyond them
// and the annotations of its ruby columns. The edges stay inside the line
// box but where marks or annotations reach out of it.
func (lc *lctx) lineContent(d *ifcData, b *Box, atoms []atom, line int, top, h, bl float64) (upper, lower float64, endAnnot bool) {
	// distances from the line's over edge, toward its under edge (the
	// over side is the block end of vertical-lr lines)
	flip := b.Style.WritingMode == VerticalLR
	u := func(y float64) float64 {
		if flip {
			return top + h - y
		}
		return y - top
	}
	over, under := u(top+bl), u(top+bl)
	var hasOver, hasUnder bool
	// ann: the annotation of a ruby column (at colY) the text is the base
	// of, on the side of its emphasis marks, which go beyond it; dy: the
	// offset of the text's container
	text := func(tb *Box, m *fmetrics, fr *Frag, dy float64, ann *Box, colY float64) {
		st := tb.Style
		base := u(fr.rb + dy)
		eo, eu := lc.emAdjust(st, m, fr.Text)
		o, un := base-m.asc+eo, base+m.desc-eu
		if st.Emphasis != "" {
			mh := EmphasisSize(st.FontSize)
			var ao, au float64 // the annotation's em box
			if ann != nil {
				top, bottom := annotationEm(ann)
				t0, t1 := u(colY+ann.y+top), u(colY+ann.y+bottom)
				ao, au = math.Min(t0, t1), math.Max(t0, t1)
			}
			if st.EmphasisUnder {
				if ann != nil {
					un = au
				}
				un += mh
				hasUnder = true
			} else {
				if ann != nil {
					o = ao
				}
				o -= mh
				hasOver = true
			}
		}
		over, under = math.Min(over, o), math.Max(under, un)
	}
	last := -1
	for _, a := range atoms {
		switch a.kind {
		case iText:
			if a.it == last {
				continue
			}
			last = a.it
			it := &d.items[a.it]
			fr := it.box.Frags
			for k := len(fr) - 1; k >= 0 && fr[k].Line == line; k-- {
				text(it.box, it.m, &fr[k], 0, nil, 0)
			}
		case iAtomic:
			ab := d.items[a.it].box
			if ab.kind != kRubyCol {
				// an atomic inline: its margin box's over edge, its height
				// below the line's (Chrome's ComputeEmHeight); with emphasis
				// marks of its own, theirs from its over edge, either way
				// (Chrome's line item has no block size)
				edge := math.Min(u(ab.y-ab.Margin[Top]), u(ab.y+ab.H+ab.Margin[Bottom]))
				o, un := edge, ab.H
				if st := ab.Style; st.Emphasis != "" {
					if mh := EmphasisSize(st.FontSize); st.EmphasisUnder {
						un, hasUnder = edge+mh, true
					} else {
						o, hasOver = edge-mh, true
					}
				}
				over, under = math.Min(over, o), math.Max(under, un)
				continue
			}
			if len(ab.Children) == 0 {
				continue
			}
			base := ab.Children[0]
			base.Walk(func(x *Box) bool {
				if x.kind == kText {
					m := lc.metrics(x.Style)
					var ann *Box
					if x.Style.Emphasis != "" {
						ann = rubyAnnotation(x)
					}
					for k := range x.Frags {
						text(x, m, &x.Frags[k], ab.y+base.y, ann, ab.y)
					}
				}
				return true
			})
			if len(ab.Children) > 1 {
				ann := ab.Children[1]
				t0, t1 := u(ab.y+ann.y), u(ab.y+ann.y+ann.H)
				t0, t1 = math.Min(t0, t1), math.Max(t0, t1)
				over, under = math.Min(over, t0), math.Max(under, t1)
				if t0+t1 < 2*u(top+bl) {
					hasOver = true
				} else {
					hasUnder = true
				}
			}
		}
	}
	// a line with less: its font size, centered
	if fs := b.Style.FontSize; under-over < fs {
		hl := math.Max(0, (h-fs)/2)
		over, under = hl, h-hl
	}
	if over < 0 && !hasOver {
		over = 0
	}
	if under > h && !hasUnder {
		under = h
	}
	if flip {
		return top + h - under, top + h - over, hasOver
	}
	return top + over, top + under, hasUnder
}

// shiftLine moves the fragments and atomic inlines of the line being laid
// out (index line of b's lines, atoms) down by dy.
func shiftLine(d *ifcData, atoms []atom, line int, dy float64) {
	for i := range d.items {
		it := &d.items[i]
		switch it.kind {
		case iText, iOpen, iBreak:
			fr := it.box.Frags
			for k := len(fr) - 1; k >= 0 && fr[k].Line == line; k-- {
				fr[k].ry += dy
				fr[k].rb += dy
			}
		}
	}
	for _, a := range atoms {
		switch a.kind {
		case iAtomic:
			d.items[a.it].box.y += dy
		case iAbs:
			d.items[a.it].box.static.y += dy
		}
	}
}

// emBox returns the ascent and descent of the font's em box: its ascent
// and descent scaled to the font size and rounded, as Chrome places ruby
// annotations against them.
func (m *fmetrics) emBox() (a, d float64) {
	a = m.size
	if m.asc+m.desc > 0 {
		a = math.Round(m.size * m.asc / (m.asc + m.desc))
	}
	return a, math.Round(m.size - a)
}

// rubyBreaks returns whether a line may break before and after ruby column
// col: where the text of its base allows it, at an ideographic character
// (bases of letters break nowhere between them, as in a word).
func rubyBreaks(col *Box) (before, after bool) {
	first, last := rune(-1), rune(-1)
	col.Children[0].Walk(func(x *Box) bool {
		if x.kind == kText {
			for _, r := range x.textString() {
				if unicode.IsSpace(r) {
					continue
				}
				if first < 0 {
					first = r
				}
				last = r
			}
		}
		return true
	})
	ideo := func(r rune) bool {
		return r >= 0 && (unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r))
	}
	return first < 0 || ideo(first), last < 0 || ideo(last)
}
