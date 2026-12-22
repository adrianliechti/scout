package browser

import "github.com/adrianliechti/scout/js"

// storageQuota is the per-origin Web Storage quota, in UTF-16 code units
// of the stored values.
const storageQuota = 5 * 1024 * 1024

// storageQuotaExceeded reports whether setting k to v would take the
// area's values over the quota.
func storageQuotaExceeded(a *storageArea, k, v string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := utf16Len(v)
	if n > storageQuota {
		return true
	}
	for key, val := range a.items {
		if key != k {
			n += utf16Len(val)
			if n > storageQuota {
				return true
			}
		}
	}
	return false
}

// installNavNatives adds helpers for navapis.js.
func (c *Context) installNavNatives(n *js.Object) {
	vm := c.realm()
	// nativeFn(fn) wraps a JS function in a native one (its source text is
	// "[native code]", like the platform's own functions).
	// implementsInterface(o, name): o is a platform object (of any realm)
	// implementing the interface name, WebIDL's receiver check for members
	// written in JavaScript.
	_ = n.Set("implementsInterface", newFn(vm, "implementsInterface", func(call *js.Call) (js.Value, error) {
		o := call.Arg(0).Object()
		if o == nil {
			return js.False, nil
		}
		name := call.Arg(1).String()
		for k := o.Class(); k != nil; k = k.Parent() {
			if k.Name() == name {
				return js.True, nil
			}
		}
		return js.False, nil
	}))
	_ = n.Set("nativeFn", newFn(vm, "nativeFn", func(call *js.Call) (js.Value, error) {
		fn, ok := assertFunction(call.Arg(0))
		if !ok {
			return js.Undefined, js.TypeError("nativeFn: not a function")
		}
		return newFn(vm, "", func(call *js.Call) (js.Value, error) {
			v, err := fn(call.This(), call.Args()...)
			if err != nil {
				return js.Undefined, err
			}
			return v, nil
		}), nil
	}))
}
