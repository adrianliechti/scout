package cdp

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/browser/ax"
	"github.com/adrianliechti/scout/html"
)

func init() {
	handlers["Accessibility.enable"] = func(r *request) (any, error) { r.s.setEnabled("Accessibility", true); return nil, nil }
	handlers["Accessibility.disable"] = func(r *request) (any, error) { r.s.setEnabled("Accessibility", false); return nil, nil }
	handlers["Accessibility.getFullAXTree"] = axFullTree
	handlers["Accessibility.getRootAXNode"] = func(r *request) (any, error) {
		return r.s.onPage(func(c *browser.Context) (any, error) {
			root := ax.NewBuilder(c).Tree()
			return map[string]any{"node": r.s.target.axJSON(root)}, nil
		})
	}
	handlers["Accessibility.getPartialAXTree"] = axPartialTree
	handlers["Accessibility.getChildAXNodes"] = axChildNodes
	handlers["Accessibility.queryAXTree"] = axQueryTree
	handlers["Accessibility.getAXNodeAndAncestors"] = axNodeAndAncestors
}

// axID is the AXNodeId: the backend id of the DOM node it belongs to.
func (t *target) axID(n *ax.Node) string {
	return strconv.FormatInt(t.backendID(n.DOM), 10)
}

func axProp(name, typ string, v any) map[string]any {
	return map[string]any{"name": name, "value": map[string]any{"type": typ, "value": v}}
}

func (t *target) axJSON(n *ax.Node) map[string]any {
	out := map[string]any{
		"nodeId":           t.axID(n),
		"ignored":          n.Ignored,
		"backendDOMNodeId": t.backendID(n.DOM),
		"frameId":          t.id,
	}
	role := n.Role
	if n.Ignored {
		out["ignoredReasons"] = []any{axProp("notRendered", "boolean", true)}
		if role != "RootWebArea" {
			role = "none"
		}
	}
	out["role"] = map[string]any{"type": "role", "value": role}
	if !n.Ignored || n.Name != "" {
		out["name"] = map[string]any{"type": "computedString", "value": n.Name}
	}
	if n.Value != "" || n.States.Editable {
		v := n.Value
		if n.States.Password {
			v = strings.Repeat("•", len([]rune(v)))
		}
		out["value"] = map[string]any{"type": "string", "value": v}
	}
	props := []any{}
	st := n.States
	if st.Focusable {
		props = append(props, axProp("focusable", "booleanOrUndefined", true))
	}
	if st.Focused {
		props = append(props, axProp("focused", "booleanOrUndefined", true))
	}
	if st.Editable {
		kind := "plaintext"
		if n.DOM.Type == html.ElementNode && !strings.EqualFold(n.DOM.Data, "input") && !strings.EqualFold(n.DOM.Data, "textarea") {
			kind = "richtext"
		}
		props = append(props, axProp("editable", "token", kind), axProp("settable", "booleanOrUndefined", true))
	}
	if st.Multiline {
		props = append(props, axProp("multiline", "boolean", true))
	}
	if st.ReadOnly {
		props = append(props, axProp("readonly", "boolean", true))
	}
	if st.Required {
		props = append(props, axProp("required", "boolean", true))
	}
	if st.Disabled {
		props = append(props, axProp("disabled", "boolean", true))
	}
	if st.Invalid {
		props = append(props, axProp("invalid", "token", "true"))
	}
	if st.Checked != "" {
		props = append(props, axProp("checked", "tristate", st.Checked))
	}
	if st.Pressed != "" {
		props = append(props, axProp("pressed", "tristate", st.Pressed))
	}
	if st.Expanded != "" {
		props = append(props, axProp("expanded", "booleanOrUndefined", st.Expanded == "true"))
	}
	if st.Selected != "" {
		props = append(props, axProp("selected", "booleanOrUndefined", st.Selected == "true"))
	}
	if st.HasPopup != "" {
		props = append(props, axProp("hasPopup", "token", st.HasPopup))
	}
	if n.Level > 0 {
		props = append(props, axProp("level", "integer", n.Level))
	}
	if n.Role == "link" {
		if href := attrOf(n.DOM, "href"); href != "" {
			props = append(props, axProp("url", "string", href))
		}
	}
	out["properties"] = props
	if n.Parent != nil {
		out["parentId"] = t.axID(n.Parent)
	}
	kids := make([]string, 0, len(n.Children))
	for _, ch := range n.Children {
		kids = append(kids, t.axID(ch))
	}
	out["childIds"] = kids
	return out
}

func attrOf(n *html.Node, k string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val
		}
	}
	return ""
}

func axWalk(n *ax.Node, depth int, fn func(*ax.Node)) {
	fn(n)
	if depth == 0 {
		return
	}
	for _, ch := range n.Children {
		axWalk(ch, depth-1, fn)
	}
}

func axFullTree(r *request) (any, error) {
	var p struct {
		Depth   *int
		FrameID string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	depth := -1
	if p.Depth != nil {
		depth = *p.Depth
	}
	if p.FrameID != "" && p.FrameID != r.s.target.id {
		return nil, invalidParams("Frame with the given frameId is not found.")
	}
	t := r.s.target
	return r.s.onPage(func(c *browser.Context) (any, error) {
		root := ax.NewBuilder(c).Tree()
		nodes := []any{}
		axWalk(root, depth, func(n *ax.Node) {
			j := t.axJSON(n)
			if depth >= 0 && axDepth(n) == depth {
				j["childIds"] = []string{}
			}
			nodes = append(nodes, j)
		})
		return map[string]any{"nodes": nodes}, nil
	})
}

func axDepth(n *ax.Node) int {
	d := 0
	for p := n.Parent; p != nil; p = p.Parent {
		d++
	}
	return d
}

// axFind returns the AX node of a DOM node in a fully built tree.
func axFind(root *ax.Node, dom *html.Node) *ax.Node {
	var found *ax.Node
	var walk func(n *ax.Node) bool
	walk = func(n *ax.Node) bool {
		if n.DOM == dom {
			found = n
			return true
		}
		for _, ch := range n.Children {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	walk(root)
	return found
}

func axPartialTree(r *request) (any, error) {
	var p struct {
		nodeRef
		FetchRelatives *bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	relatives := p.FetchRelatives == nil || *p.FetchRelatives
	t := r.s.target
	return r.s.onPage(func(c *browser.Context) (any, error) {
		dom, err := r.s.resolveNodeRef(c, p.nodeRef)
		if err != nil {
			return nil, err
		}
		root := ax.NewBuilder(c).Tree()
		n := axFind(root, dom)
		if n == nil {
			// Not part of the tree (e.g. inside <head>): report as ignored.
			n = &ax.Node{DOM: dom, Role: "none", Ignored: true}
		}
		nodes := []any{t.axJSON(n)}
		if relatives {
			for a := n.Parent; a != nil; a = a.Parent {
				nodes = append(nodes, t.axJSON(a))
			}
			for _, ch := range n.Children {
				nodes = append(nodes, t.axJSON(ch))
			}
		}
		return map[string]any{"nodes": nodes}, nil
	})
}

func axChildNodes(r *request) (any, error) {
	var p struct{ ID string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(p.ID, 10, 64)
	if err != nil {
		return nil, invalidParams("Invalid ID")
	}
	t := r.s.target
	return r.s.onPage(func(c *browser.Context) (any, error) {
		dom := t.nodeByBackend(id)
		if dom == nil {
			return nil, serverError("Invalid ID")
		}
		n := axFind(ax.NewBuilder(c).Tree(), dom)
		if n == nil {
			return nil, serverError("Invalid ID")
		}
		nodes := []any{}
		for _, ch := range n.Children {
			nodes = append(nodes, t.axJSON(ch))
		}
		return map[string]any{"nodes": nodes}, nil
	})
}

func axNodeAndAncestors(r *request) (any, error) {
	var p nodeRef
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	return r.s.onPage(func(c *browser.Context) (any, error) {
		dom, err := r.s.resolveNodeRef(c, p)
		if err != nil {
			return nil, err
		}
		n := axFind(ax.NewBuilder(c).Tree(), dom)
		if n == nil {
			return nil, serverError("Node is not part of the accessibility tree")
		}
		nodes := []any{}
		for a := n; a != nil; a = a.Parent {
			nodes = append(nodes, t.axJSON(a))
		}
		return map[string]any{"nodes": nodes}, nil
	})
}

// axQueryTree backs Puppeteer's aria/ selectors: search the subtree of a node
// for non-ignored nodes matching an accessible name and/or role.
func axQueryTree(r *request) (any, error) {
	var p struct {
		nodeRef
		AccessibleName string
		Role           string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	return r.s.onPage(func(c *browser.Context) (any, error) {
		var scope *html.Node
		if p.NodeID != 0 || p.BackendNodeID != 0 || p.ObjectID != "" {
			n, err := r.s.resolveNodeRef(c, p.nodeRef)
			if err != nil {
				return nil, err
			}
			scope = n
		} else {
			scope = c.Document()
		}
		root := ax.NewBuilder(c).Tree()
		nodes := []any{}
		axWalk(root, -1, func(n *ax.Node) {
			if n.Ignored || !within(scope, n.DOM) {
				return
			}
			if p.Role != "" && n.Role != p.Role {
				return
			}
			if p.AccessibleName != "" && n.Name != p.AccessibleName {
				return
			}
			if n.Role == "StaticText" && p.Role != "StaticText" {
				// Chrome excludes text leaves unless asked for by role.
				return
			}
			nodes = append(nodes, t.axJSON(n))
		})
		return map[string]any{"nodes": nodes}, nil
	})
}

// within reports whether n is scope or a (shadow-including) descendant.
func within(scope, n *html.Node) bool {
	for x := n; x != nil; x = x.Parent {
		if x == scope {
			return true
		}
	}
	return scope.Type == html.DocumentNode
}
