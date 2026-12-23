package layout

import (
	"math"
	"slices"
)

// text-wrap-style (css-text-4 §6.2), as Chrome: the lines of a paragraph are
// broken where the sum of the squares of what they leave free is the least,
// all of them (balance) or its last ones when it would end with a short word
// alone on a line or after hyphens (pretty).

// TextWrap is the text-wrap-style property.
type TextWrap uint8

const (
	TextWrapAuto TextWrap = iota
	TextWrapBalance
	TextWrapPretty
)

const (
	balancedLines = 6 // a paragraph of more isn't balanced
	prettyLines   = 4 // the lines at its end that are broken anew
	// what a word alone on the last line costs, in square px
	balanceLast = 10000
	prettyLast  = 50000
	// what a hyphen costs, times the font size and the line's width, and how
	// many times that one before the last line costs more
	hyphenCost       = 2
	prettyLastHyphen = 4
)

// lineBreak is a place where a line may end.
type lineBreak struct {
	atom int     // the last atom before it
	cut  wordCut // where to split that, at 0 if not
	// where the line ends, with a hyphen but not the spaces before the
	// break, and where the next one starts, had the paragraph one line
	end, next float64
	hyphen    bool
	words     int // the breaks up to it that aren't hyphens
	from      int // the first place the line may start at
	// weak: it is right after text that isn't wrapped; only a line that is
	// full ends there
	weak bool
}

// lineSpan is a line: its first atom and the one after its last.
type lineSpan struct{ start, end int }

// lineBreaks returns the places where lines may end from atom start up to the
// next forced break, that start before and that end after them, and the atom
// after it; nil if the lines can't be chosen. A last word is only hyphenated
// when it starts a line, but not by balance.
func (lc *lctx) lineBreaks(d *ifcData, start int) ([]lineBreak, int) {
	bs := make([]lineBreak, 1, len(d.atoms)-start+2)
	bs[0].atom = start - 1
	x, end := 0.0, 0.0
	content := false
	after := false       // only end edges since the last place
	nowrap := false      // the content before isn't wrapped
	visible := start - 1 // the last content
	stop := len(d.atoms)
	add := func(b lineBreak) {
		if b.words = bs[len(bs)-1].words; !b.hyphen {
			b.words++
		}
		bs = append(bs, b)
	}
	var buf [16]int
	for j := start; j < stop; j++ {
		a := &d.atoms[j]
		if a.kind == iBreak || a.forced {
			if stop = j + 1; a.kind == iBreak {
				break
			}
		}
		if a.tabs {
			return nil, 0
		}
		if a.kind == iClose {
			if x, end = x+a.w, end+a.w; after {
				b := &bs[len(bs)-1]
				b.end, b.next = b.end+a.w, b.next+a.w
			}
			continue
		}
		if a.brkBefore && content && !after && d.atoms[j-1].kind != iOpen {
			add(lineBreak{atom: j - 1, end: end, next: x})
		}
		after = after && a.kind == iAbs
		weak := false
		switch a.kind {
		case iText:
			st := d.items[a.it].box.Style
			if st.WordBreak == WordBreakBreakAll {
				return nil, 0
			}
			weak = nowrap && a.twe == a.ts
			if a.twe > a.ts {
				nowrap = !st.WhiteSpace.wraps()
			}
			if points, ends := d.hyphenPoints(buf[:0], j); len(points) > 0 {
				hyphen := lc.widthOfHyphen(st)
				from := 0
				if ends {
					from = len(bs) - 1
				}
				for _, p := range points {
					c := lc.cutAt(d, a, p)
					c.hyphen = hyphen
					add(lineBreak{atom: j, cut: c, end: x + c.w + hyphen, next: x + c.w, hyphen: true, from: from})
				}
			}
			if a.twe > a.ts {
				end = x + a.w
			}
			if st.WhiteSpace == WhiteSpaceBreakSpaces {
				end = x + a.w + a.sw
			}
			content = true
		case iAtomic:
			end, content, nowrap = x+a.w, true, false
		}
		x += a.w + a.sw
		if a.brk {
			add(lineBreak{atom: j, end: end + a.hyphen, next: x, hyphen: a.hyphen > 0, weak: weak})
			after = true
		}
		if a.kind == iAtomic || a.kind == iText && a.twe > a.ts {
			visible = j
		}
	}
	for stop < len(d.atoms) && d.atoms[stop].kind == iClose {
		stop++
	}
	if b := &bs[len(bs)-1]; len(bs) > 1 && b.atom >= visible && b.cut.at == 0 {
		b.end, b.hyphen = end, false
	} else {
		add(lineBreak{end: end})
	}
	bs[len(bs)-1].atom = stop - 1
	return bs, stop
}

// chooseLines returns the lines that text-wrap-style chooses for a paragraph
// with the style st; the others are broken where they are full. It splits
// hyphenated words. Room returns from where to where the floats leave a line
// its place.
func (lc *lctx) chooseLines(d *ifcData, st *Style, indent float64, room func(line int) (left, right float64)) []lineSpan {
	if st.TextWrap == TextWrapAuto || !st.WhiteSpace.wraps() {
		return nil
	}
	if d.floats {
		// (those before the content are placed)
		content := false
		for i := range d.atoms {
			switch d.atoms[i].kind {
			case iFloat:
				if content {
					return nil
				}
			case iText, iAtomic, iBreak:
				content = true
			}
		}
	}
	l, r := room(0)
	if st.TextWrap == TextWrapBalance && l > 0 {
		// not between floats that end at different places
		if _, whole := room(math.MaxInt32); r < whole {
			for line := 1; line < balancedLines; line++ {
				if ll, lr := room(line); (ll < l) != (lr > r) {
					return nil
				}
			}
		}
	}
	var out []lineSpan
	for start := 0; start < len(d.atoms); {
		bs, next := lc.lineBreaks(d, start)
		if bs == nil {
			break
		}
		n := len(d.atoms)
		out = lc.chooseEnds(out, d, st, bs, indent, room)
		start = next + len(d.atoms) - n
		if st.TextWrap == TextWrapBalance {
			break // (what is up to the first forced break)
		}
		if indent != 0 && !st.IndentEachLine {
			indent = 0
			if st.IndentHanging {
				break
			}
		}
	}
	return out
}

// chooseEnds appends the lines chosen among the places bs to out.
func (lc *lctx) chooseEnds(out []lineSpan, d *ifcData, st *Style, bs []lineBreak, indent float64, room func(line int) (left, right float64)) []lineSpan {
	last := len(bs) - 1
	if last < 4 {
		return out
	}
	width := func(line int) float64 {
		l, r := room(line)
		if (line == 0) != st.IndentHanging {
			l += indent
		}
		return r - l
	}
	// each line full: more lines than that are never better
	lines := []int{0}
	for i := 0; i < last; {
		w := width(len(lines)-1) + bs[i].next
		to := i
		for j := i + 1; j <= last; j++ {
			if b := &bs[j]; b.end <= w+0.001 || b.hyphen && b.end <= w+1.0/64+0.001 {
				if i >= b.from {
					to = j
				}
			} else if !b.hyphen {
				break
			}
		}
		if to == i || st.TextWrap == TextWrapBalance && len(lines) > balancedLines && st.LineClamp == 0 {
			return out // (a word goes past the end)
		}
		lines = append(lines, to)
		i = to
	}
	n := len(lines) - 1
	if n < 2 {
		return out
	}
	alone := func(i, j int) bool { return bs[j-1].words <= bs[i].words } // a single word, or a part of one
	z := st.zoom()
	w0 := width(0)
	hyphen := hyphenCost * st.FontSize * w0
	from, final, finalHyphen := 0, balanceLast*z*z, 0.0
	pretty := st.TextWrap == TextWrapPretty
	switch {
	case pretty && st.LineClamp > 0 && n > st.LineClamp:
		return out
	case pretty:
		i := lines[n-1]
		if short := alone(i, last) && bs[last].end-bs[i].next < width(n-1)/3; !short && (n < 3 || !bs[i].hyphen || !bs[lines[n-2]].hyphen) {
			return out
		}
		from, final, finalHyphen = max(0, n-prettyLines), prettyLast*z*z, prettyLastHyphen*hyphen
	case st.LineClamp > 0 && n > st.LineClamp:
		n = st.LineClamp // (the text it shows stays the same)
		last = lines[n]
		fallthrough
	default:
		if n < 2 || n > balancedLines {
			return out
		}
	}
	full := slices.Clone(lines[:n]) // (their ends)
	first := lines[from]
	size := last - first + 1
	if size <= 4 {
		return out
	}
	// the least cost of the text up to a place on so many lines, and where
	// the last of them starts
	type best struct {
		cost  float64
		start int
	}
	table := make([]best, (n-from+1)*size)
	for i := range table {
		table[i].cost = math.Inf(1)
	}
	table[0].cost = 0
	for k := 1; k <= n-from; k++ {
		before, row := table[(k-1)*size:k*size], table[k*size:(k+1)*size]
		w := width(from + k - 1)
		for j := k; j < size; j++ {
			if (j == size-1) != (k == n-from) {
				continue
			}
			b := &bs[first+j]
			if b.weak && !slices.Contains(full, first+j) {
				continue
			}
			from := 0
			if pretty {
				from = b.from - first
			}
			for i := j - 1; i >= max(k-1, from); i-- {
				free := w - (b.end - bs[first+i].next)
				if free < -0.001 && !(b.hyphen && free >= -1.0/64-0.001) {
					break
				}
				cost := before[i].cost
				if j < size-1 || !pretty {
					cost += free * free
				}
				if b.hyphen {
					cost += hyphen
				}
				if j == size-1 {
					if alone(first+i, first+j) {
						cost += final
					}
					if bs[first+i].hyphen {
						cost += finalHyphen
					}
				}
				if cost < row[j].cost {
					row[j] = best{cost, i}
				}
			}
		}
	}
	for k, j := n-from, size-1; k > 0; k-- {
		b := table[k*size+j]
		if math.IsInf(b.cost, 1) {
			return out
		}
		lines[from+k], j = first+j, b.start
	}
	at, cuts := bs[0].atom+1, 0
	for k := 1; k <= n; k++ {
		b := &bs[lines[k]]
		end := b.atom + cuts + 1
		out = append(out, lineSpan{at, end})
		if at = end; b.cut.at > 0 {
			cuts++
		}
	}
	for k := n; k > 0; k-- {
		if b := &bs[lines[k]]; b.cut.at > 0 {
			lc.cut(d, b.atom, b.cut)
		}
	}
	return out
}
