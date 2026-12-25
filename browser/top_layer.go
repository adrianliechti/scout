package browser

import (
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// The top layer (css-position-4 §3): modal dialogs and showing popovers,
// in the order they came to it. layout/toplayer.go lays them out.

// addToTopLayer puts n on top of the top layer.
func (c *Context) addToTopLayer(n *html.Node) {
	c.dropFromTopLayer(n)
	c.sel.topLayer = append(c.sel.topLayer, n)
	c.topLayerChanged(n)
}

// dropFromTopLayer takes n out of the top layer.
func (c *Context) dropFromTopLayer(n *html.Node) {
	if i := slices.Index(c.sel.topLayer, n); i >= 0 {
		c.sel.topLayer = without(c.sel.topLayer, i)
		c.topLayerChanged(n)
	}
}

func (c *Context) topLayerChanged(n *html.Node) {
	c.elemStateVersion++
	c.lyBump(false, n) // (its box has another parent)
}

func (c *Context) inTopLayer(n *html.Node) bool {
	return len(c.sel.topLayer) > 0 && slices.Contains(c.sel.topLayer, n)
}

// topLayerRemoved takes what left the document with a removed subtree out
// of the top layer: popovers hide and dialogs stop being modal, without
// events.
func (c *Context) topLayerRemoved() {
	for _, n := range slices.Clone(c.sel.topLayer) {
		if c.isConnected(n) {
			continue
		}
		if slices.ContainsFunc(c.fullscreen.stack, func(e fullscreenEntry) bool { return e.node == n }) {
			c.ExitFullscreen()
		}
		if st := c.sel.popovers.get(n); st != nil && st.showing {
			c.popoverSetHidden(n, st)
		}
		c.setElemFlag(n, elemFlagModal, false)
		c.dropFromTopLayer(n)
	}
	for _, d := range slices.Clone(c.sel.openDialogs) {
		if !c.isConnected(d) {
			c.dialogClosed(d)
		}
	}
}

// TopLayer implements layout.TopLayer.
func (s *lyStyler) TopLayer() []*html.Node {
	var out []*html.Node
	for _, n := range s.c.sel.topLayer {
		if s.c.isRendered(n) {
			out = append(out, n)
		}
	}
	return out
}

var _ layout.TopLayer = (*lyStyler)(nil)

// topModal returns the topmost modal dialog, outside which the document is
// inert, or nil.
func (c *Context) topModal() *html.Node {
	for i := len(c.sel.topLayer) - 1; i >= 0; i-- {
		if n := c.sel.topLayer[i]; c.selIsModal(n) {
			return n
		}
	}
	return nil
}

// lightDismiss closes what a person's press and release of a pointer on
// target outside it closes: popovers (HTML's "light dismiss open
// popovers") and dialogs with closedby=any. It returns the dialog closed.
func (c *Context) lightDismiss(target *html.Node, m MouseInit, down bool) (closed *html.Node) {
	if m.Button != 0 || c.disposed || target == nil {
		return nil
	}
	if len(c.sel.autoPopovers)+len(c.sel.hintPopovers) > 0 || c.sel.pressedPopover != nil {
		p := c.clickedPopover(target)
		if down {
			c.sel.pressedPopover = p
		} else {
			same := p == c.sel.pressedPopover
			c.sel.pressedPopover = nil
			if same {
				c.hidePopoversUntil(p, false, true)
			}
		}
	} else if down {
		c.sel.pressedPopover = nil
	}
	if len(c.sel.openDialogs) == 0 {
		c.sel.pressedDialog = nil
		return nil
	}
	var d *html.Node
	backdrop := false
	if c.selIsModal(target) {
		b := c.box(target)
		backdrop = m.X < b.x || m.Y < b.y || m.X >= b.x+b.w || m.Y >= b.y+b.h
	}
	if !backdrop {
		for n := target; n != nil; n = c.selFlatParent(n) {
			if isTag(n, "dialog") && hasAttr(n, "open") {
				d = n
				break
			}
		}
	}
	if down {
		c.sel.pressedDialog = d
		return nil
	}
	same := d == c.sel.pressedDialog
	c.sel.pressedDialog = nil
	if top := c.sel.openDialogs[len(c.sel.openDialogs)-1]; same && d != top && c.dialogClosedBy(top) == "any" {
		c.requestCloseDialog(top, nil)
		if !hasAttr(top, "open") {
			return top
		}
	}
	return nil
}

// flatContains reports whether n is a flat-tree inclusive descendant of a.
func (c *Context) flatContains(a, n *html.Node) bool {
	for n != nil && n != a {
		n = c.lyFlatParent(n)
	}
	return n != nil
}
