package browser

// HTMLDialogElement: show(), showModal(), close(), requestClose() and the
// dialog focusing steps.

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// dialogFocusDelegate returns the element the dialog focusing steps focus:
// the first focusable descendant with autofocus, else the first focusable
// descendant, else the dialog itself.
func (c *Context) dialogFocusDelegate(d *html.Node) *html.Node {
	var auto, first *html.Node
	walkDescendants(d, func(x *html.Node) bool {
		if auto != nil || x.Type != html.ElementNode {
			return false
		}
		if x != d && isTag(x, "dialog") {
			return false
		}
		if c.isFocusable(x) {
			if hasAttr(x, "autofocus") {
				auto = x
				return false
			}
			if first == nil {
				first = x
			}
		}
		return true
	})
	switch {
	case auto != nil:
		return auto
	case first != nil:
		return first
	}
	return d
}

// showDialog implements show() and showModal() (for source, a button, or
// nil).
func (c *Context) showDialog(d *html.Node, modal bool, source *html.Node) {
	check := func() bool {
		if hasAttr(d, "open") {
			if c.hasElemFlag(d, elemFlagModal) != modal {
				c.throwDOM("InvalidStateError", "The dialog is already open as a "+map[bool]string{true: "non-modal", false: "modal"}[modal]+" dialog.")
			}
			return false
		}
		if modal {
			if !c.isConnected(d) {
				c.throwDOM("InvalidStateError", "The element is not in a Document.")
			}
			if c.selPopoverOpen(d) {
				c.throwDOM("InvalidStateError", "The dialog is already open as a Popover, and therefore cannot be opened as a modal dialog.")
			}
		}
		return true
	}
	if !check() || !c.firePopoverBeforeToggle(d, "closed", "open", true, source) || !check() {
		return
	}
	c.queuePopoverToggle(d, "closed", "open", source)
	c.setAttribute(d, "open", "")
	hs := c.hstate()
	hs.dialogFocus.set(d, c.focused)
	if modal {
		c.setElemFlag(d, elemFlagModal, true) // :modal (selector.go)
		c.addToTopLayer(d)
	}
	c.sel.openDialogs = append(c.sel.openDialogs, d)
	w := &closeWatcher{
		cancel:  func(canPrevent bool) bool { return c.fire(d, "cancel", false, canPrevent) },
		close:   func() { c.closeDialog(d, c.dialogResult, nil) },
		enabled: func() bool { return c.dialogClosedBy(d) != "none" || c.dialogAsked == d },
	}
	hs.dialogWatchers.set(d, w)
	c.openCloseWatcher(w)
	c.hidePopoversUntil(c.popoverAncestor(d, c.sel.autoPopovers, source, false), false, true)
	c.focusTo(c.dialogFocusDelegate(d), true)
}

// closeDialog implements "close the dialog" with an optional result.
func (c *Context) closeDialog(d *html.Node, result *string, source *html.Node) {
	if !hasAttr(d, "open") {
		return
	}
	c.firePopoverBeforeToggle(d, "open", "closed", false, source)
	if !hasAttr(d, "open") {
		return
	}
	c.queuePopoverToggle(d, "open", "closed", source)
	wasModal := c.hasElemFlag(d, elemFlagModal)
	c.removeAttribute(d, "open")
	c.setElemFlag(d, elemFlagModal, false)
	c.dropFromTopLayer(d)
	c.dialogClosed(d)
	if result != nil {
		c.dialogReturn.set(d, *result)
	}
	hs := c.hstate()
	if prev, ok := hs.dialogFocus.lookup(d); ok {
		hs.dialogFocus.del(d)
		within := c.focused != nil && (c.focused == d || isShadowIncludingAncestor(c, d, c.focused))
		if wasModal || within {
			if prev != nil {
				c.focusTo(prev, false)
			} else if wasModal && within {
				c.blur()
			}
		}
	}
	c.queueTask(0, func() {
		c.fire(d, "close", false, false)
	})
}

// dialogClosed forgets the state of an open dialog.
func (c *Context) dialogClosed(d *html.Node) {
	if i := slices.Index(c.sel.openDialogs, d); i >= 0 {
		c.sel.openDialogs = without(c.sel.openDialogs, i)
	}
	hs := c.hstate()
	c.sel.watchers.destroy(hs.dialogWatchers.get(d))
	hs.dialogWatchers.del(d)
}

// dialogClosedBy is the computed state of a dialog's closedby attribute:
// "any", "closerequest" or "none".
func (c *Context) dialogClosedBy(d *html.Node) string {
	switch v := strings.ToLower(attr(d, "closedby")); v {
	case "any", "closerequest", "none":
		return v
	}
	if hasAttr(d, "open") && c.selIsModal(d) {
		return "closerequest"
	}
	return "none"
}

// requestCloseDialog implements requestClose(): the dialog closes unless
// its cancel event is prevented.
func (c *Context) requestCloseDialog(d *html.Node, result *string) {
	if !hasAttr(d, "open") {
		return
	}
	w := c.hstate().dialogWatchers.get(d)
	if !c.sel.watchers.active(w) { // (opened by its attribute)
		if c.fire(d, "cancel", false, true) {
			c.closeDialog(d, result, nil)
		}
		return
	}
	asked, was := c.dialogAsked, c.dialogResult
	c.dialogAsked, c.dialogResult = d, result
	c.requestClose(w, false)
	c.dialogAsked, c.dialogResult = asked, was
}

// isShadowIncludingAncestor reports whether a is a shadow-including
// ancestor of n.
func isShadowIncludingAncestor(c *Context, a, n *html.Node) bool {
	for p := n; p != nil; {
		if p == a {
			return true
		}
		if p.Parent == nil {
			p = c.shadowHosts.get(p)
		} else {
			p = p.Parent
		}
	}
	return false
}

func (c *Context) installHTMLDialog(dialog *class) {
	dialog.accessor("returnValue", func(this js.Value) (js.Value, error) {
		return js.Str(c.dialogReturn.get(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.dialogReturn.set(c.thisElement(this), toStr(v))
		return nil
	})
	dialog.method("show", func(call *js.Call) (js.Value, error) {
		c.showDialog(c.thisElement(call.This()), false, nil)
		return js.Undefined, nil
	})
	dialog.method("showModal", func(call *js.Call) (js.Value, error) {
		c.showDialog(c.thisElement(call.This()), true, nil)
		return js.Undefined, nil
	})
	closing := func(name string, do func(*html.Node, *string)) {
		dialog.method(name, func(call *js.Call) (js.Value, error) {
			n := c.thisElement(call.This())
			var result *string
			if v := call.Arg(0); !v.IsUndefined() {
				s := toStr(v)
				result = &s
			}
			do(n, result)
			return js.Undefined, nil
		})
	}
	closing("close", func(n *html.Node, result *string) { c.closeDialog(n, result, nil) })
	closing("requestClose", c.requestCloseDialog)
	dialog.accessor("closedBy", func(this js.Value) (js.Value, error) {
		return js.Str(c.dialogClosedBy(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "closedby", toStr(v))
		return nil
	})
}

// focusFixup is the focus fixup rule of the rendering update: focus left on
// an element that stopped being focusable (removed, disabled, no longer
// rendered, as in a closed dialog) moves to the viewport.
func (c *Context) focusFixup() {
	n := c.focused
	if n == nil || n.Type != html.ElementNode {
		return
	}
	if !c.isConnected(n) || c.isDisabled(n) || c.inertAttr(n) || !isTag(n, "area") && !c.isRendered(n) ||
		hasAttr(n, "contenteditable") && !c.isFocusable(n) {
		c.blur()
	}
}
