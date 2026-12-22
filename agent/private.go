package agent

import (
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// helperCall calls the function fn with this = the node n in c's private
// world (browser.Context.PrivateWorld): the agent's own helper scripts call
// no method or getter the page replaced, and the page sees none of them.
func helperCall(c *browser.Context, fn string, n *html.Node, args ...js.Value) (js.Value, error) {
	w := c.PrivateWorld()
	return w.CallFunction(fn, w.Wrap(n), args...)
}
