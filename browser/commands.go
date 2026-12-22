package browser

// Invoker commands: a <button commandfor=id command=...> fires a
// CommandEvent at its target when activated, then runs the built-in
// commands for popovers (toggle-popover, show-popover, hide-popover) and
// dialogs (show-modal, close, request-close). A custom command (--name)
// only fires the event. These are the commands Chrome supports.

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// commandKeywords are the built-in commands.
var commandKeywords = map[string]bool{"toggle-popover": true, "show-popover": true, "hide-popover": true,
	"show-modal": true, "close": true, "request-close": true}

// buttonCommand is a button's command state: a built-in keyword, a custom
// command (--name, as written), or "" (unknown).
func buttonCommand(n *html.Node) string {
	v := attr(n, "command")
	if strings.HasPrefix(v, "--") {
		return v
	}
	if k := strings.ToLower(v); commandKeywords[k] {
		return k
	}
	return ""
}

// installButtonCommands defines HTMLButtonElement's command and
// commandForElement, and its type, whose missing default depends on
// commandfor (buttonType).
func (c *Context) installButtonCommands(btn *class) {
	btn.accessor("command", func(this js.Value) (js.Value, error) {
		return js.Str(buttonCommand(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "command", toStr(v))
		return nil
	})
	c.reflectElement(btn, "commandForElement", "commandfor") // popover.go
	btn.accessor("type", func(this js.Value) (js.Value, error) {
		return js.Str(buttonType(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "type", toStr(v))
		return nil
	})
}

// isShadowHostOf reports whether host hosts a shadow tree n is in
// (directly or through nested shadow trees).
func (c *Context) isShadowHostOf(host, n *html.Node) bool {
	for h := c.shadowHosts.get(rootOf(n)); h != nil; h = c.shadowHosts.get(rootOf(h)) {
		if h == host {
			return true
		}
	}
	return false
}

// autoTypeInForm reports whether a button with no valid type (the auto
// state) has a form owner: Chrome's activation then does nothing, so a
// command invoker left in a form neither submits nor runs its command.
func (c *Context) autoTypeInForm(n *html.Node) bool {
	switch strings.ToLower(attr(n, "type")) {
	case "submit", "reset", "button":
		return false
	}
	return buttonType(n) == "button" && c.formOwner(n) != nil
}

// runCommand is the command part of a button's activation behavior: it
// reports whether the button has a commandfor target (the popover target
// attribute's behavior then doesn't run).
func (c *Context) runCommand(button *html.Node) bool {
	target := c.attrAssociatedElement(button, "commandfor")
	if target == nil {
		return false
	}
	command := buttonCommand(button)
	if command == "" {
		return true
	}
	custom := strings.HasPrefix(command, "--")
	isPopover := popoverMode(target) != ""
	isDialog := isTag(target, "dialog")
	// popover commands are valid for any element (any can become a
	// popover), dialog commands for a dialog, as in Chrome
	if dialogCommand := command == "show-modal" || command == "close" || command == "request-close"; dialogCommand && !isDialog ||
		!custom && target.Namespace != "" {
		return true
	}
	ev := c.newEventObject("CommandEvent", "command", false, true)
	// composed, unless the target is a shadow host of the button (the
	// event then stays in the target's tree, as in Chrome)
	c.events.Get(ev).composed = !c.isShadowHostOf(target, button)
	c.setEventField(ev, "command", command)
	c.setEventField(ev, "source", c.wrap(button))
	if !c.dispatch(c.wrap(target).Object(), ev) || !c.isConnected(target) || custom {
		return true
	}
	showing := isPopover && c.popoverShowing(target)
	switch command {
	case "hide-popover":
		if showing {
			c.hidePopoverFrom(target, true, false, button)
		}
	case "toggle-popover":
		if showing {
			c.hidePopoverFrom(target, true, false, button)
		} else if c.checkPopoverValidity(target, false, false) {
			c.showPopover(target, false, button)
		}
	case "show-popover":
		if !showing && c.checkPopoverValidity(target, false, false) {
			c.showPopover(target, false, button)
		}
	case "show-modal":
		if !hasAttr(target, "open") && !c.selPopoverOpen(target) {
			c.showDialog(target, true, button)
		}
	case "close", "request-close":
		if !hasAttr(target, "open") {
			break
		}
		var result *string
		if v, ok := getAttr(button, "value"); ok {
			result = &v
		}
		if command == "request-close" {
			c.requestCloseDialog(target, result)
		} else {
			c.closeDialog(target, result, button)
		}
	}
	return true
}
