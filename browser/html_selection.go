package browser

// Text control selection APIs of <input> and <textarea>: selectionStart,
// selectionEnd, selectionDirection, select(), setSelectionRange() and
// setRangeText(), with the queued select and selectionchange events.

import (
	"math"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/paint"
)

// selectionAPIApplies reports whether selectionStart, selectionEnd,
// selectionDirection, setRangeText and setSelectionRange apply to n.
func selectionAPIApplies(n *html.Node) bool {
	if isTag(n, "textarea") {
		return true
	}
	if !isTag(n, "input") {
		return false
	}
	switch inputType(n) {
	case "text", "search", "url", "tel", "password":
		return true
	}
	return false
}

// hasSelectableText reports whether select() selects text in n (types
// with no selectable text, such as date or color, do nothing).
func hasSelectableText(n *html.Node) bool {
	if selectionAPIApplies(n) {
		return true
	}
	if isTag(n, "input") {
		switch inputType(n) {
		case "email", "number":
			return true
		}
	}
	return false
}

// textSelection returns n's selection clamped to its value.
func (c *Context) textSelection(n *html.Node) (int, int) {
	l := utf16Len(c.controlValue(n))
	s := c.selection[n]
	end := min(s[1], l)
	return min(s[0], end), end
}

func (c *Context) selectionDirection(n *html.Node) string {
	if d, ok := c.hstate().selDir[n]; ok {
		return d
	}
	return "none"
}

// setSelectionRange implements "set the selection range".
func (c *Context) setTextSelection(n *html.Node, start, end int, dir string) {
	l := utf16Len(c.controlValue(n))
	end = max(0, min(end, l))
	start = max(0, min(start, end))
	if dir != "forward" && dir != "backward" {
		dir = "none"
	}
	os, oe := c.textSelection(n)
	_, had := c.selection[n]
	c.selection[n] = [2]int{start, end}
	c.hstate().selDir[n] = dir
	if !had || os != start || oe != end {
		c.scheduleSelectionChange(n)
	}
}

// caretToEnd moves the text entry cursor to the end of the value,
// unselecting any selected text and resetting the selection direction.
func (c *Context) caretToEnd(n *html.Node) {
	l := utf16Len(c.controlValue(n))
	c.selection[n] = [2]int{l, l}
	delete(c.hstate().selDir, n)
	c.restartCaret(n)
}

func (c *Context) restartCaret(n *html.Node) {
	if n == c.focused && hasSelectableText(n) {
		c.caretSince = time.Now()
		c.revealCaret = true
	}
}

// fieldSelection is sampled once per frame. Renderers can repaint a blink
// or a changed selection without changing the DOM or invalidating layout.
func (c *Context) fieldSelection(live bool) paint.TextSelection {
	n := c.focused
	if n == nil || !hasSelectableText(n) || !c.isConnected(n) || c.isDisabled(n) {
		return paint.TextSelection{}
	}
	start, end := c.selection[n][0], c.selection[n][1]
	if c.revealCaret {
		c.revealCaret = false
		_, pos := c.selectionEnds(n)
		if b := c.lyBox(n); b != nil && b.Field != nil {
			field := b.Field
			i := field.LineAt(pos)
			cr := b.FieldRect(field.Lines[i].XAt(pos), float64(i)*field.LineHeight, 0, field.LineHeight)
			r := b.ContentBox()
			sx, sy := b.ScrollOffset()
			// the caret is 1px along its line
			if b.Style.WritingMode.Vertical() {
				cr.H = 1
			} else {
				cr.W = 1
			}
			c.setElementScroll(n, max(cr.X+cr.W-r.W, min(sx, cr.X)), max(cr.Y+cr.H-r.H, min(sy, cr.Y)))
		}
	}
	if start == end && (!live || hasAttr(n, "readonly") || time.Since(c.caretSince)/(500*time.Millisecond)%2 != 0) {
		return paint.TextSelection{}
	}
	return paint.TextSelection{Node: n, Start: start, End: end}
}

// selectionEnds returns the stationary anchor and moving end, in that order.
func (c *Context) selectionEnds(n *html.Node) (int, int) {
	start, end := c.textSelection(n)
	if c.selectionDirection(n) == "backward" {
		return end, start
	}
	return start, end
}

func (c *Context) selectFrom(n *html.Node, anchor, pos int) {
	dir := "forward"
	if pos < anchor {
		dir = "backward"
	}
	c.setTextSelection(n, min(anchor, pos), max(anchor, pos), dir)
}

// scheduleSelectionChange queues one selectionchange event for n, folding
// changes made before it fires.
func (c *Context) scheduleSelectionChange(n *html.Node) {
	c.restartCaret(n)
	hs := c.hstate()
	if hs.selChange[n] {
		return
	}
	hs.selChange[n] = true
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		delete(hs.selChange, n)
		c.dispatchSimple(c.wrap(n), "selectionchange", true, false)
		return js.Undefined, nil
	}), 0, false, nil)
}

// selectionOffset converts a selection IDL value (unsigned long?).
func selectionOffset(v js.Value) int {
	if v.IsNull() {
		return 0
	}
	return int(toUint32(v))
}

func (c *Context) installSelectionAPI(cl *class) {
	vm := c.realm
	check := func(n *html.Node) {
		if !selectionAPIApplies(n) {
			c.throwDOM("InvalidStateError", "The input element's type ('"+inputType(n)+"') does not support selection.")
		}
	}
	pending := map[*html.Node]bool{} // a select event is queued
	fireSelect := func(n *html.Node) {
		if pending[n] {
			return // (changes in one task fire one event)
		}
		pending[n] = true
		c.addTimer(newFn(vm, "", func(*js.Call) (js.Value, error) {
			delete(pending, n)
			c.dispatchSimple(c.wrap(n), "select", true, false)
			return js.Undefined, nil
		}), 0, false, nil)
	}
	// setSelection is the API's "set the selection range": a change queues
	// a select event (typing moves the selection without one).
	setSelection := func(n *html.Node, start, end int, dir string) {
		s0, e0 := c.textSelection(n)
		d0 := c.selectionDirection(n)
		c.setTextSelection(n, start, end, dir)
		if s1, e1 := c.textSelection(n); s1 != s0 || e1 != e0 || c.selectionDirection(n) != d0 {
			fireSelect(n)
		}
	}
	cl.accessor("selectionStart", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if !selectionAPIApplies(n) {
			return js.Null, nil
		}
		s, _ := c.textSelection(n)
		return js.Int(int64(s)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		check(n)
		start := selectionOffset(v)
		_, end := c.textSelection(n)
		setSelection(n, start, max(start, end), c.selectionDirection(n))
		return nil
	})
	cl.accessor("selectionEnd", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if !selectionAPIApplies(n) {
			return js.Null, nil
		}
		_, e := c.textSelection(n)
		return js.Int(int64(e)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		check(n)
		start, _ := c.textSelection(n)
		setSelection(n, start, selectionOffset(v), c.selectionDirection(n))
		return nil
	})
	cl.accessor("selectionDirection", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if !selectionAPIApplies(n) {
			return js.Null, nil
		}
		return js.Str(c.selectionDirection(n)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		check(n)
		s, e := c.textSelection(n)
		dir := ""
		if !v.IsNull() {
			dir = toStr(v)
		}
		setSelection(n, s, e, dir)
		return nil
	})
	cl.method("select", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if !hasSelectableText(n) {
			return js.Undefined, nil
		}
		setSelection(n, 0, math.MaxInt32, "none")
		return js.Undefined, nil
	})
	cl.method("setSelectionRange", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		start, end := selectionOffset(call.Arg(0)), selectionOffset(call.Arg(1))
		dir := ""
		if d := call.Arg(2); !d.IsUndefined() {
			dir = toStr(d)
		}
		check(n)
		setSelection(n, start, end, dir)
		return js.Undefined, nil
	})
	cl.method("setRangeText", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if call.Len() == 0 {
			iface := "HTMLInputElement"
			if isTag(n, "textarea") {
				iface = "HTMLTextAreaElement"
			}
			return js.Undefined, js.TypeError("Failed to execute 'setRangeText' on '" + iface + "': 1 argument required, but only 0 present.")
		}
		if call.Len() == 2 {
			return js.Undefined, js.TypeError("Failed to execute 'setRangeText': 2 arguments is not a valid overload.")
		}
		repl := call.String(0)
		explicit := call.Len() >= 3
		var start, end int
		mode := "preserve"
		if explicit {
			start, end = int(toUint32(call.Arg(1))), int(toUint32(call.Arg(2)))
			if m := call.Arg(3); !m.IsUndefined() {
				switch ms := toStr(m); ms {
				case "select", "start", "end", "preserve":
					mode = ms
				default:
					return js.Undefined, js.TypeError("Failed to execute 'setRangeText': The provided value '" + ms + "' is not a valid enum value of type SelectionMode.")
				}
			}
		}
		check(n)
		if explicit && start > end {
			return js.Undefined, js.DOMException("IndexSizeError", "The provided start value is larger than the end value.")
		}
		selStart, selEnd := c.textSelection(n)
		if !explicit {
			start, end = selStart, selEnd
		}
		u := toUTF16(c.controlValue(n))
		start, end = min(start, len(u)), min(end, len(u))
		ru := toUTF16(repl)
		nv := fromUTF16(u[:start]) + repl + fromUTF16(u[end:])
		c.setRawValue(n, nv)
		newEnd := start + len(ru)
		switch mode {
		case "select":
			selStart, selEnd = start, newEnd
		case "start":
			selStart, selEnd = start, start
		case "end":
			selStart, selEnd = newEnd, newEnd
		default:
			delta := len(ru) - (end - start)
			if selStart > end {
				selStart += delta
			} else if selStart > start {
				selStart = start
			}
			if selEnd > end {
				selEnd += delta
			} else if selEnd > start {
				selEnd = newEnd
			}
		}
		setSelection(n, selStart, selEnd, c.selectionDirection(n))
		return js.Undefined, nil
	})
}

// setRawValue sets the value of an input or textarea as an edit (dirty,
// sanitized) without moving the text entry cursor.
func (c *Context) setRawValue(n *html.Node, v string) {
	if isTag(n, "textarea") {
		c.values[n] = normalizeNewlines(v)
	} else {
		c.values[n] = c.sanitize(n, inputType(n), v)
		delete(c.hstate().cleanValue, n)
	}
	c.lyStateChanged(n)
}

// normalizeNewlines replaces CRLF pairs and lone CRs with LF.
func normalizeNewlines(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// childTextContent concatenates n's Text children.
func childTextContent(n *html.Node) string {
	var b strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.TextNode {
			b.WriteString(ch.Data)
		}
	}
	return b.String()
}
