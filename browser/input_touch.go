package browser

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// A completed single-finger tap. The window has already distinguished it
// from a scroll. The compatibility mouse events keep its original target.
type tapContact struct {
	id     int
	doc    *Context
	target *html.Node
	compat bool
}

// An overlay revealed by touchend or mousemove must not receive the
// same tap. Keep the original target even across an iframe boundary.
func (t *tapContact) hit(c *Context) *html.Node {
	if t.doc.disposed || !t.doc.isConnected(t.target) {
		return nil
	}
	if c == t.doc {
		return t.target
	}
	for f := t.doc.bctx(); f != nil; f = f.parent {
		if f.owner == c {
			return f.element
		}
	}
	return nil
}

// tapTarget finds the innermost document and the point in its viewport.
func (c *Context) tapTarget(m MouseInit) (*Context, *html.Node, MouseInit) {
	for {
		n := c.hitTest(m.X, m.Y)
		child, ox, oy := c.frameDoc(n)
		if child == nil {
			return c, n, m
		}
		m.X -= ox
		m.Y -= oy
		c = child
	}
}

// Tap delivers a single touch at viewport coordinates. A canceled touch
// suppresses compatibility mouse events and the click. A canceled
// pointerdown suppresses only the mouse events.
func (c *Context) Tap(x, y float64) {
	m := MouseInit{X: x, Y: y}
	if popup := c.page.popup; popup == nil || !popup.contains(x, y) {
		doc, n, local := c.tapTarget(m)
		if n == nil || doc.disposed {
			return
		}
		doc.realm()
		ts := doc.touchState()
		contact := &tapContact{id: ts.nextID, doc: doc, target: n}
		ts.nextID++
		local.touch = contact
		mouse, allow := doc.tapEvents(n, local)
		if !allow || c.disposed || doc.disposed || !doc.isConnected(n) {
			return
		}
		if doc.tapMediaControls(n, local) {
			return
		}
		contact.compat = true
		m.touch = contact
		if mouse {
			c.MouseEvent("mouseMoved", m)
		}
		if c.disposed || doc.disposed {
			return
		}
		// A tap that revealed a control must neither press it nor click
		// through it to the player underneath.
		if _, hit, _ := c.tapTarget(m); hit != n {
			return
		}
		if !mouse {
			local.ClickCount = 1
			doc.clickAfterRelease(n, n, partPlace{}, local)
			return
		}
	} else {
		c.MouseEvent("mouseMoved", m)
	}
	m.ClickCount = 1
	if !c.disposed {
		c.MouseEvent("mousePressed", m)
	}
	if !c.disposed {
		c.MouseEvent("mouseReleased", m)
	}
}

func (c *Context) tapEvents(n *html.Node, m MouseInit) (mouse, allow bool) {
	ts := c.touchState()
	ts.activeID = m.touch.id
	defer func() { ts.activeID, ts.capture = 0, nil }()
	m.Buttons, m.Force = 1, 1
	c.boundaryEvents(nil, n, false, m, "pointer", 0)
	if c.disposed {
		return false, false
	}
	ts.capture = n // direct manipulation has implicit pointer capture
	mouse = c.fireMouse(mouseEv{typ: "pointerdown", target: n}, m)
	if c.disposed {
		return false, false
	}
	allow = c.fireTouch("touchstart", n, m)
	if c.disposed {
		return false, false
	}
	m.Buttons, m.Force = 0, 0
	up := n
	captured := ts.capture
	if captured != nil && c.isConnected(captured) {
		up = captured
		c.fireMouse(mouseEv{typ: "gotpointercapture", target: up}, m)
	}
	c.fireMouse(mouseEv{typ: "pointerup", target: up}, m)
	ts.capture = nil
	if c.disposed {
		return false, false
	}
	if captured != nil && c.isConnected(captured) {
		c.fireMouse(mouseEv{typ: "lostpointercapture", target: captured}, m)
	}
	c.boundaryEvents(up, nil, false, m, "pointer", 0)
	if c.disposed {
		return false, false
	}
	return mouse, c.fireTouch("touchend", n, m) && allow
}

// The changed contact is present at both edges, but leaves the active
// lists on touchend. The coordinates are local to the receiving frame.
func (c *Context) fireTouch(typ string, n *html.Node, m MouseInit) bool {
	ev := c.newEventObject("TouchEvent", typ, true, true)
	es := c.events.Get(ev)
	es.composed = true
	es.fields["view"] = c.window().Value()
	es.fields["sourceCapabilities"] = js.Bool(true)
	contact := c.classes()["Touch"].instance()
	point := map[string]js.Value{
		"identifier": js.Int(0), "target": c.wrap(n), "force": js.Number(m.Force),
		"radiusX": js.Int(1), "radiusY": js.Int(1), "rotationAngle": js.Int(0),
	}
	c.setMouseCoords(&eventState{fields: point}, m.X, m.Y, false)
	c.touchState().touches.Set(contact, point)
	touches := []js.Value{contact.Value()}
	c.touchList(es, "changedTouches", touches)
	if typ == "touchstart" {
		c.touchList(es, "touches", touches)
		c.touchList(es, "targetTouches", touches)
	}
	return c.dispatch(c.wrap(n).Object(), ev)
}
