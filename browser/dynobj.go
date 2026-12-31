package browser

import (
	"strconv"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// Dynamic objects: objects whose properties are computed by Go (NodeList,
// HTMLCollection, NamedNodeMap, DOMTokenList, CSSStyleDeclaration,
// DOMStringMap, Storage, the named properties objects of documents, forms
// and windows...). The goja-era code implemented goja.DynamicObject; the
// same Go types now back exotic host objects (js.Exotic) through
// dynamicObject.
//
// Get returns undefined for absent keys (Has is asked only then), Set
// reports whether it stored the value, Keys lists the own keys (array
// indices first). Types with indexed properties implement dynLen.
type dynamicObject interface {
	Get(key string) js.Value
	Set(key string, val js.Value) bool
	Has(key string) bool
	Delete(key string) bool
	Keys() []string
}

type dynLen interface{ dynLen() int }

// dynKind selects the exotic behavior of a dynamic object.
type dynKind uint8

const (
	dynIndexed    dynKind = 1 << iota // array-index keys go to Get/Set (needs dynLen)
	dynSetItem                        // indexed setter
	dynSetNamed                       // named setter (Set) and deleter (Delete)
	dynOverride                       // [LegacyOverrideBuiltIns]: names shadow the prototype chain
	dynEnumerable                     // named properties are enumerable
	dynWritable                       // named properties are writable data properties without a named setter (a write lands on the receiver)
	dynHTMLDDA                        // typeof is "undefined", and it is falsy and callable
)

// Kinds of the dynamic objects.
const (
	dynKindList    = dynIndexed                                            // NodeList, HTMLCollection, NamedNodeMap, DOMTokenList, CSS lists
	dynKindOptions = dynIndexed | dynSetItem | dynSetNamed                 // HTMLOptionsCollection
	dynKindDecl    = dynIndexed | dynSetItem | dynSetNamed | dynEnumerable // CSSStyleDeclaration
	dynKindForm    = dynIndexed | dynOverride                              // a form's or select's own named/indexed properties
	dynKindNamed   = dynOverride | dynWritable                             // document and window named properties
	dynKindMap     = dynSetNamed | dynOverride | dynEnumerable             // DOMStringMap
	dynKindStorage = dynSetNamed | dynEnumerable                           // Storage
	dynKindSetList = dynIndexed | dynSetItem                               // SVG lists (jsIndexed)
	dynKindAll     = dynIndexed | dynHTMLDDA                               // document.all (allCollection)
)

// Several collections have the same property hooks but a different
// interface. Keep the name for inspectors and WebDriver, which must not
// ask the page's constructor or iterator which collection this is.
type dynClassKey struct {
	kind dynKind
	name string
}

var dynClasses struct {
	sync.Mutex
	m map[dynClassKey]*js.Class
}

func dynClass(k dynKind, name string) *js.Class {
	key := dynClassKey{k, name}
	dynClasses.Lock()
	defer dynClasses.Unlock()
	if cl := dynClasses.m[key]; cl != nil {
		return cl
	}
	x := &js.Exotic{
		Named: func(o *js.Object, name string) (v js.Value, ok bool) {
			d := dynOf(o)
			defer dynRecover(o)
			if decl, ok := d.(*cssStyleDecl); ok {
				// Avoid doing the property lookup twice for prototype methods.
				return decl.lookup(name)
			}
			v = d.Get(name)
			if v.IsUndefined() && !d.Has(name) {
				return js.Undefined, false
			}
			return v, true
		},
		Names: func(o *js.Object) []string {
			defer dynRecover(o)
			return dynOf(o).Keys()
		},
		OverrideBuiltins: k&dynOverride != 0,
		NamedEnumerable:  k&dynEnumerable != 0,
	}
	if k&dynIndexed != 0 {
		x.Len = func(o *js.Object) int {
			defer dynRecover(o)
			if l, ok := dynOf(o).(dynLen); ok {
				return l.dynLen()
			}
			return 0
		}
		x.Item = func(o *js.Object, i int) js.Value {
			defer dynRecover(o)
			return dynOf(o).Get(strconv.Itoa(i))
		}
	}
	if k&dynSetItem != 0 {
		x.SetItem = func(o *js.Object, i int, v js.Value) (err error) {
			defer catchThrow(&err)
			if !dynOf(o).Set(strconv.Itoa(i), v) {
				return js.NotHandled
			}
			return nil
		}
	}
	if k&dynSetNamed != 0 {
		x.SetNamed = func(o *js.Object, name string, v js.Value) (err error) {
			defer catchThrow(&err)
			d := dynOf(o)
			// goja.DynamicObject semantics: a name the prototype chain has
			// (cssText, cssFloat, setProperty...) is set through the
			// prototype chain.
			if dynProtoHas(o, name) {
				return dynOrdinarySet(o, name, v)
			}
			if !d.Set(name, v) {
				return dynOrdinarySet(o, name, v)
			}
			return nil
		}
		x.DeleteNamed = func(o *js.Object, name string) (ok bool) {
			defer dynRecover(o)
			return dynOf(o).Delete(name)
		}
	}
	if k&(dynSetNamed|dynWritable) == dynWritable {
		// WebIDL named properties objects report named properties as
		// writable, so that window.foo = 1 defines an own property on the
		// window even when an element is named foo.
		x.SetNamed = func(*js.Object, string, js.Value) error { return js.NotHandled }
	}
	spec := js.ClassSpec{Name: name, Exotic: x, NoToStringTag: true}
	if k&dynHTMLDDA != 0 {
		spec.HTMLDDA = true
		spec.CallInstance = func(call *js.Call) (js.Value, error) {
			return dynOf(call.Callee()).(*allCollection).item(call, false), nil
		}
	}
	cl := js.NewClass(spec)
	if dynClasses.m == nil {
		dynClasses.m = map[dynClassKey]*js.Class{}
	}
	dynClasses.m[key] = cl
	return cl
}

func dynOf(o *js.Object) dynamicObject {
	d, _ := o.Host().(dynamicObject)
	if d == nil {
		return noDyn{}
	}
	return d
}

// dynRecover turns a host exception thrown by a hook into a JavaScript
// exception.
func dynRecover(o *js.Object) {
	if r := recover(); r != nil {
		if t, ok := r.(*hostThrow); ok {
			o.Runtime().Throw(t.Unwrap())
		}
		panic(r)
	}
}

func dynProtoHas(o *js.Object, name string) bool {
	p, err := o.Prototype()
	if err != nil || p == nil {
		return false
	}
	ok, err := p.Has(name)
	return err == nil && ok
}

// dynOrdinarySet declines a write the dynamic object does not handle:
// the engine continues with the ordinary algorithm (a prototype setter, or
// an own data property).
func dynOrdinarySet(o *js.Object, name string, v js.Value) error { return js.NotHandled }

type noDyn struct{}

func (noDyn) Get(string) js.Value       { return js.Undefined }
func (noDyn) Set(string, js.Value) bool { return false }
func (noDyn) Has(string) bool           { return false }
func (noDyn) Delete(string) bool        { return false }
func (noDyn) Keys() []string            { return nil }

// newDynamic creates the dynamic object d of kind k with prototype proto.
func (c *Context) newDynamic(k dynKind, d dynamicObject, proto *js.Object) *js.Object {
	return c.newDynamicClass(dynClass(k, "DynamicObject"), d, proto)
}

func (c *Context) dynamicList(name string, k dynKind, d dynamicObject) js.Value {
	return c.newDynamicClass(dynClass(k, name), d, c.classes()[name].proto).Value()
}

func (c *Context) newDynamicClass(cl *js.Class, d dynamicObject, proto *js.Object) *js.Object {
	o := c.realm().NewInstance(cl, d)
	_ = o.SetPrototype(proto)
	return o
}

// jsIndexed is an indexed collection a polyfill defines (the SVG lists):
// length(o), item(o, i) and set(o, i, v) are its functions, where o is the
// collection.
type jsIndexed struct {
	o                 *js.Object
	length, item, set *js.Object
}

func (l *jsIndexed) call(f *js.Object, args ...js.Value) js.Value {
	v, err := f.Call(js.Undefined, append([]js.Value{l.o.Value()}, args...)...)
	if err != nil {
		throwErr(err)
	}
	return v
}

// domIndex recognizes Web IDL array index property names. Most property
// accesses are for a named property or a method. Don't allocate a parse
// error for those, or convert a successful parse back to decimal.
func domIndex(key string) (int, bool) {
	if len(key) == 0 || len(key) > 10 || key[0] < '0' || key[0] > '9' || len(key) > 1 && key[0] == '0' {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(key); i++ {
		d := key[i] - '0'
		if d > 9 {
			return 0, false
		}
		n = n*10 + uint64(d)
	}
	if n >= 1<<32-1 || int(n) < 0 {
		return 0, false
	}
	return int(n), true
}

func (l *jsIndexed) index(key string) (int, bool) {
	i, ok := domIndex(key)
	if !ok || i >= l.dynLen() {
		return 0, false
	}
	return i, true
}

func (l *jsIndexed) dynLen() int { return int(toInt(l.call(l.length))) }

func (l *jsIndexed) Get(key string) js.Value {
	if i, ok := l.index(key); ok {
		return l.call(l.item, js.Int(int64(i)))
	}
	return js.Undefined
}

func (l *jsIndexed) Has(key string) bool { _, ok := l.index(key); return ok }

func (l *jsIndexed) Set(key string, v js.Value) bool {
	i, ok := domIndex(key)
	if !ok {
		return false
	}
	l.call(l.set, js.Int(int64(i)), v)
	return true
}

func (l *jsIndexed) Delete(string) bool { return false }

func (l *jsIndexed) Keys() []string {
	keys := make([]string, l.dynLen())
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (l *listObject) dynLen() int        { return len(l.items()) }
func (m *namedNodeMap) dynLen() int      { return len(m.n.Attr) }
func (t *tokenList) dynLen() int         { return len(t.tokens()) }
func (d *cssStyleDecl) dynLen() int      { return len(d.names()) }
func (l *cssRuleList) dynLen() int       { return len(l.rules()) }
func (s *selectIndexed) dynLen() int     { return selectOptionCount(s.sel) }
func (f *formNamed) dynLen() int         { return len(f.items()) }
func (k *cssKeyframesList) dynLen() int  { return len(k.r.children) }
func (l *cssStyleSheetList) dynLen() int { return len(l.sheets()) }
func (m *cssMediaListObj) dynLen() int   { return len(m.ml.queries) }
