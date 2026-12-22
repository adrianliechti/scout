package browser

// Table APIs: HTMLTableElement, HTMLTableSectionElement,
// HTMLTableRowElement and HTMLTableCellElement.

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// tableRows returns a table's rows collection: thead rows, then rows that
// are children of the table or of a tbody, then tfoot rows.
func tableRows(t *html.Node) []*html.Node {
	var head, body, foot []*html.Node
	for ch := t.FirstChild; ch != nil; ch = ch.NextSibling {
		switch {
		case isTag(ch, "thead"):
			head = append(head, elementChildrenTag(ch, "tr")...)
		case isTag(ch, "tfoot"):
			foot = append(foot, elementChildrenTag(ch, "tr")...)
		case isTag(ch, "tbody"):
			body = append(body, elementChildrenTag(ch, "tr")...)
		case isTag(ch, "tr"):
			body = append(body, ch)
		}
	}
	return append(append(head, body...), foot...)
}

func rowCells(r *html.Node) []*html.Node {
	return findAllChildren(r, func(n *html.Node) bool { return isTag(n, "td", "th") })
}

func indexOfNode(list []*html.Node, n *html.Node) int {
	for i, x := range list {
		if x == n {
			return i
		}
	}
	return -1
}

// sameObject returns the object cached for n under key, creating it once
// ([SameObject] attributes).
func (c *Context) sameObject(n *html.Node, key string, create func() js.Value) js.Value {
	hs := c.hstate()
	m := hs.sameObj.get(n)
	if m == nil {
		m = map[string]js.Value{}
		hs.sameObj.set(n, m)
	}
	if v, ok := m[key]; ok {
		return v
	}
	v := create()
	m[key] = v
	return v
}

// optIndex converts an optional long index argument (default -1).
func optIndex(v js.Value) int64 {
	if v.IsUndefined() {
		return -1
	}
	return int64(toInt32(v))
}

func (c *Context) installHTMLTables(sub func(string) *class) {
	table := sub("HTMLTableElement")
	section := sub("HTMLTableSectionElement")
	tr := sub("HTMLTableRowElement")
	td := sub("HTMLTableCellElement")
	indexError := func(what string) {
		c.throwDOM("IndexSizeError", "The index provided is outside the range of "+what+".")
	}
	elementArg := func(v js.Value, iface string) *html.Node {
		if v.IsNull() || v.IsUndefined() {
			return nil
		}
		n := c.nodeArg(v)
		if n == nil || n.Type != html.ElementNode || c.classFor(n) != c.classes()[iface] {
			c.throwType("The provided value is not of type '" + iface + "'.")
		}
		return n
	}

	table.accessor("caption", func(this js.Value) (js.Value, error) {
		return c.wrap(childTag(c.thisElement(this), "caption")), nil
	}, func(this js.Value, v js.Value) error {
		t := c.thisElement(this)
		n := elementArg(v, "HTMLTableCaptionElement")
		if old := childTag(t, "caption"); old != nil {
			c.removeNode(old)
		}
		if n != nil {
			c.insertBefore(t, n, t.FirstChild)
		}
		return nil
	})
	table.method("createCaption", func(call *js.Call) (js.Value, error) {
		t := c.thisElement(call.This())
		if ex := childTag(t, "caption"); ex != nil {
			return c.wrap(ex), nil
		}
		n := newElement("caption", "")
		c.insertBefore(t, n, t.FirstChild)
		return c.wrap(n), nil
	})
	table.method("deleteCaption", func(call *js.Call) (js.Value, error) {
		if ex := childTag(c.thisElement(call.This()), "caption"); ex != nil {
			c.removeNode(ex)
		}
		return js.Undefined, nil
	})
	// A thead goes before the first child element that is neither a
	// caption nor a colgroup.
	insertHead := func(t, n *html.Node) {
		var ref *html.Node
		for ch := t.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode && !isTag(ch, "caption", "colgroup") {
				ref = ch
				break
			}
		}
		c.insertBefore(t, n, ref)
	}
	for _, sec := range []string{"thead", "tfoot"} {
		sec := sec
		prop, create, del := "tHead", "createTHead", "deleteTHead"
		if sec == "tfoot" {
			prop, create, del = "tFoot", "createTFoot", "deleteTFoot"
		}
		table.accessor(prop, func(this js.Value) (js.Value, error) {
			return c.wrap(childTag(c.thisElement(this), sec)), nil
		}, func(this js.Value, v js.Value) error {
			t := c.thisElement(this)
			n := elementArg(v, "HTMLTableSectionElement")
			if n != nil && !isTag(n, sec) {
				return js.DOMException("HierarchyRequestError", "Failed to set the '"+prop+"' property on 'HTMLTableElement': Not a <"+sec+"> element.")
			}
			if old := childTag(t, sec); old != nil {
				c.removeNode(old)
			}
			if n == nil {
				return nil
			}
			if sec == "thead" {
				insertHead(t, n)
			} else {
				c.appendChild(t, n)
			}
			return nil
		})
		table.method(create, func(call *js.Call) (js.Value, error) {
			t := c.thisElement(call.This())
			if ex := childTag(t, sec); ex != nil {
				return c.wrap(ex), nil
			}
			n := newElement(sec, "")
			if sec == "thead" {
				insertHead(t, n)
			} else {
				c.appendChild(t, n)
			}
			return c.wrap(n), nil
		})
		table.method(del, func(call *js.Call) (js.Value, error) {
			if ex := childTag(c.thisElement(call.This()), sec); ex != nil {
				c.removeNode(ex)
			}
			return js.Undefined, nil
		})
	}
	table.getter("tBodies", func(this js.Value) (js.Value, error) {
		t := c.thisElement(this)
		return c.sameObject(t, "tBodies", func() js.Value {
			return c.treeCollection(func() []*html.Node { return elementChildrenTag(t, "tbody") })
		}), nil
	})
	table.method("createTBody", func(call *js.Call) (js.Value, error) {
		t := c.thisElement(call.This())
		n := newElement("tbody", "")
		var ref *html.Node
		if bodies := elementChildrenTag(t, "tbody"); len(bodies) > 0 {
			ref = bodies[len(bodies)-1].NextSibling
		}
		c.insertBefore(t, n, ref)
		return c.wrap(n), nil
	})
	table.getter("rows", func(this js.Value) (js.Value, error) {
		t := c.thisElement(this)
		return c.sameObject(t, "rows", func() js.Value {
			return c.treeCollection(func() []*html.Node { return tableRows(t) })
		}), nil
	})
	table.method("insertRow", func(call *js.Call) (js.Value, error) {
		t := c.thisElement(call.This())
		idx := optIndex(call.Arg(0))
		rows := tableRows(t)
		if idx < -1 || idx > int64(len(rows)) {
			indexError("rows")
		}
		row := newElement("tr", "")
		switch {
		case len(rows) == 0:
			if bodies := elementChildrenTag(t, "tbody"); len(bodies) > 0 {
				c.appendChild(bodies[len(bodies)-1], row)
			} else {
				tb := newElement("tbody", "")
				tb.AppendChild(row)
				c.appendChild(t, tb)
			}
		case idx == -1 || idx == int64(len(rows)):
			c.appendChild(rows[len(rows)-1].Parent, row)
		default:
			c.insertBefore(rows[idx].Parent, row, rows[idx])
		}
		return c.wrap(row), nil
	})
	deleteFrom := func(list []*html.Node, idx int64, what string) {
		if idx == -1 {
			if len(list) > 0 {
				c.removeNode(list[len(list)-1])
			}
			return
		}
		if idx < -1 || idx >= int64(len(list)) {
			indexError(what)
		}
		c.removeNode(list[idx])
	}
	table.method("deleteRow", func(call *js.Call) (js.Value, error) {
		deleteFrom(tableRows(c.thisElement(call.This())), int64(toInt32(call.Arg(0))), "rows")
		return js.Undefined, nil
	})

	insertInto := func(parent *html.Node, list []*html.Node, idx int64, tag, what string) js.Value {
		if idx < -1 || idx > int64(len(list)) {
			indexError(what)
		}
		n := newElement(tag, "")
		if idx == -1 || idx == int64(len(list)) {
			c.appendChild(parent, n)
		} else {
			c.insertBefore(parent, n, list[idx])
		}
		return c.wrap(n)
	}
	section.getter("rows", func(this js.Value) (js.Value, error) {
		s := c.thisElement(this)
		return c.sameObject(s, "rows", func() js.Value {
			return c.treeCollection(func() []*html.Node { return elementChildrenTag(s, "tr") })
		}), nil
	})
	section.method("insertRow", func(call *js.Call) (js.Value, error) {
		s := c.thisElement(call.This())
		return insertInto(s, elementChildrenTag(s, "tr"), optIndex(call.Arg(0)), "tr", "rows"), nil
	})
	section.method("deleteRow", func(call *js.Call) (js.Value, error) {
		s := c.thisElement(call.This())
		deleteFrom(elementChildrenTag(s, "tr"), int64(toInt32(call.Arg(0))), "rows")
		return js.Undefined, nil
	})

	tr.getter("cells", func(this js.Value) (js.Value, error) {
		r := c.thisElement(this)
		return c.sameObject(r, "cells", func() js.Value {
			return c.treeCollection(func() []*html.Node { return rowCells(r) })
		}), nil
	})
	tr.getter("rowIndex", func(this js.Value) (js.Value, error) {
		r := c.thisElement(this)
		t := r.Parent
		if isTag(t, "thead", "tbody", "tfoot") {
			t = t.Parent
		}
		if !isTag(t, "table") {
			return js.Int(-1), nil
		}
		return js.Int(int64(indexOfNode(tableRows(t), r))), nil
	})
	tr.getter("sectionRowIndex", func(this js.Value) (js.Value, error) {
		r := c.thisElement(this)
		switch p := r.Parent; {
		case isTag(p, "table"):
			return js.Int(int64(indexOfNode(tableRows(p), r))), nil
		case isTag(p, "thead", "tbody", "tfoot"):
			return js.Int(int64(indexOfNode(elementChildrenTag(p, "tr"), r))), nil
		}
		return js.Int(-1), nil
	})
	tr.method("insertCell", func(call *js.Call) (js.Value, error) {
		r := c.thisElement(call.This())
		return insertInto(r, rowCells(r), optIndex(call.Arg(0)), "td", "cells"), nil
	})
	tr.method("deleteCell", func(call *js.Call) (js.Value, error) {
		r := c.thisElement(call.This())
		deleteFrom(rowCells(r), int64(toInt32(call.Arg(0))), "cells")
		return js.Undefined, nil
	})
	td.getter("cellIndex", func(this js.Value) (js.Value, error) {
		cell := c.thisElement(this)
		if !isTag(cell.Parent, "tr") {
			return js.Int(-1), nil
		}
		return js.Int(int64(indexOfNode(rowCells(cell.Parent), cell))), nil
	})
}
