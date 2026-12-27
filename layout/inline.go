package layout

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/layout/font"
)

// Inline formatting (CSS 2.1 §9.4.2, §10.8, css-text-3): the inline content
// of a block container is flattened into items (text, inline box start and
// end, atomic inlines, breaks, floats), text into segments between soft
// wrap opportunities; lines are filled greedily, then aligned vertically
// (vertical-align, line-height) and horizontally (text-align).

type itemKind uint8

const (
	iText itemKind = iota
	iOpen
	iClose
	iAtomic
	iBreak
	iFloat
	iAbs
)

type item struct {
	kind   itemKind
	box    *Box
	text   string
	segs   []seg
	m      *fmetrics
	parent int // the enclosing iOpen item, -1 for the container
	// iOpen: the distance of its baseline from the line's. For one in an
	// aligned subtree (valign.go) it is set anew for each line; rel is that
	// from the subtree's baseline and root the subtree's box, -1: none.
	shift, rel float64
	root       int
	sub        int     // iOpen: the subtree's index on the line, if it is its root
	a, d       float64 // line-height box of an inline box
	edge       float64 // iOpen, iClose: the inline box's start or end edges
	breaks     bool    // iText, iAtomic: the text allows a line break before it
	joins      bool    // iText: it goes on with the character before it
	ctx        font.Context
}

// context returns the context of the text from from to to of a text item.
func (it *item) context(from, to int) font.Context {
	c := it.ctx
	if from > 0 {
		c = c.After(it.text[:from])
	}
	return c.Before(it.text[to:], it.ctx)
}

// setContexts gives the text items the context they have in each other:
// text joins across the edges of inline boxes, not across objects.
func (d *ifcData) setContexts() {
	var ctx font.Context
	for i := range d.items {
		switch it := &d.items[i]; it.kind {
		case iText:
			it.ctx = ctx
			ctx = ctx.After(it.text)
		case iOpen, iClose:
		default:
			ctx = ctx.After("\ufffc")
		}
	}
	ctx = 0
	for i := len(d.items) - 1; i >= 0; i-- {
		switch it := &d.items[i]; it.kind {
		case iText:
			it.ctx = it.ctx.Before("", ctx)
			ctx = font.Context(0).Before(it.text, ctx)
			if it.ctx.Joins() || it.box.Style.LetterSpacing != 0 && it.ctx.Cursive() {
				// (the box's text is measured without it)
				it.segs = slices.Clone(it.segs)
				d.measureSegs(it.text, it.segs, it.m, it.box.Style, it.ctx)
			}
		case iOpen, iClose:
		default:
			ctx = 0
		}
	}
}

type atom struct {
	kind        itemKind
	it          int
	ts, twe, te int // text: byte range (start, word end, end)
	ss, swe, se int // the same in the node's data
	w, sw       float64
	fa, fd      float64 // text: its fallback fonts' ascent and descent (seg)
	spaces      int
	hyphen      float64 // text: the width of the hyphen when the line breaks after it
	brk, forced bool
	brkBefore   bool
	any         bool    // a line may break after it where it would overflow (splits)
	tabs        bool    // text: its spaces are tabs, whose width depends on their place (tabs.go)
	kern        float32 // text: the part of w that kerns it with the text before (seg)
	tail        float32 // text: the part of w that kerns it with the space (seg) or element (kernAcross) after
	level       uint8   // bidi embedding level (bidi.go)
}

// unkerned returns the width of a text atom that starts a line: its first
// glyph kerns with nothing.
func (a *atom) unkerned() float64 {
	if a.kern == 0 {
		return a.w
	}
	return snapWidth(a.w - float64(a.kern))
}

// floatMark is what to restore to take a float a line placed back: the
// atom it is, the floats and the line's before it, and their top.
type floatMark struct {
	atom, floats, placed int
	top                  float64
}

type ifcData struct {
	run   font.Run // scratch for measurement and kerning
	segs  []seg    // scratch for processing one text node
	items []item
	atoms []atom
	bidi  bool  // has right-to-left text or direction (bidi.go)
	base  uint8 // the paragraph's base level
	ruby  bool  // has ruby columns (ruby.go)
	// emphasis: has text with emphasis marks (emphasis.go)
	emphasis bool
	hyphens  bool // has text whose words are hyphenated (hyphen.go)
	floats   bool // has floats
	boxes    bool // has floats, atomic inlines or out-of-flow boxes
	line     lineRun
	// scratch for finishLine
	trailing []bool
	texts    []int
	active   []int
}

// lineRun is where layoutInline is with the lines of a block.
type lineRun struct {
	br breaker
	y  float64 // the line's top
	// its height as taken, its left end and width, from l to r, and whether
	// no float narrows it but those in it
	lineH, left, availW, l, r float64
	whole                     bool
	count                     int   // the atoms before the line is broken
	pending                   []int // the float items that go below it
	placed                    []int // the float items a try at it placed
	undo                      []floatMark
}

// Both intrinsic sizing and line layout flatten the same inline content.
// Only the fragments on the boxes survive either pass. Nested formatting
// contexts hold independent scratch buffers until their own last line.
var inlineBuffers = sync.Pool{New: func() any { return new(ifcData) }}

func (d *ifcData) release() {
	if cap(d.items) > 256 || cap(d.atoms) > 512 {
		return
	}
	clear(d.items) // release the boxes, text and font metrics
	*d = ifcData{segs: d.segs, items: d.items[:0], atoms: d.atoms[:0], trailing: d.trailing, texts: d.texts, active: d.active,
		line: lineRun{pending: d.line.pending[:0], placed: d.line.placed[:0], undo: d.line.undo[:0]}}
	inlineBuffers.Put(d)
}

// prepareInline collects the inline content of b, the inline boxes'
// percentage edges resolved against cw (< 0: zero). For layout it also
// resets the inline boxes' fragments and edges; for intrinsic sizes it
// changes no box, as their current layout may be one the cache keeps.
func (lc *lctx) prepareInline(b *Box, cw float64, layout bool) *ifcData {
	d := inlineBuffers.Get().(*ifcData)
	d.emphasis = b.Style.Emphasis != ""
	before := lineStart
	rootM := lc.metrics(b.Style)
	var walk func(p *Box, parent int)
	walk = func(p *Box, parent int) {
		for _, ch := range p.Children {
			ch.container = b
			switch {
			case ch.kind == kText:
				if layout {
					ch.Frags = ch.Frags[:0]
				}
				td := d.prepared(lc, ch, &before)
				if len(td.segs) == 0 {
					continue
				}
				d.items = append(d.items, item{kind: iText, box: ch, text: td.out, segs: td.segs, m: td.m, parent: parent, breaks: td.breaks,
					joins: joinsPrevious(td.out)})
				d.emphasis = d.emphasis || ch.Style.Emphasis != ""
				d.hyphens = d.hyphens || ch.Style.Hyphens != nil && ch.Style.WhiteSpace.wraps()
			case ch.kind == kBreak:
				if layout {
					ch.Frags = ch.Frags[:0]
				}
				d.items = append(d.items, item{kind: iBreak, box: ch, m: lc.metrics(ch.Style), parent: parent})
				before = lineStart
			case ch.kind == kInline:
				if layout {
					ch.Frags = ch.Frags[:0]
					ch.edges(cw)
				}
				start, end := inlineEdges(ch, cw)
				m := lc.metrics(ch.Style)
				d.emphasis = d.emphasis || ch.Style.Emphasis != ""
				open := len(d.items)
				it := item{kind: iOpen, box: ch, m: m, parent: parent, edge: start, root: -1}
				it.a, it.d = m.leading()
				if va := ch.Style.VerticalAlign; va == VATop || va == VABottom {
					it.root = open
				} else {
					pm := rootM
					if parent >= 0 {
						pm = d.items[parent].m
						it.rel, it.root = d.items[parent].rel, d.items[parent].root
					}
					it.rel += vshift(ch.Style, pm, it.a, it.d, m.lh)
				}
				it.shift = it.rel
				d.items = append(d.items, it)
				walk(ch, open)
				d.items = append(d.items, item{kind: iClose, box: ch, m: m, parent: open, edge: end})
			case ch.isOutOfFlow():
				d.boxes = true
				d.items = append(d.items, item{kind: iAbs, box: ch, parent: parent})
			case ch.Style.Float != FloatNone:
				d.floats, d.boxes = true, true
				d.items = append(d.items, item{kind: iFloat, box: ch, parent: parent})
			default:
				before.space, d.boxes = false, true
				d.items = append(d.items, item{kind: iAtomic, box: ch, parent: parent, breaks: before.object(ch)})
				d.ruby = d.ruby || ch.kind == kRubyCol
				// (Chrome sets the emphasis marks of an atomic inline's own
				// style beside its line box: lineContent)
				d.emphasis = d.emphasis || ch.Style.Emphasis != ""
			}
		}
	}
	walk(b, -1)
	d.setContexts()
	n := 0
	for i := range d.items {
		n += max(len(d.items[i].segs), 1)
	}
	d.atoms = slices.Grow(d.atoms, n)
	// Between two items a line breaks where their text allows it and the
	// first or a box between them that the second isn't in wraps; the
	// spaces the first ends with have to be its own to wrap.
	last, wraps := -1, false // the atom of the text or object before
	split := false           // the same for a break of a word that overflows
	set := -1                // the text item before that the next one is set with
	between := func(it *item) {
		if last < 0 {
			return
		}
		a := &d.atoms[last]
		if a.kind == iAtomic && d.items[a.it].box.kind != kRubyCol {
			a.brk = wraps // (a line may always break after one)
			return
		}
		if a.sw > 0 || a.spaces > 0 {
			wraps = d.items[a.it].box.Style.WhiteSpace.wraps()
		}
		a.brk = it.breaks && wraps
		a.any = split && !it.joins
	}
	for i := range d.items {
		it := &d.items[i]
		switch it.kind {
		case iText:
			between(it)
			if set >= 0 {
				if k := d.kernAcross(&d.items[set], it); k != 0 {
					a, end := &d.atoms[last], d.items[set].box.text.end
					k = snapWidth(end+k) - snapWidth(end)
					if a.sw > 0 {
						a.sw = max(0, a.sw+k)
					} else {
						a.w, a.tail = max(0, a.w+k), float32(k)
					}
				}
			}
			set = i
			for _, s := range it.segs {
				d.atoms = append(d.atoms, atom{kind: iText, it: i, ts: s.start, twe: s.wordEnd, te: s.end,
					ss: s.src, swe: s.srcWordEnd, se: s.srcEnd, w: s.w, sw: s.sw, fa: s.fa, fd: s.fd, spaces: s.spaces,
					brk: s.brk, forced: s.forced, kern: s.kern, tail: s.tail, tabs: s.tabs})
			}
			last, wraps, split = len(d.atoms)-1, it.box.Style.WhiteSpace.wraps(), it.box.Style.splits()
			if strings.Contains(it.text, softHyphen) {
				for k := len(d.atoms) - len(it.segs); k < len(d.atoms); k++ {
					d.atoms[k].hyphen = lc.hyphenWidth(it.text[d.atoms[k].ts:d.atoms[k].twe], it.box.Style)
				}
			}
			if d.atoms[last].forced {
				last, set = -1, -1
			}
		case iOpen, iClose:
			if it.edge != 0 || it.box.Style.VerticalAlign != VABaseline || isolates(it.box) {
				set = -1
			}
			if it.kind == iClose && it.box.Parent != nil {
				if ps := it.box.Parent.Style; ps.WhiteSpace.wraps() && !wraps {
					wraps, split = true, ps.splits()
				}
			}
			d.atoms = append(d.atoms, atom{kind: it.kind, it: i, w: it.edge})
		case iAtomic:
			ws := it.box.Style.WhiteSpace
			if it.box.Parent != nil {
				ws = it.box.Parent.Style.WhiteSpace
			}
			between(it)
			last, set = len(d.atoms), -1
			wraps, split = ws.wraps(), false
			brk := wraps && it.box.kind != kRubyCol
			d.atoms = append(d.atoms, atom{kind: iAtomic, it: i, brk: brk, brkBefore: brk})
		case iBreak:
			d.atoms = append(d.atoms, atom{kind: iBreak, it: i, forced: true})
			last, set = -1, -1
		default:
			set = -1
			d.atoms = append(d.atoms, atom{kind: it.kind, it: i})
		}
	}
	lc.setBidiLevels(d, b.Style.RTL)
	return d
}

// isolates reports whether the text of inline box b is set apart from
// that around it: unicode-bidi isolates that of <bdi> and dir.
func isolates(b *Box) bool {
	n := b.Node
	if n == nil {
		return false
	}
	if n.Data == "bdi" {
		return true
	}
	for i := range n.Attr {
		if n.Attr[i].Key == "dir" {
			return true
		}
	}
	return false
}

// vshift returns the baseline offset (down positive) of a box from its
// parent's baseline for its vertical-align; a and d are the box's ascent
// and descent for alignment, lh its line-height.
func vshift(st *Style, pm *fmetrics, a, d, lh float64) float64 {
	cut := func(x float64) float64 { return math.Trunc(x*64) / 64 } // (Chrome's rounding)
	switch st.VerticalAlign {
	case VASub:
		return cut(snap(pm.size)/5) + 1
	case VASuper:
		return -cut(snap(pm.size)/3) - 1
	case VATextTop:
		return a - pm.asc
	case VATextBottom:
		return pm.desc - d
	case VAMiddle:
		return cut((a-d)/2) - snap(pm.xh/2)
	case VALength:
		return -cut(st.VerticalLen.Or(lh, 0))
	}
	return 0
}

// inlineEdges returns the widths of an inline box's start and end edges
// (margin, border and padding), percentages resolved against cw (< 0:
// zero), as edges sets them.
func inlineEdges(b *Box, cw float64) (start, end float64) {
	st := b.Style
	pb := math.Max(0, cw)
	l, r := Left, Right
	if st.RTL {
		l, r = r, l
	}
	if !b.noStart {
		start = st.Margin[l].Or(pb, 0) + st.Border[l] + math.Max(0, st.Padding[l].Or(pb, 0))
	}
	if !b.noEnd {
		end = st.Margin[r].Or(pb, 0) + st.Border[r] + math.Max(0, st.Padding[r].Or(pb, 0))
	}
	return start, end
}

// layoutInline lays out the inline content of b, whose content box is cw
// wide with its origin at (cx, cy) in BFC coordinates. It returns the
// content height.
func (lc *lctx) layoutInline(b *Box, cw, cbH float64, f *floats, cx, cy float64) float64 {
	d := lc.prepareInline(b, cw, true)
	defer d.release()
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	// atomic inlines first: their sizes
	for i := range d.atoms {
		a := &d.atoms[i]
		if a.kind == iAtomic {
			ab := d.items[a.it].box
			lc.layout(ab, cons{cbW: cw, cbH: lc.childCbH(b, ab, cbH), w: -1, h: -1, shrink: true, availW: cw}, nil, 0, 0)
			if ab.kind == kRubyCol {
				lc.rubyOverhang(d, a.it, ab)
			}
			a.w = ab.W + ab.mH()
		}
	}
	b.Lines = b.Lines[:0]
	if f != nil && lc.t.annot {
		f.endSpace = annotStart(b, f) // (no lines)
	}
	st := b.Style
	rootM := lc.metrics(st)
	rootA, rootD := rootM.leading()
	textIndent := st.TextIndent.Or(cw, 0)
	broken := false // the line follows a forced break
	var stack []int // open items at the line start
	var rs annotLines
	atoms := d.atoms
	firstLine := true
	wraps := st.WhiteSpace.wraps()
	b.hasBaseline, b.hasFirstBL = false, false
	ln := &d.line
	br := &ln.br
	br.lc, br.d = lc, d
	if st.TextWrap != TextWrapAuto {
		br.choose = func() {
			br.chosen = lc.chooseLines(d, st, textIndent, func(line int) (left, right float64) {
				y := cy + float64(line)*rootM.lh
				l, r := f.avail(y, y+rootM.lh, cx, cx+cw)
				return l - cx, r - cx
			})
			ln.count = len(d.atoms)
		}
	}
	if d.floats {
		br.float = func(j int, x, trail float64, content bool) {
			it := d.atoms[j].it
			if slices.Contains(ln.placed, it) {
				return // an earlier try at this line placed it
			}
			fb := d.items[it].box
			lc.layout(fb, cons{cbW: cw, cbH: lc.childCbH(b, fb, cbH), w: -1, h: -1, shrink: true, availW: cw}, nil, 0, 0)
			// It goes below the line when there is no room left, or
			// it has to clear or stay below floats that end or start
			// further down.
			fits := x-trail+fb.W+fb.mH() <= ln.availW+lineFit && len(ln.pending) == 0 && f.top <= cy+ln.y
			if fits && fb.Style.Clear != ClearNone {
				cl, ok := f.clearY(fb.Style.Clear)
				fits = !ok || cl <= cy+ln.y
			}
			if !fits && content {
				ln.pending = append(ln.pending, it)
				return
			}
			ln.undo = append(ln.undo, floatMark{j, len(f.list), len(ln.placed), f.top})
			lc.placeFloat(fb, cw, lc.childCbH(b, fb, cbH), f, cx, cy+ln.y, ox, oy, cx, cy)
			ln.placed = append(ln.placed, it)
			ln.l, ln.r = f.avail(cy+ln.y, cy+ln.y+ln.lineH, cx, cx+cw)
			ln.left, ln.availW = ln.l-cx, ln.r-ln.l
			br.w, br.keep = ln.availW, ln.l > cx || ln.r < cx+cw
			ln.whole = ln.whole && (content || ln.l <= cx && ln.r >= cx+cw)
		}
	}
	for start := 0; start < len(atoms); {
		ln.lineH = rootM.lh
		var end int
		br.saved = nil
		ln.count = len(atoms)
		var ext lineExtent
		indent := 0.0
		if (firstLine || broken && st.IndentEachLine) != st.IndentHanging {
			indent = textIndent
		}
		for {
			ln.l, ln.r = f.avail(cy+ln.y, cy+ln.y+ln.lineH, cx, cx+cw)
			ln.left, ln.availW = ln.l-cx, ln.r-ln.l
			ln.whole = ln.l <= cx && ln.r >= cx+cw // no float narrows the line, but those in it
			br.w, br.keep = ln.availW, !ln.whole
			end = br.next(start, indent)
			atoms = d.atoms
			// a float in the word that goes to the next line goes there
			// too, not one right at the break
			next := end
			for next < len(atoms) && (atoms[next].kind == iFloat || atoms[next].kind == iAbs) {
				next++
			}
			for i, m := range ln.undo {
				if m.atom >= next {
					f.list, f.top, ln.placed, ln.undo = f.list[:m.floats], m.top, ln.placed[:m.placed], ln.undo[:i]
					ln.l, ln.r = f.avail(cy+ln.y, cy+ln.y+ln.lineH, cx, cx+cw)
					ln.left, ln.availW = ln.l-cx, ln.r-ln.l
					break
				}
			}
			// A line box that floats narrow too much for its content moves
			// down to the next float bottom, until it fits or no float
			// narrows it (CSS 2 §9.5; Chrome tries the next layout
			// opportunity when the line overflows one floats shortened and
			// the container wraps lines). A float the try placed stays.
			if !wraps || ln.whole || !lineHasContent(d, atoms[start:end]) || !lineOverflows(atoms[start:end], indent, ln.availW) {
				ext = lc.lineExtent(d, b, atoms[start:end], stack, firstLine, rootA, rootD)
				if f == nil || len(f.list) == 0 || ext.h <= ln.lineH {
					break
				}
				// a line taller than it was taken to be may reach a float
				// that narrows it more
				if l1, r1 := f.avail(cy+ln.y, cy+ln.y+ext.h, cx, cx+cw); l1 <= ln.l && r1 >= ln.r {
					break
				}
				ln.lineH = ext.h
			} else {
				nb, ok := f.nextBottom(cy + ln.y)
				if !ok {
					ext = lc.lineExtent(d, b, atoms[start:end], stack, firstLine, rootA, rootD)
					break
				}
				ln.y = nb - cy
			}
			ln.pending = ln.pending[:0]
			if br.saved != nil {
				d.atoms, atoms, br.saved = br.saved, br.saved, nil
			}
		}
		ln.undo = ln.undo[:0]
		last := end >= len(atoms)
		forcedEnd := atoms[end-1].forced
		h := ext.h
		bl := lc.finishLine(d, b, atoms[start:end], &stack, ln.left, ln.y, ln.availW, last || forcedEnd, indent, ext, ox, oy)
		if h > 0 || lineHasContent(d, atoms[start:end]) {
			if (d.ruby || d.emphasis) && !rubyPart(b) {
				// annotations and emphasis marks push the line down (ruby.go)
				if dy := lc.annotSpacing(d, b, atoms[start:end], len(b.Lines), &rs, f, ln.y, h, bl, oy, cy); dy > 0 {
					shiftLine(d, atoms[start:end], len(b.Lines), dy)
					ln.y += dy
				}
			}
			if f != nil {
				f.lines++
				switch {
				case (d.ruby || d.emphasis) && !rubyPart(b):
					f.endSpace = oy + ln.y + h - rs.lower
				case last && lc.t.annot:
					// the room the block's last line leaves under its
					// content, for the annotations of the line after it
					// (ruby.go)
					_, lower, _ := lc.lineContent(d, b, atoms[start:end], len(b.Lines), oy+ln.y, h, bl)
					f.endSpace = oy + ln.y + h - lower
				}
			}
			b.Lines = append(b.Lines, Line{})
			at := &b.Lines[len(b.Lines)-1]
			at.rx, at.ry, at.W, at.H = ox+ln.left, oy+ln.y, ln.availW, h
			at.rb = oy + ln.y + bl
			at.shift, at.over = lc.lineShift, lc.lineOver
			if !b.hasFirstBL {
				b.firstBL, b.hasFirstBL = oy+ln.y+bl, true
			}
			b.baseline, b.hasBaseline = oy+ln.y+bl, true
			firstLine = false
			broken = forcedEnd
		}
		ln.y += h
		if la := atoms[end-1]; la.kind == iBreak {
			if cl := d.items[la.it].box.Style.Clear; cl != ClearNone {
				if fy, ok := f.clearY(cl); ok && cy+ln.y < fy {
					ln.y = fy - cy
				}
			}
		}
		// floats after the break are the next line's; it finds those placed
		// already
		lastIt := atoms[end-1].it
		ln.placed = slices.DeleteFunc(ln.placed, func(it int) bool { return it <= lastIt })
		for _, fi := range ln.pending {
			if fi > lastIt {
				continue
			}
			lc.placeFloat(d.items[fi].box, cw, lc.childCbH(b, d.items[fi].box, cbH), f, cx, cy+ln.y, ox, oy, cx, cy)
		}
		ln.pending = ln.pending[:0]
		start = end
		if len(br.chosen) > 0 {
			// (others may have split words)
			for i := range br.chosen {
				br.chosen[i].start += len(atoms) - ln.count
				br.chosen[i].end += len(atoms) - ln.count
			}
			for len(br.chosen) > 0 && br.chosen[0].start < start {
				br.chosen = br.chosen[1:]
			}
		}
	}
	if ov := rs.lower - (oy + ln.y); rs.annot && ov > 0 {
		// the last line's annotations below it: past the block's padding
		ln.y += math.Max(0, ov-b.Padding[Bottom])
	}
	if b.bfcRoot && !d.boxes && keepsLines(b) {
		lc.lines, lc.linesOf = textLines{kept: true, w: cw, h: ln.y, ox: ox, oy: oy}, b
	}
	return ln.y
}

// textLines are the lines of a box that establishes a block formatting
// context and has nothing but text in them: the width they are broken for,
// their height, and where they start in the box. Unlike lines with boxes,
// whose heights may be percentages, they don't depend on the height of the
// box. A flex or grid item that stretches is thus measured and then given
// its height, a table cell that of its row, with the same lines.
type textLines struct {
	kept         bool
	w, h, ox, oy float64
}

// keepsLines reports whether nothing moves b's lines once they are laid out,
// for the height that b has or other content.
func keepsLines(b *Box) bool {
	st := b.Style
	return b.Marker == nil && st.LineClamp == 0 && st.TextBoxTrim == 0 && st.AlignContent == AlignNormal && !isButton(b)
}

// sameLines reports whether the lines of b are those it has from its current
// layout, for a content box cw wide, and returns their height.
func (lc *lctx) sameLines(b *Box, cw float64) (float64, bool) {
	if b.cur == nil || !b.cur.text.kept || b.cellD != 0 || noCache || lc.t.vertical || lc.t.annot || !keepsLines(b) {
		return 0, false
	}
	t := b.cur.text
	if t.w != cw || t.ox != b.Border[Left]+b.Padding[Left] || t.oy != b.Border[Top]+b.Padding[Top] {
		return 0, false
	}
	if n := len(b.Lines); n > 0 {
		b.firstBL, b.hasFirstBL = b.Lines[0].rb, true
		b.baseline, b.hasBaseline = b.Lines[n-1].rb, true
	}
	lc.lines, lc.linesOf = t, b
	return t.h, true
}

// breaker finds where the lines of a paragraph end.
type breaker struct {
	lc *lctx
	d  *ifcData
	w  float64 // the line's width
	// choose is called after the floats before the content, if there is
	// anything to choose. chosen are lines that end elsewhere than where they are full
	// (linebreaks.go)
	choose func()
	chosen []lineSpan
	// keep: a later try at the line may need the words it splits whole;
	// saved are the atoms before it split one, if it did.
	keep  bool
	saved []atom
	// float places the float atom j on the line, at x of it, trail being the
	// collapsible spaces before it, or keeps it for the next one.
	float func(j int, x, trail float64, content bool)
}

// save keeps the atoms before one of them is split.
func (br *breaker) save() {
	if br.keep && br.saved == nil {
		br.saved = slices.Clone(br.d.atoms)
	}
}

// limits returns the atoms, the one after the last the line from atom start
// may have, and the line's width.
func (br *breaker) limits(start int) ([]atom, int, float64) {
	if len(br.chosen) > 0 && br.chosen[0].start == start {
		return br.d.atoms, br.chosen[0].end, math.Inf(1)
	}
	return br.d.atoms, len(br.d.atoms), br.w
}

// next returns the end of the line that starts with atom start, at x of it:
// the atom after its last one. It may split an atom.
func (br *breaker) next(start int, x float64) int {
	lc, d := br.lc, br.d
	atoms, end, w := br.limits(start)
	origin := x
	lastBrk, brkX := -1, 0.0 // where the line may break, that atom's place
	lastAny := -1            // the same, for a word that overflows
	content := false
	trail := 0.0 // the collapsible spaces x ends with
	for j := start; j < end; j++ {
		a := &atoms[j]
		switch a.kind {
		case iFloat:
			br.float(j, x, trail, content)
			_, _, w = br.limits(start)
			continue
		case iAbs:
			continue // its static position: finishLine
		}
		if br.choose != nil {
			br.choose()
			br.choose = nil
			atoms, end, w = br.limits(start)
			a = &atoms[j]
		}
		if a.kind == iBreak {
			end = j + 1
			break
		}
		if a.brkBefore && j > start && atoms[j-1].kind != iOpen && content {
			lastBrk = j - 1
		}
		if !content && a.kern != 0 {
			a.w, a.kern = a.unkerned(), 0 // (Chrome shapes a line's text anew)
		}
		if a.tabs {
			a.place(d, x)
		}
		need := a.w
		if a.kind == iText && d.items[a.it].box.Style.WhiteSpace == WhiteSpaceBreakSpaces {
			need += a.sw // (a space does not hang: the line has to hold it)
		}
		if d.hyphens && x+need > w+lineFit && (content || a.kind == iText) {
			// break a word where its hyphen fits
			word := max(start, lastBrk+1)
			if k, h := lc.hyphenate(d, word, j, x, w, word == start); k >= 0 {
				br.save()
				lc.cut(d, k, h)
				atoms = d.atoms
				end = k + 1
				content = true
				break
			}
		}
		if need > a.w && lastBrk < start && a.twe > a.ts && x+need > w+lineFit &&
			(x+a.w <= w+lineFit || !content && grapheme.Next(d.items[a.it].text[a.ts:a.twe]) == a.twe-a.ts) &&
			(lc.canSplit(d, a) || d.items[a.it].box.Style.Hyphens != nil) {
			// a word that fits, its spaces don't: they go to the next line
			br.save()
			lc.cut(d, j, wordCut{at: a.twe, w: a.w})
			atoms = d.atoms
			end = j + 1
			content = true
			break
		}
		overflow := x+need > w+lineFit
		// Segment advances are differences of rounded positions in
		// the full text run. When a line starts partway through the
		// run this can lose a layout unit. Only a close fit needs
		// measuring from the actual start of the line.
		if a.kind == iText && lastBrk >= start && need == a.w && a.w > 0 &&
			x+need > w && x+need <= w+lineFit+1.0/64 {
			if first := &atoms[start]; first.it == a.it && first.ts > 0 && first.ts < a.twe {
				it := &d.items[a.it]
				overflow = origin+lc.measureText(it.text[first.ts:a.twe], it.box.Style) > w+lineFit
			}
		}
		if overflow && content &&
			(need > 0 || a.kind == iAtomic || a.kind == iText && a.twe > a.ts) { // (nothing visible also leaves a full line)
			if lastBrk >= start {
				if p := &atoms[lastBrk]; p.hyphen > 0 && brkX+p.w+p.hyphen > w+lineFit && lc.canSplit(d, p) {
					// no room for the hyphen: break the word before it
					br.save()
					lc.splitAtom(d, lastBrk, min(w+lineFit-brkX, p.w-0.01), false)
					atoms = d.atoms
				}
				end = lastBrk + 1
				break
			}
			if a.kind == iText && x+a.w > w+lineFit && lc.canSplit(d, a) {
				br.save()
				if lc.splitAtom(d, j, w+lineFit-x, lastAny >= start) {
					atoms = d.atoms
					end = j + 1
					x += atoms[j].w
					break
				}
			}
			if lastAny >= start {
				end = lastAny + 1
				break
			}
		} else if a.w > w+lineFit && x == 0 && a.kind == iText && lc.canSplit(d, a) && !content {
			br.save()
			if lc.splitAtom(d, j, w+lineFit-x, false) {
				atoms = d.atoms
				end = j + 1
				x += atoms[j].w
				content = true
				break
			}
		}
		if d.hyphens && lastBrk < start && x+a.w > w+lineFit && a.kind == iText {
			// the line overflows: as little as the word allows
			if h, ok := lc.firstHyphen(d, j); ok {
				br.save()
				lc.cut(d, j, h)
				atoms = d.atoms
				end = j + 1
				content = true
				break
			}
		}
		x += a.w + a.sw
		if a.w+a.sw > 0 {
			trail = 0
			if a.kind == iText && d.items[a.it].box.Style.WhiteSpace.collapsesSpaces() {
				trail = a.sw
			}
		}
		if a.kind == iText || a.kind == iAtomic || a.w > 0 {
			content = true
		}
		if a.kind == iText && a.sw > 0 && d.items[a.it].box.Style.WhiteSpace != WhiteSpaceNormal && d.items[a.it].box.Style.WhiteSpace != WhiteSpaceNowrap {
			content = true // preserved spaces
		}
		if a.brk && (lastBrk < start || a.hyphen == 0 || x-a.sw+a.hyphen <= w+lineFit) {
			lastBrk, brkX = j, x-a.sw-a.w
		}
		if a.any {
			lastAny = j
		}
		if a.forced {
			end = j + 1
			break
		}
	}
	// keep the end edges of boxes closing at the break on this line
	for end < len(atoms) && atoms[end].kind == iClose {
		end++
	}
	if end <= start {
		end = start + 1
	}
	return end
}

// lineFit is how much wider than a line its contents may be: a layout
// unit, as in Chrome (and an error of rounding).
const lineFit = 1.0/64 + 0.001

// lineOverflows reports whether atoms laid on a line from x go past w, by
// the test the line breaker applies to each atom (the spaces after an atom
// that overflows hang).
func lineOverflows(atoms []atom, x, w float64) bool {
	for _, a := range atoms {
		if a.kind == iFloat || a.kind == iAbs {
			continue
		}
		if a.w > 0 && x+a.w > w+lineFit {
			return true
		}
		x += a.w + a.sw
	}
	return false
}

// hasText tests a text atom for text other than collapsible spaces.
func (a atom) hasText(d *ifcData) bool {
	return a.twe > a.ts || a.w > 0 || a.forced ||
		a.te > a.ts && !d.items[a.it].box.Style.WhiteSpace.collapsesSpaces()
}

func lineHasContent(d *ifcData, atoms []atom) bool {
	for _, a := range atoms {
		switch a.kind {
		case iText:
			if a.hasText(d) {
				return true // a line ending in a preserved newline has a height
			}
		case iAtomic, iBreak:
			return true
		case iOpen, iClose:
			if a.w > 0 {
				return true
			}
		}
	}
	return false
}

func (lc *lctx) canSplit(d *ifcData, a *atom) bool {
	return a.twe > a.ts && d.items[a.it].box.Style.splits()
}

// splits reports whether a line breaks inside a word that overflows it.
func (s *Style) splits() bool {
	return (s.OverflowWrap != OverflowWrapNormal || s.WordBreak == WordBreakBreakWord) && s.WhiteSpace.wraps()
}

// splitsMin is splits for the words of a min-content width.
func (s *Style) splitsMin() bool {
	return (s.OverflowWrap == OverflowWrapAnywhere || s.WordBreak == WordBreakBreakWord) && s.WhiteSpace.wraps()
}

// joinsPrevious reports whether s starts with a character that goes on
// with the one before it, a combining mark.
func joinsPrevious(s string) bool {
	c, _ := utf8.DecodeRuneInString(s)
	return c >= 0x300 && (unicode.Is(unicode.M, c) || font.JoinsPrevious(c))
}

// splitAtom splits the text atom j so that its first part fits in w (at
// least one character), for overflow-wrap: break-word/anywhere. Like
// Chrome, it splits a ligature where its first part needs to, shaping
// each side alone.
//
// With fit it reports false when not even its first character fits.
func (lc *lctx) splitAtom(d *ifcData, j int, w float64, fit bool) bool {
	a := d.atoms[j]
	it := &d.items[a.it]
	st := it.box.Style
	text := it.text[:a.twe]
	run := st.NewRun(it.m.f, it.m.size)
	run.SetContext(it.context(a.ts, a.twe), text[a.ts:])
	vert := uprightText(st)
	x := 0.0
	cut := -1
	reshaped := false
	kern := 0.0 // of the rest with the first part
	for p := a.ts; p < a.twe; {
		before := run
		n, cw := graphemeIn(&run, st, vert, text[p:])
		if x+cw > w {
			switch q, qw := innerFit(before, text[p:p+n], w-x); {
			case q > 0:
				cut, x, reshaped = p+q, x+qw, true
			case p > a.ts:
				c, _ := utf8.DecodeRuneInString(text[p:])
				cut, kern = p, before.KernOf(c)
			}
			if cut >= 0 {
				break
			}
			if fit {
				return false
			}
			// (the line's first cluster stays whole)
		}
		x += cw
		p += n
	}
	if cut < 0 {
		return false
	}
	lc.cut(d, j, wordCut{at: cut, w: x, kern: kern, reshaped: reshaped})
	return true
}

// wordCut is a place to split a text atom at.
type wordCut struct {
	at       int     // the byte offset in the item's text
	w        float64 // the width before it
	kern     float64 // that the text after it kerns with the one before
	reshaped bool    // it splits a ligature: each side is shaped alone
	hyphen   float64 // the width of the hyphen shown there
}

// cut splits the text atom j in two, the first ending a line.
func (lc *lctx) cut(d *ifcData, j int, c wordCut) {
	a := d.atoms[j]
	first, rest := a, a
	first.twe, first.te = c.at, c.at
	first.swe, first.se = a.ss+(c.at-a.ts), a.ss+(c.at-a.ts)
	first.w, first.sw, first.spaces, first.tail = snapWidth(c.w), 0, 0, 0
	first.brk, first.forced, first.hyphen = true, false, c.hyphen
	rest.ts, rest.ss = c.at, a.ss+(c.at-a.ts)
	rest.w, rest.kern = math.Max(0, a.w-c.w-c.kern), 0 // (finishLine rounds it)
	if c.reshaped {
		it := &d.items[a.it]
		rest.w = lc.measureTo(it.text[c.at:a.twe], it.box.Style, a.twe-c.at, it.context(c.at, a.twe))
	}
	d.atoms = append(d.atoms[:j+1], d.atoms[j:]...)
	d.atoms[j] = first
	d.atoms[j+1] = rest
}

// innerFit returns the longest proper prefix of a ligature's text (its
// characters shaped alone, after the text run measured) that fits in w,
// and its width (0, 0 if none does). It ends at a grapheme cluster
// boundary: an emoji sequence is never split.
func innerFit(run font.Run, lig string, w float64) (int, float64) {
	best, bw := 0, 0.0
	q := grapheme.Next(lig)
	for q < len(lig) {
		r := run
		x := 0.0
		for p := 0; p < q; {
			n, cw := r.Cluster(lig[p:q])
			x += cw
			p += n
		}
		if x > w {
			break
		}
		best, bw = q, x
		q += grapheme.Next(lig[q:])
	}
	return best, bw
}

// endLine takes the kerning with what follows off the last text of a line:
// with text on the next line always, with spaces after it where they are
// gone before the text is set (at the end of a block, before a forced
// break) or hang and the end of the line counts for its place.
func (lc *lctx) endLine(d *ifcData, st *Style, atoms []atom, last bool) {
	spaces := false // after a
	for i := len(atoms) - 1; i >= 0; i-- {
		a := &atoms[i]
		switch a.kind {
		case iText:
			ws := d.items[a.it].box.Style.WhiteSpace
			gone := last && ws.collapsesSpaces()
			switch {
			case a.twe == a.ts:
				spaces = spaces || a.sw > 0
				continue
			case a.tail == 0:
				return
			case spaces:
				if !gone {
					return
				}
			case a.sw > 0:
				if !gone && (last || !st.alignsEnds() || ws == WhiteSpaceBreakSpaces || ws == WhiteSpacePre) {
					return
				}
			}
			a.w, a.tail = snap(a.w-float64(a.tail)), 0
			return
		case iOpen, iClose, iFloat, iAbs, iBreak:
		default:
			return
		}
	}
}

// finishLine aligns the atoms of a line and creates their fragments. It
// returns the line's baseline from its top.
func (lc *lctx) finishLine(d *ifcData, b *Box, atoms []atom, stack *[]int, left, y, availW float64,
	last bool, indent float64, ext lineExtent, ox, oy float64) float64 {
	st := b.Style
	h, baseline, content, atomicShift := ext.h, ext.baseline, ext.content, ext.shift
	central := st.CentralBaseline()
	mirror := st.WritingMode == VerticalLR // (mirrorLine turns the line)
	lc.endLine(d, st, atoms, last)
	active := append(d.active[:0], *stack...)
	for _, a := range atoms {
		if a.kind == iOpen {
			active = append(active, a.it)
		}
	}
	d.active = active
	// horizontal alignment
	used := 0.0
	spaces := 0
	for i := range atoms {
		if atoms[i].kind == iText {
			atoms[i].w = snapWidth(atoms[i].w) // (the rest of a split word)
			break
		}
	}
	for _, a := range atoms {
		used += a.w + a.sw
		if a.kind == iText {
			spaces += a.spaces
		}
	}
	hyphen := -1
	if !last {
		if hyphen = hyphenated(atoms); hyphen >= 0 {
			used += atoms[hyphen].hyphen
		}
	}
	// the spaces ending the line, from the last content atom on: collapsible
	// ones are removed, those of pre-wrap hang where the line wraps (else as
	// far as they overflow it), and those of pre and break-spaces are content
	removed, hang := 0.0, 0.0
	d.trailing = slices.Grow(d.trailing[:0], len(atoms))[:len(atoms)]
	trailing := d.trailing
	clear(trailing)
trailing:
	for i := len(atoms) - 1; i >= 0; i-- {
		a := atoms[i]
		switch a.kind {
		case iText:
			trailing[i] = true
			switch d.items[a.it].box.Style.WhiteSpace {
			case WhiteSpaceBreakSpaces, WhiteSpacePre:
			case WhiteSpacePreWrap:
				hang += a.sw
			default:
				removed += a.sw
			}
			spaces -= a.spaces // (justification leaves them as they are)
			if a.twe > a.ts && !isTag(d.items[a.it].box.Parent.Node, "wbr") {
				break trailing
			}
		case iClose, iFloat, iAbs, iOpen, iBreak:
		default:
			break trailing
		}
	}
	used += indent - removed
	if last {
		hang = min(hang, max(0, used-availW))
	}
	used -= hang
	free := availW - used
	align := st.align(last)
	shift := alignShift(st, align, free)
	gap := 0.0
	if align == TextAlignJustify && spaces > 0 && free > 0 {
		gap, shift = free/float64(spaces), 0
	}
	lc.lineShift, lc.lineOver = shift, free < -1.0/64
	if st.RTL && gap == 0 {
		lc.lineShift -= free
	}
	x := left + shift
	if !st.RTL {
		x += indent
	}
	if st.RTL {
		x -= hang // (they hang at the left)
	}
	startX := x
	lineIdx := len(b.Lines)
	by := oy + y + baseline // baseline, relative to the container's border box
	// fragments
	var opens map[int]float64
	if len(active) > 0 {
		opens = map[int]float64{}
	}
	for _, oi := range *stack {
		opens[oi] = ox + x
	}
	// On a line without content (only empty inline boxes: a phantom line
	// box), inline boxes have no height: their fragments sit at the line
	// top, as in Chrome.
	phantom := func(ib *Box) {
		if !content && len(ib.Frags) > 0 {
			f := &ib.Frags[len(ib.Frags)-1]
			f.ry, f.rb, f.H = oy+y, oy+y, 0
		}
	}
	// the atoms in visual order (bidi.go): runs of right-to-left text
	// reversed; an inline box's edges take the level of the content next
	// to them, spaces ending the line the paragraph's (rule L1)
	var order []int
	if d.bidi {
		lv := d.lineLevels(atoms, trailing)
		order = visualOrder(lv)
		d.placeEdges(atoms, order, lv)
	}
	cur := d.texts[:0] // the atoms of the text run being placed, in visual order
	var curStartX float64
	flushText := func(endX float64) {
		if len(cur) == 0 {
			return
		}
		lo, hi := cur[0], cur[len(cur)-1]
		if lo > hi {
			lo, hi = hi, lo
		}
		first, last := &atoms[lo], &atoms[hi]
		it := &d.items[first.it]
		m := it.m
		ps := 0.0
		if it.parent >= 0 {
			ps = d.items[it.parent].shift
		}
		fr := Frag{Line: lineIdx, Text: it.text[first.ts:last.te], Start: first.ss, End: last.se, WordGap: gap,
			RTL: first.level&1 == 1, Context: it.context(first.ts, last.te)}
		fr.rx, fr.ry = curStartX, by+ps-m.asc
		fr.W, fr.H = endX-curStartX, m.asc+m.desc
		if lo <= hyphen && hyphen <= hi {
			fr.Hyphen = atoms[hyphen].hyphen
			if fr.W -= fr.Hyphen; fr.RTL {
				fr.rx += fr.Hyphen
			}
		}
		fr.rb = by + ps
		it.box.Frags = append(it.box.Frags, fr)
		cur = cur[:0]
	}
	// on a line with right-to-left text an inline box takes the extent of
	// what is in it, wherever its edges come
	var extent map[int][2]float64
	extend := func(item int, x0, x1 float64) {
		for ; item >= 0; item = d.items[item].parent {
			e, ok := extent[item]
			if !ok {
				e = [2]float64{x0, x1}
			}
			extent[item] = [2]float64{min(e[0], x0), max(e[1], x1)}
		}
	}
	// (an edge is in the boxes around its own with its margin)
	extendEdge := func(item int, x0, x1, m0, m1 float64) {
		if e, ok := extent[item]; ok {
			extent[item] = [2]float64{min(e[0], x0), max(e[1], x1)}
		} else {
			extent[item] = [2]float64{x0, x1}
		}
		if m0 > m1 {
			m0, m1 = x0, x1
		}
		extend(d.items[item].parent, m0, m1)
	}
	if d.bidi {
		extent = map[int][2]float64{}
	}
	for i := range atoms {
		if d.bidi {
			i = order[i]
		}
		a := &atoms[i]
		cx := ox + x
		switch a.kind {
		case iText:
			if len(cur) > 0 {
				// one run: the same text, level and direction, in order
				p := cur[len(cur)-1]
				pa := &atoms[p]
				rtl := a.level&1 == 1
				if pa.it != a.it || pa.level != a.level || pa.tabs != a.tabs || !rtl && i != p+1 || rtl && i != p-1 {
					flushText(cx)
				}
			}
			if len(cur) == 0 {
				curStartX = cx
			}
			cur = append(cur, i)
			w := a.w + a.sw
			switch {
			case !trailing[i]:
				w += gap * float64(a.spaces)
			case d.items[a.it].box.Style.WhiteSpace.collapsesSpaces():
				w = a.w // (removed)
			}
			if i == hyphen {
				w += a.hyphen
			}
			if d.bidi {
				extend(d.items[a.it].parent, cx, cx+w)
			}
			x += w
			continue
		case iOpen:
			flushText(cx)
			it := &d.items[a.it]
			if d.bidi {
				x0, x1 := cx, cx+a.w
				switch m := it.box.Margin; {
				case it.box.noStart:
				case it.box.Style.RTL:
					x1 -= m[Right]
				default:
					x0 += m[Left]
				}
				extendEdge(a.it, x0, x1, cx, cx+a.w)
				x += a.w
				continue
			}
			mL := 0.0
			if !it.box.noStart {
				mL = it.box.Margin[Left]
			}
			opens[a.it] = cx + mL
			x += a.w
		case iClose:
			flushText(cx)
			oi := d.items[a.it].parent
			it := &d.items[oi]
			ib := it.box
			if d.bidi {
				x0, x1 := cx, cx+a.w
				switch {
				case ib.noEnd:
				case ib.Style.RTL:
					x0 += ib.Margin[Left]
				default:
					x1 -= ib.Margin[Right]
				}
				extendEdge(oi, x0, x1, cx, cx+a.w)
				x += a.w
				continue
			}
			endX := cx
			if !ib.noEnd {
				endX += ib.Border[Right] + ib.Padding[Right]
			}
			lc.inlineFrag(ib, it, opens[oi], endX, by, lineIdx, !ib.noStart && openedHere(atoms, oi), !ib.noEnd)
			phantom(ib)
			delete(opens, oi)
			x += a.w
		case iAtomic:
			flushText(cx)
			it := &d.items[a.it]
			ab := it.box
			over, under := lineMargins(ab, mirror)
			if s, ok := atomicShift[a.it]; ok {
				ab.y = by + s - atomicAscent(ab, central, mirror) + over
			} else if ab.Style.VerticalAlign == VABottom {
				ab.y = oy + y + h - ab.H - under
			} else {
				ab.y = oy + y + over
			}
			ab.x = cx + ab.Margin[Left]
			if d.bidi {
				extend(it.parent, cx, cx+a.w)
			}
			x += a.w
		case iAbs:
			// the static position: where an inline-level box would be on
			// the aligned line; a block-level one starts the line, or the
			// next one after content
			flushText(cx)
			ab := d.items[a.it].box
			switch {
			case ab.Style.Display.IsInlineLevel():
				ab.static = staticPos{x: cx, y: oy + y, set: true}
				if b.Style.RTL {
					ab.static.fx = 1 // (it ends there)
				}
			case lineHasContent(d, atoms[:i]):
				ab.static = staticPos{x: ox, y: oy + y + h, set: true}
				if b.Style.RTL {
					ab.static.w, ab.static.fx = b.W-b.bpH(), 1
				}
			default:
				ab.static = staticPos{x: ox + left, y: oy + y, set: true}
				if b.Style.RTL {
					ab.static.w, ab.static.fx = availW, 1
				}
			}
		case iBreak:
			flushText(cx)
			it := &d.items[a.it]
			m := it.m
			ps := 0.0
			if it.parent >= 0 {
				ps = d.items[it.parent].shift
			}
			fr := Frag{Line: lineIdx}
			fr.rx, fr.ry, fr.W, fr.H = cx, by+ps-m.asc, 0, m.asc+m.desc
			fr.rb = by + ps
			if ext.emptyBreak {
				fr.ry, fr.H = fr.rb, 0
			}
			it.box.Frags = append(it.box.Frags, fr)
		default:
			flushText(cx)
		}
	}
	flushText(ox + x)
	d.texts = cur
	// boxes continuing on the next line
	lineEnd := ox + x
	next := (*stack)[:0]
	if d.bidi {
		for _, oi := range active {
			it := &d.items[oi]
			closed := slices.ContainsFunc(atoms, func(a atom) bool { return a.kind == iClose && d.items[a.it].parent == oi })
			if e, ok := extent[oi]; ok {
				lc.inlineFrag(it.box, it, e[0], e[1], by, lineIdx, !it.box.noStart && openedHere(atoms, oi), !it.box.noEnd && closed)
				phantom(it.box)
			}
			if !closed {
				next = append(next, oi)
			}
			delete(opens, oi)
		}
	}
	for _, oi := range active {
		if sx, ok := opens[oi]; ok {
			it := &d.items[oi]
			lc.inlineFrag(it.box, it, sx, lineEnd, by, lineIdx, !it.box.noStart && openedHere(atoms, oi), false)
			phantom(it.box)
			next = append(next, oi)
		}
	}
	*stack = next
	if hang > 0 {
		from := lineEnd - hang
		if st.RTL {
			from = ox + startX + hang
		}
		hangFrags(d, atoms, active, lineIdx, from, st.RTL)
	}
	if st.WritingMode == VerticalLR {
		// the line's over side (right) is its block-end side
		mirrorLine(d, atoms, active, lineIdx, oy+y, h)
		baseline = h - baseline
	}
	return baseline
}

// lineLevels returns the bidi levels of a line's atoms. The edges of an
// inline box take the lowest level of its content on the line, so that they
// end up around all of it, those of an empty box the level of the content
// after it. The spaces that end the line take the paragraph's (rule L1),
// unless they are removed: then they stay with the text before them.
func (d *ifcData) lineLevels(atoms []atom, trailing []bool) []uint8 {
	lv := make([]uint8, len(atoms))
	for i := range atoms {
		if k := atoms[i].kind; k == iText || k == iAtomic {
			lv[i] = atoms[i].level
			if k == iText && trailing[i] && atoms[i].twe == atoms[i].ts {
				lv[i] = d.base
				if i > 0 && d.items[atoms[i].it].box.Style.WhiteSpace.collapsesSpaces() {
					for j := i - 1; j >= 0; j-- {
						if k := atoms[j].kind; k == iText || k == iAtomic {
							lv[i] = lv[j]
							break
						}
					}
				}
			}
		} else if lv[i] = d.base; k == iFloat || k == iAbs {
			lv[i] = atoms[i].level // (it doesn't part the text around it)
		}
	}
	const none = 255
	content := func(j int) bool {
		a := &atoms[j]
		return a.kind == iAtomic || a.kind == iText &&
			(!trailing[j] || a.twe > a.ts || !d.items[a.it].box.Style.WhiteSpace.collapsesSpaces())
	}
	// the edges of empty boxes
	var empty []bool
	// the lowest level of the content of an item from its edge at i
	edge := func(i, step, item int) uint8 {
		low := uint8(none)
		for j := i + step; j >= 0 && j < len(atoms); j += step {
			if empty != nil && empty[j] {
				low = min(low, lv[j])
				continue
			}
			switch atoms[j].kind {
			case iText, iAtomic:
				if content(j) {
					low = min(low, lv[j])
				}
			case iOpen:
				if atoms[j].it == item {
					return low
				}
			case iClose:
				if d.items[atoms[j].it].parent == item {
					return low
				}
			}
		}
		return low
	}
	edges := func() {
		for i := range atoms {
			step, item := 1, atoms[i].it
			switch atoms[i].kind {
			case iOpen:
			case iClose:
				step, item = -1, d.items[atoms[i].it].parent
			default:
				continue
			}
			if empty != nil && empty[i] {
				continue
			}
			if l := edge(i, step, item); l != none {
				lv[i] = l
				continue
			}
			lv[i] = none
		}
	}
	edges()
	for i := range atoms {
		if lv[i] != none {
			continue
		}
		if empty == nil {
			empty = make([]bool, len(atoms))
		}
		empty[i], lv[i] = true, d.base
		box := atoms[i].it
		if atoms[i].kind == iClose {
			box = d.items[box].parent
		}
		if d.items[box].box.Pseudo == "marker" {
			continue // (a neutral character that starts the paragraph)
		}
		for j := i + 1; j < len(atoms); j++ {
			if content(j) {
				lv[i] = atoms[j].level
				break
			}
		}
	}
	if empty != nil {
		edges()
	}
	return lv
}

// placeEdges puts the edges of the inline boxes of a line in visual order
// on their sides: the start edge at the left for a left-to-right box, else
// at the right, whichever way what is in the box runs, which is where their
// levels put them.
func (d *ifcData) placeEdges(atoms []atom, order []int, lv []uint8) {
	within := func(a *atom, box int) bool {
		it := a.it
		if a.kind == iClose {
			it = d.items[it].parent
		}
		for ; it >= 0; it = d.items[it].parent {
			if it == box {
				return true
			}
		}
		return false
	}
	// box's edges where they are, before their parts' (its items come first)
	fix := func(box int) {
		start, end := -1, -1 // the places of its edges
		first, last := -1, -1
		var level uint8
		for p, i := range order {
			a := &atoms[i]
			switch {
			case a.kind == iOpen && a.it == box:
				start, level = p, lv[i]
			case a.kind == iClose && d.items[a.it].parent == box:
				end, level = p, lv[i]
			case !within(a, box):
				continue
			}
			if first < 0 {
				first = p
			}
			last = p
		}
		if start < 0 && end < 0 || level&1 == 1 == d.items[box].box.Style.RTL {
			return
		}
		if start >= 0 && end >= 0 {
			order[start], order[end] = order[end], order[start]
			return
		}
		at := max(start, end)
		i := order[at]
		if at == first {
			copy(order[at:last], order[at+1:last+1])
			order[last] = i
		} else {
			copy(order[first+1:at+1], order[first:at])
			order[first] = i
		}
	}
	for i := range atoms {
		switch a := &atoms[i]; {
		case a.kind == iOpen:
			fix(a.it)
		case a.kind == iClose:
			box := d.items[a.it].parent
			if !slices.ContainsFunc(atoms[:i], func(o atom) bool { return o.kind == iOpen && o.it == box }) {
				defer fix(box)
			}
		}
	}
}

// hangFrags notes the part of what finishLine placed on a line that lies
// past from, where its hanging spaces start (rtl: before it, where they
// end).
func hangFrags(d *ifcData, atoms []atom, active []int, line int, from float64, rtl bool) {
	note := func(b *Box) {
		if !b.IsInline() {
			return
		}
		for i := range b.Frags {
			if f := &b.Frags[i]; f.Line == line {
				f.Hang = max(0, f.rx+f.W-from)
				if rtl {
					f.Hang = max(0, from-f.rx)
				}
			}
		}
	}
	for _, a := range atoms {
		switch a.kind {
		case iText, iOpen:
			note(d.items[a.it].box)
		}
	}
	for _, oi := range active {
		note(d.items[oi].box)
	}
}

// mirrorLine turns what finishLine placed on a line of a vertical-lr
// container (whose line-over side, the right, is its block-end side)
// around the line's middle: it was aligned with the over side toward
// the block start, as in the other writing modes (css-writing-modes-4
// §4.3). top and h are the line's top and height.
func mirrorLine(d *ifcData, atoms []atom, active []int, line int, top, h float64) {
	mid := 2*top + h
	done := map[*Box]bool{}
	flip := func(b *Box) {
		if done[b] {
			return
		}
		done[b] = true
		if !b.IsInline() {
			b.y = mid - b.y - b.H
			return
		}
		for i := range b.Frags {
			if f := &b.Frags[i]; f.Line == line {
				f.ry, f.rb = mid-f.ry-f.H, mid-f.rb
			}
		}
	}
	for _, a := range atoms {
		switch a.kind {
		case iText, iOpen, iAtomic, iBreak:
			flip(d.items[a.it].box)
		case iClose:
			flip(d.items[d.items[a.it].parent].box)
		}
	}
	for _, oi := range active {
		flip(d.items[oi].box)
	}
}

// alignShift returns the offset align gives a line's content with free
// space left over (justification aside).
func alignShift(st *Style, align TextAlign, free float64) float64 {
	if free < 0 {
		// overflowing lines start at the start edge
		if st.RTL {
			return free
		}
		return 0
	}
	if (align == TextAlignStart || align == TextAlignJustify) && st.RTL || align == TextAlignEnd && !st.RTL {
		align = TextAlignRight
	}
	switch align {
	case TextAlignRight:
		return free
	case TextAlignCenter:
		return math.Floor(free*32) / 64
	}
	return 0
}

func openedHere(atoms []atom, oi int) bool {
	for _, a := range atoms {
		if a.kind == iOpen && a.it == oi {
			return true
		}
	}
	return false
}

// inlineFrag adds a fragment to an inline box: from x0 to x1 (relative to
// the container's border box), around the baseline by.
func (lc *lctx) inlineFrag(ib *Box, it *item, x0, x1, by float64, line int, first, last bool) {
	m := it.m
	top := by + it.shift - m.asc - ib.Padding[Top] - ib.Border[Top]
	h := m.asc + m.desc + ib.bpV()
	fr := Frag{Line: line, First: first, Last: last}
	fr.rx, fr.ry, fr.W, fr.H = x0, top, math.Max(0, x1-x0), h
	fr.rb = by + it.shift
	ib.Frags = append(ib.Frags, fr)
}

// atomicAscent returns how far an atomic inline's margin box extends
// over the baseline it aligns by: to its own baseline, else one
// synthesized from its margin box (css-inline-3 §4.1.1): its under edge
// on the alphabetic baseline, its middle on the central baseline of
// vertical text. On a line mirrored afterwards (vertical-lr, whose
// line-over side is its block-end side) the box is seen from its block
// end.
func atomicAscent(ab *Box, central, mirrored bool) float64 {
	mh := ab.H + ab.mV()
	if bl, ok := atomicBaseline(ab); ok {
		if mirrored {
			return ab.Margin[Bottom] + ab.H - bl
		}
		return ab.Margin[Top] + bl
	}
	if central {
		return mh / 2
	}
	return mh
}

// lineMargins returns an atomic inline's margins on the over and under
// sides of the line finishLine aligns it on: its block-start and
// block-end ones, the other way round on a line mirrored afterwards.
func lineMargins(ab *Box, mirrored bool) (over, under float64) {
	if mirrored {
		return ab.Margin[Bottom], ab.Margin[Top]
	}
	return ab.Margin[Top], ab.Margin[Bottom]
}

// atomicBaseline returns the baseline of an atomic inline from its border
// top: an inline-block's last line, unless it scrolls (which doesn't matter
// for a button); none for replaced
// elements (their bottom margin edge sits on the baseline).
func atomicBaseline(b *Box) (float64, bool) {
	switch b.kind {
	case kReplaced:
		if b.hasBaseline {
			return b.baseline, true
		}
		return 0, false
	case kFlex, kGrid, kTable:
		if b.hasFirstBL {
			return b.firstBL, true
		}
		return 0, false
	}
	if b.Style.isScrollContainer() && !isButton(b) && !fileInput(b.Node) {
		return 0, false
	}
	if b.hasBaseline {
		return b.baseline, true
	}
	return 0, false
}

// placeInline sets the document positions of b's lines and of its inline
// descendants' fragments; (ox, oy) is b's border-box origin (scrolled).
func (lc *lctx) placeInline(b *Box, ox, oy float64, fixed bool) {
	vertical := b.Style.WritingMode.Vertical()
	for i := range b.Lines {
		ln := &b.Lines[i]
		ln.X, ln.Y = ox+ln.rx, oy+ln.ry
		ln.Baseline = oy + ln.rb
		if vertical {
			ln.Baseline = ox + ln.rb
		}
	}
	// relative offsets of inline boxes move their descendants too
	var walk func(p *Box, adx, ady float64)
	walk = func(p *Box, adx, ady float64) {
		for _, ch := range p.Children {
			if !ch.IsInline() {
				continue
			}
			dx, dy := adx, ady
			// (a text run has its element's style: the element's offset
			// moved it already)
			if ch.kind == kInline && ch.Style.Position == PositionRelative {
				rx, ry := lc.relOffset(ch)
				dx, dy = dx+rx, dy+ry
			}
			for i := range ch.Frags {
				fr := &ch.Frags[i]
				fr.X, fr.Y = ox+fr.rx+dx, oy+fr.ry+dy
				fr.Baseline = oy + fr.rb + dy
				if fr.Vertical {
					fr.Baseline = ox + fr.rb + dx
				}
			}
			ch.ax, ch.ay = ox, oy
			walk(ch, dx, dy)
		}
	}
	walk(b, 0, 0)
	lc.ellipsis(b)
}
