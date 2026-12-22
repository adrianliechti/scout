package browser

import (
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// Shadow DOM: attaching shadow roots (DOM §4.2.2.2), declarative shadow
// roots (HTML §4.12.3), serialization with shadow roots and slots.

type shadowInfo struct {
	delegatesFocus bool
	clonable       bool
	serializable   bool
	declarative    bool
	manualSlots    bool
	// availableToInternals: attached while the host was a custom element
	// (or declaratively), so ElementInternals.shadowRoot reveals it.
	availableToInternals bool
}

type shadowInit struct {
	mode                                                string
	delegatesFocus, clonable, serializable, manualSlots bool
	declarative                                         bool
}

var validShadowHosts = map[string]bool{"article": true, "aside": true, "blockquote": true, "body": true, "div": true,
	"footer": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true, "main": true,
	"nav": true, "p": true, "section": true, "span": true}

func (c *Context) shadowOf(root *html.Node) *shadowInfo {
	if c.shadowInfos == nil {
		c.shadowInfos = map[*html.Node]*shadowInfo{}
	}
	si := c.shadowInfos[root]
	if si == nil {
		si = &shadowInfo{}
		c.shadowInfos[root] = si
	}
	return si
}

// attachShadowRoot implements "attach a shadow root". It returns the error
// message of the NotSupportedError to throw, if any.
func (c *Context) attachShadowRoot(host *html.Node, init shadowInit) (*html.Node, string) {
	if host.Type != html.ElementNode || host.Namespace != "" {
		return nil, "This element does not support attachShadow"
	}
	_, hasIs := c.ce.isValues[host]
	if !validShadowHosts[host.Data] && !validCustomElementName(host.Data) {
		return nil, "This element does not support attachShadow"
	}
	if validCustomElementName(host.Data) || hasIs {
		if def := c.lookupCustomDef(c.ownerDocument(host), host.Namespace, host.Data, c.ce.isValues[host]); def != nil && def.disableShadow {
			return nil, "attachShadow() is disabled by disabledFeatures static field."
		}
	}
	if cur := c.shadowRoots[host]; cur != nil {
		si := c.shadowOf(cur)
		if !si.declarative || c.shadowModes[cur] != init.mode {
			return nil, "Shadow root cannot be created on a host which already hosts a shadow tree."
		}
		c.replaceChildren(cur, nil)
		si.declarative = false
		return cur, ""
	}
	root := c.newFragment()
	c.shadowRoots[host] = root
	c.shadowHosts[root] = host
	c.shadowModes[root] = init.mode
	c.cssShadowAttached(host)
	si := c.shadowOf(root)
	si.delegatesFocus = init.delegatesFocus
	si.clonable = init.clonable
	si.serializable = init.serializable
	si.manualSlots = init.manualSlots
	si.declarative = init.declarative
	if s := c.customState[host]; s == "precustomized" || s == "custom" || init.declarative {
		si.availableToInternals = true
	}
	return root, ""
}

// attachDeclarativeShadows turns <template shadowrootmode> children into
// their parent's shadow root, throughout the subtree of n (including
// template contents and the new shadow roots). Top-level templates of n
// attach to host (n itself when it is an element).
func (c *Context) attachDeclarativeShadows(n, host *html.Node) {
	if host == nil && n.Type == html.ElementNode {
		host = n
	}
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		if isTag(ch, "template") && host != nil && c.shadowRoots[host] == nil {
			mode := strings.ToLower(attr(ch, "shadowrootmode"))
			if mode == "open" || mode == "closed" {
				root, msg := c.attachShadowRoot(host, shadowInit{mode: mode,
					delegatesFocus: hasAttr(ch, "shadowrootdelegatesfocus"),
					clonable:       hasAttr(ch, "shadowrootclonable"),
					serializable:   hasAttr(ch, "shadowrootserializable"),
					declarative:    true})
				if msg == "" {
					src := ch
					if content := c.templateContent[ch]; content != nil {
						src = content
					}
					for x := src.FirstChild; x != nil; {
						nx := x.NextSibling
						src.RemoveChild(x)
						root.AppendChild(x)
						x = nx
					}
					n.RemoveChild(ch)
					c.attachDeclarativeShadows(root, nil)
					ch = next
					continue
				}
			}
		}
		if isTag(ch, "template") {
			if content := c.templateContent[ch]; content != nil {
				c.attachDeclarativeShadows(content, nil)
			}
		}
		if ch.Type == html.ElementNode {
			c.attachDeclarativeShadows(ch, nil)
		}
		ch = next
	}
}

func (c *Context) parseShadowInit(v js.Value) shadowInit {
	o, ok := asObj(v)
	if !ok {
		c.throwType("Failed to execute 'attachShadow' on 'Element': parameter 1 is not of type 'ShadowRootInit'.")
	}
	var init shadowInit
	m := jsGet(o, "mode")
	if m.IsUndefined() {
		c.throwType("Failed to execute 'attachShadow' on 'Element': Failed to read the 'mode' property from 'ShadowRootInit': Required member is undefined.")
	}
	init.mode = toStr(m)
	if init.mode != "open" && init.mode != "closed" {
		c.throwType("Failed to execute 'attachShadow' on 'Element': Failed to read the 'mode' property from 'ShadowRootInit': The provided value '%s' is not a valid enum value of type ShadowRootMode.", init.mode)
	}
	b := func(k string) bool { v := jsGet(o, k); return !v.IsUndefined() && v.Truthy() }
	init.delegatesFocus = b("delegatesFocus")
	init.clonable = b("clonable")
	init.serializable = b("serializable")
	if sa := jsGet(o, "slotAssignment"); !sa.IsUndefined() {
		switch toStr(sa) {
		case "manual":
			init.manualSlots = true
		case "named":
		default:
			c.throwType("Failed to execute 'attachShadow' on 'Element': The provided value '%s' is not a valid enum value of type SlotAssignmentMode.", toStr(sa))
		}
	}
	return init
}

func (c *Context) installShadowDOM(elem, shadow *class) {
	elem.method("attachShadow", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		init := c.parseShadowInit(call.Arg(0))
		root, msg := c.attachShadowRoot(n, init)
		if msg != "" {
			return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'attachShadow' on 'Element': "+msg)
		}
		return c.wrap(root), nil
	})
	elem.getter("shadowRoot", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if r := c.shadowRoots[n]; r != nil && c.shadowModes[r] == "open" {
			return c.wrap(r), nil
		}
		return js.Null, nil
	})
	assignedSlot := func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		s := c.assignedSlot(n)
		if s == nil {
			return js.Null, nil
		}
		// Only slots in open shadow roots are revealed.
		if r := rootOf(s); c.shadowModes[r] != "open" {
			return js.Null, nil
		}
		return c.wrap(s), nil
	}
	elem.getter("assignedSlot", assignedSlot)
	if text := c.classes()["Text"]; text != nil {
		text.getter("assignedSlot", assignedSlot) // Slottable
	}

	c.defineHandlerProps(shadow.proto, []string{"slotchange"})
	shadow.getter("host", func(this js.Value) (js.Value, error) { return c.wrap(c.shadowHosts[c.thisNode(this)]), nil })
	shadow.getter("mode", func(this js.Value) (js.Value, error) { return js.Str(c.shadowModes[c.thisNode(this)]), nil })
	shadow.getter("delegatesFocus", func(this js.Value) (js.Value, error) {
		return js.Bool(c.shadowOf(c.thisNode(this)).delegatesFocus), nil
	})
	shadow.getter("clonable", func(this js.Value) (js.Value, error) { return js.Bool(c.shadowOf(c.thisNode(this)).clonable), nil })
	shadow.getter("serializable", func(this js.Value) (js.Value, error) {
		return js.Bool(c.shadowOf(c.thisNode(this)).serializable), nil
	})
	shadow.getter("slotAssignment", func(this js.Value) (js.Value, error) {
		if c.shadowOf(c.thisNode(this)).manualSlots {
			return js.Str("manual"), nil
		}
		return js.Str("named"), nil
	})
	shadow.method("getHTML", func(call *js.Call) (js.Value, error) {
		return js.Str(c.getHTML(c.thisNode(call.This()), call.Arg(0))), nil
	})
}

// getHTML implements Element/ShadowRoot getHTML(options).
func (c *Context) getHTML(n *html.Node, opts js.Value) string {
	serializable := false
	include := map[*html.Node]bool{}
	if o, ok := asObj(opts); ok {
		if v := jsGet(o, "serializableShadowRoots"); !v.IsUndefined() {
			serializable = v.Truthy()
		}
		if v, ok := asObj(jsGet(o, "shadowRoots")); ok {
			if n, ok := arrayLen(v); ok {
				for i := range n {
					if r := c.nodeArg(jsGet(v, itoaPos(i))); r != nil {
						include[r] = true
					}
				}
			}
		}
	}
	prev := c.serialShadows
	c.serialShadows = func(host *html.Node) *html.Node {
		r := c.shadowRoots[host]
		if r == nil {
			return nil
		}
		if (serializable && c.shadowOf(r).serializable) || include[r] {
			return r
		}
		return nil
	}
	defer func() { c.serialShadows = prev }()
	var sb strings.Builder
	if n.Type == html.ElementNode {
		c.serializeShadow(&sb, n)
	}
	c.serializeChildren(&sb, n)
	return sb.String()
}

func itoaPos(i int) string { // strconv-free index formatting
	var b [20]byte
	p := len(b)
	for {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
		if i == 0 {
			break
		}
	}
	return string(b[p:])
}

// serializeShadow writes host's shadow root as a declarative template when
// getHTML asked for it.
func (c *Context) serializeShadow(sb *strings.Builder, host *html.Node) {
	if c.serialShadows == nil {
		return
	}
	r := c.serialShadows(host)
	if r == nil {
		return
	}
	si := c.shadowOf(r)
	sb.WriteString(`<template shadowrootmode="`)
	sb.WriteString(c.shadowModes[r])
	sb.WriteByte('"')
	if si.delegatesFocus {
		sb.WriteString(` shadowrootdelegatesfocus=""`)
	}
	if si.serializable {
		sb.WriteString(` shadowrootserializable=""`)
	}
	if si.clonable {
		sb.WriteString(` shadowrootclonable=""`)
	}
	sb.WriteByte('>')
	c.serializeChildren(sb, r)
	sb.WriteString("</template>")
}

// cloneShadow clones a clonable shadow root of host onto the copy.
func (c *Context) cloneShadow(host, copy *html.Node) {
	r := c.shadowRoots[host]
	if r == nil || !c.shadowOf(r).clonable {
		return
	}
	si := c.shadowOf(r)
	nr, msg := c.attachShadowRoot(copy, shadowInit{mode: c.shadowModes[r], delegatesFocus: si.delegatesFocus,
		clonable: true, serializable: si.serializable, manualSlots: si.manualSlots, declarative: si.declarative})
	if msg != "" {
		return
	}
	for ch := r.FirstChild; ch != nil; ch = ch.NextSibling {
		nr.AppendChild(c.cloneNodeTree(ch, true))
	}
}

// ---------------------------------------------------------------------------
// Slots

// slotName returns the name a slottable is assigned by.
func slottableName(n *html.Node) string {
	if n.Type == html.ElementNode {
		return attr(n, "slot")
	}
	return ""
}

func isSlot(n *html.Node) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data == "slot"
}

// assignedSlot implements "find a slot" for slottable n.
func (c *Context) assignedSlot(n *html.Node) *html.Node {
	if n == nil || (n.Type != html.ElementNode && n.Type != html.TextNode) || n.Parent == nil {
		return nil
	}
	root := c.shadowRoots[n.Parent]
	if root == nil {
		return nil
	}
	if c.shadowOf(root).manualSlots {
		var found *html.Node
		walkDescendants(root, func(s *html.Node) bool {
			if found == nil && isSlot(s) {
				for _, m := range c.manualAssigned[s] {
					if m == n {
						found = s
					}
				}
			}
			return found == nil
		})
		return found
	}
	name := slottableName(n)
	return findFirst(root, func(s *html.Node) bool { return isSlot(s) && attr(s, "name") == name })
}

// slottables implements "find slottables" for slot s.
func (c *Context) slottables(s *html.Node) []*html.Node {
	root := rootOf(s)
	host := c.shadowHosts[root]
	if host == nil {
		return nil
	}
	var out []*html.Node
	if c.shadowOf(root).manualSlots {
		for _, m := range c.manualAssigned[s] {
			if m.Parent == host && c.assignedSlot(m) == s {
				out = append(out, m)
			}
		}
		return out
	}
	for ch := host.FirstChild; ch != nil; ch = ch.NextSibling {
		if (ch.Type == html.ElementNode || ch.Type == html.TextNode) && c.assignedSlot(ch) == s {
			out = append(out, ch)
		}
	}
	return out
}

// flattenedSlottables implements "find flattened slottables".
func (c *Context) flattenedSlottables(s *html.Node) []*html.Node {
	var out []*html.Node
	list := c.slottables(s)
	if len(list) == 0 {
		for ch := s.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode || ch.Type == html.TextNode {
				list = append(list, ch)
			}
		}
	}
	for _, n := range list {
		if isSlot(n) && c.shadowHosts[rootOf(n)] != nil {
			out = append(out, c.flattenedSlottables(n)...)
		} else {
			out = append(out, n)
		}
	}
	return out
}

func (c *Context) installSlots(slot *class) {
	vm := c.realm()
	assigned := func(call *js.Call, elementsOnly bool) js.Value {
		s := c.thisElement(call.This())
		flatten := false
		if o, ok := asObj(call.Arg(0)); ok {
			if v := jsGet(o, "flatten"); !v.IsUndefined() {
				flatten = v.Truthy()
			}
		}
		var list []*html.Node
		if flatten {
			list = c.flattenedSlottables(s)
		} else {
			list = c.slottables(s)
		}
		var out []any
		for _, n := range list {
			if elementsOnly && n.Type != html.ElementNode {
				continue
			}
			out = append(out, c.wrap(n))
		}
		return toValue(vm, out).Object().Value()
	}
	slot.method("assignedNodes", func(call *js.Call) (js.Value, error) { return assigned(call, false), nil })
	slot.method("assignedElements", func(call *js.Call) (js.Value, error) { return assigned(call, true), nil })
	slot.method("assign", func(call *js.Call) (js.Value, error) {
		s := c.thisElement(call.This())
		if c.manualAssigned == nil {
			c.manualAssigned = map[*html.Node][]*html.Node{}
		}
		var nodes []*html.Node
		seen := map[*html.Node]bool{}
		for _, a := range call.Args() {
			n := c.nodeArg(a)
			if n == nil || (n.Type != html.ElementNode && n.Type != html.TextNode) {
				return js.Undefined, js.TypeError("Failed to execute 'assign' on 'HTMLSlotElement': The provided value is not of type '(Element or Text)'.")
			}
			if seen[n] {
				continue
			}
			seen[n] = true
			// A node is manually assigned to at most one slot.
			for other, list := range c.manualAssigned {
				if other == s {
					continue
				}
				for i, m := range list {
					if m == n {
						c.manualAssigned[other] = append(list[:i:i], list[i+1:]...)
						break
					}
				}
			}
			nodes = append(nodes, n)
		}
		c.manualAssigned[s] = nodes
		c.mutationVersion++
		if root := rootOf(s); c.shadowHosts[root] != nil {
			c.refreshSlots(root)
		}
		return js.Undefined, nil
	})
}
