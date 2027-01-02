package devtools

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
)

// The DOM is shown to the frontend as a tree of nodes with ids, sent as the
// frontend expands it: a node's children are sent once it asks for them
// (or with the node, for an element whose only child is a short text).
// Then the Inspector keeps them up to date: DOM changes are collected by
// the documents' mutation hooks and sent a moment later, a node's new
// children, attributes or text at a time.

// domNode is a node as the frontend sees it.
type domNode struct {
	ID int `json:"id"`
	// Type is the DOM's nodeType: 1 element, 3 text, 8 comment, 9
	// document, 10 doctype, 11 document fragment (a shadow root or a
	// template's content).
	Type  int      `json:"type"`
	Name  string   `json:"name"`           // an element's local name, #text, #document, #shadow-root...
	Attrs []string `json:"attrs,omitzero"` // an element's attributes: name, value, name, value...
	Value string   `json:"value,omitzero"` // text, a comment's data, a doctype's name
	Mode  string   `json:"mode,omitzero"`  // a shadow root's: open or closed
	// ChildCount is the number of children the frontend shows: shadow
	// root, template content, a frame's document, and the children other
	// than white space.
	ChildCount int        `json:"childCount"`
	Children   []*domNode `json:"children,omitzero"` // when sent
}

type domEntry struct {
	n *html.Node
	c *browser.Context
}

// dirty flags of a node with changes to send
const (
	dirtyChildren = 1 << iota
	dirtyAttrs
	dirtyValue
)

// domState is the DOM shown to a frontend. It is used on the page's loop.
type domState struct {
	f      *Frontend
	top    *browser.Context // the document shown (nil before DOM.getDocument)
	nodes  map[int]domEntry
	ids    map[*html.Node]int
	next   int
	sent   map[*html.Node][]int // the children sent of a node, in order
	hooked map[*browser.Context]bool

	dirty    map[*html.Node]uint8
	flushing bool

	selected *html.Node // $0
	selCtx   *browser.Context
	// a node to inspect once the frontend has loaded the document
	pending *domEntry
}

func newDOMState(f *Frontend) *domState {
	d := &domState{f: f}
	d.clear()
	return d
}

func (d *domState) clear() {
	owner := d.f.in.hookOwner
	for c := range d.hooked {
		if owner[c] == d.f {
			delete(owner, c)
			if !c.Disposed() {
				c.SetMutationHook(nil)
			}
		}
	}
	d.top = nil
	d.nodes = map[int]domEntry{}
	d.ids = map[*html.Node]int{}
	d.sent = map[*html.Node][]int{}
	d.hooked = map[*browser.Context]bool{}
	d.dirty = map[*html.Node]uint8{}
	d.selected, d.selCtx = nil, nil
}

// reset forgets the DOM shown and unhooks the documents.
func (d *domState) reset() { d.clear() }

func (d *domState) register(n *html.Node, c *browser.Context) int {
	if id, ok := d.ids[n]; ok {
		return id
	}
	d.next++
	d.ids[n] = d.next
	d.nodes[d.next] = domEntry{n, c}
	return d.next
}

func (d *domState) unregister(n *html.Node, c *browser.Context) {
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		id, ok := d.ids[n]
		if !ok {
			return
		}
		delete(d.ids, n)
		delete(d.nodes, id)
		delete(d.sent, n)
		delete(d.dirty, n)
		for _, k := range d.children(n, c) {
			if k.c == c {
				walk(k.n)
			}
		}
	}
	walk(n)
}

func (d *domState) entry(id int) (domEntry, error) {
	e, ok := d.nodes[id]
	if !ok || e.c.Disposed() {
		return domEntry{}, errNoNode
	}
	return e, nil
}

// hook makes c report its DOM changes.
func (d *domState) hook(c *browser.Context) {
	if d.hooked[c] {
		return
	}
	d.hooked[c] = true
	d.f.in.hookOwner[c] = d.f
	c.SetMutationHook(func(m browser.MutationInfo) { d.mutated(c, m) })
}

// children lists the children of n the frontend shows.
func (d *domState) children(n *html.Node, c *browser.Context) []domEntry {
	var out []domEntry
	if n.Type == html.ElementNode {
		if sr, _ := c.ShadowRoot(n); sr != nil {
			out = append(out, domEntry{sr, c})
		}
		if tc := c.TemplateContent(n); tc != nil {
			out = append(out, domEntry{tc, c})
		}
		if (n.Data == "iframe" || n.Data == "frame") && n.Namespace == "" {
			if fc := c.ChildFrame(n).Context(); fc != nil && fc.Document() != nil {
				out = append(out, domEntry{fc.Document(), fc})
			}
		}
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == html.TextNode && strings.TrimSpace(k.Data) == "" {
			continue
		}
		out = append(out, domEntry{k, c})
	}
	return out
}

// parent is the node n is shown under: its parent, a shadow root's host,
// a frame document's frame element; nil for the top document.
func (d *domState) parent(n *html.Node, c *browser.Context) (*html.Node, *browser.Context) {
	if n.Parent != nil {
		return n.Parent, c
	}
	if h := c.ShadowHost(n); h != nil {
		return h, c
	}
	if c.NodeType(n) == 9 && c != d.top {
		if el, pc := d.frameOwner(c); el != nil {
			return el, pc
		}
	}
	return nil, nil
}

// frameOwner finds the frame element showing document c, among the frames
// of the top document's.
func (d *domState) frameOwner(fc *browser.Context) (*html.Node, *browser.Context) {
	var find func(c *browser.Context, depth int) (*html.Node, *browser.Context)
	find = func(c *browser.Context, depth int) (*html.Node, *browser.Context) {
		if c == nil || depth > 16 {
			return nil, nil
		}
		frames, _ := c.QuerySelectorAll(c.Document(), "iframe, frame")
		for _, el := range frames {
			sub := c.ChildFrame(el).Context()
			if sub == fc {
				return el, c
			}
			if el, pc := find(sub, depth+1); el != nil {
				return el, pc
			}
		}
		return nil, nil
	}
	return find(d.top, 0)
}

// node describes n. Its children are sent with it when it is an element
// whose only child is a short text (the frontend shows it on one line).
func (d *domState) node(n *html.Node, c *browser.Context) *domNode {
	in := c.NodeInfo(n)
	dn := &domNode{ID: d.register(n, c), Type: in.Type}
	switch n.Type {
	case html.ElementNode:
		dn.Name = in.LocalName
		if n.Namespace == "" {
			dn.Name = strings.ToLower(dn.Name)
		}
		dn.Attrs = make([]string, 0, 2*len(in.Attrs))
		for _, a := range in.Attrs {
			dn.Attrs = append(dn.Attrs, a[0], a[1])
		}
	case html.TextNode:
		dn.Name, dn.Value = "#text", truncate(n.Data, 50_000)
	case html.CommentNode:
		dn.Name, dn.Value = "#comment", truncate(n.Data, 50_000)
	case html.DoctypeNode:
		dn.Name, dn.Value = "#doctype", n.Data
	default:
		// (shadow roots and templates' contents are document nodes of
		// the parser's: the DOM's node type tells them apart)
		switch {
		case in.Host != nil:
			dn.Name, dn.Mode = "#shadow-root", in.Mode
		case in.Type == 9:
			dn.Name = "#document"
			d.hook(c)
		default:
			dn.Name = "#document-fragment"
		}
	}
	kids := d.children(n, c)
	dn.ChildCount = len(kids)
	if _, loaded := d.sent[n]; loaded {
		return dn
	}
	if n.Type == html.ElementNode && len(kids) == 1 && kids[0].n.Type == html.TextNode && len(kids[0].n.Data) <= 200 {
		dn.Children = d.load(n, c)
	}
	return dn
}

// load sends n's children: it describes them and keeps them up to date.
func (d *domState) load(n *html.Node, c *browser.Context) []*domNode {
	kids := d.children(n, c)
	out := make([]*domNode, len(kids))
	ids := make([]int, len(kids))
	for i, k := range kids {
		out[i] = d.node(k.n, k.c)
		ids[i] = out[i].ID
	}
	d.sent[n] = ids
	return out
}

// mutated collects a DOM change of c, to send it a moment later.
func (d *domState) mutated(c *browser.Context, m browser.MutationInfo) {
	t := m.Target
	if t == nil || d.f.isClosed() {
		return
	}
	if _, ok := d.ids[t]; !ok {
		return
	}
	switch m.Type {
	case "childList":
		d.dirty[t] |= dirtyChildren
	case "attributes":
		d.dirty[t] |= dirtyAttrs
	case "characterData":
		d.dirty[t] |= dirtyValue
	default:
		return
	}
	d.scheduleFlush()
}

func (d *domState) scheduleFlush() {
	if d.flushing {
		return
	}
	d.flushing = true
	in := d.f.in
	time.AfterFunc(60*time.Millisecond, func() {
		_ = in.page.Do(func(*browser.Context) { d.flush() })
	})
}

// flush sends the changes collected.
func (d *domState) flush() {
	d.flushing = false
	if d.f.isClosed() || len(d.dirty) == 0 {
		return
	}
	type change struct {
		n     *html.Node
		id    int
		flags uint8
	}
	var changes []change
	for n, fl := range d.dirty {
		if id, ok := d.ids[n]; ok {
			changes = append(changes, change{n, id, fl})
		}
	}
	d.dirty = map[*html.Node]uint8{}
	sort.Slice(changes, func(i, j int) bool { return changes[i].id < changes[j].id })
	var dropped []domEntry
	for _, ch := range changes {
		e, ok := d.nodes[ch.id]
		if !ok || e.c.Disposed() {
			continue
		}
		if ch.flags&dirtyChildren != 0 {
			if old, loaded := d.sent[ch.n]; loaded {
				children := d.load(ch.n, e.c)
				keep := map[int]bool{}
				for _, k := range children {
					keep[k.ID] = true
				}
				for _, id := range old {
					if !keep[id] {
						if de, ok := d.nodes[id]; ok {
							dropped = append(dropped, de)
						}
					}
				}
				d.f.event("DOM.childrenUpdated", map[string]any{"id": ch.id, "children": children})
			} else {
				d.f.event("DOM.childCountUpdated", map[string]any{"id": ch.id, "count": len(d.children(ch.n, e.c))})
			}
		}
		if ch.flags&dirtyAttrs != 0 && ch.n.Type == html.ElementNode {
			dn := d.node(ch.n, e.c)
			d.f.event("DOM.attributesUpdated", map[string]any{"id": ch.id, "attrs": dn.Attrs})
		}
		if ch.flags&dirtyValue != 0 {
			d.f.event("DOM.valueUpdated", map[string]any{"id": ch.id, "value": truncate(ch.n.Data, 50_000)})
		}
	}
	// nodes no longer shown (unless they moved under a node shown)
	for _, de := range dropped {
		id, ok := d.ids[de.n]
		if !ok {
			continue
		}
		if p, _ := d.parent(de.n, de.c); p != nil && containsInt(d.sent[p], id) {
			continue
		}
		d.unregister(de.n, de.c)
	}
}

func containsInt(list []int, x int) bool {
	for _, v := range list {
		if v == x {
			return true
		}
	}
	return false
}

func (d *domState) contextCreated(c *browser.Context) {
	if d.top == nil {
		return
	}
	// a frame's new document: its frame element shows it
	if el, pc := d.frameOwner(c); el != nil && pc != nil {
		if _, ok := d.ids[el]; ok {
			d.dirty[el] |= dirtyChildren
			d.scheduleFlush()
		}
	}
}

func (d *domState) contextDestroyed(c *browser.Context) {
	if c == d.top {
		return // (Page.navigated: DOM.documentUpdated)
	}
	delete(d.hooked, c)
	if d.f.in.hookOwner[c] == d.f {
		delete(d.f.in.hookOwner, c)
	}
	for id, e := range d.nodes {
		if e.c == c {
			delete(d.nodes, id)
			delete(d.ids, e.n)
			delete(d.sent, e.n)
			delete(d.dirty, e.n)
		}
	}
	if d.selCtx == c {
		d.selected, d.selCtx = nil, nil
	}
}

// documentChanged forgets the DOM shown: the page has a new document.
func (d *domState) documentChanged() {
	if d.top == nil {
		return
	}
	d.clear()
	d.f.event("DOM.documentUpdated", nil)
}

// selectedNode is the node selected in the frontend ($0), if it is of c's
// document.
func (d *domState) selectedNode(c *browser.Context) *html.Node {
	if d.selected == nil || d.selCtx == nil || d.selCtx.MainWorld() != c.MainWorld() {
		return nil
	}
	return d.selected
}

// reveal sends the nodes down to n, which the frontend then shows; with
// inspect, the frontend selects n.
func (d *domState) reveal(c *browser.Context, n *html.Node, inspect bool) (int, error) {
	if d.top == nil {
		if !inspect {
			return 0, errors.New("the frontend has not loaded the document")
		}
		// the frontend loads it, and then asks for n again
		d.f.event("DOM.inspectPending", nil)
		d.pending = &domEntry{n, c}
		return 0, nil
	}
	c = c.MainWorld()
	var chain []domEntry
	cur, cc := n, c
	for cur != nil {
		chain = append(chain, domEntry{cur, cc})
		cur, cc = d.parent(cur, cc)
	}
	root := chain[len(chain)-1]
	if _, ok := d.ids[root.n]; !ok || root.n != d.top.Document() {
		return 0, errors.New("the node is not in the document")
	}
	for i := len(chain) - 1; i > 0; i-- {
		a := chain[i]
		if _, loaded := d.sent[a.n]; !loaded {
			children := d.load(a.n, a.c)
			d.f.event("DOM.childrenUpdated", map[string]any{"id": d.ids[a.n], "children": children})
		}
	}
	id, ok := d.ids[n]
	if !ok {
		return 0, errors.New("the node is not shown")
	}
	if inspect {
		d.f.event("DOM.inspect", map[string]any{"id": id})
	}
	return id, nil
}

// ---------------------------------------------------------------------------
// Highlighting and the element picker

// highlight shows n's boxes over the page (nil: hides them).
func (d *domState) highlight(n *html.Node, c *browser.Context) {
	in := d.f.in
	if in.opts.Highlight == nil {
		return
	}
	if n == nil {
		in.opts.Highlight(nil)
		return
	}
	h := boxes(n, c, d.frameOffset)
	in.opts.Highlight(h)
}

// frameOffset is where document c is in the top document's viewport.
func (d *domState) frameOffset(c *browser.Context) (float64, float64) {
	var x, y float64
	for i := 0; i < 16 && c != nil && c.Frame() != c.Page().TopFrame(); i++ {
		el, pc := d.frameOwner(c)
		if el == nil {
			break
		}
		content, _, _, _, ok := pc.BoxModel(el)
		if !ok {
			break
		}
		x, y = x+content[0], y+content[1]
		c = pc
	}
	return x, y
}

// boxes is the highlight of n: its boxes in the top document.
func boxes(n *html.Node, c *browser.Context, offset func(*browser.Context) (float64, float64)) *Highlight {
	if n.Type != html.ElementNode {
		if n.Parent == nil || n.Parent.Type != html.ElementNode {
			return nil
		}
		n = n.Parent
	}
	content, padding, border, margin, ok := c.BoxModel(n)
	if !ok {
		return nil
	}
	dx, dy := offset(c)
	top := c.Page().TopFrame().Context()
	if top == nil {
		top = c
	}
	sx, sy := top.ViewportScroll()
	rect := func(r [4]float64) Rect { return Rect{r[0] + dx + sx, r[1] + dy + sy, r[2], r[3]} }
	return &Highlight{
		Content: rect(content), Padding: rect(padding), Border: rect(border), Margin: rect(margin),
		Label: nodeLabel(n) + "  " + num(border[2]) + " × " + num(border[3]),
	}
}

func num(f float64) string {
	f = math.Round(f*100) / 100
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), ".")
}

// InspectAt is the element picker's: the mouse is over (x, y), in CSS px
// of the page's viewport. The element there is highlighted; with pick, it
// is selected in the frontend and the picker turns off. The host calls it
// while the picker is on (Options.InspectMode).
func (in *Inspector) InspectAt(x, y float64, pick bool) {
	f := in.frontend()
	if f == nil {
		return
	}
	_ = in.page.Do(func(c *browser.Context) {
		if c == nil {
			return
		}
		n, nc := hitTest(c, x, y)
		if n == nil {
			return
		}
		f.dom.highlight(n, nc)
		if pick {
			f.dom.selected, f.dom.selCtx = n, nc
			_, _ = f.dom.reveal(nc, n, true)
		}
	})
	if pick {
		in.setInspecting(false)
	}
}

// Inspect selects the element at (x, y), in CSS px of the page's viewport,
// in the frontend, as a context menu's Inspect item does: at once when a
// frontend is enabled, else in the next one that enables (the host opens
// its frontend for it).
func (in *Inspector) Inspect(x, y float64) {
	_ = in.page.Do(func(c *browser.Context) {
		if c == nil {
			return
		}
		n, nc := hitTest(c, x, y)
		if n == nil {
			return
		}
		in.mu.Lock()
		f := in.front
		if f == nil || !f.enabled {
			in.inspect = &domEntry{n, nc}
			in.mu.Unlock()
			return
		}
		in.inspect = nil
		in.mu.Unlock()
		f.dom.selected, f.dom.selCtx = n, nc
		_, _ = f.dom.reveal(nc, n, true)
	})
}

// SetInspectMode turns the element picker on or off, as the frontend's
// picker button does (a host turns it off for Escape in the page).
func (in *Inspector) SetInspectMode(on bool) { in.setInspecting(on) }

// Inspecting reports whether the element picker is on.
func (in *Inspector) Inspecting() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.inspecting
}

func (in *Inspector) setInspecting(on bool) {
	in.mu.Lock()
	changed := in.inspecting != on
	in.inspecting = on
	in.emitLocked("DOM.inspectModeChanged", map[string]any{"enabled": on})
	in.mu.Unlock()
	if changed && in.opts.InspectMode != nil {
		in.opts.InspectMode(on)
	}
	if !on && in.opts.Highlight != nil {
		in.opts.Highlight(nil)
	}
}

// hitTest finds the element at a viewport point, in frames too.
func hitTest(c *browser.Context, x, y float64) (*html.Node, *browser.Context) {
	n := c.HitTest(x, y)
	for i := 0; i < 16 && n != nil; i++ {
		if (n.Data != "iframe" && n.Data != "frame") || n.Namespace != "" {
			break
		}
		fc := c.ChildFrame(n).Context()
		content, _, _, _, ok := c.BoxModel(n)
		if fc == nil || !ok {
			break
		}
		x, y = x-content[0], y-content[1]
		sub := fc.HitTest(x, y)
		if sub == nil {
			break
		}
		n, c = sub, fc
	}
	return n, c
}

// ---------------------------------------------------------------------------
// Methods

func init() {
	// DOM.getDocument sends the document anew: the document node, with
	// the children of it, of its root element and of its body.
	methods["DOM.getDocument"] = func(f *Frontend, r *request) (any, error) {
		var root *domNode
		var pending *domEntry
		err := f.in.onPage(func(c *browser.Context) error {
			d := f.dom
			d.clear()
			d.top = c
			doc := c.Document()
			root = d.node(doc, c)
			root.Children = d.load(doc, c)
			for _, k := range root.Children {
				e := d.nodes[k.ID]
				if e.n.Type != html.ElementNode {
					continue
				}
				k.Children = d.load(e.n, c)
				for _, kk := range k.Children {
					if ee := d.nodes[kk.ID]; ee.n.Type == html.ElementNode && ee.n.Data == "body" {
						kk.Children = d.load(ee.n, c)
					}
				}
			}
			pending, d.pending = d.pending, nil
			return nil
		})
		if err != nil {
			return nil, err
		}
		if pending != nil {
			go func() {
				_ = f.in.page.Do(func(*browser.Context) {
					if !pending.c.Disposed() {
						_, _ = f.dom.reveal(pending.c, pending.n, true)
					}
				})
			}()
		}
		return map[string]any{"root": root}, nil
	}
	methods["DOM.getChildren"] = domMethod(func(f *Frontend, e domEntry, p domParams) (any, error) {
		if _, loaded := f.dom.sent[e.n]; loaded {
			return nil, nil // (sent, and kept up to date)
		}
		return map[string]any{"children": f.dom.load(e.n, e.c)}, nil
	})
	methods["DOM.reveal"] = domMethod(func(f *Frontend, e domEntry, p domParams) (any, error) {
		_, err := f.dom.reveal(e.c, e.n, false)
		return nil, err
	})
	methods["DOM.setSelected"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[domParams](r)
		if err != nil {
			return nil, err
		}
		return nil, f.in.onPage(func(*browser.Context) error {
			d := f.dom
			if e, err := d.entry(p.ID); err == nil {
				d.selected, d.selCtx = e.n, e.c
			} else {
				d.selected, d.selCtx = nil, nil
			}
			return nil
		})
	}
	methods["DOM.highlight"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[domParams](r)
		if err != nil {
			return nil, err
		}
		return nil, f.in.onPage(func(*browser.Context) error {
			if e, err := f.dom.entry(p.ID); err == nil {
				f.dom.highlight(e.n, e.c)
			}
			return nil
		})
	}
	methods["DOM.hideHighlight"] = func(f *Frontend, r *request) (any, error) {
		if f.in.opts.Highlight != nil {
			f.in.opts.Highlight(nil)
		}
		return nil, nil
	}
	methods["DOM.setInspectMode"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Enabled bool }](r)
		if err != nil {
			return nil, err
		}
		f.in.setInspecting(p.Enabled)
		return map[string]any{"supported": f.in.opts.InspectMode != nil}, nil
	}
	// DOM.requestNode gives the id of a node the console shows (an
	// object id), sending the nodes down to it.
	methods["DOM.requestNode"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ ObjectID string }](r)
		if err != nil {
			return nil, err
		}
		ref, err := f.in.object(p.ObjectID)
		if err != nil {
			return nil, err
		}
		var id int
		err = f.in.onPage(func(*browser.Context) error {
			if ref.ctx.Page() != f.in.page || ref.ctx.Disposed() { // (a worker has no nodes)
				return errGone
			}
			n := ref.ctx.NodeOf(ref.v)
			if n == nil {
				return errors.New("not a node")
			}
			id, err = f.dom.reveal(ref.ctx, n, false)
			return err
		})
		return map[string]any{"id": id}, err
	}
	// DOM.resolveNode gives a node to the console, as $0 is.
	methods["DOM.resolveNode"] = domMethod(func(f *Frontend, e domEntry, p domParams) (any, error) {
		return map[string]any{"object": f.in.remote(e.c.MainWorld(), e.c.MainWorld().Wrap(e.n), "eval", true)}, nil
	})
	methods["DOM.getOuterHTML"] = domMethod(func(f *Frontend, e domEntry, p domParams) (any, error) {
		return map[string]any{"html": e.c.OuterHTML(e.n)}, nil
	})
	methods["DOM.setOuterHTML"] = domEdit(func(c *browser.Context, n *html.Node, p domParams) error { return c.SetOuterHTML(n, p.HTML) })
	methods["DOM.setAttribute"] = domEdit(func(c *browser.Context, n *html.Node, p domParams) error {
		return c.SetAttribute(n, p.Name, p.Value)
	})
	methods["DOM.removeAttribute"] = domEdit(func(c *browser.Context, n *html.Node, p domParams) error {
		return c.RemoveAttribute(n, p.Name)
	})
	// DOM.setAttributesText replaces attribute name (none: adds) by the
	// attributes written in text, such as `class="a" hidden`.
	methods["DOM.setAttributesText"] = domEdit(func(c *browser.Context, n *html.Node, p domParams) error {
		return c.SetAttributesAsText(n, p.Text, p.Name)
	})
	methods["DOM.setValue"] = domEdit(func(c *browser.Context, n *html.Node, p domParams) error { return c.SetNodeValue(n, p.Value) })
	methods["DOM.remove"] = domEdit(func(c *browser.Context, n *html.Node, p domParams) error { return c.RemoveNode(n) })

	// DOM.search finds the elements a CSS selector matches, and those whose
	// tag name, attributes or text contain the query.
	methods["DOM.search"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Query string }](r)
		if err != nil {
			return nil, err
		}
		var ids []int
		err = f.in.onPage(func(c *browser.Context) error {
			d := f.dom
			if d.top == nil {
				return errors.New("no document")
			}
			for _, e := range search(d.top, p.Query, 1000) {
				ids = append(ids, d.register(e.n, e.c))
			}
			return nil
		})
		if ids == nil {
			ids = []int{}
		}
		return map[string]any{"ids": ids}, err
	}
}

type domParams struct {
	ID                      int
	Name, Value, Text, HTML string
}

// domMethod is a method on a node (params.id), run on the page's loop.
func domMethod(fn func(f *Frontend, e domEntry, p domParams) (any, error)) handler {
	return func(f *Frontend, r *request) (any, error) {
		p, err := decode[domParams](r)
		if err != nil {
			return nil, err
		}
		var res any
		err = f.in.onPage(func(*browser.Context) error {
			e, err := f.dom.entry(p.ID)
			if err != nil {
				return err
			}
			res, err = fn(f, e, p)
			return err
		})
		return res, err
	}
}

// domEdit is a method that edits a node: no page script runs for it.
func domEdit(fn func(c *browser.Context, n *html.Node, p domParams) error) handler {
	return domMethod(func(f *Frontend, e domEntry, p domParams) (any, error) {
		return nil, fn(e.c, e.n, p)
	})
}

// search lists the elements of c's document, its shadow trees and its
// frames' documents that selector q matches, or whose tag, attributes or
// text contain q, in tree order.
func search(c *browser.Context, q string, limit int) []domEntry {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil
	}
	lq := strings.ToLower(q)
	var out []domEntry
	var walkDoc func(c *browser.Context, depth int)
	walkDoc = func(c *browser.Context, depth int) {
		found := map[*html.Node]bool{}
		if ns, err := c.QuerySelectorAll(c.Document(), q); err == nil {
			for _, n := range ns {
				found[n] = true
			}
		}
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			if len(out) >= limit {
				return
			}
			if n.Type == html.ElementNode {
				hit := found[n] || strings.Contains("<"+strings.ToLower(n.Data)+">", lq)
				for _, a := range n.Attr {
					if hit {
						break
					}
					hit = strings.Contains(strings.ToLower(a.Key), lq) || strings.Contains(strings.ToLower(a.Val), lq)
				}
				if !hit {
					for k := n.FirstChild; k != nil; k = k.NextSibling {
						if k.Type == html.TextNode && strings.Contains(strings.ToLower(k.Data), lq) {
							hit = true
							break
						}
					}
				}
				if hit {
					out = append(out, domEntry{n, c})
				}
				if sr, _ := c.ShadowRoot(n); sr != nil {
					walk(sr)
				}
				if (n.Data == "iframe" || n.Data == "frame") && n.Namespace == "" && depth < 8 {
					if fc := c.ChildFrame(n).Context(); fc != nil && fc.Document() != nil {
						walkDoc(fc, depth+1)
					}
				}
			}
			for k := n.FirstChild; k != nil; k = k.NextSibling {
				walk(k)
			}
		}
		walk(c.Document())
	}
	walkDoc(c, 0)
	return out
}
