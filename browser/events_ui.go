package browser

import (
	"math"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Event interface details beyond the plain attribute tables of
// js_events.go: Touch/TouchList/TouchEvent, InputEvent target ranges,
// MessageEvent ports and the required/fixed members of some init
// dictionaries.

type touchRealm struct {
	touches js.ObjectMap[map[string]js.Value]
	lists   js.ObjectMap[[]js.Value]
	// A tap has its own pointer and implicit capture, independent of a mouse.
	nextID, activeID int
	capture          *html.Node
	iterate          callable // JS: iterable -> array, or null
}

// touchFields are Chrome's Touch members (it has no altitudeAngle,
// azimuthAngle or touchType).
var touchFields = []eventField{fld("clientX", 'd', 0),
	fld("clientY", 'd', 0), fld("force", 'f', 0), fld("pageX", 'd', 0), fld("pageY", 'd', 0), fld("radiusX", 'f', 0),
	fld("radiusY", 'f', 0), fld("rotationAngle", 'f', 0), fld("screenX", 'd', 0), fld("screenY", 'd', 0)}

func (c *Context) touchState() *touchRealm {
	if c.evr.touch == nil {
		c.evr.touch = &touchRealm{nextID: 2}
	}
	return c.evr.touch
}

// iterableToArray converts a WebIDL sequence argument; ok is false when v
// is not an iterable object.
func (c *Context) iterableToArray(v js.Value) ([]js.Value, bool) {
	ts := c.touchState()
	if ts.iterate == nil {
		f, err := c.realm().RunBuiltin("", `(function (v) {
  if (v === null || (typeof v !== 'object' && typeof v !== 'function') || typeof v[Symbol.iterator] !== 'function') return null;
  return Array.from(v);
})`)
		if err != nil {
			throwErr(err)
		}
		ts.iterate, _ = assertFunction(f)
	}
	r, err := ts.iterate(js.Undefined, v)
	if err != nil {
		throwErr(err)
	}
	o, ok := asObj(r)
	if !ok {
		return nil, false
	}
	n := int(toInt(jsGet(o, "length")))
	out := make([]js.Value, n)
	for i := range out {
		out[i] = jsGet(o, itoaPos(i))
	}
	return out, true
}

// sequenceArg converts an optional sequence argument (undefined: empty).
func (c *Context) sequenceArg(v js.Value, method, iface string) []js.Value {
	if v.IsUndefined() {
		return nil
	}
	items, ok := c.iterableToArray(v)
	if !ok {
		c.throwType("Failed to execute '%s' on '%s': The provided value cannot be converted to a sequence.", method, iface)
	}
	return items
}

func (c *Context) frozenArray(items []js.Value) js.Value {
	arr := c.array(items)
	if freeze, ok := assertFunction(jsGet(jsGet(c.realm().Global(), "Object").Object(), "freeze")); ok {
		_, _ = freeze(js.Undefined, arr.Value())
	}
	return arr.Value()
}

func (c *Context) isEventTarget(v js.Value) bool {
	o, ok := asObj(v)
	if !ok {
		return false
	}
	if o == c.window() || c.nodeOfObj(o) != nil {
		return true
	}
	return c.instanceOf(o, c.classes()["EventTarget"].ctor.Value())
}

func (c *Context) installEventExtras() {
	vm := c.realm()
	// Touch
	touch := c.defineClass("Touch", nil, func(call *js.Call, this *js.Object) (*js.Object, error) {
		if call.Len() == 0 {
			return nil, js.TypeError("Failed to construct 'Touch': 1 argument required, but only 0 present.")
		}
		init, ok := asObj(call.Arg(0))
		if !ok {
			return nil, js.TypeError("Failed to construct 'Touch': The provided value is not of type 'TouchInit'.")
		}
		vals := map[string]js.Value{}
		for _, f := range touchFields {
			vals[f.name] = toValue(vm, f.def)
		}
		member := func(k string) js.Value {
			v := jsGet(init, k)
			if v.IsUndefined() {
				return js.Undefined
			}
			return v
		}
		for _, f := range touchFields {
			if v := member(f.name); !v.IsUndefined() {
				vals[f.name] = c.convertEventMember("Touch", f, v)
			}
			if f.name == "force" {
				id := member("identifier")
				if id.IsUndefined() {
					return nil, js.TypeError("Failed to construct 'Touch': Failed to read the 'identifier' property from 'TouchInit': Required member is undefined.")
				}
				vals["identifier"] = js.Int(int64(toInt32(id)))
			}
			if f.name == "screenY" {
				t := member("target")
				if t.IsUndefined() {
					return nil, js.TypeError("Failed to construct 'Touch': Failed to read the 'target' property from 'TouchInit': Required member is undefined.")
				}
				if !c.isEventTarget(t) {
					return nil, js.TypeError("Failed to construct 'Touch': Failed to read the 'target' property from 'TouchInit': Failed to convert value to 'EventTarget'.")
				}
				vals["target"] = t
			}
		}
		c.touchState().touches.Set(this, vals)
		return nil, nil
	})
	c.requireNew(touch)
	tv := func(this js.Value) map[string]js.Value {
		if o, ok := asObj(this); ok {
			if m := c.touchState().touches.Get(o); m != nil {
				return m
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	names := []string{"identifier", "target"}
	for _, f := range touchFields {
		names = append(names, f.name)
	}
	for _, name := range names {
		name := name
		touch.getter(name, func(this js.Value) (js.Value, error) { return nilToNull(tv(this)[name]), nil })
	}

	// TouchList
	tl := c.defineClass("TouchList", nil, nil)
	items := func(this js.Value) []js.Value {
		if o, ok := asObj(this); ok {
			if l, ok := c.touchState().lists.Lookup(o); ok {
				return l
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	tl.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(items(this)))), nil })
	tl.method("item", func(call *js.Call) (js.Value, error) {
		l := items(call.This())
		i := toUint32(call.Arg(0))
		if int64(i) < int64(len(l)) {
			return l[i], nil
		}
		return js.Null, nil
	})
	if vals, ok := asObj(jsGet(jsGet(jsGet(c.realm().Global(), "Array").Object(), "prototype").Object(), "values")); ok {
		_ = defineDataAtom(tl.proto, js.SymbolIterator, vals.Value(), true, true, false)
	}

	// TouchEvent lists
	te := c.classes()["TouchEvent"]
	for _, name := range []string{"touches", "targetTouches", "changedTouches"} {
		name := name
		te.getter(name, func(this js.Value) (js.Value, error) {
			es := c.eventState(this)
			return c.touchList(es, name, nil), nil
		})
	}

	// InputEvent.getTargetRanges()
	c.classes()["InputEvent"].method("getTargetRanges", func(call *js.Call) (js.Value, error) {
		es := c.eventState(call.This())
		var cur *html.Node
		if o, ok := asObj(es.currentTarget); ok && es.dispatching {
			cur = c.nodeOfObj(o)
		}
		var out []js.Value
		for _, r := range es.targetRanges {
			ro, ok := asObj(r)
			if !ok {
				continue
			}
			if c.rangeVisibleFrom(jsGet(ro, "startContainer"), cur) && c.rangeVisibleFrom(jsGet(ro, "endContainer"), cur) {
				out = append(out, r)
			}
		}
		return c.array(out).Value(), nil
	})
}

// rangeVisibleFrom reports whether a range boundary node is not hidden in a
// shadow tree from the listener's current target.
func (c *Context) rangeVisibleFrom(v js.Value, cur *html.Node) bool {
	o, ok := asObj(v)
	if !ok {
		return true
	}
	n := c.nodeOfObj(o)
	if n == nil {
		return true
	}
	root := rootOf(n)
	if c.shadowHosts.get(root) == nil {
		return true
	}
	return cur != nil && c.shadowIncludingInclusiveAncestor(root, cur)
}

// touchList returns (creating it once) the TouchList named name of a
// TouchEvent; items initializes it.
func (c *Context) touchList(es *eventState, name string, items []js.Value) js.Value {
	ts := c.touchState()
	// Keep lists on the event so releasing it also releases the targets.
	if v, ok := es.fields[name]; ok {
		return v
	}
	l := c.classes()["TouchList"].instance()
	for i, t := range items {
		_ = defineData(l, itoaPos(i), t, false, false, true)
	}
	ts.lists.Set(l, items)
	es.fields[name] = l.Value()
	return l.Value()
}

// constructEventExtras handles the init members of event constructors that
// need more than a plain conversion.
func (c *Context) constructEventExtras(class string, es *eventState, init *js.Object, get func(string) js.Value) {
	switch {
	case eventIsA(class, "MouseEvent"):
		c.deriveMouseCoords(es)
		if class == "WheelEvent" {
			// Chrome's legacy wheelDeltaX/Y default to the deltas,
			// truncated
			for _, a := range []string{"X", "Y"} {
				if toNum(es.fields["wheelDelta"+a]) == 0 {
					d := math.Trunc(toNum(es.fields["delta"+a]))
					es.fields["wheelDelta"+a] = js.Int(int64(toInt32(js.Number(d))))
				}
			}
		}
	case class == "PromiseRejectionEvent":
		p := get("promise")
		if p.IsUndefined() {
			c.throwType("Failed to construct 'PromiseRejectionEvent': Failed to read the 'promise' property from 'PromiseRejectionEventInit': Required member is undefined.")
		}
		if _, ok := asObj(p); !ok {
			c.throwType("Failed to construct 'PromiseRejectionEvent': Failed to read the 'promise' property from 'PromiseRejectionEventInit': The provided value is not of type 'object'.")
		}
		es.fields["promise"] = p
	case class == "SecurityPolicyViolationEvent":
		es.bubbles, es.cancelable, es.composed = true, false, true
		if d := toStr(es.fields["disposition"]); d != "enforce" && d != "report" {
			c.throwType("Failed to construct 'SecurityPolicyViolationEvent': Failed to read the 'disposition' property from 'SecurityPolicyViolationEventInit': The provided value '%s' is not a valid enum value of type SecurityPolicyViolationEventDisposition.", d)
		}
	case class == "MessageEvent":
		ports := c.sequenceArg(get("ports"), "MessageEvent", "MessageEvent")
		if mp := jsGet(c.realm().Global(), "MessagePort"); !mp.IsUndefined() {
			for _, p := range ports {
				if o, ok := asObj(p); !ok || !c.instanceOf(o, mp) {
					c.throwType("Failed to construct 'MessageEvent': Failed to read the 'ports' property from 'MessageEventInit': Failed to convert value to 'MessagePort'.")
				}
			}
		}
		es.fields["ports"] = c.frozenArray(ports)
	case class == "InputEvent":
		if v := get("targetRanges"); !v.IsUndefined() {
			items, ok := c.iterableToArray(v)
			if !ok {
				c.throwType("Failed to construct 'InputEvent': Failed to read the 'targetRanges' property from 'InputEventInit': The provided value cannot be converted to a sequence.")
			}
			sr := jsGet(c.realm().Global(), "StaticRange")
			for _, r := range items {
				if o, ok := asObj(r); !ok || sr.IsUndefined() || !c.instanceOf(o, sr) {
					c.throwType("Failed to construct 'InputEvent': Failed to read the 'targetRanges' property from 'InputEventInit': Failed to convert value to 'StaticRange'.")
				}
			}
			es.targetRanges = items
		}
	case class == "TouchEvent":
		tc := c.classes()["Touch"].ctor
		for _, name := range []string{"changedTouches", "targetTouches", "touches"} {
			items := c.sequenceArg(get(name), "TouchEvent", "TouchEvent")
			for _, t := range items {
				if o, ok := asObj(t); !ok || !c.instanceOf(o, tc.Value()) {
					c.throwType("Failed to construct 'TouchEvent': Failed to read the '%s' property from 'TouchEventInit': Failed to convert value to 'Touch'.", name)
				}
			}
			c.touchList(es, name, items)
		}
	}
}

// installPointerCapture defines Element's pointer capture methods (Pointer
// Events §10.1). The mouse has id 1. A finger also has a pointer
// while it is in contact with the screen.
func (c *Context) installPointerCapture(elem *class) {
	const mousePointer = 1
	pointerID := func(call *js.Call, method string) int64 {
		if call.Len() < 1 {
			throwErr(js.TypeError("Failed to execute '" + method + "' on 'Element': 1 argument required, but only 0 present."))
		}
		id := int64(int32(toInt(call.Arg(0))))
		if id != mousePointer && (id <= 0 || c.evr.touch == nil || int(id) != c.evr.touch.activeID) {
			c.throwDOM("NotFoundError", "Failed to execute '"+method+"' on 'Element': No active pointer with the given id is found.")
		}
		return id
	}
	captured := func(n *html.Node, id int64) bool {
		if id == mousePointer {
			return c.pressed != nil && c.evr.pointerCapture == n
		}
		t := c.evr.touch
		return t != nil && id > 0 && int(id) == t.activeID && t.capture == n
	}
	elem.method("setPointerCapture", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		id := pointerID(call, "setPointerCapture")
		if !c.isConnected(n) {
			return js.Undefined, js.DOMException("InvalidStateError", "Failed to execute 'setPointerCapture' on 'Element': InvalidStateError")
		}
		if id != mousePointer {
			c.evr.touch.capture = n
		} else if c.pressed != nil { // the pointer is in the active buttons state
			c.evr.pointerCapture = n
		}
		return js.Undefined, nil
	})
	elem.method("releasePointerCapture", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		id := pointerID(call, "releasePointerCapture")
		if captured(n, id) {
			if id == mousePointer {
				c.evr.pointerCapture = nil
			} else {
				c.evr.touch.capture = nil
			}
		}
		return js.Undefined, nil
	})
	elem.method("hasPointerCapture", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if call.Len() < 1 {
			return js.Undefined, js.TypeError("Failed to execute 'hasPointerCapture' on 'Element': 1 argument required, but only 0 present.")
		}
		return js.Bool(captured(n, int64(int32(toInt(call.Arg(0)))))), nil
	})
}
