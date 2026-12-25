package browser

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Editing the text of fields, and what editing them and editing hosts
// (edit_text.go) have in common.

// TextInputType reports the focused field's input type for an on-screen
// keyboard, "textarea" for multiline editing, or "" to dismiss the keyboard.
func (c *Context) TextInputType() string {
	c = c.focusedContext()
	n := c.keyTarget()
	if n == nil || !c.selReadWrite(n) || strings.EqualFold(attr(n, "inputmode"), "none") {
		return ""
	}
	if isTag(n, "input") {
		return inputType(n)
	}
	return "textarea"
}

// InsertText inserts text at the caret of the focused editable element,
// firing beforeinput and input.
func (c *Context) InsertText(text string) {
	if c.popupInput(func(pc *Context) { pc.InsertText(text) }) {
		return
	}
	c.focusedContext().insertTextAs(text, "insertText", text)
}

// insertTextAs inserts text as the edit inputType (data is the events').
func (c *Context) insertTextAs(text, inputType, data string) {
	c.insertEdit(text, editEvent{typ: inputType, data: data, textInput: true, text: text})
}

// insertEdit inserts text in the field or editing host with the focus.
func (c *Context) insertEdit(text string, ev editEvent) bool {
	t := c.keyTarget()
	if t == nil || !c.selReadWrite(t) {
		return false
	}
	if !isTextLike(t) {
		return c.insertPage(t, text, ev)
	}
	if isDateInput(t) {
		c.dateInsert(t, text)
		return true
	}
	if !c.beforeInput(t, ev) || c.keyTarget() != t || !c.selReadWrite(t) {
		return true
	}
	start, end := c.textSelection(t)
	ins := normalizeNewlines(text)
	if isTag(t, "input") {
		ins = strings.ReplaceAll(ins, "\n", "")
		if strings.EqualFold(attr(t, "type"), "number") {
			v := c.fieldText(t)
			i := byteOffset16(v, start)
			if ins = numberText(v[:i], ins, v[i+byteOffset16(v[i:], end-start):]); ins == "" {
				return true
			}
			ev.data = ins
		}
	}
	if ml, ok := parseHTMLInt(attr(t, "maxlength")); ok && ml >= 0 {
		room := int(ml) - (utf16Len(c.fieldText(t)) - (end - start))
		if room <= 0 {
			return true
		}
		for i, r := range ins {
			room -= utf16.RuneLen(r)
			if room < 0 {
				ins = ins[:i]
				break
			}
		}
	}
	group := editTyping
	if ev.typ != "insertText" && ev.typ != "insertLineBreak" {
		group = editAlone
	}
	c.editField(t, start, end, ins, group, ev)
	return true
}

// setTyped sets the text of a field as its user does.
func (c *Context) setTyped(n *html.Node, text string) {
	if _, ok := c.edited.lookup(n); !ok {
		c.edited.set(n, c.controlValue(n))
	}
	v := text
	if isTag(n, "input") {
		switch t := inputType(n); t {
		case "number":
			v = c.sanitize(n, t, strings.TrimSuffix(text, "."))
		case "email", "url":
			v = c.sanitize(n, t, text)
		}
	}
	c.values.set(n, v)
	if v != text {
		c.hstate().typed.set(n, text)
	} else {
		c.hstate().typed.del(n)
	}
}

// editField replaces a UTF-16 range without re-encoding the whole value.
func (c *Context) editField(t *html.Node, start, end int, text string, group editGroup, ev editEvent) {
	e := c.newEditor(t, group)
	val := c.fieldText(t)
	at, to := c.textSelection(t)
	picked := at != to
	i := byteOffset16(val, start)
	j := i + byteOffset16(val[i:], end-start)
	switch {
	case !isTag(t, "textarea") && len(val) > j-i || group == editAlone:
	case text == "":
		empty := (i == 0 || val[i-1] == '\n') && (j == len(val) || val[j] == '\n')
		e.closes = !picked && (empty || val[i:j] == "\n")
	case text != "\n":
		e.closes = val == "" || i == len(val) && i > 0 && val[i-1] == '\n'
	}
	e.record(editOp{kind: opField, node: t, off: start, old: val[i:j], new: text})
	c.setTyped(t, val[:i]+text+val[j:])
	pos := start + utf16Len(text)
	c.selection.set(t, [2]int{pos, pos})
	c.hstate().selDir.del(t)
	c.userValidity.set(t, true)
	c.autofilled.del(t)
	c.lyStateChanged(t)
	e.done()
	c.inputWithData(t, "input", ev.typ, ev.data, js.Undefined)
	c.scheduleSelectionChange(t)
	c.showCaret(t)
	if c.savedTyped(t) {
		return
	}
	if hasAttr(t, "list") && c.focused == t {
		c.suggest(t, ev.typ != "insertReplacementText")
	}
}

// deleteKey deletes for Backspace and Delete: the selection, or what is
// before or after the caret.
func (c *Context) deleteKey(t *html.Node, k KeyInit) {
	mac := c.onMac()
	step := byChar
	backward := k.Key == "Backspace"
	switch {
	case k.Modifiers&modShift != 0 && !backward && !mac:
		return // (cuts, on other systems)
	case mac && k.Modifiers&modMeta != 0:
		step = toLineEdge
	case k.Modifiers&modCtrl != 0 || mac && k.Modifiers&modAlt != 0:
		step = byWord
	case k.Modifiers&modAlt != 0:
		return // (undoes, on Windows)
	}
	c.deleteBy(t, step, !backward, false)
}

// deleteType is the inputType of a deletion.
func deleteType(step caretStep, fwd bool) string {
	typ := "deleteContent"
	switch step {
	case byWord:
		typ = "deleteWord"
	case toLineEdge:
		typ = "deleteSoftLine"
	}
	if fwd {
		return typ + "Forward"
	}
	return typ + "Backward"
}

func (c *Context) deleteBy(t *html.Node, step caretStep, fwd, quiet bool) {
	if !c.selReadWrite(t) {
		return
	}
	if !isTextLike(t) {
		c.deletePage(t, step, fwd, editEvent{quiet: quiet})
		return
	}
	start, end := c.textSelection(t)
	if start == end {
		to := c.fieldStep(t, start, step, fwd)
		start, end = min(start, to), max(end, to)
	} else {
		step = byChar
	}
	ev := editEvent{typ: deleteType(step, fwd), quiet: quiet}
	if start == end && !fwd && step == byChar && quiet || !c.beforeInput(t, ev) || start == end {
		return
	}
	group := editDeleting
	if step != byChar {
		group = editApart
	} else if fwd {
		group = editTyping
	}
	c.editField(t, start, end, "", group, ev)
}

// fieldStep returns where moving by step from pos goes in a field's text,
// but for up and down.
func (c *Context) fieldStep(t *html.Node, pos int, step caretStep, fwd bool) int {
	b := c.lyBox(t)
	if b != nil && (b.Field == nil || b.Style.ControlPlaceholder) {
		b = nil
	}
	text := c.fieldText(t)
	size := utf16Len(text)
	switch step {
	case byChar:
		if b != nil {
			return b.Field.Step(pos, fwd)
		}
		val := toUTF16(text)
		if !fwd && pos > 0 {
			_, n := unitBefore(val, pos)
			return pos - n
		} else if fwd && pos < size {
			_, n := unitAt(val, pos)
			return pos + n
		}
	case byWord:
		if isTag(t, "input") && inputType(t) == "password" {
			break
		}
		at := byteOffset16(text, pos)
		from := strings.LastIndexByte(text[:at], '\n') + 1
		to := len(text)
		if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
			to = at + i
		}
		switch {
		case fwd && at == to && to < len(text):
			return pos + 1
		case !fwd && at == from && from > 0:
			return pos - 1
		}
		line := text[from:to]
		if i := wordStop(line, utf8.RuneCountInString(text[from:at]), fwd); i >= 0 {
			for j := range line {
				if i--; i < 0 {
					return utf16Len(text[:from+j])
				}
			}
			return utf16Len(text[:to])
		}
		if fwd {
			return utf16Len(text[:to])
		}
		return utf16Len(text[:from])
	case toLineEdge:
		if b != nil {
			line := b.Field.Lines[b.Field.LineAt(pos)]
			if fwd {
				return line.End
			}
			return line.Start
		}
	case toParagraphEdge, byParagraphEdge:
		at := byteOffset16(text, pos)
		if !fwd {
			return utf16Len(text[:strings.LastIndexByte(text[:max(at-1, 0)], '\n')+1])
		}
		if at = min(at+1, len(text)); at < len(text) {
			if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
				return utf16Len(text[:at+i])
			}
		}
	}
	if fwd {
		return size
	}
	return 0
}

// moveCaret moves the caret of a field or editing host for a key, and
// reports whether the key is its.
func (c *Context) moveCaret(t *html.Node, k KeyInit) bool {
	if !isTextLike(t) {
		return c.movePageCaret(t, k)
	}
	if !hasSelectableText(t) || k.Modifiers&modShift == 0 && (c.isDisabled(t) || hasAttr(t, "readonly")) {
		return false
	}
	b := c.lyBox(t)
	if b == nil || b.Field == nil {
		return false
	}
	if b.Style.ControlPlaceholder {
		return true
	}
	field := b.Field
	if wm := b.Style.WritingMode; wm.Vertical() {
		// the arrows along vertical lines move along them, the others
		// to the next or previous line
		fwd, back, next, prev := "ArrowDown", "ArrowUp", "ArrowRight", "ArrowLeft"
		if wm == layout.SidewaysLR {
			fwd, back = back, fwd
		}
		if wm.FlowRL() {
			next, prev = prev, next
		}
		switch k.Key {
		case fwd:
			k.Key = "ArrowRight"
		case back:
			k.Key = "ArrowLeft"
		case next:
			k.Key = "ArrowDown"
		case prev:
			k.Key = "ArrowUp"
		}
	}
	// ArrowLeft and ArrowRight are now line-left and line-right: they
	// move the caret backward and forward, the other way in a right-to-
	// left field (Chrome moves it logically, by the block's direction)
	step, fwd, ok := c.caretCommand(k, b.Style.RTL)
	if !ok || step == byPage && len(field.Lines) == 1 && !isTag(t, "textarea") {
		return false
	}
	anchor, focus := c.selectionEnds(t)
	extend := k.Modifiers&modShift != 0
	from := focus
	if !extend && anchor != focus && (step == byPage || c.onMac() && (step == byLine || step == byParagraph)) {
		if from = min(anchor, focus); fwd {
			from = max(anchor, focus)
		}
	}
	pos := from
	switch step {
	case byChar:
		if extend || anchor == focus {
			pos = c.fieldStep(t, from, step, fwd)
			break
		}
		// a selection collapses to its line-left or line-right end: its
		// start or end as its text runs, or as the block's direction
		// when its ends run different ways
		left := !b.Style.RTL
		if a, z := field.RTLText(min(anchor, focus), false), field.RTLText(max(anchor, focus), true); a == z {
			left = !a
		}
		if (k.Key == "ArrowLeft") == left {
			pos = min(anchor, focus)
		} else {
			pos = max(anchor, focus)
		}
	case byLine, byParagraph, byPage:
		row := field.LineAt(from)
		x := c.keepX(boundary{t, from}, func() float64 { return field.Lines[row].XAt(from) })
		by := 1
		switch step {
		case byParagraph:
			// to the line at x of another paragraph
			text := c.fieldText(t)
			starts := func(i int) bool {
				s := field.Lines[i].Start
				return s > 0 && text[byteOffset16(text, s)-1] == '\n'
			}
			if fwd {
				for row+by < len(field.Lines) && !starts(row+by) {
					by++
				}
			} else {
				for row-by >= 0 && !starts(row-by+1) {
					by++
				}
			}
		case byPage:
			// as many lines as show but for one, or an eighth
			size := b.PaddingBox().H
			if b.Style.WritingMode.Vertical() {
				size = b.PaddingBox().W
			}
			h := size * .875
			if c.onMac() {
				h = max(h, size-40)
			}
			by = max(1, int(h/field.LineHeight))
		}
		if !fwd {
			by = -by
		}
		to, last := row+by, len(field.Lines)-1
		switch {
		case to < 0 || step == byPage && to == 0:
			pos = 0
		case to > last || step == byPage && to == last:
			pos = field.Lines[len(field.Lines)-1].End
		default:
			pos = field.Lines[to].OffsetNear(x)
		}
		if step == byPage && pos == from {
			return false // the page scrolls
		}
	default:
		pos = c.fieldStep(t, from, step, fwd)
	}
	if c.caretX.p = (boundary{t, pos}); step != byLine && step != byParagraph && step != byPage {
		c.caretX.on = false
	}
	to := anchor
	if !extend {
		to = pos
	}
	if to == anchor && pos == focus {
		return true
	}
	c.selectField(t, to, pos)
	c.showCaret(t)
	return true
}

// selectField moves the selection of a field for its user.
func (c *Context) selectField(t *html.Node, anchor, pos int) {
	s0, e0 := c.textSelection(t)
	c.selectFrom(t, anchor, pos)
	c.edits.open = nil
	if s, e := c.textSelection(t); s != e && (s != s0 || e != e0) {
		c.fireSelect(t)
	}
}

// fireSelect queues a select event; changes in one task fire one.
func (c *Context) fireSelect(n *html.Node) {
	hs := c.hstate()
	if hs.selEvent.get(n) {
		return
	}
	hs.selEvent.set(n, true)
	c.queueTask(0, func() {
		hs.selEvent.del(n)
		c.fire(n, "select", true, false)
	})
}
