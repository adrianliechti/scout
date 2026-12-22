package browser

// HTMLDialogElement: show(), showModal(), close(), requestClose() and the
// dialog focusing steps.

import (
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

// showDialog implements show() and showModal().
func (c *Context) showDialog(d *html.Node, modal bool) {
	if hasAttr(d, "open") {
		if c.hasElemFlag(d, elemFlagModal) == modal {
			return
		}
		c.throwDOM("InvalidStateError", "The dialog is already open as a "+map[bool]string{true: "non-modal", false: "modal"}[modal]+" dialog.")
	}
	if modal {
		if !c.isConnected(d) {
			c.throwDOM("InvalidStateError", "The element is not in a Document.")
		}
		if c.selPopoverOpen(d) {
			c.throwDOM("InvalidStateError", "The dialog is already open as a Popover, and therefore cannot be opened as a modal dialog.")
		}
	}
	c.setAttribute(d, "open", "")
	if modal {
		c.setElemFlag(d, elemFlagModal, true) // :modal (selector.go)
	}
	hs := c.hstate()
	hs.dialogFocus.set(d, c.focused)
	c.focusTo(c.dialogFocusDelegate(d), true)
}

// closeDialog implements "close the dialog" with an optional result.
func (c *Context) closeDialog(d *html.Node, result *string) {
	if !hasAttr(d, "open") {
		return
	}
	wasModal := c.hasElemFlag(d, elemFlagModal)
	c.removeAttribute(d, "open")
	c.setElemFlag(d, elemFlagModal, false)
	if result != nil {
		c.dialogReturn.set(d, *result)
	}
	hs := c.hstate()
	if prev, ok := hs.dialogFocus.lookup(d); ok {
		hs.dialogFocus.del(d)
		within := c.focused != nil && (c.focused == d || isShadowIncludingAncestor(c, d, c.focused))
		if prev != nil && (wasModal || within) {
			c.focusTo(prev, false)
		}
	}
	c.queueTask(0, func() {
		c.fire(d, "close", false, false)
	})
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
		c.showDialog(c.thisElement(call.This()), false)
		return js.Undefined, nil
	})
	dialog.method("showModal", func(call *js.Call) (js.Value, error) {
		c.showDialog(c.thisElement(call.This()), true)
		return js.Undefined, nil
	})
	closeWith := func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		var result *string
		if v := call.Arg(0); !v.IsUndefined() {
			s := toStr(v)
			result = &s
		}
		c.closeDialog(n, result)
		return js.Undefined, nil
	}
	dialog.method("close", closeWith)
	dialog.method("requestClose", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if !hasAttr(n, "open") {
			return js.Undefined, nil
		}
		if !c.fire(n, "cancel", false, true) {
			return js.Undefined, nil
		}
		return closeWith(call)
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
	if !c.isConnected(n) || c.isDisabled(n) || c.inertAttr(n) || !isTag(n, "area") && !c.isRendered(n) {
		c.blur()
	}
}
