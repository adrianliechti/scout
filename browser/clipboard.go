package browser

import (
	"bytes"
	"slices"
	"strings"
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

// SetPermission sets the state ("granted", "denied" or "prompt") reported
// for the permission name (e.g. "clipboard-read") in every page.
func (b *Browser) SetPermission(name, state string) {
	s := &b.shared
	s.mu.Lock()
	if s.perms == nil {
		s.perms = make(map[string]string)
	}
	s.perms[name] = state
	s.mu.Unlock()
}

// ClearPermissions resets every permission to its default ("prompt").
func (b *Browser) ClearPermissions() {
	s := &b.shared
	s.mu.Lock()
	s.perms = nil
	s.mu.Unlock()
}

// PermissionState returns the state of the permission name.
func (b *Browser) PermissionState(name string) string {
	s := &b.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.perms[name]; ok {
		return st
	}
	return "prompt"
}

// Clipboard returns the text on the browser's clipboard.
func (b *Browser) Clipboard() string {
	s := &b.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.clipboard["text/plain"])
}

// SetClipboard replaces the text on the browser's clipboard.
func (b *Browser) SetClipboard(text string) {
	s := &b.shared
	s.mu.Lock()
	s.clipboard = ClipboardItem{"text/plain": []byte(text)}
	s.mu.Unlock()
}

// ClipboardItem contains the MIME representations of one clipboard item.
// Text uses UTF-8. Binary values, such as image/png, are raw bytes.
type ClipboardItem map[string][]byte

// SetClipboardWriter connects copies and cuts to the window's clipboard.
// The writer runs on the page's event loop after Hooks.Copy. It must return
// promptly and must not modify the item or call back into the page. An error
// prevents the copy and any cut. With a nil writer only the browser's own
// clipboard is used, as in automation.
func (p *Page) SetClipboardWriter(write func(ClipboardItem) error) {
	_ = p.Do(func(*Context) { p.writeClipboard = write })
}

func (i ClipboardItem) clone() ClipboardItem {
	clone := make(ClipboardItem, len(i))
	for typ, value := range i {
		clone[typ] = bytes.Clone(value)
	}
	return clone
}

func (b *Browser) setClipboardItem(item ClipboardItem) {
	s := &b.shared
	s.mu.Lock()
	s.clipboard = item.clone()
	s.mu.Unlock()
}

func (b *Browser) clipboardItem() ClipboardItem {
	s := &b.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clipboard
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

func notAllowed(msg string) error { return js.DOMException("NotAllowedError", msg) }

// Scripts can write to a window's clipboard only while the document has
// focus and transient user activation. Menu and shortcut commands come
// directly from the window and do not need a preceding input event.
func (c *Context) scriptCopy(item ClipboardItem) bool {
	if c.page.b.PermissionState("clipboard-write") == "denied" {
		return false
	}
	if c.page.writeClipboard != nil {
		if _, active := c.activationState(); !active || !c.fullyActive() || c.unloadHidden || !c.documentHasFocus(c.doc) {
			return false
		}
	}
	return c.copyItem(item) != nil
}

// copyItem writes the same filtered representations to both clipboards.
func (c *Context) copyItem(item ClipboardItem) ClipboardItem {
	if item = c.mayCopy(item); len(item) == 0 {
		return nil
	}
	if write := c.page.writeClipboard; write != nil {
		if err := write(item); err != nil {
			c.page.log.Warn("cannot write clipboard", "err", err)
			return nil
		}
	}
	c.page.b.setClipboardItem(item)
	return item
}

func (c *Context) installClipboardNatives(n *js.Object) {
	vm := c.realm()
	b := c.page.b
	_ = n.Set("permissionState", newFn(vm, "permissionState", func(call *js.Call) (js.Value, error) {
		return js.Str(b.PermissionState(call.String(0))), nil
	}))
	_ = n.Set("clipboardRead", newFn(vm, "clipboardRead", func(*js.Call) (js.Value, error) {
		item := b.clipboardItem()
		if c.page.b.opts.Hooks.Paste != nil { // (it is asked about what the page gets)
			text, ok := item["text/plain"]
			if !ok {
				return js.Str(""), nil
			}
			if item = c.mayPaste(ClipboardItem{"text/plain": text}); item == nil {
				return js.Undefined, notAllowed("Read permission denied.")
			}
		}
		return js.Str(string(item["text/plain"])), nil
	}))
	_ = n.Set("clipboardWrite", newFn(vm, "clipboardWrite", func(call *js.Call) (js.Value, error) {
		item := ClipboardItem{"text/plain": []byte(call.String(0))}
		if !c.scriptCopy(item) {
			return js.Undefined, notAllowed("Write permission denied.")
		}
		return js.Undefined, nil
	}))
	_ = n.Set("copySelection", newFn(vm, "copySelection", func(call *js.Call) (js.Value, error) {
		t := c.keyTarget()
		if t == nil {
			return js.Undefined, nil
		}
		if item := c.selectedItem(t); item != nil && !c.scriptCopy(item) {
			return js.False, nil
		}
		if t = c.execTarget(); call.Arg(0).Truthy() && t != nil {
			c.deleteCut(t, true)
		}
		return js.True, nil
	}))
	_ = n.Set("clipboardReadItem", newFn(vm, "clipboardReadItem", func(*js.Call) (js.Value, error) {
		item := b.clipboardItem()
		if len(item) > 0 {
			if item = c.mayPaste(item); item == nil {
				return js.Undefined, notAllowed("Read permission denied.")
			}
		}
		return c.clipboardEntries(item), nil
	}))
	_ = n.Set("clipboardWriteItem", newFn(vm, "clipboardWriteItem", func(call *js.Call) (js.Value, error) {
		if !c.scriptCopy(clipboardItem(call.Arg(0))) {
			return js.Undefined, notAllowed("Write permission denied.")
		}
		return js.Undefined, nil
	}))
}

// Copy and Cut dispatch the user's clipboard command and return the item
// written, or nil if nothing was copied. A page can supply its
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
		c.Paste(c.page.b.clipboardItem())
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
	result := c.fireClipboard(c.clipboardTarget(t), cmd, js.Undefined)
	if item := clipboardItem(result); item != nil {
		return c.copyItem(item)
	}
	if !result.Truthy() || c.keyTarget() != t {
		return nil
	}
	if cmd == "cut" && !c.selReadWrite(t) {
		return nil
	}
	item := c.copyItem(c.selectedItem(t))
	if item == nil {
		return nil
	}
	if cmd == "cut" {
		c.deleteCut(t, false)
	}
	return item
}

// clipboardTarget returns the element clipboard events go to when t has
// the focus: the one the selection starts in.
func (c *Context) clipboardTarget(t *html.Node) *html.Node {
	r := c.docSelection().r
	if isTextLike(t) || r == nil || r.collapsed() && c.editingHost(r.start.node) == nil {
		return t
	}
	n := r.start.node
	if n.Type != html.ElementNode {
		n = n.Parent
	}
	if n == nil || n.Type != html.ElementNode || !c.isConnected(n) {
		return t
	}
	return n
}

// selectedItem returns what a copy takes when t has the focus, nil for
// nothing.
func (c *Context) selectedItem(t *html.Node) ClipboardItem {
	item := ClipboardItem{}
	if isDateInput(t) {
		if e := c.dateEditOf(t); e.all {
			item["text/plain"] = []byte(c.dateText(t).String())
		}
	} else if isTextLike(t) {
		item["text/plain"] = []byte(c.selectedFieldText(t))
	} else if r := c.docSelection().r; r != nil && !r.collapsed() {
		item["text/plain"] = []byte(c.selectionText(r))
		if host := c.editingHost(r.start.node); host == nil || !c.plainText(host) {
			if m := c.selectionMarkup(r); m != "" {
				item["text/html"] = []byte(m)
			}
		}
	}
	if len(item["text/plain"]) == 0 {
		return nil
	}
	return item
}

// selectionMarkup returns the markup of what is selected and shows.
func (c *Context) selectionMarkup(r *liveRange) string {
	var part func(n *html.Node) *html.Node
	part = func(n *html.Node) *html.Node {
		switch n.Type {
		case html.TextNode:
			from, to := 0, utf16Len(n.Data)
			if n == r.start.node {
				from = r.start.off
			}
			if n == r.end.node {
				to = r.end.off
			}
			if from < to {
				return newText(n.Data[byteOffset16(n.Data, from):byteOffset16(n.Data, to)])
			}
			return nil
		case html.ElementNode:
		default:
			return nil
		}
		if n.Namespace == "" && (nonRenderedTags[n.Data] || isTag(n, "template")) || !c.isRendered(n) {
			return nil
		}
		out := c.copiedElement(n)
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if i := nodeIndex(ch); comparePoints(n, i, r.end.node, r.end.off) >= 0 || comparePoints(n, i+1, r.start.node, r.start.off) <= 0 {
				continue
			}
			if p := part(ch); p != nil {
				out.AppendChild(p)
			}
		}
		if out.FirstChild == nil && n.FirstChild != nil {
			return nil
		}
		return out
	}
	root := commonAncestor(r.start.node, r.end.node)
	top := part(root)
	if top == nil {
		return ""
	}
	if root.Type != html.ElementNode {
		out := &html.Node{Type: html.ElementNode, Data: "div"}
		out.AppendChild(top)
		if top, root = out, root.Parent; root == nil {
			return ""
		}
		top.Data, top.Attr = root.Data, c.copiedElement(root).Attr
	}
	// what formats all of it goes along, and the list or heading it is in
	n := root
	for p := root; p != nil && p.Type == html.ElementNode && !isTag(p, "body", "html"); p = p.Parent {
		block := c.caretBlock(p)
		if p != root {
			out := c.copiedElement(p)
			out.AppendChild(top)
			top = out
		}
		if n = p; block && !isTag(p, "tbody", "thead", "tfoot", "tr") {
			break
		}
	}
	var sb strings.Builder
	if isTag(n, "ol", "ul", "table", "pre", "h1", "h2", "h3", "h4", "h5", "h6") || !c.caretBlock(n) {
		c.serialize(&sb, top, nil)
	} else {
		c.serializeChildren(&sb, top)
	}
	return sb.String()
}

// copiedElement returns an element as it is copied: with absolute URLs,
// without scripts, and bold or italic if a style sheet makes it so.
func (c *Context) copiedElement(n *html.Node) *html.Node {
	out := &html.Node{Type: html.ElementNode, Data: n.Data, DataAtom: n.DataAtom, Namespace: n.Namespace}
	for _, a := range n.Attr {
		if k := strings.ToLower(a.Key); strings.HasPrefix(k, "on") {
			continue
		} else if k == "href" || k == "src" {
			a.Val = c.resolveAttrURL(n, a.Key)
		}
		out.Attr = append(out.Attr, a)
	}
	if n.Namespace != "" || n.Parent == nil || n.Parent.Type != html.ElementNode ||
		isTag(n, "b", "strong", "i", "em", "h1", "h2", "h3", "h4", "h5", "h6", "th", "cite", "dfn", "var", "address") {
		return out
	}
	style, had := attr(n, "style"), len(out.Attr)
	for _, prop := range []string{"font-weight", "font-style"} {
		if v := c.cssProp(n, prop); styleValue(n, prop) == "" && v != c.cssProp(n.Parent, prop) {
			if style = strings.TrimSpace(style); style != "" && !strings.HasSuffix(style, ";") {
				style += ";"
			}
			style = strings.TrimSpace(style + " " + prop + ": " + v + ";")
		}
	}
	if style != attr(n, "style") {
		out.Attr = slices.DeleteFunc(out.Attr[:had:had], func(a html.Attribute) bool { return a.Key == "style" })
		out.Attr = append(out.Attr, html.Attribute{Key: "style", Val: style})
	}
	return out
}

// deleteCut deletes what was cut from a field or editing host; quiet is
// for document.execCommand.
func (c *Context) deleteCut(t *html.Node, quiet bool) {
	if !isTextLike(t) {
		c.deletePage(t, byChar, true, editEvent{typ: "deleteByCut", quiet: quiet, at: c.clipboardTarget(t)})
		return
	}
	if isDateInput(t) {
		return
	}
	ev := editEvent{typ: "deleteByCut", quiet: quiet}
	if !c.beforeInput(t, ev) || c.keyTarget() != t || !c.selReadWrite(t) {
		return
	}
	if start, end := c.textSelection(t); start != end {
		c.editField(t, start, end, "", editAlone, ev)
	}
}

// Paste offers the formats supplied by the window to the focused document.
// The data stays local to this action. Other tabs cannot read it through
// navigator.clipboard.
func (c *Context) Paste(item ClipboardItem) {
	if c.popupInput(func(pc *Context) { pc.Paste(item) }) {
		return
	}
	c = c.focusedContext()
	t := c.keyTarget()
	if t == nil || len(item) == 0 {
		return
	}
	if item = c.mayPaste(item); item == nil {
		return
	}
	entries := c.clipboardEntries(item)
	if !c.fireClipboard(c.clipboardTarget(t), "paste", entries).Truthy() || c.keyTarget() != t || isDateInput(t) {
		return
	}
	c.pasteEdit(t, normalizeNewlines(string(item["text/plain"])), item, entries)
}
