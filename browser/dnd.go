package browser

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// HTML drag and drop on pointer input
// (https://html.spec.whatwg.org/multipage/dnd.html#drag-and-drop-processing-model).
//
// A primary button press on a draggable node, followed by a move past the
// drag threshold, fires dragstart at the node. Unless that is canceled the
// drag takes over the pointer: the pointer event stream is suppressed
// (pointercancel), every move fires drag at the source and dragenter,
// dragleave and dragover at the node under the pointer, and the release
// fires drop at the current target (when its dragover accepted the drag)
// and dragend at the source. Targets in child frames get their events in
// their own document. As in Chromium, the current target is the element
// under the pointer, whether or not its dragenter was canceled.

// dragThreshold is how far (in CSS pixels, on either axis) the pointer has to
// move with the button down before a drag starts.
const dragThreshold = 4

type dragState struct {
	src            *Context   // document of the source node
	source         *html.Node // the source node
	ox, oy         float64    // origin of src's viewport in the input document's
	startX, startY float64    // where the button was pressed (input document coordinates)
	started        bool       // dragstart fired and was not canceled

	items   js.Value // drag data store item list ([{kind, type, data}])
	allowed string   // drag data store allowed effects state
	link    bool     // the source is a hyperlink

	immediate dragSpot // immediate user selection
	current   dragSpot // current target
	op        string   // current drag operation
}

// dragSpot is a node under the pointer, in its own document's coordinates.
type dragSpot struct {
	ctx  *Context
	n    *html.Node
	x, y float64
}

// dragSlot is where the drag of input entering c's document is kept: on
// its browsing context, so a drag goes on when the document is replaced.
func (c *Context) dragSlot() **dragState {
	if f := c.bctx(); f != nil && f.ctx == c {
		return &f.drag
	}
	return &c.drag
}

// dragSource returns the node a press on n would drag: the nearest draggable
// element (draggable="true", or an img or a hyperlink unless
// draggable="false"), but nothing inside a text control, a select or
// editable content, where a press selects instead.
func (c *Context) dragSource(n *html.Node) *html.Node {
	for p := n; p != nil; p = c.parentOrHost(p) {
		if p.Type != html.ElementNode {
			continue
		}
		if isTextLike(p) || isTag(p, "select") || c.isEditable(p) {
			return nil
		}
		switch strings.ToLower(strings.TrimSpace(attr(p, "draggable"))) {
		case "true":
			return p
		case "false":
			return nil
		}
		if isTag(p, "img") && hasAttr(p, "src") || (isTag(p, "a") || isTag(p, "area")) && hasAttr(p, "href") {
			return p
		}
	}
	return nil
}

// dragPress notes a press that may start a drag. The drag belongs to the
// document the input entered, which may be an ancestor of c's. Which node
// it drags is decided when it starts, by what is then at the press point
// (mousedown listeners may have moved things).
func (c *Context) dragPress(target *html.Node, m MouseInit, in inputRoute) {
	*in.root.dragSlot() = nil
	if m.Button != 0 {
		return
	}
	*in.root.dragSlot() = &dragState{src: c, ox: in.ox, oy: in.oy, startX: m.X + in.ox, startY: m.Y + in.oy}
}

// dragInput handles pointer input while a drag is in progress, which then
// goes to the drag-and-drop processing model instead of the page.
func (c *Context) dragInput(kind string, m MouseInit) bool {
	d := *c.dragSlot()
	if d == nil || !d.started {
		return false
	}
	switch kind {
	case "mouseMoved":
		c.dragIterate(m)
	case "mouseReleased":
		c.dragEnd(m, false)
	}
	return true
}

// dragMoved starts the drag once a move with the button down passes the
// threshold.
func (c *Context) dragMoved(m MouseInit) {
	d := *c.dragSlot()
	if d == nil || d.started {
		return
	}
	if math.Abs(m.X-d.startX) <= dragThreshold && math.Abs(m.Y-d.startY) <= dragThreshold {
		return
	}
	if !c.startDrag(m) {
		*c.dragSlot() = nil
		return
	}
	if c.page.interceptDrags {
		c.page.emit(d.startEvent())
		return // (DragEvent drags on)
	}
	c.dragIterate(m)
}

// InterceptDrags has the drags that mouse input starts reported
// (DragStartEvent) and left to DragEvent, as CDP's Input.setInterceptDrags
// does. It is for the event loop.
func (p *Page) InterceptDrags(on bool) { p.interceptDrags = on }

// DragEvent moves a drag that was intercepted to m ("dragEnter",
// "dragOver"), ends it there ("drop") or cancels it ("dragCancel").
func (c *Context) DragEvent(kind string, m MouseInit) {
	if d := *c.dragSlot(); d == nil || !d.started {
		return
	}
	switch kind {
	case "dragEnter":
		c.dragTo(m, false)
	case "dragOver":
		c.dragIterate(m)
	case "drop":
		c.dragIterate(m)
		c.dragEnd(m, false)
	case "dragCancel":
		c.cancelDrag()
	}
}

// startEvent reports what the drag carries.
func (d *dragState) startEvent() DragStartEvent {
	e := DragStartEvent{Operations: map[string]int{"none": 0, "copy": 1, "link": 2, "copyLink": 3, "move": 16,
		"copyMove": 17, "linkMove": 18, "all": 19, "uninitialized": -1}[d.allowed]}
	o, ok := asObj(d.items)
	n, ok2 := arrayLen(o)
	if !ok || !ok2 {
		return e
	}
	for i := range n {
		if it, ok := asObj(jsGet(o, strconv.Itoa(i))); ok {
			if k, _ := stringOf(jsGet(it, "kind")); k == "string" {
				typ, _ := stringOf(jsGet(it, "type"))
				data, _ := stringOf(jsGet(it, "data"))
				e.Items = append(e.Items, DragItem{typ, data})
			}
		}
	}
	return e
}

func (c *Context) startDrag(m MouseInit) bool {
	d := *c.dragSlot()
	sc := d.src
	if sc.disposed || !sc.hasRealm() {
		return false
	}
	px, py := d.startX-d.ox, d.startY-d.oy
	hit := sc.hitTest(px, py)
	var items []map[string]any
	add := func(typ, data string) {
		items = append(items, map[string]any{"kind": "string", "type": typ, "data": data})
	}
	src, text, isSel := sc.selectionDragAt(hit, px, py)
	if !isSel {
		src = sc.dragSource(hit)
	}
	if src == nil {
		return false
	}
	d.source = src
	switch {
	case isSel:
		add("text/plain", text)
	case isTag(src, "img"):
		add("text/uri-list", sc.resolveAttrURL(src, "src"))
	case (isTag(src, "a") || isTag(src, "area")) && hasAttr(src, "href"):
		u := sc.resolveAttrURL(src, "href")
		add("text/uri-list", u)
		add("text/plain", u)
		d.link = true
	}
	if items == nil {
		items = []map[string]any{}
	}
	d.items = toValue(sc.realm(), items)
	d.allowed = "uninitialized"
	d.op = "none"
	if canceled, _ := d.fire(d.atSource(d.startX, d.startY), "dragstart", nil, "readwrite", "none", m); canceled || *c.dragSlot() != d {
		return false
	}
	d.started = true
	// The pointer event stream ends: pointercancel, then the boundary
	// events of leaving the element the pointer was over.
	sm := m
	sm.X, sm.Y = m.X-d.ox, m.Y-d.oy
	if t := sc.hovered; t != nil && sc.isConnected(t) {
		sc.fireMouse(mouseEv{typ: "pointercancel", target: t, button: -1}, sm)
		sc.boundaryEvents(t, nil, false, sm, "pointer", -1)
	}
	sc.hovered, sc.pressed = nil, nil
	sc.mouse.buttons, sc.mouse.noCompat, sc.mouse.capture = 0, false, nil
	if sc.evr != nil {
		sc.evr.pointerCapture = nil
	}
	for p := c; p != nil && p != sc; p = p.hoverDoc {
		p.pressFrame, p.pressDoc = nil, nil
	}
	return true
}

// selectionDragAt returns what a drag from a point over hit drags when the
// point is in the selection: the selected text of a text control, or of
// the document's selection, whose first text node is then the source node.
func (c *Context) selectionDragAt(hit *html.Node, x, y float64) (*html.Node, string, bool) {
	if hit == nil {
		return nil, "", false
	}
	if isTextLike(hit) {
		text := c.selectedFieldText(hit)
		return hit, text, text != ""
	}
	s := c.docSelection()
	if s.r == nil || s.r.collapsed() || !c.isConnected(s.r.start.node) {
		return nil, "", false
	}
	in := c.mouse.text.inside // (the press was: selectPress)
	for _, r := range c.rangeRects(s.r) {
		if x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h {
			in = true
			break
		}
	}
	if !in {
		return nil, "", false
	}
	var first *html.Node
	if s.r.start.node.Type == html.TextNode && s.r.start.off < len(s.r.start.node.Data) {
		first = s.r.start.node
	}
	walkRange(s.r, func(n *html.Node, contained bool) bool {
		if first == nil && n.Type == html.TextNode && n.Data != "" {
			first = n
		}
		return first == nil
	})
	if first == nil {
		first = s.r.start.node
	}
	return first, c.selectionText(s.r), true
}

// atSource is the drag source at a point of the input document.
func (d *dragState) atSource(x, y float64) dragSpot {
	return dragSpot{d.src, d.source, x - d.ox, y - d.oy}
}

// dragHit returns the node under the point, looking into child frames.
func (c *Context) dragHit(x, y float64) dragSpot {
	n := c.hitTest(x, y)
	if ch, ox, oy := c.frameDoc(n); ch != nil {
		if sp := ch.dragHit(x-ox, y-oy); sp.n != nil {
			return sp
		}
	}
	return dragSpot{c, n, x, y}
}

// dragIterate runs one iteration of the processing model at the pointer's
// position.
func (c *Context) dragIterate(m MouseInit) { c.dragTo(m, true) }

// dragTo is dragIterate; without over it only enters what is there.
func (c *Context) dragTo(m MouseInit, over bool) {
	d := *c.dragSlot()
	if canceled, _ := d.fire(d.atSource(m.X, m.Y), "drag", nil, "protected", "none", m); canceled {
		d.op = "none"
		return
	}
	if *c.dragSlot() != d {
		return
	}
	hit := c.dragHit(m.X, m.Y)
	if hit.n != d.immediate.n {
		prev := d.current
		d.immediate = hit
		d.fire(hit, "dragenter", sameDoc(prev, hit), "protected", d.initialDropEffect(), m)
		d.current = hit
		if prev.n != nil && prev.n != hit.n {
			if prev.ctx == hit.ctx {
				prev.x, prev.y = hit.x, hit.y
			}
			d.fire(prev, "dragleave", sameDoc(hit, prev), "protected", "none", m)
		}
	}
	d.current = hit
	if hit.n == nil {
		d.op = "none"
		return
	}
	if !over {
		return
	}
	canceled, eff := d.fire(hit, "dragover", nil, "protected", d.initialDropEffect(), m)
	switch {
	case canceled:
		d.op = dragOperation(d.allowed, eff)
	case d.acceptsText(hit):
		d.op = dragOperation(d.allowed, "copy")
		if d.op == "none" {
			d.op = dragOperation(d.allowed, "move")
		}
	default:
		d.op = "none"
	}
}

// dragEnd ends the drag: the release drops on the current target when its
// dragover accepted the drag; cancel (Escape) never drops.
func (c *Context) dragEnd(m MouseInit, cancel bool) {
	d := *c.dragSlot()
	*c.dragSlot() = nil
	if d == nil || !d.started {
		return
	}
	if cancel {
		d.op = "none"
	}
	cur := d.current
	if sp := c.dragHit(m.X, m.Y); sp.n == cur.n {
		cur = sp
	}
	if cur.n != nil && d.op != "none" {
		canceled, eff := d.fire(cur, "drop", nil, "readonly", d.op, m)
		if canceled {
			d.op = eff
		} else if d.acceptsText(cur) {
			s, _ := d.text()
			cur.ctx.dropText(cur.n, s)
		}
	} else if cur.n != nil {
		d.fire(cur, "dragleave", nil, "protected", "none", m)
	}
	m.Buttons = 0
	d.fire(d.atSource(m.X, m.Y), "dragend", nil, "protected", d.op, m)
}

// cancelDrag cancels a drag in progress (the Escape key).
func (c *Context) cancelDrag() bool {
	if d := *c.dragSlot(); d != nil && d.started {
		c.dragEnd(MouseInit{X: d.current.x, Y: d.current.y}, true)
		return true
	}
	return false
}

func sameDoc(a, b dragSpot) *html.Node {
	if a.ctx == b.ctx {
		return a.n
	}
	return nil
}

// initialDropEffect is dropEffect at the start of dragenter and dragover,
// from effectAllowed.
func (d *dragState) initialDropEffect() string {
	switch d.allowed {
	case "none":
		return "none"
	case "copy", "copyLink", "copyMove", "all":
		return "copy"
	case "link", "linkMove":
		return "link"
	case "move":
		return "move"
	}
	if d.link {
		return "link"
	}
	return "copy"
}

// dragOperation is the drag operation a dropEffect selects under
// effectAllowed.
func dragOperation(allowed, effect string) string {
	ok := func(list ...string) bool {
		for _, s := range list {
			if allowed == s {
				return true
			}
		}
		return false
	}
	switch {
	case effect == "copy" && ok("uninitialized", "copy", "copyLink", "copyMove", "all"):
		return "copy"
	case effect == "link" && ok("uninitialized", "link", "copyLink", "linkMove", "all"):
		return "link"
	case effect == "move" && ok("uninitialized", "move", "copyMove", "linkMove", "all"):
		return "move"
	}
	return "none"
}

// text returns the drag data store's text/plain item, if any.
func (d *dragState) text() (string, bool) {
	o, ok := asObj(d.items)
	n, ok2 := arrayLen(o)
	if !ok || !ok2 {
		return "", false
	}
	for i := range n {
		e, ok := asObj(jsGet(o, strconv.Itoa(i)))
		if !ok {
			continue
		}
		k, _ := stringOf(jsGet(e, "kind"))
		t, _ := stringOf(jsGet(e, "type"))
		if k == "string" && t == "text/plain" {
			return stringOf(jsGet(e, "data"))
		}
	}
	return "", false
}

// acceptsText reports whether the target takes a text drop by default: an
// editable text control or editable content, with text being dragged.
func (d *dragState) acceptsText(sp dragSpot) bool {
	if sp.n == nil || sp.ctx == nil {
		return false
	}
	if _, ok := d.text(); !ok {
		return false
	}
	c := sp.ctx
	if isTextLike(sp.n) {
		return !c.isDisabled(sp.n) && !hasAttr(sp.n, "readonly")
	}
	return c.isEditable(sp.n)
}

// dropText inserts dropped text where it was dropped: at the end of a text
// control, or at the end of the editable element.
func (c *Context) dropText(n *html.Node, s string) {
	if n == nil || !c.isConnected(n) {
		return
	}
	c.focus(n)
	if c.focused != n && !c.isEditable(n) {
		return
	}
	c.InsertText(s)
}

// fire fires a drag-and-drop event at sp with a new DataTransfer in sp's
// document over the drag data store, in the given store mode. It returns
// whether the event was canceled and dataTransfer.dropEffect afterwards; a
// dragstart also takes the store's items and effectAllowed back.
func (d *dragState) fire(sp dragSpot, typ string, related *html.Node, mode, dropEffect string, m MouseInit) (bool, string) {
	c := sp.ctx
	if c == nil || c.disposed || !c.hasRealm() || sp.n == nil {
		return false, dropEffect
	}
	mk, ok1 := assertFunction(jsGet(c.native(), "dragTransfer"))
	done, ok2 := assertFunction(jsGet(c.native(), "dragTransferDone"))
	if !ok1 || !ok2 {
		return false, dropEffect
	}
	dt, err := mk(js.Undefined, js.Str(mode), d.items, js.Str(d.allowed), js.Str(dropEffect))
	if err != nil {
		return false, dropEffect
	}
	m.X, m.Y = sp.x, sp.y
	ev := c.newMouseEvent(mouseEv{typ: typ, target: sp.n, related: related, button: m.Button}, m)
	es := c.events.Get(ev)
	es.fields["dataTransfer"] = dt
	notCanceled := c.dispatch(c.wrap(sp.n).Object(), ev)
	eff := dropEffect
	if out, err := done(js.Undefined, dt); err == nil {
		if o, ok := asObj(out); ok {
			if s, ok := stringOf(jsGet(o, "dropEffect")); ok {
				eff = s
			}
			if typ == "dragstart" {
				d.items = jsGet(o, "items")
				if s, ok := stringOf(jsGet(o, "allowed")); ok {
					d.allowed = s
				}
			}
		}
	}
	return !notCanceled, eff
}
