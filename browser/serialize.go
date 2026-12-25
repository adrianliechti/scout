package browser

import (
	"strings"

	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

// HTML fragment serialization as specified for innerHTML/outerHTML.

var rawTextParents = map[string]bool{
	"style": true, "script": true, "xmp": true, "iframe": true, "noembed": true,
	"noframes": true, "plaintext": true, "noscript": true,
}

func (c *Context) serializeChildren(sb *strings.Builder, n *html.Node) {
	if isTag(n, "template") {
		if frag := c.templateContent.get(n); frag != nil {
			n = frag
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.serialize(sb, ch, n)
	}
}

func (c *Context) serialize(sb *strings.Builder, n, parent *html.Node) {
	switch n.Type {
	case html.ElementNode:
		sb.WriteByte('<')
		sb.WriteString(n.Data)
		for _, a := range n.Attr {
			sb.WriteByte(' ')
			if a.Namespace != "" {
				switch a.Namespace {
				case "xlink", "xml", "xmlns":
					sb.WriteString(a.Namespace)
					sb.WriteByte(':')
				}
			}
			sb.WriteString(a.Key)
			sb.WriteString(`="`)
			escapeAttr(sb, a.Val)
			sb.WriteByte('"')
		}
		sb.WriteByte('>')
		if n.Namespace == "" && voidElements[n.Data] {
			return
		}
		if n.Namespace == "" && (n.Data == "pre" || n.Data == "textarea" || n.Data == "listing") {
			if f := n.FirstChild; f != nil && f.Type == html.TextNode && strings.HasPrefix(f.Data, "\n") {
				sb.WriteByte('\n')
			}
		}
		c.serializeShadow(sb, n)
		c.serializeChildren(sb, n)
		sb.WriteString("</")
		sb.WriteString(n.Data)
		sb.WriteByte('>')
	case html.TextNode:
		if parent != nil && parent.Type == html.ElementNode && parent.Namespace == "" && rawTextParents[parent.Data] && (parent.Data != "noscript" || c.scripting) {
			sb.WriteString(n.Data)
			return
		}
		escapeText(sb, n.Data)
	case html.CommentNode:
		sb.WriteString("<!--")
		sb.WriteString(n.Data)
		sb.WriteString("-->")
	case html.DoctypeNode:
		sb.WriteString("<!DOCTYPE ")
		sb.WriteString(n.Data)
		pub, sys := "", ""
		for _, a := range n.Attr {
			switch a.Key {
			case "public":
				pub = a.Val
			case "system":
				sys = a.Val
			}
		}
		if pub != "" {
			sb.WriteString(` PUBLIC "` + pub + `"`)
			if sys != "" {
				sb.WriteString(` "` + sys + `"`)
			}
		} else if sys != "" {
			sb.WriteString(` SYSTEM "` + sys + `"`)
		}
		sb.WriteByte('>')
	case html.DocumentNode:
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			c.serialize(sb, ch, n)
		}
	case html.RawNode:
		if t, ok := c.piTarget.lookup(n); ok {
			sb.WriteString("<?" + t + " " + n.Data + "?>")
		} else {
			sb.WriteString(n.Data)
		}
	}
}

func escapeText(sb *strings.Builder, s string) {
	for _, r := range s {
		switch r {
		case '&':
			sb.WriteString("&amp;")
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		case ' ':
			sb.WriteString("&nbsp;")
		default:
			sb.WriteRune(r)
		}
	}
}

func escapeAttr(sb *strings.Builder, s string) {
	for _, r := range s {
		switch r {
		case '&':
			sb.WriteString("&amp;")
		case '"':
			sb.WriteString("&quot;")
		case ' ':
			sb.WriteString("&nbsp;")
		case '<': // HTML serialization escapes < and > in attribute values too
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		default:
			sb.WriteRune(r)
		}
	}
}

// InnerHTML serializes n's children.
func (c *Context) InnerHTML(n *html.Node) string {
	if s, ok := c.xmlMarkupHook(n, true); ok { // XML documents (xml.go)
		return s
	}
	var sb strings.Builder
	c.serializeChildren(&sb, n)
	return sb.String()
}

// OuterHTML serializes n.
func (c *Context) OuterHTML(n *html.Node) string {
	if s, ok := c.xmlMarkupHook(n, false); ok { // XML documents (xml.go)
		return s
	}
	var sb strings.Builder
	c.serialize(&sb, n, n.Parent)
	return sb.String()
}

// DocumentHTML serializes the whole document, including the doctype.
func (c *Context) DocumentHTML() string {
	var sb strings.Builder
	for ch := c.doc.FirstChild; ch != nil; ch = ch.NextSibling {
		c.serialize(&sb, ch, c.doc)
		if ch.Type == html.DoctypeNode {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// extractTemplates moves <template> children into content fragments, as the
// HTML parser does in browsers. x/net/html keeps them as regular children.
func (c *Context) extractTemplates(root *html.Node) {
	var templates []*html.Node
	if isTag(root, "template") {
		templates = append(templates, root)
	}
	c.adoptParsedPI(root)
	walkDescendants(root, func(n *html.Node) bool {
		if isTag(n, "template") {
			templates = append(templates, n)
		}
		c.adoptParsedPI(n)
		return true
	})
	// Innermost first so nested templates end up in their own content.
	for i := len(templates) - 1; i >= 0; i-- {
		t := templates[i]
		if c.templateContent.get(t) != nil {
			continue
		}
		frag := c.newTemplateContent(t)
		for ch := t.FirstChild; ch != nil; {
			next := ch.NextSibling
			t.RemoveChild(ch)
			frag.AppendChild(ch)
			ch = next
		}
		c.setTemplateContent(t, frag)
	}
}

// adoptParsedPI moves the target of a processing instruction the HTML
// parser (internal/htmlparse) made, which it keeps in Namespace, to
// c.piTarget.
func (c *Context) adoptParsedPI(n *html.Node) {
	if n.Type == html.RawNode && n.Namespace != "" {
		c.piTarget.set(n, n.Namespace)
		n.Namespace = ""
	}
}

func (c *Context) newFragment() *html.Node {
	f := &html.Node{Type: html.DocumentNode}
	c.fragments.set(f, true)
	return f
}

// Fragment parsing uses the context's local name, integration-point
// attributes and nearest form ancestor. The tree builder reads the context
// but inserts its nodes into a separate root.
func parseContextFor(n *html.Node) *html.Node {
	if n.Namespace != "" && n.Namespace != "svg" && n.Namespace != "math" {
		// XML and null-namespace contexts parse like a generic HTML element.
		return &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div, Parent: n.Parent}
	}
	local := elementLocalName(n)
	a := atom.Lookup([]byte(local))
	if n.Data == local && n.DataAtom == a {
		return n
	}
	return &html.Node{Type: html.ElementNode, Data: local, DataAtom: a, Namespace: n.Namespace, Attr: n.Attr, Parent: n.Parent}
}

// parseFragment parses markup in the context of element ctxNode. Scripts in
// the result are marked as already started so they never execute.
func (c *Context) parseFragment(markup string, ctxNode *html.Node) []*html.Node {
	origCtx := ctxNode
	if origCtx == nil {
		origCtx = c.doc
	}
	if !c.forceHTMLParse {
		if nodes, ok := c.xmlFragmentHook(markup, origCtx); ok { // XML documents (xml.go)
			return nodes
		}
	}
	if isTag(origCtx, "template") {
		if f := c.templateContent.get(origCtx); f != nil {
			origCtx = f
		}
	}
	if ctxNode == nil || ctxNode.Type != html.ElementNode {
		ctxNode = newElement("body", "")
	}
	ctxForParse := parseContextFor(ctxNode)
	nodes, err := htmlparse.ParseFragmentWithOptions(strings.NewReader(markup), ctxForParse, htmlparse.ParseOptionEnableScripting(c.scripting))
	if err != nil {
		return nil
	}
	for _, n := range nodes {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
		c.extractTemplates(n)
	}
	c.finishParsedNodes(nodes)
	if c.dsdParse {
		// Declarative shadow roots (setHTMLUnsafe); top-level templates
		// attach to the context element.
		holder := c.newFragment()
		c.nodeDocs.set(holder, c.ownerDocument(origCtx))
		defer c.nodeDocs.del(holder)
		defer c.fragments.del(holder)
		for _, n := range nodes {
			holder.AppendChild(n)
		}
		var host *html.Node
		if origCtx.Type == html.ElementNode && !isTag(origCtx, "template") && !c.dsdNoContextHost {
			host = origCtx
		}
		c.attachDeclarativeShadows(holder, host)
		nodes = childNodes(holder)
		for _, n := range nodes {
			holder.RemoveChild(n)
		}
	}
	var created []*html.Node
	for _, n := range nodes {
		c.walkShadowIncluding(n, func(d *html.Node) {
			if d.Type == html.ElementNode {
				created = append(created, d)
			}
		})
	}
	for _, n := range created {
		// The parser takes an element's "is" value from its attribute.
		if is, ok := getAttr(n, "is"); ok && n.Namespace == "" {
			c.ceInit()
			c.ce.isValues.set(n, is)
		}
	}
	if !c.inertNode(origCtx) {
		c.elementsCreatedAsync(created)
	}
	return nodes
}

// finishParsedNodes runs the steps shared by fragment parsing and
// DOMParser, where all the nodes arrive together. Process each open
// details in tree order so the first member of a named group stays open.
func (c *Context) finishParsedNodes(nodes []*html.Node) {
	var open map[string]bool
	visit := func(n *html.Node) bool {
		if isScriptElement(n) {
			c.startedScripts.set(n, true)
			c.nonAsync.set(n, true)
		} else if isTag(n, "details") && hasAttr(n, "open") {
			c.detailsToggle(n, true)
			if name := attr(n, "name"); name != "" {
				if open == nil {
					open = make(map[string]bool)
				}
				if open[name] {
					c.removeAttribute(n, "open")
				}
				open[name] = true
			}
		}
		return true
	}
	for _, n := range nodes {
		visit(n)
		walkDescendants(n, visit)
	}
}
