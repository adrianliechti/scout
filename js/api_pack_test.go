package js

import (
	"runtime"
	"sync"
	"testing"
)

// What Pack takes, and what it leaves to others: for the same runtime, and for
// another one.
func TestPack(t *testing.T) {
	r := New()
	a := r.NewRealm()
	for name, b := range map[string]*Realm{"same runtime": r.NewRealm(), "another runtime": New().NewRealm()} {
		t.Run(name, func(t *testing.T) { testPack(t, a, b) })
	}
}

func testPack(t *testing.T, a, b *Realm) {
	clone := func(src, check string) {
		t.Helper()
		v, err := a.RunScript("value.js", "("+src+")")
		if err != nil {
			t.Fatal(err)
		}
		q, ok := a.Pack(v, nil, false)
		if !ok {
			t.Errorf("%s was not cloned", src)
			return
		}
		again := q.Copy()
		c, moved := q.Unpack(b)
		if moved != nil {
			t.Errorf("%s moved %v", src, moved)
		}
		_ = b.Global().Set("v", c)
		if got, err := b.RunScript("check.js", check); err != nil || !got.StrictEquals(True) {
			t.Errorf("%s: %s is %v, error %v", src, check, got, err)
		}
		// Once more, whatever became of the first one.
		_, _ = b.RunScript("change.js", `if (v instanceof Object && ArrayBuffer.isView(v.f)) v.f.fill(0)`)
		c, _ = again.Unpack(b)
		_ = b.Global().Set("v", c)
		if got, err := b.RunScript("check.js", check); err != nil || !got.StrictEquals(True) {
			t.Errorf("%s again: %s is %v, error %v", src, check, got, err)
		}
		if _, ok := a.Pack(v, nil, false); !ok { // (the objects are as they were)
			t.Errorf("%s was not cloned again", src)
		}
	}
	clone(`undefined`, `v === undefined`)
	clone(`"text"`, `v === "text"`)
	clone(`12345678901234567890n`, `v === 12345678901234567890n`)
	clone(`{b: 1, a: [1.5, -0, NaN, null, undefined, true, "s", 2n], 2: "x", 1: {}}`,
		`Object.keys(v).join() === "1,2,b,a" && v.a.length === 8 && Object.is(v.a[1], -0) && v.a[2] !== v.a[2] && v.a[3] === null && 4 in v.a && v.a[6] === "s" && v.a[7] === 2n`)
	clone(`{o: {}, l: [[]]}`, `[v, v.o].every(o => Object.getPrototypeOf(o) === Object.prototype) && Array.isArray(v.l[0]) && v.l[0] instanceof Array`)
	clone(`[1, , 3]`, `v.length === 3 && !(1 in v)`)
	clone(`(() => { const o = {n: 1}, c = [o, o]; c.push(c); o.c = c; return c })()`, `v[0] === v[1] && v[2] === v && v[0].c === v`)
	clone(`Object.freeze({a: Object.preventExtensions({b: 1}), c: [1]})`, `(v.a.x = 2, v.b = 1, v.c.push(2), v.a.x === 2 && v.b === 1 && v.c.length === 2)`)
	clone(`Object.defineProperty({a: 1, [Symbol.iterator]: 2}, "hidden", {value: 3})`, `Reflect.ownKeys(v).join() === "a"`)
	clone(`Object.assign(Object.create(null), {a: 1})`, `Object.getPrototypeOf(v) === Object.prototype && v.a === 1`)
	clone(`JSON.parse('{"__proto__": {"x": 1}}')`, `Object.hasOwn(v, "__proto__") && v.x === undefined`)
	clone(`Object.fromEntries(Array.from({length: 300}, (_, i) => ["k" + i, i]))`, `Object.keys(v).length === 300 && v.k299 === 299 && Object.keys(v)[7] === "k7"`)
	clone(`(() => { const o = {a: 1, b: 2, c: 3}; delete o.a; o.a = 4; return o })()`, `JSON.stringify(v) === '{"b":2,"c":3,"a":4}'`)
	clone(`(() => { const f = new Float32Array([1, 2, 3, 4]); return {f, part: f.subarray(1, 3), buf: f.buffer} })()`,
		`v.f instanceof Float32Array && v.f.join() === "1,2,3,4" && v.part.join() === "2,3" && v.part.buffer === v.buf && v.f.buffer === v.buf`)

	// what an atom or a rope of the sender's is to the receiver
	clone(`(() => { let s = "k"; for (let i = 0; i < 40; i++) s += i; const o = {[s]: s}; o[s + "ü"] = s + "ü"; return {o, s} })()`,
		`v.o[v.s] === v.s && v.o[v.s + "ü"] === v.s + "ü" && Object.keys(v.o)[0] === v.s`)
	clone(`new Map([["a", {n: 1}], [NaN, 2], [-0, 3], [7n, 4]])`,
		`v instanceof Map && v.size === 4 && v.get("a").n === 1 && v.get(NaN) === 2 && v.get(0) === 3 && v.get(7n) === 4 && [...v.keys()][0] === "a" && v.set("b", 5).get("b") === 5`)
	clone(`(() => { const k = {}, m = new Map([[k, k], ["self", 0], ["gone", 1]]); m.delete("gone"); m.set("self", m); return {k, m} })()`,
		`v.m.get(v.k) === v.k && v.m.get("self") === v.m && v.m.size === 2`)
	clone(`new Set(Array.from({length: 1000}, (_, i) => "s" + i % 500))`, `v instanceof Set && v.size === 500 && v.has("s499") && !v.has("s500") && [...v][2] === "s2"`)
	clone(`[new Map, new Set, new Map([[1, 2]])]`, `v[0].size === 0 && v[1].size === 0 && v[2].get(1) === 2 && v[0].set(1, 1).size === 1`)
	clone(`(() => { const d = new Date(1e12); return [d, d, new Date(NaN)] })()`, `v[0] instanceof Date && +v[0] === 1e12 && v[0] === v[1] && isNaN(v[2])`)
	clone(`(() => { const r = /a(b)?\//giu; r.lastIndex = 2; return r })()`, `v instanceof RegExp && v.source === "a(b)?\\/" && v.flags === "giu" && v.lastIndex === 0 && v.test("xAB/")`)
	clone(`[Object(1), Object("text"), Object(true), Object(3n)]`, `v[0] instanceof Number && v[0] == 1 && v[1].length === 4 && v[2] instanceof Boolean && v[3] + 1n === 4n`)
	clone(`(() => { const b = new ArrayBuffer(8), d = new DataView(b, 2, 4); d.setInt16(0, 300); return {d, b} })()`, `v.d instanceof DataView && v.d.buffer === v.b && v.d.byteOffset === 2 && v.d.byteLength === 4 && v.d.getInt16(0) === 300`)
	clone(`new (class A { x = 1; #y = 2; static z = 3; get w() { return 4 } })`, `Object.getPrototypeOf(v) === Object.prototype && JSON.stringify(v) === '{"x":1}'`)
	clone(`Object.create({inherited: 1}, {own: {value: 2, enumerable: true}})`, `v.own === 2 && v.inherited === undefined`)
	clone(`new (class M extends Map { extra = 1 })([[1, 2]])`, `v.constructor === Map && v.get(1) === 2 && v.extra === undefined`)

	for _, src := range []string{
		`{get a() { called = true }}`, `{f() {}}`, `[Symbol()]`, `new Proxy({}, {ownKeys() { called = true }})`, `{a: new Proxy([], {})}`,
		`new (class A extends Array {})`, `new Error`, `new WeakMap`, `Promise.resolve()`, `new Map([[1, () => 1]])`, `new Set([Symbol()])`,
		`new (class A { get [Symbol.toStringTag]() { return "A" } })`, `Object.create(Object.create(Array.prototype))`,
		`Object.assign([1], {extra: 2})`, `Object.freeze([1])`, `"ab".match(/(a)/)`, `(() => { const a = []; a[1e7] = 1; return a })()`, `(function() { return arguments })(1)`,
		`new SharedArrayBuffer(4)`, `new ArrayBuffer(4, {maxByteLength: 8})`, `(() => { const b = new ArrayBuffer(4); b.transfer(); return b })()`,
		`new DataView(new ArrayBuffer(4, {maxByteLength: 8}))`, `(() => { let o = {}; for (let i = 0; i < 5000; i++) o = {o}; return o })()`,
	} {
		v, err := a.RunScript("value.js", "globalThis.called = false; globalThis.src = ["+src+", {shared: 1}]; src")
		if err != nil {
			t.Fatal(src, err)
		}
		if _, ok := a.Pack(v, nil, false); ok {
			t.Errorf("%s was cloned", src)
		}
		// Nothing ran, and the objects are as they were.
		if got, err := a.RunScript("check.js", `!called && src.length === 2 && src.push(1) === 3 && src[1].shared === 1`); err != nil || !got.StrictEquals(True) {
			t.Errorf("%s: after that %v, error %v", src, got, err)
		}
	}
	// An object of another realm is not plain here.
	v, _ := a.rt.NewRealm().RunScript("value.js", `({})`)
	if _, ok := a.Pack(v, nil, false); ok {
		t.Error("another realm's object was cloned")
	}
}

func TestPackTransfer(t *testing.T) {
	a, b := New().NewRealm(), New().NewRealm()
	get := func(src string) Value {
		t.Helper()
		v, err := a.RunScript("value.js", src)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := get(`f = new Float64Array([1, 2, 3]); other = new ArrayBuffer(2); ({f, n: 1})`)
	buf, other := get(`f.buffer`), get(`other`)
	before, _ := buf.Object().Bytes()
	q, ok := a.Pack(v, []Value{buf, other}, false)
	if !ok {
		t.Fatal("not cloned")
	}
	c, moved := q.Unpack(b)
	if len(moved) != 2 {
		t.Fatalf("moved %v", moved)
	}
	if after, _ := moved[0].Object().Bytes(); len(after) != 24 || &after[0] != &before[0] {
		t.Error("the bytes were copied")
	}
	_ = b.Global().Set("v", c)
	_ = b.Global().Set("moved", moved[0])
	_ = b.Global().Set("other", moved[1])
	if got, err := b.RunScript("check.js", `v.f.join() === "1,2,3" && v.f.buffer === moved && other.byteLength === 2`); err != nil || !got.StrictEquals(True) {
		t.Errorf("moved: %v, error %v", got, err)
	}
	if got := get(`f.length === 0 && f.buffer.detached && other.detached`); !got.StrictEquals(True) {
		t.Error("the buffers were not detached")
	}
	// If something can't be cloned, nothing moves.
	v = get(`g = new Uint8Array(4); ({g, no: () => {}})`)
	buf = get(`g.buffer`)
	if _, ok := a.Pack(v, []Value{buf}, false); ok || buf.Object().IsDetached() {
		t.Error("a buffer moved without its message")
	}
	for _, list := range [][]Value{{buf, buf}, {other}, {get(`g`)}, {Int(1)}} {
		if _, ok := a.Pack(Undefined, list, false); ok {
			t.Errorf("transferred %v", list)
		}
	}
}

// Two runtimes at work at the same time, which the race detector watches: what
// one packs, it goes on using while the other unpacks it.
func TestPackBetweenRuntimes(t *testing.T) {
	a, b := New().NewRealm(), New().NewRealm()
	v, err := a.RunScript("value.js", `
		var v = {list: [], map: new Map(), when: new Date(5)};
		for (let i = 0; i < 2000; i++) { let s = "key"; s += i; s += "é"; v.list.push({[s]: s, n: i, s}); v.map.set(s, v.list[i]) }
		v`)
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan *Packed, 8)
	var wg sync.WaitGroup
	wg.Go(func() {
		for q := range ch {
			c, _ := q.Unpack(b)
			_ = b.Global().Set("v", c)
			if got, err := b.RunScript("check.js", `v.list.every((o, i) => o[o.s] === o.s && o.s === "key" + i + "é" && v.map.get(o.s) === o) && +v.when === 5`); err != nil || !got.StrictEquals(True) {
				t.Errorf("got %v, error %v", got, err)
			}
		}
	})
	for range 30 {
		q, ok := a.Pack(v, nil, false)
		if !ok {
			t.Error("not packed")
			break
		}
		ch <- q
		if _, err := a.RunScript("go-on.js", `for (const o of v.list) { o[o.s]; v.map.get(o.s); ({})[o.s] = 1 }`); err != nil {
			t.Fatal(err)
		}
	}
	close(ch)
	wg.Wait()
	runtime.KeepAlive(v)
}

// A SharedArrayBuffer's memory is the same after, also where it grows.
func TestPackShared(t *testing.T) {
	a, b := New().NewRealm(), New().NewRealm()
	v, err := a.RunScript("value.js", `
		var sab = new SharedArrayBuffer(8), grow = new SharedArrayBuffer(4, {maxByteLength: 64});
		var i32 = new Int32Array(sab), all = new Uint8Array(grow);
		i32[0] = 7; [sab, i32, grow]`)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Pack(v, nil, false); ok {
		t.Error("shared memory was cloned where it may not be")
	}
	q, ok := a.Pack(v, nil, true)
	if !ok {
		t.Fatal("not packed")
	}
	c, _ := q.Unpack(b)
	_ = b.Global().Set("v", c)
	check := func(re *Realm, src string) {
		t.Helper()
		if got, err := re.RunScript("check.js", src); err != nil || !got.StrictEquals(True) {
			t.Errorf("%s is %v, error %v", src, got, err)
		}
	}
	check(b, `v[0] instanceof SharedArrayBuffer && v[1].buffer === v[0] && v[1][0] === 7 && Atomics.add(v[1], 1, 5) === 0`)
	check(a, `i32[1] === 5 && (i32[0] = 8) === 8`)
	check(b, `v[1][0] === 8 && v[2].growable && v[2].byteLength === 4 && (v[2].grow(32), v[2].byteLength === 32) && (new Uint8Array(v[2])[20] = 9) === 9`)
	check(a, `grow.byteLength === 32 && all.length === 32 && all[20] === 9 && (grow.grow(40), all[20] === 9)`)
	check(a, `try { grow.grow(20); false } catch (e) { e instanceof RangeError }`)
}
