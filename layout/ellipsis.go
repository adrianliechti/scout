package layout

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

// text-overflow (CSS Overflow 3 §3.1) and the line a line clamp ends with:
// as in Blink (line_truncator.cc), the texts and atomic inlines of a line
// are taken from its end to its start until one leaves room for an ellipsis.
// Those before are hidden, that one is cut if it is text that doesn't fit
// all, and the ellipsis is next to it. Only painting changes: the fragments
// keep their geometry.

// linePiece is a text or an atomic inline of a line, with its place on the
// inline axis from the container's border box.
type linePiece struct {
	box     *Box
	fr      *Frag
	x, size float64
}

// ellipsis applies text-overflow and line clamps to b's lines.
func (lc *lctx) ellipsis(b *Box) {
	st := b.Style
	// on vertical lines the inline axis is the y axis
	vert := st.WritingMode.Vertical()
	forced := b.clampLine()
	cuts, had := b.cutsText(), false
	for i := range b.Lines {
		had = had || b.Lines[i].Mark != nil
		b.Lines[i].Mark = nil
	}
	if st.FontSize <= 0 || st.WritingMode == SidewaysLR {
		cuts, forced = false, -1
	}
	any := forced >= 0 && forced < len(b.Lines)
	for i := range b.Lines {
		any = any || cuts && b.Lines[i].over
	}
	if !any && !had {
		return
	}
	lines := make([][]linePiece, len(b.Lines))
	var collect func(p *Box)
	collect = func(p *Box) {
		for _, ch := range p.Children {
			switch {
			case ch.kind == kText || ch.kind == kBreak:
				for i := range ch.Frags {
					fr := &ch.Frags[i]
					fr.Cut = nil
					if fr.Line < 0 || fr.Line >= len(lines) {
						continue
					}
					x, size := fr.rx, fr.W
					if vert {
						x, size = fr.ry, fr.H
					}
					if fr.RTL {
						x -= fr.Hyphen
					}
					if size == 0 && fr.Text != "" && strings.Trim(fr.Text, " ") == "" {
						continue // (spaces removed at the end of the line)
					}
					lines[fr.Line] = append(lines[fr.Line], linePiece{ch, fr, x, size + fr.Hyphen})
				}
			case ch.IsInline():
				collect(ch)
			case ch.inlineLevel && !ch.isOutOfFlow() && !ch.isFloat():
				ch.cutOff = false
				if !any {
					continue
				}
				x, size, at := ch.x, ch.W+ch.Margin[Left]+ch.Margin[Right], ch.y+ch.H/2
				if vert {
					x, size, at = ch.y, ch.H+ch.Margin[Top]+ch.Margin[Bottom], ch.x+ch.W/2
				}
				lines[b.lineAt(at)] = append(lines[b.lineAt(at)], linePiece{ch, nil, x, size})
			}
		}
	}
	collect(b)
	if !any {
		return
	}
	f, _ := st.Font()
	run := f.NewRun(st.FontSize)
	ew := 0.0
	for i := 0; i < len(Ellipsis); {
		n, w := clusterIn(&run, st, uprightText(st), Ellipsis[i:])
		ew += w
		i += n
	}
	for i := range lines {
		if ps := lines[i]; len(ps) > 0 && (i == forced || cuts && b.Lines[i].over) {
			b.Lines[i].Mark = lc.cutLine(b, &b.Lines[i], ps, ew)
		}
	}
}

// cutsText reports whether the lines of b that are too long end with an
// ellipsis: anonymous boxes take after the block container they are in.
func (b *Box) cutsText() bool {
	if b.anonymous && b.Parent != nil && b.Parent.kind == kBlock {
		b = b.Parent
	}
	over := b.Style.OverflowX
	if b.Style.WritingMode.Vertical() {
		over = b.Style.OverflowY
	}
	return b.Style.TextOverflow != 0 && over != OverflowVisible
}

// lineAt returns the index of the line of b that a place on the block axis,
// from the border box, is on.
func (b *Box) lineAt(at float64) int {
	best, dist := 0, math.Inf(1)
	for i := range b.Lines {
		ln := &b.Lines[i]
		from, to := ln.ry, ln.ry+ln.H
		if b.Style.WritingMode.Vertical() {
			from, to = ln.rx, ln.rx+ln.W
		}
		if d := max(from-at, at-to, 0); d < dist {
			best, dist = i, d
		}
	}
	return best
}

// cutLine cuts a line for an ellipsis ew px long and returns where it is: an
// empty mark if there is no place for one.
func (lc *lctx) cutLine(b *Box, ln *Line, ps []linePiece, ew float64) *Mark {
	const eps = 1.0 / 64
	rtl := b.Style.RTL
	start, length := ln.rx, ln.W
	if b.Style.WritingMode.Vertical() {
		start, length = ln.ry, ln.H
	}
	// from the end of the line to its start (of those at one place too)
	slices.Reverse(ps)
	slices.SortStableFunc(ps, func(p, q linePiece) int {
		if rtl {
			return cmp.Compare(p.x+p.size, q.x+q.size)
		}
		return cmp.Compare(q.x, p.x)
	})
	hide := func(p *linePiece) {
		if p.fr != nil {
			p.fr.Cut = &Cut{}
		} else {
			p.box.cutOff = true
		}
	}
	for i := range ps {
		p, first := &ps[i], i == len(ps)-1
		room := start + ln.shift + length - p.x
		if rtl {
			room = p.x + p.size - start - ln.shift
		}
		if room <= 0 {
			if !first {
				hide(p)
			}
			continue
		}
		room -= ew
		from, end := p.x, p.x+p.size // what is shown
		switch {
		case room >= p.size-eps, first && (p.fr == nil || p.size == 0 || isTabs(p.fr.Text)):
			if p.fr != nil {
				p.fr.Cut = &Cut{To: len(p.fr.Text), W: p.size, Mark: true}
			}
		case p.fr == nil || room <= 0 && !first || isTabs(p.fr.Text):
			hide(p)
			continue
		default:
			c := fitText(p.box.Style, p.fr, room, rtl != p.fr.RTL, first)
			if c.From == c.To {
				hide(p)
				continue
			}
			if rtl {
				c.Off = p.fr.W - c.W
				if p.fr.Vertical {
					c.Off = p.fr.H - c.W
				}
			}
			c.Mark = true
			p.fr.Cut = &c
			x := p.fr.rx
			if p.fr.Vertical {
				x = p.fr.ry
			}
			from, end = x+c.Off, x+c.Off+c.W
		}
		if rtl {
			return &Mark{Off: from - ew - start, W: ew}
		}
		return &Mark{Off: end - start, W: ew}
	}
	return &Mark{}
}

// fitText returns the part of a text fragment whose characters all fit in w
// px: its start, or its end for text that runs against its line's direction.
// With one, the first character is shown even if it doesn't fit. A ligature
// is cut whole, as in Chrome.
func fitText(st *Style, fr *Frag, w float64, atEnd, one bool) Cut {
	s := fr.Text
	if atEnd {
		// the clusters' places from the start
		var at []int
		var pens []float64
		walkClusters(st, fr, func(i, n int, pen, adv, gap float64) bool {
			at, pens = append(at, i), append(pens, pen)
			return true
		})
		total := fr.W // (without a space removed at its end)
		if fr.Vertical {
			total = fr.H
		}
		for k := range at {
			if total-pens[k] <= w+0.01 || one && k == len(at)-1 {
				return Cut{From: at[k], To: len(s), W: total - pens[k]}
			}
		}
		return Cut{}
	}
	var c Cut
	walkClusters(st, fr, func(i, n int, pen, adv, gap float64) bool {
		if pen+adv > w+0.01 && !(one && i == 0) {
			return false
		}
		c.To, c.W = i+n, pen+adv+gap
		return true
	})
	return c
}

// walkClusters calls f with the clusters of a text fragment, shaped as they
// are painted: where they start in the text, their length, how far they are
// from its start, their advance, and the extra room of a justified space
// after them.
func walkClusters(st *Style, fr *Frag, f func(i, n int, pen, adv, gap float64) bool) {
	s := fr.Text
	ft, _ := st.Font()
	run := st.NewRun(ft, st.FontSize)
	run.SetContext(fr.Context, s)
	lim := len(s) // (as painting shapes the fragment)
	if run.Ligating() {
		lim = 0
	}
	pen := 0.0
	vert := uprightText(st)
	for i := 0; i < len(s); {
		if i >= lim {
			lim = st.ShapeEnd(s, i)
			run.SetRest(s[lim:])
		}
		n, adv := clusterIn(&run, st, vert, s[i:lim])
		gap := 0.0
		if r := s[i]; r == ' ' || n == 2 && s[i:i+2] == "\u00a0" {
			gap = fr.WordGap
		}
		if !f(i, n, pen, adv, gap) {
			return
		}
		pen += adv + gap
		i += n
	}
}
