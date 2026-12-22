package webdriver

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
)

// bidiSerializer implements WebDriver BiDi's "serialize as a remote value"
// in Go, so that serializing a result or a console argument is invisible to
// the page: it calls no page-replaceable built-in (Map.prototype.get,
// Object.keys, iterators, DOM getters) and no Proxy trap. Like Chrome, it
// reads object properties with [[Get]] (the spec's EnumerableOwnProperties),
// so getters of ordinary objects and arrays do run.
type bidiSerializer struct {
	ss      *Session
	c       *browser.Context
	re      *realm
	shadow  string
	ownRoot bool
	seen    map[*js.Object]map[string]any
	ids     int
}

// serialize converts v to a remote value; with ownership "root" the value
// gets a handle in realm re. It runs on the page loop.
func (ss *Session) serialize(c *browser.Context, re *realm, v js.Value, o serOpts, ownership string) (map[string]any, error) {
	s := &bidiSerializer{ss: ss, c: c, re: re, shadow: o.shadow, ownRoot: ownership == "root",
		seen: map[*js.Object]map[string]any{}}
	return s.value(v, o.maxObj, o.maxDom, true)
}

func (s *bidiSerializer) handle(v js.Value) string {
	id := newID()
	s.ss.mu.Lock()
	s.re.handles[id] = v
	s.ss.mu.Unlock()
	return id
}

// deeper returns the next depth (< 0 is unlimited) and whether children
// are serialized at this one.
func deeper(d int) (int, bool) {
	if d < 0 {
		return d, true
	}
	return d - 1, d > 0
}

func (s *bidiSerializer) value(v js.Value, objDepth, domDepth int, root bool) (map[string]any, error) {
	switch v.Kind() {
	case js.KindUndefined:
		return map[string]any{"type": "undefined"}, nil
	case js.KindNull:
		return map[string]any{"type": "null"}, nil
	case js.KindString:
		str, _ := v.AsString()
		return map[string]any{"type": "string", "value": str}, nil
	case js.KindBool:
		return map[string]any{"type": "boolean", "value": v.BoolValue()}, nil
	case js.KindNumber:
		return map[string]any{"type": "number", "value": bidiNumber(v.Float())}, nil
	case js.KindBigInt:
		return map[string]any{"type": "bigint", "value": v.String()}, nil
	case js.KindSymbol:
		rec := map[string]any{"type": "symbol"}
		if root && s.ownRoot {
			rec["handle"] = s.handle(v)
		}
		return rec, nil
	}
	o := v.Object()
	if o == nil {
		return map[string]any{"type": "undefined"}, nil
	}
	if prev := s.seen[o]; prev != nil {
		id, ok := prev["internalId"].(string)
		if !ok {
			s.ids++
			id = strconv.Itoa(s.ids)
			prev["internalId"] = id
		}
		return map[string]any{"type": prev["type"], "internalId": id}, nil
	}
	rec := map[string]any{"type": "object"}
	s.seen[o] = rec
	if root && s.ownRoot {
		rec["handle"] = s.handle(v)
	}
	if o.IsCallable() {
		rec["type"] = "function"
		return rec, nil
	}
	if o.IsProxy() {
		rec["type"] = "proxy"
		return rec, nil
	}
	if f := s.c.WindowFrame(v); !f.IsZero() {
		rec["type"] = "window"
		rec["value"] = map[string]any{"context": s.ss.idOf(f)}
		return rec, nil
	}
	if n := s.c.NodeOf(v); n != nil {
		return rec, s.node(n, rec, domDepth)
	}
	next, more := deeper(objDepth)
	list := func(items []js.Value) ([]any, error) {
		out := make([]any, 0, len(items))
		for _, x := range items {
			sv, err := s.value(x, next, domDepth, false)
			if err != nil {
				return nil, err
			}
			out = append(out, sv)
		}
		return out, nil
	}
	switch cls := o.ClassName(); {
	case o.IsArray():
		rec["type"] = "array"
		if more {
			n, _ := o.PeekLength()
			items := make([]js.Value, 0, n)
			for i := 0; i < n; i++ {
				x, err := o.GetIndex(i)
				if err != nil {
					return nil, err
				}
				items = append(items, x)
			}
			out, err := list(items)
			if err != nil {
				return nil, err
			}
			rec["value"] = out
		}
	case cls == "RegExp":
		src, flags, _ := o.RegExpSource()
		rec["type"] = "regexp"
		rec["value"] = map[string]any{"pattern": src, "flags": flags}
	case cls == "Date":
		t, _ := o.DateValue()
		rec["type"] = "date"
		rec["value"] = isoDate(t)
	case cls == "Map" || cls == "Set":
		keys, vals, _ := o.PeekEntries()
		rec["type"] = map[string]string{"Map": "map", "Set": "set"}[cls]
		if !more {
			break
		}
		if cls == "Set" {
			out, err := list(keys)
			if err != nil {
				return nil, err
			}
			rec["value"] = out
			break
		}
		out := make([]any, 0, len(keys))
		for i, k := range keys {
			var key any
			if str, ok := k.AsString(); ok {
				key = str
			} else {
				sk, err := s.value(k, next, domDepth, false)
				if err != nil {
					return nil, err
				}
				key = sk
			}
			sv, err := s.value(vals[i], next, domDepth, false)
			if err != nil {
				return nil, err
			}
			out = append(out, []any{key, sv})
		}
		rec["value"] = out
	case o.IsTypedArray():
		rec["type"] = "typedarray"
	case o.IsGenerator():
		rec["type"] = "generator"
	case simpleRemoteTypes[cls] != "":
		rec["type"] = simpleRemoteTypes[cls]
		if (rec["type"] == "nodelist" || rec["type"] == "htmlcollection") && more {
			var items []js.Value
			for i := 0; ; i++ {
				x, acc, ok := o.PeekOwn(strconv.Itoa(i))
				if !ok || acc {
					break
				}
				items = append(items, x)
			}
			out, err := list(items)
			if err != nil {
				return nil, err
			}
			rec["value"] = out
		}
	case more:
		keys := o.PeekKeys()
		out := make([]any, 0, len(keys))
		for _, k := range keys {
			x, err := o.Get(k)
			if err != nil {
				return nil, err
			}
			sv, err := s.value(x, next, domDepth, false)
			if err != nil {
				return nil, err
			}
			out = append(out, []any{k, sv})
		}
		rec["value"] = out
	}
	return rec, nil
}

var simpleRemoteTypes = map[string]string{
	"Promise": "promise", "WeakMap": "weakmap", "WeakSet": "weakset", "ArrayBuffer": "arraybuffer",
	"SharedArrayBuffer": "arraybuffer", "Error": "error",
	"NodeList": "nodelist", "RadioNodeList": "nodelist", "HTMLCollection": "htmlcollection",
	"HTMLAllCollection": "htmlcollection", "HTMLFormControlsCollection": "htmlcollection",
	"HTMLOptionsCollection": "htmlcollection",
}

// node serializes a DOM node from the document tree itself.
func (s *bidiSerializer) node(n *html.Node, rec map[string]any, domDepth int) error {
	in := s.c.NodeInfo(n)
	rec["type"] = "node"
	rec["sharedId"] = s.ss.ref(s.c, n, in.Host != nil)
	val := map[string]any{"nodeType": in.Type, "childNodeCount": len(in.Children)}
	switch {
	case in.Type == 1:
		val["localName"] = in.LocalName
		if in.NamespaceURI != "" {
			val["namespaceURI"] = in.NamespaceURI
		} else {
			val["namespaceURI"] = nil
		}
		attrs := map[string]any{}
		for _, a := range in.Attrs {
			attrs[a[0]] = a[1]
		}
		val["attributes"] = attrs
		// The shadow root is always referenced; includeShadowTree only
		// decides whether its children are serialized.
		val["shadowRoot"] = nil
		if in.ShadowRoot != nil {
			d := domDepth
			if d > 0 {
				d--
			}
			sr, err := s.value(s.c.Wrap(in.ShadowRoot), -1, d, false)
			if err != nil {
				return err
			}
			val["shadowRoot"] = sr
		}
	case in.Type == 11 && in.Host != nil:
		val["mode"] = in.Mode
	case in.Type != 9 && in.Type != 10:
		if in.HasValue {
			val["nodeValue"] = in.Value
		} else {
			val["nodeValue"] = nil
		}
	}
	hidden := in.Host != nil && !(s.shadow == "all" || (s.shadow == "open" && in.Mode == "open"))
	if next, more := deeper(domDepth); more && !hidden {
		out := make([]any, 0, len(in.Children))
		for _, ch := range in.Children {
			sv, err := s.value(s.c.Wrap(ch), -1, next, false)
			if err != nil {
				return err
			}
			out = append(out, sv)
		}
		val["children"] = out
	}
	rec["value"] = val
	return nil
}

func bidiNumber(x float64) any {
	switch {
	case x != x:
		return "NaN"
	case x == 0 && math.Signbit(x):
		return "-0"
	case math.IsInf(x, 1):
		return "Infinity"
	case math.IsInf(x, -1):
		return "-Infinity"
	}
	return x
}

// isoDate formats a time value as Date.prototype.toISOString does.
func isoDate(t float64) string {
	if t != t {
		return "Invalid Date"
	}
	ms := int64(t)
	tm := time.UnixMilli(ms).UTC()
	y := tm.Year()
	ys := fmt.Sprintf("%04d", y)
	if y < 0 || y > 9999 {
		sign := "+"
		if y < 0 {
			sign, y = "-", -y
		}
		ys = fmt.Sprintf("%s%06d", sign, y)
	}
	return ys + tm.Format("-01-02T15:04:05.000Z")
}

// deserialize converts local values to JS values in document c (realm re).
// Like serialize, it calls nothing the page can replace: objects are built
// with CreateDataProperty, maps and sets from their entries.
func (ss *Session) deserialize(c *browser.Context, re *realm, raws ...jsontext.Value) ([]js.Value, error) {
	out := make([]js.Value, 0, len(raws))
	for _, raw := range raws {
		var x any
		if err := json.Unmarshal(raw, &x, wire.Decode); err != nil {
			return nil, errorf(errInvalidArgument, "invalid local value: %v", err)
		}
		v, err := ss.localValue(c, re, x)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (ss *Session) localValue(c *browser.Context, re *realm, x any) (js.Value, error) {
	bad := func(what string) (js.Value, error) {
		return js.Undefined, errorf(errInvalidArgument, "invalid local value: %s", what)
	}
	m, ok := x.(map[string]any)
	if !ok {
		return bad("a local value must be an object")
	}
	// a node's shared id works in every realm of its document, a handle in
	// its own realm only
	if sid, ok := m["sharedId"]; ok {
		id, _ := sid.(string)
		n, err := ss.sharedNode(c, id)
		if err != nil {
			return js.Undefined, err
		}
		return c.Wrap(n), nil
	}
	if h, ok := m["handle"]; ok {
		id, _ := h.(string)
		ss.mu.Lock()
		v, ok := re.handles[id]
		ss.mu.Unlock()
		if !ok {
			return js.Undefined, errorf(errNoSuchHandle, "no such handle: %v", h)
		}
		return v, nil
	}
	vm := c.VM()
	v := m["value"]
	list := func(what string) ([]js.Value, error) {
		items, ok := v.([]any)
		if !ok {
			_, err := bad(what)
			return nil, err
		}
		out := make([]js.Value, 0, len(items))
		for _, it := range items {
			jv, err := ss.localValue(c, re, it)
			if err != nil {
				return nil, err
			}
			out = append(out, jv)
		}
		return out, nil
	}
	typ, _ := m["type"].(string)
	switch typ {
	case "undefined":
		return js.Undefined, nil
	case "null":
		return js.Null, nil
	case "string":
		s, ok := v.(string)
		if !ok {
			return bad("string value")
		}
		return js.Str(s), nil
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return bad("boolean value")
		}
		return js.Bool(b), nil
	case "number":
		switch n := v.(type) {
		case float64:
			return js.Number(n), nil
		case string:
			switch n {
			case "NaN":
				return js.Number(math.NaN()), nil
			case "-0":
				return js.Number(math.Copysign(0, -1)), nil
			case "Infinity":
				return js.Number(math.Inf(1)), nil
			case "-Infinity":
				return js.Number(math.Inf(-1)), nil
			}
		}
		return bad("number value")
	case "bigint":
		s, _ := v.(string)
		b, ok := js.ParseBigInt(s)
		if !ok {
			return bad("bigint value")
		}
		return b, nil
	case "array":
		items, err := list("array value")
		if err != nil {
			return js.Undefined, err
		}
		return vm.NewArrayOf(items).Value(), nil
	case "set":
		items, err := list("set value")
		if err != nil {
			return js.Undefined, err
		}
		return vm.NewSet(items).Value(), nil
	case "object", "map":
		pairs, ok := v.([]any)
		if !ok {
			return bad(typ + " value")
		}
		var keys, vals []js.Value
		var names []string
		for _, p := range pairs {
			kv, ok := p.([]any)
			if !ok || len(kv) != 2 {
				return bad("key-value pairs")
			}
			var k js.Value
			if s, ok := kv[0].(string); ok {
				k = js.Str(s)
			} else {
				var err error
				if k, err = ss.localValue(c, re, kv[0]); err != nil {
					return js.Undefined, err
				}
			}
			val, err := ss.localValue(c, re, kv[1])
			if err != nil {
				return js.Undefined, err
			}
			keys, vals = append(keys, k), append(vals, val)
			if typ == "object" {
				names = append(names, jsport.ToStr(k))
			}
		}
		if typ == "map" {
			return vm.NewMap(keys, vals).Value(), nil
		}
		o := vm.NewObject()
		for i, name := range names {
			if err := o.CreateDataProperty(name, vals[i]); err != nil {
				return js.Undefined, asError(err)
			}
		}
		return o.Value(), nil
	case "date":
		s, _ := v.(string)
		t := vm.Runtime().ParseDate(s)
		if t != t {
			return bad("date value")
		}
		return vm.NewDate(t).Value(), nil
	case "regexp":
		r, _ := v.(map[string]any)
		pattern, _ := r["pattern"].(string)
		flags, _ := r["flags"].(string)
		o, err := vm.NewRegExp(pattern, flags)
		if err != nil || r == nil {
			return bad("regexp value")
		}
		return o.Value(), nil
	case "channel":
		spec, _ := json.Marshal(v, wire.Encode)
		return ss.channelFn(c, re, string(spec))
	}
	return bad(fmt.Sprintf("unknown type %v", m["type"]))
}
