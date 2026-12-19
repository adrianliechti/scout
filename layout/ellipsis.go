package layout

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
	// text-overflow, and the line a line clamp ends with (clampLines)
	textOverflow := st.TextOverflow != 0 && st.OverflowX != OverflowVisible
	forced := b.clampLine()
	if !textOverflow && forced < 0 || st.RTL || len(b.Lines) == 0 || st.FontSize <= 0 {
		return
	}
	edge := b.ax + b.W - b.Border[Right] - b.Padding[Right]
	if b.verticalText() {
		r := b.ContentBox()
		edge = r.X + r.H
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
	for _, r := range mark {
		_, k, a := run.Glyph(r)
		ew += k + a
	}
	limit := edge - ew
	for i, ps := range lines {
		overflow := i == forced
		for _, pc := range ps {
			if textOverflow && pc.fr.X+pc.fr.W > edge+0.01 {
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
			if firstText == nil {
				firstText = fr
				endX = fr.X
			}
			switch {
			case cut || fr.X >= limit:
				fr.Trunc, fr.TruncN, fr.TruncW = true, 0, 0
				cut = true
			case fr.X+fr.W <= limit+0.01:
				last, endX = fr, fr.X+fr.W
			default:
				n, w := fitPrefix(pc.box.Style, fr.Text, fr.WordGap, limit-fr.X)
				fr.Trunc, fr.TruncN, fr.TruncW = true, n, w
				last, endX = fr, fr.X+w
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
func fitPrefix(st *Style, s string, wordGap, w float64) (int, float64) {
	if w <= 0 {
		return 0, 0
	}
	f, _ := st.Font()
	run := st.NewRun(f, st.FontSize)
	lim := len(s) // (as painting shapes the fragment)
	if run.Ligating() {
		lim = 0
	}
	pen := 0.0
	for i := 0; i < len(s); {
		if i >= lim {
			lim = st.ShapeEnd(s, i)
		}
		_, n, kern, adv := run.GlyphCluster(s[i:lim])
		end := pen + kern + adv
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
