package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Read-only node helpers for automation front-ends (CDP DOM domain, MCP).
// Call them on the page's event loop.

// NodeType returns the DOM nodeType of n (1 element, 3 text, 9 document, ...).
func (c *Context) NodeType(n *html.Node) int { return c.nodeType(n) }

// NodeName returns the DOM nodeName of n ("DIV", "#text", ...).
func (c *Context) NodeName(n *html.Node) string { return nodeName(n) }

// ShadowRoot returns the shadow root attached to host and its mode
// ("open" or "closed"), or nil.
func (c *Context) ShadowRoot(host *html.Node) (*html.Node, string) {
	r := c.shadowRoots.get(host)
	if r == nil {
		return nil, ""
	}
	return r, c.shadowModes.get(r)
}

// TemplateContent returns the content fragment of a template element.
func (c *Context) TemplateContent(n *html.Node) *html.Node { return c.templateContent.get(n) }

// IsConnected reports whether n is in the document (through shadow hosts).
func (c *Context) IsConnected(n *html.Node) bool { return c.isConnected(n) }

// MutationVersion increases with every DOM mutation of this document. Agents
// compare it before and after an action to tell whether the page changed.
func (c *Context) MutationVersion() uint64 { return uint64(c.mutationVersion) }

// LoadState reports whether a navigation is pending, whether the current
// document has fired load, and how many requests are in flight.
func (c *Context) LoadState() (navigating, loaded bool, inflight int) {
	p := c.page
	return p.navigating(), p.loaded, p.requests.inflight
}

// History returns what Page.HistoryEntries does: the URLs in the page's
// session history and the current index. Call it on the event loop.
func (c *Context) History() (urls []string, current int) { return c.page.historyEntries() }

// HistoryEntry returns the key of the current entry of the page's session
// history (navigation.currentEntry.key). An entry keeps it when another URL
// or document replaces what it shows.
func (c *Context) HistoryEntry() string {
	if e := c.page.hist.current(); e != nil {
		return e.key
	}
	return ""
}

// GoHistoryTo moves the page to the entry with key in its session history
// (HistoryEntry), for the user. It reports whether there is one.
func (c *Context) GoHistoryTo(key string) bool {
	h := &c.page.hist
	for _, e := range h.entries {
		if e.key == key {
			c.traverseTo(h, e, true)
			return true
		}
	}
	return false
}

// Title returns the document's title.
func (c *Context) Title() string { return c.documentTitle() }

// LoopContext returns the page's current document context. Only call it on
// the page loop, e.g. from an event subscriber (subscribers run on the loop,
// where Page.Do would deadlock).
func (p *Page) LoopContext() *Context { return p.ctx }

// InnerText returns the innerText of an element (the rendered text).
func (c *Context) InnerText(n *html.Node) string { return c.innerText(n) }

// LayoutTree returns the document's layout, laying it out first if it is
// stale; nil without a document. Read it right away: it is valid until
// the document, its styles or the viewport change, and the next layout
// may take over its boxes.
func (c *Context) LayoutTree() *layout.Tree { return c.layoutTree() }

// ShadowHost returns the host of a shadow root (nil if root is not one).
func (c *Context) ShadowHost(root *html.Node) *html.Node { return c.shadowHosts.get(root) }

// Origin returns the serialized origin of the document ("null" if opaque).
func (c *Context) Origin() string { return c.origin() }

// NodeInfo is what an automation protocol shows of a node (WebDriver BiDi
// node serialization), read from the DOM without running page script.
type NodeInfo struct {
	Type         int
	LocalName    string      // elements
	NamespaceURI string      // elements; "" is null
	Attrs        [][2]string // elements: qualified name and value, in order
	Value        string      // nodeValue, when HasValue
	HasValue     bool
	Children     []*html.Node
	ShadowRoot   *html.Node // elements: the attached shadow root
	Host         *html.Node // shadow roots: their host
	Mode         string     // shadow roots: "open" or "closed"
}

// NodeInfo describes n.
func (c *Context) NodeInfo(n *html.Node) NodeInfo {
	in := NodeInfo{Type: c.nodeType(n), Children: childNodes(n)}
	switch n.Type {
	case html.ElementNode:
		in.LocalName = n.Data
		if i := strings.IndexByte(n.Data, ':'); i > 0 && n.Namespace != "" {
			in.LocalName = n.Data[i+1:]
		}
		in.NamespaceURI = elementNamespace(n)
		for _, a := range n.Attr {
			in.Attrs = append(in.Attrs, [2]string{qualifiedAttrName(a), a.Val})
		}
		in.ShadowRoot = c.shadowRoots.get(n)
	case html.TextNode, html.CommentNode, html.RawNode:
		in.Value, in.HasValue = n.Data, true
	}
	if h := c.shadowHosts.get(n); h != nil {
		in.Host, in.Mode = h, c.shadowModes.get(n)
	}
	return in
}
