package browser

import (
	"strings"
	"sync"
)

// Logical properties (css-logical-1 §4): a logical property and its
// physical twin form a logical property group whose computed value is
// the one declared last in the cascade; which physical property a
// logical one maps to depends on the element's writing-mode and
// direction. cssLogicalToPhysical has the mapping of horizontal-tb, left
// to right.

// cssSurrogates are the legacy properties whose declarations set a
// property's value, in its logical property group's way: the one
// declared last wins (Chrome's surrogates).
var cssSurrogates = map[string]string{"writing-mode": "-webkit-writing-mode", "text-orientation": "-webkit-text-orientation"}

// cssFlow is a writing mode and direction.
type cssFlow struct {
	wm  string // computed writing-mode
	rtl bool
}

// cssFlowOf returns an element's writing mode and direction: for a date
// or time input, whose computed direction is the locale's, the one it
// cascades to (Chrome maps its logical properties with that one).
func (c *Context) cssFlowOf(es *cssElemStyle) cssFlow {
	dir := ""
	if cssTemporalInput(es) {
		spec, _, inherit := c.cssSpecified(es, "direction")
		if inherit {
			spec = c.cssInherited(es, "direction")
		}
		dir = strings.ToLower(spec)
	} else {
		dir = c.cssGet(es, "direction")
	}
	return cssFlow{c.cssGet(es, "writing-mode"), dir == "rtl"}
}

func (f cssFlow) vertical() bool { return f.wm != "horizontal-tb" && f.wm != "" }

// side returns the physical side of a logical one (block-start,
// block-end, inline-start, inline-end).
func (f cssFlow) side(logical string) string {
	var s string
	switch logical {
	case "block-start", "block-end":
		switch f.wm {
		case "vertical-rl", "sideways-rl":
			s = "right"
		case "vertical-lr", "sideways-lr":
			s = "left"
		default:
			s = "top"
		}
		if logical == "block-end" {
			s = cssOppositeSide[s]
		}
	case "inline-start", "inline-end":
		switch {
		case f.wm == "sideways-lr":
			s = "bottom" // (the inline axis runs upwards)
		case f.vertical():
			s = "top"
		default:
			s = "left"
		}
		if f.rtl != (logical == "inline-end") {
			s = cssOppositeSide[s]
		}
	}
	return s
}

var cssOppositeSide = map[string]string{"top": "bottom", "bottom": "top", "left": "right", "right": "left"}

// cssLogicalSides are the logical sides as the names of the logical
// properties have them, with the physical side of horizontal-tb, left to
// right.
var cssLogicalSides = [...][2]string{{"block-start", "top"}, {"block-end", "bottom"}, {"inline-start", "left"}, {"inline-end", "right"}}

// physical returns the physical property a logical one maps to (the
// property itself if it isn't logical).
func (f cssFlow) physical(prop string) string {
	p := cssLogicalToPhysical[prop]
	if p == "" {
		return prop
	}
	if !f.vertical() && !f.rtl {
		return p
	}
	if strings.HasSuffix(prop, "-radius") {
		// border-{block}-{inline}-radius: a corner
		parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(prop, "border-"), "-radius"), "-")
		if len(parts) != 2 {
			return p
		}
		a, b := f.side("block-"+parts[0]), f.side("inline-"+parts[1])
		if a == "left" || a == "right" {
			a, b = b, a
		}
		return "border-" + a + "-" + b + "-radius"
	}
	for _, s := range cssLogicalSides {
		if strings.Contains(prop, s[0]) {
			return strings.Replace(p, s[1], f.side(s[0]), 1)
		}
	}
	if !f.vertical() {
		return p
	}
	// sizes and axes: the inline axis is the vertical one
	switch {
	case strings.HasSuffix(p, "width"):
		return strings.TrimSuffix(p, "width") + "height"
	case strings.HasSuffix(p, "height"):
		return strings.TrimSuffix(p, "height") + "width"
	case strings.HasSuffix(p, "-x"):
		return strings.TrimSuffix(p, "-x") + "-y"
	case strings.HasSuffix(p, "-y"):
		return strings.TrimSuffix(p, "-y") + "-x"
	}
	return p
}

// cssTwins are the logical twins of the physical properties by writing
// mode and direction.
var cssTwins sync.Map // cssFlow → map[string]string

// logical returns the logical property that maps to a physical one ("":
// none).
func (f cssFlow) logical(prop string) string {
	if !f.vertical() && !f.rtl {
		return cssPhysicalToLogical[prop]
	}
	m, ok := cssTwins.Load(f)
	if !ok {
		t := map[string]string{}
		for l, p := range cssLogicalToPhysical {
			if p != "" {
				t[f.physical(l)] = l
			}
		}
		m, _ = cssTwins.LoadOrStore(f, t)
	}
	return m.(map[string]string)[prop]
}
