package browser

import (
	"bytes"
	"sync"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Browser-wide state behind the Permissions and Clipboard APIs: permission
// states set by the embedder (e.g. a test runner or CDP's
// Browser.grantPermissions) and the browser-local clipboard.
type browserShared struct {
	mu        sync.Mutex
	perms     map[string]string
	clipboard ClipboardItem
}

var sharedState sync.Map // *Browser -> *browserShared

func (b *Browser) shared() *browserShared {
	if v, ok := sharedState.Load(b); ok {
		return v.(*browserShared)
	}
	v, _ := sharedState.LoadOrStore(b, &browserShared{perms: map[string]string{}})
	return v.(*browserShared)
}

// SetPermission sets the state ("granted", "denied" or "prompt") reported
// for the permission name (e.g. "clipboard-read") in every page.
func (b *Browser) SetPermission(name, state string) {
	s := b.shared()
	s.mu.Lock()
	s.perms[name] = state
	s.mu.Unlock()
}

// ClearPermissions resets every permission to its default ("prompt").
func (b *Browser) ClearPermissions() {
	s := b.shared()
	s.mu.Lock()
	s.perms = map[string]string{}
	s.mu.Unlock()
}

// PermissionState returns the state of the permission name.
func (b *Browser) PermissionState(name string) string {
	s := b.shared()
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.perms[name]; ok {
		return st
	}
	return "prompt"
}

// Clipboard returns the text on the browser's clipboard.
func (b *Browser) Clipboard() string {
	s := b.shared()
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.clipboard["text/plain"])
}

// SetClipboard replaces the text on the browser's clipboard.
func (b *Browser) SetClipboard(text string) {
	s := b.shared()
	s.mu.Lock()
	s.clipboard = ClipboardItem{"text/plain": []byte(text)}
	s.mu.Unlock()
}

// ClipboardItem contains the MIME representations of one clipboard item.
// Text uses UTF-8. Binary values, such as image/png, are raw bytes.
type ClipboardItem map[string][]byte

func (b *Browser) setClipboardItem(item ClipboardItem) {
	clone := make(ClipboardItem, len(item))
	for typ, value := range item {
		clone[typ] = bytes.Clone(value)
	}
	s := b.shared()
	s.mu.Lock()
	s.clipboard = clone
	s.mu.Unlock()
}

// clipboardEntries exchanges [type, bytes] pairs with clipboard.js.
func (c *Context) clipboardEntries(item ClipboardItem) js.Value {
	var entries []js.Value
	for _, typ := range sortedKeys(item) {
		b := c.realm().NewUint8Array(bytes.Clone(item[typ]))
		entries = append(entries, c.realm().NewArray(js.Str(typ), b.Value()).Value())
	}
	return c.realm().NewArray(entries...).Value()
}

func clipboardItem(v js.Value) ClipboardItem {
	a, ok := asObj(v)
	if !ok {
		return nil
	}
	item := make(ClipboardItem)
	n, _ := arrayLen(a)
	for i := range n {
		entry, ok := asObj(jsGet(a, itoa(i)))
		if !ok {
			continue
		}
		typ, ok := stringOf(jsGet(entry, "0"))
		if !ok || typ == "" {
			continue
		}
		if o, ok := asObj(jsGet(entry, "1")); ok {
			if b, ok := o.Bytes(); ok {
				item[typ] = bytes.Clone(b)
			}
		}
	}
	return item
}

func (c *Context) installClipboardNatives(n *js.Object) {
	vm := c.realm()
	b := c.page.b
	_ = n.Set("permissionState", newFn(vm, "permissionState", func(call *js.Call) (js.Value, error) {
		return js.Str(b.PermissionState(call.String(0))), nil
	}))
	_ = n.Set("clipboardRead", newFn(vm, "clipboardRead", func(*js.Call) (js.Value, error) { return js.Str(b.Clipboard()), nil }))
	_ = n.Set("clipboardWrite", newFn(vm, "clipboardWrite", func(call *js.Call) (js.Value, error) {
		b.SetClipboard(call.String(0))
		return js.Undefined, nil
	}))
	_ = n.Set("clipboardReadItem", newFn(vm, "clipboardReadItem", func(*js.Call) (js.Value, error) {
		s := b.shared()
		s.mu.Lock()
		item := s.clipboard
		s.mu.Unlock()
		return c.clipboardEntries(item), nil
	}))
	_ = n.Set("clipboardWriteItem", newFn(vm, "clipboardWriteItem", func(call *js.Call) (js.Value, error) {
		b.setClipboardItem(clipboardItem(call.Arg(0)))
		return js.Undefined, nil
	}))
}

// Copy and Cut dispatch the user's clipboard command. A nil result
// means to leave the system clipboard untouched. A page can supply its
// own formats by canceling the event and populating clipboardData.
func (c *Context) Copy() ClipboardItem { return c.focusedContext().copyOrCut("copy") }
func (c *Context) Cut() ClipboardItem  { return c.focusedContext().copyOrCut("cut") }

// ClipboardKey runs the clipboard command of a shortcut (Ctrl, or Command,
// with C, X or V) whose KeyDown the page let through, with the browser's
// own clipboard: for automation, which has no window that does.
func (c *Context) ClipboardKey(k KeyInit) {
	if k.Modifiers != modCtrl && k.Modifiers != modMeta || c.disposed {
		return
	}
	switch k.Key {
	case "c", "C":
		c.Copy()
	case "x", "X":
		c.Cut()
	case "v", "V":
		s := c.page.b.shared()
		s.mu.Lock()
		item := s.clipboard
		s.mu.Unlock()
		c.Paste(item)
	}
}

func (c *Context) fireClipboard(t *html.Node, cmd string, entries js.Value) js.Value {
	fire, ok := assertFunction(jsGet(c.native(), "fireClipboard"))
	if !ok {
		return js.Undefined
	}
	v, err := fire(js.Undefined, c.wrap(t), js.Str(cmd), entries)
	if err != nil || c.disposed {
		return js.Undefined
	}
	return v
}

// selectedFieldText is also used for dragging a selection. A password
// selection cannot supply text to either data transfer.
func (c *Context) selectedFieldText(t *html.Node) string {
	if isTag(t, "input") && inputType(t) == "password" {
		return ""
	}
	start, end := c.textSelection(t)
	if start == end {
		return ""
	}
	v := c.fieldText(t)
	return v[byteOffset16(v, start):byteOffset16(v, end)]
}

func (c *Context) copyOrCut(cmd string) ClipboardItem {
	t := c.keyTarget()
	if t == nil || isTag(t, "input") && inputType(t) == "password" {
		return nil
	}
	target := t
	if r := c.docSelection().r; !isTextLike(t) && r != nil && !r.collapsed() {
		target = r.start.node
		if target.Type != html.ElementNode {
			target = target.Parent
		}
		if target == nil || !c.isConnected(target) {
			return nil
		}
	}
	result := c.fireClipboard(target, cmd, js.Undefined)
	if item := clipboardItem(result); item != nil {
		if len(item) == 0 {
			return nil
		}
		c.page.b.setClipboardItem(item)
		return item
	}
	if !result.Truthy() || c.keyTarget() != t {
		return nil
	}
	var text string
	if isTextLike(t) {
		text = c.selectedFieldText(t)
	} else if r := c.docSelection().r; r != nil && !r.collapsed() {
		text = c.selectionText(r)
	}
	if text == "" || cmd == "cut" && !c.selReadWrite(t) {
		return nil
	}
	item := ClipboardItem{"text/plain": []byte(text)}
	c.page.b.setClipboardItem(item)
	if cmd == "cut" && c.fireInputEvent(t, "beforeinput", "deleteByCut", "") &&
		!c.disposed && c.keyTarget() == t && c.selReadWrite(t) {
		if isTextLike(t) {
			start, end := c.textSelection(t)
			if start != end {
				c.editField(t, start, end, "", "deleteByCut", "")
			}
		} else if r := c.editableRange(t); r != nil && !r.collapsed() {
			c.deleteRange(r)
			c.fireInputEvent(t, "input", "deleteByCut", "")
			c.selectionChanged()
		}
	}
	return item
}

// Paste offers the formats supplied by the window to the focused document.
// The data stays local to this action. Other tabs cannot read it through
// navigator.clipboard. The default edit inserts plain text only.
func (c *Context) Paste(item ClipboardItem) {
	c = c.focusedContext()
	t := c.keyTarget()
	if t == nil || len(item) == 0 {
		return
	}
	entries := c.clipboardEntries(item)
	if !c.fireClipboard(t, "paste", entries).Truthy() || c.keyTarget() != t {
		return
	}
	if text := normalizeNewlines(string(item["text/plain"])); text != "" {
		c.insertWithData(text, "insertFromPaste", text, entries)
	}
}
