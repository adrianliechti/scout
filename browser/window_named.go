package browser

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// windowNamed is the WindowProperties object of the window's prototype
// chain (HTML "named access on the Window object"): elements with an id, and
// embed/form/iframe/img/object elements with a name, are exposed by that
// name unless something earlier in the chain defines it.
type windowNamed struct {
	c *Context
}

func namedAccessByName(n *html.Node) bool {
	return isTag(n, "embed", "form", "img", "object") // frames: by browsing context name (namedFrame)
}

// The document's names are indexed on first use. DOM edits usually leave
// them unchanged. A nil list marks just one ambiguous name whose matches
// must be put back in tree order when next read.
type windowNames map[string][]*html.Node

func (x windowNames) change(n *html.Node, key string, added bool) {
	if key == "" {
		return
	}
	nodes, exists := x[key]
	switch {
	case !exists && added:
		x[key] = []*html.Node{n}
	case len(nodes) == 1 && nodes[0] == n:
		if !added {
			delete(x, key)
		}
	case exists && nodes != nil:
		x[key] = nil
	}
}

func (w *windowNamed) lookup(key string) []*html.Node {
	if key == "" {
		return nil
	}
	c := w.c
	x := c.windowNames
	if x == nil {
		x = make(windowNames)
		c.windowNames = x
		walkDescendants(c.doc, func(n *html.Node) bool {
			if isElement(n) {
				id := attr(n, "id")
				if id != "" {
					x[id] = append(x[id], n)
				}
				if namedAccessByName(n) {
					if name := attr(n, "name"); name != "" && name != id {
						x[name] = append(x[name], n)
					}
				}
			}
			return true
		})
	}
	nodes, ok := x[key]
	if ok && nodes == nil {
		walkDescendants(c.doc, func(n *html.Node) bool {
			if isElement(n) && (attr(n, "id") == key || namedAccessByName(n) && attr(n, "name") == key) {
				nodes = append(nodes, n)
			}
			return true
		})
		if nodes == nil {
			delete(x, key)
		} else {
			x[key] = nodes
		}
	}
	return nodes
}

func (w *windowNamed) Get(key string) js.Value {
	// Named property visibility: a name defined further up the chain
	// (EventTarget.prototype, Object.prototype) is not shadowed.
	if et := w.c.classes()["EventTarget"]; et != nil && !jsGet(et.proto, key).IsUndefined() {
		return js.Undefined
	}
	if f := w.c.namedFrame(key); f != nil {
		return w.c.windowFor(f)
	}
	nodes := w.lookup(key)
	switch len(nodes) {
	case 0:
		return js.Undefined
	case 1:
		return w.c.wrap(nodes[0])
	}
	c := w.c
	return c.liveCollection(func() []*html.Node { return w.lookup(key) })
}

func (w *windowNamed) Set(key string, val js.Value) bool { return false }
func (w *windowNamed) Has(key string) bool               { return !w.Get(key).IsUndefined() }
func (w *windowNamed) Delete(key string) bool            { return false }
func (w *windowNamed) Keys() []string                    { return nil }

// installWindowNamed inserts the named properties object between
// Window.prototype and EventTarget.prototype.
func (c *Context) installWindowNamed() {
	win := c.classes()["Window"]
	obj := c.newDynamic(dynKindNamed, &windowNamed{c: c}, c.classes()["EventTarget"].proto)
	_ = win.proto.SetPrototype(obj)
}
