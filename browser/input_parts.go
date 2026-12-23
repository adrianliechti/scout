package browser

import (
	"math"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// The parts of inputs under the mouse, as in Chrome: the arrows that step a
// number while they are pressed, the button that clears a search, and the
// indicators of pickers and suggestions. (Their boxes: layout/parts.go.)

// inputPart reports whether a pseudo-element is a part of an input that has
// a box.
func inputPart(pseudo string) bool {
	switch pseudo {
	case layout.SpinButton, layout.ClearButton, layout.PickerIndicator, layout.SwatchWrapper, layout.Swatch:
		return true
	}
	return false
}

// hasPart reports whether an input has a part.
func (c *Context) hasPart(n *html.Node, part string) bool {
	parts := layout.InputParts(n)
	if part != parts[0] && part != parts[1] {
		return false
	}
	if part != layout.PickerIndicator || isDateInput(n) {
		return true
	}
	ly, has := c.lyState(), c.hasSuggestions(n)
	if ly.lists == nil {
		ly.lists = map[*html.Node]bool{}
	}
	ly.lists[n] = has
	return has
}

// hasSuggestions reports whether the datalist of an input has any for it.
func (c *Context) hasSuggestions(n *html.Node) bool {
	l := c.datalistOf(n)
	return l != nil && findFirst(l, func(o *html.Node) bool {
		return isTag(o, "option") && c.optionValue(o) != "" && !c.isDisabled(o)
	}) != nil
}

// lySuggestions has the inputs whose suggestions came or went since they
// were laid out laid out again, and reports whether there are any.
func (c *Context) lySuggestions() (changed bool) {
	ly := c.lyState()
	for n, had := range ly.lists {
		if !c.isConnected(n) || !hasAttr(n, "list") {
			delete(ly.lists, n)
		} else if has := c.hasSuggestions(n); has != had {
			ly.lists[n], changed = has, true
			c.lyStateChanged(n)
		}
	}
	return changed
}

// authored reports whether a rule of the page sets one of the properties.
func (s *lyStyler) authored(es *cssElemStyle, props ...string) bool {
	for _, p := range props {
		if _, _, m, ok := s.c.cssDeclFor(es, p); ok && (m == nil || !m.ua) {
			return true
		}
	}
	return false
}

// overruled reports whether an important rule of the page sets a property:
// what overrules the style Chrome's elements for the parts have in their
// style attributes.
func (s *lyStyler) overruled(es *cssElemStyle, prop string) bool {
	d, _, m, ok := s.c.cssDeclFor(es, prop)
	return ok && (m == nil || !m.ua) && d.important
}

// partStyle gives the style of a part of an input its look.
func (s *lyStyler) partStyle(st *layout.Style, es *cssElemStyle, n *html.Node, part string, get func(string) string) {
	c := s.c
	st.DarkScheme = c.cssUsedDark(es)
	switch part {
	case layout.SpinButton:
		if st.NativeAppearance = get("appearance") != "none"; st.NativeAppearance {
			st.Width = layout.Px(15 * s.zoom)
		}
		if at := c.mouse.part; at.n == n && at.name == part {
			st.Control.State = layout.ControlHovered
			if at.up {
				st.Control.State |= layout.ControlUp
			}
		}
	case layout.ClearButton:
		if st.NativeAppearance = get("appearance") != "none"; st.NativeAppearance {
			side := math.Round(min(max(5, 9*st.FontSize/13), 21))
			st.Width, st.Height = layout.Px(side), layout.Px(side)
		}
		if c.mouse.pressed.n == n && c.mouse.pressed.name == part && c.mouse.part == c.mouse.pressed {
			st.Control.State = layout.ControlPressed
		}
		if c.fieldText(n) == "" && !s.overruled(es, "opacity") {
			st.Opacity = 0
		}
	case layout.PickerIndicator:
		if isDateInput(n) {
			st.NativeAppearance = !s.authored(es, "background-image")
		} else {
			if !s.overruled(es, "height") {
				st.Height = layout.Px(st.FontSize)
			}
			st.NativeAppearance = st.Display == layout.DisplayListItem && !s.overruled(es, "list-style-type")
		}
	case layout.Swatch:
		if !s.overruled(es, "background-color") {
			st.BgColor = lyColor(c.controlValue(n))
		}
	}
}

// partPlace is a part of an input under the mouse, and for the arrows of a
// number whether it is the upper one.
type partPlace struct {
	n    *html.Node
	name string
	up   bool
}

// partAt returns the part of an input at a viewport point of n, the element
// there.
func (c *Context) partAt(n *html.Node, x, y float64) (at partPlace) {
	if !isTag(n, "input") {
		return at
	}
	b := c.lyBox(n)
	if b == nil {
		return at
	}
	for _, name := range layout.InputParts(n) {
		if name == "" || name == layout.SwatchWrapper || name == layout.Swatch {
			continue
		}
		p := b.Part(name)
		if p == nil || name == layout.ClearButton && c.fieldText(n) == "" {
			continue
		}
		px, py, ok := c.inBox(p, x, y)
		if r := p.BorderBox(); !ok || px < r.X || px >= r.Right() || py < r.Y || py >= r.Bottom() {
			continue
		}
		es := c.cssStyleOf(n, name)
		if c.cssGet(es, "pointer-events") == "none" || c.cssGet(es, "visibility") != "visible" {
			continue
		}
		at = partPlace{n: n, name: name, up: name == layout.SpinButton && c.upperHalf(p, x, y)}
	}
	return at
}

// upperHalf reports whether a viewport point is above the middle of b.
func (c *Context) upperHalf(b *layout.Box, x, y float64) bool {
	_, y, ok := c.inBox(b, x, y)
	r := b.BorderBox()
	return ok && y < r.Y+r.H/2
}

// hoverPart notes the part of target under the mouse.
func (c *Context) hoverPart(target *html.Node, m MouseInit) {
	if c.disposed {
		return
	}
	old, at := c.mouse.part, c.partAt(target, m.X, m.Y)
	if s := c.mouse.spin; s.n != nil {
		// (the arrows go on where the mouse is, beside them too)
		if p := c.lyBox(s.n).Part(layout.SpinButton); p != nil {
			c.mouse.spin.up = c.upperHalf(p, m.X, m.Y)
			at = partPlace{s.n, layout.SpinButton, c.mouse.spin.up}
		}
	}
	if at == old {
		return
	}
	c.mouse.part = at
	c.partChanged(old)
	c.partChanged(at)
}

// partChanged has a part that looks otherwise styled again.
func (c *Context) partChanged(at partPlace) {
	if at.n != nil && c.isConnected(at.n) && (at.name == layout.SpinButton || at.name == layout.ClearButton && c.mouse.pressed.n == at.n) {
		c.lyStateChanged(at.n)
	}
}

// pressPart presses the part of an input under the mouse, and reports
// whether there is one: the press is not one on its text.
func (c *Context) pressPart(n *html.Node, m MouseInit) bool {
	at := c.partAt(n, m.X, m.Y)
	if at.n == nil {
		return false
	}
	if c.mouse.part = at; m.Button != 0 || at != c.mouse.pressed {
		return true
	}
	c.partChanged(at)
	if c.focused == n && at.name == layout.ClearButton {
		c.selectField(n, 0, 0)
	}
	if at.name == layout.SpinButton && !c.isDisabled(n) && !hasAttr(n, "readonly") {
		c.mouse.spinGen++
		c.mouse.spin = spinPress{n: n, up: at.up, from: c.controlValue(n), due: time.Now().Add(spinDelay)}
		c.spinStep()
		if v := c.controlValue(n); c.focused == n && v == c.mouse.spin.from {
			c.selectField(n, 0, utf16Len(v))
		}
		c.spinLater()
	}
	return true
}

// spinPress is a press on the arrows of a number.
type spinPress struct {
	n    *html.Node
	up   bool
	from string // the value before
	due  time.Time
}

// An arrow held down steps again after spinDelay, then every spinEvery.
const (
	spinDelay = 250 * time.Millisecond
	spinEvery = 50 * time.Millisecond
)

func (c *Context) spinStep() {
	dir := -1.0
	if c.mouse.spin.up {
		dir = 1
	}
	if n := c.mouse.spin.n; c.stepNumber(n, dir) {
		c.sliderInput(n)
	}
}

func (c *Context) spinLater() {
	gen := c.mouse.spinGen
	time.AfterFunc(time.Until(c.mouse.spin.due), func() {
		c.post(func() {
			s := &c.mouse.spin
			if c.disposed || gen != c.mouse.spinGen || s.n == nil || !c.isConnected(s.n) || c.isDisabled(s.n) || hasAttr(s.n, "readonly") {
				return
			}
			c.spinStep()
			if s.due = s.due.Add(spinEvery); s.due.Before(time.Now()) {
				s.due = time.Now() // (the page is slower)
			}
			c.spinLater()
		})
	})
}

// releasePart ends a press on a part: change when it changed the value.
func (c *Context) releasePart() {
	s, at := c.mouse.spin, c.mouse.pressed
	c.mouse.spin, c.mouse.pressed = spinPress{}, partPlace{}
	c.mouse.spinGen++
	if at.n != nil && !c.disposed && c.isConnected(at.n) {
		c.lyStateChanged(at.n)
	}
	if s.n != nil && !c.disposed && c.isConnected(s.n) && c.controlValue(s.n) != s.from {
		c.edited.del(s.n)
		c.fire(s.n, "change", true, false)
	}
}

// clickPart runs the default action of a click on a part of an input that
// the primary button pressed and released.
func (c *Context) clickPart(n *html.Node, pressed partPlace, m MouseInit) {
	if pressed.name != layout.ClearButton || pressed.n != n || c.disposed || !c.isConnected(n) || c.partAt(n, m.X, m.Y) != pressed {
		return
	}
	c.clearSearch(n)
}

// clearSearch empties a search field as its user does.
func (c *Context) clearSearch(n *html.Node) {
	if c.isDisabled(n) || hasAttr(n, "readonly") || c.controlValue(n) == "" {
		return
	}
	c.setTyped(n, "")
	c.selection.set(n, [2]int{})
	c.userValidity.set(n, true)
	c.lyStateChanged(n)
	if c.focused == n {
		c.sliderInput(n)
	} else {
		c.edited.del(n)
		c.fire(n, "change", true, false)
	}
	if !c.disposed {
		c.fire(n, "search", true, false)
	}
}
