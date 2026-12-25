package browser

import (
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// What the user of a document did to its fields and editing hosts, for
// undo and redo.

// editHistory is a document's.
type editHistory struct {
	undo, redo []*editStep
	open       *editStep // the step more typing goes into
	style      typingStyle
	separator  string // the element of a new paragraph ("" is div)
	css        bool   // styleWithCSS
}

// editDepth is how many steps are kept.
const editDepth = 1000

// editStep is what one undo takes back.
type editStep struct {
	host          *html.Node // the field or editing host
	gen           int        // the field's generation: see fieldGen
	ops           []editOp
	before, after editSelection
	inserted      bool // it ends with an insertion: a deletion back starts a step
}

// editSelection is the selection of the document, or of a field.
type editSelection struct {
	anchor, focus boundary
}

type editOpKind uint8

const (
	opField  editOpKind = iota // text of a field
	opText                     // of a text node
	opInsert                   // a node inserted before next
	opRemove                   // removed from there
	opAttr
)

type editOp struct {
	kind         editOpKind
	node         *html.Node
	parent, next *html.Node
	off          int
	old, new     string
	name         string
	had, has     bool // the attribute, before and after
}

// How an edit goes on the step before it. What the user types or deletes
// makes one step until the caret moves, but a step also ends as in Chrome
// (editor.closes): with the first character on an empty line, with a
// deletion that leaves one or joins two, with a paragraph split in two and
// with the end of a list, unless that is all there is in the step.
type editGroup uint8

const (
	editAlone editGroup = iota
	editTyping
	editDeleting // back from the caret: not what was just typed
	editApart    // starts a step that others go on: deletes a word or line
)

// editor makes an edit, one that can be undone.
type editor struct {
	c      *Context
	host   *html.Node
	step   *editStep
	group  editGroup
	fresh  bool
	picks  bool // it deletes what was selected
	closes bool // what is typed next is another step
	style  typingStyle
	bare   bool         // the host is left empty
	picked []*html.Node // what is selected after it, not the caret
}

// editSelectionOf returns the selection in a field or editing host.
func (c *Context) editSelectionOf(host *html.Node) editSelection {
	if isTextLike(host) {
		a, f := c.selectionEnds(host)
		return editSelection{boundary{host, a}, boundary{host, f}}
	}
	if s := c.docSelection(); s.r != nil {
		return editSelection{s.anchor(), s.focus()}
	}
	return editSelection{}
}

// fieldGen counts how often a script set a field's text: what the user
// typed before can't be undone then.
func (c *Context) fieldGen(n *html.Node) int { return c.hstate().gen.get(n) }

func (c *Context) scriptSetField(n *html.Node) {
	if len(c.edits.undo)+len(c.edits.redo) > 0 {
		c.hstate().gen.set(n, c.fieldGen(n)+1)
	}
}

// newEditor starts an edit of a field or editing host.
func (c *Context) newEditor(host *html.Node, group editGroup) *editor {
	e := &editor{c: c, host: host, group: group}
	at := c.editSelectionOf(host)
	if s := c.edits.open; s != nil && group != editAlone && group != editApart && s.host == host && s.after == at && s.gen == c.fieldGen(host) &&
		!(group == editDeleting && s.inserted) {
		e.step = s
		return e
	}
	e.fresh = true
	e.step = &editStep{host: host, gen: c.fieldGen(host), before: at}
	return e
}

// done ends the edit, which left the selection as it is now.
func (e *editor) done() {
	h := &e.c.edits
	if e.fresh && len(e.step.ops) == 0 {
		h.open = nil
		return
	}
	e.step.after = e.c.editSelectionOf(e.host)
	e.step.inserted = e.group == editTyping
	if e.fresh {
		h.undo = slices.DeleteFunc(h.undo, func(s *editStep) bool { return !e.c.isConnected(s.host) })
		if len(h.undo) >= editDepth {
			h.undo = slices.Delete(h.undo, 0, len(h.undo)-editDepth+1)
		}
		h.undo = append(h.undo, e.step)
	}
	h.redo = nil
	if h.open = e.step; e.group == editAlone || e.closes && !e.fresh {
		h.open = nil
	}
}

func (e *editor) record(op editOp) {
	if k := len(e.step.ops); k > 0 && (op.kind == opText || op.kind == opField) && op.old == "" {
		if last := &e.step.ops[k-1]; last.kind == op.kind && last.node == op.node && last.off+utf16Len(last.new) == op.off {
			last.new += op.new
			return
		}
	}
	e.step.ops = append(e.step.ops, op)
}

// setText replaces cnt units from off of a text node's data.
func (e *editor) setText(n *html.Node, off, cnt int, s string) {
	i := byteOffset16(n.Data, off)
	old := n.Data[i : i+byteOffset16(n.Data[i:], cnt)]
	if old == s {
		return
	}
	e.c.replaceData(n, off, cnt, s)
	e.record(editOp{kind: opText, node: n, off: off, old: old, new: s})
}

// insert puts a node before next, taking it from where it is.
func (e *editor) insert(parent, n, next *html.Node) {
	if n.Parent != nil {
		if n.Parent == parent && (n == next || n.NextSibling == next) {
			return
		}
		e.remove(n)
	}
	e.c.insertBefore(parent, n, next)
	e.record(editOp{kind: opInsert, node: n, parent: parent, next: next})
}

func (e *editor) remove(n *html.Node) {
	op := editOp{kind: opRemove, node: n, parent: n.Parent, next: n.NextSibling}
	if n.Parent == nil {
		return
	}
	e.c.removeNode(n)
	e.record(op)
}

func (e *editor) setAttr(n *html.Node, name, val string) {
	old, had := getAttr(n, name)
	if had && old == val {
		return
	}
	if name == "style" {
		e.c.allowStyle(n, val)
	}
	e.c.setAttribute(n, name, val)
	e.record(editOp{kind: opAttr, node: n, name: name, old: old, had: had, new: val, has: true})
}

func (e *editor) removeAttr(n *html.Node, name string) {
	old, had := getAttr(n, name)
	if !had {
		return
	}
	e.c.removeAttribute(n, name)
	e.record(editOp{kind: opAttr, node: n, name: name, old: old, had: true})
}

// apply does op again, or takes it back. The page may have changed the
// nodes since: what no longer fits is left.
func (c *Context) applyEdit(op *editOp, undo bool) {
	old, new := op.old, op.new
	if undo {
		old, new = new, old
	}
	switch op.kind {
	case opField:
		v := c.fieldText(op.node)
		i := byteOffset16(v, op.off)
		j := i + byteOffset16(v[i:], utf16Len(old))
		c.setTyped(op.node, v[:i]+new+v[j:])
	case opText:
		i := byteOffset16(op.node.Data, op.off)
		if n := byteOffset16(op.node.Data[i:], utf16Len(old)); op.node.Data[i:i+n] == old {
			c.replaceData(op.node, op.off, utf16Len(old), new)
		}
	case opInsert, opRemove:
		if (op.kind == opInsert) == undo {
			if op.node.Parent == op.parent {
				c.removeNode(op.node)
			}
			return
		}
		if op.node.Parent != nil || containsNode(op.node, op.parent) {
			return
		}
		next := op.next
		if next != nil && next.Parent != op.parent {
			next = nil
		}
		c.insertBefore(op.parent, op.node, next)
	case opAttr:
		if has := op.has && !undo || op.had && undo; has {
			c.setAttribute(op.node, op.name, new)
		} else {
			c.removeAttribute(op.node, op.name)
		}
	}
}

// canUndo reports whether there is something to undo (or redo).
func (c *Context) canUndo(redo bool) bool {
	steps := &c.edits.undo
	if redo {
		steps = &c.edits.redo
	}
	for len(*steps) > 0 && !c.isConnected((*steps)[len(*steps)-1].host) {
		*steps = (*steps)[:len(*steps)-1] // (the page took it away)
	}
	return len(*steps) > 0
}

// CanUndo and CanRedo report whether there is an edit in the focused
// document that Undo takes back, or Redo does again.
func (c *Context) CanUndo() bool { return c.focusedContext().canUndo(false) }
func (c *Context) CanRedo() bool { return c.focusedContext().canUndo(true) }

// Undo takes back the user's last edit in the focused document, and Redo
// does it again.
func (c *Context) Undo() { c.focusedContext().undoStep(false, false) }
func (c *Context) Redo() { c.focusedContext().undoStep(true, false) }

func (c *Context) undoStep(redo, quiet bool) bool {
	from, to, typ := &c.edits.undo, &c.edits.redo, "historyUndo"
	if redo {
		from, to, typ = to, from, "historyRedo"
	}
	if !c.canUndo(redo) {
		return false
	}
	s := (*from)[len(*from)-1]
	if !quiet {
		t := s.host
		if f := c.keyTarget(); f != nil && c.selReadWrite(f) {
			t = f
		}
		ev := editEvent{typ: typ}
		if r := c.docSelection().r; r != nil && !isTextLike(t) && !c.plainText(t) {
			ev.ranges = []liveRange{*r}
		}
		if !c.beforeInput(t, ev) || len(*from) == 0 || (*from)[len(*from)-1] != s {
			return true
		}
	}
	*from = (*from)[:len(*from)-1]
	*to = append(*to, s)
	c.edits.open = nil
	c.edits.style = typingStyle{}
	c.edit(func() {
		if isTextLike(s.host) && s.gen != c.fieldGen(s.host) {
			return
		}
		if redo {
			for i := range s.ops {
				c.applyEdit(&s.ops[i], false)
			}
			return
		}
		for i := len(s.ops) - 1; i >= 0; i-- {
			c.applyEdit(&s.ops[i], true)
		}
	})
	if c.disposed || !c.isConnected(s.host) {
		return true
	}
	if c.focused != s.host && c.isFocusable(s.host) {
		if c.Focus(s.host); c.disposed || !c.isConnected(s.host) {
			return true
		}
	}
	at := s.before
	if redo {
		at = s.after
	}
	if isTextLike(s.host) {
		if s.gen == c.fieldGen(s.host) {
			c.lyStateChanged(s.host)
			c.selectFrom(s.host, at.anchor.off, at.focus.off)
		}
	} else if a, f := at.anchor, at.focus; a.node != nil && c.isConnected(a.node) && c.isConnected(f.node) {
		a.off, f.off = min(a.off, nodeLength(a.node)), min(f.off, nodeLength(f.node))
		c.selectBetween(a, f)
		c.restartPageCaret()
		c.selectionChanged()
	}
	c.inputWithData(s.host, "input", typ, "", js.Undefined)
	c.showCaret(s.host)
	return true
}

// selectBetween makes the document's selection reach from a to f.
func (c *Context) selectBetween(a, f boundary) {
	if cmpBoundary(f, a) < 0 {
		c.setSelection(&liveRange{start: f, end: a}, nil, -1)
	} else {
		c.setSelection(&liveRange{start: a, end: f}, nil, 1)
	}
}

// editEvent is what beforeinput and input tell of an edit.
type editEvent struct {
	typ, data string
	entries   js.Value // the data transfer of a paste
	textInput bool     // fires textInput too, with text
	text      string
	quiet     bool       // of document.execCommand: only input
	at        *html.Node // where beforeinput and textInput go, if not to the host
	ranges    []liveRange
}

// beforeInput fires beforeinput and textInput for an edit of t, and
// reports whether to go on with it.
func (c *Context) beforeInput(t *html.Node, ev editEvent) bool {
	if ev.quiet {
		return true
	}
	if ev.at != nil {
		t = ev.at
	}
	c.targetRanges = ev.ranges
	ok := c.inputWithData(t, "beforeinput", ev.typ, ev.data, ev.entries)
	c.targetRanges = nil
	if !ok || c.disposed || !c.isConnected(t) {
		return false
	}
	if !ev.textInput {
		return true
	}
	te := c.newEventObject("TextEvent", "textInput", true, true)
	c.events.Get(te).composed = true
	c.setEventField(te, "view", c.window())
	c.setEventField(te, "data", ev.text)
	return c.dispatch(c.wrap(t).Object(), te) && !c.disposed && c.isConnected(t)
}
