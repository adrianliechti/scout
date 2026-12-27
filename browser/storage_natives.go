package browser

import (
	"github.com/adrianliechti/scout/js"
)

// installStorageNatives adds the helpers idb.js and opfs.js use to reach
// the origin's storage (storage.go). Without one (an opaque origin) they
// answer undefined: IndexedDB then keeps its data in the realm, and the
// file system is not available.
func (c *Context) installStorageNatives(n *js.Object) {
	vm := c.realm()
	set := func(name string, f js.Func) { _ = n.Set(name, newFn(vm, name, f)) }
	backend := func() *originStorage { return c.storage() }
	str := func(e string) js.Value { return js.Str(e) }

	// IndexedDB
	set("idbGen", func(call *js.Call) (js.Value, error) {
		s := backend()
		if s == nil {
			return js.Undefined, nil
		}
		return js.Number(float64(s.idbGen(call.String(0)))), nil
	})
	set("idbLoad", func(call *js.Call) (js.Value, error) {
		s := backend()
		if s == nil {
			return js.Null, nil
		}
		t := s.idbLoad(call.String(0))
		if t == nil {
			return js.Null, nil
		}
		return loadValue(vm, t), nil
	})
	set("idbCommit", func(call *js.Call) (js.Value, error) {
		s := backend()
		if s == nil {
			return js.Undefined, nil
		}
		return js.Number(float64(s.idbCommit(call.String(0), storeValue(call.Arg(1))))), nil
	})
	set("idbDelete", func(call *js.Call) (js.Value, error) {
		if s := backend(); s != nil {
			s.idbDelete(call.String(0))
		}
		return js.Undefined, nil
	})
	set("idbList", func(call *js.Call) (js.Value, error) {
		s := backend()
		if s == nil {
			return js.Undefined, nil
		}
		return loadValue(vm, s.idbList()), nil
	})

	// Cache API. An opaque origin has a private cache for this realm only.
	var localCache *originStorage
	cache := func() *originStorage {
		if s := backend(); s != nil {
			return s
		}
		if localCache == nil {
			localCache = newOriginStorage()
		}
		return localCache
	}
	set("cacheNames", func(*js.Call) (js.Value, error) {
		return loadValue(vm, cache().cacheNames()), nil
	})
	set("cacheOpen", func(call *js.Call) (js.Value, error) {
		cache().cacheOpen(call.String(0))
		return js.Undefined, nil
	})
	set("cacheHas", func(call *js.Call) (js.Value, error) {
		return js.Bool(cache().cacheHas(call.String(0))), nil
	})
	set("cacheDelete", func(call *js.Call) (js.Value, error) {
		return js.Bool(cache().cacheDelete(call.String(0))), nil
	})
	set("cacheQuery", func(call *js.Call) (js.Value, error) {
		result := cache().cacheQuery(call.String(0), storeValue(call.Arg(1)), call.String(2))
		return loadValue(vm, result), nil
	})
	set("cachePut", func(call *js.Call) (js.Value, error) {
		cache().cachePut(call.String(0), nlist(storeValue(call.Arg(1))))
		return js.Undefined, nil
	})

	// Origin private file system. Paths are arrays of names from the root;
	// failures are the DOMException names (storage.go), "" success.
	pathArg := func(call *js.Call, i int) []string {
		if isNullish(call.Arg(i)) {
			return nil
		}
		p := exportStrings(call.Arg(i))
		if p == nil {
			p = []string{}
		}
		return p
	}
	num := func(call *js.Call, i int) int64 { return toInt(call.Arg(i)) }
	set("opfsAvailable", func(call *js.Call) (js.Value, error) { return js.Bool(backend() != nil), nil })
	set("opfsGet", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsGet(pathArg(call, 0), call.String(1), call.Bool(2), call.Bool(3))), nil
	})
	set("opfsList", func(call *js.Call) (js.Value, error) {
		list, e := backend().opfsList(pathArg(call, 0))
		if e != "" {
			return str(e), nil
		}
		out := make([]any, len(list))
		for i, x := range list {
			out[i] = []any{x[0], x[1]}
		}
		return toValue(vm, out), nil
	})
	set("opfsRemove", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsRemove(pathArg(call, 0), call.String(1), call.Bool(2))), nil
	})
	set("opfsRemoveSelf", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsRemoveSelf(pathArg(call, 0), call.Bool(1), call.Bool(2))), nil
	})
	set("opfsMove", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsMove(pathArg(call, 0), pathArg(call, 1), call.String(2))), nil
	})
	set("opfsFile", func(call *js.Call) (js.Value, error) {
		snap, e := backend().opfsSnapshot(pathArg(call, 0))
		if e != "" {
			return str(e), nil
		}
		var body js.Value
		if snap.data.id == "" {
			body = vm.NewArrayBuffer(snap.data.mem).Value()
		} else {
			body = newFn(vm, "read", func(call *js.Call) (js.Value, error) {
				data, e := snap.read(num(call, 0), num(call, 1))
				if e != "" {
					return js.Undefined, js.DOMException(e, "The file has changed or cannot be read.")
				}
				return vm.NewArrayBuffer(data).Value(), nil
			})
		}
		return toValue(vm, []any{body, float64(snap.modified.UnixMilli()), snap.typ, float64(snap.data.size)}), nil
	})
	// An open writable or sync handle ends with the document that opened
	// it, as Chrome closes them with their context.
	release := func(f func()) { c.onDispose = append(c.onDispose, f) }
	set("opfsOpenWritable", func(call *js.Call) (js.Value, error) {
		s := backend()
		id, e := s.opfsOpenWritable(pathArg(call, 0), call.Bool(1))
		if e != "" {
			return str(e), nil
		}
		release(func() { s.opfsCloseWritable(id, false) })
		return js.Number(float64(id)), nil
	})
	set("opfsWrite", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsWrite(num(call, 0), num(call, 1), bytesOf(call.Arg(2)))), nil
	})
	set("opfsSeek", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsSeek(num(call, 0), num(call, 1))), nil
	})
	set("opfsTruncate", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsTruncate(num(call, 0), num(call, 1))), nil
	})
	set("opfsCloseWritable", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsCloseWritable(num(call, 0), call.Bool(1))), nil
	})
	set("opfsOpenSync", func(call *js.Call) (js.Value, error) {
		s := backend()
		id, e := s.opfsOpenSync(pathArg(call, 0))
		if e != "" {
			return str(e), nil
		}
		release(func() { s.opfsSyncClose(id) })
		return js.Number(float64(id)), nil
	})
	set("opfsSyncRead", func(call *js.Call) (js.Value, error) {
		b, e := backend().opfsSyncRead(num(call, 0), num(call, 1), num(call, 2))
		if e != "" {
			return str(e), nil
		}
		return vm.NewArrayBuffer(b).Value(), nil
	})
	set("opfsSyncWrite", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsSyncWrite(num(call, 0), num(call, 1), bytesOf(call.Arg(2)))), nil
	})
	set("opfsSyncTruncate", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsSyncTruncate(num(call, 0), num(call, 1))), nil
	})
	set("opfsSyncSize", func(call *js.Call) (js.Value, error) {
		size, e := backend().opfsSyncSize(num(call, 0))
		if e != "" {
			return str(e), nil
		}
		return js.Number(float64(size)), nil
	})
	set("opfsSyncFlush", func(call *js.Call) (js.Value, error) {
		return str(backend().opfsSyncFlush(num(call, 0))), nil
	})
	set("opfsSyncClose", func(call *js.Call) (js.Value, error) {
		backend().opfsSyncClose(num(call, 0))
		return js.Undefined, nil
	})
	_ = n.Set("opfsQuota", js.Int(opfsQuota))
	set("opfsUsage", func(call *js.Call) (js.Value, error) {
		s := backend()
		if s == nil {
			return js.Number(0), nil
		}
		return js.Number(float64(s.opfsUsage())), nil
	})
}
