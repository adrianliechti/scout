package browser

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// Chrome's surface. Scripts that fingerprint the browser read the shape of
// the platform objects: the order of their own keys
// (Object.getOwnPropertyNames(Node.prototype), Object.keys(window)), which
// are enumerable (for-in over an element) and the length of each method.
// chromesurface.txt, generated from Chrome by tools/chromesurface, has
// them for every interface object, prototype and namespace scout has too,
// and for the window; conformSurface gives scout's objects that shape once
// their realm is set up. (The ECMAScript builtins get V8's order in the
// engine: js/v8order.go.)

//go:embed chromesurface.txt
var chromeSurfaceText string

// surfaceKey is an own key of an object as Chrome has it.
type surfaceKey struct {
	name string
	enum bool
	// length is a method's length, or the value of a constructor's
	// "length"; -1 when the key has none.
	length int
	// same names the key (or "Array.prototype." and a key) whose function
	// this method is too (@@iterator is entries, values or Array's).
	same string
}

// surfaceObject is an object of chromesurface.txt: its path ("window",
// "Node.prototype", "Intl.Collator") and own keys in order.
type surfaceObject struct {
	path string
	keys []surfaceKey
	rank map[string]int
	// call is "illegal" or "new" for an interface object: its [[Call]]
	// throws "Illegal constructor", or asks for new.
	call string
}

var chromeSurface = sync.OnceValue(func() []surfaceObject {
	var out []surfaceObject
	for line := range strings.SplitSeq(chromeSurfaceText, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Fields(line)
		so := surfaceObject{path: f[0], rank: make(map[string]int, len(f)-1)}
		for _, t := range f[1:] {
			if flag, ok := strings.CutPrefix(t, "!"); ok {
				so.call = flag
				continue
			}
			k := surfaceKey{enum: true, length: -1}
			t, k.same, _ = strings.Cut(t, "=")
			if strings.HasPrefix(t, "-") {
				k.enum = false
				t = t[1:]
			}
			if i := strings.LastIndexByte(t, ':'); i > 0 {
				if n, err := strconv.Atoi(t[i+1:]); err == nil {
					k.length = n
					t = t[:i]
				}
			}
			k.name = t
			if _, dup := so.rank[t]; !dup {
				so.rank[t] = len(so.keys)
				so.keys = append(so.keys, k)
			}
		}
		out = append(out, so)
	}
	return out
})

// conformSurface gives the objects of c's realm in chromesurface.txt
// Chrome's key order, enumerable attributes and method lengths. Keys
// Chrome lacks follow its keys in their order; enumerable(key, v, cur)
// decides their attribute on the window.
func (c *Context) conformSurface(enumerable func(key string, v js.Value, cur bool) bool) {
	done := make(map[*js.Object]bool, len(chromeSurface())) // an object under two names takes the first's shape
	w := c.window()
	for i := range chromeSurface() {
		so := &chromeSurface()[i]
		if root := so.root(); root != "" && w.IsLazy(root) {
			continue // done once it is built (platformfiles.go)
		}
		o := c.surfaceTarget(so.path)
		if o == nil || done[o] {
			continue
		}
		done[o] = true
		c.conformTo(o, so, enumerable)
	}
}

// root is the global name so's path starts with, "" for the window and its
// attributes.
func (so *surfaceObject) root() string {
	switch so.path {
	case "window", "document", "location":
		return ""
	}
	name, _, _ := strings.Cut(so.path, ".")
	return name
}

// surfaceIndex finds the objects of chromesurface.txt by path, and
// surfaceRoots the paths by their root.
var (
	surfaceIndex = sync.OnceValue(func() map[string]*surfaceObject {
		m := make(map[string]*surfaceObject, len(chromeSurface()))
		for i := range chromeSurface() {
			so := &chromeSurface()[i]
			m[so.path] = so
		}
		return m
	})
	surfaceRoots = sync.OnceValue(func() map[string][]string {
		m := map[string][]string{}
		for i := range chromeSurface() {
			so := &chromeSurface()[i]
			if r := so.root(); r != "" {
				m[r] = append(m[r], so.path)
			}
		}
		return m
	})
)

func (c *Context) conformTo(o *js.Object, so *surfaceObject, enumerable func(key string, v js.Value, cur bool) bool) {
	if so.call != "" {
		o.SetInterfaceCall(so.call == "new")
	}
	for i := range so.keys {
		if k := &so.keys[i]; k.same != "" {
			c.sameFunction(o, k)
		}
	}
	var fallback func(string, js.Value, bool) bool
	if so.path == "window" {
		fallback = enumerable
	}
	o.Conform(func(key string) (js.KeyShape, bool) {
		i, ok := so.rank[key]
		if !ok {
			return js.KeyShape{}, false
		}
		k := &so.keys[i]
		return js.KeyShape{Rank: i, Enum: k.enum, Length: k.length}, true
	}, fallback)
}

// sameFunction makes o's method k the function Chrome has there too: that
// of another key of o, or of Array.prototype. It defines k when o lacks it
// (an indexed interface's @@iterator), not over an accessor.
func (c *Context) sameFunction(o *js.Object, k *surfaceKey) {
	key, ok := c.surfaceAtom(k.name)
	if !ok {
		return
	}
	if o.IsLazy(k.name) {
		return // done once it is built (platformfiles.go)
	}
	cur, has := o.OwnDataAtom(key)
	if has && cur.Object() == nil {
		return
	}
	if !has {
		if accessor, _ := o.HasOwn(key); accessor {
			return
		}
	}
	holder, name := o, k.same
	if rest, isArray := strings.CutPrefix(k.same, "Array.prototype."); isArray {
		holder, name = c.surfaceTarget("Array.prototype"), rest
		if holder == nil {
			return
		}
	}
	tkey, ok := c.surfaceAtom(name)
	if !ok {
		return
	}
	fn, ok := holder.OwnDataAtom(tkey)
	if !ok || fn.Object() == nil || !fn.Object().IsFunction() || has && fn.Object() == cur.Object() {
		return
	}
	flags := js.Writable | js.Configurable
	if k.enum {
		flags |= js.Enumerable
	}
	_ = o.DefineValue(key, fn, flags)
}

// surfaceAtom is the key a name of chromesurface.txt stands for; a
// symbol's ("@Symbol.iterator") is a well-known symbol's.
func (c *Context) surfaceAtom(name string) (js.Atom, bool) {
	desc, isSym := strings.CutPrefix(name, "@Symbol.")
	if !isSym {
		return c.rt.Atom(name), true
	}
	sym, ok := c.window().OwnData("Symbol")
	if !ok || sym.Object() == nil {
		return 0, false
	}
	v, ok := sym.Object().OwnData(desc)
	if !ok || !v.IsSymbol() {
		return 0, false
	}
	return c.rt.SymbolAtom(v), true
}

// surfaceTarget resolves a path of chromesurface.txt in c's realm, nil
// when c has no such object. It runs no script: interface objects,
// prototypes and namespaces are data properties.
func (c *Context) surfaceTarget(path string) *js.Object {
	switch path {
	case "window":
		if c.worker != nil {
			return nil
		}
		return c.window()
	case "document", "location":
		if c.worker != nil {
			return nil
		}
		v, err := c.window().Get(path)
		if err != nil {
			return nil
		}
		return v.Object()
	}
	return surfaceMember(c.window(), path)
}

// surfaceMember follows a path of data properties from o.
func surfaceMember(o *js.Object, path string) *js.Object {
	if path == "" {
		return o
	}
	for p := range strings.SplitSeq(path, ".") {
		v, ok := o.OwnData(p)
		if !ok {
			return nil
		}
		if o = v.Object(); o == nil {
			return nil
		}
	}
	return o
}
