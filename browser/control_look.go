package browser

import (
	"image/color"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// lookedControl returns the form control whose look shows that the mouse
// is over n: the one n is in, or the one of the label n is in.
func (c *Context) lookedControl(n *html.Node) *html.Node {
	for ; n != nil; n = c.selFlatParent(n) {
		if lyIsControl(n) {
			return n
		}
		if isTag(n, "label") {
			if ctl := c.labelControl(n); ctl != nil {
				return ctl
			}
		}
	}
	return nil
}

// controlParts returns the styles of the parts of a slider, progress bar
// or meter that the page draws, nil when the control is all native. A
// native slider keeps its track, over which its part is drawn, and a
// native progress bar shows no parts.
func (s *lyStyler) controlParts(st *layout.Style, n *html.Node) *layout.ControlParts {
	var track, value string
	switch {
	case isTag(n, "progress"):
		s.c.noteBar(n, st.NativeAppearance)
		if st.NativeAppearance {
			return nil
		}
		track, value = "-webkit-progress-bar", "-webkit-progress-value"
	case isTag(n, "meter"):
		track, value = "-webkit-meter-bar", "-webkit-meter-optimum-value"
		switch _, level := layout.MeterValue(n); level {
		case 1:
			value = "-webkit-meter-suboptimum-value"
		case 2:
			value = "-webkit-meter-even-less-good-value"
		}
	case isTag(n, "input") && inputType(n) == "range":
		track, value = "-webkit-slider-runnable-track", "-webkit-slider-thumb"
	default:
		return nil
	}
	ts, vs := s.c.cssStyleOf(n, track), s.c.cssStyleOf(n, value)
	authored := func(es *cssElemStyle) bool {
		for i := range es.matched {
			if !es.matched[i].ua {
				return true
			}
		}
		return false
	}
	if !authored(ts) && !authored(vs) && st.NativeAppearance {
		return nil
	}
	if _, ok := s.styles[n]; !ok {
		// (the parts' styles read that of n, which is being computed)
		s.styles[n] = lyEntry{es: s.c.cssStyleOf(n, ""), ls: st}
		defer delete(s.styles, n)
	}
	ps := &layout.ControlParts{Track: s.compute(ts, n, track), Value: s.compute(vs, n, value)}
	if n.Data == "meter" && st.NativeAppearance {
		s.nativeMeter(ps, ts, vs, st, n)
	}
	// (a native slider's thumb is native whatever its appearance)
	ps.NativeThumb = n.Data == "input" && (st.NativeAppearance || s.c.cssGet(vs, "appearance") != "none")
	return ps
}

// nativeMeter gives the parts of a meter with its native look that look
// where the page's styles don't say otherwise (in Chrome's default style
// sheet: rules for a host that has an appearance).
func (s *lyStyler) nativeMeter(ps *layout.ControlParts, ts, vs *cssElemStyle, st *layout.Style, n *html.Node) {
	ua := func(es *cssElemStyle, prop string) bool {
		_, _, m, ok := s.c.cssDeclFor(es, prop)
		return !ok || m != nil && m.ua
	}
	_, level := layout.MeterValue(n)
	track, line, value := paint.MeterColors(st.DarkScheme, level)
	for _, p := range [...]struct {
		st *layout.Style
		es *cssElemStyle
		c  color.NRGBA
	}{{ps.Track, ts, track}, {ps.Value, vs, value}} {
		if p.st != nil && ua(p.es, "background-image") && ua(p.es, "background-color") {
			p.st.BgLayers, p.st.BgColor = nil, p.c
		}
	}
	if t := ps.Track; t != nil {
		for i, side := range [...]string{"top", "right", "bottom", "left"} {
			if ua(ts, "border-"+side+"-style") {
				t.Border[i], t.BorderSt[i], t.BorderCol[i] = s.line("1px"), layout.BorderSolid, line
			}
		}
		r := layout.Length{Kind: layout.LengthFixed, Px: 20 * s.zoom}
		for i, corner := range [...]string{"top-left", "top-right", "bottom-right", "bottom-left"} {
			if ua(ts, "border-"+corner+"-radius") {
				t.Radius[i] = layout.Corner{X: r, Y: r}
			}
		}
	}
}

// controlLook returns what the native look of a form control depends on.
func (c *Context) controlLook(n *html.Node) (look layout.ControlLook) {
	if !lyIsControl(n) {
		return look
	}
	typ := ""
	if n.Data == "input" {
		typ = inputType(n)
	}
	switch {
	case c.isDisabled(n):
		look.State = layout.ControlDisabled
	case isTag(n, "select") && layout.ListBox(n), isTag(n, "meter"):
	default:
		if c.lookedControl(c.hovered) == n {
			look.State = layout.ControlHovered
		}
		if c.lookedControl(c.pressed) == n && (n.Data == "button" || n.Data == "progress" || n.Data == "input" && !isTextLike(n)) {
			look.State |= layout.ControlPressed
		}
	}
	switch {
	case typ == "checkbox" || typ == "radio" || typ == "range" || n.Data == "progress":
		if typ == "checkbox" && c.indeterminate.get(n) {
			look.State |= layout.ControlMixed
		}
		es := c.cssStyleOf(n, "")
		if v := c.cssGet(es, "accent-color"); v != "" && v != "auto" {
			// (seen on the canvas's color)
			a, on := lyColor(v), color.NRGBA{255, 255, 255, 255}
			if c.cssUsedDark(es) {
				on = color.NRGBA{0x12, 0x12, 0x12, 255}
			}
			mix := func(x, y uint8) uint8 { return uint8((int(x)*int(a.A) + int(y)*(255-int(a.A)) + 127) / 255) }
			look.Accent = color.NRGBA{mix(a.R, on.R), mix(a.G, on.G), mix(a.B, on.B), 255}
		}
	}
	return look
}
