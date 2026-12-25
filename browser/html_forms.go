package browser

// Form collections: HTMLFormControlsCollection and RadioNodeList, the
// form element's named and indexed properties, and HTMLOptionsCollection's
// setters.

import (
	"strconv"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// formNamedItems returns the listed elements of a form's collection whose
// id or name is key.
func formNamedItems(items []*html.Node, key string) []*html.Node {
	var out []*html.Node
	for _, n := range items {
		if n.Type == html.ElementNode && (attr(n, "id") == key || attr(n, "name") == key) {
			out = append(out, n)
		}
	}
	return out
}

// formControlsDyn backs an HTMLFormControlsCollection: names with several
// matches give a RadioNodeList.
type formControlsDyn struct {
	*listObject
	form *html.Node
}

func (d *formControlsDyn) Get(key string) js.Value {
	if key == "length" {
		return d.listObject.Get(key)
	}
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return d.listObject.Get(key) // an array index ("03" is a name)
	}
	return d.named(key)
}

func (d *formControlsDyn) named(key string) js.Value {
	if key == "" {
		return js.Undefined
	}
	m := formNamedItems(d.items(), key)
	switch len(m) {
	case 0:
		return js.Undefined
	case 1:
		return d.c.wrap(m[0])
	}
	return d.c.radioNodeList(d.listObject, key)
}

func (d *formControlsDyn) Has(key string) bool { return !d.Get(key).IsUndefined() }

// radioNodeList is a live list of the items of l named key.
func (c *Context) radioNodeList(l *listObject, key string) js.Value {
	return c.newList("RadioNodeList", true, false, func() []*html.Node { return formNamedItems(l.items(), key) })
}

func (c *Context) newFormControls(form *html.Node, compute func() []*html.Node) js.Value {
	l := &listObject{c: c, compute: compute, live: true, named: true}
	d := &formControlsDyn{listObject: l, form: form}
	return c.newDynamic(dynKindList, d, c.classes()["HTMLFormControlsCollection"].proto).Value()
}

// formNamed is inserted in a form wrapper's prototype chain: it exposes
// the form's controls by index and by name ([LegacyOverrideBuiltIns]).
type formNamed struct {
	c    *Context
	form *html.Node
	list *listObject
}

func (f *formNamed) items() []*html.Node {
	if f.list == nil {
		form := f.form
		f.list = &listObject{c: f.c, live: true, version: -1, compute: func() []*html.Node { return f.c.listedElements(form) }}
	}
	return f.list.items()
}

func (f *formNamed) Get(key string) js.Value {
	if key == "" {
		return js.Undefined
	}
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		if items := f.items(); i >= 0 && i < len(items) {
			return f.c.wrap(items[i])
		}
		return js.Undefined
	}
	m := formNamedItems(f.items(), key)
	switch len(m) {
	case 0:
		// then the images whose form owner it is (by id or name)
		if img := f.c.formImage(f.form, key); img != nil {
			return f.c.wrap(img)
		}
		return js.Undefined
	case 1:
		return f.c.wrap(m[0])
	}
	f.items()
	return f.c.radioNodeList(f.list, key)
}

func (f *formNamed) Set(string, js.Value) bool { return false }
func (f *formNamed) Has(key string) bool       { return !f.Get(key).IsUndefined() }
func (f *formNamed) Delete(string) bool        { return false }
func (f *formNamed) Keys() []string            { return nil }

// selectIndexed gives a select its indexed properties (its options).
type selectIndexed struct {
	c   *Context
	sel *html.Node
}

func (s *selectIndexed) Get(key string) js.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key && i >= 0 {
		if o := selectOptionAt(s.sel, i); o != nil {
			return s.c.wrap(o)
		}
	}
	return js.Undefined
}

func (s *selectIndexed) Set(string, js.Value) bool { return false }
func (s *selectIndexed) Has(key string) bool       { return !s.Get(key).IsUndefined() }
func (s *selectIndexed) Delete(string) bool        { return false }
func (s *selectIndexed) Keys() []string            { return nil }

// formWrapped sets up a new form wrapper's named and indexed properties,
// or a select wrapper's indexed ones.
func (c *Context) formWrapped(o *js.Object) {
	n := c.nodeOfObj(o)
	var d *js.Object
	if n.Data == "select" {
		d = c.newDynamic(dynKindForm, &selectIndexed{c: c, sel: n}, protoOf(o))
	} else {
		d = c.newDynamic(dynKindForm, &formNamed{c: c, form: n}, protoOf(o))
	}
	_ = o.SetPrototype(d)
}

// optionsDyn backs a select's HTMLOptionsCollection, adding the indexed
// setter and the length setter.
type optionsDyn struct {
	*listObject
	sel *html.Node
}

func (d *optionsDyn) Set(key string, val js.Value) bool {
	c := d.c
	if key == "length" {
		c.setOptionsLength(d.sel, val)
		return true
	}
	i, err := strconv.Atoi(key)
	if err != nil || i < 0 || strconv.Itoa(i) != key {
		return false
	}
	if val.IsNull() || val.IsUndefined() {
		if old := selectOptionAt(d.sel, i); old != nil {
			c.removeNode(old)
		}
		return true
	}
	el := c.nodeArg(val)
	if el == nil || !isTag(el, "option") {
		c.throwType("Failed to set an indexed property on 'HTMLOptionsCollection': parameter 2 is not of type 'HTMLOptionElement'.")
	}
	count := 0
	for j, old := range selectOptionNodes(d.sel) {
		if i == j {
			if old != el {
				c.insertBefore(old.Parent, el, old)
				c.removeNode(old)
			}
			return true
		}
		count++
	}
	// Indexed assignment can create all the intervening options.
	// Apply the same growth limit as the length setter before padding.
	if i >= maxSelectLength {
		return true
	}
	if pad := i - count; pad > 0 {
		frag := c.newFragment()
		for k := 0; k < pad; k++ {
			frag.AppendChild(newElement("option", ""))
		}
		c.appendChild(d.sel, frag)
	}
	c.appendChild(d.sel, el)
	return true
}

func (c *Context) newOptionsCollection(sel *html.Node) js.Value {
	l := &listObject{c: c, compute: func() []*html.Node { return c.selectOptions(sel) }, live: true, named: true, tree: true}
	return c.newDynamic(dynKindOptions, &optionsDyn{listObject: l, sel: sel}, c.classes()["HTMLOptionsCollection"].proto).Value()
}

const maxSelectLength = 100000

// setOptionsLength implements the length setter of select and its options.
func (c *Context) setOptionsLength(sel *html.Node, v js.Value) {
	want := toUint32(v)
	if want > maxSelectLength {
		return
	}
	// Snapshot only the suffix to be removed. Growing a list needs
	// just the count and no temporary slice.
	var remove []*html.Node
	count := 0
	for i, o := range selectOptionNodes(sel) {
		if i >= int(want) {
			remove = append(remove, o)
		}
		count++
	}
	for _, o := range remove {
		c.removeNode(o)
	}
	for k := count; k < int(want); k++ {
		c.appendChild(sel, newElement("option", ""))
	}
}

// addOption implements select.add() and HTMLOptionsCollection.add().
func (c *Context) addOption(sel *html.Node, call *js.Call) {
	el := c.nodeArg(call.Arg(0))
	if el == nil || !isTag(el, "option", "optgroup") {
		c.throwType("Failed to execute 'add' on 'HTMLSelectElement': The provided value is not of type '(HTMLOptGroupElement or HTMLOptionElement)'.")
	}
	if containsNode(el, sel) {
		c.throwDOM("HierarchyRequestError", "The new child element contains the parent.")
	}
	before := call.Arg(1)
	var ref *html.Node
	if b := c.nodeArg(before); b != nil {
		if b == sel || !containsNode(sel, b) {
			c.throwDOM("NotFoundError", "The node before which the new node is to be inserted is not a child of this node.")
		}
		if b == el {
			return
		}
		ref = b
	} else if !isNullish(before) {
		ref = selectOptionAt(sel, int(toInt32(before)))
	}
	parent := sel
	if ref != nil {
		parent = ref.Parent
	}
	c.insertBefore(parent, el, ref)
}

// removeOptionAt removes the option at index (a WebIDL long).
func (c *Context) removeOptionAt(sel *html.Node, index js.Value) {
	if o := selectOptionAt(sel, int(toInt32(index))); o != nil {
		c.removeNode(o)
	}
}

func (c *Context) installFormCollections() {
	fcc := c.classes()["HTMLFormControlsCollection"]
	fcc.method("namedItem", func(call *js.Call) (js.Value, error) {
		o, _ := asObj(call.This())
		var d *formControlsDyn
		if o != nil {
			d, _ = o.Host().(*formControlsDyn)
		}
		if d == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		if v := d.named(call.String(0)); !v.IsUndefined() {
			return v, nil
		}
		return js.Null, nil
	})
	rnl := c.classes()["RadioNodeList"]
	rnl.accessor("value", func(this js.Value) (js.Value, error) {
		for _, n := range c.listItems(this) {
			if isTag(n, "input") && inputType(n) == "radio" && c.isChecked(n) {
				return js.Str(c.controlValue(n)), nil
			}
		}
		return js.Str(""), nil
	}, func(this js.Value, v js.Value) error {
		s := toStr(v)
		for _, n := range c.listItems(this) {
			if isTag(n, "input") && inputType(n) == "radio" && c.controlValue(n) == s {
				c.setChecked(n, true)
				return nil
			}
		}
		return nil
	})
}

// formImage returns the first img whose form owner is form (its nearest
// form ancestor, or the form the parser associated it with) with id or
// name key: a form's named property after its listed elements.
func (c *Context) formImage(form *html.Node, key string) *html.Node {
	return findFirst(rootOf(form), func(n *html.Node) bool {
		if !isTag(n, "img") || attr(n, "id") != key && attr(n, "name") != key {
			return false
		}
		return c.formOwner(n) == form
	})
}
