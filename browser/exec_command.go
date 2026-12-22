package browser

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// document.execCommand() and the queries that go with it, on the field or
// editing host with the focus. (copy, cut and paste are in clipboard.js.)

// execCommand is a command.
type execCommand struct {
	always    bool   // it needs no editable selection
	rich      bool   // it is not for fields or plain text
	inputType string // of the input event
	do        func(c *Context, t *html.Node, ev editEvent, value string) bool
}

var execCommands map[string]*execCommand

func init() {
	edit := func(typ string, do func(c *Context, t *html.Node, ev editEvent, value string) bool) *execCommand {
		return &execCommand{inputType: typ, do: do}
	}
	rich := func(typ string, do func(c *Context, t *html.Node, ev editEvent, value string) bool) *execCommand {
		return &execCommand{rich: true, inputType: typ, do: do}
	}
	// of the text selected
	nodes := func(typ string, do func(e *editor, nodes []*html.Node, value string)) *execCommand {
		return rich(typ, func(c *Context, t *html.Node, ev editEvent, value string) bool {
			host, a, b, ok := c.pageSelection(t)
			if !ok {
				return false
			}
			if !a.same(b) {
				c.formatSelection(host, a, b, ev, func(e *editor, nodes []*html.Node) { do(e, nodes, value) })
			}
			return true
		})
	}
	// of the paragraphs selected
	parts := func(typ string, do func(e *editor, parts []editPart, value string) bool) *execCommand {
		return rich(typ, func(c *Context, t *html.Node, ev editEvent, value string) bool {
			host, a, b, ok := c.pageSelection(t)
			if !ok {
				return false
			}
			s := c.docSelection()
			from, to := s.anchor(), s.focus()
			e := c.newEditor(host, editAlone)
			done := true
			_ = c.edit(func() {
				ps := e.lines(e.partsOf(a, b))
				if len(ps) == 1 && len(ps[0].l.units) == 0 {
					// an empty host: a line to do it to
					e.putBreak(ps[0].l, gap{parent: host})
					ps[0].l.at = 0
				}
				done = do(e, ps, value)
				if c.isConnected(from.node) && c.isConnected(to.node) && from.node.Type == html.TextNode {
					c.selectBetween(from, to)
				} else if first, last := ps[0].l, ps[len(ps)-1]; len(first.units) > 0 && len(last.l.units) > 0 {
					last.l.at = last.to
					c.selectBetween(unitPos(first.units, ps[0].from), last.l.pos())
				}
			})
			if done {
				c.endEdit(e, ev)
			}
			return done
		})
	}
	format := func(name string) *execCommand {
		return rich(textFormats[name].inputType, func(c *Context, t *html.Node, ev editEvent, value string) bool {
			c.toggleFormat(t, name, true)
			return true
		})
	}
	font := func(attrName, prop string, css func(string) (val, css string)) *execCommand {
		return nodes("", func(e *editor, nodes []*html.Node, value string) {
			if v, style := css(value); style != "" {
				e.setFont(nodes, attrName, prop, v, style)
			}
		})
	}
	color := func(v string) (string, string) {
		p := cssParseInlineStyle("color: "+v, false).get("color")
		if p == "" {
			return "", ""
		}
		return hexColor(cssColorCompute(p, "", false)), p
	}
	list := func(tag, typ string) *execCommand {
		return parts(typ, func(e *editor, ps []editPart, _ string) bool { e.toggleList(ps, tag); return true })
	}
	align := func(v, typ string) *execCommand {
		return parts(typ, func(e *editor, ps []editPart, _ string) bool {
			for _, p := range ps {
				b, _ := e.lineNodes(p)
				if !isTag(b, "li", "td", "th") || b == e.host {
					b = e.paragraph(p, "div")
				}
				e.setStyle(b, "text-align", v)
			}
			return true
		})
	}
	insert := func(typ, inputType string, data bool, text func(string) string) *execCommand {
		return edit(inputType, func(c *Context, t *html.Node, ev editEvent, value string) bool {
			s := value
			if text != nil {
				s = text(value)
			}
			if data {
				ev.data = value
			}
			ev.typ = typ
			if isTextLike(t) {
				if s == "" {
					if a, b := c.textSelection(t); a == b {
						return true
					}
				}
				if s == "\n" && !isTag(t, "textarea") {
					return true
				}
				return c.insertEdit(s, ev)
			}
			if s == "" {
				if s := c.docSelection(); s.r != nil && s.r.collapsed() {
					return true
				}
			}
			return c.insertPage(t, s, ev)
		})
	}
	remove := func(fwd bool) *execCommand {
		return edit("", func(c *Context, t *html.Node, ev editEvent, _ string) bool {
			c.deleteBy(t, byChar, fwd, true)
			return true
		})
	}
	line := func(string) string { return "\n" }
	richly := func(cmd *execCommand) *execCommand {
		cmd.rich = true
		return cmd
	}
	markup := func(value func(string) string) *execCommand {
		return edit("", func(c *Context, t *html.Node, ev editEvent, v string) bool {
			if value != nil {
				v = value(v)
			}
			if isTextLike(t) || c.plainText(t) {
				text := renderedText(c, v)
				ev.typ, ev.data = "insertText", text
				return c.insertEdit(text, ev)
			}
			return c.editPage(t, editAlone, ev, func(e *editor, l *editLine) {
				e.insertNodes(l, c.parseFragment(v, newElement("body", "")))
			})
		})
	}
	attrText := func(s string) string { return strings.NewReplacer("&", "&amp;", `"`, "&quot;").Replace(s) }
	execCommands = map[string]*execCommand{
		"bold":                 format("bold"),
		"italic":               format("italic"),
		"underline":            format("underline"),
		"strikethrough":        format("strikethrough"),
		"subscript":            format("subscript"),
		"superscript":          format("superscript"),
		"forecolor":            font("color", "color", color),
		"backcolor":            font("", "background-color", color),
		"hilitecolor":          font("", "background-color", color),
		"fontname":             font("face", "font-family", func(v string) (string, string) { return v, v }),
		"fontsize":             font("size", "font-size", fontSizeOf),
		"fontsizedelta":        nodes("", func(*editor, []*html.Node, string) {}),
		"removeformat":         nodes("formatRemove", func(e *editor, nodes []*html.Node, _ string) { e.plainFormat(nodes) }),
		"unlink":               nodes("", func(e *editor, nodes []*html.Node, _ string) { e.unlink(nodes) }),
		"insertunorderedlist":  list("ul", "insertUnorderedList"),
		"insertorderedlist":    list("ol", "insertOrderedList"),
		"justifyleft":          align("left", "formatJustifyLeft"),
		"justifycenter":        align("center", "formatJustifyCenter"),
		"justifyright":         align("right", "formatJustifyRight"),
		"justifyfull":          align("justify", "formatJustifyFull"),
		"justifynone":          align("", ""),
		"indent":               parts("formatIndent", func(e *editor, ps []editPart, _ string) bool { e.indent(ps); return true }),
		"outdent":              parts("formatOutdent", func(e *editor, ps []editPart, _ string) bool { e.outdent(ps); return true }),
		"formatblock":          parts("", formatBlock),
		"inserttext":           insert("insertText", "insertText", true, nil),
		"insertparagraph":      insert("insertParagraph", "insertParagraph", false, line),
		"insertlinebreak":      insert("insertLineBreak", "insertLineBreak", false, line),
		"inserthtml":           markup(nil),
		"inserthorizontalrule": richly(markup(func(v string) string { return "<hr>" })),
		"insertimage":          richly(markup(func(v string) string { return `<img src="` + attrText(v) + `">` })),
		"delete":               remove(false),
		"forwarddelete":        remove(true),
		"undo":                 {always: true, do: func(c *Context, _ *html.Node, _ editEvent, _ string) bool { return c.undoStep(false, true) }},
		"redo":                 {always: true, do: func(c *Context, _ *html.Node, _ editEvent, _ string) bool { return c.undoStep(true, true) }},
		"selectall":            {always: true, do: func(c *Context, _ *html.Node, _ editEvent, _ string) bool { c.SelectAll(); return true }},
		"unselect": {always: true, do: func(c *Context, _ *html.Node, _ editEvent, _ string) bool {
			c.setSelection(nil, nil, 0)
			c.selectionChanged()
			return true
		}},
		"stylewithcss": {always: true, do: func(c *Context, _ *html.Node, _ editEvent, v string) bool {
			c.edits.css = !strings.EqualFold(v, "false")
			return true
		}},
		"usecss": {always: true, do: func(c *Context, _ *html.Node, _ editEvent, v string) bool {
			c.edits.css = strings.EqualFold(v, "false")
			return true
		}},
		"defaultparagraphseparator": {always: true, do: func(c *Context, _ *html.Node, _ editEvent, v string) bool {
			if v = strings.ToLower(v); v != "div" && v != "p" {
				return false
			}
			c.edits.separator = v
			return true
		}},
		"createlink": rich("insertLink", func(c *Context, t *html.Node, ev editEvent, url string) bool {
			host, a, b, ok := c.pageSelection(t)
			if !ok || url == "" {
				return false
			}
			if ev.data = url; !a.same(b) {
				c.formatSelection(host, a, b, ev, func(e *editor, nodes []*html.Node) { e.link(nodes, url) })
				return true
			}
			return c.editPage(t, editAlone, ev, func(e *editor, l *editLine) {
				k := l.at
				e.putText(l, url)
				p := editPart{l: l, from: k, to: l.at}
				nodes := e.nodes(&p)
				e.link(nodes, url)
				e.picked = nodes
			})
		}),
	}
}

// formatBlock makes paragraphs headings, or other blocks.
func formatBlock(e *editor, ps []editPart, value string) bool {
	tag := strings.ToLower(strings.Trim(strings.TrimSpace(value), "<>"))
	switch tag {
	case "address", "article", "aside", "blockquote", "dd", "div", "dl", "dt", "footer", "h1", "h2", "h3", "h4", "h5", "h6",
		"header", "hgroup", "main", "nav", "p", "pre", "section":
	default:
		return false
	}
	for _, p := range ps {
		if b := e.paragraph(p, tag); b.Data != tag {
			e.rename(b, tag)
		}
	}
	return true
}

// fontSizeOf returns what a size of <font> is.
func fontSizeOf(v string) (string, string) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return "", ""
	}
	if strings.HasPrefix(strings.TrimSpace(v), "+") || n < 0 {
		n += 3
	}
	n = min(max(n, 1), 7)
	return strconv.Itoa(n), []string{"x-small", "small", "medium", "large", "x-large", "xx-large", "xxx-large"}[n-1]
}

// hexColor returns a computed rgb() color as <font> has it.
func hexColor(s string) string {
	in := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "rgba("), "rgb("), ")")
	out := "#"
	for i, f := range strings.FieldsFunc(in, func(r rune) bool { return r == ',' || r == ' ' || r == '/' }) {
		if i == 3 {
			break
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || n > 255 {
			return s
		}
		if n < 16 {
			out += "0"
		}
		out += strconv.FormatInt(int64(n), 16)
	}
	return out
}

// renderedText returns the text of markup, for where only text goes.
func renderedText(c *Context, markup string) string {
	var sb strings.Builder
	for _, n := range c.parseFragment(markup, newElement("body", "")) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		walkDescendants(n, func(n *html.Node) bool {
			if n.Type == html.TextNode {
				sb.WriteString(n.Data)
			}
			return true
		})
	}
	return sb.String()
}

// execTarget returns the field or editing host that commands act on.
func (c *Context) execTarget() *html.Node {
	if t := c.keyTarget(); t != nil && isTextLike(t) {
		if c.selReadWrite(t) {
			return t
		}
		return nil
	}
	if s := c.docSelection(); s.r != nil && c.isConnected(s.r.start.node) {
		if h := c.editingHost(s.r.start.node); h != nil && c.editingHost(s.r.end.node) == h {
			return h
		}
	}
	return nil
}

func (cmd *execCommand) enabled(c *Context) bool {
	if cmd.always {
		return true
	}
	t := c.execTarget()
	return t != nil && !(cmd.rich && (isTextLike(t) || c.plainText(t)))
}

// execValue returns what queryCommandValue tells, and the state of a
// formatting: on, or on in a part.
func (c *Context) execValue(name string) (value string, state, some bool) {
	if t := c.keyTarget(); t != nil && isTextLike(t) {
		switch name {
		case "insertunorderedlist", "insertorderedlist":
			return "false", false, false
		}
		if textFormats[name] != nil {
			return "false", false, false
		}
		return c.styleValue(name, t, t)
	}
	r := c.docSelection().r
	if r == nil || !c.isConnected(r.start.node) {
		return "", false, false
	}
	root := c.caretScope(r.start)
	a, ok := c.caretPointAt(root, r.start)
	if !ok {
		return "", false, false
	}
	b := a
	if !r.collapsed() {
		if b, ok = c.caretPointAt(root, r.end); !ok {
			b = a
		}
	}
	if f := textFormats[name]; f != nil {
		if a.same(b) {
			state = c.formatState(root, a, b, f, name)
		} else {
			some, state = c.formatOver(root, a, b, f)
			some = some && !state
		}
		return strconv.FormatBool(state), state, some
	}
	el := a.pos().node
	if !a.same(b) && a.i < len(a.r.units) {
		el = a.r.units[a.i].node
	}
	if el.Type != html.ElementNode || !a.same(b) && a.i < len(a.r.units) && !a.r.units[a.i].text() {
		el = el.Parent
	}
	e := &editor{c: c, host: root}
	switch name {
	case "insertunorderedlist", "insertorderedlist":
		tag := map[string]string{"insertunorderedlist": "ul", "insertorderedlist": "ol"}[name]
		state = true
		for _, p := range e.partsOf(a, b) {
			if li := e.listItem(p); li == nil || li.Parent.Data != tag {
				state = false
			}
		}
		return strconv.FormatBool(state), state, false
	}
	return c.styleValue(name, el, root)
}

// styleValue is execValue for a command about the style of an element in
// root.
func (c *Context) styleValue(name string, el, root *html.Node) (value string, state, some bool) {
	switch name {
	case "justifyleft", "justifycenter", "justifyright", "justifyfull", "justifynone":
		v := c.cssProp(el, "text-align")
		switch v {
		case "start", "-webkit-auto":
			if v = "left"; c.cssProp(el, "direction") == "rtl" {
				v = "right"
			}
		case "-webkit-center":
			v = "center"
		}
		want := map[string]string{"justifyfull": "justify", "justifynone": "none"}[name]
		if want == "" {
			want = strings.TrimPrefix(name, "justify")
		}
		return v, v == want, false
	case "forecolor":
		return c.cssProp(el, "color"), false, false
	case "backcolor", "hilitecolor":
		if name == "hilitecolor" {
			return "", false, false
		}
		for p := el; p != nil && p.Type == html.ElementNode; p = p.Parent {
			if value = c.cssProp(p, "background-color"); value != "rgba(0, 0, 0, 0)" {
				break
			}
		}
		return value, false, false
	case "fontname":
		return c.cssProp(el, "font-family"), false, false
	case "fontsize":
		px := pxValue(c.cssProp(el, "font-size"), 16)
		sizes := []float64{10, 13, 16, 18, 24, 32, 48}
		for i := range sizes { // the nearest
			if i == len(sizes)-1 || 2*px < sizes[i]+sizes[i+1] {
				return strconv.Itoa(i + 1), false, false
			}
		}
	case "formatblock":
		if !c.isEditable(el) {
			break
		}
		for p := el; p != nil && p != root; p = p.Parent {
			if isTag(p, "p", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "address", "blockquote", "div", "dt", "dd") {
				return p.Data, false, false
			}
			if c.caretBlock(p) {
				break
			}
		}
	case "defaultparagraphseparator":
		return (&editor{c: c, host: root}).paragraphTag(), false, false
	}
	return "", false, false
}

// execOnly are commands Chrome has that do nothing here.
var execOnly = map[string]bool{"print": true, "findstring": true, "transpose": false, "insertnewlineinquotedcontent": true}

func (c *Context) installExecCommand(document *class, docOf func(js.Value) *html.Node) {
	// a document that isn't the page's has nothing to edit
	own := func(call *js.Call) (*Context, bool) {
		d := docOf(call.This())
		return c, d == c.doc
	}
	document.method("execCommand", func(call *js.Call) (js.Value, error) {
		c.needArgs(call, 1, "execCommand", "Document")
		if _, ok := own(call); !ok {
			return js.False, nil
		}
		name := strings.ToLower(call.String(0))
		cmd := execCommands[name]
		if cmd == nil || c.executing || !cmd.enabled(c) || name == "undo" && !c.canUndo(false) || name == "redo" && !c.canUndo(true) {
			return js.False, nil
		}
		value := ""
		if call.Len() > 2 {
			value = call.String(2)
		}
		// a page that runs one from an input event it fires gets false
		c.executing = true
		defer func() { c.executing = false }()
		return js.Bool(cmd.do(c, c.execTarget(), editEvent{typ: cmd.inputType, quiet: true}, value)), nil
	})
	document.method("queryCommandSupported", func(call *js.Call) (js.Value, error) {
		c.needArgs(call, 1, "queryCommandSupported", "Document")
		name := strings.ToLower(call.String(0))
		_, only := execOnly[name]
		return js.Bool(execCommands[name] != nil || only), nil
	})
	document.method("queryCommandEnabled", func(call *js.Call) (js.Value, error) {
		c.needArgs(call, 1, "queryCommandEnabled", "Document")
		if _, ok := own(call); !ok {
			return js.False, nil
		}
		name := strings.ToLower(call.String(0))
		switch name {
		case "undo", "redo":
			return js.Bool(c.canUndo(name == "redo")), nil
		case "unselect":
			return js.Bool(c.execTarget() != nil), nil
		case "insertnewlineinquotedcontent":
			t := c.execTarget()
			return js.Bool(t != nil && !isTextLike(t)), nil
		}
		cmd := execCommands[name]
		return js.Bool(execOnly[name] || cmd != nil && cmd.enabled(c)), nil
	})
	query := func(name string, get func(command string) js.Value) {
		document.method(name, func(call *js.Call) (js.Value, error) {
			c.needArgs(call, 1, name, "Document")
			if _, ok := own(call); !ok {
				return get(""), nil
			}
			return get(strings.ToLower(call.String(0))), nil
		})
	}
	query("queryCommandState", func(name string) js.Value { _, on, _ := c.execValue(name); return js.Bool(on) })
	query("queryCommandIndeterm", func(name string) js.Value { _, _, some := c.execValue(name); return js.Bool(some) })
	query("queryCommandValue", func(name string) js.Value {
		if name == "defaultparagraphseparator" {
			return js.Str((&editor{c: c}).paragraphTag())
		}
		v, _, _ := c.execValue(name)
		return js.Str(v)
	})
}
