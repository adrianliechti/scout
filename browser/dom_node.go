package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

const (
	nsXML   = "http://www.w3.org/XML/1998/namespace"
	nsXMLNS = "http://www.w3.org/2000/xmlns/"
)

// optNodeParam reads a required `Node?` argument: missing or not a node is a
// TypeError, null/undefined gives nil.
func (c *Context) optNodeParam(call *js.Call, i int, method, iface string) *html.Node {
	if call.Len() <= i {
		c.throwType("Failed to execute '%s' on '%s': %d argument required, but only %d present.", method, iface, i+1, call.Len())
	}
	v := call.Args()[i]
	if isNullish(v) {
		return nil
	}
	n := c.nodeArg(v)
	if n == nil {
		c.throwType("Failed to execute '%s' on '%s': parameter %d is not of type 'Node'.", method, iface, i+1)
	}
	return n
}

// elementNamespace returns an element's namespace URI ("" for null).
func elementNamespace(n *html.Node) string {
	if n.Namespace == "\x00none" {
		return ""
	}
	return namespaceURI(n)
}

// elementPrefix returns an element's namespace prefix ("" for null).
func elementPrefix(n *html.Node) string {
	if n.Namespace == "" {
		return ""
	}
	if i := strings.IndexByte(n.Data, ':'); i > 0 {
		return n.Data[:i]
	}
	return ""
}

func attrNamespaceURI(a html.Attribute) string {
	switch a.Namespace {
	case "xlink":
		return "http://www.w3.org/1999/xlink"
	case "xml":
		return nsXML
	case "xmlns":
		return nsXMLNS
	}
	return a.Namespace
}

// xmlnsDecl reports whether a is a namespace declaration and the prefix it
// declares ("" for the default namespace). Parsed (un-namespaced) xmlns
// attributes count as declarations too.
func xmlnsDecl(a html.Attribute) (prefix string, ok bool) {
	if a.Namespace == "xmlns" {
		if a.Key == "xmlns" {
			return "", true
		}
		return a.Key, true
	}
	if a.Namespace == "" {
		if a.Key == "xmlns" {
			return "", true
		}
		if p, ok := strings.CutPrefix(a.Key, "xmlns:"); ok {
			return p, true
		}
	}
	return "", false
}

func (c *Context) lookupStart(n *html.Node) *html.Node {
	switch {
	case n.Type == html.ElementNode:
		return n
	case c.isDocument(n):
		return documentElement(n)
	case n.Type == html.DoctypeNode || c.isFragment(n):
		return nil
	}
	if p := n.Parent; p != nil && p.Type == html.ElementNode {
		return p
	}
	return nil
}

// locateNamespace implements DOM "locate a namespace" (ok=false: null).
func (c *Context) locateNamespace(n *html.Node, prefix string, hasPrefix bool) (string, bool) {
	if hasPrefix && prefix == "xml" {
		return nsXML, true
	}
	if hasPrefix && prefix == "xmlns" {
		return nsXMLNS, true
	}
	for e := c.lookupStart(n); e != nil; {
		if ns := elementNamespace(e); ns != "" && elementPrefix(e) == prefix {
			return ns, true
		}
		for _, a := range e.Attr {
			if p, ok := xmlnsDecl(a); ok && p == prefix {
				if a.Val == "" {
					return "", false
				}
				return a.Val, true
			}
		}
		p := e.Parent
		if p == nil || p.Type != html.ElementNode {
			break
		}
		e = p
	}
	return "", false
}

// locatePrefix implements DOM "locate a namespace prefix".
func (c *Context) locatePrefix(n *html.Node, ns string) (string, bool) {
	for e := c.lookupStart(n); e != nil; {
		if elementNamespace(e) == ns {
			if p := elementPrefix(e); p != "" {
				return p, true
			}
		}
		for _, a := range e.Attr {
			if p, ok := xmlnsDecl(a); ok && p != "" && a.Val == ns {
				return p, true
			}
		}
		p := e.Parent
		if p == nil || p.Type != html.ElementNode {
			break
		}
		e = p
	}
	return "", false
}

// shadowIncludingRoot returns the root of n, crossing shadow boundaries.
func (c *Context) shadowIncludingRoot(n *html.Node) *html.Node {
	r := rootOf(n)
	for {
		host := c.shadowHosts.get(r)
		if host == nil {
			return r
		}
		r = rootOf(host)
	}
}

// connectedAnywhere reports whether n is in a document (of any kind).
func (c *Context) connectedAnywhere(n *html.Node) bool {
	return c.isDocument(c.shadowIncludingRoot(n))
}

// adopt makes doc the node document of n and its descendants.
func (c *Context) adopt(n, doc *html.Node) {
	if doc == nil {
		return
	}
	old := c.ownerDocument(n)
	defer c.adoptedCallbacks(n, old, doc)
	// An attached node's document is its parent's: drop the entries (the
	// caller inserts n right after).
	if c.nodeDocs.some() {
		c.nodeDocs.del(n)
		walkDescendants(n, func(d *html.Node) bool {
			c.nodeDocs.del(d)
			return true
		})
	}
}

// createdIn records doc as the node document of a new node.
func (c *Context) createdIn(doc, n *html.Node) *html.Node {
	if doc != nil && doc != c.doc {
		c.nodeDocs.set(n, doc)
	}
	return n
}

// docForInsert returns the document nodes inserted into parent belong to.
func (c *Context) docForInsert(parent *html.Node) *html.Node {
	if c.isDocument(parent) {
		return parent
	}
	return c.ownerDocument(parent)
}

func (c *Context) installNodeExtras(node *class) {
	node.method("isSameNode", func(call *js.Call) (js.Value, error) {
		other := c.optNodeParam(call, 0, "isSameNode", "Node")
		return js.Bool(c.thisNode(call.This()) == other), nil
	})
	node.method("isEqualNode", func(call *js.Call) (js.Value, error) {
		other := c.optNodeParam(call, 0, "isEqualNode", "Node")
		if other == nil {
			return js.Bool(false), nil
		}
		return js.Bool(c.equalNodes(c.thisNode(call.This()), other)), nil
	})
	node.method("contains", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		other := c.optNodeParam(call, 0, "contains", "Node")
		if other == nil {
			return js.Bool(false), nil
		}
		return js.Bool(containsNode(n, other)), nil
	})
	node.getter("isConnected", func(this js.Value) (js.Value, error) { return js.Bool(c.connectedAnywhere(c.thisNode(this))), nil })
	node.method("lookupNamespaceURI", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		p := call.Arg(0)
		prefix, has := "", !isNullish(p)
		if has {
			prefix = toStr(p)
			if prefix == "" {
				has = false
			}
		}
		ns, ok := c.locateNamespace(n, prefix, has)
		return c.strOrNull(ns, ok), nil
	})
	node.method("lookupPrefix", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		if isNullish(call.Arg(0)) || call.String(0) == "" {
			return js.Null, nil
		}
		p, ok := c.locatePrefix(n, call.String(0))
		return c.strOrNull(p, ok), nil
	})
	node.method("isDefaultNamespace", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		ns := ""
		if !isNullish(call.Arg(0)) {
			ns = call.String(0)
		}
		def, _ := c.locateNamespace(n, "", false)
		return js.Bool(def == ns), nil
	})
}

// hostIncludingContains reports whether a is a host-including inclusive
// ancestor of b (crossing shadow roots and template contents).
func (c *Context) hostIncludingContains(a, b *html.Node) bool {
	for n := b; n != nil; {
		if n == a {
			return true
		}
		if n.Parent != nil {
			n = n.Parent
			continue
		}
		if host := c.shadowHosts.get(n); host != nil {
			n = host
			continue
		}
		n = c.templateOf(n)
	}
	return false
}

// templateOf returns the template element whose contents fragment is f.
func (c *Context) templateOf(f *html.Node) *html.Node {
	if !c.isFragment(f) {
		return nil
	}
	return c.templateHost.get(f)
}

func (c *Context) setTemplateContent(t, f *html.Node) {
	c.templateContent.set(t, f)
	c.templateHost.set(f, t)
}

// newTemplateContent creates the contents fragment of template t, owned by
// the inert "template contents owner document" of t's document.
func (c *Context) newTemplateContent(t *html.Node) *html.Node {
	f := c.newFragment()
	doc := c.ownerDocument(t)
	inert := c.inertDocs.get(doc)
	if inert == nil {
		if c.isInertDoc(doc) {
			inert = doc
		} else {
			inert = &html.Node{Type: html.DocumentNode}
			c.inertDocs.set(doc, inert)
			c.inert.set(inert, true)
			if c.xmlDocs.get(doc) {
				c.xmlDocs.set(inert, true)
			}
		}
	}
	c.nodeDocs.set(f, inert)
	return f
}

func (c *Context) isInertDoc(d *html.Node) bool { return c.inert.get(d) }

// moveBefore implements ParentNode.moveBefore (DOM "move"): an atomic move
// that keeps node connected, without removal/insertion side effects.
func (c *Context) moveBefore(parent, node, child *html.Node) {
	hre := func(msg string) {
		c.throwDOM("HierarchyRequestError", "Failed to execute 'moveBefore' on 'Node': "+msg)
	}
	if c.shadowIncludingRoot(parent) != c.shadowIncludingRoot(node) {
		hre("The node to be moved and the new parent are not in the same tree.")
	}
	if c.hostIncludingContains(node, parent) {
		hre("The new child element contains the parent.")
	}
	if child != nil && child.Parent != parent {
		c.throwDOM("NotFoundError", "Failed to execute 'moveBefore' on 'Node': The node before which the new node is to be inserted is not a child of this node.")
	}
	if node.Type != html.ElementNode && node.Type != html.TextNode && node.Type != html.CommentNode && node.Type != html.RawNode {
		hre("Only elements and character data can be moved.")
	}
	if c.isDocument(parent) {
		if node.Type == html.TextNode {
			hre("Text nodes cannot be children of a document.")
		}
		if node.Type == html.ElementNode {
			for ch := parent.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.ElementNode && ch != node {
					hre("Only one element on document allowed.")
				}
			}
			if child != nil {
				for x := child; x != nil; x = x.NextSibling {
					if x.Type == html.DoctypeNode {
						hre("A doctype follows the reference child.")
					}
				}
			}
		}
	}
	ref := child
	if ref == node {
		ref = node.NextSibling
	}
	old := node.Parent
	if old == nil {
		hre("The node has no parent.")
	}
	c.ce.faceHold++
	prevOld, nextOld := node.PrevSibling, node.NextSibling
	c.rangesOnRemove(node) // live ranges (range.go)
	old.RemoveChild(node)
	c.queueMutation(mutationRecord{typ: "childList", target: old, removed: []*html.Node{node}, prev: prevOld, next: nextOld})
	var prev *html.Node
	if ref != nil {
		prev = ref.PrevSibling
	} else {
		prev = parent.LastChild
	}
	c.rangesOnInsert(parent, ref, 1)
	parent.InsertBefore(node, ref)
	c.queueMutation(mutationRecord{typ: "childList", target: parent, added: []*html.Node{node}, prev: prev, next: ref})
	c.ce.faceHold--
	c.faceRefresh()
	if c.ce.defs.some() && c.connectedAnywhere(node) {
		c.walkShadowIncluding(node, func(e *html.Node) {
			if e.Type != html.ElementNode || !c.isCustom(e) {
				return
			}
			if def := c.ce.defs.get(e); def != nil && def.callbacks["connectedMoveCallback"] == nil {
				c.ceEnqueueCallback(e, "disconnectedCallback")
				c.ceEnqueueCallback(e, "connectedCallback")
				return
			}
			c.ceEnqueueCallback(e, "connectedMoveCallback")
		})
	}
}
