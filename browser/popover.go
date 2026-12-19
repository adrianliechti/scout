package browser

// The popover API (HTML §6.12): the popover attribute, showPopover(),
// hidePopover(), togglePopover(), popovertarget invokers and the
// :popover-open state (selector.go reads it via selPopoverOpen).
//
// Not modeled: light dismiss, the top layer's rendering, hint popovers'
// separate stack, and focus restoration.

import (
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// popoverState is a popover element's visibility state.
type popoverState struct {
	showing  bool
	invoker  *html.Node
	toggling bool // the "popover showing or hiding" flag

	// popover toggle task tracker (coalesces toggle events)
	pending    bool
	pendingOld string
	pendingGen int
}

// popoverMode returns the state of n's popover attribute: "auto", "manual",
// "hint" or "" (no popover). Invalid values are "manual".
func popoverMode(n *html.Node) string {
	if n == nil || n.Type != html.ElementNode || n.Namespace != "" {
		return ""
	}
	v, ok := getAttr(n, "popover")
	if !ok {
		return ""
	}
	switch strings.ToLower(v) {
	case "", "auto":
		return "auto"
	case "hint":
		return "hint"
	}
	return "manual"
}

func (c *Context) popoverStateOf(n *html.Node) *popoverState {
	if c.sel.popovers == nil {
		c.sel.popovers = map[*html.Node]*popoverState{}
	}
	st := c.sel.popovers[n]
	if st == nil {
		st = &popoverState{}
		c.sel.popovers[n] = st
	}
	return st
}

// popoverShowing reports whether n's popover visibility state is showing. A
// popover removed from the document is hidden (the removing steps).
func (c *Context) popoverShowing(n *html.Node) bool {
	st := c.sel.popovers[n]
	if st == nil || !st.showing {
		return false
	}
	if !c.isConnected(n) {
		c.popoverSetHidden(n, st)
		return false
	}
	return true
}

func (c *Context) popoverSetHidden(n *html.Node, st *popoverState) {
	st.showing = false
	c.elemStateVersion++
	st.invoker = nil
	for i, p := range c.sel.autoPopovers {
		if p == n {
			c.sel.autoPopovers = append(c.sel.autoPopovers[:i:i], c.sel.autoPopovers[i+1:]...)
			break
		}
	}
}

// checkPopoverValidity implements "check popover validity".
func (c *Context) checkPopoverValidity(n *html.Node, expectShowing, throw bool) bool {
	if popoverMode(n) == "" {
		if throw {
			c.throwDOM("NotSupportedError", "Not supported on elements that do not have a valid value for the 'popover' attribute.")
		}
		return false
	}
	if showing := c.popoverShowing(n); showing != expectShowing {
		return false
	}
	if !c.isConnected(n) || isTag(n, "dialog") && c.selIsModal(n) {
		if throw {
			c.throwDOM("InvalidStateError", "Invalid on disconnected popover elements or modal dialogs.")
		}
		return false
	}
	return true
}

// firePopoverBeforeToggle fires beforetoggle and reports whether it wasn't
// canceled.
func (c *Context) firePopoverBeforeToggle(n *html.Node, oldState, newState string, cancelable bool, source *html.Node) bool {
	ev := c.newEventObject("ToggleEvent", "beforetoggle", false, cancelable)
	c.setEventField(ev, "oldState", oldState)
	c.setEventField(ev, "newState", newState)
	if source != nil {
		c.setEventField(ev, "source", c.wrap(source))
	}
	return c.dispatch(c.wrap(n).Object(), ev)
}

// queuePopoverToggle implements "queue a popover toggle event task":
// pending toggle events of the same popover coalesce into one.
func (c *Context) queuePopoverToggle(n *html.Node, oldState, newState string, source *html.Node) {
	st := c.popoverStateOf(n)
	if st.pending {
		oldState = st.pendingOld
	}
	st.pending, st.pendingOld = true, oldState
	st.pendingGen++
	gen := st.pendingGen
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		if !st.pending || st.pendingGen != gen {
			return js.Undefined, nil
		}
		st.pending = false
		ev := c.newEventObject("ToggleEvent", "toggle", false, false)
		c.setEventField(ev, "oldState", oldState)
		c.setEventField(ev, "newState", newState)
		if source != nil {
			c.setEventField(ev, "source", c.wrap(source))
		}
		c.dispatch(c.wrap(n).Object(), ev)
		return js.Undefined, nil
	}), 0, false, nil)
}

// showPopover implements "show popover".
func (c *Context) showPopover(n *html.Node, throw bool, invoker *html.Node) {
	if !c.checkPopoverValidity(n, false, throw) {
		return
	}
	st := c.popoverStateOf(n)
	nested := st.toggling
	st.toggling = true
	defer func() {
		if !nested {
			st.toggling = false
		}
	}()
	if !c.firePopoverBeforeToggle(n, "closed", "open", true, invoker) {
		return
	}
	if !c.checkPopoverValidity(n, false, throw) {
		return
	}
	if popoverMode(n) == "auto" {
		// close the open auto popovers this one isn't nested in
		for i := len(c.sel.autoPopovers) - 1; i >= 0; i-- {
			if i >= len(c.sel.autoPopovers) {
				continue
			}
			p := c.sel.autoPopovers[i]
			if p == n || c.selFlatContains(p, n) || invoker != nil && c.selFlatContains(p, invoker) {
				break
			}
			c.hidePopover(p, true, false)
		}
		if !c.checkPopoverValidity(n, false, throw) {
			return
		}
		c.sel.autoPopovers = append(c.sel.autoPopovers, n)
	}
	st.showing = true
	c.elemStateVersion++
	st.invoker = invoker
	c.queuePopoverToggle(n, "closed", "open", invoker)
}

// hidePopover implements "hide popover" (focus restoration not modeled).
func (c *Context) hidePopover(n *html.Node, fireEvents, throw bool) {
	c.hidePopoverFrom(n, fireEvents, throw, nil)
}

// hidePopoverFrom hides a popover for source, an invoker (its toggle
// events' source), or nil.
func (c *Context) hidePopoverFrom(n *html.Node, fireEvents, throw bool, source *html.Node) {
	if !c.checkPopoverValidity(n, true, throw) {
		return
	}
	st := c.popoverStateOf(n)
	nested := st.toggling
	st.toggling = true
	defer func() {
		if !nested {
			st.toggling = false
		}
	}()
	if popoverMode(n) == "auto" {
		// auto popovers opened after this one close first
		for i := len(c.sel.autoPopovers) - 1; i >= 0; i-- {
			if i >= len(c.sel.autoPopovers) {
				continue
			}
			p := c.sel.autoPopovers[i]
			if p == n {
				break
			}
			c.hidePopover(p, fireEvents, false)
		}
	}
	if fireEvents {
		c.firePopoverBeforeToggle(n, "open", "closed", false, source)
		if !c.checkPopoverValidity(n, true, throw) {
			return
		}
	}
	c.popoverSetHidden(n, st)
	if fireEvents {
		c.queuePopoverToggle(n, "open", "closed", source)
	}
}

// popoverTargetElement returns the popover an invoker button controls.
func (c *Context) popoverTargetElement(node *html.Node) *html.Node {
	switch {
	case isTag(node, "button"):
	case isTag(node, "input"):
		switch inputType(node) {
		case "button", "submit", "reset", "image":
		default:
			return nil
		}
	default:
		return nil
	}
	if c.isDisabled(node) || c.formOwner(node) != nil && c.isSubmitButton(node) {
		return nil
	}
	pop := c.attrAssociatedElement(node, "popovertarget")
	if popoverMode(pop) == "" {
		return nil
	}
	return pop
}

// popoverTargetActivation implements the popover target attribute
// activation behavior of a button whose click (on target) wasn't canceled.
func (c *Context) popoverTargetActivation(node, target *html.Node) {
	pop := c.popoverTargetElement(node)
	if pop == nil {
		return
	}
	if target != nil && c.selFlatContains(pop, target) && c.selFlatContains(node, pop) {
		return
	}
	action := strings.ToLower(attr(node, "popovertargetaction"))
	showing := c.popoverShowing(pop)
	switch {
	case action == "show" && showing, action == "hide" && !showing:
		return
	case showing:
		c.hidePopoverFrom(pop, true, false, node)
	case c.checkPopoverValidity(pop, false, false):
		c.showPopover(pop, false, node)
	}
}

// installPopoverAPI defines the popover methods on HTMLElement.prototype.
func (c *Context) installPopoverAPI(he *class) {
	source := func(v js.Value) *html.Node {
		if o, ok := asObj(v); ok {
			if s := jsGet(o, "source"); !s.IsUndefined() && !isNullish(s) {
				return c.nodeArg(s)
			}
		}
		return nil
	}
	he.method("showPopover", func(call *js.Call) (js.Value, error) {
		c.showPopover(c.thisElement(call.This()), true, source(call.Arg(0)))
		return js.Undefined, nil
	})
	he.method("hidePopover", func(call *js.Call) (js.Value, error) {
		c.hidePopover(c.thisElement(call.This()), true, true)
		return js.Undefined, nil
	})
	he.method("togglePopover", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		arg := call.Arg(0)
		var force *bool
		var invoker *html.Node
		if o, ok := asObj(arg); ok {
			if f := jsGet(o, "force"); !f.IsUndefined() {
				b := f.Truthy()
				force = &b
			}
			invoker = source(arg)
		} else if !arg.IsUndefined() {
			b := arg.Truthy()
			force = &b
		}
		showing := c.popoverShowing(n)
		switch {
		case showing && (force == nil || !*force):
			c.hidePopover(n, true, true)
		case force == nil || *force:
			c.showPopover(n, true, invoker)
		default:
			c.checkPopoverValidity(n, showing, true)
		}
		return js.Bool(c.popoverShowing(n)), nil
	})
	c.selSetLength(he.proto, "showPopover", 0)
	c.selSetLength(he.proto, "hidePopover", 0)
	c.selSetLength(he.proto, "togglePopover", 0)
}

// Reflected IDL attributes of type Element (HTML §2.6.1, "reflecting
// content attributes in IDL attributes"): the setter stores an explicitly
// set element and sets the content attribute to the empty string; setting
// or removing the content attribute forgets that element.

type attrElemKey struct {
	n    *html.Node
	attr string
}

// attrAssociatedElement implements "get the attr-associated element".
func (c *Context) attrAssociatedElement(n *html.Node, name string) *html.Node {
	if el := c.attrElements[attrElemKey{n, name}]; el != nil {
		// It must be in the same tree as n or in a tree n's tree is
		// (shadow-including) inside of.
		r := rootOf(el)
		for t := rootOf(n); t != nil; t = rootOf(c.shadowHosts[t]) {
			if t == r {
				return el
			}
			if c.shadowHosts[t] == nil {
				break
			}
		}
		return nil
	}
	id, ok := getAttr(n, name)
	if !ok || id == "" {
		return nil
	}
	return findFirst(rootOf(n), func(x *html.Node) bool { return x.Type == html.ElementNode && attr(x, "id") == id })
}

// attrElementChanged forgets an explicitly set element when its content
// attribute is set or removed (mutation.go).
func (c *Context) attrElementChanged(n *html.Node, name string) {
	if len(c.attrElements) != 0 {
		delete(c.attrElements, attrElemKey{n, name})
	}
}

func (c *Context) reflectElement(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		if el := c.attrAssociatedElement(c.thisElement(this), attrName); el != nil {
			return c.wrap(el), nil
		}
		return js.Null, nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if v.IsNull() || v.IsUndefined() {
			c.removeAttribute(n, attrName)
			return nil
		}
		el := c.nodeArg(v)
		if el == nil || el.Type != html.ElementNode {
			return js.TypeError("Failed to set the '" + prop + "' property: The provided value is not of type 'Element'.")
		}
		c.setAttribute(n, attrName, "")
		if c.attrElements == nil {
			c.attrElements = map[attrElemKey]*html.Node{}
		}
		c.attrElements[attrElemKey{n, attrName}] = el
		return nil
	})
}
