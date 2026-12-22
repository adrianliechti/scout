package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// docNamed backs the named properties of an HTML document (HTML "DOM tree
// accessors": the Document's supported property names). It sits between the
// document object and HTMLDocument.prototype, so lookups that miss it reach
// the prototype with the document as receiver. (A real engine would expose
// these as own properties, [LegacyOverrideBuiltIns]; goja's dynamic objects
// can't carry accessor own properties alongside them.)
type docNamed struct {
	c       *Context
	doc     *html.Node
	version int
	index   map[string][]*html.Node
}

// docNamedElement reports whether n is exposed by name (and by id) on its
// document.
func docNamedKeys(n *html.Node) (byName, byID bool) {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return false, false
	}
	name, hasName := getAttr(n, "name")
	hasName = hasName && name != ""
	switch n.Data {
	case "embed", "form", "iframe":
		return hasName, false
	case "img":
		return hasName, hasName
	case "object":
		return hasName, true
	}
	return false, false
}

func (d *docNamed) lookup(key string) []*html.Node {
	c := d.c
	if d.index == nil || d.version != c.mutationVersion {
		d.version = c.mutationVersion
		d.index = map[string][]*html.Node{}
		walkDescendants(d.doc, func(n *html.Node) bool {
			byName, byID := docNamedKeys(n)
			if byName {
				d.index[attr(n, "name")] = append(d.index[attr(n, "name")], n)
			}
			if id := attr(n, "id"); byID && id != "" {
				if l := d.index[id]; len(l) == 0 || l[len(l)-1] != n {
					d.index[id] = append(d.index[id], n)
				}
			}
			return true
		})
	}
	return d.index[key]
}

func (d *docNamed) Get(key string) js.Value {
	if d.c.docBuiltinName(key) {
		// Built-in members win (and are cheap to reach: no tree walk).
		return js.Undefined
	}
	nodes := d.lookup(key)
	switch len(nodes) {
	case 0:
		return js.Undefined
	case 1:
		if isTag(nodes[0], "iframe") {
			if f := d.c.frameOf(nodes[0]); f != nil {
				if w, ok := asObj(d.c.wrap(nodes[0])); ok {
					if v := jsGet(w, "contentWindow"); !v.IsUndefined() && !v.IsNull() {
						return v
					}
				}
			}
		}
		return d.c.wrap(nodes[0])
	}
	c, doc := d.c, d.doc
	return c.liveCollection(func() []*html.Node {
		return (&docNamed{c: c, doc: doc}).lookup(key)
	})
}

func (d *docNamed) Set(key string, val js.Value) bool { return false }
func (d *docNamed) Has(key string) bool               { return !d.Get(key).IsUndefined() }
func (d *docNamed) Delete(key string) bool            { return false }
func (d *docNamed) Keys() []string                    { return nil }

// docWrapped inserts the named properties object of an HTML document.
func (c *Context) docWrapped(o *js.Object, doc *html.Node) {
	if c.xmlDocs.get(doc) || c.fragments.get(doc) {
		return
	}
	d := c.newDynamic(dynKindNamed, &docNamed{c: c, doc: doc}, protoOf(o))
	_ = o.SetPrototype(d)
}

// docBuiltinName reports whether HTMLDocument.prototype's chain has key.
func (c *Context) docBuiltinName(key string) bool {
	if c.docBuiltins == nil {
		c.docBuiltins = map[string]bool{}
		v, err := c.realm().RunScript("", `(function (p) { const s = []; for (; p; p = Object.getPrototypeOf(p)) s.push(...Object.getOwnPropertyNames(p)); return s.join("\n"); })(HTMLDocument.prototype)`)
		if err == nil {
			for _, k := range strings.Split(toStr(v), "\n") {
				c.docBuiltins[k] = true
			}
		}
	}
	return c.docBuiltins[key]
}
