package browser

import (
	"math"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/layout"
)

// Range inputs under the pointer and the keyboard, as Chrome's
// (RangeInputType, SliderThumbElement): a press on the slider moves the
// thumb there and a drag with it, firing input as the value changes and
// change when the button goes up; the arrow keys, PageUp, PageDown, Home
// and End step the value, firing input and change. The slider runs from
// its minimum at the inline start: the right when right to left, the
// bottom when a vertical one's text starts there.

// isSlider reports whether n is a range input the user can move.
func (c *Context) isSlider(n *html.Node) bool {
	return isTag(n, "input") && inputType(n) == "range" && !c.isDisabled(n)
}

// sliderAxis reports how a slider runs: vertically, and from its
// minimum at the right or the bottom.
func sliderAxis(st *layout.Style) (vertical, reversed bool) {
	wm := st.WritingMode
	if !wm.Vertical() {
		return false, st.RTL
	}
	return true, (wm == layout.SidewaysLR) != st.RTL
}

// pressSlider starts moving a slider with the primary button.
func (c *Context) pressSlider(n *html.Node, m MouseInit) bool {
	if m.Button != 0 || !c.isSlider(n) {
		return false
	}
	c.mouse.slider, c.mouse.sliderFrom = n, c.controlValue(n)
	c.slideTo(n, m)
	return true
}

// slideTo moves a slider's thumb under the pointer.
func (c *Context) slideTo(n *html.Node, m MouseInit) {
	b := c.lyBox(n)
	if b == nil || b.Style == nil || !c.isConnected(n) {
		return
	}
	x, y := m.X, m.Y
	if !b.Fixed() {
		sx, sy := c.windowScroll()
		x, y = x+sx, y+sy
	}
	x, y, ok := b.Xform().Inverse(x, y)
	if !ok {
		return
	}
	r := b.ContentBox()
	vertical, reversed := sliderAxis(b.Style)
	pos, length := x-r.X, r.W
	if vertical {
		pos, length = y-r.Y, r.H
	}
	// the thumb's center travels the slider less the thumb (16px)
	const thumb = 16.0
	frac := 0.0
	if length > thumb {
		frac = math.Max(0, math.Min(1, (pos-thumb/2)/(length-thumb)))
	}
	if reversed {
		frac = 1 - frac
	}
	si := c.inputSteps(n, "range")
	v := c.sanitizeRange(n, c.jsNumber(si.min+frac*(si.max-si.min)))
	if v != c.controlValue(n) {
		c.setSliderValue(n, v)
		c.sliderInput(n)
	}
}

// sliderInput fires input at a slider whose value the user changed: a
// plain Event, composed, as Chrome's.
func (c *Context) sliderInput(n *html.Node) {
	ev := c.newEventObject("Event", "input", true, false)
	c.events[ev].composed = true
	c.dispatch(c.wrap(n).Object(), ev)
}

// releaseSlider ends moving a slider: change when its value changed.
func (c *Context) releaseSlider() {
	n, from := c.mouse.slider, c.mouse.sliderFrom
	c.mouse.slider = nil
	if n != nil && !c.disposed && c.isConnected(n) && c.controlValue(n) != from {
		c.dispatchSimple(c.wrap(n), "change", true, false)
	}
}

// setSliderValue sets a slider's value as the user does: its value is
// dirty.
func (c *Context) setSliderValue(n *html.Node, v string) {
	c.values[n] = v
	delete(c.hstate().cleanValue, n)
	c.dirty[n] = true
	c.userValidity[n] = true
	c.lyStateChanged(n)
}

// sliderKey runs a key's default action on a focused slider, reporting
// whether the key is the slider's. The arrows step its value: up and,
// along the slider, towards its maximum's end increase it (ArrowLeft
// when right to left; in a vertical one ArrowUp only when its minimum is
// at the bottom). PageUp and PageDown step by a tenth of the range, Home
// and End go to the minimum and the maximum.
func (c *Context) sliderKey(n *html.Node, k KeyInit) bool {
	if !c.isSlider(n) || k.Modifiers&(1|2|4) != 0 {
		return false
	}
	b := c.lyBox(n)
	vertical, reversed := false, false
	if b != nil && b.Style != nil {
		vertical, reversed = sliderAxis(b.Style)
	}
	si := c.inputSteps(n, "range")
	step := si.step
	if si.any {
		step = (si.max - si.min) / 100
	}
	big := math.Max((si.max-si.min)/10, step)
	cur, ok := parseValidFloat(c.controlValue(n))
	if !ok {
		cur = si.min + (si.max-si.min)/2
	}
	v := cur
	switch k.Key {
	case "ArrowUp", "ArrowDown":
		d := step
		if vertical && !reversed {
			d = -d // (the minimum is at the top)
		}
		if k.Key == "ArrowDown" {
			d = -d
		}
		v += d
	case "ArrowLeft", "ArrowRight":
		d := step
		if !vertical && reversed {
			d = -d
		}
		if k.Key == "ArrowLeft" {
			d = -d
		}
		v += d
	case "PageUp":
		v += big
	case "PageDown":
		v -= big
	case "Home":
		v = si.min
	case "End":
		v = si.max
	default:
		return false
	}
	if s := c.sanitizeRange(n, c.jsNumber(v)); s != c.controlValue(n) {
		c.setSliderValue(n, s)
		c.sliderInput(n)
		if !c.disposed && c.isConnected(n) {
			c.dispatchSimple(c.wrap(n), "change", true, false)
		}
	}
	return true
}
