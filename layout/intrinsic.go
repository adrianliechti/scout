package layout

import (
	"math"
	"unicode/utf8"
)

// Intrinsic sizes (css-sizing-3): the min-content and max-content
// contributions of boxes, as border-box widths, for shrink-to-fit widths,
// flex bases, grid tracks and table columns. Percentages count as auto.

func (lc *lctx) intrinsic(b *Box) (float64, float64) {
	outer := b.wmRoot() && !b.inner // (its parent's view)
	if outer && b.orthogonal() {
		if b.wm == nil || b.wm.ortho == nil {
			mn, mx := lc.intrinsicWMRoot(b)
			b.setWM(func(s *wmState) { s.ortho = &[2]float64{mn, mx} })
		}
		return b.wm.ortho[0], b.wm.ortho[1]
	}
	// The item's own sizes with its definite cross size are not its
	// ordinary ones. Those of its contents are cached by their base.
	if lc.crossItem != nil && b == lc.crossItem {
		return lc.computeIntrinsic(b)
	}
	key := float32(lc.pctBase(b) + 2) // (at least 1)
	if b.intrKey == key {
		return b.minC, b.maxC
	}
	var mn, mx float64
	if outer {
		mn, mx = lc.intrinsicWMRoot(b)
	} else {
		mn, mx = lc.computeIntrinsic(b)
	}
	b.minC, b.maxC, b.intrKey = mn, mx, key
	return mn, mx
}

// pctBase returns the content height that percentage heights of b, or of
// what is in b when it is an anonymous box, resolve against, when styles
// alone make it definite, else -1. What b's subtree reads of the heights
// around b goes through this, so it keys b's cached sizes and layouts.
func (lc *lctx) pctBase(b *Box) float64 {
	if !b.anonymous && !b.Style.Height.HasPct() {
		return -1
	}
	p := b.Parent
	for p != nil && p.Style != nil && (p.anonymous || p.kind == kInline) && p != lc.crossItem {
		p = p.Parent
	}
	if p == nil || p.Style == nil {
		return -1
	}
	if p == lc.crossItem {
		return lc.crossHeight
	}
	st := p.Style
	cbH := -1.0
	if st.Height.HasPct() {
		switch p.kind {
		case kBlock, kFlex, kGrid:
		default:
			return -1 // (tables have rules of their own)
		}
		if st.isOutOfFlow() || p.wmRoot() {
			return -1 // (not a percentage of its parent's height)
		}
		cbH = lc.pctBase(p)
	}
	h, ok := st.Height.Resolve(cbH)
	if !ok {
		if h, ok = stretchedH(p); !ok {
			return -1
		}
		h -= fixedBPV(st) // (a border-box height)
	} else if st.BoxSizing == BorderBox {
		h -= fixedBPV(st)
	}
	lo, hi := 0.0, math.Inf(1)
	toContent := func(v float64) float64 {
		if st.BoxSizing == BorderBox {
			return v - fixedBPV(st)
		}
		return v
	}
	if v, ok := st.MinHeight.Resolve(cbH); ok {
		lo = toContent(v)
	}
	if v, ok := st.MaxHeight.Resolve(cbH); ok {
		hi = toContent(v)
	}
	return math.Max(0, math.Max(lo, math.Min(hi, h)))
}

// fixedBP returns the horizontal borders and non-percentage padding.
func fixedBP(st *Style) float64 {
	return st.Border[Left] + st.Border[Right] + st.Padding[Left].Or(0, 0) + st.Padding[Right].Or(0, 0)
}

// fixedBPV returns the vertical borders and non-percentage padding.
func fixedBPV(st *Style) float64 {
	return st.Border[Top] + st.Border[Bottom] + st.Padding[Top].Or(0, 0) + st.Padding[Bottom].Or(0, 0)
}

func fixedM(st *Style) float64 {
	return st.Margin[Left].Or(0, 0) + st.Margin[Right].Or(0, 0)
}

// contentIntrinsic returns the min- and max-content sizes of b's content,
// ignoring its own width. A min-content width must not cap the
// max-content contribution used for max-width: fit-content.
func (lc *lctx) contentIntrinsic(b *Box) (float64, float64) {
	w := b.Style.Width
	if (w.Fixed() || w.Kind == LengthMinContent) && b.kind != kInline && (!b.wmRoot() || b.inner) {
		return lc.computeIntrinsicW(b, true, b.pctPadding())
	}
	return lc.usedIntrinsic(b)
}

// usedIntrinsic is intrinsic for b's own width, where the containing
// block's is known: a percentage padding counts then.
func (lc *lctx) usedIntrinsic(b *Box) (float64, float64) {
	p := b.pctPadding()
	if p == 0 {
		return lc.intrinsic(b)
	}
	if b.kind == kTable {
		mn, mx := lc.intrinsic(b)
		if !b.Style.Width.Fixed() {
			mn, mx = mn+p, mx+p
		}
		return mn, mx
	}
	return lc.computeIntrinsicW(b, false, p)
}

// pctPadding is the part of b's used horizontal padding fixedBP leaves out.
func (b *Box) pctPadding() float64 {
	l, r := b.Style.Padding[Left], b.Style.Padding[Right]
	if !l.HasPct() && !r.HasPct() || b.kind == kTable && b.Style.BorderCollapse || b.kind == kCell || b.kind == kInline || b.wmRoot() {
		return 0
	}
	return math.Max(0, b.Padding[Left]+b.Padding[Right]-l.Or(0, 0)-r.Or(0, 0))
}

func (lc *lctx) computeIntrinsic(b *Box) (float64, float64) {
	return lc.computeIntrinsicW(b, false, 0)
}

// computeIntrinsicW computes them: ignoreWidth, for b's width as auto;
// padding is what b has besides its fixed one.
func (lc *lctx) computeIntrinsicW(b *Box, ignoreWidth bool, padding float64) (float64, float64) {
	st := b.Style
	if b.kind == kTable {
		return lc.tableIntrinsic(b, ignoreWidth)
	}
	bp := fixedBP(st) + padding
	if b.kind == kCell {
		bp = b.bpIntrinsic() // (its borders may be collapsed)
	}
	toBorder := func(v float64) float64 {
		if st.BoxSizing == BorderBox {
			return math.Max(v, bp)
		}
		return v + bp
	}
	clamp := func(w float64) float64 {
		if st.AspectRatio > 0 && !ignoreWidth {
			mn, mx := b.ratioLimits(bp, fixedBPV(st))
			w = math.Max(mn, math.Min(w, mx))
		}
		if v, ok := st.MaxWidth.Resolve(-1); ok {
			w = math.Min(w, toBorder(v))
		}
		if v, ok := st.MinWidth.Resolve(-1); ok {
			w = math.Max(w, toBorder(v))
		}
		return math.Max(w, bp)
	}
	// a replaced box with a percentage width or max-width is compressible:
	// its min-content contribution resolves them against 0
	// (css-sizing-3 §5.2.2)
	compressible := b.kind == kReplaced && (st.Width.HasPct() || st.MaxWidth.HasPct())
	if v, ok := st.Width.Resolve(-1); ok && b.kind != kInline && !ignoreWidth {
		w := clamp(toBorder(v))
		if compressible {
			return clamp(bp), w
		}
		if b.kind != kReplaced && (st.MinWidth.contentKeyword() || st.MaxWidth.contentKeyword()) {
			// (fit-content is its min- or max-content size here)
			mn, mx := lc.computeIntrinsicW(b, true, padding)
			at := func(l Length, own float64) float64 {
				switch l.Kind {
				case LengthMinContent:
					return mn
				case LengthMaxContent:
					return mx
				}
				return own
			}
			wmn, wmx := w, w
			if st.MaxWidth.contentKeyword() {
				wmn, wmx = math.Min(wmn, at(st.MaxWidth, mn)), math.Min(wmx, at(st.MaxWidth, mx))
			}
			if st.MinWidth.contentKeyword() {
				wmn, wmx = math.Max(wmn, at(st.MinWidth, mn)), math.Max(wmx, at(st.MinWidth, mx))
			}
			return clamp(wmn), clamp(wmx)
		}
		return w, w
	}
	if h, ok := st.Height.Resolve(lc.pctBase(b)); ok && st.AspectRatio > 0 && !ignoreWidth && b.kind != kInline && b.kind != kText && b.kind != kReplaced {
		// a definite height and a ratio give the width
		w := st.ratioWidth(h, bp)
		if !st.MaxWidth.contentKeyword() { // (which is w)
			w = math.Max(w, lc.ratioMinW(b, padding))
		}
		w = clamp(w)
		return w, w
	}
	if w, ok := b.containedSize(0); ok && b.kind != kReplaced {
		// size containment: an empty box's, its contain-intrinsic-width
		return clamp(w + bp), clamp(w + bp)
	}
	if tickBox(b) && b.kind != kGrid { // a grid's tracks give its intrinsic width
		w := clamp(tickBoxSize*st.zoom() + bp)
		return w, w
	}
	var mn, mx float64
	switch b.kind {
	case kReplaced:
		w := clamp(lc.replacedIntrinsicW(b) + bp)
		if compressible {
			return clamp(bp), w
		}
		return w, w
	case kRubyCol:
		// unbreakable: as wide as its base or annotation
		for _, ch := range b.Children {
			_, cmx := lc.intrinsic(ch)
			mx = math.Max(mx, cmx+fixedM(ch.Style))
		}
		return mx, mx
	case kFlex:
		mn, mx = lc.flexIntrinsic(b)
	case kGrid:
		mn, mx = lc.gridIntrinsic(b)
	case kInline, kText:
		mn, mx = 0, 0
	default:
		if b.fs == fsBox {
			mn, mx = lc.fieldsetIntrinsic(b)
		} else if b.inlineFC {
			mn, mx = lc.inlineIntrinsic(b)
		} else {
			floatsW, spanMin, spanMax := 0.0, 0.0, 0.0
			multicol := st.multicol() && b.kind == kBlock
			for _, ch := range b.Children {
				if ch.isOutOfFlow() {
					continue
				}
				if multicol && ch.Style.ColumnSpanAll {
					cmn, cmx := lc.intrinsic(ch)
					spanMin, spanMax = math.Max(spanMin, cmn+fixedM(ch.Style)), math.Max(spanMax, cmx+fixedM(ch.Style))
					continue
				}
				cmn, cmx := lc.intrinsic(ch)
				m := fixedM(ch.Style)
				if ch.isFloat() {
					floatsW += cmx + m
					mn = math.Max(mn, cmn+m)
					mx = math.Max(mx, floatsW)
					continue
				}
				if ch.Style.Clear != ClearNone {
					floatsW = 0
				}
				mn = math.Max(mn, cmn+m)
				mx = math.Max(mx, cmx+m)
			}
			if multicol {
				mn, mx = b.columnsIntrinsic(mn, mx)
				mn, mx = math.Max(mn, spanMin), math.Max(mx, spanMax)
			}
		}
	}
	if b.kind == kInline {
		return mn, mx
	}
	if b.kind == kBlock && b.Pseudo == "" && !b.anonymous && fileInput(b.Node) && !st.FieldSizingContent {
		// (as wide as 34 digits, whatever its content)
		m := lc.metrics(st)
		mx = math.Ceil(34 * (m.f.Advance('0', m.size) + st.LetterSpacing))
		mn = mx
		if st.Width.HasPct() || st.MaxWidth.HasPct() {
			mn = 0
		}
	}
	if st.Width.Kind == LengthMinContent && !ignoreWidth {
		mx = mn
	}
	return clamp(mn + bp), clamp(mx + bp)
}

// inlineIntrinsic returns the min- and max-content widths of inline
// content: the widest unbreakable run and the widest line.
func (lc *lctx) inlineIntrinsic(b *Box) (float64, float64) {
	d := lc.prepareInline(b, -1, false)
	defer d.release()
	// the first line's indent, that of lines after a break and of others
	// (a negative one makes their part narrower)
	first, after, next := b.Style.TextIndent.Or(0, 0), 0.0, 0.0
	if b.Style.IndentEachLine {
		after = first
	}
	if b.Style.IndentHanging {
		first, after, next = 0, first-after, first
	}
	mn, mx := 0.0, 0.0
	line, lineSW := first, 0.0
	// lines of no width: each holds one unbreakable run, and as many more
	// of the same text as a negative indent leaves room for (Chrome's lines
	// also break between items there, and indent no other line of a text)
	run, runSW := 0.0, 0.0 // the current unbreakable run, its trailing spaces
	pos, posSW := first, 0.0
	filled, some := false, false // the line has a run, the run an item
	runIt, posIt := -1, -1       // the text the run starts with, the line ends with
	textIt := -1
	endRun := func() {
		if !some && run == 0 {
			return
		}
		if same := runIt >= 0 && runIt == posIt; filled && !(same && pos+posSW+run <= 0) {
			mn = math.Max(mn, pos)
			pos, posSW = next, 0
			if same {
				pos = 0
			}
		}
		pos += posSW + run
		if posSW, posIt, filled = runSW, textIt, true; runIt != textIt {
			posIt = -1
		}
		run, runSW, runIt, some = 0, 0, -1, false
	}
	endLine := func() {
		mx = math.Max(mx, line)
		line, lineSW = after, 0
		if endRun(); filled {
			mn = math.Max(mn, pos)
		}
		pos, posSW, filled = after, 0, false
	}
	floatsW := 0.0
	broken := false // the run ends after the end edges of the boxes that close
	for i, a := range d.atoms {
		hyphen := 0.0
		if a.brk {
			hyphen = a.hyphen
		}
		if a.brk = a.brk || a.any && splitsMin(d, i) || broken; a.brk {
			broken = i+1 < len(d.atoms) && d.atoms[i+1].kind == iClose
			a.brk = !broken
		}
		switch a.kind {
		case iFloat:
			fb := d.items[a.it].box
			fmn, fmx := lc.intrinsic(fb)
			m := fixedM(fb.Style)
			mn = math.Max(mn, fmn+m)
			floatsW += fmx + m
			continue
		case iAbs:
			continue
		case iAtomic:
			ab := d.items[a.it].box
			amn, amx := lc.intrinsic(ab)
			m := fixedM(ab.Style)
			textIt, some = -1, true
			run += runSW + amn + m
			runSW = 0
			line += lineSW + amx + m
			lineSW = 0
			if a.brk {
				endRun()
			}
			continue
		case iOpen, iClose, iBreak:
			// the edges of inline boxes: spaces before them still end the
			// line when nothing follows (" | " in an ::after hangs)
			run += a.w
			line += a.w
			if a.brk {
				endRun()
			}
			if a.forced {
				endLine()
			}
			continue
		}
		if !some && run == 0 {
			runIt = a.it
		}
		textIt = a.it
		if a.tabs {
			a.place(d, line+lineSW)
		}
		if a.twe > a.ts && d.items[a.it].box.Style.splitsMin() {
			// a break after every character
			lc.eachCluster(&d.items[a.it], &a, func(w float64, last bool) {
				some = true
				run += runSW + w
				if runSW = 0; !last {
					endRun()
					runIt = a.it
				}
			})
		} else {
			w := a.w
			// Measure the advances in the shaped run for min-content.
			// At a break, legacy 'kern' pairs contribute half to each
			// side. When laying out the actual line we shape it anew.
			if !some && run == 0 && a.kern != 0 {
				it := &d.items[a.it]
				c, _ := utf8.DecodeRuneInString(it.text[a.ts:])
				if it.m.f.SplitKerning(c) {
					w = snapWidth(w - float64(a.kern)/2)
				} else {
					w = a.unkerned()
				}
			}
			if a.tail != 0 && a.brk {
				it := &d.items[a.it]
				c, _ := utf8.DecodeLastRuneInString(it.text[:a.twe])
				if it.m.f.SplitKerning(c) {
					w = snapWidth(w - float64(a.tail)/2)
				}
			}
			some = true
			if a.twe > a.ts {
				run += runSW
				runSW = 0
			} // (else spaces after those of the text before)
			if d.hyphens {
				// a break wherever the word is hyphenated
				widest := 0.0
				lc.hyphenParts(d, &a, func(part, hyphen float64) {
					run += part + hyphen
					endRun()
					runIt, some = a.it, true
					widest = max(widest, part+hyphen)
					w -= part
				})
				if a.te == len(d.items[a.it].text) && !a.brk {
					// (Chrome sets what follows an item's last word after
					// the widest part of the word, not its last)
					w = max(w, widest)
				}
			}
			run += w + hyphen
		}
		sw := a.sw
		if a.tabs {
			// (on a line that starts with the run)
			b := a
			b.place(d, run+runSW)
			sw = b.sw
		}
		if tb := d.items[a.it].box; a.spaces > 0 && a.twe > a.ts && tb != nil &&
			tb.Style.WhiteSpace == WhiteSpaceBreakSpaces && tb.Style.splitsMin() {
			endRun() // (a line may break before them too)
			runIt, some = a.it, true
			if a.tabs {
				b := a
				b.place(d, 0)
				sw = b.sw
			}
		}
		runSW += sw
		line += lineSW + a.w
		lineSW = a.sw
		if tb := d.items[a.it].box; tb != nil && !tb.Style.WhiteSpace.collapsesSpaces() {
			// preserved spaces at a line's end count in its max-content
			// width (pre-wrap's hang, but not out of it); with pre
			// nothing wraps, so also in the min-content
			line, lineSW = line+lineSW, 0
			switch {
			case tb.Style.WhiteSpace == WhiteSpacePre:
				run, runSW = run+runSW, 0
			case tb.Style.WhiteSpace == WhiteSpaceBreakSpaces && a.spaces > 0:
				// a break after every space: a word keeps one
				one := sw / float64(a.spaces)
				run, runSW = run+one, sw-one
			}
		}
		if a.brk {
			endRun()
		}
		if a.forced {
			endLine()
		}
	}
	if i := hyphenated(d.atoms); i >= 0 && !d.atoms[i].brk {
		// (Chrome has room for it, though the last line doesn't break there)
		run, line = run+d.atoms[i].hyphen, line+d.atoms[i].hyphen
	}
	endLine()
	return snapUp(mn), snapUp(math.Max(mn, mx+floatsW))
}

func snapUp(x float64) float64 { return math.Ceil(x*64-1e-6) / 64 }

// eachCluster calls f with the width of every cluster of a text atom's
// word, set alone.
func (lc *lctx) eachCluster(it *item, a *atom, f func(w float64, last bool)) {
	st := it.box.Style
	text := it.text[a.ts:a.twe]
	run := st.NewRun(it.m.f, it.m.size)
	run.SetContext(it.context(a.ts, a.twe), text)
	vert := uprightText(st)
	for first := true; len(text) > 0; first = false {
		run.Break()
		n, w := graphemeIn(&run, st, vert, text)
		text = text[n:]
		if last := len(text) == 0; first || last {
			f(snapWidth(w), last)
		} else {
			f(math.Floor(w*64+1e-4)/64, last) // (Chrome rounds those inside down)
		}
	}
}

// splitsMin reports whether the break after atom i, one of a word that
// overflows, counts for the min-content width: it is that of the text it
// ends or, after one that doesn't wrap, of the box around it.
func splitsMin(d *ifcData, i int) bool {
	st := d.items[d.atoms[i].it].box.Style
	for p := d.items[d.atoms[i].it].box.Parent; !st.WhiteSpace.wraps() && p != nil; p = p.Parent {
		st = p.Style
	}
	return st.splitsMin()
}
