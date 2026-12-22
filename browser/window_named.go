package browser

import (
	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// windowNamed is the WindowProperties object of the window's prototype
// chain (HTML "named access on the Window object"): elements with an id, and
// embed/form/iframe/img/object elements with a name, are exposed by that
// name unless something earlier in the chain defines it.
type windowNamed struct {
	c       *Context
	version int
	index   map[string][]*html.Node
}

func namedAccessByName(n *html.Node) bool {
	return n.Namespace == "" && isTag(n, "embed", "form", "img", "object") // frames: by browsing context name (namedFrame)
}

func (w *windowNamed) lookup(key string) []*html.Node {
	c := w.c
	if w.index == nil || w.version != c.mutationVersion {
		w.version = c.mutationVersion
		w.index = map[string][]*html.Node{}
		walkDescendants(c.doc, func(n *html.Node) bool {
			if n.Type != html.ElementNode {
				return true
			}
			if id, ok := getAttr(n, "id"); ok && id != "" {
				w.index[id] = append(w.index[id], n)
			}
			if name, ok := getAttr(n, "name"); ok && name != "" && namedAccessByName(n) {
				if l := w.index[name]; len(l) == 0 || l[len(l)-1] != n {
					w.index[name] = append(w.index[name], n)
				}
			}
			return true
		})
	}
	return w.index[key]
}

func (w *windowNamed) Get(key string) js.Value {
	// Named property visibility: a name defined further up the chain
	// (EventTarget.prototype, Object.prototype) is not shadowed.
	if et := w.c.classes()["EventTarget"]; et != nil && !jsGet(et.proto, key).IsUndefined() {
		return js.Undefined
	}
	if w.c.namedFrame != nil {
		if v := w.c.namedFrame(key); !v.IsUndefined() {
			return v
		}
	}
	nodes := w.lookup(key)
	switch len(nodes) {
	case 0:
		return js.Undefined
	case 1:
		return w.c.wrap(nodes[0])
	}
	c := w.c
	return c.liveCollection(func() []*html.Node { return (&windowNamed{c: c}).lookup(key) })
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
