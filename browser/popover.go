package browser

// The popover API (HTML §6.12): the popover attribute, showPopover(),
// hidePopover(), togglePopover(), popovertarget invokers and the
// :popover-open state (selector.go reads it via selPopoverOpen).

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// popoverState is a popover element's visibility state.
type popoverState struct {
	showing  bool
	mode     string // the popover attribute's state it opened in
	invoker  *html.Node
	toggling bool          // the "popover showing or hiding" flag
	previous *html.Node    // what had the focus, to give it back
	watcher  *closeWatcher // (close_watcher.go)

	toggle toggleTask
}

type toggleTask struct {
	id       int
	oldState string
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
	st := c.sel.popovers.get(n)
	if st == nil {
		st = &popoverState{}
		c.sel.popovers.set(n, st)
	}
	return st
}

// popoverShowing reports whether n's popover visibility state is showing.
func (c *Context) popoverShowing(n *html.Node) bool {
	st := c.sel.popovers.get(n)
	return st != nil && st.showing
}

// popoverSetHidden makes n a hidden popover: out of the top layer and of
// the lists of the open ones.
func (c *Context) popoverSetHidden(n *html.Node, st *popoverState) {
	st.showing = false
	st.invoker = nil
	c.sel.watchers.destroy(st.watcher)
	st.watcher = nil
	for _, l := range [...]*[]*html.Node{&c.sel.autoPopovers, &c.sel.hintPopovers} {
		if i := slices.Index(*l, n); i >= 0 {
			*l = without(*l, i)
		}
	}
	c.dropFromTopLayer(n)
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
	c.queueToggle(&c.popoverStateOf(n).toggle, n, oldState, newState, source)
}

// Keep the first old state and last new state, and replace any pending
// task in the queue. A details element can itself also be a popover.
func (c *Context) queueToggle(task *toggleTask, n *html.Node, oldState, newState string, source *html.Node) {
	if task.id != 0 {
		oldState = task.oldState
		c.clearTimer(task.id)
	}
	task.oldState = oldState
	task.id = c.queueTask(0, func() {
		task.id = 0
		ev := c.newEventObject("ToggleEvent", "toggle", false, false)
		c.setEventField(ev, "oldState", oldState)
		c.setEventField(ev, "newState", newState)
		if source != nil {
			c.setEventField(ev, "source", c.wrap(source))
		}
		c.dispatch(c.wrap(n).Object(), ev)
	})
}

// popoverAttrChanged hides a showing popover whose popover attribute got
// another state.
func (c *Context) popoverAttrChanged(n *html.Node) {
	if st := c.sel.popovers.get(n); st != nil && st.showing && st.mode != popoverMode(n) {
		c.hideShownPopover(n, st, true, true, nil)
	}
}

// openPopoverOf returns the nearest inclusive ancestor of n that is an open
// auto or hint popover, or nil.
func (c *Context) openPopoverOf(n *html.Node) *html.Node {
	for ; n != nil; n = c.selFlatParent(n) {
		if st := c.sel.popovers.get(n); st != nil && st.showing && st.mode != "manual" {
			return n
		}
	}
	return nil
}

// clickedPopover returns the topmost open popover that a press on n is in,
// or on the button of (HTML's "topmost clicked popover").
func (c *Context) clickedPopover(n *html.Node) *html.Node {
	in := c.openPopoverOf(n)
	var of *html.Node
	for x := n; x != nil && of == nil; x = c.selFlatParent(x) {
		if p := c.popoverTargetElement(x); p != nil && c.popoverShowing(p) && c.sel.popovers.get(p).mode != "manual" {
			of = p
		}
	}
	position := func(p *html.Node) int {
		if i := slices.Index(c.sel.hintPopovers, p); i >= 0 {
			return len(c.sel.autoPopovers) + i
		}
		return slices.Index(c.sel.autoPopovers, p)
	}
	if of != nil && (in == nil || position(of) > position(in)) {
		return of
	}
	return in
}

// popoverAncestor returns the topmost popover of list that n is nested in:
// one that has it, or that has its invoker (HTML's "topmost popover
// ancestor").
func (c *Context) popoverAncestor(n *html.Node, list []*html.Node, source *html.Node, auto bool) *html.Node {
	best := -1
	check := func(x *html.Node) {
		for {
			p := c.openPopoverOf(x)
			i := slices.Index(list, p)
			if p == nil || i < 0 {
				return
			}
			if !auto || c.sel.popovers.get(p).mode == "auto" {
				best = max(best, i)
				return
			}
			x = c.selFlatParent(p)
		}
	}
	check(c.selFlatParent(n))
	check(source)
	if best < 0 {
		return nil
	}
	return list[best]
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
	mode, restore := popoverMode(n), false
	if mode != "manual" {
		list := &c.sel.autoPopovers
		in := c.popoverAncestor(n, c.sel.autoPopovers, invoker, true)
		if mode == "auto" {
			c.hidePopoverList(&c.sel.hintPopovers, nil, false, !nested)
			c.hidePopoversUntil(in, false, !nested)
		} else if hint := c.popoverAncestor(n, c.sel.hintPopovers, invoker, false); hint != nil {
			c.hidePopoversUntil(hint, false, !nested)
			list = &c.sel.hintPopovers
		} else {
			c.hidePopoverList(&c.sel.hintPopovers, nil, false, !nested)
			if in != nil {
				c.hidePopoversUntil(in, false, !nested)
			} else {
				list = &c.sel.hintPopovers
			}
		}
		if popoverMode(n) != mode {
			if throw {
				c.throwDOM("InvalidStateError", "The value of the popover attribute was changed while hiding the popover.")
			}
			return
		}
		if !c.checkPopoverValidity(n, false, throw) {
			return
		}
		restore = len(c.sel.autoPopovers)+len(c.sel.hintPopovers) == 0
		*list = append(*list, n)
		st.watcher = &closeWatcher{close: func() { c.hideShownPopover(n, st, true, true, nil) }}
		c.openCloseWatcher(st.watcher)
	}
	focused := c.focused
	st.showing, st.mode, st.invoker, st.previous = true, mode, invoker, nil
	c.addToTopLayer(n)
	c.focusPopover(n)
	if restore && popoverMode(n) != "" {
		st.previous = focused
	}
	c.queuePopoverToggle(n, "closed", "open", invoker)
}

// focusPopover implements the "popover focusing steps": only what asks for
// the focus gets it.
func (c *Context) focusPopover(n *html.Node) {
	if isTag(n, "dialog") {
		c.focusTo(c.dialogFocusDelegate(n), focusHow{force: true})
		return
	}
	if hasAttr(n, "autofocus") {
		c.Focus(n)
		return
	}
	var auto *html.Node
	walkDescendants(n, func(x *html.Node) bool {
		if auto != nil || isTag(x, "dialog") || popoverMode(x) != "" {
			return false
		}
		if x.Type == html.ElementNode && hasAttr(x, "autofocus") && c.isFocusable(x) {
			auto = x
		}
		return auto == nil
	})
	if auto != nil {
		c.Focus(auto)
	}
}

// hidePopoversUntil implements "hide all popovers until" p, nil: all.
func (c *Context) hidePopoversUntil(p *html.Node, restore, events bool) {
	if p != nil && slices.Contains(c.sel.hintPopovers, p) {
		c.hidePopoverList(&c.sel.hintPopovers, p, restore, events)
		return
	}
	c.hidePopoverList(&c.sel.hintPopovers, nil, restore, events)
	if p == nil || slices.Contains(c.sel.autoPopovers, p) {
		c.hidePopoverList(&c.sel.autoPopovers, p, restore, events)
	}
}

// hidePopoverList hides the popovers of a list above p, the last first.
func (c *Context) hidePopoverList(list *[]*html.Node, p *html.Node, restore, events bool) {
	for i := 0; len(*list) > 0 && (*list)[len(*list)-1] != p; i++ {
		n := (*list)[len(*list)-1]
		st := c.popoverStateOf(n)
		c.hideShownPopover(n, st, restore, events && i < 1000, nil)
		if st.showing { // (a listener's doing)
			c.popoverSetHidden(n, st)
		}
	}
}

// hidePopover implements "hide popover".
func (c *Context) hidePopover(n *html.Node, fireEvents, throw bool) {
	c.hidePopoverFrom(n, fireEvents, throw, nil)
}

// hidePopoverFrom hides a popover for source, an invoker (its toggle
// events' source), or nil.
func (c *Context) hidePopoverFrom(n *html.Node, fireEvents, throw bool, source *html.Node) {
	if c.checkPopoverValidity(n, true, throw) {
		c.hideShownPopover(n, c.popoverStateOf(n), true, fireEvents, source)
	}
}

// hideShownPopover hides a showing popover: restore gives the focus back
// if it is in the popover.
func (c *Context) hideShownPopover(n *html.Node, st *popoverState, restore, events bool, source *html.Node) {
	nested := st.toggling
	st.toggling = true
	defer func() {
		if !nested {
			st.toggling = false
		}
	}()
	events = events && !nested
	if st.mode != "manual" {
		c.hidePopoversUntil(n, restore, events) // those opened after it
		if !st.showing {
			return
		}
	}
	if events {
		c.firePopoverBeforeToggle(n, "open", "closed", false, source)
		if !st.showing {
			return
		}
		if st.mode != "manual" {
			c.hidePopoversUntil(n, restore, false)
			if !st.showing {
				return
			}
		}
	}
	previous := st.previous
	st.previous = nil
	c.popoverSetHidden(n, st)
	if events {
		c.queuePopoverToggle(n, "open", "closed", source)
	}
	if restore && previous != nil && c.focused != nil && c.selFlatContains(n, c.focused) {
		c.focusTo(previous, focusHow{still: true})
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
		for t := rootOf(n); t != nil; t = rootOf(c.shadowHosts.get(t)) {
			if t == r {
				return el
			}
			if c.shadowHosts.get(t) == nil {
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
	if name == "popover" {
		c.popoverAttrChanged(n)
	}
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
