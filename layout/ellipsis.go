package layout

import "github.com/adrianliechti/scout/layout/font"

// text-overflow (CSS Overflow 3 §3.1): on a line of a block container
// that clips its inline overflow, the characters that would overflow the
// content box's end edge once an ellipsis is placed are hidden, and the
// ellipsis follows the last character that fits. Only painting changes:
// the fragments keep their geometry.

// ellipsis applies text-overflow to b's lines; ox is b's (scrolled)
// border-box origin.
func (lc *lctx) ellipsis(b *Box, ox float64) {
	var reset func(p *Box)
	reset = func(p *Box) {
		for _, ch := range p.Children {
			if !ch.IsInline() {
				continue
			}
			for i := range ch.Frags {
				fr := &ch.Frags[i]
				fr.Trunc, fr.TruncN, fr.TruncW, fr.Ellipsis = false, 0, 0, nil
			}
			reset(ch)
		}
	}
	reset(b)
	st := b.Style
	// on vertical lines the inline axis is the y axis (the lines of
	// sideways-lr, which run up, aside)
	vert := st.WritingMode.Vertical()
	// text-overflow, and the line a line clamp ends with (clampLines)
	clipsInline := st.OverflowX != OverflowVisible
	if vert {
		clipsInline = st.OverflowY != OverflowVisible
	}
	textOverflow := st.TextOverflow != 0 && clipsInline
	forced := b.clampLine()
	if !textOverflow && forced < 0 || st.RTL || len(b.Lines) == 0 || st.FontSize <= 0 || st.WritingMode == SidewaysLR {
		return
	}
	edge := b.ax + b.W - b.Border[Right] - b.Padding[Right]
	if vert {
		edge = b.ay + b.H - b.Border[Bottom] - b.Padding[Bottom]
	}
	// a fragment's start and length on the inline axis
	span := func(fr *Frag) (float64, float64) {
		if vert {
			return fr.Y, fr.H
		}
		return fr.X, fr.W
	}
	type piece struct {
		fr  *Frag
		box *Box
	}
	lines := make([][]piece, len(b.Lines))
	var collect func(p *Box)
	collect = func(p *Box) {
		for _, ch := range p.Children {
			if !ch.IsInline() {
				continue
			}
			for i := range ch.Frags {
				if l := ch.Frags[i].Line; l >= 0 && l < len(lines) {
					lines[l] = append(lines[l], piece{&ch.Frags[i], ch})
				}
			}
			collect(ch)
		}
	}
	collect(b)
	f, _ := st.Font()
	const mark = "…"
	run := f.NewRun(st.FontSize)
	ew := 0.0
	for i := 0; i < len(mark); {
		n, w := clusterIn(&run, st, uprightText(st), mark[i:])
		ew += w
		i += n
	}
	limit := edge - ew
	for i, ps := range lines {
		overflow := i == forced
		for _, pc := range ps {
			if x, w := span(pc.fr); textOverflow && x+w > edge+0.01 {
				overflow = true
				break
			}
		}
		if !overflow {
			continue
		}
		var last, firstText *Frag
		endX := 0.0
		cut := false
		for _, pc := range ps {
			fr := pc.fr
			if pc.box.kind != kText {
				continue
			}
			fx, fw := span(fr)
			if firstText == nil {
				firstText = fr
				endX = fx
			}
			switch {
			case cut || fx >= limit:
				fr.Trunc, fr.TruncN, fr.TruncW = true, 0, 0
				cut = true
			case fx+fw <= limit+0.01:
				last, endX = fr, fx+fw
			default:
				n, w := 0, 0.0
				if !isTabs(fr.Text) {
					n, w = fitPrefix(pc.box.Style, fr.Text, fr.Context, fr.WordGap, limit-fx)
				}
				fr.Trunc, fr.TruncN, fr.TruncW = true, n, w
				last, endX = fr, fx+w
				cut = true
			}
		}
		if last == nil {
			last = firstText
		}
		if last == nil {
			continue
		}
		last.Ellipsis = &Ellipsis{X: endX, Text: mark, Style: st}
	}
}

// fitPrefix returns the length in bytes and the width of the longest
// prefix of a text fragment's text whose characters all end within w px.
// A ligature is cut whole, as in Chrome.
func fitPrefix(st *Style, s string, ctx font.Context, wordGap, w float64) (int, float64) {
	if w <= 0 {
		return 0, 0
	}
	f, _ := st.Font()
	run := st.NewRun(f, st.FontSize)
	run.SetContext(ctx, s)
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
		end := pen + adv
		if end > w+0.01 {
			return i, pen
		}
		pen = end
		if r := s[i]; r == ' ' || n == 2 && s[i:i+2] == "\u00a0" {
			pen += wordGap
		}
		i += n
	}
	return len(s), pen
}
