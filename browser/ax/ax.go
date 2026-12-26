// Package ax builds the accessibility tree of a document, as browsers
// expose it to screen readers: each element's ARIA role, accessible name
// and value, heading level and states (checked, expanded, disabled, ...),
// with the nodes assistive technology ignores marked. The agent's view of a
// page (agent), the Accessibility domain of the CDP server (cdp) and the
// computed role and label of WebDriver (webdriver) are made from it.
package ax

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
)

// Node is one accessibility node.
type Node struct {
	DOM      *html.Node
	Role     string
	Name     string
	Value    string
	Level    int // headings
	Ignored  bool
	States   States
	Children []*Node
	Parent   *Node
}

// States holds the boolean/tri-state properties of a node. Empty strings
// mean "not applicable".
type States struct {
	Checked   string // "true", "false", "mixed"
	Expanded  string
	Selected  string
	Pressed   string
	Disabled  bool
	Focused   bool
	Focusable bool
	Editable  bool
	Required  bool
	ReadOnly  bool
	Multiline bool
	Invalid   bool
	HasPopup  string
	Password  bool
}

// Interactive reports whether the node is something an agent can act on.
func (n *Node) Interactive() bool {
	switch n.Role {
	case "button", "link", "textbox", "searchbox", "combobox", "listbox", "checkbox", "radio", "switch",
		"slider", "spinbutton", "menuitem", "menuitemcheckbox", "menuitemradio", "option", "tab",
		"treeitem", "DisclosureTriangle":
		return !n.Ignored
	}
	return !n.Ignored && n.States.Focusable && (n.Name != "" || n.States.Editable)
}

// Builder computes accessibility nodes for one document.
type Builder struct {
	c       *browser.Context
	w       *browser.Context // c's private world, for the builder's scripts
	focused *html.Node
	byID    map[string]*html.Node
	labels  map[*html.Node][]*html.Node // control -> labels
	built   map[*html.Node]*Node
}

// NewBuilder prepares a builder for the context's current document.
func NewBuilder(c *browser.Context) *Builder {
	// The builder's scripts run in the private world: like Chrome's native
	// accessibility tree, it calls no getter or method the page replaced.
	w := c.PrivateWorld()
	b := &Builder{c: c, w: w, byID: map[string]*html.Node{}, labels: map[*html.Node][]*html.Node{}, built: map[*html.Node]*Node{}}
	if v, err := w.Evaluate("document.activeElement"); err == nil {
		b.focused = w.NodeOf(v)
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if id := attr(n, "id"); id != "" {
				if _, dup := b.byID[id]; !dup {
					b.byID[id] = n
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
		if root, _ := c.ShadowRoot(n); root != nil {
			walk(root)
		}
	}
	walk(c.Document())
	// labels
	var walkLabels func(n *html.Node)
	walkLabels = func(n *html.Node) {
		if isTag(n, "label") {
			if f := attr(n, "for"); f != "" {
				if t := b.byID[f]; t != nil {
					b.labels[t] = append(b.labels[t], n)
				}
			} else if ctl := firstLabelable(n); ctl != nil {
				b.labels[ctl] = append(b.labels[ctl], n)
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walkLabels(ch)
		}
	}
	walkLabels(c.Document())
	return b
}

// Tree builds the full tree rooted at the document (role RootWebArea).
func (b *Builder) Tree() *Node {
	doc := b.c.Document()
	root := &Node{DOM: doc, Role: "RootWebArea", Name: b.title()}
	b.built[doc] = root
	b.children(root, doc, false)
	return root
}

// title is document.title, read in Go so it works on frozen pages and
// pages with scripts disabled.
func (b *Builder) title() string { return b.c.Title() }

func (b *Builder) children(parent *Node, n *html.Node, hidden bool) {
	if n.Type == html.ElementNode && b.c.IsConnected(n) && b.c.SkipsContents(n) {
		hidden = true // content-visibility: hidden (auto's skipped contents stay)
	}
	kids := n.FirstChild
	if root, _ := b.c.ShadowRoot(n); root != nil {
		// Composed tree: render the shadow root instead of light children
		// (slotted children are not tracked separately).
		kids = root.FirstChild
	}
	for ch := kids; ch != nil; ch = ch.NextSibling {
		switch ch.Type {
		case html.ElementNode:
			if isTag(ch, "script", "style", "template", "noscript", "head", "meta", "link", "title") {
				continue
			}
			node := b.element(ch, hidden)
			node.Parent = parent
			parent.Children = append(parent.Children, node)
			b.children(node, ch, hidden || node.Ignored && b.hiddenSubtree(ch))
		case html.TextNode:
			txt := collapse(ch.Data)
			if txt == "" {
				continue
			}
			ignored := hidden || !b.visible(ch.Parent)
			parent.Children = append(parent.Children, &Node{DOM: ch, Role: "StaticText", Name: txt, Ignored: ignored, Parent: parent})
		}
	}
}

func (b *Builder) hiddenSubtree(n *html.Node) bool {
	return !b.visible(n) || attr(n, "aria-hidden") == "true"
}

func (b *Builder) visible(n *html.Node) bool {
	if n == nil {
		return false
	}
	if n.Type != html.ElementNode {
		return true
	}
	return b.c.IsVisible(n)
}

// Node returns the accessibility node of a DOM element (building it alone).
func (b *Builder) Node(n *html.Node) *Node {
	if x := b.built[n]; x != nil {
		return x
	}
	return b.element(n, false)
}

func (b *Builder) element(n *html.Node, hidden bool) *Node {
	node := &Node{DOM: n}
	b.built[n] = node
	node.Role = b.role(n)
	if hidden || b.hiddenSubtree(n) {
		node.Ignored = true
	}
	if node.Role == "none" || node.Role == "presentation" {
		node.Ignored = true
	}
	if node.Role == "heading" {
		node.Level = headingLevel(n)
	}
	node.Name = b.name(n, node.Role)
	b.states(node)
	node.Value = b.value(n, node)
	return node
}

// ---------------------------------------------------------------------------
// Roles

var tagRoles = map[string]string{
	"button": "button", "textarea": "textbox", "ul": "list", "ol": "list", "menu": "list", "li": "listitem",
	"nav": "navigation", "main": "main", "aside": "complementary", "article": "article", "dialog": "dialog",
	"table": "table", "tr": "row", "td": "cell", "th": "columnheader", "thead": "rowgroup", "tbody": "rowgroup",
	"tfoot": "rowgroup", "p": "paragraph", "label": "LabelText", "fieldset": "group", "legend": "legend",
	"details": "group", "summary": "DisclosureTriangle", "progress": "progressbar", "meter": "meter",
	"output": "status", "iframe": "Iframe", "hr": "separator", "blockquote": "blockquote", "code": "code",
	"figure": "figure", "figcaption": "Figcaption", "strong": "strong", "b": "generic", "em": "emphasis",
	"i": "generic", "div": "generic", "span": "generic", "option": "option", "optgroup": "group",
	"datalist": "listbox", "dl": "DescriptionList", "dt": "term", "dd": "definition", "caption": "caption",
	"pre": "generic", "address": "group", "search": "search", "mark": "mark", "time": "time",
	"svg": "image", "math": "math", "canvas": "Canvas", "video": "Video", "audio": "Audio", "abbr": "Abbr",
	"sub": "subscript", "sup": "superscript", "del": "deletion", "ins": "insertion", "s": "deletion",
	"html": "generic", "body": "generic", "picture": "generic", "small": "generic", "u": "generic",
	"form": "form", "section": "region", "header": "banner", "footer": "contentinfo", "hgroup": "group",
	"menuitem": "menuitem", "map": "generic",
}

func (b *Builder) role(n *html.Node) string {
	if r := strings.Fields(attr(n, "role")); len(r) > 0 {
		return r[0]
	}
	tag := strings.ToLower(n.Data)
	switch tag {
	case "a", "area":
		if hasAttr(n, "href") {
			return "link"
		}
		return "generic"
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return "heading"
	case "img":
		if v, ok := getAttr(n, "alt"); ok && v == "" {
			return "none"
		}
		return "image"
	case "input":
		switch strings.ToLower(attr(n, "type")) {
		case "button", "submit", "reset", "image", "file", "color":
			return "button"
		case "checkbox":
			return "checkbox"
		case "radio":
			return "radio"
		case "range":
			return "slider"
		case "number":
			return "spinbutton"
		case "search":
			if hasAttr(n, "list") {
				return "combobox"
			}
			return "searchbox"
		case "hidden":
			return "none"
		default:
			if hasAttr(n, "list") {
				return "combobox"
			}
			return "textbox"
		}
	case "select":
		if hasAttr(n, "multiple") {
			return "listbox"
		}
		if sz, err := strconv.Atoi(attr(n, "size")); err == nil && sz > 1 {
			return "listbox"
		}
		return "combobox"
	case "form":
		if attr(n, "aria-label") == "" && attr(n, "aria-labelledby") == "" && attr(n, "name") == "" {
			return "form"
		}
		return "form"
	case "section":
		if attr(n, "aria-label") != "" || attr(n, "aria-labelledby") != "" {
			return "region"
		}
		return "generic"
	case "header", "footer":
		for p := n.Parent; p != nil; p = p.Parent {
			if isTag(p, "article", "aside", "main", "nav", "section") {
				if tag == "header" {
					return "SectionHeader"
				}
				return "SectionFooter"
			}
		}
	}
	if r, ok := tagRoles[tag]; ok {
		return r
	}
	if n.Namespace != "" {
		return "generic"
	}
	if b.isEditableHost(n) {
		return "textbox"
	}
	return "generic"
}

func (b *Builder) isEditableHost(n *html.Node) bool {
	v, ok := getAttr(n, "contenteditable")
	return ok && (v == "" || strings.EqualFold(v, "true") || strings.EqualFold(v, "plaintext-only"))
}

func headingLevel(n *html.Node) int {
	if l, err := strconv.Atoi(attr(n, "aria-level")); err == nil && l > 0 {
		return l
	}
	if len(n.Data) == 2 && n.Data[0] == 'h' {
		return int(n.Data[1] - '0')
	}
	return 2
}

// ---------------------------------------------------------------------------
// Names (a simplified accessible name computation)

var nameFromContent = map[string]bool{
	"button": true, "link": true, "heading": true, "cell": true, "columnheader": true, "rowheader": true,
	"option": true, "menuitem": true, "menuitemcheckbox": true, "menuitemradio": true, "tab": true,
	"checkbox": true, "radio": true, "switch": true, "treeitem": true, "tooltip": true, "row": true,
	"DisclosureTriangle": true, "LabelText": true, "legend": true, "caption": true, "term": true,
	"StaticText": true, "listitem": false,
}

func (b *Builder) name(n *html.Node, role string) string {
	if ids := strings.Fields(attr(n, "aria-labelledby")); len(ids) > 0 {
		var parts []string
		for _, id := range ids {
			if t := b.byID[id]; t != nil {
				parts = append(parts, b.textOf(t))
			}
		}
		if s := collapse(strings.Join(parts, " ")); s != "" {
			return s
		}
	}
	if s := collapse(attr(n, "aria-label")); s != "" {
		return s
	}
	tag := strings.ToLower(n.Data)
	switch tag {
	case "input", "select", "textarea", "meter", "progress", "output":
		typ := strings.ToLower(attr(n, "type"))
		if tag == "input" && (typ == "button" || typ == "submit" || typ == "reset") {
			if v, ok := getAttr(n, "value"); ok {
				return collapse(v)
			}
			if typ == "submit" {
				return "Submit"
			}
			if typ == "reset" {
				return "Reset"
			}
		}
		if tag == "input" && typ == "image" {
			if s := collapse(attr(n, "alt")); s != "" {
				return s
			}
		}
		if ls := b.labels[n]; len(ls) > 0 {
			var parts []string
			for _, l := range ls {
				parts = append(parts, b.labelText(l, n))
			}
			if s := collapse(strings.Join(parts, " ")); s != "" {
				return s
			}
		}
		if s := collapse(attr(n, "title")); s != "" {
			return s
		}
		if s := collapse(attr(n, "placeholder")); s != "" {
			return s
		}
		if tag == "input" && typ == "file" {
			return "Choose File"
		}
		return ""
	case "img", "area":
		if s := collapse(attr(n, "alt")); s != "" {
			return s
		}
	case "fieldset":
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if isTag(ch, "legend") {
				return b.textOf(ch)
			}
		}
	case "table":
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if isTag(ch, "caption") {
				return b.textOf(ch)
			}
		}
	case "figure":
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if isTag(ch, "figcaption") {
				return b.textOf(ch)
			}
		}
	case "svg":
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode && ch.Data == "title" {
				return b.textOf(ch)
			}
		}
	}
	if nameFromContent[role] {
		if s := b.textOf(n); s != "" {
			return s
		}
	}
	return collapse(attr(n, "title"))
}

// labelText is the text of a label without the labelled control itself.
func (b *Builder) labelText(l, control *html.Node) string {
	var sb strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n == control {
			return
		}
		switch n.Type {
		case html.TextNode:
			sb.WriteString(n.Data)
			sb.WriteByte(' ')
		case html.ElementNode:
			if isTag(n, "script", "style") || attr(n, "aria-hidden") == "true" {
				return
			}
			if isTag(n, "input", "select", "textarea") {
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(l)
	return collapse(sb.String())
}

// textOf returns the visible text content of n (alt text for images).
func (b *Builder) textOf(n *html.Node) string {
	var sb strings.Builder
	root := n
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			sb.WriteString(n.Data)
			return
		case html.ElementNode:
			if isTag(n, "script", "style", "template", "noscript") || attr(n, "aria-hidden") == "true" {
				return
			}
			if !b.c.IsVisible(n) && b.c.IsConnected(n) {
				return
			}
			if isTag(n, "img") {
				sb.WriteString(" " + attr(n, "alt") + " ")
				return
			}
			if isTag(n, "input") {
				t := strings.ToLower(attr(n, "type"))
				if t == "submit" || t == "button" || t == "reset" {
					sb.WriteString(" " + attr(n, "value") + " ")
				}
				return
			}
			if s := attr(n, "aria-label"); s != "" {
				sb.WriteString(" " + s + " ")
				return
			}
			if isBlock(n) {
				sb.WriteByte(' ')
			}
		}
		start := sb.Len()
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
		if n.Type == html.ElementNode {
			// accname 2I: a descendant without text contributes its tooltip
			// (<a href=vote><div title="upvote"></div></a> is "upvote").
			if n != root && strings.TrimSpace(sb.String()[start:]) == "" {
				if t := collapse(attr(n, "title")); t != "" {
					sb.WriteString(" " + t + " ")
				}
			}
			if isBlock(n) {
				sb.WriteByte(' ')
			}
		}
	}
	walk(n)
	return collapse(sb.String())
}

// ---------------------------------------------------------------------------
// States and values

func (b *Builder) states(node *Node) {
	n := node.DOM
	s := &node.States
	tag := strings.ToLower(n.Data)
	typ := strings.ToLower(attr(n, "type"))
	s.Focused = n == b.focused
	s.Disabled = b.disabled(n)
	s.Focusable = !s.Disabled && b.focusable(n)
	switch node.Role {
	case "checkbox", "radio", "switch", "menuitemcheckbox", "menuitemradio":
		if v := attr(n, "aria-checked"); v != "" {
			s.Checked = v
		} else if tag == "input" {
			s.Checked = strconv.FormatBool(b.c.Checked(n))
		} else {
			s.Checked = "false"
		}
	case "textbox", "searchbox", "combobox", "spinbutton":
		if tag == "input" || tag == "textarea" || b.isEditableHost(n) {
			s.Editable = !s.Disabled && !hasAttr(n, "readonly")
		}
		s.Multiline = tag == "textarea" || (b.isEditableHost(n) && tag != "input")
		s.Password = tag == "input" && typ == "password"
	}
	if v := attr(n, "aria-expanded"); v != "" {
		s.Expanded = v
	} else if tag == "details" {
		s.Expanded = strconv.FormatBool(hasAttr(n, "open"))
	} else if tag == "summary" && n.Parent != nil && isTag(n.Parent, "details") {
		s.Expanded = strconv.FormatBool(hasAttr(n.Parent, "open"))
	} else if node.Role == "combobox" && tag == "select" {
		s.Expanded = "false"
	}
	if v := attr(n, "aria-selected"); v != "" {
		s.Selected = v
	} else if tag == "option" {
		s.Selected = strconv.FormatBool(b.optionSelected(n))
	}
	if v := attr(n, "aria-pressed"); v != "" {
		s.Pressed = v
	}
	s.Required = hasAttr(n, "required") || attr(n, "aria-required") == "true"
	s.ReadOnly = hasAttr(n, "readonly") || attr(n, "aria-readonly") == "true"
	s.Invalid = attr(n, "aria-invalid") == "true"
	if v := attr(n, "aria-haspopup"); v != "" && v != "false" {
		s.HasPopup = v
	} else if node.Role == "combobox" {
		s.HasPopup = "listbox"
	}
}

func (b *Builder) disabled(n *html.Node) bool {
	if attr(n, "aria-disabled") == "true" {
		return true
	}
	if !isTag(n, "button", "input", "select", "textarea", "option", "optgroup", "fieldset") {
		return false
	}
	if hasAttr(n, "disabled") {
		return true
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "fieldset") && hasAttr(p, "disabled") {
			// Descendants of the first legend stay enabled.
			for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
				if isTag(ch, "legend") {
					if contains(ch, n) {
						return false
					}
					break
				}
			}
			return true
		}
		if isTag(n, "option") && isTag(p, "optgroup") && hasAttr(p, "disabled") {
			return true
		}
	}
	return false
}

func (b *Builder) focusable(n *html.Node) bool {
	if _, ok := getAttr(n, "tabindex"); ok {
		return true
	}
	switch strings.ToLower(n.Data) {
	case "a", "area":
		return hasAttr(n, "href")
	case "button", "select", "textarea", "iframe", "summary":
		return true
	case "input":
		return !strings.EqualFold(attr(n, "type"), "hidden")
	}
	return b.isEditableHost(n)
}

func (b *Builder) optionSelected(n *html.Node) bool {
	v, err := b.w.CallFunction("function () { return this.selected }", b.w.Wrap(n))
	return err == nil && v.Truthy()
}

func (b *Builder) value(n *html.Node, node *Node) string {
	if v := attr(n, "aria-valuetext"); v != "" {
		return v
	}
	switch node.Role {
	case "textbox", "searchbox", "spinbutton", "slider":
		if isTag(n, "input", "textarea") {
			return b.c.Value(n)
		}
		if b.isEditableHost(n) {
			return b.textOf(n)
		}
		return attr(n, "aria-valuenow")
	case "combobox", "listbox":
		if isTag(n, "select") {
			return b.selectedLabels(n)
		}
		if isTag(n, "input") {
			return b.c.Value(n)
		}
	case "progressbar", "meter":
		return attr(n, "value")
	}
	return ""
}

func (b *Builder) selectedLabels(sel *html.Node) string {
	v, err := b.w.CallFunction("function () { return Array.from(this.selectedOptions, o => o.label || o.text).join(', ') }", b.w.Wrap(sel))
	if err != nil {
		return ""
	}
	return collapse(jsport.ToStr(v))
}

// Options returns the option labels of a select element (for summaries).
func (b *Builder) Options(sel *html.Node, max int) []string {
	v, err := b.w.CallFunction("function (m) { return Array.from(this.options).slice(0, m).map(o => (o.label || o.text).trim()) }",
		b.w.Wrap(sel), js.Int(int64(max)))
	if err != nil {
		return nil
	}
	var out []string
	if o, ok := jsport.AsObj(v); ok {
		for i := 0; ; i++ {
			x := jsport.Get(o, strconv.Itoa(i))
			if x.IsUndefined() {
				break
			}
			out = append(out, jsport.ToStr(x))
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// DOM helpers

func attr(n *html.Node, k string) string {
	v, _ := getAttr(n, k)
	return v
}

func getAttr(n *html.Node, k string) (string, bool) {
	if n == nil || n.Type != html.ElementNode {
		return "", false
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val, true
		}
	}
	return "", false
}

func hasAttr(n *html.Node, k string) bool { _, ok := getAttr(n, k); return ok }

func isTag(n *html.Node, tags ...string) bool {
	if n == nil || n.Type != html.ElementNode || (n.Namespace != "" && n.Namespace != "html") {
		return false
	}
	for _, t := range tags {
		if strings.EqualFold(n.Data, t) {
			return true
		}
	}
	return false
}

func contains(a, b *html.Node) bool {
	for p := b; p != nil; p = p.Parent {
		if p == a {
			return true
		}
	}
	return false
}

func firstLabelable(l *html.Node) *html.Node {
	var found *html.Node
	var walk func(n *html.Node) bool
	walk = func(n *html.Node) bool {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if isTag(ch, "button", "meter", "output", "progress", "select", "textarea") ||
				(isTag(ch, "input") && !strings.EqualFold(attr(ch, "type"), "hidden")) {
				found = ch
				return true
			}
			if walk(ch) {
				return true
			}
		}
		return false
	}
	walk(l)
	return found
}

var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "br": true, "dd": true, "details": true,
	"dialog": true, "div": true, "dl": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true,
	"footer": true, "form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true, "p": true, "pre": true,
	"section": true, "summary": true, "table": true, "td": true, "th": true, "tr": true, "ul": true, "option": true,
}

func isBlock(n *html.Node) bool { return blockTags[strings.ToLower(n.Data)] }

// IsBlock reports whether an element starts a new line in text output.
func IsBlock(n *html.Node) bool { return n.Type == html.ElementNode && isBlock(n) }

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
