package browser

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// ElementInternals and form-associated custom elements (HTML §4.13.7,
// §4.10.17).

type internalsState struct {
	el      *html.Node
	obj     *js.Object
	flags   validity
	message string
	value   js.Value // submission value; nil means null
	states  *js.Object
	aria    map[string]string
}

// faceRecord is the last form owner and disabled state reported to a
// form-associated custom element through its callbacks.
type faceRecord struct {
	form     *html.Node
	disabled bool
}

var ariaMixinProps = []string{"role", "ariaActiveDescendantElement", "ariaAtomic", "ariaAutoComplete", "ariaBrailleLabel",
	"ariaBrailleRoleDescription", "ariaBusy", "ariaChecked", "ariaColCount", "ariaColIndex", "ariaColIndexText",
	"ariaColSpan", "ariaCurrent", "ariaDescription", "ariaDisabled", "ariaExpanded", "ariaHasPopup", "ariaHidden",
	"ariaInvalid", "ariaKeyShortcuts", "ariaLabel", "ariaLevel", "ariaLive", "ariaModal", "ariaMultiLine",
	"ariaMultiSelectable", "ariaOrientation", "ariaPlaceholder", "ariaPosInSet", "ariaPressed", "ariaReadOnly",
	"ariaRelevant", "ariaRequired", "ariaRoleDescription", "ariaRowCount", "ariaRowIndex", "ariaRowIndexText",
	"ariaRowSpan", "ariaSelected", "ariaSetSize", "ariaSort", "ariaValueMax", "ariaValueMin", "ariaValueNow",
	"ariaValueText"}

// isFACE reports whether n is a form-associated custom element.
func (c *Context) isFACE(n *html.Node) bool {
	if c.ce.defs == nil || c.customState[n] != "custom" {
		return false
	}
	d := c.ce.defs[n]
	return d != nil && d.formAssociated
}

func (c *Context) internalsOf(this js.Value) *internalsState {
	o, _ := asObj(this)
	if o != nil && c.ce.internalsObj != nil {
		if st := c.ce.internalsObj[o]; st != nil {
			return st
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

func (c *Context) faceInternals(this js.Value, what string) *internalsState {
	st := c.internalsOf(this)
	if !c.isFACE(st.el) {
		c.throwDOM("NotSupportedError", "Failed to execute '"+what+"' on 'ElementInternals': The target element is not a form-associated custom element.")
	}
	return st
}

func (c *Context) installElementInternals(he *class) {
	ei := c.defineClass("ElementInternals", nil, nil)
	he.method("attachInternals", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		c.ceInit()
		fail := func(msg string) {
			c.throwDOM("NotSupportedError", "Failed to execute 'attachInternals' on 'HTMLElement': "+msg)
		}
		if _, ok := c.ce.isValues[n]; ok {
			fail("Unable to attach ElementInternals to a customized built-in element.")
		}
		def := c.lookupCustomDef(c.ownerDocument(n), n.Namespace, n.Data, "")
		if def == nil {
			fail("Unable to attach ElementInternals to non-custom elements.")
		}
		if def.disableInternals {
			fail("ElementInternals is disabled by disabledFeature static field.")
		}
		if c.ce.internals[n] != nil {
			fail("ElementInternals for the specified element was already attached.")
		}
		if s := c.customState[n]; s != "precustomized" && s != "custom" {
			fail("The element is not a custom element.")
		}
		st := &internalsState{el: n, obj: ei.instance(), aria: map[string]string{}}
		c.ce.internals[n] = st
		c.ce.internalsObj[st.obj] = st
		return st.obj.Value(), nil
	})

	ei.getter("shadowRoot", func(this js.Value) (js.Value, error) {
		st := c.internalsOf(this)
		r := c.shadowRoots[st.el]
		if r == nil || !c.shadowOf(r).availableToInternals {
			return js.Null, nil
		}
		return c.wrap(r), nil
	})
	ei.method("setFormValue", func(call *js.Call) (js.Value, error) {
		st := c.faceInternals(call.This(), "setFormValue")
		v := call.Arg(0)
		switch {
		case isNullish(v):
			st.value = js.Undefined
		default:
			if o, ok := asObj(v); ok && c.isFormDataLike(o) {
				st.value = c.copyFormData(o)
			} else if ok && c.isBlobLike(o) {
				st.value = o.Value()
			} else {
				st.value = js.Str(toStr(v))
			}
		}
		return js.Undefined, nil
	})
	ei.getter("form", func(this js.Value) (js.Value, error) {
		st := c.faceInternals(this, "form")
		return c.wrap(c.formOwner(st.el)), nil
	})
	ei.method("setValidity", func(call *js.Call) (js.Value, error) {
		st := c.faceInternals(call.This(), "setValidity")
		var f validity
		if o, ok := asObj(call.Arg(0)); ok {
			get := func(k string) bool { v := jsGet(o, k); return !v.IsUndefined() && v.Truthy() }
			f = validity{valueMissing: get("valueMissing"), typeMismatch: get("typeMismatch"),
				patternMismatch: get("patternMismatch"), tooLong: get("tooLong"), tooShort: get("tooShort"),
				rangeUnderflow: get("rangeUnderflow"), rangeOverflow: get("rangeOverflow"),
				stepMismatch: get("stepMismatch"), badInput: get("badInput"), customError: get("customError")}
		}
		msgArg := call.Arg(1)
		msg := ""
		if !msgArg.IsUndefined() {
			msg = toStr(msgArg)
		}
		if !f.valid() && msg == "" {
			return js.Undefined, js.TypeError("Failed to execute 'setValidity' on 'ElementInternals': The second argument should not be empty if one or more flags in the first argument are true.")
		}
		if a := call.Arg(2); !a.IsUndefined() {
			an := c.nodeArg(a)
			if an == nil {
				return js.Undefined, js.TypeError("Failed to execute 'setValidity' on 'ElementInternals': parameter 3 is not of type 'HTMLElement'.")
			}
			inside := false
			for p := an; p != nil; p = c.parentOrHost(p) {
				if p == st.el {
					inside = true
					break
				}
			}
			if !inside {
				return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'setValidity' on 'ElementInternals': The validation anchor is not a shadow-including descendant of the element.")
			}
		}
		st.flags = f
		if f.valid() {
			msg = ""
		}
		st.message = msg
		c.mutationVersion++
		return js.Undefined, nil
	})
	ei.getter("willValidate", func(this js.Value) (js.Value, error) {
		return js.Bool(c.willValidate(c.faceInternals(this, "willValidate").el)), nil
	})
	ei.getter("validity", func(this js.Value) (js.Value, error) {
		return c.validityObject(c.faceInternals(this, "validity").el), nil
	})
	ei.getter("validationMessage", func(this js.Value) (js.Value, error) {
		return js.Str(c.validationMessage(c.faceInternals(this, "validationMessage").el)), nil
	})
	ei.method("checkValidity", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.checkValidity(c.faceInternals(call.This(), "checkValidity").el)), nil
	})
	ei.method("reportValidity", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.checkValidity(c.faceInternals(call.This(), "reportValidity").el)), nil
	})
	ei.getter("labels", func(this js.Value) (js.Value, error) {
		return c.staticNodeList(c.labelsFor(c.faceInternals(this, "labels").el)), nil
	})
	ei.getter("states", func(this js.Value) (js.Value, error) {
		st := c.internalsOf(this)
		if st.states == nil {
			if mk, ok := assertFunction(jsGet(c.native(), "newCustomStateSet")); ok {
				v, err := mk(js.Undefined)
				if err != nil {
					return js.Undefined, err
				}
				st.states, _ = asObj(v)
			}
		}
		return st.states.Value(), nil
	})
	for _, name := range ariaMixinProps {
		name := name
		ei.accessor(name, func(this js.Value) (js.Value, error) {
			if v, ok := c.internalsOf(this).aria[name]; ok {
				return js.Str(v), nil
			}
			return js.Null, nil
		}, func(this js.Value, v js.Value) error {
			st := c.internalsOf(this)
			if isNullish(v) {
				delete(st.aria, name)
			} else {
				st.aria[name] = toStr(v)
			}
			return nil
		})
	}
}

// hasCustomState reports whether n's ElementInternals states contain name
// (the :state() pseudo-class).
// installCustomStateNatives adds N.customStatesChanged, which a
// CustomStateSet calls when its states change: :state() reads them.
func (c *Context) installCustomStateNatives(n *js.Object) {
	_ = n.Set("customStatesChanged", newFn(c.realm(), "customStatesChanged", func(*js.Call) (js.Value, error) {
		c.elemStateVersion++ // cssElemStateFingerprint
		return js.Undefined, nil
	}))
}

func (c *Context) hasCustomState(n *html.Node, name string) bool {
	st := c.ce.internals[n]
	if st == nil || st.states == nil {
		return false
	}
	has, ok := assertFunction(jsGet(c.native(), "customStateHas"))
	if !ok {
		return false
	}
	v, err := has(js.Undefined, st.states.Value(), js.Str(name))
	return err == nil && v.Truthy()
}

func (c *Context) parentOrHost(n *html.Node) *html.Node {
	if n.Parent != nil {
		return n.Parent
	}
	return c.shadowHosts[n]
}

func (c *Context) isFormDataLike(o *js.Object) bool {
	fd := jsGet(c.realm().Global(), "FormData")
	return !fd.IsUndefined() && c.instanceOf(o, fd)
}

func (c *Context) isBlobLike(o *js.Object) bool {
	b := jsGet(c.realm().Global(), "Blob")
	return !b.IsUndefined() && c.instanceOf(o, b)
}

func (c *Context) instanceOf(o *js.Object, ctor js.Value) bool {
	co, ok := asObj(ctor)
	if !ok {
		return false
	}
	proto, ok := asObj(jsGet(co, "prototype"))
	if !ok {
		return false
	}
	for p := protoOf(o); p != nil; p = protoOf(p) {
		if p == proto {
			return true
		}
	}
	return false
}

// copyFormData snapshots a FormData's entries as an array of [name, value].
func (c *Context) copyFormData(o *js.Object) js.Value {
	entries, ok := assertFunction(jsGet(jsGet(c.realm().Global(), "Array").Object(), "from"))
	if !ok {
		return js.Undefined
	}
	v, err := entries(js.Undefined, o.Value())
	if err != nil {
		throwErr(err)
	}
	return v
}

// faceEntries returns the form data set entries of a form-associated
// custom element.
func (c *Context) faceEntries(n *html.Node) []formEntry {
	st := c.ce.internals[n]
	if st == nil || st.value.IsUndefined() {
		return nil
	}
	if o, ok := asObj(st.value); ok {
		if n, ok := arrayLen(o); ok && !c.isBlobLike(o) {
			var out []formEntry
			for i := range n {
				pair, _ := asObj(jsGet(o, strconv.Itoa(i)))
				if pair == nil {
					continue
				}
				out = append(out, c.faceEntry(toStr(jsGet(pair, "0")), jsGet(pair, "1")))
			}
			return out
		}
	}
	name := attr(n, "name")
	if name == "" {
		return nil
	}
	return []formEntry{c.faceEntry(name, st.value)}
}

func (c *Context) faceEntry(name string, v js.Value) formEntry {
	if o, ok := asObj(v); ok && c.isBlobLike(o) {
		return formEntry{name: name, obj: o}
	}
	return formEntry{name: name, value: toStr(v)}
}

// faceRefresh resets the form owner and disabled state of the
// form-associated custom elements, enqueueing their callbacks on change.
func (c *Context) faceRefresh() {
	if len(c.ce.face) == 0 || c.ce.faceHold > 0 {
		return
	}
	for _, n := range c.ce.faceList {
		rec := c.ce.face[n]
		if rec == nil || !c.isFACE(n) {
			continue
		}
		if f := c.formOwner(n); f != rec.form {
			rec.form = f
			c.ceEnqueueCallback(n, "formAssociatedCallback", c.wrap(f))
		}
		if d := c.isDisabled(n); d != rec.disabled {
			rec.disabled = d
			c.ceEnqueueCallback(n, "formDisabledCallback", js.Bool(d))
		}
	}
}

// faceRegister starts tracking a newly upgraded form-associated custom
// element: reset its form owner and report a disabled state.
func (c *Context) faceRegister(n *html.Node) {
	if c.ce.face == nil {
		c.ce.face = map[*html.Node]*faceRecord{}
	}
	rec := &faceRecord{}
	c.mutationVersion++
	if c.ce.face[n] == nil {
		c.ce.faceList = append(c.ce.faceList, n)
	}
	c.ce.face[n] = rec
	if f := c.formOwner(n); f != nil {
		rec.form = f
		c.ceEnqueueCallback(n, "formAssociatedCallback", c.wrap(f))
	}
	if c.isDisabled(n) {
		rec.disabled = true
		c.ceEnqueueCallback(n, "formDisabledCallback", js.Bool(true))
	}
}

// installARIA reflects the ARIAMixin attributes on Element.
func (c *Context) installARIA(elem *class) {
	for _, prop := range ariaMixinProps {
		if strings.HasSuffix(prop, "Element") || strings.HasSuffix(prop, "Elements") {
			continue
		}
		name := "role"
		if prop != "role" {
			name = "aria-" + strings.ToLower(prop[4:])
		}
		elem.accessor(prop, func(this js.Value) (js.Value, error) {
			if v, ok := getAttr(c.thisElement(this), name); ok {
				return js.Str(v), nil
			}
			return js.Null, nil
		}, func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			if v.IsNull() {
				c.removeAttribute(n, name)
				return nil
			}
			c.setAttribute(n, name, toStr(v))
			return nil
		})
	}
}
