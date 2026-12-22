package browser

// The Selection API: each document with a browsing context has one
// selection, holding at most one live range (range.go) and a direction.

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/paint"
)

type selectionState struct {
	obj      *js.Object
	rangeObj *js.Object
	r        *liveRange
	dir      int  // 0 directionless, 1 forwards, -1 backwards
	queued   bool // a selectionchange event
	told     selectionTold

	// what the frame shown last showed of it (highlight.go)
	shown    *paint.Highlight
	shownKey highlightKey
}

// selectionTold is the selection the last selectionchange event was queued
// for.
type selectionTold struct {
	some bool
	r    liveRange
	dir  int
}

func (c *Context) docSelection() *selectionState {
	rs := c.rangeReg()
	if rs.sel == nil {
		rs.sel = &selectionState{}
	}
	return rs.sel
}

func (s *selectionState) anchor() boundary {
	if s.dir < 0 {
		return s.r.end
	}
	return s.r.start
}

func (s *selectionState) focus() boundary {
	if s.dir < 0 {
		return s.r.start
	}
	return s.r.end
}

// setSelection makes r the selection's range (obj its Range object, nil
// for a new one), or empties the selection when r is nil.
func (c *Context) setSelection(r *liveRange, obj *js.Object, dir int) {
	s := c.docSelection()
	if r != nil && obj == nil {
		obj = c.newRangeObject(r)
	}
	s.r, s.rangeObj, s.dir = r, obj, dir
}

// selectionChanged queues a selectionchange event at the document if the
// selection changed, one for the changes until it fires.
func (c *Context) selectionChanged() {
	s := c.docSelection()
	var now selectionTold
	if s.r != nil {
		now = selectionTold{some: true, r: *s.r, dir: s.dir}
	}
	if s.told == now {
		return
	}
	s.told = now
	if s.queued || c.realmIfMade == nil {
		return
	}
	s.queued = true
	c.queueTask(0, func() {
		s.queued = false
		c.fire(c.doc, "selectionchange", false, false)
	})
}

// fieldInSelection returns the focused text control if the document's
// selection is in it: right before it, seen from the document.
func (c *Context) fieldInSelection(s *selectionState) *html.Node {
	n := c.focused
	if s.r == nil || n == nil || n.Parent == nil || !hasSelectableText(n) || !s.r.collapsed() ||
		s.r.start != (boundary{n.Parent, nodeIndex(n)}) {
		return nil
	}
	return n
}

// collapseSelection collapses the selection to (n, off).
func (c *Context) collapseSelection(n *html.Node, off int) {
	p := boundary{n, off}
	c.setSelection(&liveRange{start: p, end: p}, nil, 0)
}

// focusCaret puts the caret at the start of editing host n as it gets
// focus, unless the selection is already in its editable content.
func (c *Context) focusCaret(n *html.Node) {
	if c.ranges == nil || n.Type != html.ElementNode || isTag(n, "input", "textarea") || !c.selEditable(n) {
		return
	}
	editableParent := func(x *html.Node) bool {
		if x.Type != html.ElementNode {
			x = x.Parent
		}
		return x != nil && x.Type == html.ElementNode && c.selEditable(x)
	}
	if s := c.docSelection(); s.r != nil {
		a := s.anchor().node
		if containsNode(n, a) && editableParent(a) {
			return
		}
	}
	var first *html.Node
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		for ch := x.FirstChild; ch != nil && first == nil; ch = ch.NextSibling {
			switch ch.Type {
			case html.TextNode:
				if strings.Trim(ch.Data, " \t\n\r\f") != "" && editableParent(ch) {
					first = ch
				}
			case html.ElementNode:
				if c.selEditable(ch) && !nonRenderedTags[ch.Data] {
					walk(ch)
				}
			}
		}
	}
	walk(n)
	if first != nil {
		c.collapseSelection(first, 0)
	} else {
		c.collapseSelection(n, 0)
	}
	c.restartPageCaret()
	c.selectionChanged()
}

// selectionContains implements containsNode, measuring a node by its place
// in its parent.
func (c *Context) selectionContains(s *selectionState, n *html.Node, partial bool) bool {
	if s.r == nil || rootOf(n) != rootOf(s.r.start.node) {
		return false
	}
	r := s.r
	first, last := boundary{n, 0}, boundary{n, nodeLength(n)}
	if p := n.Parent; p != nil {
		i := nodeIndex(n)
		first, last = boundary{p, i}, boundary{p, i + 1}
	}
	if !partial {
		return cmpBoundary(r.start, first) <= 0 && cmpBoundary(r.end, last) >= 0
	}
	return cmpBoundary(r.start, last) <= 0 && cmpBoundary(r.end, first) >= 0
}

// selectionText is the selection's stringification: the text of its range
// that is rendered and selectable (not in inert or non-rendered elements).
func (c *Context) selectionText(r *liveRange) string { return c.renderedRangeText(r, true) }

// ---------------------------------------------------------------------------
// modify()

// caretText reports whether t is a text node a caret can be in: rendered,
// with more than collapsible white space unless space is set.
func (c *Context) caretText(t *html.Node, space bool) bool {
	if t.Type != html.TextNode {
		return false
	}
	pre := false
	for p := t.Parent; p != nil; p = p.Parent {
		if p.Type != html.ElementNode {
			continue
		}
		if p.Namespace == "" && (nonRenderedTags[p.Data] || p.Data == "textarea" || p.Data == "select") {
			return false
		}
		if p.Namespace == "" && p.Data == "pre" {
			pre = true
		}
	}
	if !pre && !space && strings.Trim(t.Data, " \t\n\r\f") == "" {
		return false
	}
	if p := t.Parent; p != nil && p.Type == html.ElementNode && c.isConnected(t) && !c.isRendered(p) {
		return false
	}
	return true
}

// textAfter returns the first caret text node after boundary point p, or
// else the first white space one.
func (c *Context) textAfter(p boundary) *html.Node {
	if t := c.textAfterSpace(p, false); t != nil {
		return t
	}
	return c.textAfterSpace(p, true)
}

func (c *Context) textAfterSpace(p boundary, space bool) *html.Node {
	var n *html.Node
	if isCharData(p.node) || p.node.Type == html.DoctypeNode {
		n = nextSkip(p.node)
	} else if n = childAt(p.node, p.off); n == nil {
		n = nextSkip(p.node)
	}
	for ; n != nil; n = nextInTree(n) {
		if c.caretText(n, space) {
			return n
		}
	}
	return nil
}

// textBefore returns the last caret text node before boundary point p, or
// else the last white space one.
func (c *Context) textBefore(p boundary) *html.Node {
	if t := c.textBeforeSpace(p, false); t != nil {
		return t
	}
	return c.textBeforeSpace(p, true)
}

func (c *Context) textBeforeSpace(p boundary, space bool) *html.Node {
	var n *html.Node
	if !isCharData(p.node) && p.off > 0 {
		if n = childAt(p.node, p.off-1); n != nil {
			for n.LastChild != nil {
				n = n.LastChild
			}
		}
	} else {
		n = prevInTree(p.node)
	}
	for ; n != nil; n = prevInTree(n) {
		if c.caretText(n, space) {
			return n
		}
	}
	return nil
}

// blockOf returns the nearest block-level inclusive ancestor of n.
func (c *Context) blockOf(n *html.Node) *html.Node {
	for x := n; x != nil; x = x.Parent {
		if x.Type != html.ElementNode {
			if x.Parent == nil {
				return x
			}
			continue
		}
		if d := c.cssDisplay(x); d != "" {
			if d != "contents" && d != "none" && !strings.HasPrefix(d, "inline") {
				return x
			}
			continue
		}
		if x.Namespace == "" && blockElements[x.Data] {
			return x
		}
	}
	return nil
}

func (c *Context) pointBlock(p boundary) *html.Node {
	if p.node.Type == html.ElementNode {
		return c.blockOf(p.node)
	}
	return c.blockOf(p.node.Parent)
}

// unitAt returns the character at code unit i of u and its length.
func unitAt(u []uint16, i int) (rune, int) {
	if utf16.IsSurrogate(rune(u[i])) && i+1 < len(u) {
		if r := utf16.DecodeRune(rune(u[i]), rune(u[i+1])); r != unicode.ReplacementChar {
			return r, 2
		}
	}
	return rune(u[i]), 1
}

// unitBefore returns the character ending at code unit i of u and its length.
func unitBefore(u []uint16, i int) (rune, int) {
	if i >= 2 && utf16.IsSurrogate(rune(u[i-1])) {
		if r := utf16.DecodeRune(rune(u[i-2]), rune(u[i-1])); r != unicode.ReplacementChar {
			return r, 2
		}
	}
	return rune(u[i-1]), 1
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

func (c *Context) moveChar(p boundary, fwd bool) boundary {
	if p.node.Type == html.TextNode {
		u := toUTF16(p.node.Data)
		if fwd && p.off < len(u) {
			_, l := unitAt(u, p.off)
			return boundary{p.node, p.off + l}
		}
		if !fwd && p.off > 0 {
			_, l := unitBefore(u, p.off)
			return boundary{p.node, p.off - l}
		}
	}
	same := func(t *html.Node) bool { return c.blockOf(t.Parent) == c.pointBlock(p) }
	if fwd {
		t := c.textAfter(p)
		if t == nil {
			return p
		}
		if same(t) {
			return c.moveChar(boundary{t, 0}, true)
		}
		return boundary{t, 0}
	}
	t := c.textBefore(p)
	if t == nil {
		return p
	}
	end := boundary{t, nodeLength(t)}
	if same(t) {
		return c.moveChar(end, false)
	}
	return end
}

func (c *Context) moveWord(p boundary, fwd bool) boundary {
	if fwd {
		if p.node.Type != html.TextNode || p.off >= nodeLength(p.node) {
			t := c.textAfter(p)
			if t == nil {
				return p
			}
			p = boundary{t, 0}
		}
		inWord := false
		for {
			u := toUTF16(p.node.Data)
			for p.off < len(u) {
				r, l := unitAt(u, p.off)
				if isWordRune(r) {
					inWord = true
				} else if inWord {
					return p
				}
				p.off += l
			}
			if inWord {
				return p
			}
			t := c.textAfter(p)
			if t == nil {
				return p
			}
			p = boundary{t, 0}
		}
	}
	if p.node.Type != html.TextNode || p.off == 0 {
		t := c.textBefore(p)
		if t == nil {
			return p
		}
		p = boundary{t, nodeLength(t)}
	}
	inWord := false
	for {
		u := toUTF16(p.node.Data)
		for p.off > 0 {
			r, l := unitBefore(u, p.off)
			if isWordRune(r) {
				inWord = true
			} else if inWord {
				return p
			}
			p.off -= l
		}
		if inWord {
			return p
		}
		t := c.textBefore(p)
		if t == nil {
			return p
		}
		p = boundary{t, nodeLength(t)}
	}
}

// moveBlockBoundary moves p to the start or end of the text of its block;
// next moves on to the adjacent block when p already is there.
func (c *Context) moveBlockBoundary(p boundary, fwd, next bool) boundary {
	block := c.pointBlock(p)
	in := func(t *html.Node) bool { return t != nil && c.blockOf(t.Parent) == block }
	q := p
	if fwd {
		for t := c.textAfter(q); in(t); t = c.textAfter(q) {
			q = boundary{t, nodeLength(t)}
		}
		if p.node.Type == html.TextNode && in(p.node) && q == p {
			q = boundary{p.node, nodeLength(p.node)}
		}
		if next && q == p {
			if t := c.textAfter(p); t != nil {
				return c.moveBlockBoundary(boundary{t, 0}, true, false)
			}
		}
		return q
	}
	for t := c.textBefore(q); in(t); t = c.textBefore(q) {
		q = boundary{t, 0}
	}
	if p.node.Type == html.TextNode && in(p.node) && q == p {
		q = boundary{p.node, 0}
	}
	if next && q == p {
		if t := c.textBefore(p); t != nil {
			return c.moveBlockBoundary(boundary{t, nodeLength(t)}, false, false)
		}
	}
	return q
}

func (c *Context) movePoint(p boundary, fwd bool, gran string) boundary {
	switch gran {
	case "character":
		return c.moveChar(p, fwd)
	case "word":
		return c.moveWord(p, fwd)
	case "line", "paragraph", "sentence":
		return c.moveBlockBoundary(p, fwd, true)
	case "lineboundary", "paragraphboundary", "sentenceboundary":
		return c.moveBlockBoundary(p, fwd, false)
	case "documentboundary":
		root := rootOf(p.node)
		if fwd {
			if root.LastChild == nil {
				return p
			}
			if t := c.textBefore(boundary{root, nodeLength(root)}); t != nil {
				return boundary{t, nodeLength(t)}
			}
			return p
		}
		if t := c.textAfter(boundary{root, 0}); t != nil {
			return boundary{t, 0}
		}
	}
	return p
}

// modifySelection implements Selection.modify (alter, direction,
// granularity), with forward/right and backward/left alike.
func (c *Context) modifySelection(alter, direction, gran string) {
	s := c.docSelection()
	if s.r == nil {
		return
	}
	var extend, fwd bool
	switch strings.ToLower(alter) {
	case "move":
	case "extend":
		extend = true
	default:
		return
	}
	switch strings.ToLower(direction) {
	case "forward", "right":
		fwd = true
	case "backward", "left":
	default:
		return
	}
	gran = strings.ToLower(gran)
	switch gran {
	case "character", "word", "sentence", "line", "paragraph", "lineboundary", "sentenceboundary", "paragraphboundary", "documentboundary":
	default:
		return
	}
	if !extend {
		from := s.focus()
		if !s.r.collapsed() {
			from = s.r.start
			if fwd {
				from = s.r.end
			}
			if gran == "character" {
				c.collapseSelection(from.node, from.off)
				c.selectionChanged()
				return
			}
		}
		to := c.movePoint(from, fwd, gran)
		c.collapseSelection(to.node, to.off)
		c.selectionChanged()
		return
	}
	anchor := s.anchor()
	to := c.movePoint(s.focus(), fwd, gran)
	if cmpBoundary(to, anchor) < 0 {
		c.setSelection(&liveRange{start: to, end: anchor}, nil, -1)
	} else {
		c.setSelection(&liveRange{start: anchor, end: to}, nil, 1)
	}
	c.selectionChanged()
}

// ---------------------------------------------------------------------------
// Bindings

func (c *Context) installSelection() {
	vm := c.realm()
	rs := c.rangeReg()
	sel := c.defineClass("Selection", nil, nil)
	rs.selCls = sel
	get := func(this js.Value) *selectionState {
		s := c.docSelection()
		if o, ok := asObj(this); !ok || s.obj == nil || o != s.obj {
			c.throwType("Illegal invocation")
		}
		return s
	}
	object := func() js.Value {
		s := c.docSelection()
		if s.obj == nil {
			s.obj = sel.instance()
		}
		return s.obj.Value()
	}
	inDoc := func(n *html.Node) bool { return c.isConnected(n) }
	optNode := func(call *js.Call, i int, method string) *html.Node {
		if call.Arg(i).IsNull() {
			return nil
		}
		return c.rangeNodeArg(call, i, method, "Selection")
	}
	sel.getter("anchorNode", func(this js.Value) (js.Value, error) {
		if s := get(this); s.r != nil {
			return c.wrap(s.anchor().node), nil
		}
		return js.Null, nil
	})
	sel.getter("anchorOffset", func(this js.Value) (js.Value, error) {
		if s := get(this); s.r != nil {
			return js.Int(int64(s.anchor().off)), nil
		}
		return js.Int(0), nil
	})
	sel.getter("focusNode", func(this js.Value) (js.Value, error) {
		if s := get(this); s.r != nil {
			return c.wrap(s.focus().node), nil
		}
		return js.Null, nil
	})
	sel.getter("focusOffset", func(this js.Value) (js.Value, error) {
		if s := get(this); s.r != nil {
			return js.Int(int64(s.focus().off)), nil
		}
		return js.Int(0), nil
	})
	sel.getter("isCollapsed", func(this js.Value) (js.Value, error) {
		s := get(this)
		return js.Bool(s.r == nil || s.r.collapsed()), nil
	})
	sel.getter("rangeCount", func(this js.Value) (js.Value, error) {
		if get(this).r != nil {
			return js.Int(1), nil
		}
		return js.Int(0), nil
	})
	sel.getter("type", func(this js.Value) (js.Value, error) {
		s := get(this)
		switch {
		case s.r == nil:
			return js.Str("None"), nil
		case s.r.collapsed():
			if n := c.fieldInSelection(s); n != nil {
				if a, b := c.textSelection(n); a != b {
					break
				}
			}
			return js.Str("Caret"), nil
		}
		return js.Str("Range"), nil
	})
	sel.getter("direction", func(this js.Value) (js.Value, error) {
		s := get(this)
		switch {
		case s.r == nil || s.r.collapsed() || s.dir == 0:
			return js.Str("none"), nil
		case s.dir < 0:
			return js.Str("backward"), nil
		}
		return js.Str("forward"), nil
	})
	sel.method("getRangeAt", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		c.needArgs(call, 1, "getRangeAt", "Selection")
		i := toUint32(call.Arg(0))
		if s.r == nil || i > 0 {
			return js.Undefined, js.DOMException("IndexSizeError", "Failed to execute 'getRangeAt' on 'Selection': "+strconv.Itoa(int(i))+" is not a valid index.")
		}
		return s.rangeObj.Value(), nil
	})
	sel.method("addRange", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		c.needArgs(call, 1, "addRange", "Selection")
		r := c.liveRangeOf(call.Arg(0))
		if r == nil {
			return js.Undefined, js.TypeError("Failed to execute 'addRange' on 'Selection': parameter 1 is not of type 'Range'.")
		}
		if rootOf(r.start.node) != c.doc || s.r != nil {
			return js.Undefined, nil
		}
		c.setSelection(r, call.Arg(0).Object(), 0)
		c.selectionChanged()
		return js.Undefined, nil
	})
	sel.method("removeRange", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		c.needArgs(call, 1, "removeRange", "Selection")
		r := c.liveRangeOf(call.Arg(0))
		if r == nil {
			return js.Undefined, js.TypeError("Failed to execute 'removeRange' on 'Selection': parameter 1 is not of type 'Range'.")
		}
		if s.r == nil || r != s.r {
			return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'removeRange' on 'Selection': The given range isn't in document.")
		}
		c.setSelection(nil, nil, 0)
		c.selectionChanged()
		return js.Undefined, nil
	})
	removeAll := func(call *js.Call) (js.Value, error) {
		if get(call.This()).r != nil {
			c.setSelection(nil, nil, 0)
			c.selectionChanged()
		}
		return js.Undefined, nil
	}
	sel.method("removeAllRanges", removeAll)
	sel.method("empty", removeAll)
	collapse := func(name string) {
		sel.method(name, func(call *js.Call) (js.Value, error) {
			get(call.This())
			c.needArgs(call, 1, name, "Selection")
			n := optNode(call, 0, name)
			if n == nil {
				return removeAll(call)
			}
			off := int(toUint32(call.Arg(1)))
			c.checkBoundary(n, off)
			if !inDoc(n) {
				return js.Undefined, nil
			}
			c.collapseSelection(n, off)
			c.selectionChanged()
			return js.Undefined, nil
		})
	}
	collapse("collapse")
	collapse("setPosition")
	collapseTo := func(name string, start bool) {
		sel.method(name, func(call *js.Call) (js.Value, error) {
			s := get(call.This())
			if s.r == nil {
				return js.Undefined, js.DOMException("InvalidStateError", "Failed to execute '"+name+"' on 'Selection': there is no selection.")
			}
			p := s.r.end
			if start {
				p = s.r.start
			}
			c.collapseSelection(p.node, p.off)
			c.selectionChanged()
			return js.Undefined, nil
		})
	}
	collapseTo("collapseToStart", true)
	collapseTo("collapseToEnd", false)
	sel.method("extend", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		c.needArgs(call, 1, "extend", "Selection")
		n := c.rangeNodeArg(call, 0, "extend", "Selection")
		off := int(toUint32(call.Arg(1)))
		if !inDoc(n) {
			return js.Undefined, nil
		}
		if s.r == nil {
			return js.Undefined, js.DOMException("InvalidStateError", "Failed to execute 'extend' on 'Selection': This Selection object doesn't have any Ranges.")
		}
		c.checkBoundary(n, off)
		anchor, focus := s.anchor(), boundary{n, off}
		switch {
		case rootOf(n) != rootOf(s.r.start.node):
			c.setSelection(&liveRange{start: focus, end: focus}, nil, 1)
		case cmpBoundary(anchor, focus) <= 0:
			c.setSelection(&liveRange{start: anchor, end: focus}, nil, 1)
		default:
			c.setSelection(&liveRange{start: focus, end: anchor}, nil, -1)
		}
		c.selectionChanged()
		return js.Undefined, nil
	})
	sel.method("setBaseAndExtent", func(call *js.Call) (js.Value, error) {
		get(call.This())
		c.needArgs(call, 4, "setBaseAndExtent", "Selection")
		an := c.rangeNodeArg(call, 0, "setBaseAndExtent", "Selection")
		ao := int(toUint32(call.Arg(1)))
		fn := c.rangeNodeArg(call, 2, "setBaseAndExtent", "Selection")
		fo := int(toUint32(call.Arg(3)))
		c.checkBoundary(an, ao)
		c.checkBoundary(fn, fo)
		if !inDoc(an) || !inDoc(fn) {
			return js.Undefined, nil
		}
		anchor, focus := boundary{an, ao}, boundary{fn, fo}
		r := &liveRange{start: anchor, end: anchor}
		dir := 1
		if rootOf(an) != rootOf(fn) {
			r.start, r.end = focus, focus
		} else if cmpBoundary(focus, anchor) < 0 {
			r.start, dir = focus, -1
		} else {
			r.end = focus
		}
		c.setSelection(r, nil, dir)
		c.selectionChanged()
		return js.Undefined, nil
	})
	sel.method("selectAllChildren", func(call *js.Call) (js.Value, error) {
		get(call.This())
		c.needArgs(call, 1, "selectAllChildren", "Selection")
		n := c.rangeNodeArg(call, 0, "selectAllChildren", "Selection")
		if n.Type == html.DoctypeNode {
			return js.Undefined, js.DOMException("InvalidNodeTypeError", "Failed to execute 'selectAllChildren' on 'Selection': The node provided is of type 'DocumentType'.")
		}
		if rootOf(n) != c.doc {
			return js.Undefined, nil
		}
		children := 0
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			children++
		}
		c.setSelection(&liveRange{start: boundary{n, 0}, end: boundary{n, children}}, nil, 1)
		c.selectionChanged()
		return js.Undefined, nil
	})
	sel.method("deleteFromDocument", func(call *js.Call) (js.Value, error) {
		if s := get(call.This()); s.r != nil {
			c.deleteRange(s.r)
			c.selectionChanged()
		}
		return js.Undefined, nil
	})
	sel.method("containsNode", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		c.needArgs(call, 1, "containsNode", "Selection")
		n := c.rangeNodeArg(call, 0, "containsNode", "Selection")
		return js.Bool(c.selectionContains(s, n, call.Bool(1))), nil
	})
	sel.method("modify", func(call *js.Call) (js.Value, error) {
		get(call.This())
		c.modifySelection(call.String(0), call.String(1), call.String(2))
		return js.Undefined, nil
	})
	sel.method("getComposedRanges", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		if s.r == nil {
			return vm.NewArray().Value(), nil
		}
		// The shadow roots whose nodes may be boundary points: an options
		// dictionary's shadowRoots, or (older form) the arguments.
		allowed := map[*html.Node]bool{}
		add := func(v js.Value) {
			if n := c.nodeArg(v); n != nil {
				allowed[n] = true
			}
		}
		if o, ok := asObj(call.Arg(0)); ok && c.nodeArg(o.Value()) == nil {
			if list, ok := asObj(jsGet(o, "shadowRoots")); ok {
				l := int(toInt(jsGet(list, "length")))
				for i := 0; i < l; i++ {
					add(jsGet(list, strconv.Itoa(i)))
				}
			}
		} else {
			for _, a := range call.Args() {
				add(a)
			}
		}
		rescope := func(b boundary, end bool) boundary {
			for {
				root := rootOf(b.node)
				host := c.shadowHosts.get(root)
				if host == nil || allowed[root] || host.Parent == nil {
					return b
				}
				i := nodeIndex(host)
				if end {
					i++
				}
				b = boundary{host.Parent, i}
			}
		}
		st := rs.staticCls.instance()
		pruneRanges(rs.static, &rs.staticMax)
		rs.static[weak.Make(st)] = &liveRange{start: rescope(s.r.start, false), end: rescope(s.r.end, true)}
		return vm.NewArray(st.Value()).Value(), nil
	})
	sel.method("toString", func(call *js.Call) (js.Value, error) {
		s := get(call.This())
		if s.r == nil {
			return js.Str(""), nil
		}
		if n := c.fieldInSelection(s); n != nil {
			return js.Str(c.selectedFieldText(n)), nil
		}
		return js.Str(c.renderedRangeText(s.r, false)), nil
	})

	// WebIDL lengths (required argument counts) of the methods.
	for name, n := range map[string]int{"getRangeAt": 1, "addRange": 1, "removeRange": 1, "collapse": 1,
		"setPosition": 1, "extend": 1, "setBaseAndExtent": 4, "selectAllChildren": 1, "containsNode": 1} {
		c.selSetLength(sel.proto, name, n)
	}
	c.selSetLength(rs.rangeCls.proto, "createContextualFragment", 1)

	getSelection := func(call *js.Call) (js.Value, error) { return object(), nil }
	_ = c.window().Set("getSelection", newFn(vm, "getSelection", getSelection))
	if doc := c.classes()["Document"]; doc != nil {
		doc.method("getSelection", func(call *js.Call) (js.Value, error) {
			if c.thisNode(call.This()) != c.doc {
				return js.Null, nil
			}
			return object(), nil
		})
	}
}
