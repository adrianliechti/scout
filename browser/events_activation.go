package browser

import (
	"net/http"

	"github.com/adrianliechti/scout/html"
)

// Activation behavior hooks of event dispatch (DOM §2.9): a click
// MouseEvent dispatched at an element (by the user, el.click() or a script's
// dispatchEvent) runs the activation behavior of the activation target found
// along its path. The behaviors themselves are in interaction.go (activate).

func isSVGAnchor(n *html.Node) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "svg" && n.Data == "a"
}

// handlesActivation reports whether n's activation behavior, run now,
// does something (rather than leave the click to a link around it).
func (c *Context) handlesActivation(n *html.Node) bool {
	switch {
	case isTag(n, "button", "input"):
		return c.controlActivates(n) // forms.go
	case isTag(n, "a", "area"):
		return hasAttr(n, "href")
	case isTag(n, "label"):
		return c.labelControl(n) != nil
	}
	return true
}

// hasActivationBehavior reports whether element n defines activation
// behavior.
func (c *Context) hasActivationBehavior(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	switch {
	case isTag(n, "a", "area", "button", "input", "label"):
		return true
	case isTag(n, "summary"):
		d := n.Parent
		return d != nil && isTag(d, "details") && firstChildTag(d, "summary") == n
	case isSVGAnchor(n):
		return true
	case c.hasControls(n):
		return true // (its controls: media_controls.go)
	case c.imageView != nil && n == c.imageView.img:
		return true
	}
	return false
}

// legacyPreActivation runs the legacy-pre-activation behavior of act (a
// checkbox or radio button toggles before the listeners run). It returns
// the legacy-canceled-activation behavior that undoes it, and whether the
// checkedness changed.
func (c *Context) legacyPreActivation(act *html.Node) (restore func(), changed bool) {
	if !isTag(act, "input") || !isCheckable(act) || c.isDisabled(act) {
		return nil, false
	}
	prev := c.isChecked(act)
	if inputType(act) == "checkbox" {
		prevIndet := c.indeterminate.get(act)
		c.setChecked(act, !prev)
		c.indeterminate.del(act)
		return func() {
			c.setChecked(act, prev)
			if prevIndet {
				c.indeterminate.set(act, true)
			} else {
				c.indeterminate.del(act)
			}
		}, true
	}
	if prev {
		return nil, false
	}
	var prevChecked *html.Node
	for _, o := range c.radioGroup(act) {
		if c.isChecked(o) {
			prevChecked = o
		}
	}
	c.setChecked(act, true)
	return func() {
		if prevChecked != nil {
			c.setChecked(prevChecked, true)
		} else {
			c.setChecked(act, false)
		}
	}, true
}

// runActivation runs act's activation behavior for a click whose target
// was target.
func (c *Context) runActivation(act, target *html.Node, checkedChanged bool) {
	if isTag(act, "button", "input") && c.isDisabled(act) {
		return
	}
	// an element whose activation does nothing (decided after the click's
	// listeners ran) doesn't keep the link it's in from being followed
	if link := enclosingLink(act); link != nil && !c.handlesActivation(act) {
		c.followLink(link)
		if !(isTag(act, "button") && c.runCommand(act)) && isTag(act, "button", "input") {
			c.popoverTargetActivation(act, target) // (commands.go, popover.go)
		}
		return
	}
	if isSVGAnchor(act) {
		c.followSVGLink(act)
		return
	}
	if v := c.imageView; v != nil && act == v.img {
		c.zoomImage()
		return
	}
	if isMediaElement(act) {
		// where the click was, when it was the user's
		var x, y float64
		at := false
		if e := c.clickEvent; e != nil && e.trusted {
			if cx, ok := e.fields["clientX"]; ok {
				x, y, at = toNum(cx), toNum(e.fields["clientY"]), true
			}
		}
		c.mediaControlsClick(act, x, y, at)
		return
	}
	c.activate(act, target, checkedChanged) // interaction.go
}

// followSVGLink follows an SVG <a> (href, or the SVG 1.1 xlink:href).
func (c *Context) followSVGLink(a *html.Node) {
	href, ok := svgHref(a)
	if !ok {
		return
	}
	u, err := c.resolve(href)
	if err != nil {
		return
	}
	if c.openAside(u, false, c.clickModifiers()) {
		return
	}
	c.navigateTarget(c.hyperlinkTarget(a, "target"), &navRequest{url: u, method: http.MethodGet, referrer: c.navigationReferrer(a), histIndex: -1})
}

func svgHref(a *html.Node) (string, bool) {
	href, ok := getAttr(a, "href")
	if !ok {
		for _, at := range a.Attr {
			if at.Key == "href" && at.Namespace == "xlink" {
				href, ok = at.Val, true
			}
		}
	}
	return href, ok
}
