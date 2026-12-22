package webdriver

import (
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// The driver's own helper scripts (an element's rectangle, an XPath
// locator, the active element, clearing a control...) run in the
// document's private world (browser.Context.PrivateWorld), not in the
// page's: a page that wraps getBoundingClientRect, document.evaluate or
// the activeElement getter sees none of their calls. Scripts the client
// sends (Execute Script, script.evaluate) and Get Element Property, which
// reads what the page sees, stay in the page's world.

// helperCall calls the function fn with this = the node n (undefined if
// nil) in c's private world, which it returns: nodes in the result are
// that world's (w.NodeOf).
func helperCall(c *browser.Context, fn string, n *html.Node, args ...js.Value) (js.Value, *browser.Context, error) {
	w := c.PrivateWorld()
	this := js.Undefined
	if n != nil {
		this = w.Wrap(n)
	}
	v, err := w.CallFunction(fn, this, args...)
	return v, w, err
}

// helperEval evaluates the expression src in c's private world.
func helperEval(c *browser.Context, src string) (js.Value, *browser.Context, error) {
	w := c.PrivateWorld()
	v, err := w.Evaluate(src)
	return v, w, err
}

// activeElementOf returns the focused element of c's document.
func activeElementOf(c *browser.Context) *html.Node {
	v, w, err := helperEval(c, "document.activeElement")
	if err != nil {
		return nil
	}
	return w.NodeOf(v)
}
