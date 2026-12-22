package browser

import (
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/wasm"
)

// installWasmNatives adds the helpers wasm.js builds the WebAssembly
// namespace on (wasm.go has the runtime side).
func (c *Context) installWasmNatives(n *js.Object) {
	vm := c.realm()
	b := c.page.b
	set := func(name string, f js.Func) { _ = n.Set(name, newFn(vm, name, f)) }
	store := func() *wasmStore { return b.wasmStore() }
	num := func(x int64) js.Value { return js.Number(float64(x)) }
	// fail throws err: a JavaScript exception as it is, a wasmError as the
	// realm's error of its kind (prefixed by the API that failed)
	fail := func(err error, api string) (js.Value, error) {
		if we, ok := err.(*wasmError); ok && api != "" && (we.kind == "CompileError" || we.kind == "LinkError") {
			err = &wasmError{we.kind, api + ": " + we.msg}
		}
		return js.Undefined, c.wasmJSErr(err)
	}
	illegal := func() (js.Value, error) { return js.Undefined, js.TypeError("Illegal invocation") }
	bytesArg := func(v js.Value) []byte {
		o, ok := asObj(v)
		if !ok {
			return nil
		}
		data, _ := o.Bytes()
		return append([]byte(nil), data...)
	}
	list := func(vals ...js.Value) js.Value { return newArray(vm, vals).Value() }
	c.onDispose = append(c.onDispose, c.wasmDispose)

	// Modules
	set("wasmCompile", func(call *js.Call) (js.Value, error) {
		h, err := store().compile(bytesArg(call.Arg(0)))
		if err != nil {
			return fail(err, call.String(1))
		}
		return num(h), nil
	})
	set("wasmCompileAsync", func(call *js.Call) (js.Value, error) {
		bin, api := bytesArg(call.Arg(0)), call.String(1)
		p, resolve, reject := vm.NewPromise()
		go func() {
			h, err := store().compile(bin)
			c.page.post(func() {
				if c.disposed {
					return
				}
				if err != nil {
					if we, ok := err.(*wasmError); ok {
						err = &wasmError{we.kind, api + ": " + we.msg}
					}
					reject(c.wasmErrorValue(err))
					return
				}
				resolve(num(h))
			})
		}()
		return p.Value(), nil
	})
	set("wasmValidate", func(call *js.Call) (js.Value, error) {
		return js.Bool(wasm.Validate(bytesArg(call.Arg(0))) == nil), nil
	})
	module := func(v js.Value) *wasm.Module { m, _ := store().get(v.Int()).(*wasm.Module); return m }
	// wasmModuleImports(h) -> [[module, name, kind, valtype, mutable]]
	set("wasmModuleImports", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		var out []js.Value
		for _, im := range m.Imports {
			out = append(out, list(js.Str(im.Module), js.Str(im.Name), js.Str(im.Kind.String()), num(int64(im.Global.Type)), js.Bool(im.Global.Mutable)))
		}
		return newArray(vm, out).Value(), nil
	})
	// wasmModuleExports(h) -> [[name, kind]]
	set("wasmModuleExports", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		var out []js.Value
		for _, ex := range m.Exports {
			out = append(out, list(js.Str(ex.Name), js.Str(ex.Kind.String())))
		}
		return newArray(vm, out).Value(), nil
	})
	set("wasmCustomSections", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		name := call.String(1)
		var out []js.Value
		for _, cs := range m.Customs {
			if cs.Name == name {
				out = append(out, vm.NewArrayBuffer(append([]byte(nil), cs.Data...)).Value())
			}
		}
		return newArray(vm, out).Value(), nil
	})

	// Instances: wasmInstantiate(h, imports, api) -> the exports
	set("wasmInstantiate", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		lst, _ := asObj(call.Arg(1))
		args := make([]js.Value, len(m.Imports))
		for i := range args {
			args[i], _ = lst.GetIndex(i)
		}
		out, err := c.wasmInstantiate(m, args)
		if err != nil {
			return fail(err, call.String(2))
		}
		return newArray(vm, out).Value(), nil
	})

	// Functions
	set("wasmIsFunction", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.page.wasmFuncs[call.Arg(0).Object()] != nil), nil
	})
	// wasmCallPromising(fn, args) -> a promise of the results
	set("wasmCallPromising", func(call *js.Call) (js.Value, error) {
		args, _ := asObj(call.Arg(1))
		return c.wasmCallPromising(call.Arg(0), func(i int) js.Value { v, _ := args.GetIndex(i); return v }), nil
	})
	// wasmValue(type, v) -> v as a value of the type, and back
	set("wasmValue", func(call *js.Call) (js.Value, error) {
		t := wasm.ValType(call.Arg(0).Int())
		bits, err := c.toWasm(t, call.Arg(1))
		if err != nil {
			return fail(err, "")
		}
		v, err := c.toJS(t, bits)
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})

	// Memories
	memOf := func(v js.Value) *wasm.Memory { m, _ := store().get(v.Int()).(*wasm.Memory); return m }
	// wasmMemNew(initial, maximum (-1: none), shared)
	set("wasmMemNew", func(call *js.Call) (js.Value, error) {
		l := wasm.Limits{Min: uint64(call.Arg(0).Int()), Shared: call.Arg(2).Truthy()}
		if mx := call.Arg(1).Int(); mx >= 0 {
			l.HasMax, l.Max = true, uint64(mx)
		}
		mem, err := wasm.NewMemory(l)
		if err != nil {
			return fail(&wasmError{"RangeError", "WebAssembly.Memory(): could not allocate memory"}, "")
		}
		if l.Shared {
			return num(store().handle(mem)), nil // other agents may use it
		}
		return num(c.wasmOwn(mem)), nil
	})
	set("wasmMemBuffer", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		if m == nil {
			return illegal()
		}
		return c.wasmMemoryBuffer(m).Value(), nil
	})
	// wasmMemGrow(h, delta) -> the previous size in pages, or -1
	set("wasmMemGrow", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		if m == nil {
			return illegal()
		}
		prev, ok := m.Grow(uint64(call.Arg(1).Int()))
		c.wasmRefreshBuffers()
		if !ok {
			return js.Number(-1), nil
		}
		return num(int64(prev)), nil
	})
	set("wasmMemShared", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		return js.Bool(m != nil && m.Shared()), nil
	})

	// Tables: values are JavaScript values of the table's type
	tableOf := func(v js.Value) *wasm.Table { t, _ := store().get(v.Int()).(*wasm.Table); return t }
	// wasmTableNew(elem, initial, maximum (-1: none), init)
	set("wasmTableNew", func(call *js.Call) (js.Value, error) {
		tt := wasm.TableType{Elem: wasm.ValType(call.Arg(0).Int()), Limits: wasm.Limits{Min: uint64(call.Arg(1).Int())}}
		if mx := call.Arg(2).Int(); mx >= 0 {
			tt.HasMax, tt.Max = true, uint64(mx)
		}
		init, err := c.toWasm(tt.Elem, call.Arg(3))
		if err != nil {
			return fail(err, "")
		}
		t, err := wasm.NewTable(tt, init)
		if err != nil {
			return fail(&wasmError{"RangeError", "WebAssembly.Table(): could not allocate table"}, "")
		}
		return num(c.wasmOwn(t)), nil
	})
	set("wasmTableType", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		return num(int64(t.Type().Elem)), nil
	})
	set("wasmTableSize", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		return num(int64(t.Size())), nil
	})
	set("wasmTableGet", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		bits, ok := t.Get(uint32(call.Arg(1).Int()))
		if !ok {
			return fail(&wasmError{"RangeError", "WebAssembly.Table.get(): invalid address"}, "")
		}
		v, err := c.toJS(t.Type().Elem, bits)
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})
	set("wasmTableSet", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		bits, err := c.toWasm(t.Type().Elem, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		if !t.Set(uint32(call.Arg(1).Int()), bits) {
			return fail(&wasmError{"RangeError", "WebAssembly.Table.set(): invalid address"}, "")
		}
		return js.Undefined, nil
	})
	// wasmTableGrow(h, delta, init) -> the previous size, or -1
	set("wasmTableGrow", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		bits, err := c.toWasm(t.Type().Elem, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		prev, ok := t.Grow(uint32(call.Arg(1).Int()), bits)
		if !ok {
			return js.Number(-1), nil
		}
		return num(int64(prev)), nil
	})

	// Globals: values are JavaScript values of the global's type
	globalOf := func(v js.Value) *wasm.Global { g, _ := store().get(v.Int()).(*wasm.Global); return g }
	// wasmGlobalNew(valtype, mutable, value)
	set("wasmGlobalNew", func(call *js.Call) (js.Value, error) {
		gt := wasm.GlobalType{Type: wasm.ValType(call.Arg(0).Int()), Mutable: call.Arg(1).Truthy()}
		bits, err := c.toWasm(gt.Type, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		return num(c.wasmOwn(wasm.NewGlobal(gt, bits))), nil
	})
	set("wasmGlobalType", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return illegal()
		}
		return list(num(int64(g.Type().Type)), js.Bool(g.Type().Mutable)), nil
	})
	set("wasmGlobalGet", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return illegal()
		}
		v, err := c.toJS(g.Type().Type, g.Get())
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})
	set("wasmGlobalSet", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return illegal()
		}
		bits, err := c.toWasm(g.Type().Type, call.Arg(1))
		if err != nil {
			return fail(err, "")
		}
		g.Set(bits)
		return js.Undefined, nil
	})

	// Tags: wasmTagNew(params) -> h; wasmTagParams(h) -> params
	set("wasmTagNew", func(call *js.Call) (js.Value, error) {
		return num(c.wasmOwn(wasm.NewTag(typesOf(call.String(0))))), nil
	})
	set("wasmTagParams", func(call *js.Call) (js.Value, error) {
		t, _ := store().get(call.Arg(0).Int()).(*wasm.Tag)
		if t == nil {
			return illegal()
		}
		return js.Str(typeString(t.Params())), nil
	})
	set("wasmJSTag", func(call *js.Call) (js.Value, error) {
		s := store()
		return num(s.handle(s.jsTag)), nil
	})
}
