package browser

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// listener is an event listener; handler marks the slot of the target's
// event handler (onX) for the type, which runs in registration order.
type listener struct {
	typ     string
	fn      js.Value
	capture bool
	once    bool
	passive bool
	removed bool
	handler bool
}

// evPathEntry is a struct of an event's path (DOM "append to an event path").
type evPathEntry struct {
	item          *js.Object // invocation target
	shadowTarget  *js.Object // shadow-adjusted target, nil if none
	relatedTarget js.Value
	inShadow      bool // invocation-target-in-shadow-tree
	rootOfClosed  bool // root-of-closed-tree
	slotInClosed  bool // slot-in-closed-tree
}

type eventState struct {
	typ              string
	bubbles          bool
	cancelable       bool
	composed         bool
	defaultPrevented bool
	stopProp         bool
	stopImmediate    bool
	target           js.Value
	currentTarget    js.Value
	relatedTarget    js.Value // retargeted relatedTarget while dispatching
	phase            int
	trusted          bool
	timeStamp        float64
	dispatching      bool
	initialized      bool
	passiveListener  bool
	legacy           bool // typ is the legacy type for now (prefixedEvents)
	path             []evPathEntry
	fields           map[string]js.Value
	mouse            *mouseRelation // MouseEvent: offsetX, layerX...
	class            string
	targetRanges     []js.Value // InputEvent
	// worldObjs are the event's objects in the document's worlds, the
	// one it was made in included, once another world needed one (world.go).
	worldObjs map[*Context]*js.Object
}

// eventRealm is the per-realm state of the event bindings.
type eventRealm struct {
	isTrusted js.Value // the shared [LegacyUnforgeable] isTrusted getter
	// windowAttr is the body/frameset element whose on* content attribute
	// last set a Window event handler (Window-reflecting body handlers).
	windowAttr map[string]*html.Node
	touch      *touchRealm // events_ui.go
	// outstanding holds the rejected promises reported unhandled (HTML
	// "outstanding rejected promises weak set").
	outstanding js.ObjectMap[bool]
	stackHelper callable
	// pointerCapture is the mouse pointer's pending capture target override.
	pointerCapture *html.Node
	// idc maps InputDeviceCapabilities objects to their firesTouchEvents;
	// idcShared are the window's own, which trusted events carry.
	idc       map[*js.Object]bool
	idcShared [2]*js.Object
}

// eventField describes an attribute of an event interface. conv is the
// WebIDL type of the matching init dictionary member (0: the attribute has
// no init member): b boolean, d double, u unrestricted double, f float,
// l long, L unsigned long, Q unsigned long long, s short, S unsigned short,
// t DOMString, T DOMString?, a any, o object/interface (nullable).
type eventField struct {
	name   string
	conv   byte
	def    any
	hidden bool // an init member without an attribute
}

type eventClassDef struct {
	name, parent string
	fields       []eventField
}

// undefinedDefault marks a field whose default is undefined.
type undefinedDefault struct{}

var modifierFields = []eventField{{"ctrlKey", 'b', false, false}, {"shiftKey", 'b', false, false},
	{"altKey", 'b', false, false}, {"metaKey", 'b', false, false},
	{"modifierAltGraph", 'b', false, true}, {"modifierCapsLock", 'b', false, true}, {"modifierFn", 'b', false, true},
	{"modifierFnLock", 'b', false, true}, {"modifierHyper", 'b', false, true}, {"modifierNumLock", 'b', false, true},
	{"modifierScrollLock", 'b', false, true}, {"modifierSuper", 'b', false, true}, {"modifierSymbol", 'b', false, true},
	{"modifierSymbolLock", 'b', false, true}}

func fld(name string, conv byte, def any) eventField {
	return eventField{name: name, conv: conv, def: def}
}

var mouseCoordFields = []string{"screenX", "screenY", "clientX", "clientY", "pageX", "pageY", "x", "y",
	"offsetX", "offsetY", "layerX", "layerY"}

var eventClassDefs = []eventClassDef{
	{"CustomEvent", "Event", []eventField{fld("detail", 'a', nil)}},
	{"UIEvent", "Event", []eventField{fld("view", 'o', nil), fld("detail", 'l', 0), fld("sourceCapabilities", 'c', nil),
		fld("which", 'L', 0)}},
	{"MouseEvent", "UIEvent", append([]eventField{fld("screenX", 'd', 0), fld("screenY", 'd', 0),
		fld("clientX", 'd', 0), fld("clientY", 'd', 0), fld("button", 's', 0), fld("buttons", 'S', 0),
		fld("relatedTarget", 'o', nil), fld("movementX", 'd', 0), fld("movementY", 'd', 0),
		fld("pageX", 0, 0), fld("pageY", 0, 0), fld("x", 0, 0), fld("y", 0, 0), fld("offsetX", 0, 0), fld("offsetY", 0, 0),
		fld("layerX", 0, 0), fld("layerY", 0, 0)}, modifierFields...)},
	{"PointerEvent", "MouseEvent", []eventField{fld("pointerId", 'l', 0), fld("width", 'd', 1), fld("height", 'd', 1),
		fld("pressure", 'f', 0), fld("tangentialPressure", 'f', 0), fld("tiltX", 'l', 0), fld("tiltY", 'l', 0),
		fld("twist", 'l', 0), fld("altitudeAngle", 'd', math.Pi/2), fld("azimuthAngle", 'd', 0),
		fld("pointerType", 't', ""), fld("isPrimary", 'b', false), fld("persistentDeviceId", 'l', 0)}},
	{"WheelEvent", "MouseEvent", []eventField{fld("deltaX", 'd', 0), fld("deltaY", 'd', 0), fld("deltaZ", 'd', 0),
		fld("deltaMode", 'L', 0), fld("wheelDeltaX", 'l', 0), fld("wheelDeltaY", 'l', 0)}},
	{"DragEvent", "MouseEvent", []eventField{fld("dataTransfer", 'o', nil)}},
	{"KeyboardEvent", "UIEvent", append([]eventField{fld("key", 't', ""), fld("code", 't', ""), fld("location", 'L', 0),
		fld("repeat", 'b', false), fld("isComposing", 'b', false), fld("charCode", 'L', 0), fld("keyCode", 'L', 0)},
		modifierFields...)},
	{"FocusEvent", "UIEvent", []eventField{fld("relatedTarget", 'o', nil)}},
	{"InputEvent", "UIEvent", []eventField{fld("data", 'T', nil), fld("inputType", 't', ""), fld("isComposing", 'b', false),
		fld("dataTransfer", 'o', nil)}},
	{"CompositionEvent", "UIEvent", []eventField{fld("data", 't', "")}},
	{"TextEvent", "UIEvent", []eventField{fld("data", 0, "")}},
	{"TouchEvent", "UIEvent", modifierFields},
	{"ErrorEvent", "Event", []eventField{fld("message", 't', ""), fld("filename", 't', ""), fld("lineno", 'L', 0),
		fld("colno", 'L', 0), fld("error", 'a', nil)}},
	{"PopStateEvent", "Event", []eventField{fld("state", 'a', nil), fld("hasUAVisualTransition", 'b', false)}},
	{"HashChangeEvent", "Event", []eventField{fld("oldURL", 't', ""), fld("newURL", 't', "")}},
	{"MessageEvent", "Event", []eventField{fld("data", 'a', nil), fld("origin", 't', ""), fld("lastEventId", 't', ""),
		fld("source", 'o', nil), fld("ports", 0, nil)}},
	{"ProgressEvent", "Event", []eventField{fld("lengthComputable", 'b', false), fld("loaded", 'Q', 0), fld("total", 'Q', 0)}},
	{"PageTransitionEvent", "Event", []eventField{fld("persisted", 'b', false)}},
	{"PromiseRejectionEvent", "Event", []eventField{fld("promise", 'o', nil), fld("reason", 'a', undefinedDefault{})}},
	{"SubmitEvent", "Event", []eventField{fld("submitter", 'o', nil)}},
	{"StorageEvent", "Event", []eventField{fld("key", 'T', nil), fld("oldValue", 'T', nil), fld("newValue", 'T', nil),
		fld("url", 't', ""), fld("storageArea", 'o', nil)}},
	{"CloseEvent", "Event", []eventField{fld("wasClean", 'b', false), fld("code", 'S', 0), fld("reason", 't', "")}},
	{"ToggleEvent", "Event", []eventField{fld("oldState", 't', ""), fld("newState", 't', ""), fld("source", 'o', nil)}},
	{"CommandEvent", "Event", []eventField{fld("command", 't', ""), fld("source", 'o', nil)}},
	{"ContentVisibilityAutoStateChangeEvent", "Event", []eventField{fld("skipped", 'b', false)}},
	{"AnimationEvent", "Event", []eventField{fld("animationName", 't', ""), fld("elapsedTime", 'd', 0), fld("pseudoElement", 't', "")}},
	{"TransitionEvent", "Event", []eventField{fld("propertyName", 't', ""), fld("elapsedTime", 'd', 0), fld("pseudoElement", 't', "")}},
	{"ClipboardEvent", "Event", []eventField{fld("clipboardData", 'o', nil)}},
	{"BeforeUnloadEvent", "Event", nil},
	{"SecurityPolicyViolationEvent", "Event", []eventField{fld("documentURI", 't', ""), fld("referrer", 't', ""),
		fld("blockedURI", 't', ""), fld("violatedDirective", 't', ""), fld("effectiveDirective", 't', ""),
		fld("originalPolicy", 't', ""), fld("sourceFile", 't', ""), fld("sample", 't', ""), fld("disposition", 't', "enforce"),
		fld("statusCode", 'S', 0), fld("lineNumber", 'L', 0), fld("columnNumber", 'L', 0)}},
}

var eventFieldsByClass = map[string][]eventField{}
var eventClassParent = map[string]string{}

func init() {
	for _, d := range eventClassDefs {
		eventFieldsByClass[d.name] = d.fields
		eventClassParent[d.name] = d.parent
	}
}

// eventIsA reports whether event class cl is ancestor or inherits from it.
func eventIsA(cl, ancestor string) bool {
	for ; cl != ""; cl = eventClassParent[cl] {
		if cl == ancestor {
			return true
		}
	}
	return false
}

// eventInterfaces is document.createEvent's table (DOM §4.5).
var eventInterfaces = map[string]string{
	"beforeunloadevent": "BeforeUnloadEvent", "compositionevent": "CompositionEvent", "customevent": "CustomEvent",
	"dragevent": "DragEvent", "event": "Event", "events": "Event", "focusevent": "FocusEvent",
	"hashchangeevent": "HashChangeEvent", "htmlevents": "Event", "keyboardevent": "KeyboardEvent",
	"messageevent": "MessageEvent", "mouseevent": "MouseEvent", "mouseevents": "MouseEvent",
	"storageevent": "StorageEvent", "svgevents": "Event", "textevent": "TextEvent", "touchevent": "TouchEvent",
	"uievent": "UIEvent", "uievents": "UIEvent",
}

// createEvent implements document.createEvent(interface).
func (c *Context) createEvent(iface string) js.Value {
	class := eventInterfaces[strings.ToLower(iface)]
	if class == "" || c.classes()[class] == nil {
		c.throwDOM("NotSupportedError", "The provided event type ('"+iface+"') is invalid.")
	}
	ev := c.newEventObject(class, "", false, false)
	es := c.events.Get(ev)
	es.initialized = false
	es.trusted = false
	return ev.Value()
}

func (c *Context) eventState(this js.Value) *eventState {
	if o, ok := asObj(this); ok {
		if es := c.events.Get(o); es != nil {
			return es
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

func (c *Context) installEventClasses() {
	vm := c.realm()
	c.evr = &eventRealm{windowAttr: map[string]*html.Node{}}
	et := c.defineClass("EventTarget", nil, func(call *js.Call, this *js.Object) (*js.Object, error) { return nil, nil })
	c.requireNew(et)
	et.method("addEventListener", func(call *js.Call) (js.Value, error) {
		if call.Len() < 2 {
			return js.Undefined, js.TypeError("Failed to execute 'addEventListener' on 'EventTarget': 2 arguments required, but only %d present.", call.Len())
		}
		c.addEventListener(c.targetOf(call.This()), call.Arg(0), call.Arg(1), call.Arg(2))
		return js.Undefined, nil
	})
	et.method("removeEventListener", func(call *js.Call) (js.Value, error) {
		if call.Len() < 2 {
			return js.Undefined, js.TypeError("Failed to execute 'removeEventListener' on 'EventTarget': 2 arguments required, but only %d present.", call.Len())
		}
		c.removeEventListener(c.targetOf(call.This()), call.String(0), call.Arg(1), call.Arg(2))
		return js.Undefined, nil
	})
	et.method("dispatchEvent", func(call *js.Call) (js.Value, error) {
		ev, ok := asObj(call.Arg(0))
		if ok && c.events.Get(ev) == nil {
			if v, handled := c.dispatchForeignEvent(c.targetOf(call.This()), ev); handled { // frames.go
				return v, nil
			}
		}
		if !ok || c.events.Get(ev) == nil {
			return js.Undefined, js.TypeError("Failed to execute 'dispatchEvent' on 'EventTarget': parameter 1 is not of type 'Event'.")
		}
		es := c.events.Get(ev)
		if es.dispatching || !es.initialized {
			return js.Undefined, js.DOMException("InvalidStateError", "The event is already being dispatched or not initialized.")
		}
		es.trusted = false
		return js.Bool(c.dispatch(c.targetOf(call.This()), ev)), nil
	})

	evc := c.defineClass("Event", nil, func(call *js.Call, this *js.Object) (*js.Object, error) {
		c.constructEvent(call, this, "Event")
		return nil, nil
	})
	c.requireNew(evc)
	for i, name := range []string{"NONE", "CAPTURING_PHASE", "AT_TARGET", "BUBBLING_PHASE"} {
		evc.constant(name, i)
	}
	st := c.eventState
	c.evr.isTrusted = newFn(vm, "", func(call *js.Call) (js.Value, error) {
		if v, ok := c.forwardGet(call.This(), "isTrusted"); ok {
			return v, nil
		}
		return js.Bool(st(call.This()).trusted), nil
	})
	_ = defineData(c.evr.isTrusted.Object(), "name", js.Str("get isTrusted"), false, true, false)
	evc.getter("type", func(this js.Value) (js.Value, error) { return js.Str(st(this).typ), nil })
	evc.getter("target", func(this js.Value) (js.Value, error) { return c.own(nilToNull(st(this).target)), nil })
	evc.getter("srcElement", func(this js.Value) (js.Value, error) { return c.own(nilToNull(st(this).target)), nil })
	evc.getter("currentTarget", func(this js.Value) (js.Value, error) { return c.own(nilToNull(st(this).currentTarget)), nil })
	evc.getter("eventPhase", func(this js.Value) (js.Value, error) { return js.Int(int64(st(this).phase)), nil })
	evc.getter("bubbles", func(this js.Value) (js.Value, error) { return js.Bool(st(this).bubbles), nil })
	evc.getter("cancelable", func(this js.Value) (js.Value, error) { return js.Bool(st(this).cancelable), nil })
	evc.getter("composed", func(this js.Value) (js.Value, error) { return js.Bool(st(this).composed), nil })
	evc.getter("timeStamp", func(this js.Value) (js.Value, error) { return js.Number(st(this).timeStamp), nil })
	evc.getter("defaultPrevented", func(this js.Value) (js.Value, error) { return js.Bool(st(this).defaultPrevented), nil })
	evc.accessor("returnValue", func(this js.Value) (js.Value, error) { return js.Bool(!st(this).defaultPrevented), nil },
		func(this js.Value, v js.Value) error {
			if es := st(this); !v.Truthy() && es.cancelable && !es.passiveListener {
				es.defaultPrevented = true
			}
			return nil
		})
	evc.accessor("cancelBubble", func(this js.Value) (js.Value, error) { return js.Bool(st(this).stopProp), nil },
		func(this js.Value, v js.Value) error {
			if v.Truthy() {
				st(this).stopProp = true
			}
			return nil
		})
	evc.method("preventDefault", func(call *js.Call) (js.Value, error) {
		if es := st(call.This()); es.cancelable && !es.passiveListener {
			es.defaultPrevented = true
		}
		return js.Undefined, nil
	})
	evc.method("stopPropagation", func(call *js.Call) (js.Value, error) {
		st(call.This()).stopProp = true
		return js.Undefined, nil
	})
	evc.method("stopImmediatePropagation", func(call *js.Call) (js.Value, error) {
		es := st(call.This())
		es.stopProp = true
		es.stopImmediate = true
		return js.Undefined, nil
	})
	evc.method("composedPath", func(call *js.Call) (js.Value, error) {
		path := c.composedPath(st(call.This()))
		for i, v := range path {
			path[i] = c.own(v)
		}
		return c.array(path).Value(), nil
	})
	evc.method("initEvent", func(call *js.Call) (js.Value, error) {
		c.initEventArgs(call, "initEvent", "Event")
		return js.Undefined, nil
	})

	for _, d := range eventClassDefs {
		d := d
		parent := c.classes()[d.parent]
		ctor := func(call *js.Call, this *js.Object) (*js.Object, error) {
			c.constructEvent(call, this, d.name)
			return nil, nil
		}
		if d.name == "TextEvent" {
			ctor = nil // no constructor
		}
		cl := c.defineClass(d.name, parent, ctor)
		if ctor != nil {
			c.requireNew(cl)
		}
		for _, f := range d.fields {
			if f.hidden || f.name == "which" {
				continue
			}
			name := f.name
			floor := d.name == "MouseEvent" && isMouseCoord(name)
			relative := name == "offsetX" || name == "offsetY" || name == "layerX" || name == "layerY"
			isRelated := name == "relatedTarget"
			isSource := name == "source" && (d.name == "CommandEvent" || d.name == "ToggleEvent")
			anyType := f.conv == 'a' // keeps an undefined set on purpose (a message's data)
			cl.getter(name, func(this js.Value) (js.Value, error) {
				es := st(this)
				if isRelated && es.dispatching && !es.relatedTarget.IsUndefined() {
					return c.own(es.relatedTarget), nil
				}
				if relative {
					return js.Number(c.mouseRelative(es, name)), nil
				}
				if isSource {
					// retargeted against the current target (none outside
					// dispatch: the outermost shadow host)
					v, ok := es.fields[name]
					if !ok || !v.IsObject() {
						return js.Null, nil
					}
					ct, _ := asObj(es.currentTarget)
					return c.own(c.retarget(v, ct)), nil
				}
				v, ok := es.fields[name]
				if !ok || (v.IsUndefined() && !anyType) {
					return js.Null, nil
				}
				switch {
				case name == "sourceCapabilities" && v.IsBool():
					// the window's capabilities, as the UA's events have them
					return c.sharedCapabilities(v.Truthy()).Value(), nil
				case name == "button" && !eventIsA(es.class, "PointerEvent") && toNum(v) == -1:
					return js.Int(0), nil // a MouseEvent's "no button" is 0
				}
				if v.IsObject() {
					return c.own(v), nil // view, relatedTarget: in this world
				}
				if floor && es.class != "PointerEvent" {
					// Chrome floors MouseEvent coordinates (PointerEvent
					// keeps the fractions).
					return js.Number(math.Floor(toNum(v))), nil
				}
				return v, nil
			})
		}
		switch d.name {
		case "UIEvent":
			cl.getter("which", func(this js.Value) (js.Value, error) {
				es := st(this)
				switch {
				case eventIsA(es.class, "MouseEvent"):
					return js.Int(int64(uint32(toInt32(nilToNull(es.fields["button"])) + 1))), nil
				case eventIsA(es.class, "KeyboardEvent"):
					return nilToNull(es.fields["keyCode"]), nil
				}
				return nilToNull(es.fields["which"]), nil
			})
		case "MouseEvent", "KeyboardEvent", "TouchEvent":
			if d.name == "MouseEvent" {
				// fromElement and toElement (MSIE): the node the mouse comes
				// from and goes to
				out := func(es *eventState) bool { return es.typ == "mouseout" || es.typ == "mouseleave" }
				target := func(es *eventState) js.Value { return nilToNull(c.own(es.target)) }
				related := func(this js.Value) js.Value {
					es := st(this)
					if es.dispatching && !es.relatedTarget.IsUndefined() {
						return c.own(es.relatedTarget)
					}
					return nilToNull(c.own(es.fields["relatedTarget"]))
				}
				cl.getter("fromElement", func(this js.Value) (js.Value, error) {
					if es := st(this); out(es) {
						return target(es), nil
					}
					return related(this), nil
				})
				cl.getter("toElement", func(this js.Value) (js.Value, error) {
					if es := st(this); !out(es) {
						return target(es), nil
					}
					return related(this), nil
				})
			}
			if d.name != "TouchEvent" { // Chrome's TouchEvent has none
				cl.method("getModifierState", func(call *js.Call) (js.Value, error) {
					return js.Bool(c.modifierState(st(call.This()), call.String(0))), nil
				})
			}
			if d.name == "KeyboardEvent" {
				for i, n := range []string{"DOM_KEY_LOCATION_STANDARD", "DOM_KEY_LOCATION_LEFT", "DOM_KEY_LOCATION_RIGHT", "DOM_KEY_LOCATION_NUMPAD"} {
					cl.constant(n, i)
				}
			}
		case "CustomEvent":
			cl.method("initCustomEvent", func(call *js.Call) (js.Value, error) {
				if es := c.initEventArgs(call, "initCustomEvent", "CustomEvent"); es != nil {
					es.fields["detail"] = nilToNull(call.Arg(3))
				}
				return js.Undefined, nil
			})
		case "WheelEvent":
			cl.getter("wheelDelta", func(this js.Value) (js.Value, error) {
				es := st(this)
				if y := nilToNull(es.fields["wheelDeltaY"]); toNum(y) != 0 {
					return y, nil
				}
				return nilToNull(es.fields["wheelDeltaX"]), nil
			})
			for i, n := range []string{"DOM_DELTA_PIXEL", "DOM_DELTA_LINE", "DOM_DELTA_PAGE"} {
				cl.constant(n, i)
			}
		case "PointerEvent":
			cl.method("getPredictedEvents", func(call *js.Call) (js.Value, error) {
				st(call.This())
				return c.array(nil).Value(), nil
			})
			cl.method("getCoalescedEvents", func(call *js.Call) (js.Value, error) {
				return c.coalescedEvents(st(call.This())), nil
			})
		case "BeforeUnloadEvent":
			cl.accessor("returnValue", func(this js.Value) (js.Value, error) {
				v := st(this).fields["returnValue"]
				if v.IsUndefined() {
					return js.Str(""), nil
				}
				return v, nil
			}, func(this js.Value, v js.Value) error {
				es := st(this)
				es.fields["returnValue"] = js.Str(toStr(v))
				return nil
			})
		}
	}
	c.installLegacyEventInits()
	c.classes()["UIEvent"].getter("pseudoTarget", func(this js.Value) (js.Value, error) {
		st(this)
		return js.Null, nil
	})
	c.installEventExtras()             // events_ui.go
	c.installInputDeviceCapabilities() // input_mouse.go
}

func isMouseCoord(name string) bool {
	for _, n := range mouseCoordFields {
		if n == name {
			return true
		}
	}
	return false
}

// modifierState implements getModifierState(keyArg).
func (c *Context) modifierState(es *eventState, key string) bool {
	b := func(k string) bool { v := es.fields[k]; return !v.IsUndefined() && v.Truthy() }
	switch key {
	case "Control":
		return b("ctrlKey")
	case "Shift":
		return b("shiftKey")
	case "Alt":
		return b("altKey")
	case "Meta":
		return b("metaKey")
	case "Accel":
		return b("ctrlKey") || b("metaKey")
	case "AltGraph", "CapsLock", "Fn", "FnLock", "Hyper", "NumLock", "ScrollLock", "Super", "Symbol", "SymbolLock":
		return b("modifier" + key)
	}
	return false
}

// initEventArgs runs the common part of the legacy init*Event methods: it
// requires the type argument and (unless dispatching) re-initializes the
// event. It returns nil when the call must not change anything.
func (c *Context) initEventArgs(call *js.Call, method, iface string) *eventState {
	es := c.eventState(call.This())
	if call.Len() < 1 {
		c.throwType("Failed to execute '%s' on '%s': 1 argument required, but only 0 present.", method, iface)
	}
	if es.dispatching {
		return nil
	}
	es.typ = call.String(0)
	es.bubbles = call.Bool(1)
	es.cancelable = call.Bool(2)
	es.initialized = true
	es.defaultPrevented, es.stopProp, es.stopImmediate = false, false, false
	es.trusted = false
	es.target = js.Undefined
	return es
}

// installLegacyEventInits defines the init*Event methods of the UI Events
// legacy interfaces; omitted optional arguments take their IDL defaults.
func (c *Context) installLegacyEventInits() {
	opt := func(call *js.Call, i int, def js.Value) js.Value {
		if v := call.Arg(i); !v.IsUndefined() {
			return v
		}
		return def
	}
	boolArg := func(call *js.Call, i int) js.Value { return js.Bool(call.Bool(i)) }
	strArg := func(call *js.Call, i int, def string) js.Value {
		if v := call.Arg(i); !v.IsUndefined() {
			return js.Str(toStr(v))
		}
		return js.Str(def)
	}
	view := func(call *js.Call, i int) js.Value { return nilToNull(opt(call, i, js.Null)) }
	c.classes()["UIEvent"].method("initUIEvent", func(call *js.Call) (js.Value, error) {
		if es := c.initEventArgs(call, "initUIEvent", "UIEvent"); es != nil {
			es.fields["view"] = view(call, 3)
			es.fields["detail"] = js.Int(int64(toInt32(call.Arg(4))))
		}
		return js.Undefined, nil
	})
	c.classes()["MouseEvent"].method("initMouseEvent", func(call *js.Call) (js.Value, error) {
		es := c.initEventArgs(call, "initMouseEvent", "MouseEvent")
		if es == nil {
			return js.Undefined, nil
		}
		es.fields["view"] = view(call, 3)
		es.fields["detail"] = js.Int(int64(toInt32(call.Arg(4))))
		for i, n := range []string{"screenX", "screenY", "clientX", "clientY"} {
			es.fields[n] = js.Int(int64(toInt32(call.Arg(5 + i))))
		}
		for i, n := range []string{"ctrlKey", "altKey", "shiftKey", "metaKey"} {
			es.fields[n] = boolArg(call, 9+i)
		}
		es.fields["button"] = js.Int(int64(int16(toInt32(call.Arg(13)))))
		es.fields["relatedTarget"] = nilToNull(opt(call, 14, js.Null))
		c.deriveMouseCoords(es)
		return js.Undefined, nil
	})
	c.classes()["KeyboardEvent"].method("initKeyboardEvent", func(call *js.Call) (js.Value, error) {
		es := c.initEventArgs(call, "initKeyboardEvent", "KeyboardEvent")
		if es == nil {
			return js.Undefined, nil
		}
		es.fields["view"] = view(call, 3)
		es.fields["key"] = strArg(call, 4, "")
		es.fields["location"] = js.Int(int64(toUint32(call.Arg(5))))
		for i, n := range []string{"ctrlKey", "altKey", "shiftKey", "metaKey"} {
			es.fields[n] = boolArg(call, 6+i)
		}
		return js.Undefined, nil
	})
	c.classes()["CompositionEvent"].method("initCompositionEvent", func(call *js.Call) (js.Value, error) {
		if es := c.initEventArgs(call, "initCompositionEvent", "CompositionEvent"); es != nil {
			es.fields["view"] = view(call, 3)
			es.fields["data"] = strArg(call, 4, "")
		}
		return js.Undefined, nil
	})
	c.classes()["TextEvent"].method("initTextEvent", func(call *js.Call) (js.Value, error) {
		if es := c.initEventArgs(call, "initTextEvent", "TextEvent"); es != nil {
			es.fields["view"] = view(call, 3)
			es.fields["data"] = strArg(call, 4, "undefined")
		}
		return js.Undefined, nil
	})
	c.classes()["MessageEvent"].method("initMessageEvent", func(call *js.Call) (js.Value, error) {
		es := c.initEventArgs(call, "initMessageEvent", "MessageEvent")
		if es == nil {
			return js.Undefined, nil
		}
		es.fields["data"] = nilToNull(opt(call, 3, js.Null))
		es.fields["origin"] = strArg(call, 4, "")
		es.fields["lastEventId"] = strArg(call, 5, "")
		es.fields["source"] = nilToNull(opt(call, 6, js.Null))
		es.fields["ports"] = c.frozenArray(c.sequenceArg(opt(call, 7, js.Undefined), "initMessageEvent", "MessageEvent"))
		return js.Undefined, nil
	})
	c.classes()["StorageEvent"].method("initStorageEvent", func(call *js.Call) (js.Value, error) {
		es := c.initEventArgs(call, "initStorageEvent", "StorageEvent")
		if es == nil {
			return js.Undefined, nil
		}
		nstr := func(i int) js.Value {
			v := call.Arg(i)
			if isNullish(v) {
				return js.Null
			}
			return js.Str(toStr(v))
		}
		es.fields["key"] = nstr(3)
		es.fields["oldValue"] = nstr(4)
		es.fields["newValue"] = nstr(5)
		es.fields["url"] = strArg(call, 6, "")
		es.fields["storageArea"] = nilToNull(opt(call, 7, js.Null))
		return js.Undefined, nil
	})
}

func nilToNull(v js.Value) js.Value {
	if v.IsUndefined() {
		return js.Null
	}
	return v
}

func (c *Context) eventDefaults(class string) map[string]js.Value {
	fields := map[string]js.Value{}
	var chain []string
	for cl := class; cl != "" && cl != "Event"; cl = eventClassParent[cl] {
		chain = append(chain, cl)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, f := range eventFieldsByClass[chain[i]] {
			switch d := f.def.(type) {
			case nil:
				fields[f.name] = js.Null
			case undefinedDefault:
				fields[f.name] = js.Undefined
			default:
				fields[f.name] = toValue(c.realm(), d)
			}
		}
	}
	if eventIsA(class, "MessageEvent") {
		fields["ports"] = c.frozenArray(nil)
	}
	return fields
}

// convertEventMember converts an init dictionary member to its IDL type.
func (c *Context) convertEventMember(class string, f eventField, v js.Value) js.Value {
	finite := func() float64 {
		x := toNum(v)
		if math.IsNaN(x) || math.IsInf(x, 0) {
			c.throwType("Failed to construct '%s': The provided double value is non-finite.", class)
		}
		return x
	}
	switch f.conv {
	case 'b':
		return js.Bool(v.Truthy())
	case 'd':
		return js.Number(finite())
	case 'u':
		return js.Number(toNum(v))
	case 'f':
		return js.Number(float64(float32(finite())))
	case 'l':
		return js.Int(int64(toInt32(v)))
	case 'L':
		return js.Int(int64(toUint32(v)))
	case 'Q':
		x := toNum(v)
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return js.Int(0)
		}
		x = math.Trunc(x)
		if x < 0 {
			x = math.Mod(x, 18446744073709551616) + 18446744073709551616
		}
		return js.Number(x)
	case 's':
		return js.Int(int64(int16(toInt32(v))))
	case 'S':
		return js.Int(int64(uint16(toUint32(v))))
	case 't':
		return js.Str(toStr(v))
	case 'T':
		if v.IsNull() {
			return js.Null
		}
		return js.Str(toStr(v))
	case 'c':
		if v.IsNull() {
			return js.Null
		}
		if o, ok := asObj(v); !ok || c.evr == nil || !c.isCapabilities(o) {
			c.throwType("Failed to construct '%s': Failed to read the '%s' property from 'UIEventInit': Failed to convert value to 'InputDeviceCapabilities'.", class, f.name)
		}
		return v
	case 'o':
		if v.IsNull() {
			return js.Null
		}
		if o, ok := asObj(v); !ok || f.name == "dataTransfer" && !c.isDataTransfer(o) {
			c.throwType("Failed to construct '%s': member %s is not of the expected type.", class, f.name)
		} else if f.name == "source" && (class == "CommandEvent" || class == "ToggleEvent") {
			if n := c.nodeOfObj(o); n == nil || n.Type != html.ElementNode {
				c.throwType("Failed to construct '%s': Failed to read the 'source' property from '%sInit': Failed to convert value to 'Element'.", class, class)
			}
		}
	}
	return v
}

func (c *Context) constructEvent(call *js.Call, this *js.Object, class string) {
	if call.Len() == 0 {
		c.throwType("Failed to construct '%s': 1 argument required, but only 0 present.", class)
	}
	es := &eventState{typ: call.String(0), initialized: true, class: class}
	es.timeStamp = c.now()
	es.fields = c.eventDefaults(class)
	var init *js.Object
	if iv := call.Arg(1); !isNullish(iv) {
		o, ok := asObj(iv)
		if !ok {
			c.throwType("Failed to construct '%s': The provided value is not of type '%sInit'.", class, class)
		}
		init = o
	}
	get := func(k string) js.Value {
		if init == nil {
			return js.Undefined
		}
		v := jsGet(init, k)
		if v.IsUndefined() {
			return js.Undefined
		}
		return v
	}
	if v := get("bubbles"); !v.IsUndefined() {
		es.bubbles = v.Truthy()
	}
	if v := get("cancelable"); !v.IsUndefined() {
		es.cancelable = v.Truthy()
	}
	if v := get("composed"); !v.IsUndefined() {
		es.composed = v.Truthy()
	}
	// Dictionary members are read base dictionary first, each in
	// lexicographic order.
	var chain []string
	for cl := class; cl != "" && cl != "Event"; cl = eventClassParent[cl] {
		chain = append(chain, cl)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		fs := append([]eventField(nil), eventFieldsByClass[chain[i]]...)
		sort.SliceStable(fs, func(a, b int) bool { return fs[a].name < fs[b].name })
		for _, f := range fs {
			if f.conv == 0 {
				continue
			}
			if v := get(f.name); !v.IsUndefined() {
				es.fields[f.name] = c.convertEventMember(class, f, v)
			}
		}
	}
	c.constructEventExtras(class, es, init, get) // events_ui.go
	c.events.Set(this, es)
	c.defineIsTrusted(this)
}

// defineIsTrusted gives an event object its [LegacyUnforgeable] isTrusted.
func (c *Context) defineIsTrusted(o *js.Object) {
	if c.evr != nil && !c.evr.isTrusted.IsUndefined() {
		_ = defineAccessorProp(o, "isTrusted", c.evr.isTrusted, js.Undefined, false, true)
	}
}

// deriveMouseCoords sets the MouseEvent attributes computed from the client
// coordinates; the page's are the same for an event without a view.
func (c *Context) deriveMouseCoords(es *eventState) {
	x, y := nilToNull(es.fields["clientX"]), nilToNull(es.fields["clientY"])
	es.fields["x"], es.fields["y"] = x, y
	es.fields["pageX"], es.fields["pageY"] = x, y
	if v := es.fields["view"]; v.IsObject() {
		sx, sy := c.windowScroll()
		es.fields["pageX"], es.fields["pageY"] = js.Number(toNum(x)+sx), js.Number(toNum(y)+sy)
	}
}

const performanceTick = 100 * time.Microsecond

// now is the current high resolution time (performance.now(), event and
// frame timestamps), in ms since the time origin. As HR-Time's "coarsen
// time" asks of documents that are not cross-origin isolated, it is
// clamped to 100 µs, Chrome's resolution there.
func (c *Context) now() float64 {
	return c.elapsedTime(time.Since(c.timeOrigin))
}

// elapsedTime measures from the coarsened time origin to a coarsened
// instant. Rounding the difference instead gives each iframe a separate
// clock grid and can reverse the order of events across documents.
// Use the monotonic duration so wall-clock adjustments cannot move it.
func (c *Context) elapsedTime(d time.Duration) float64 {
	phase := time.Duration(c.timeOrigin.Nanosecond()) % performanceTick
	return float64((d+phase)/performanceTick) / 10
}

func (c *Context) relativeTime(t time.Time) float64 {
	if t.IsZero() || t.Before(c.timeOrigin) {
		return 0
	}
	return c.elapsedTime(t.Sub(c.timeOrigin))
}

// newEventObject creates a trusted event instance of the given class.
func (c *Context) newEventObject(class, typ string, bubbles, cancelable bool) *js.Object {
	cl := c.classes()[class]
	if cl == nil {
		cl = c.classes()["Event"]
		class = "Event"
	}
	ev := cl.instance()
	c.events.Set(ev, &eventState{typ: typ, bubbles: bubbles, cancelable: cancelable, initialized: true, trusted: true,
		timeStamp: c.now(), fields: c.eventDefaults(class), class: class})
	c.defineIsTrusted(ev)
	return ev
}

func (c *Context) setEventField(ev *js.Object, name string, v any) {
	if es := c.events.Get(ev); es != nil {
		es.fields[name] = toValue(c.realm(), v)
	}
}

func (c *Context) targetOf(this js.Value) *js.Object {
	if isNullish(this) {
		return c.window()
	}
	o, ok := asObj(this)
	if !ok {
		c.throwType("Illegal invocation")
	}
	return o
}

func (c *Context) addEventListener(target *js.Object, typv, fn, options js.Value) {
	typ := toStr(typv)
	c.cvListen(typ)
	c.cssAnimListen(typ)
	l := &listener{typ: typ, fn: fn}
	var signal *js.Object
	passiveSet := false
	switch o := options.Object(); {
	case o != nil:
		get := func(k string) bool { v := jsGet(o, k); return !v.IsUndefined() && v.Truthy() }
		l.capture = get("capture")
		l.once = get("once")
		passiveSet = !jsGet(o, "passive").IsUndefined()
		l.passive = get("passive")
		if sv := jsGet(o, "signal"); !sv.IsUndefined() {
			s, ok := asObj(sv)
			if !ok || jsGet(s, "aborted").IsUndefined() {
				c.throwType("Failed to execute 'addEventListener' on 'EventTarget': Failed to read the 'signal' property from 'AddEventListenerOptions': Failed to convert value to 'AbortSignal'.")
			}
			signal = s
		}
	default:
		if !options.IsUndefined() {
			l.capture = options.Truthy()
		}
	}
	if !passiveSet && c.passiveByDefault(target, typ) {
		l.passive = true
	}
	if isNullish(fn) {
		return
	}
	if _, ok := asObj(fn); !ok {
		c.throwType("Failed to execute 'addEventListener' on 'EventTarget': The callback provided as parameter 2 is not an object.")
	}
	if signal != nil {
		if ab := jsGet(signal, "aborted"); !ab.IsUndefined() && ab.Truthy() {
			return
		}
	}
	for _, ex := range c.listeners.Get(target) {
		if !ex.removed && !ex.handler && ex.typ == typ && ex.capture == l.capture && ex.fn.SameValue(fn) {
			return
		}
	}
	c.listeners.Set(target, append(c.listeners.Get(target), l))
	c.keepListening(target)
	if signal != nil {
		remove := newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
			c.removeListener(target, l)
			return js.Undefined, nil
		})
		c.addEventListener(signal, js.Str("abort"), remove, js.Undefined)
	}
}

func (c *Context) removeEventListener(target *js.Object, typ string, fn, options js.Value) {
	capture := false
	if o, ok := asObj(options); ok {
		if v := jsGet(o, "capture"); !v.IsUndefined() {
			capture = v.Truthy()
		}
	} else if !options.IsUndefined() {
		capture = options.Truthy()
	}
	if isNullish(fn) {
		return
	}
	for _, l := range c.listeners.Get(target) {
		if !l.removed && !l.handler && l.typ == typ && l.capture == capture && l.fn.SameValue(fn) {
			c.removeListener(target, l)
			return
		}
	}
}

func (c *Context) removeListener(target *js.Object, l *listener) {
	l.removed = true
	ls := c.listeners.Get(target)
	for i, x := range ls {
		if x == l {
			c.listeners.Set(target, without(ls, i))
			c.keepListening(target)
			return
		}
	}
}

// keepListening keeps a MediaQueryList alive as long as it has listeners.
func (c *Context) keepListening(target *js.Object) {
	if !c.mediaLists.Get(target) {
		return
	}
	if !c.hasListeners(target, "change") {
		delete(c.listening, target)
		return
	}
	if c.listening == nil {
		c.listening = map[*js.Object]bool{}
	}
	c.listening[target] = true
}

// passiveByDefault reports whether a listener for typ on target is passive
// unless it says otherwise: Chrome's intervention for scroll blocking
// listeners (touchstart, touchmove, wheel, mousewheel) on the window, the
// document, its root and its body.
func (c *Context) passiveByDefault(target *js.Object, typ string) bool {
	switch typ {
	case "touchstart", "touchmove", "wheel", "mousewheel":
	default:
		return false
	}
	if target == c.window() {
		return true
	}
	n := c.nodeOfObj(target)
	return n != nil && c.doc != nil && (n == c.doc || n == documentElement(c.doc) || n == docBody(c.doc))
}

// HasListeners reports whether a target has listeners for typ.
func (c *Context) hasListeners(target *js.Object, typ string) bool {
	for _, l := range c.listeners.Get(target) {
		if l.typ == typ {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Dispatch (DOM §2.9)

// eventParentOf implements "get the parent" of an event target.
func (c *Context) eventParentOf(t *js.Object, es *eventState, first *html.Node) *js.Object {
	if t == c.window() {
		return nil
	}
	n := c.nodeOfObj(t)
	if n == nil {
		return c.eventParents.Get(t) // script-implemented targets (idb.go)
	}
	if slot := c.assignedSlot(n); slot != nil {
		return c.wrap(slot).Object()
	}
	if n.Parent != nil {
		return c.wrap(n.Parent).Object()
	}
	if host := c.shadowHosts.get(n); host != nil {
		if !es.composed && first != nil && rootOf(first) == n {
			return nil
		}
		return c.wrap(host).Object()
	}
	if n == c.doc && es.typ != "load" {
		return c.window()
	}
	return nil
}

// shadowIncludingInclusiveAncestor reports whether a is b or one of its
// shadow-including ancestors.
func (c *Context) shadowIncludingInclusiveAncestor(a, b *html.Node) bool {
	for x := b; x != nil; {
		if x == a {
			return true
		}
		if x.Parent != nil {
			x = x.Parent
		} else {
			x = c.shadowHosts.get(x)
		}
	}
	return false
}

// retarget implements "retarget A against B".
func (c *Context) retarget(a js.Value, b *js.Object) js.Value {
	for {
		ao, ok := asObj(a)
		if !ok {
			return a
		}
		an := c.nodeOfObj(ao)
		if an == nil {
			return a
		}
		root := rootOf(an)
		host := c.shadowHosts.get(root)
		if host == nil {
			return a
		}
		if b != nil {
			if bn := c.nodeOfObj(b); bn != nil && c.shadowIncludingInclusiveAncestor(root, bn) {
				return a
			}
		}
		a = c.wrap(host)
	}
}

func (c *Context) appendEventPath(es *eventState, item, shadowTarget *js.Object, related js.Value, slotInClosed bool) {
	e := evPathEntry{item: item, shadowTarget: shadowTarget, relatedTarget: related, slotInClosed: slotInClosed}
	if n := c.nodeOfObj(item); n != nil {
		root := rootOf(n)
		e.inShadow = c.shadowHosts.get(root) != nil
		e.rootOfClosed = n == root && c.shadowHosts.get(n) != nil && c.shadowModes.get(n) == "closed"
	}
	es.path = append(es.path, e)
}

// dispatch dispatches ev at target and returns false if it was canceled.
func (c *Context) dispatch(target *js.Object, ev *js.Object) bool {
	return c.dispatchOverride(target, ev, nil)
}

// dispatchWithTargetOverride dispatches ev at the window with the legacy
// target override flag: listeners see the document as the event's target
// (HTML fires the window's load event this way).
func (c *Context) dispatchWithTargetOverride(ev *js.Object) bool {
	return c.dispatchOverride(c.window(), ev, c.wrap(c.doc).Object())
}

func (c *Context) dispatchOverride(target *js.Object, ev *js.Object, override *js.Object) bool {
	es := c.events.Get(ev)
	if es == nil || c.disposed {
		return true
	}
	es.dispatching = true
	if es.trusted {
		switch es.typ {
		case "click", "keydown", "keyup", "pointerdown", "pointerup":
			// Show the result at the next frame, even during loading.
			// Continuous pointer movement keeps the usual page turn.
			c.page.discreteInput = true
		}
	}
	if es.timeStamp == 0 {
		es.timeStamp = c.now()
	}
	origTarget := target
	targetNode := c.nodeOfObj(target)
	origRelated := es.fields["relatedTarget"]
	hasRelated := !origRelated.IsUndefined() && !origRelated.IsNull() && !origRelated.IsUndefined()
	var activationTarget *html.Node
	es.path = es.path[:0]
	related := js.Undefined
	if hasRelated {
		related = c.retarget(origRelated, target)
	}
	clearTargets := false
	if !hasRelated || !related.SameValue(target.Value()) || origRelated.SameValue(target.Value()) {
		if override == nil {
			override = target
		}
		c.appendEventPath(es, target, override, related, false)
		isActivation := es.typ == "click" && eventIsA(es.class, "MouseEvent")
		if isActivation && targetNode != nil && c.hasActivationBehavior(targetNode) {
			activationTarget = targetNode
		}
		var slottable *html.Node
		if targetNode != nil && c.assignedSlot(targetNode) != nil {
			slottable = targetNode
		}
		slotInClosed := false
		parent := c.eventParentOf(target, es, targetNode)
		for hops := 0; parent != nil && hops < 4096; hops++ {
			pn := c.nodeOfObj(parent)
			if slottable != nil {
				slottable = nil
				if pn != nil && c.shadowModes.get(rootOf(pn)) == "closed" && c.shadowHosts.get(rootOf(pn)) != nil {
					slotInClosed = true
				}
			}
			if pn != nil && c.assignedSlot(pn) != nil {
				slottable = pn
			}
			if hasRelated {
				related = c.retarget(origRelated, parent)
			}
			tn := c.nodeOfObj(target)
			switch {
			case parent == c.window() || pn == nil ||
				(tn != nil && c.shadowIncludingInclusiveAncestor(rootOf(tn), pn)):
				if isActivation && es.bubbles && activationTarget == nil && pn != nil && c.hasActivationBehavior(pn) {
					activationTarget = pn
				}
				c.appendEventPath(es, parent, nil, related, slotInClosed)
			case hasRelated && parent.Value().SameValue(related):
				parent = nil
			default:
				target = parent
				if isActivation && activationTarget == nil && c.hasActivationBehavior(pn) {
					activationTarget = pn
				}
				c.appendEventPath(es, parent, target, related, slotInClosed)
			}
			if parent != nil {
				parent = c.eventParentOf(parent, es, targetNode)
			}
			slotInClosed = false
		}
		// clearTargets: the last struct with a shadow-adjusted target.
		for i := len(es.path) - 1; i >= 0; i-- {
			if st := es.path[i].shadowTarget; st != nil {
				inShadow := func(v js.Value) bool {
					o, ok := asObj(v)
					if !ok {
						return false
					}
					n := c.nodeOfObj(o)
					return n != nil && c.shadowHosts.get(rootOf(n)) != nil
				}
				clearTargets = inShadow(st.Value()) || inShadow(es.path[i].relatedTarget)
				break
			}
		}
		var restore func()
		checkedChanged := false
		var deferForm *html.Node
		var prevDefer *submitDeferral
		if activationTarget != nil {
			restore, checkedChanged = c.legacyPreActivation(activationTarget)
			if f := c.submitButtonForm(activationTarget); f != nil {
				deferForm, prevDefer = f, c.beginSubmitDeferral(f) // (forms.go)
			}
		}
		for i := len(es.path) - 1; i >= 0; i-- {
			if es.path[i].shadowTarget != nil {
				es.phase = 2
			} else {
				es.phase = 1
			}
			c.invokePath(i, ev, es, true)
		}
		for i := 0; i < len(es.path); i++ {
			if es.path[i].shadowTarget != nil {
				es.phase = 2
			} else {
				if !es.bubbles {
					continue
				}
				es.phase = 3
			}
			c.invokePath(i, ev, es, false)
		}
		defer func() {
			if deferForm != nil {
				// what the click's handlers submit() navigates unless the
				// button's own submission does (forms.go)
				defer func() {
					if d := c.endSubmitDeferral(deferForm, prevDefer); d != nil && !d.superseded && d.last != nil && !c.disposed {
						d.last()
					}
				}()
			}
			if activationTarget == nil || c.disposed {
				return
			}
			if deferForm != nil && !es.defaultPrevented {
				if d := c.hstate().submitDefer.get(deferForm); d != nil {
					d.activating = true
				}
			}
			if !es.defaultPrevented {
				prev := c.clickEvent
				c.clickEvent = es
				c.runActivation(activationTarget, c.nodeOfObj(origTarget), checkedChanged)
				c.clickEvent = prev
			} else if restore != nil {
				restore()
			}
		}()
	}
	es.phase = 0
	es.currentTarget = js.Undefined
	if hasRelated && !es.relatedTarget.IsUndefined() {
		// relatedTarget stays retargeted as the last invoked struct saw it.
		es.fields["relatedTarget"] = es.relatedTarget
	}
	es.relatedTarget = js.Undefined
	es.path = nil
	es.dispatching = false
	es.stopProp = false
	es.stopImmediate = false
	if es.class == "InputEvent" {
		es.targetRanges = nil
	}
	if clearTargets {
		es.target = js.Undefined
		if _, ok := es.fields["relatedTarget"]; ok {
			es.fields["relatedTarget"] = js.Null
		}
	}
	return !es.defaultPrevented
}

// invokePath runs "invoke" for the i-th struct of the event's path.
func (c *Context) invokePath(i int, ev *js.Object, es *eventState, capture bool) {
	for j := i; j >= 0; j-- {
		if st := es.path[j].shadowTarget; st != nil {
			es.target = st.Value()
			break
		}
	}
	es.relatedTarget = es.path[i].relatedTarget
	if es.stopProp {
		return
	}
	c.invokeListeners(es.path[i].item, ev, es, capture)
}

// composedPath implements Event.composedPath().
func (c *Context) composedPath(es *eventState) []js.Value {
	path := es.path
	if !es.dispatching || len(path) == 0 || es.currentTarget.IsUndefined() {
		return nil
	}
	cur := es.currentTarget
	out := []js.Value{cur}
	curIdx, curLevel := 0, 0
	for i := len(path) - 1; i >= 0; i-- {
		if path[i].rootOfClosed {
			curLevel++
		}
		if path[i].item.Value().SameValue(cur) {
			curIdx = i
			break
		}
		if path[i].slotInClosed {
			curLevel--
		}
	}
	level, maxLevel := curLevel, curLevel
	var before []js.Value
	for i := curIdx - 1; i >= 0; i-- {
		if path[i].rootOfClosed {
			level++
		}
		if level <= maxLevel {
			before = append(before, path[i].item.Value())
		}
		if path[i].slotInClosed {
			level--
			if level < maxLevel {
				maxLevel = level
			}
		}
	}
	for i, j := 0, len(before)-1; i < j; i, j = i+1, j-1 {
		before[i], before[j] = before[j], before[i]
	}
	out = append(before, out...)
	level, maxLevel = curLevel, curLevel
	for i := curIdx + 1; i < len(path); i++ {
		if path[i].slotInClosed {
			level++
		}
		if level <= maxLevel {
			out = append(out, path[i].item.Value())
		}
		if path[i].rootOfClosed {
			level--
			if level < maxLevel {
				maxLevel = level
			}
		}
	}
	return out
}

// invokeListeners is "inner invoke": the listeners of t for the phase, in
// registration order (the event handler runs at its registration slot).
func (c *Context) invokeListeners(t *js.Object, ev *js.Object, es *eventState, capture bool) {
	// currentTarget is the dispatching world's object; other worlds read
	// their own (Context.own).
	es.currentTarget = t.Value()
	if len(c.worlds) == 0 {
		c.invokeOwnListeners(t, ev, es, capture)
		return
	}
	// The listeners of every world of the document, each with its own
	// objects for the target and the event: the main world's first.
	for _, w := range c.allWorlds() {
		if wt := c.sameTarget(w, t); wt != nil && w.realmIfMade != nil {
			w.invokeOwnListeners(wt, c.eventIn(w, ev, es), es, capture)
			if es.stopImmediate || c.disposed {
				break
			}
		}
	}
}

// invokeOwnListeners runs the listeners of c's world on t.
func (c *Context) invokeOwnListeners(t *js.Object, ev *js.Object, es *eventState, capture bool) {
	if !capture && c.worldName == "" { // content attribute handlers are the main world's
		c.ensureHandlerSlot(t, es.typ)
	}
	ls := append([]*listener(nil), c.listeners.Get(t)...)
	found := false
	for _, l := range ls {
		if l.removed || l.capture != capture || l.typ != es.typ && !(l.handler && es.legacy && strings.EqualFold(l.typ, es.typ)) {
			continue
		}
		found = true
		if l.handler {
			c.callEventHandler(t, ev, es, l.typ)
		} else {
			if l.once {
				c.removeListener(t, l)
			}
			es.passiveListener = l.passive
			c.callListener(t, ev, l.fn)
			es.passiveListener = false
		}
		if es.stopImmediate || c.disposed {
			return
		}
	}
	// listeners for an event's old name get it where none wait for its own
	if old := prefixedEvents[es.typ]; old != "" && !found && es.trusted {
		typ := es.typ
		es.typ, es.legacy = old, true
		c.invokeOwnListeners(t, ev, es, capture)
		es.typ, es.legacy = typ, false
	}
}

// prefixedEvents are the legacy types of events (DOM §2.9, inner invoke).
var prefixedEvents = map[string]string{
	"animationend":       "webkitAnimationEnd",
	"animationiteration": "webkitAnimationIteration",
	"animationstart":     "webkitAnimationStart",
	"transitionend":      "webkitTransitionEnd",
}

func (c *Context) callListener(t *js.Object, ev *js.Object, fnv js.Value) {
	defer c.enterListener(fnv, ev)() // window.event (frames.go)
	var err error
	if fn, ok := assertFunction(fnv); ok {
		_, err = c.guard(func() (js.Value, error) { return fn(t.Value(), ev.Value()) })
	} else if o, ok := asObj(fnv); ok {
		_, err = c.guard(func() (js.Value, error) {
			h := jsGet(o, "handleEvent")
			fn, ok := assertFunction(h)
			if !ok {
				throwErr(js.TypeError("The 'handleEvent' property of the event listener is not callable."))
			}
			return fn(o.Value(), ev.Value())
		})
	}
	if err != nil {
		c.reportListenerError(err)
	}
}

// callEventHandler runs t's event handler for the event (HTML "the event
// handler processing algorithm").
func (c *Context) callEventHandler(t *js.Object, ev *js.Object, es *eventState, typ string) {
	h := c.eventHandler(t, typ)
	if h.IsUndefined() {
		return
	}
	fn, ok := assertFunction(h)
	if !ok {
		return
	}
	defer c.enterListener(h, ev)()
	var ret js.Value
	var err error
	if es.typ == "error" && t == c.window() && es.class == "ErrorEvent" {
		f := func(k string) js.Value { return nilToNull(es.fields[k]) }
		ret, err = c.guard(func() (js.Value, error) {
			return fn(t.Value(), f("message"), f("filename"), f("lineno"), f("colno"), f("error"))
		})
		if err == nil && !ret.IsUndefined() && ret.StrictEquals(js.Bool(true)) && es.cancelable {
			es.defaultPrevented = true
		}
	} else {
		ret, err = c.guard(func() (js.Value, error) { return fn(t.Value(), ev.Value()) })
		if err == nil && !ret.IsUndefined() {
			// onbeforeunload's callback returns DOMString?: false becomes
			// "false", which cancels only a BeforeUnloadEvent.
			isBeforeUnload := es.typ == "beforeunload"
			if isBeforeUnload && es.class != "BeforeUnloadEvent" {
				// the coerced value is never false: nothing to do
			} else if isBeforeUnload {
				if !ret.IsNull() && !ret.IsUndefined() {
					if es.cancelable {
						es.defaultPrevented = true
					}
					if v := es.fields["returnValue"]; v.IsUndefined() || toStr(v) == "" {
						es.fields["returnValue"] = js.Str(toStr(ret))
					}
				}
			} else if ret.StrictEquals(js.Bool(false)) && es.cancelable {
				es.defaultPrevented = true
			}
		}
	}
	if err != nil {
		c.reportListenerError(err)
	}
}

func (c *Context) reportListenerError(err error) {
	if _, ok := err.(*js.InterruptedError); ok {
		// Propagate interrupts by re-panicking so the outer script stops too.
		throwErr(err)
	}
	c.reportException(err)
}

// dispatchSimple fires a trusted, plain Event.
func (c *Context) dispatchSimple(target js.Value, typ string, bubbles, cancelable bool) bool {
	t, ok := asObj(target)
	if !ok || c.realmIfMade == nil {
		return true
	}
	return c.dispatch(t, c.newEventObject("Event", typ, bubbles, cancelable))
}

// dispatchErrorEventAt fires an ErrorEvent at the window for an uncaught
// exception at file:line:col. It reports whether the event was not canceled
// (the error then goes to the console).
func (c *Context) dispatchErrorEventAt(msg string, errVal js.Value, file string, line, col int) bool {
	if c.realmIfMade == nil || c.windowIfMade == nil {
		return true
	}
	if file == "" && line == 0 {
		file = c.url.String() // nowhere better (an unnamed script's errors say "")
	}
	// An exception thrown inside onerror must not reenter the same
	// handler. In a dedicated worker it still reaches the owner.
	if !c.inErrorDispatch {
		c.inErrorDispatch = true
		defer func() { c.inErrorDispatch = false }()
		ev := c.newEventObject("ErrorEvent", "error", false, true)
		c.setEventField(ev, "message", "Uncaught "+msg)
		c.setEventField(ev, "error", errVal)
		c.setEventField(ev, "filename", file)
		c.setEventField(ev, "lineno", line)
		c.setEventField(ev, "colno", col)
		if !c.dispatch(c.window(), ev) {
			return false
		}
	}
	if c.worker != nil {
		c.worker.uncaughtError(msg, file, line, col)
	}
	return true
}

var errorPosRe = regexp.MustCompile(`(?m)(?:at |^)(?:[^\s(]* \()?((?:https?|file|data|blob|about):[^\s()]*?|[^\s():]+):(\d+):(\d+)`)

// errorPosition extracts the first file:line:col of an exception's stack
// or a compile error's message. The top frame of eval code reads
// "eval (eval at f (url:1:2), <anonymous>:1:6)": its position is the last
// one. An unnamed script (<anonymous>) has the file name "".
func errorPosition(s string) (string, int, int) {
	if i := strings.Index(s, "    at "); i >= 0 {
		frame, _, _ := strings.Cut(s[i+7:], "\n")
		if strings.Contains(frame, "(eval at ") && strings.HasSuffix(frame, ")") {
			if j := strings.LastIndex(frame, ", "); j >= 0 {
				s = "at " + frame[j+2:len(frame)-1]
			}
		}
	}
	m := errorPosRe.FindStringSubmatch(s)
	if m == nil {
		return "", 0, 0
	}
	line, _ := strconv.Atoi(m[2])
	col, _ := strconv.Atoi(m[3])
	file := m[1]
	if file == "<anonymous>" {
		file = ""
	}
	return file, line, col
}

var gojaPropRe = regexp.MustCompile(`^Cannot read property '(.*)' of (undefined|null)(?: or null)?$`)

// v8Message rewrites goja's wording of common TypeErrors the way V8 puts
// them (pages and tests match on these).
func v8Message(m string) string {
	if g := gojaPropRe.FindStringSubmatch(m); g != nil {
		return "Cannot read properties of " + g[2] + " (reading '" + g[1] + "')"
	}
	return m
}

// ---------------------------------------------------------------------------
// Event handler IDL attributes (onclick, onload, ...)

var touchEventHandlers = []string{"touchstart", "touchmove", "touchend", "touchcancel"}

var globalEventHandlers = strings.Fields(`abort auxclick beforeinput beforematch beforetoggle blur cancel canplay
canplaythrough change click close contextlost contextmenu contextrestored copy cuechange cut dblclick drag dragend
dragenter dragleave dragover dragstart drop durationchange emptied ended error focus formdata input invalid keydown
keypress keyup load loadeddata loadedmetadata loadstart mousedown mouseenter mouseleave mousemove mouseout mouseover
mouseup paste pause play playing progress ratechange reset resize scroll scrollend securitypolicyviolation seeked
seeking select slotchange stalled submit suspend timeupdate toggle volumechange waiting wheel animationstart
animationiteration animationend animationcancel transitionrun transitionstart transitionend transitioncancel
pointerover pointerenter pointerdown pointermove pointerup pointercancel pointerout pointerleave gotpointercapture
lostpointercapture selectstart selectionchange beforexrselect contentvisibilityautostatechange mousewheel
pointerrawupdate scrollsnapchange scrollsnapchanging webkitanimationend webkitanimationiteration
webkitanimationstart webkittransitionend command installresult`)

// elementEventHandlers are the onX attributes Chrome has on Element (all
// elements) rather than on HTMLElement, SVGElement and MathMLElement;
// documentEventHandlers are the Document's own besides the global ones.
var (
	elementEventHandlers = strings.Fields(`search beforecopy beforecut beforepaste fullscreenchange fullscreenerror
webkitfullscreenchange webkitfullscreenerror`)
	documentEventHandlers = strings.Fields(`readystatechange visibilitychange pointerlockchange pointerlockerror
freeze resume prerenderingchange`)
)

// windowEventHandlers are the WindowEventHandlers of Window, <body> and
// <frameset>.
var windowEventHandlers = strings.Fields(`afterprint beforeprint beforeunload hashchange languagechange message
messageerror offline online pagehide pageshow popstate rejectionhandled storage unhandledrejection unload`)

// windowHandlerNames lists the onX attributes of Window: GlobalEventHandlers
// except the DocumentAndElementEventHandlers (copy, cut, paste), the
// WindowEventHandlers, and Chrome's window-only ones.
func windowHandlerNames() []string {
	var out []string
	for _, n := range globalEventHandlers {
		if n != "copy" && n != "cut" && n != "paste" {
			out = append(out, n)
		}
	}
	return append(append(out, windowEventHandlers...), chromeWindowHandlers...)
}

// chromeWindowHandlers are the window-only onX attributes Chrome adds.
var chromeWindowHandlers = strings.Fields(`pagereveal pageswap appinstalled beforeinstallprompt devicemotion
deviceorientation deviceorientationabsolute gamepadconnected gamepaddisconnected search`)

// body/frameset event handler attributes that map to the window.
var bodyForwarded = map[string]bool{"blur": true, "error": true, "focus": true, "load": true, "resize": true, "scroll": true}

func (c *Context) defineHandlerProps(obj *js.Object, names []string) {
	props := make([]handlerProp, len(names))
	for i, name := range names {
		props[i] = handlerProp{c, obj, name}
		obj.DefineLazyGetter("on"+name, &props[i], js.Enumerable|js.Configurable)
	}
}

// handlerProp is the onX attribute of an event type on obj.
type handlerProp struct {
	c   *Context
	obj *js.Object
	typ string
}

// MakeAccessor implements js.AccessorMaker.
func (h *handlerProp) MakeAccessor() (get, set js.Func) {
	return accessorFuncs(h.c.realm(), h.get, h.set)
}

func (h *handlerProp) get(this js.Value) (js.Value, error) {
	c, typ := h.c, h.typ
	if v, ok := c.forwardGet(this, "on"+typ); ok { // another realm's object (membrane.go)
		return v, nil
	}
	t, ok := c.handlerReceiver(this, h.obj)
	if !ok {
		if lenientThisHandlers[typ] {
			return js.Undefined, nil
		}
		return js.Undefined, js.TypeError("Illegal invocation")
	}
	if w, ok := c.reflectingWindow(t, typ); ok { // <body>'s window-reflecting handlers
		if w == nil {
			return js.Null, nil
		}
		t = w
	}
	if h := c.eventHandler(t, typ); !h.IsUndefined() {
		return h, nil
	}
	return js.Null, nil
}

func (h *handlerProp) set(this js.Value, v js.Value) error {
	c, typ := h.c, h.typ
	if c.forwardSet(this, "on"+typ, v) {
		return nil
	}
	t, ok := c.handlerReceiver(this, h.obj)
	if !ok {
		if lenientThisHandlers[typ] {
			return nil
		}
		return js.TypeError("Illegal invocation")
	}
	if w, ok := c.reflectingWindow(t, typ); ok {
		if w == nil {
			return nil
		}
		t = w
	}
	c.setEventHandler(t, typ, v)
	return nil
}

// lenientThisHandlers are the handler attributes Chrome declares
// [LegacyLenientThis]: on a wrong receiver they read as undefined and
// ignore writes instead of throwing.
var lenientThisHandlers = map[string]bool{"mouseenter": true, "mouseleave": true, "readystatechange": true}

// handlerReceiver is WebIDL's receiver check for an onX attribute defined
// on obj: the receiver must be a platform object (or the global object)
// inheriting from obj; an undefined or null receiver stands for the window
// when obj is one of its. Anything else is an "Illegal invocation".
func (c *Context) handlerReceiver(this js.Value, obj *js.Object) (*js.Object, bool) {
	t, ok := asObj(this)
	if !ok {
		if (this.IsUndefined() || this.IsNull()) && c.windowIfMade != nil && inheritsFrom(c.window(), obj) {
			return c.window(), true
		}
		return nil, false
	}
	if f := c.page.proxyFrames.Get(t); f != nil && f.ctx != nil && f.ctx.hasRealm() {
		t = f.ctx.window()
	}
	if t.Class() == nil && c.page.globals[t] == nil {
		return nil, false
	}
	return t, inheritsFrom(t, obj)
}

// inheritsFrom reports whether p is o or on o's prototype chain (read
// without running proxy traps).
func inheritsFrom(o, p *js.Object) bool {
	for i := 0; o != nil && i < 64; i, o = i+1, o.PeekProto() {
		if o == p {
			return true
		}
	}
	return false
}

// handlerSlot returns t's event handler listener entry for typ, if any.
func (c *Context) handlerSlot(t *js.Object, typ string) *listener {
	for _, l := range c.listeners.Get(t) {
		if l.handler && !l.removed && l.typ == typ {
			return l
		}
	}
	return nil
}

// activateHandler registers t's event handler listener for typ (once: it
// keeps its place when the handler changes).
func (c *Context) activateHandler(t *js.Object, typ string, front bool) {
	if c.handlerSlot(t, typ) != nil {
		return
	}
	c.cssAnimListen(typ)
	l := &listener{typ: typ, handler: true}
	if front {
		c.listeners.Set(t, append([]*listener{l}, c.listeners.Get(t)...))
	} else {
		c.listeners.Set(t, append(c.listeners.Get(t), l))
	}
	c.keepListening(t)
}

func (c *Context) deactivateHandler(t *js.Object, typ string) {
	if l := c.handlerSlot(t, typ); l != nil {
		c.removeListener(t, l)
	}
}

// ensureHandlerSlot registers the listener of a handler set by a content
// attribute the parser created (it precedes any script-added listener).
func (c *Context) ensureHandlerSlot(t *js.Object, typ string) {
	if c.handlerSlot(t, typ) != nil {
		return
	}
	if m := c.handlerProps.Get(t); m != nil {
		if _, ok := m[typ]; ok {
			return
		}
	}
	if !c.eventHandler(t, typ).IsUndefined() {
		c.activateHandler(t, typ, true)
	}
}

func (c *Context) setEventHandler(t *js.Object, typ string, v js.Value) {
	c.cvListen(typ)
	m := c.handlerProps.Get(t)
	if m == nil {
		m = map[string]js.Value{}
		c.handlerProps.Set(t, m)
	}
	if v.Object() == nil {
		v = js.Undefined // (an object that can't be called is kept, and does nothing)
	}
	if v.IsUndefined() {
		c.deactivateHandler(t, typ)
	} else {
		c.activateHandler(t, typ, false)
	}
	m[typ] = v
	if t == c.window() {
		return
	}
	// Setting the property hides the content attribute's handler.
	if n := c.nodeOfObj(t); n != nil {
		if hc := c.handlerCache.get(n); hc != nil {
			delete(hc, typ)
		}
	}
}

// eventAttrChanged is the attribute change steps for event handler content
// attributes (called by setAttribute/removeAttribute).
func (c *Context) eventAttrChanged(n *html.Node, name string) {
	if c.evr == nil || len(name) < 3 || !strings.HasPrefix(name, "on") || n.Type != html.ElementNode {
		return
	}
	typ := name[2:]
	_, present := getAttr(n, name)
	var t *js.Object
	if isTag(n, "body", "frameset") && (bodyForwarded[typ] || isWindowHandler(typ)) {
		if c.ownerDocument(n) != c.doc {
			return
		}
		t = c.window()
		if present {
			c.evr.windowAttr[typ] = n
		} else if c.evr.windowAttr[typ] == n {
			delete(c.evr.windowAttr, typ)
		}
	} else {
		w := c.wrapper(n)
		if w == nil {
			return // no listeners yet: ensureHandlerSlot places it first
		}
		t = w
	}
	if m := c.handlerProps.Get(t); m != nil {
		delete(m, typ)
	}
	if present {
		c.activateHandler(t, typ, false)
	} else {
		c.deactivateHandler(t, typ)
	}
}

// eventHandler returns the effective handler function for target and type.
func (c *Context) eventHandler(t *js.Object, typ string) js.Value {
	if m := c.handlerProps.Get(t); m != nil {
		if v, ok := m[typ]; ok {
			return v
		}
	}
	n := c.nodeOfObj(t)
	if t == c.window() {
		// <body onload=...> sets the window's handler.
		if !bodyForwarded[typ] && !isWindowHandler(typ) {
			return js.Undefined
		}
		if e := c.evr.windowAttr[typ]; e != nil && hasAttr(e, "on"+typ) {
			n = e
		} else if body := docBody(c.doc); body != nil {
			n = body
		} else {
			return js.Undefined
		}
	} else if n != nil && isTag(n, "body", "frameset") && (bodyForwarded[typ] || isWindowHandler(typ)) {
		return js.Undefined
	}
	if n == nil || n.Type != html.ElementNode {
		return js.Undefined
	}
	code, ok := getAttr(n, "on"+typ)
	if !ok {
		return js.Undefined
	}
	hc := c.handlerCache.get(n)
	if hc == nil {
		hc = map[string]js.Value{}
		c.handlerCache.set(n, hc)
	}
	key := typ + "\x00" + code
	if v, ok := hc[key]; ok {
		return v
	}
	if c.scriptsSandboxed("script execution") || !c.inlineAllowed(inlineCode{directive: "script-src-attr",
		refused: "execute inline event handler", src: code, node: n}) {
		hc[key] = js.Undefined
		return js.Undefined
	}
	params := "event"
	if t == c.window() && typ == "error" {
		params = "event, source, lineno, colno, error"
	}
	// Chrome names handlers of the markup after the document and places
	// their code where the start tag ends; others are unnamed.
	name, line, col := "", 0, 0
	if p, ok := c.handlerPos.lookup(n); ok {
		name, line, col = c.url.String(), p[0], p[1]
	}
	// The properties of the element, its form and its document are in the
	// handler's scope, but not in that of the window's (<body onload>).
	var scope []*js.Object
	if t != c.window() {
		scope = append(scope, c.wrap(c.ownerDocument(n)).Object())
		if f := c.formOwner(n); f != nil && (isFormControl(n) || isTag(n, "output", "object", "img") || c.isFACE(n)) {
			scope = append(scope, c.wrap(f).Object())
		}
		scope = append(scope, t)
	}
	fn, err := c.realm().CompileHandler(name, "on"+typ, params, code, line, col, scope...)
	if err != nil {
		c.reportException(err)
		hc[key] = js.Undefined
		return js.Undefined
	}
	hc[key] = fn
	return fn
}

func isWindowHandler(typ string) bool {
	for _, w := range windowEventHandlers {
		if w == typ {
			return true
		}
	}
	return false
}

// fireHistoryEvents fires popstate at the window (synchronously) and, when
// the fragment changed, queues a task firing hashchange (HTML "update
// document for history step application").
func (c *Context) fireHistoryEvents(state js.Value, oldURL, newURL string, fragmentChanged bool) {
	if state.IsUndefined() {
		state = js.Null
	}
	ev := c.newEventObject("PopStateEvent", "popstate", false, false)
	c.setEventField(ev, "state", state)
	c.dispatch(c.window(), ev)
	if !fragmentChanged || c.disposed {
		return
	}
	c.queueTask(0, func() {
		hc := c.newEventObject("HashChangeEvent", "hashchange", false, false)
		c.setEventField(hc, "oldURL", oldURL)
		c.setEventField(hc, "newURL", newURL)
		c.dispatch(c.window(), hc)
	})
}

// markRejectionOutstanding records a promise reported by unhandledrejection.
func (c *Context) markRejectionOutstanding(p *js.Object) {
	c.evr.outstanding.Set(p, true)
}

// rejectionHandled queues rejectionhandled for a promise that got a handler
// after it was reported unhandled.
func (c *Context) rejectionHandled(p *js.Object) {
	if c.evr == nil || !c.evr.outstanding.Get(p) {
		return
	}
	c.evr.outstanding.Delete(p)
	reason := promiseResult(p)
	c.queueTask(0, func() {
		ev := c.newEventObject("PromiseRejectionEvent", "rejectionhandled", false, false)
		c.setEventField(ev, "promise", p)
		c.setEventField(ev, "reason", reason)
		c.dispatch(c.window(), ev)
	})
}

// requireNew replaces a class's native constructor by one that throws when
// called without new (goja's native constructors can't tell a call from a
// construct: both get a nil NewTarget).
func (c *Context) requireNew(cl *class) {
	// Host class constructors throw when called without new (defineClass's
	// ClassSpec.Call); nothing to wrap.
}

// callerPosition returns the script position of the innermost page script
// on the JS call stack (e.g. the caller of a native function).
func (c *Context) callerPosition() (string, int, int) {
	if c.evr.stackHelper == nil {
		f, err := c.realm().RunScript("", `(function () { return new Error().stack; })`)
		if err != nil {
			return "", 0, 0
		}
		c.evr.stackHelper, _ = assertFunction(f)
	}
	v, err := c.evr.stackHelper(js.Undefined)
	if err != nil || v.IsUndefined() {
		return "", 0, 0
	}
	for _, line := range strings.Split(toStr(v), "\n") {
		file, l, col := errorPosition(line)
		if l == 0 || !strings.Contains(file, ":") || strings.HasPrefix(file, "scout:") {
			continue
		}
		return file, l, col
	}
	return "", 0, 0
}

// reportErrorValue implements self.reportError(e): report the exception at
// the global object, located where the error was created (an Error's
// stack) or else at the call.
func (c *Context) reportErrorValue(v js.Value) {
	msg := toStr(v)
	text := msg
	file, line, col := "", 0, 0
	if o, ok := asObj(v); ok {
		if m := jsGet(o, "message"); !m.IsUndefined() {
			msg = toStr(m)
			name := "Error"
			if n := jsGet(o, "name"); !n.IsUndefined() {
				name = toStr(n)
			}
			text = name + ": " + msg
		}
		if st := jsGet(o, "stack"); !st.IsUndefined() {
			file, line, col = errorPosition(toStr(st))
		}
	}
	if line == 0 {
		file, line, col = c.callerPosition()
	}
	if c.dispatchErrorEventAt(text, v, file, line, col) {
		c.page.emit(ExceptionEvent{Context: c, Message: msg, Value: v})
	}
}

// isDataTransfer reports whether o is a DataTransfer of this realm.
func (c *Context) isDataTransfer(o *js.Object) bool {
	cls, ok := asObj(jsGet(c.realm().Global(), "DataTransfer"))
	if !ok {
		return true
	}
	proto, ok := asObj(jsGet(cls, "prototype"))
	if !ok {
		return true
	}
	for p := protoOf(o); p != nil; p = protoOf(p) {
		if p == proto {
			return true
		}
	}
	return false
}
