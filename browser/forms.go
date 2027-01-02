package browser

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

var inputTypes = map[string]bool{
	"hidden": true, "text": true, "search": true, "tel": true, "url": true, "email": true, "password": true,
	"date": true, "month": true, "week": true, "time": true, "datetime-local": true, "number": true, "range": true,
	"color": true, "checkbox": true, "radio": true, "file": true, "submit": true, "image": true, "reset": true, "button": true,
}

func inputType(n *html.Node) string {
	// ASCII case-insensitive, untrimmed: "hİdden" is no hidden input
	t := strings.Map(asciiLower, attr(n, "type"))
	if inputTypes[t] {
		return t
	}
	return "text"
}

func isFileInput(n *html.Node) bool { return isTag(n, "input") && inputType(n) == "file" }

func valueMode(t string) string {
	switch t {
	case "hidden", "submit", "image", "reset", "button":
		return "default"
	case "checkbox", "radio":
		return "default/on"
	case "file":
		return "filename"
	}
	return "value"
}

func isTextLike(n *html.Node) bool {
	if isTag(n, "textarea") {
		return true
	}
	if !isTag(n, "input") {
		return false
	}
	switch inputType(n) {
	case "text", "search", "tel", "url", "email", "password", "number", "date", "month", "week", "time", "datetime-local":
		return true
	}
	return false
}

func isCheckable(n *html.Node) bool {
	if !isTag(n, "input") {
		return false
	}
	t := inputType(n)
	return t == "checkbox" || t == "radio"
}

func isFormControl(n *html.Node) bool {
	return isTag(n, "button", "input", "select", "textarea", "optgroup", "option", "fieldset")
}

// isDisabled implements "actually disabled" for form controls.
func (c *Context) isDisabled(n *html.Node) bool {
	if !isFormControl(n) && !c.isFACE(n) {
		return false
	}
	if hasAttr(n, "disabled") {
		return true
	}
	if isTag(n, "option") {
		if p := n.Parent; p != nil && isTag(p, "optgroup") && hasAttr(p, "disabled") {
			return true
		}
		return false
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "fieldset") && hasAttr(p, "disabled") {
			if legend := firstChildTag(p, "legend"); legend != nil && containsNode(legend, n) {
				continue
			}
			return true
		}
	}
	return false
}

// controlValue returns the current value of input, textarea or select.
func (c *Context) controlValue(n *html.Node) string {
	switch {
	case isTag(n, "input"):
		t := inputType(n)
		switch valueMode(t) {
		case "value":
			if v, ok := c.values.lookup(n); ok {
				return v
			}
			return c.sanitize(n, t, attr(n, "value"))
		case "filename":
			if s := c.hstate().files.get(n); s.count != 0 {
				return `C:\fakepath\` + s.first
			}
		case "default":
			return attr(n, "value")
		case "default/on":
			if v, ok := getAttr(n, "value"); ok {
				return v
			}
			return "on"
		}
		return ""
	case isTag(n, "textarea"):
		if v, ok := c.values.lookup(n); ok {
			return v
		}
		return normalizeNewlines(childTextContent(n))
	case isTag(n, "select"):
		if _, o := c.firstSelectedOption(n); o != nil {
			return c.optionValue(o)
		}
		return ""
	case isTag(n, "button", "option", "output", "data", "li", "param"):
		if isTag(n, "option") {
			return c.optionValue(n)
		}
		if isTag(n, "output") {
			return textContent(n)
		}
		return attr(n, "value")
	}
	return ""
}

// fieldText is the text a field shows and its user edits: its value, or
// what was typed, which the value may not have as it is (the start of a
// number, spaces around an address).
func (c *Context) fieldText(n *html.Node) string {
	if v, ok := c.hstate().typed.lookup(n); ok {
		return v
	}
	return c.controlValue(n)
}

// setControlValue sets the value of a form control as a script would.
func (c *Context) setControlValue(n *html.Node, v string) {
	if (len(c.edits.undo) > 0 || len(c.edits.redo) > 0) && isTextLike(n) && c.controlValue(n) != v {
		c.scriptSetField(n)
	}
	switch {
	case isTag(n, "input"):
		t := inputType(n)
		switch valueMode(t) {
		case "value":
			old := c.fieldText(n)
			if v = c.sanitize(n, t, v); v == "" {
				c.dateReset(n)
			}
			c.values.set(n, v)
			c.hstate().typed.del(n)
			c.hstate().cleanValue.del(n)
			if v != old {
				c.caretToEnd(n)
			}
			c.lyStateChanged(n)
		case "default", "default/on":
			c.setAttribute(n, "value", v)
		case "filename":
			if v != "" {
				c.throwDOM("InvalidStateError", "This input element accepts a filename, which may only be programmatically set to the empty string.")
			}
			c.hstate().files.del(n)
			c.lyStateChanged(n)
		}
	case isTag(n, "textarea"):
		old := c.controlValue(n)
		c.values.set(n, normalizeNewlines(v))
		if c.values.get(n) != old {
			c.caretToEnd(n)
		}
		c.lyStateChanged(n)
	case isTag(n, "select"):
		c.syncSelect(n)
		var found *html.Node
		hs := c.hstate()
		for _, o := range selectOptionNodes(n) {
			sel := found == nil && c.optionValue(o) == v
			if sel {
				found = o
				hs.optDirty.set(o, true)
			}
			c.selectedState.set(o, sel)
		}
		if !hasAttr(n, "multiple") {
			hs.selInit.set(n, found)
		}
		c.lyStateChanged(n)
	}
}

// SetValue sets an input's value (automation helper; no events fired).
func (c *Context) SetValue(n *html.Node, v string) { c.setControlValue(n, v) }

// Value returns the current value of a form control.
func (c *Context) Value(n *html.Node) string { return c.controlValue(n) }

func (c *Context) isChecked(n *html.Node) bool {
	if v, ok := c.checkedState.lookup(n); ok {
		return v
	}
	return hasAttr(n, "checked")
}

// Checked reports a checkbox or radio's checkedness.
func (c *Context) Checked(n *html.Node) bool { return c.isChecked(n) }

func (c *Context) setChecked(n *html.Node, v bool) {
	c.checkedState.set(n, v)
	c.lyStateChanged(n)
	if v && inputType(n) == "radio" {
		for _, o := range c.radioGroup(n) {
			if o != n {
				c.checkedState.set(o, false)
			}
		}
	}
}

func (c *Context) radioGroup(n *html.Node) []*html.Node {
	name := attr(n, "name")
	if name == "" {
		return []*html.Node{n}
	}
	form := c.formOwner(n)
	return findAll(rootOf(n), func(o *html.Node) bool {
		return isTag(o, "input") && inputType(o) == "radio" && attr(o, "name") == name && c.formOwner(o) == form
	})
}

func (c *Context) formOwner(n *html.Node) *html.Node {
	if id, ok := getAttr(n, "form"); ok && (isFormControl(n) || isTag(n, "output", "object") || c.isFACE(n)) && c.isConnected(n) {
		if f := findFirst(rootOf(n), func(x *html.Node) bool { return attr(x, "id") == id }); f != nil && isTag(f, "form") {
			return f
		}
		return nil
	}
	if f := c.parserForm.get(n); f != nil && rootOf(f) == rootOf(n) {
		return f
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "form") {
			return p
		}
	}
	return nil
}

// parserAssociate records that the parser associated n with form (its
// form element pointer's form, which need not be n's ancestor).
func (c *Context) parserAssociate(n, form *html.Node) {
	if n == nil || form == nil {
		return
	}
	c.parserForm.set(n, form)
	c.parserControls.set(form, append(c.parserControls.get(form), n))
	c.parserFormStyles()
}

// parserFormStyles drops every computed style when a parser association
// is made or lost: form-state selectors (:default, a form's :invalid)
// follow form owners, which the incremental invalidation finds through
// ancestors and form attributes only. (Such associations are rare: legacy
// markup puts forms in tables.)
func (c *Context) parserFormStyles() {
	if c.css != nil {
		c.css.dropAll = true
	}
}

// parserFormRemoved resets the form owner of parser-associated controls as
// removed leaves its tree: a control that leaves without its form, or
// whose form leaves without it, loses the association for good; a subtree
// with both keeps it (as Chrome resets form owners).
func (c *Context) parserFormRemoved(removed *html.Node) {
	lose := func(n, f *html.Node) {
		if f != nil && containsNode(removed, n) != containsNode(removed, f) {
			c.parserForm.del(n)
			c.parserFormStyles()
		}
	}
	walkElements(removed, func(n *html.Node) {
		lose(n, c.parserForm.get(n))
		for _, x := range c.parserControls.get(n) {
			if c.parserForm.get(x) == n {
				lose(x, n)
			}
		}
	})
}

// selectOptionNodes visits the select's options in tree order. Skip
// nested selects, datalists, rules, options and second-level optgroups.
// Callers that mutate the tree must take a snapshot with selectOptions.
func selectOptionNodes(sel *html.Node) iter.Seq2[int, *html.Node] {
	return func(yield func(int, *html.Node) bool) {
		index := 0
		var walk func(*html.Node, bool) bool
		walk = func(p *html.Node, inGroup bool) bool {
			for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type != html.ElementNode {
					continue
				}
				group := inGroup
				if ch.Namespace == "" {
					switch ch.Data {
					case "option":
						if !yield(index, ch) {
							return false
						}
						index++
						continue
					case "select", "hr", "datalist":
						continue
					case "optgroup":
						if inGroup {
							continue
						}
						group = true
					}
				}
				if ch.FirstChild != nil && !walk(ch, group) {
					return false
				}
			}
			return true
		}
		walk(sel, false)
	}
}

func (c *Context) selectOptions(sel *html.Node) []*html.Node {
	var out []*html.Node
	for _, o := range selectOptionNodes(sel) {
		out = append(out, o)
	}
	return out
}

func selectOptionCount(sel *html.Node) int {
	count := 0
	for range selectOptionNodes(sel) {
		count++
	}
	return count
}

func selectOptionAt(sel *html.Node, index int) *html.Node {
	if index >= 0 {
		for i, o := range selectOptionNodes(sel) {
			if i == index {
				return o
			}
		}
	}
	return nil
}

// optionSelectedRaw is an option's selectedness.
func (c *Context) optionSelectedRaw(o *html.Node) bool {
	if v, ok := c.selectedState.lookup(o); ok {
		return v
	}
	return hasAttr(o, "selected")
}

// selectOf returns the select whose list of options contains o.
func (c *Context) selectOf(o *html.Node) *html.Node {
	if o.Parent == nil {
		return nil
	}
	return c.selectContaining(o.Parent)
}

// selectDisplaySize is the select's display size.
func selectDisplaySize(sel *html.Node) int64 {
	if v, ok := parseHTMLNonNegInt(attr(sel, "size")); ok && v > 0 {
		return v
	}
	if hasAttr(sel, "multiple") {
		return 4
	}
	return 1
}

// syncSelect makes sure sel's options have had their selectedness set
// once (the selectedness setting algorithm runs as options are inserted;
// trees built by fragment parsers get it on first use).
func (c *Context) syncSelect(sel *html.Node) {
	if sel == nil {
		return
	}
	if _, ok := c.hstate().selInit.lookup(sel); !ok {
		c.selectednessSetting(sel)
	}
}

// selectednessSetting is the select's selectedness setting algorithm.
func (c *Context) selectednessSetting(sel *html.Node) {
	hs := c.hstate()
	if hasAttr(sel, "multiple") {
		hs.selInit.set(sel, nil)
		return
	}
	// A single-select keeps only the last selected option. Remember the
	// first enabled option in case the display size requires a default.
	var last, first *html.Node
	for _, o := range selectOptionNodes(sel) {
		if c.optionSelectedRaw(o) {
			if last != nil {
				c.selectedState.set(last, false)
				c.lyStateChanged(last)
			}
			last = o
		} else if last == nil && first == nil && !c.isDisabled(o) {
			first = o
		}
	}
	if last == nil && first != nil && selectDisplaySize(sel) == 1 {
		last = first
		c.selectedState.set(last, true)
		c.lyStateChanged(last)
	}
	hs.selInit.set(sel, last)
}

// optionSelectedAttrChanged runs when an option's selected attribute is
// added or removed.
func (c *Context) optionSelectedAttrChanged(o *html.Node) {
	hs := c.hstate()
	sel := c.selectOf(o)
	c.syncSelect(sel)
	if hs.optDirty.get(o) {
		return
	}
	on := hasAttr(o, "selected")
	c.selectedState.set(o, on)
	if sel == nil {
		return
	}
	if on && !hasAttr(sel, "multiple") {
		for _, x := range selectOptionNodes(sel) {
			if x != o {
				c.selectedState.set(x, false)
			}
		}
	}
	c.selectednessSetting(sel)
}

func (c *Context) firstSelectedOption(sel *html.Node) (int, *html.Node) {
	c.syncSelect(sel)
	for i, o := range selectOptionNodes(sel) {
		if c.optionSelectedRaw(o) {
			return i, o
		}
	}
	return -1, nil
}

func (c *Context) selectedIndex(sel *html.Node) int {
	i, _ := c.firstSelectedOption(sel)
	return i
}

func (c *Context) setSelectedIndex(sel *html.Node, i int) {
	c.syncSelect(sel)
	hs := c.hstate()
	var selected *html.Node
	for j, o := range selectOptionNodes(sel) {
		c.selectedState.set(o, j == i)
		if j == i {
			selected = o
			hs.optDirty.set(o, true)
		}
	}
	if !hasAttr(sel, "multiple") {
		hs.selInit.set(sel, selected)
	}
	c.lyStateChanged(sel)
}

func (c *Context) optionSelected(o *html.Node) bool {
	c.syncSelect(c.selectOf(o))
	return c.optionSelectedRaw(o)
}

// setOptionSelected implements the option's selected setter.
func (c *Context) setOptionSelected(o *html.Node, v bool) {
	sel := c.selectOf(o)
	c.syncSelect(sel)
	old := c.optionSelectedRaw(o)
	c.selectedState.set(o, v)
	c.hstate().optDirty.set(o, true)
	c.lyStateChanged(o)
	if sel == nil {
		return
	}
	if v && !hasAttr(sel, "multiple") {
		for _, x := range selectOptionNodes(sel) {
			if x != o {
				c.selectedState.set(x, false)
			}
		}
	}
	if old != v {
		c.selectednessSetting(sel)
	}
}

func (c *Context) optionValue(o *html.Node) string {
	if v, ok := getAttr(o, "value"); ok {
		return v
	}
	return c.optionText(o)
}

// optionLabel is what an option shows: its label, or its text.
func (c *Context) optionLabel(o *html.Node) string {
	if v := attr(o, "label"); v != "" {
		return v
	}
	return c.optionText(o)
}

func (c *Context) optionText(o *html.Node) string {
	var sb strings.Builder
	walkDescendants(o, func(n *html.Node) bool {
		if isTag(n, "script") || (n.Namespace == "svg" && n.Data == "script") {
			return false
		}
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		return true
	})
	// ASCII whitespace stripped and collapsed (an NBSP stays)
	return strings.Join(strings.FieldsFunc(sb.String(), func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r'
	}), " ")
}

func (c *Context) listedElements(form *html.Node) []*html.Node {
	return findAll(rootOf(form), func(n *html.Node) bool {
		if !isTag(n, "button", "fieldset", "input", "object", "output", "select", "textarea") && !c.isFACE(n) {
			return false
		}
		if isTag(n, "input") && inputType(n) == "image" {
			return false
		}
		return c.formOwner(n) == form
	})
}

// ---------------------------------------------------------------------------
// Constraint validation

type validity struct {
	valueMissing, typeMismatch, patternMismatch, tooLong, tooShort     bool
	rangeUnderflow, rangeOverflow, stepMismatch, badInput, customError bool
}

func (v validity) valid() bool {
	return !(v.valueMissing || v.typeMismatch || v.patternMismatch || v.tooLong || v.tooShort ||
		v.rangeUnderflow || v.rangeOverflow || v.stepMismatch || v.badInput || v.customError)
}

func (c *Context) willValidate(n *html.Node) bool {
	if c.isDisabled(n) {
		return false
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "datalist") {
			return false
		}
	}
	switch {
	case c.isFACE(n):
		return !hasAttr(n, "readonly")
	case isTag(n, "input"):
		switch inputType(n) {
		case "hidden", "reset", "button":
			return false
		}
		return !hasAttr(n, "readonly")
	case isTag(n, "textarea"):
		return !hasAttr(n, "readonly")
	case isTag(n, "select"):
		return true
	case isTag(n, "button"):
		t := strings.ToLower(attr(n, "type"))
		return t == "" || t == "submit"
	}
	return false
}

func (c *Context) validityOf(n *html.Node) validity {
	var v validity
	if c.isFACE(n) {
		if st := c.ce.internals.get(n); st != nil && c.willValidate(n) {
			return st.flags
		}
		return v
	}
	if !isTag(n, "input", "select", "textarea", "button", "output", "fieldset", "object") {
		return v
	}
	if msg := c.customValidity.get(n); msg != "" {
		v.customError = true
	}
	switch {
	case isTag(n, "input"):
		c.inputValidity(n, &v)
	case isTag(n, "textarea"):
		val := c.controlValue(n)
		v.valueMissing = hasAttr(n, "required") && val == "" && !c.isDisabled(n) && !hasAttr(n, "readonly")
		if c.userValidity.get(n) {
			if ml, ok := parseHTMLNonNegInt(attr(n, "maxlength")); ok && int64(utf16Len(val)) > ml {
				v.tooLong = true
			}
			if ml, ok := parseHTMLNonNegInt(attr(n, "minlength")); ok && val != "" && int64(utf16Len(val)) < ml {
				v.tooShort = true
			}
		}
	case isTag(n, "select"):
		if hasAttr(n, "required") {
			i, o := c.firstSelectedOption(n)
			if i < 0 {
				v.valueMissing = true
			} else if i == 0 && c.optionValue(o) == "" && !hasAttr(n, "multiple") && o.Parent == n {
				v.valueMissing = true
			}
		}
	}
	return v
}

func anyRequired(nodes []*html.Node) bool {
	for _, n := range nodes {
		if hasAttr(n, "required") {
			return true
		}
	}
	return false
}

var emailRe = mustRe(`^[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

func (c *Context) jsRegexMatch(pattern, s string) bool {
	re, err := jsConstruct(jsGet(c.realm().Global(), "RegExp"), js.Str(pattern), js.Str("v"))
	if err != nil {
		return true
	}
	test, ok := assertFunction(jsGet(re, "test"))
	if !ok {
		return true
	}
	r, err := test(re.Value(), js.Str(s))
	return err != nil || r.Truthy()
}

func (c *Context) validationMessage(n *html.Node) string {
	if c.isFACE(n) {
		if st := c.ce.internals.get(n); st != nil && c.willValidate(n) {
			return st.message
		}
		return ""
	}
	if !c.willValidate(n) {
		return ""
	}
	v := c.validityOf(n)
	switch {
	case v.customError:
		return c.customValidity.get(n)
	case v.valueMissing:
		if isCheckable(n) && inputType(n) == "checkbox" {
			return "Please check this box if you want to proceed."
		}
		if isTag(n, "select") || inputType(n) == "radio" {
			return "Please select an item in the list."
		}
		return "Please fill out this field."
	case v.typeMismatch:
		if inputType(n) == "email" {
			return "Please enter an email address."
		}
		return "Please enter a URL."
	case v.patternMismatch:
		return "Please match the requested format."
	case v.rangeUnderflow:
		return "Value must be greater than or equal to " + attr(n, "min") + "."
	case v.rangeOverflow:
		return "Value must be less than or equal to " + attr(n, "max") + "."
	case v.tooLong:
		return "Please shorten this text."
	case v.tooShort:
		return "Please lengthen this text."
	case v.stepMismatch:
		return "Please enter a valid value."
	}
	return ""
}

// checkValidity fires invalid on an invalid control and reports validity.
func (c *Context) checkValidity(n *html.Node) bool {
	if !c.willValidate(n) || c.validityOf(n).valid() {
		return true
	}
	c.fire(n, "invalid", false, true)
	return false
}

// validityObject returns n's ValidityState, a live view of its validity.
func (c *Context) validityObject(n *html.Node) js.Value {
	if o := c.validityObjs.get(n); o != nil {
		return o.Value()
	}
	o := c.classes()["ValidityState"].instance()
	c.validityObjs.set(n, o)
	c.validityNodes.Set(o, n)
	return o.Value()
}

func (c *Context) installValidityState() {
	vs := c.defineClass("ValidityState", nil, nil)
	flag := func(name string, get func(v validity) bool) {
		vs.getter(name, func(this js.Value) (js.Value, error) {
			o, _ := asObj(this)
			n := c.validityNodes.Get(o)
			if n == nil {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			return js.Bool(get(c.validityOf(n))), nil
		})
	}
	flag("valueMissing", func(v validity) bool { return v.valueMissing })
	flag("typeMismatch", func(v validity) bool { return v.typeMismatch })
	flag("patternMismatch", func(v validity) bool { return v.patternMismatch })
	flag("tooLong", func(v validity) bool { return v.tooLong })
	flag("tooShort", func(v validity) bool { return v.tooShort })
	flag("rangeUnderflow", func(v validity) bool { return v.rangeUnderflow })
	flag("rangeOverflow", func(v validity) bool { return v.rangeOverflow })
	flag("stepMismatch", func(v validity) bool { return v.stepMismatch })
	flag("badInput", func(v validity) bool { return v.badInput })
	flag("customError", func(v validity) bool { return v.customError })
	flag("valid", func(v validity) bool { return v.valid() })
}

// ---------------------------------------------------------------------------
// Form submission

type formEntry struct {
	name, value string
	file        bool       // an (unselected) file input: an empty File
	obj         *js.Object // a Blob/File value (form-associated custom elements)
	// a submitted File (submissionEntries): its name is value
	fileType     string
	relativePath string // directory uploads use this filename in multipart bodies
	data         []byte
}

func (c *Context) formDataSet(form, submitter *html.Node) []formEntry {
	return c.formEntryList(form, submitter, encUTF8)
}

// formEntryList is the HTML "constructing the entry list" without its
// formdata event (FormData and form submission fire it, fetch.js): charset
// is the encoding a _charset_ hidden input submits.
func (c *Context) formEntryList(form, submitter *html.Node, charset string) []formEntry {
	var out []formEntry
	for _, n := range c.submittableElements(form) {
		if c.isDisabled(n) {
			continue
		}
		for p := n.Parent; p != nil; p = p.Parent {
			if isTag(p, "datalist") {
				goto skip
			}
		}
		if isTag(n, "button") || (isTag(n, "input") && (inputType(n) == "submit" || inputType(n) == "image" || inputType(n) == "reset" || inputType(n) == "button")) {
			if n != submitter {
				continue
			}
		}
		if isCheckable(n) && !c.isChecked(n) {
			continue
		}
		if isTag(n, "object", "fieldset", "output") {
			continue
		}
		if c.isFACE(n) {
			out = append(out, c.faceEntries(n)...)
			continue
		}
		{
			name := attr(n, "name")
			if isTag(n, "input") && inputType(n) == "image" {
				if name != "" {
					name += "."
				}
				out = append(out, formEntry{name: name + "x", value: "0"}, formEntry{name: name + "y", value: "0"})
				continue
			}
			if name == "" {
				continue
			}
			switch {
			case isTag(n, "select"):
				c.syncSelect(n)
				for _, o := range selectOptionNodes(n) {
					if c.optionSelectedRaw(o) && !c.isDisabled(o) {
						out = append(out, formEntry{name: name, value: c.optionValue(o)})
					}
				}
			case isTag(n, "input") && inputType(n) == "file":
				files := c.selectedFiles(n)
				if len(files) == 0 {
					out = append(out, formEntry{name: name, file: true})
				}
				for _, f := range files {
					out = append(out, formEntry{name: name, obj: f})
				}
			case isTag(n, "input") && inputType(n) == "hidden" && strings.EqualFold(name, "_charset_"):
				out = append(out, formEntry{name: name, value: charset})
			case isTag(n, "textarea"):
				// (its newlines are normalized when the list is encoded)
				out = append(out, formEntry{name: name, value: c.controlValue(n)})
			default:
				out = append(out, formEntry{name: name, value: c.controlValue(n)})
			}
			if dn := attr(n, "dirname"); dn != "" && (isTag(n, "textarea") || isTextLike(n)) {
				out = append(out, formEntry{name: dn, value: "ltr"})
			}
		}
	skip:
	}
	return out
}

// selectedFiles returns the File objects a file input has selected.
func (c *Context) selectedFiles(n *html.Node) []*js.Object {
	l, ok := asObj(c.hstate().files.get(n).list)
	if !ok {
		return nil
	}
	var out []*js.Object
	for i := 0; ; i++ {
		f, ok := asObj(jsGet(l, itoa(i)))
		if !ok {
			break
		}
		out = append(out, f)
	}
	return out
}

// FormData returns a form's data set as name/value pairs.
func (c *Context) FormData(form *html.Node) [][2]string {
	var out [][2]string
	for _, e := range c.formDataSet(form, nil) {
		out = append(out, [2]string{e.name, e.value})
	}
	return out
}

// requestSubmit validates the form, fires submit and submits.
func (c *Context) requestSubmit(form, submitter *html.Node) {
	if c.submitting.get(form) {
		return
	}
	noValidate := hasAttr(form, "novalidate") || (submitter != nil && hasAttr(submitter, "formnovalidate"))
	if !noValidate {
		valid := true
		for _, n := range c.listedElements(form) {
			if !c.checkValidity(n) {
				valid = false
			}
		}
		if !valid {
			return
		}
	}
	ev := c.newEventObject("SubmitEvent", "submit", true, true)
	if submitter != nil {
		c.setEventField(ev, "submitter", c.wrap(submitter))
	}
	c.submitting.set(form, true)
	ok := c.dispatch(c.wrap(form).Object(), ev)
	c.submitting.del(form)
	if !ok {
		return
	}
	c.submitForm(form, submitter)
}

func (c *Context) submitForm(form, submitter *html.Node) {
	if !c.isConnected(form) {
		return
	}
	pick := func(formAttr, attrName string) (string, bool) {
		if submitter != nil {
			if v, ok := getAttr(submitter, formAttr); ok {
				return v, true
			}
		}
		return getAttr(form, attrName)
	}
	method, _ := pick("formmethod", "method")
	method = strings.ToLower(method)
	if method != "post" && method != "dialog" {
		method = "get"
	}
	if method == "dialog" {
		for p := form.Parent; p != nil; p = p.Parent {
			if isTag(p, "dialog") {
				var result *string
				if submitter != nil {
					if isTag(submitter, "input") && inputType(submitter) == "image" {
						s := "0,0"
						result = &s
					} else if v, ok := getAttr(submitter, "value"); ok {
						result = &v
					}
				}
				c.closeDialog(p, result, nil)
				break
			}
		}
		return
	}
	if c.sandboxed(sandboxForms) {
		to, _ := pick("formaction", "action")
		c.consoleError("Blocked form submission to '" + to + "' because the form's frame is sandboxed and the 'allow-forms' permission is not set.")
		return
	}
	action, ok := pick("formaction", "action")
	var target *url.URL
	if !ok || strings.TrimSpace(action) == "" {
		u := *c.url
		target = &u
	} else {
		// Use the same URL as form.action. In particular, net/url leaves
		// spaces in a POST action's query, making the request invalid.
		u := c.parseURLW(action)
		if u == nil {
			return
		}
		target = u.toNetURL()
	}
	enctype, _ := pick("formenctype", "enctype")
	enctype = strings.ToLower(enctype)
	charset := c.formEncoding(form)
	entries, ok := c.submissionEntries(form, submitter, charset)
	if !ok || !c.isConnected(form) {
		return // already constructing its entry list, or removed meanwhile
	}

	// The browsing context the form targets (formtarget/target/<base target>).
	navTarget := c.hyperlinkTarget(form, "target")
	if submitter != nil {
		if t, ok := getAttr(submitter, "formtarget"); ok {
			navTarget = t
		}
	}
	if target.Scheme == "javascript" {
		if !c.cspAllows(cspSubject{directive: "form-action", node: form}, target, true) {
			return
		}
		c.formNavigate(form, func() { c.navigateTarget(navTarget, &navRequest{url: target, histIndex: -1}) })
		return
	}
	req := &navRequest{method: http.MethodGet, referrer: c.navigationReferrer(form), histIndex: -1,
		initiator: c, submitter: c, source: form, formEntries: entries} // the navigate event's (navigation.go)
	if submitter != nil {
		req.source = submitter
	}
	relNoOpener(form, navTarget, req) // (frames.go)
	if method == "get" {
		target.RawQuery = formURLEncoded(entries, charset)
		target.ForceQuery = target.RawQuery == ""
		req.url = target
	} else {
		req.method = http.MethodPost
		req.origin = c.origin()
		req.url = target
		switch enctype {
		case "multipart/form-data":
			req.body, req.contentType = formMultipart(entries, charset)
		case "text/plain":
			var sb strings.Builder
			for _, e := range entries {
				sb.WriteString(formCRLF(e.name) + "=" + formCRLF(e.value) + "\r\n")
			}
			req.body = encEncodeNCR(sb.String(), charset)
			req.contentType = "text/plain"
		default:
			req.body = []byte(formURLEncoded(entries, charset))
			req.contentType = "application/x-www-form-urlencoded"
		}
	}
	c.formNavigate(form, func() { c.navigateTarget(navTarget, req) })
}

// reflectAutofill installs a form control's autocomplete: its
// IDL-exposed autofill value on getting, the attribute on setting.
func (c *Context) reflectAutofill(cl *class) {
	cl.accessor("autocomplete", func(this js.Value) (js.Value, error) {
		return js.Str(autofillValue(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "autocomplete", toStr(v))
		return nil
	})
}

// autofillContact are the autofill field names a contact token (home,
// work, ...) may precede.
var autofillContact = map[string]bool{"tel": true, "tel-country-code": true, "tel-national": true,
	"tel-area-code": true, "tel-local": true, "tel-local-prefix": true, "tel-local-suffix": true,
	"tel-extension": true, "email": true, "impp": true}

// autofillNormal are the other autofill field names.
var autofillNormal = func() map[string]bool {
	m := map[string]bool{}
	for _, f := range strings.Fields(`name honorific-prefix given-name additional-name family-name
		honorific-suffix nickname username new-password current-password one-time-code
		organization-title organization street-address address-line1 address-line2 address-line3
		address-level4 address-level3 address-level2 address-level1 country country-name postal-code
		cc-name cc-given-name cc-additional-name cc-family-name cc-number cc-exp cc-exp-month
		cc-exp-year cc-csc cc-type transaction-currency transaction-amount language bday bday-day
		bday-month bday-year sex url photo`) {
		m[f] = true
	}
	return m
}()

// autofillValue is a control's IDL-exposed autofill value (HTML's
// autofill processing model): its autocomplete tokens normalized, or ""
// when they are not a valid autofill detail (the default).
func autofillValue(n *html.Node) string {
	v, ok := getAttr(n, "autocomplete")
	if !ok {
		return ""
	}
	tokens := strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r' })
	i := len(tokens) - 1
	if i < 0 {
		return ""
	}
	credential := false
	if tokens[i] == "webauthn" {
		if i == 0 {
			if isTag(n, "input") && inputType(n) == "hidden" {
				return ""
			}
			return "webauthn" // (alone, as in Chrome)
		}
		credential = true
		i--
	}
	field := tokens[i]
	max := 0
	switch {
	case field == "on" || field == "off":
		max = 1
	case autofillNormal[field]:
		max = 3
	case autofillContact[field]:
		max = 4
	default:
		return ""
	}
	if credential {
		if max == 1 {
			return ""
		}
		max++
	}
	if len(tokens) > max {
		return ""
	}
	anchor := isTag(n, "input") && inputType(n) == "hidden" // wears the autofill anchor mantle
	if field == "on" || field == "off" {
		if anchor {
			return ""
		}
		return field
	}
	out := []string{field}
	if credential {
		out = append(out, "webauthn")
	}
	i--
	if i >= 0 && autofillContact[field] {
		switch tokens[i] {
		case "home", "work", "mobile", "fax", "pager":
			out = append([]string{tokens[i]}, out...)
			i--
		}
	}
	if i >= 0 && (tokens[i] == "shipping" || tokens[i] == "billing") {
		out = append([]string{tokens[i]}, out...)
		i--
	}
	if i >= 0 && strings.HasPrefix(tokens[i], "section-") {
		out = append([]string{tokens[i]}, out...)
		i--
	}
	if i >= 0 {
		return ""
	}
	return strings.Join(out, " ")
}

// submitDeferral holds the last submission a form's submit() made while
// one of its submit buttons was being clicked.
type submitDeferral struct {
	last       func()
	activating bool // the button's activation behavior runs
	superseded bool // and its submission navigated
}

// formNavigate navigates for a form submission, unless one of the form's
// submit buttons is being clicked: as in Chrome, the button's own
// submission then supersedes what its click handlers submit(), and when
// it doesn't navigate (the click or its submit event canceled) the last
// of those does (js_events.go). A later navigation of the target frame
// replaces an earlier one, so submissions to several frames all navigate.
func (c *Context) formNavigate(form *html.Node, navigate func()) {
	if d := c.hstate().submitDefer.get(form); d != nil {
		if !d.activating {
			d.last = navigate
			return
		}
		d.superseded = true
	}
	navigate()
}

// submitButtonForm returns the form a submit button submits, or nil.
func (c *Context) submitButtonForm(n *html.Node) *html.Node {
	switch {
	case isTag(n, "input"):
		if t := inputType(n); t != "submit" && t != "image" {
			return nil
		}
	case isTag(n, "button"):
		if buttonType(n) != "submit" {
			return nil
		}
	default:
		return nil
	}
	return c.formOwner(n)
}

// controlActivates reports whether a button's or input's activation
// behavior handles the click: submits or resets its form, checks it, or
// opens a file chooser or picker. A click on one that doesn't, inside a
// link, follows the link, as in all engines (the HTML standard's issue
// 10032); a popover it toggles still toggles.
func (c *Context) controlActivates(n *html.Node) bool {
	if isTag(n, "button") {
		return buttonType(n) != "button" && c.formOwner(n) != nil
	}
	switch inputType(n) {
	case "checkbox", "radio", "file", "color", "date", "datetime-local", "month", "time", "week":
		return true
	case "submit", "image", "reset":
		return c.formOwner(n) != nil
	}
	return false
}

// enclosingLink returns the hyperlink (<a> or <area> with href) n is in,
// unless a label between them takes the click (as in Chrome).
func enclosingLink(n *html.Node) *html.Node {
	for p := n.Parent; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if isTag(p, "a", "area") && hasAttr(p, "href") {
			return p
		}
		if isTag(p, "label") {
			return nil
		}
	}
	return nil
}

// beginSubmitDeferral starts deferring form's submit() navigations for the
// click of one of its submit buttons; it returns the deferral it replaces.
func (c *Context) beginSubmitDeferral(form *html.Node) *submitDeferral {
	hs := c.hstate()
	prev := hs.submitDefer.get(form)
	hs.submitDefer.set(form, &submitDeferral{})
	return prev
}

// endSubmitDeferral ends the click's deferral and returns it.
func (c *Context) endSubmitDeferral(form *html.Node, prev *submitDeferral) *submitDeferral {
	hs := c.hstate()
	d := hs.submitDefer.get(form)
	if prev != nil {
		hs.submitDefer.set(form, prev)
	} else {
		hs.submitDefer.del(form)
	}
	return d
}

// formEncoding is the HTML "picking an encoding for the form": the first
// encoding accept-charset names, else the document's, as an output
// encoding (UTF-16 and replacement submit UTF-8).
func (c *Context) formEncoding(form *html.Node) string {
	enc := c.charset
	if v, ok := getAttr(form, "accept-charset"); ok {
		enc = encUTF8
		for _, label := range strings.Fields(v) {
			if e := encGetEncoding(label); e != "" {
				enc = e
				break
			}
		}
	}
	switch enc {
	case "", "UTF-16LE", "UTF-16BE", "replacement":
		enc = encUTF8
	}
	return enc
}

// submissionEntries constructs a submitted form's entry list, with its
// formdata event (fetch.js): files carry their names, types and bytes.
// ok is false when the form is already constructing one.
func (c *Context) submissionEntries(form, submitter *html.Node, charset string) ([]formEntry, bool) {
	fn, ok := assertFunction(jsGet(c.native(), "formSubmissionEntries"))
	if !ok {
		return c.formEntryList(form, submitter, charset), true
	}
	sub := js.Undefined
	if submitter != nil {
		sub = c.wrap(submitter)
	}
	v, err := fn(js.Undefined, c.wrap(form), sub, js.Str(charset))
	l, isObj := asObj(v)
	if err != nil || !isObj {
		return nil, false
	}
	var out []formEntry
	n, _ := arrayLen(l)
	for i := range n {
		e, ok := asObj(jsGet(l, itoa(i)))
		if !ok {
			continue
		}
		entry := formEntry{name: toStr(jsGet(e, "0"))}
		if f, ok := asObj(jsGet(e, "1")); ok {
			entry.obj, entry.file = f, true
			entry.value = toStr(jsGet(e, "2"))
			entry.fileType = toStr(jsGet(e, "3"))
			if rel := jsGet(e, "5"); !isNullish(rel) {
				entry.relativePath = toStr(rel)
			}
			if b, ok := asObj(jsGet(e, "4")); ok {
				entry.data, _ = b.Bytes()
			}
		} else {
			entry.value = toStr(jsGet(e, "1"))
		}
		out = append(out, entry)
	}
	return out, true
}

// formCRLF normalizes newlines to CRLF, as the form encodings do.
func formCRLF(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// formURLEncoded is the application/x-www-form-urlencoded serializer of an
// entry list (a file submits its name) in charset.
func formURLEncoded(entries []formEntry, charset string) string {
	keep := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '*' || b == '-' || b == '.' || b == '_'
	}
	enc := func(s string) string {
		s = formCRLF(s)
		var out string
		if charset == encUTF8 || charset == "" {
			out = pctEncodeString(s, func(b byte) bool { return !keep(b) && b != ' ' })
		} else {
			out = encPctEncodeQuery(s, charset, func(b byte) bool { return !keep(b) && b != ' ' })
		}
		return strings.ReplaceAll(out, " ", "+")
	}
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, enc(e.name)+"="+enc(e.value))
	}
	return strings.Join(parts, "&")
}

// formMultipart is the multipart/form-data encoding of an entry list in
// charset, and its Content-Type with the boundary.
func formMultipart(entries []formEntry, charset string) ([]byte, string) {
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	boundary := "----WebKitFormBoundary" + fmt.Sprintf("%x", rnd)
	esc := strings.NewReplacer("\n", "%0A", "\r", "%0D", "\"", "%22")
	var buf bytes.Buffer
	for _, e := range entries {
		buf.WriteString("--" + boundary + "\r\nContent-Disposition: form-data; name=\"")
		buf.Write(encEncodeNCR(esc.Replace(formCRLF(e.name)), charset))
		if e.file {
			buf.WriteString("\"; filename=\"")
			filename := e.value
			if e.relativePath != "" {
				filename = e.relativePath
			}
			buf.Write(encEncodeNCR(esc.Replace(filename), charset))
			typ := e.fileType
			if typ == "" {
				typ = "application/octet-stream"
			}
			buf.WriteString("\"\r\nContent-Type: " + typ + "\r\n\r\n")
			buf.Write(e.data)
		} else {
			buf.WriteString("\"\r\n\r\n")
			buf.Write(encEncodeNCR(formCRLF(e.value), charset))
		}
		buf.WriteString("\r\n")
	}
	buf.WriteString("--" + boundary + "--\r\n")
	return buf.Bytes(), "multipart/form-data; boundary=" + boundary
}

func (c *Context) resetForm(form *html.Node) {
	hs := c.hstate()
	if hs.resetting.get(form) {
		return
	}
	hs.resetting.set(form, true)
	ok := c.fire(form, "reset", true, true)
	hs.resetting.del(form)
	if !ok {
		return
	}
	listed := c.listedElements(form)
	for _, n := range listed {
		c.values.del(n)
		c.hstate().typed.del(n)
		c.dateReset(n)
		hs.cleanValue.del(n)
		hs.files.del(n)
		c.checkedState.del(n)
		c.customValidity.del(n)
		c.userValidity.del(n)
		if isTag(n, "select") {
			for _, o := range selectOptionNodes(n) {
				c.selectedState.del(o)
				c.hstate().optDirty.del(o)
			}
			c.selectednessSetting(n)
		}
		if isTag(n, "output") {
			c.resetOutput(n)
		}
		if c.isFACE(n) {
			c.ceEnqueueCallback(n, "formResetCallback")
		}
	}
	c.lyStateChanged(listed...)
}

// ---------------------------------------------------------------------------
// Bindings

func (c *Context) installFormElements() {
	vm := c.realm()
	c.installValidityState()
	controls := []string{"HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement", "HTMLButtonElement",
		"HTMLFieldSetElement", "HTMLOutputElement", "HTMLObjectElement"}
	for _, name := range controls {
		cl := c.classes()[name]
		cl.getter("form", func(this js.Value) (js.Value, error) { return c.wrap(c.formOwner(c.thisElement(this))), nil })
		cl.getter("validity", func(this js.Value) (js.Value, error) { return c.validityObject(c.thisElement(this)), nil })
		cl.getter("willValidate", func(this js.Value) (js.Value, error) { return js.Bool(c.willValidate(c.thisElement(this))), nil })
		cl.getter("validationMessage", func(this js.Value) (js.Value, error) {
			return js.Str(c.validationMessage(c.thisElement(this))), nil
		})
		cl.method("checkValidity", func(call *js.Call) (js.Value, error) {
			return js.Bool(c.checkValidity(c.thisElement(call.This()))), nil
		})
		cl.method("reportValidity", func(call *js.Call) (js.Value, error) {
			return js.Bool(c.checkValidity(c.thisElement(call.This()))), nil
		})
		cl.method("setCustomValidity", func(call *js.Call) (js.Value, error) {
			c.customValidity.set(c.thisElement(call.This()), call.String(0))
			return js.Undefined, nil
		})
		if name != "HTMLFieldSetElement" && name != "HTMLObjectElement" && name != "HTMLOutputElement" {
			cl.getter("labels", func(this js.Value) (js.Value, error) {
				n := c.thisElement(this)
				return c.staticNodeList(c.labelsFor(n)), nil
			})
		}
		c.reflectString(cl, "name", "name")
		if name != "HTMLOutputElement" && name != "HTMLObjectElement" {
			c.reflectBool(cl, "disabled", "disabled")
		}
	}
	for _, name := range []string{"HTMLInputElement", "HTMLButtonElement"} {
		cl := c.classes()[name]
		c.reflectURL(cl, "formAction", "formaction")
		c.reflectString(cl, "formEnctype", "formenctype")
		c.reflectString(cl, "formMethod", "formmethod")
		c.reflectBool(cl, "formNoValidate", "formnovalidate")
		c.reflectString(cl, "formTarget", "formtarget")
	}

	// <input>
	input := c.classes()["HTMLInputElement"]
	input.accessor("type", func(this js.Value) (js.Value, error) { return js.Str(inputType(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "type", toStr(v))
			return nil
		})
	input.accessor("value", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		return js.Str(c.controlValue(n)), nil
	}, func(this js.Value, v js.Value) error {
		s := ""
		if !v.IsNull() {
			s = toStr(v)
		}
		c.setControlValue(c.thisElement(this), s)
		return nil
	})
	c.reflectString(input, "defaultValue", "value")
	input.accessor("checked", func(this js.Value) (js.Value, error) { return js.Bool(c.isChecked(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setChecked(c.thisElement(this), v.Truthy())
			return nil
		})
	c.reflectBool(input, "defaultChecked", "checked")
	input.accessor("indeterminate", func(this js.Value) (js.Value, error) { return js.Bool(c.indeterminate.get(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			if n := c.thisElement(this); v.Truthy() {
				c.indeterminate.set(n, true)
			} else {
				c.indeterminate.del(n)
			}
			c.lyStateChanged(c.thisElement(this))
			return nil
		})
	c.reflectAutofill(input)
	for _, a := range []string{"placeholder", "min", "max", "step", "pattern", "accept", "alt", "dirName"} { // inputMode: HTMLElement's
		c.reflectString(input, a, strings.ToLower(a))
	}
	c.reflectURL(input, "src", "src")
	c.reflectBool(input, "readOnly", "readonly")
	c.reflectBool(input, "required", "required")
	c.reflectBool(input, "multiple", "multiple")
	c.reflectInt(input, "maxLength", "maxlength", -1, true)
	c.reflectInt(input, "minLength", "minlength", -1, true)
	c.reflectULong(input, "size", "size", 20, true)
	c.installInputImageSize(input) // width, height (html_input_image.go)
	input.getter("list", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		id := attr(n, "list")
		if id == "" {
			return js.Null, nil
		}
		return c.wrap(findFirst(rootOf(n), func(x *html.Node) bool { return isTag(x, "datalist") && attr(x, "id") == id })), nil
	})
	input.accessor("files", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if inputType(n) != "file" {
			return js.Null, nil
		}
		hs := c.hstate()
		if l, ok := hs.files.lookup(n); ok {
			return l.list, nil
		}
		var l js.Value = js.Null
		if mk, ok := assertFunction(jsGet(c.native(), "makeFileList")); ok {
			if v, err := mk(js.Undefined, vm.NewArray().Value()); err == nil {
				l = v
			}
		}
		hs.files.set(n, fileSelection{list: l})
		return l, nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if inputType(n) != "file" || v.IsNull() || v.IsUndefined() {
			return nil
		}
		if o, ok := asObj(v); ok {
			if fl, ok := asObj(jsGet(vm.Global(), "FileList")); ok && protoOf(o) != nil {
				if p, ok := asObj(jsGet(fl, "prototype")); ok && p == protoOf(o) {
					c.setFileList(n, o.Value())
				} else if c.foreignBrand(o.Value()) == "FileList" { // another realm's (membrane.go)
					c.setFileList(n, o.Value())
				}
			}
		}
		return nil
	})
	c.installInputValueAs(input)
	c.installSelectionAPI(input)
	input.method("stepUp", func(call *js.Call) (js.Value, error) {
		c.stepInput(c.thisElement(call.This()), 1, call.Arg(0))
		return js.Undefined, nil
	})
	input.method("stepDown", func(call *js.Call) (js.Value, error) {
		c.stepInput(c.thisElement(call.This()), -1, call.Arg(0))
		return js.Undefined, nil
	})
	input.method("showPicker", func(call *js.Call) (js.Value, error) {
		c.showPicker(c.thisElement(call.This()))
		return js.Undefined, nil
	})

	// <textarea>
	ta := c.classes()["HTMLTextAreaElement"]
	ta.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(c.controlValue(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setControlValue(c.thisElement(this), htmlString(v))
			return nil
		})
	ta.accessor("defaultValue", func(this js.Value) (js.Value, error) { return js.Str(childTextContent(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	ta.getter("textLength", func(this js.Value) (js.Value, error) {
		return js.Int(int64(utf16Len(c.controlValue(c.thisElement(this))))), nil
	})
	ta.getter("type", func(this js.Value) (js.Value, error) { return js.Str("textarea"), nil })
	c.reflectAutofill(ta)
	for _, a := range []string{"placeholder", "wrap", "dirName"} {
		c.reflectString(ta, a, strings.ToLower(a))
	}
	c.reflectBool(ta, "readOnly", "readonly")
	c.reflectBool(ta, "required", "required")
	c.reflectULong(ta, "rows", "rows", 2, true)
	c.reflectULong(ta, "cols", "cols", 20, true)
	c.reflectInt(ta, "maxLength", "maxlength", -1, true)
	c.reflectInt(ta, "minLength", "minlength", -1, true)
	c.installSelectionAPI(ta)

	// <select>
	sel := c.classes()["HTMLSelectElement"]
	sel.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(c.controlValue(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setControlValue(c.thisElement(this), htmlString(v))
			return nil
		})
	sel.accessor("selectedIndex", func(this js.Value) (js.Value, error) { return js.Int(int64(c.selectedIndex(c.thisElement(this)))), nil },
		func(this js.Value, v js.Value) error {
			c.setSelectedIndex(c.thisElement(this), int(toInt32(v)))
			return nil
		})
	sel.getter("type", func(this js.Value) (js.Value, error) {
		if hasAttr(c.thisElement(this), "multiple") {
			return js.Str("select-multiple"), nil
		}
		return js.Str("select-one"), nil
	})
	optionsOf := func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		if v := c.selectOptionLists.Get(o); !v.IsUndefined() {
			return v, nil
		}
		v := c.newOptionsCollection(n)
		c.selectOptionLists.Set(o, v)
		c.optionListOwner.Set(v.Object(), n)
		return v, nil
	}
	sel.getter("options", optionsOf)
	sel.getter("selectedOptions", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		hs := c.hstate()
		if v := hs.selectedOpts.Get(o); !v.IsUndefined() {
			return v, nil
		}
		v := c.liveCollection(func() []*html.Node {
			var out []*html.Node
			c.syncSelect(n)
			for _, o := range selectOptionNodes(n) {
				if c.optionSelectedRaw(o) {
					out = append(out, o)
				}
			}
			return out
		})
		hs.selectedOpts.Set(o, v)
		return v, nil
	})
	sel.accessor("length", func(this js.Value) (js.Value, error) {
		return js.Int(int64(selectOptionCount(c.thisElement(this)))), nil
	},
		func(this js.Value, v js.Value) error {
			c.setOptionsLength(c.thisElement(this), v)
			return nil
		})
	c.reflectBool(sel, "multiple", "multiple")
	c.reflectBool(sel, "required", "required")
	c.reflectULong(sel, "size", "size", 0, false)
	c.reflectAutofill(sel)
	sel.method("item", func(call *js.Call) (js.Value, error) {
		sel := c.thisElement(call.This())
		return c.wrap(selectOptionAt(sel, int(toUint32(call.Arg(0))))), nil
	})
	sel.method("namedItem", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		for _, o := range selectOptionNodes(c.thisElement(call.This())) {
			if attr(o, "id") == name || attr(o, "name") == name {
				return c.wrap(o), nil
			}
		}
		return js.Null, nil
	})
	sel.method("add", func(call *js.Call) (js.Value, error) {
		c.addOption(c.thisElement(call.This()), call)
		return js.Undefined, nil
	})
	sel.method("remove", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if call.Len() == 0 {
			c.removeNode(n)
			return js.Undefined, nil
		}
		c.removeOptionAt(n, call.Arg(0))
		return js.Undefined, nil
	})
	sel.method("showPicker", func(call *js.Call) (js.Value, error) {
		c.showPicker(c.thisElement(call.This()))
		return js.Undefined, nil
	})
	oc := c.classes()["HTMLOptionsCollection"]
	ownerOf := func(this js.Value) *html.Node {
		o, _ := asObj(this)
		if n := c.optionListOwner.Get(o); n != nil {
			return n
		}
		c.throwType("Illegal invocation")
		return nil
	}
	oc.method("add", func(call *js.Call) (js.Value, error) {
		c.addOption(ownerOf(call.This()), call)
		return js.Undefined, nil
	})
	oc.method("remove", func(call *js.Call) (js.Value, error) {
		c.removeOptionAt(ownerOf(call.This()), call.Arg(0))
		return js.Undefined, nil
	})
	oc.accessor("length", func(this js.Value) (js.Value, error) { return js.Int(int64(selectOptionCount(ownerOf(this)))), nil },
		func(this js.Value, v js.Value) error {
			c.setOptionsLength(ownerOf(this), v)
			return nil
		})
	oc.accessor("selectedIndex", func(this js.Value) (js.Value, error) { return js.Int(int64(c.selectedIndex(ownerOf(this)))), nil },
		func(this js.Value, v js.Value) error {
			c.setSelectedIndex(ownerOf(this), int(toInt32(v)))
			return nil
		})

	// <option>
	opt := c.classes()["HTMLOptionElement"]
	opt.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(c.optionValue(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "value", toStr(v))
			return nil
		})
	opt.accessor("text", func(this js.Value) (js.Value, error) { return js.Str(c.optionText(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	opt.accessor("label", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "label"); ok {
			return js.Str(v), nil
		}
		return js.Str(c.optionText(n)), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "label", toStr(v))
		return nil
	})
	opt.accessor("selected", func(this js.Value) (js.Value, error) { return js.Bool(c.optionSelected(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setOptionSelected(c.thisElement(this), v.Truthy())
			return nil
		})
	c.reflectBool(opt, "defaultSelected", "selected")
	c.reflectBool(opt, "disabled", "disabled")
	opt.getter("index", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if s := c.selectOf(n); s != nil {
			for i, o := range selectOptionNodes(s) {
				if o == n {
					return js.Int(int64(i)), nil
				}
			}
		}
		return js.Int(0), nil
	})
	opt.getter("form", func(this js.Value) (js.Value, error) {
		if s := c.selectOf(c.thisElement(this)); s != nil {
			return c.wrap(c.formOwner(s)), nil
		}
		return js.Null, nil
	})
	og := c.classes()["HTMLOptGroupElement"]
	c.reflectBool(og, "disabled", "disabled")
	c.reflectString(og, "label", "label")
	dl := c.classes()["HTMLDataListElement"]
	dl.getter("options", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		return c.treeCollection(func() []*html.Node { return findAll(n, func(x *html.Node) bool { return isTag(x, "option") }) }), nil
	})

	// <button>
	btn := c.classes()["HTMLButtonElement"]
	c.installButtonCommands(btn) // type, command, commandForElement (commands.go)
	c.reflectString(btn, "value", "value")
	// PopoverInvokerElement
	for _, cl := range []*class{btn, c.classes()["HTMLInputElement"]} {
		c.reflectElement(cl, "popoverTargetElement", "popovertarget") // popover.go
		c.reflectEnum(cl, "popoverTargetAction", "popovertargetaction", []string{"toggle", "show", "hide"}, "toggle", "toggle")
	}

	// <form>
	form := c.classes()["HTMLFormElement"]
	form.accessor("action", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "action"); ok && v != "" {
			return js.Str(c.resolveAttrURL(n, "action")), nil
		}
		return js.Str(c.url.String()), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "action", toStr(v))
		return nil
	})
	c.reflectEnum(form, "method", "method", []string{"get", "post", "dialog"}, "get", "get")
	c.reflectEnum(form, "enctype", "enctype", []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"},
		"application/x-www-form-urlencoded", "application/x-www-form-urlencoded")
	c.reflectEnum(form, "encoding", "enctype", []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"},
		"application/x-www-form-urlencoded", "application/x-www-form-urlencoded")
	c.reflectString(form, "name", "name")
	c.reflectString(form, "target", "target")
	c.reflectString(form, "rel", "rel")
	c.reflectString(form, "acceptCharset", "accept-charset")
	c.reflectEnum(form, "autocomplete", "autocomplete", []string{"on", "off"}, "on", "on")
	c.reflectBool(form, "noValidate", "novalidate")
	form.getter("relList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "rel"), nil })
	form.getter("elements", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		if v := c.formElementLists.Get(o); !v.IsUndefined() {
			return v, nil
		}
		v := c.newFormControls(n, func() []*html.Node { return c.listedElements(n) })
		c.formElementLists.Set(o, v)
		return v, nil
	})
	form.getter("length", func(this js.Value) (js.Value, error) {
		return js.Int(int64(len(c.listedElements(c.thisElement(this))))), nil
	})
	form.method("submit", func(call *js.Call) (js.Value, error) {
		c.submitForm(c.thisElement(call.This()), nil)
		return js.Undefined, nil
	})
	form.method("requestSubmit", func(call *js.Call) (js.Value, error) {
		f := c.thisElement(call.This())
		var submitter *html.Node
		if !isNullish(call.Arg(0)) {
			submitter = c.nodeArg(call.Arg(0))
			if submitter == nil || !c.isSubmitButton(submitter) {
				return js.Undefined, js.TypeError("Failed to execute 'requestSubmit' on 'HTMLFormElement': The specified element is not a submit button.")
			}
			if c.formOwner(submitter) != f {
				return js.Undefined, js.DOMException("NotFoundError", "The specified element is not owned by this form element.")
			}
		}
		c.requestSubmit(f, submitter)
		return js.Undefined, nil
	})
	form.method("reset", func(call *js.Call) (js.Value, error) {
		c.resetForm(c.thisElement(call.This()))
		return js.Undefined, nil
	})
	for _, name := range []string{"checkValidity", "reportValidity"} {
		form.method(name, func(call *js.Call) (js.Value, error) {
			ok := true
			for _, n := range c.listedElements(c.thisElement(call.This())) {
				if !c.checkValidity(n) {
					ok = false
				}
			}
			return js.Bool(ok), nil
		})
	}

	// <label>
	label := c.classes()["HTMLLabelElement"]
	c.reflectString(label, "htmlFor", "for")
	label.getter("control", func(this js.Value) (js.Value, error) { return c.wrap(c.labelControl(c.thisElement(this))), nil })
	label.getter("form", func(this js.Value) (js.Value, error) {
		if ctl := c.labelControl(c.thisElement(this)); ctl != nil {
			return c.wrap(c.formOwner(ctl)), nil
		}
		return js.Null, nil
	})
	fs := c.classes()["HTMLFieldSetElement"]
	fs.getter("type", func(this js.Value) (js.Value, error) { return js.Str("fieldset"), nil })
	fs.getter("elements", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		hs := c.hstate()
		if v := hs.fieldsetLists.Get(o); !v.IsUndefined() {
			return v, nil
		}
		v := c.treeCollection(func() []*html.Node {
			return findAll(n, func(x *html.Node) bool {
				return x != n && (isTag(x, "button", "fieldset", "input", "object", "output", "select", "textarea") || c.isFACE(x))
			})
		})
		hs.fieldsetLists.Set(o, v)
		return v, nil
	})
	c.classes()["HTMLLegendElement"].getter("form", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if p := n.Parent; p != nil && isTag(p, "fieldset") {
			return c.wrap(c.formOwner(p)), nil
		}
		return js.Null, nil
	})
	out := c.classes()["HTMLOutputElement"]
	out.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(textContent(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	out.getter("type", func(this js.Value) (js.Value, error) { return js.Str("output"), nil })
	out.getter("htmlFor", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "for"), nil })
}

// buttonType is a <button>'s type state: submit, reset or button. A
// missing or invalid type is the auto state: a command invoker (command
// or commandfor) is a plain button, any other a submit button.
func buttonType(n *html.Node) string {
	switch t := strings.Map(asciiLower, attr(n, "type")); t {
	case "submit", "reset", "button":
		return t
	}
	if hasAttr(n, "commandfor") || hasAttr(n, "command") {
		return "button"
	}
	return "submit"
}

func (c *Context) isSubmitButton(n *html.Node) bool {
	if isTag(n, "button") {
		return buttonType(n) == "submit"
	}
	if isTag(n, "input") {
		t := inputType(n)
		return t == "submit" || t == "image"
	}
	return false
}

func (c *Context) labelControl(l *html.Node) *html.Node {
	labelable := func(n *html.Node) bool { return isLabelable(n) || c.isFACE(n) }
	if id, ok := getAttr(l, "for"); ok {
		// for resolves in a document or shadow tree only (as Chrome does),
		// against the first element with that id.
		root := rootOf(l)
		if root.Type != html.DocumentNode && c.shadowHosts.get(root) == nil {
			return nil
		}
		n := findFirst(root, func(x *html.Node) bool { return x.Type == html.ElementNode && attr(x, "id") == id })
		if n != nil && labelable(n) {
			return n
		}
		return nil
	}
	return findFirst(l, labelable)
}

func isLabelable(n *html.Node) bool {
	if isTag(n, "input") {
		return inputType(n) != "hidden"
	}
	return isTag(n, "button", "meter", "output", "progress", "select", "textarea")
}

func (c *Context) labelsFor(n *html.Node) []*html.Node {
	if isTag(n, "input") && inputType(n) == "hidden" {
		return nil
	}
	root := rootOf(n)
	if root.Type != html.DocumentNode && c.shadowHosts.get(root) == nil {
		return nil
	}
	return findAll(root, func(l *html.Node) bool { return isTag(l, "label") && c.labelControl(l) == n })
}
