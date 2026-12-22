package layout

import "math"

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
	if b.intrValid {
		return b.minC, b.maxC
	}
	var mn, mx float64
	if outer {
		mn, mx = lc.intrinsicWMRoot(b)
	} else {
		mn, mx = lc.computeIntrinsic(b)
	}
	b.minC, b.maxC, b.intrValid = mn, mx, true
	return mn, mx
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
// ignoring its own width (flex items' automatic minimum size).
func (lc *lctx) contentIntrinsic(b *Box) (float64, float64) {
	if b.Style.Width.Fixed() && b.kind != kInline && (!b.wmRoot() || b.inner) {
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
	if h, ok := st.Height.Resolve(-1); ok && st.AspectRatio > 0 && !ignoreWidth && b.kind != kInline && b.kind != kText && b.kind != kReplaced {
		// a definite height and a ratio give the width
		var w float64
		if st.BoxSizing == BorderBox {
			w = h * st.AspectRatio
		} else {
			w = h*st.AspectRatio + bp
		}
		w = clamp(w)
		return w, w
	}
	if w, ok := b.containedSize(0); ok && b.kind != kReplaced {
		// size containment: an empty box's, its contain-intrinsic-width
		return clamp(w + bp), clamp(w + bp)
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
	if st.Width.Kind == LengthMinContent {
		mx = mn
	}
	return clamp(mn + bp), clamp(mx + bp)
}

// inlineIntrinsic returns the min- and max-content widths of inline
// content: the widest unbreakable run and the widest line.
func (lc *lctx) inlineIntrinsic(b *Box) (float64, float64) {
	d := lc.prepareInline(b, -1, false)
	indent := b.Style.TextIndent.Or(0, 0)
	mn, mx := 0.0, 0.0
	run, runSW := 0.0, 0.0 // the current unbreakable run, its trailing spaces
	line, lineSW := indent, 0.0
	endRun := func() {
		mn = math.Max(mn, run)
		run, runSW = 0, 0
	}
	endLine := func() {
		mx = math.Max(mx, line)
		line, lineSW = 0, 0
	}
	floatsW := 0.0
	for _, a := range d.atoms {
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
			if a.brkBefore {
				endRun()
			}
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
			if a.brk || a.forced {
				endRun()
			}
			if a.forced {
				endLine()
			}
			continue
		}
		run += runSW + a.w
		runSW = a.sw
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
				one := a.sw / float64(a.spaces)
				run, runSW = run+one, a.sw-one
			}
		}
		if a.brk || a.forced {
			endRun()
		}
		if a.forced {
			endLine()
		}
	}
	endRun()
	endLine()
	return snapUp(mn), snapUp(mx + floatsW)
}

func snapUp(x float64) float64 { return math.Ceil(x*64-1e-6) / 64 }
