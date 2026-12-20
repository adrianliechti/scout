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
	if st := ann.Style; st.LineHeight == 0 && st.LineHeightNum == 0 && !st.LineHeightZero && ann.inlineFC && len(ann.Lines) == 1 &&
		st.Height.IsAuto() {
		// a line-height: normal annotation is as tall as its text's
		// content area (Chrome)
		am := lc.metrics(st)
		if extra := am.lh - (am.asc + am.desc); extra > 0 {
			a, _ := am.leading()
			shiftInline(ann, -(a - am.asc))
			ann.Lines[0].ry -= a - am.asc
			ann.Lines[0].rb -= a - am.asc
			ann.baseline -= a - am.asc
			ann.H -= extra
		}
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
	if !ruby.isRuby() || col.rubyOH == ([2]float64{}) {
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

// rubyLines is what laying out the lines of a block container with ruby
// reads of the line before.
type rubyLines struct {
	lower float64 // the bottom of the previous line's content and annotations
	prev  bool    // there is a previous line
	annot bool    // it has annotations
}

// rubySpacing returns how far a line (atoms, at y with baseline bl from
// its top, in the content box at cy in its formatting context f) moves
// down so that its annotations clear the content of the line before, in
// the block or before it in the formatting context, and that line's
// under-annotations clear its own, and updates rs. At the start of a
// block they may overlap its padding and the margins above, not its
// border; at the start of a formatting context they make room.
func (lc *lctx) rubySpacing(d *ifcData, b *Box, atoms []atom, rs *rubyLines, f *floats, y, bl, oy, cy float64) float64 {
	emA, emD := lc.metrics(b.Style).emBox()
	top := oy + y
	upper, lower := top+bl-emA, top+bl+emD
	annot := false
	for _, a := range atoms {
		if a.kind != iAtomic {
			continue
		}
		col := d.items[a.it].box
		if col.kind != kRubyCol || len(col.Children) < 2 {
			continue
		}
		ann := col.Children[1]
		annot = true
		upper, lower = math.Min(upper, col.y+ann.y), math.Max(lower, col.y+ann.y+ann.H)
	}
	var dy float64
	switch {
	case rs.prev:
		if annot || rs.annot {
			dy = math.Max(0, rs.lower-upper)
		}
	case annot:
		// the block's first line: after a line of its formatting context,
		// what is between them; before any, its margin and padding (as
		// Chrome: an empty block's height above doesn't count then)
		avail := b.Padding[Top]
		if b.Border[Top] == 0 {
			if f != nil && f.hasLine {
				avail = cy + y - f.lineLower
			} else {
				avail += math.Max(0, b.Margin[Top])
			}
		}
		dy = math.Max(0, top-upper-avail)
	}
	rs.lower, rs.prev, rs.annot = lower+dy, true, annot
	return dy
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
