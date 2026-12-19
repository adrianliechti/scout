package browser

import (
	"context"
	"testing"
	"time"
)

// TestCaretFromPoint checks document.caretPositionFromPoint and
// caretRangeFromPoint against what Chrome returns for the same page: text
// offsets, a text control's value offset (and the position before it for
// a range), an empty element's start, the nearest text below the content
// and null outside the viewport.
func TestCaretFromPoint(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<!doctype html><body style="margin:8px"><p style="font:16px monospace;margin:0">hello world</p>`+
		`<input id=i value="abcdef" style="font:16px monospace"><div id=e style="height:50px;width:100px"></div>`+
		`<p id=l style="margin:0;font:16px monospace">ab<b>cd</b>ef</p>`)
	if err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`(() => { const c = document.caretPositionFromPoint(30, 16); const r = c.getClientRect();
  return String(c) + ' ' + c.offsetNode.nodeName + ' ' + c.offset + ' ' + (r.width === 0 && r.height > 10) })()`, "[object CaretPosition] #text 2 true"},
		{`(() => { const r = i.getBoundingClientRect(), c = document.caretPositionFromPoint(r.x + 20, r.y + 8);
  return c.offsetNode.id + ' ' + c.offset })()`, "i 2"},
		{`(() => { const b = i.getBoundingClientRect(), r = document.caretRangeFromPoint(b.x + 20, b.y + 8);
  return Object.prototype.toString.call(r) + ' ' + r.startContainer.nodeName + ' ' + r.startOffset + ' ' + r.collapsed })()`, "[object Range] BODY 1 true"},
		{`(() => { const b = e.getBoundingClientRect(), c = document.caretPositionFromPoint(b.x + 50, b.y + 25);
  return c.offsetNode.id + ' ' + c.offset + ' ' + c.getClientRect().height })()`, "e 0 0"},
		{`(() => { const b = l.getBoundingClientRect(), c = document.caretPositionFromPoint(b.x + 30, b.y + 8);
  return c.offsetNode.data + ' ' + c.offset })()`, "cd 1"},
		{`(() => { const c = document.caretPositionFromPoint(700, 500); return c.offsetNode.data + ' ' + c.offset })()`, "ef 2"},
		{`document.caretPositionFromPoint(5000, 5000) + ' ' + document.caretPositionFromPoint(-1, 5) + ' ' + document.caretRangeFromPoint(-1, 5)`, "null null null"},
		{`(() => { try { document.caretPositionFromPoint(1); } catch (e) { return e.message; } })()`, "Failed to execute 'caretPositionFromPoint' on 'Document': 2 arguments required, but only 1 present."},
		{`document.caretPositionFromPoint.length + ' ' + document.caretRangeFromPoint.length`, "2 0"},
	})
}
