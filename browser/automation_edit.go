package browser

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Native DOM edits for automation front-ends: CDP's DOM.setAttributeValue,
// DOM.removeNode, DOM.setOuterHTML, DOM.setFileInputFiles... and WebDriver's
// file selection. Like Chrome's, they run none of the page's script: no
// method, getter or constructor a page may have replaced is called, and
// the page sees only what the edit causes (mutation records, custom
// element reactions, and the trusted events Chrome fires). Call them on
// the page loop.

// edit runs fn as a [CEReactions] scope and returns what it throws.
func (c *Context) edit(fn func()) (err error) {
	defer catchThrow(&err)
	c.ceScope(fn)
	return nil
}

var errNotElement = errors.New("Node is not an Element")

// SetAttribute sets an attribute of the element n, as setAttribute.
func (c *Context) SetAttribute(n *html.Node, name, value string) error {
	if n == nil || n.Type != html.ElementNode {
		return errNotElement
	}
	return c.edit(func() {
		c.validateAttrName(name)
		c.setAttribute(n, c.attrName(n, name), value)
	})
}

// RemoveAttribute removes an attribute of the element n.
func (c *Context) RemoveAttribute(n *html.Node, name string) error {
	if n == nil || n.Type != html.ElementNode {
		return errNotElement
	}
	return c.edit(func() { c.removeAttribute(n, c.attrName(n, name)) })
}

// SetAttributesAsText sets the attributes written in text ("a=1 b='2'")
// on the element n, replacing its attribute name if given.
func (c *Context) SetAttributesAsText(n *html.Node, text, name string) error {
	if n == nil || n.Type != html.ElementNode {
		return errNotElement
	}
	var attrs []html.Attribute
	if nodes := c.parseFragment("<div "+text+"></div>", newElement("body", "")); len(nodes) > 0 && nodes[0].Type == html.ElementNode {
		attrs = nodes[0].Attr
	}
	return c.edit(func() {
		if name != "" {
			c.removeAttribute(n, c.attrName(n, name))
		}
		for _, a := range attrs {
			if a.Namespace == "" {
				c.setAttribute(n, c.attrName(n, a.Key), a.Val)
			}
		}
	})
}

// SetNodeValue sets the text of the text node n.
func (c *Context) SetNodeValue(n *html.Node, value string) error {
	if n == nil || n.Type != html.TextNode {
		return errors.New("Can only set value of text nodes")
	}
	return c.edit(func() { c.setData(n, value) })
}

// RemoveNode removes n from its parent.
func (c *Context) RemoveNode(n *html.Node) error {
	if n == nil || n.Parent == nil {
		return errors.New("Cannot remove detached node")
	}
	return c.edit(func() { c.removeNode(n) })
}

// SetDocumentContent replaces the document's content with markup, as
// document.open(), write(markup) and close() (CDP Page.setDocumentContent).
func (c *Context) SetDocumentContent(markup string) error {
	return c.edit(func() {
		c.documentOpen(c.doc)
		c.documentWrite(c.doc, markup)
		c.documentClose(c.doc)
	})
}

// SetOuterHTML replaces the element n with the nodes markup parses to, as
// the outerHTML setter.
func (c *Context) SetOuterHTML(n *html.Node, markup string) error {
	if n == nil || n.Type != html.ElementNode {
		return errNotElement
	}
	return c.edit(func() {
		if err := c.setOuterHTML(n, markup); err != nil {
			throwErr(err)
		}
	})
}

// setOuterHTML implements the outerHTML setter of the element n.
func (c *Context) setOuterHTML(n *html.Node, markup string) error {
	parent := n.Parent
	if parent == nil {
		return nil
	}
	if c.isDocument(parent) {
		return js.DOMException("NoModificationAllowedError", "Failed to set the 'outerHTML' property on 'Element': This element's parent is of type '#document'.")
	}
	ctxNode := parent
	if c.isFragment(parent) {
		ctxNode = newElement("body", "")
	}
	nodes := c.parseFragment(markup, ctxNode)
	f := c.newFragment()
	for _, x := range nodes {
		f.AppendChild(x)
	}
	next := n.NextSibling
	c.removeNode(n)
	c.insertBefore(parent, f, next)
	return nil
}

// InputFile is a file a file input selects.
type InputFile struct {
	Name, Type   string
	Data         []byte
	LastModified time.Time
	// RelativePath is the slash-separated path including the selected
	// folder's name, or empty for an individually selected file.
	RelativePath string
}

// SetInputFiles selects files in the file input n (after those it has when
// add is set) and fires the trusted input and change events a user's
// selection fires. No files clears the selection.
func (c *Context) SetInputFiles(n *html.Node, files []InputFile, add bool) error {
	if n == nil || n.Type != html.ElementNode || !isTag(n, "input") || !strings.EqualFold(attr(n, "type"), "file") {
		return errors.New("Node is not a file input element")
	}
	mkFile, ok1 := assertFunction(jsGet(c.native(), "makeFile"))
	mkList, ok2 := assertFunction(jsGet(c.native(), "makeFileList"))
	if !ok1 || !ok2 {
		return errors.New("file inputs are not supported")
	}
	files, err := c.mayUpload(files) // hooks.go
	if err != nil {
		return err
	}
	vm := c.realm()
	var list []js.Value
	if add {
		if old, ok := c.hstate().files.lookup(n); ok {
			if o, ok := asObj(old.list); ok {
				for i := 0; ; i++ {
					f, ok := o.OwnData(itoa(i))
					if !ok {
						break
					}
					list = append(list, f)
				}
			}
		}
	}
	for _, f := range files {
		lm := f.LastModified
		if lm.IsZero() {
			lm = time.Now()
		}
		v, err := mkFile(js.Undefined, vm.NewUint8Array(f.Data).Value(), js.Str(f.Name), js.Str(f.Type), js.Number(float64(lm.UnixMilli())), js.Str(f.RelativePath))
		if err != nil {
			return err
		}
		list = append(list, v)
	}
	fl, err := mkList(js.Undefined, vm.NewArray(list...).Value())
	if err != nil {
		return err
	}
	c.setFileList(n, fl)
	c.fireInputChange(n)
	return nil
}

// ReadInputFile reads the file at path for a file input: its base name,
// its type by extension and its modification time.
func ReadInputFile(path string) (InputFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return InputFile{}, err
	}
	f := InputFile{Name: filepath.Base(path), Type: inputFileType(path), Data: data}
	if st, err := os.Stat(path); err == nil {
		f.LastModified = st.ModTime()
	}
	return f, nil
}

func inputFileType(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".txt":
		return "text/plain"
	case ".html", ".htm":
		return "text/html"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".csv":
		return "text/csv"
	case ".xml":
		return "text/xml"
	case ".docx", ".xlsx", ".pptx", ".doc", ".xls", ".ppt":
		return officeExtensions[strings.ToLower(filepath.Ext(p))]
	case ".zip":
		return "application/zip"
	case ".mp4":
		return "video/mp4"
	case ".mp3":
		return "audio/mpeg"
	}
	return ""
}

// Native input for automation front-ends that act like a user without
// keystrokes (scout's agent): the events are the trusted ones a user's
// pick or wheel causes, and no page script is called to make them.

// CommitValue sets the value of the form control n as a user's pick from
// its picker does (a date, a color, a range...) and fires the trusted input
// and change events.
func (c *Context) CommitValue(n *html.Node, v string) error {
	if n == nil || n.Type != html.ElementNode {
		return errNotElement
	}
	return c.edit(func() {
		c.setControlValue(n, v)
		c.userValidity.set(n, true)
		c.fireInputChange(n)
	})
}

// PickOption selects the option o of its select element as a user's pick
// from the list does: o becomes the selected option (one of several in a
// multiple select), and if that changed the select gets trusted input and
// change events.
func (c *Context) PickOption(o *html.Node) error {
	if o == nil || !isTag(o, "option") {
		return errors.New("Node is not an option")
	}
	return c.edit(func() {
		sel := c.selectOf(o)
		if sel == nil {
			return
		}
		before := c.selectedSet(sel)
		c.setOptionSelected(o, true)
		if c.selectedSet(sel) != before {
			c.userValidity.set(sel, true)
			c.fireInputChange(sel)
		}
	})
}

// selectedSet is a key of which options of sel are selected.
func (c *Context) selectedSet(sel *html.Node) string {
	var sb strings.Builder
	for _, o := range c.selectOptions(sel) {
		if c.optionSelected(o) {
			sb.WriteByte('1')
		} else {
			sb.WriteByte('0')
		}
	}
	return sb.String()
}

// fireInputChange fires the trusted input (bubbling, composed) and change
// (bubbling) events of a committed value at n.
func (c *Context) fireInputChange(n *html.Node) {
	target := c.wrap(n).Object()
	in := c.newEventObject("Event", "input", true, false)
	c.events.Get(in).composed = true
	c.dispatch(target, in)
	if !c.disposed {
		c.dispatch(target, c.newEventObject("Event", "change", true, false))
	}
}

// ClearEditable empties the editing host n as a user's select-all and
// delete does: trusted beforeinput and input events of type
// deleteContentBackward around the removal.
func (c *Context) ClearEditable(n *html.Node) error {
	if n == nil || n.Type != html.ElementNode {
		return errNotElement
	}
	return c.edit(func() {
		if n.FirstChild == nil || !c.isEditable(n) {
			return
		}
		if !c.fireInputEvent(n, "beforeinput", "deleteContentBackward", "") {
			return
		}
		c.replaceChildren(n, nil)
		c.fireInputEvent(n, "input", "deleteContentBackward", "")
	})
}

// Wheel turns the mouse wheel over the element n (the viewport's center
// if n is nil) by dx, dy px: a trusted wheel event at n, then, unless it
// is canceled, the scroll of the nearest container that can scroll that
// way, else of the viewport.
func (c *Context) Wheel(n *html.Node, dx, dy float64) {
	vw, vh := c.viewport()
	x, y := vw/2, vh/2
	if n == nil {
		n = c.hitTest(x, y)
	} else if b := c.box(n); b.w > 0 || b.h > 0 {
		x, y = b.x+b.w/2, b.y+b.h/2
	}
	if n == nil {
		n = documentElement(c.doc)
	}
	if n == nil {
		return
	}
	c.mouseWheel(n, MouseInit{X: x, Y: y, DeltaX: dx, DeltaY: dy})
}

// ViewportSize returns the size of c's viewport in CSS px.
func (c *Context) ViewportSize() (w, h float64) { return c.viewport() }
