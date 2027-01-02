package devtools

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Script values are shown to the frontend as remote objects: a description
// and, for objects, an id to list their properties by and a preview of the
// first of them. Nothing here runs page script (no getter, Proxy trap,
// toString or valueOf), so a page cannot tell it is inspected, except
// for a getter the user invokes.

type remoteObject struct {
	// Type is undefined, null, boolean, number, bigint, string, symbol,
	// function or object.
	Type string `json:"type"`
	// Subtype of objects: array, typedarray, arraybuffer, node, regexp,
	// date, map, set, weakmap, weakset, error, promise, proxy, generator.
	Subtype     string `json:"subtype,omitzero"`
	ClassName   string `json:"className,omitzero"`
	Description string `json:"description"`
	// NodeType and NodeName describe a node (subtype node).
	NodeType int            `json:"nodeType,omitzero"`
	ObjectID string         `json:"objectId,omitzero"`
	Preview  *objectPreview `json:"preview,omitzero"`
}

type objectPreview struct {
	Properties []propertyPreview `json:"properties,omitzero"`
	Entries    []entryPreview    `json:"entries,omitzero"`
	Overflow   bool              `json:"overflow,omitzero"`
}

// propertyPreview is a property in a preview: its value, short.
type propertyPreview struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Subtype string `json:"subtype,omitzero"`
	Value   string `json:"value"`
}

type entryPreview struct {
	Key   *propertyPreview `json:"key,omitzero"`
	Value propertyPreview  `json:"value"`
}

// objRef is a value the frontend was given an id for.
type objRef struct {
	v     js.Value
	ctx   *browser.Context
	group string
}

const maxString = 100_000

// remote describes v (on the loop of c's page), registering it in group when
// it is an object. Objects of the top level have a preview.
func (in *Inspector) remote(c *browser.Context, v js.Value, group string, preview bool) *remoteObject {
	switch {
	case v.IsUndefined():
		return &remoteObject{Type: "undefined", Description: "undefined"}
	case v.IsNull():
		return &remoteObject{Type: "null", Description: "null"}
	case v.IsBool():
		return &remoteObject{Type: "boolean", Description: strconv.FormatBool(v.Truthy())}
	case v.IsNumber():
		return &remoteObject{Type: "number", Description: numberString(v.Float())}
	case v.IsString():
		s, _ := v.AsString()
		return &remoteObject{Type: "string", Description: truncate(s, maxString)}
	case v.IsSymbol():
		return &remoteObject{Type: "symbol", Description: v.String()}
	case v.IsBigInt():
		return &remoteObject{Type: "bigint", Description: bigintString(v)}
	}
	o := v.Object()
	if o == nil {
		return &remoteObject{Type: "undefined", Description: "undefined"}
	}
	ro := in.describeObject(c, o, true)
	ro.ObjectID = in.addObject(c, v, group)
	if preview && ro.Type == "object" && ro.Subtype != "node" {
		ro.Preview = in.preview(c, o)
	}
	return ro
}

func numberString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0 && math.Signbit(f):
		return "-0"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func bigintString(v js.Value) string {
	if b, ok := v.Export().(*big.Int); ok {
		return b.String() + "n"
	}
	return v.String() + "n"
}

// describeObject describes an object without registering it. full gives a
// function its source text, as a top-level value shows it.
func (in *Inspector) describeObject(c *browser.Context, o *js.Object, full bool) *remoteObject {
	ro := &remoteObject{Type: "object", ClassName: o.ConstructorName()}
	if n := c.NodeOf(o.Value()); n != nil {
		ro.Subtype = "node"
		ro.Description = nodeLabel(n)
		ro.NodeType = c.NodeType(n)
		if info := c.NodeInfo(n); info.Host != nil {
			ro.Description = "#shadow-root (" + info.Mode + ")"
		} else if ro.NodeType == 11 {
			ro.Description = "#document-fragment"
		}
		return ro
	}
	if target, _, ok := o.ProxyTarget(); ok {
		ro.Subtype, ro.ClassName, ro.Description = "proxy", "Proxy", "Proxy"
		if target != nil {
			ro.Description = "Proxy(" + target.ConstructorName() + ")"
		}
		if o.IsFunction() {
			ro.Type = "function"
		}
		return ro
	}
	if o.IsFunction() {
		ro.Type, ro.ClassName = "function", "Function"
		ro.Description = in.functionDescription(c, o, full)
		return ro
	}
	n, _ := o.PeekLength()
	switch o.ClassName() {
	case "Array":
		ro.Subtype = "array"
		if ro.ClassName == "Object" {
			ro.ClassName = "Array" // (Array.prototype)
		}
		ro.Description = fmt.Sprintf("%s(%d)", ro.ClassName, n)
	case "Error":
		ro.Subtype = "error"
		ro.Description = o.ErrorDescription()
	case "RegExp":
		ro.Subtype = "regexp"
		src, flags, _ := o.RegExpSource()
		ro.Description = "/" + src + "/" + flags
	case "Date":
		ro.Subtype = "date"
		t, _ := o.DateValue()
		ro.Description = o.Runtime().DateString(t)
	case "Map", "Set":
		ro.Subtype = strings.ToLower(o.ClassName())
		ro.Description = fmt.Sprintf("%s(%d)", o.ClassName(), n)
	case "WeakMap", "WeakSet":
		ro.Subtype = strings.ToLower(o.ClassName())
		ro.Description = o.ClassName()
	case "Promise":
		ro.Subtype = "promise"
		ro.Description = "Promise"
	case "ArrayBuffer", "SharedArrayBuffer":
		ro.Subtype = "arraybuffer"
		ro.Description = fmt.Sprintf("%s(%d)", o.ClassName(), n)
	default:
		switch {
		case o.IsTypedArray():
			ro.Subtype = "typedarray"
			ro.Description = fmt.Sprintf("%s(%d)", ro.ClassName, n)
		case o.IsGenerator():
			ro.Subtype = "generator"
			ro.Description = ro.ClassName
		default:
			ro.Description = ro.ClassName
		}
	}
	return ro
}

// functionDescription is a function's source text (full), or "ƒ name()".
func (in *Inspector) functionDescription(c *browser.Context, o *js.Object, full bool) string {
	if full {
		if p := in.pristineOf(c.MainWorld()); p.funcToString.IsCallable() {
			if v, err := p.funcToString.Object().Call(o.Value()); err == nil {
				if s, ok := v.AsString(); ok {
					return truncate(s, 10_000)
				}
			}
		}
	}
	name := ""
	if v, acc, ok := o.PeekOwn("name"); ok && !acc {
		name, _ = v.AsString()
	}
	return "ƒ " + name + "()"
}

// nodeLabel names a node as a console shows it: div#id.class, #text...
func nodeLabel(n *html.Node) string {
	switch n.Type {
	case html.ElementNode:
		s := strings.ToLower(n.Data)
		for _, a := range n.Attr {
			if a.Key == "id" && a.Val != "" && a.Namespace == "" {
				s += "#" + a.Val
			}
		}
		for _, a := range n.Attr {
			if a.Key == "class" && a.Namespace == "" {
				for _, c := range strings.Fields(a.Val) {
					s += "." + c
				}
			}
		}
		return s
	case html.TextNode:
		return "#text"
	case html.CommentNode:
		return "#comment"
	case html.DocumentNode:
		return "#document"
	case html.DoctypeNode:
		return "<!DOCTYPE " + n.Data + ">"
	}
	return "#document-fragment"
}

// previewValue describes a value inside a preview, briefly.
func (in *Inspector) previewValue(c *browser.Context, name string, v js.Value) propertyPreview {
	if o := v.Object(); o != nil {
		ro := in.describeObject(c, o, false)
		p := propertyPreview{Name: name, Type: ro.Type, Subtype: ro.Subtype, Value: ro.Description}
		switch {
		case ro.Type == "function":
			p.Value = ""
		case ro.Subtype == "" && ro.ClassName == "Object":
			p.Value = "{…}"
		case ro.Subtype == "error":
			p.Value, _, _ = strings.Cut(ro.Description, "\n")
		}
		return p
	}
	ro := in.remote(c, v, "", false)
	return propertyPreview{Name: name, Type: ro.Type, Value: truncate(ro.Description, 100)}
}

const previewProperties = 5

// preview lists the first properties or entries of an object.
func (in *Inspector) preview(c *browser.Context, o *js.Object) *objectPreview {
	p := &objectPreview{}
	if keys, vals, ok := o.PeekEntries(); ok {
		for i, k := range keys {
			if len(p.Entries) == previewProperties {
				p.Overflow = true
				break
			}
			e := entryPreview{}
			if vals != nil {
				kp := in.previewValue(c, "", k)
				e.Key = &kp
				e.Value = in.previewValue(c, "", vals[i])
			} else {
				e.Value = in.previewValue(c, "", k)
			}
			p.Entries = append(p.Entries, e)
		}
		return p
	}
	limit := previewProperties
	array := o.IsArray() || o.IsTypedArray()
	if array {
		limit = 100
	}
	if o.IsTypedArray() {
		// a typed array's elements are not properties PeekOwnProperties
		// lists: read them from its bytes
		if n, ok := o.PeekLength(); ok {
			for i := 0; i < n && i < limit; i++ {
				if v, acc, ok := o.PeekOwn(strconv.Itoa(i)); ok && !acc {
					p.Properties = append(p.Properties, in.previewValue(c, strconv.Itoa(i), v))
				}
			}
			p.Overflow = n > limit
		}
		return p
	}
	for _, prop := range o.PeekOwnProperties() {
		if !prop.Enumerable || prop.Symbol {
			continue
		}
		if array && prop.Name == "length" {
			continue
		}
		if len(p.Properties) == limit {
			p.Overflow = true
			break
		}
		if prop.Accessor {
			p.Properties = append(p.Properties, propertyPreview{Name: prop.Name, Type: "accessor", Value: "(...)"})
			continue
		}
		p.Properties = append(p.Properties, in.previewValue(c, prop.Name, prop.Value))
	}
	return p
}

// ---------------------------------------------------------------------------
// The object registry

func (in *Inspector) addObject(c *browser.Context, v js.Value, group string) string {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.objSeq++
	id := "o" + strconv.FormatInt(in.objSeq, 10)
	in.objects[id] = &objRef{v: v, ctx: c, group: group}
	return id
}

var errGone = errors.New("the object is gone (its document was replaced, or the console cleared)")

func (in *Inspector) object(id string) (*objRef, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if o := in.objects[id]; o != nil {
		return o, nil // (unless its loop says otherwise: onLoop)
	}
	return nil, errGone
}

// releaseGroupLocked forgets the objects of group.
func (in *Inspector) releaseGroupLocked(group string) {
	if group == "" {
		return
	}
	for id, o := range in.objects {
		if o.group == group {
			delete(in.objects, id)
		}
	}
}

// ---------------------------------------------------------------------------
// Properties

type property struct {
	Name  string        `json:"name"`
	Value *remoteObject `json:"value,omitzero"`
	// Getter: an accessor property, whose value Runtime.invokeGetter gets.
	Getter     bool `json:"getter,omitzero"`
	Enumerable bool `json:"enumerable,omitzero"`
	Symbol     bool `json:"symbol,omitzero"`
	// Internal: a property of the engine's ([[Prototype]], [[Entries]]...)
	Internal bool `json:"internal,omitzero"`
}

type entry struct {
	Key   *remoteObject `json:"key,omitzero"`
	Value *remoteObject `json:"value"`
}

const maxProperties = 1000

func init() {
	// Runtime.getProperties lists an object's own properties, and its
	// internal ones: [[Prototype]], a Map's or Set's [[Entries]], a
	// promise's state, a proxy's target.
	methods["Runtime.getProperties"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ ObjectID string }](r)
		if err != nil {
			return nil, err
		}
		in := f.in
		ref, err := in.object(p.ObjectID)
		if err != nil {
			return nil, err
		}
		var props []property
		var entries []entry
		more := 0
		err = ref.onLoop(in, func() error {
			c, o := ref.ctx, ref.v.Object()
			if o == nil {
				return errors.New("not an object")
			}
			typed := o.IsTypedArray()
			if typed {
				if n, ok := o.PeekLength(); ok {
					for i := 0; i < n && i < maxProperties; i++ {
						if v, acc, ok := o.PeekOwn(strconv.Itoa(i)); ok && !acc {
							props = append(props, property{Name: strconv.Itoa(i), Value: in.remote(c, v, ref.group, false), Enumerable: true})
						}
					}
					more = max(0, n-maxProperties)
				}
			}
			for i, prop := range o.PeekOwnProperties() {
				if i >= maxProperties {
					more++
					continue
				}
				pr := property{Name: prop.Name, Enumerable: prop.Enumerable, Symbol: prop.Symbol}
				if prop.Accessor {
					pr.Getter = true
				} else {
					pr.Value = in.remote(c, prop.Value, ref.group, false)
				}
				props = append(props, pr)
			}
			internal := func(name string, v js.Value) {
				props = append(props, property{Name: name, Value: in.remote(c, v, ref.group, false), Internal: true})
			}
			if target, handler, ok := o.ProxyTarget(); ok {
				internal("[[Handler]]", objOrNull(handler))
				internal("[[Target]]", objOrNull(target))
				internal("[[IsRevoked]]", js.Bool(target == nil))
			}
			if o.IsPromise() {
				st, res := o.PromiseState()
				internal("[[PromiseState]]", js.Str(map[js.PromiseState]string{js.PromisePending: "pending", js.PromiseFulfilled: "fulfilled", js.PromiseRejected: "rejected"}[st]))
				if st != js.PromisePending {
					internal("[[PromiseResult]]", res)
				}
			}
			if keys, vals, ok := o.PeekEntries(); ok {
				for i, k := range keys {
					if i >= maxProperties {
						break
					}
					e := entry{}
					if vals != nil {
						e.Key = in.remote(c, k, ref.group, true)
						e.Value = in.remote(c, vals[i], ref.group, true)
					} else {
						e.Value = in.remote(c, k, ref.group, true)
					}
					entries = append(entries, e)
				}
				if entries == nil {
					entries = []entry{}
				}
			}
			if proto := o.PeekProto(); proto != nil {
				internal("[[Prototype]]", proto.Value())
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		res := map[string]any{"properties": props}
		if entries != nil {
			res["entries"] = entries
		}
		if more > 0 {
			res["more"] = more
		}
		return res, nil
	}

	// Runtime.invokeGetter gets an accessor property of objectId, calling
	// its getter with receiverId (the object the property was listed for,
	// when it is of a prototype of it) as this.
	methods["Runtime.invokeGetter"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ ObjectID, ReceiverID, Name string }](r)
		if err != nil {
			return nil, err
		}
		in := f.in
		holder, err := in.object(p.ObjectID)
		if err != nil {
			return nil, err
		}
		receiver := holder
		if p.ReceiverID != "" {
			if receiver, err = in.object(p.ReceiverID); err != nil {
				return nil, err
			}
		}
		var res map[string]any
		if receiver.ctx.Page() != holder.ctx.Page() {
			return nil, errGone
		}
		err = holder.onLoop(in, func() error {
			o := holder.v.Object()
			if o == nil {
				return errors.New("not an object")
			}
			for _, prop := range o.PeekOwnProperties() {
				if prop.Name != p.Name || !prop.Accessor {
					continue
				}
				if !prop.Getter.IsCallable() {
					res = map[string]any{"result": in.remote(holder.ctx, js.Undefined, holder.group, true)}
					return nil
				}
				v, err := prop.Getter.Object().Call(receiver.v)
				if err != nil {
					res = map[string]any{"exception": in.thrown(holder.ctx, err, holder.group)}
					return nil
				}
				res = map[string]any{"result": in.remote(holder.ctx, v, holder.group, true)}
				return nil
			}
			return errors.New("no accessor " + strconv.Quote(p.Name))
		})
		return res, err
	}
}

func objOrNull(o *js.Object) js.Value {
	if o == nil {
		return js.Null
	}
	return o.Value()
}

// thrown describes what a script threw.
func (in *Inspector) thrown(c *browser.Context, err error, group string) *remoteObject {
	var ex *js.Exception
	if errors.As(err, &ex) {
		return in.remote(c, ex.Value(), group, true)
	}
	return &remoteObject{Type: "object", Subtype: "error", ClassName: "Error", Description: err.Error()}
}
