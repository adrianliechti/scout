package js

import "testing"

// Functions of CompileBuiltin code read as V8's natives: toString, names,
// no prototype or [[Construct]] for methods, and no stack frames.
func TestBuiltinScripts(t *testing.T) {
	rt := New()
	re := rt.Realm()
	s, err := CompileBuiltin("scout:test.js", `
	  class Thing { constructor() { this.v = 1; } m() { return 1; } }
	  globalThis.Thing = Thing;
	  const define = (o, k, v) => Object.defineProperty(o, k, { value: v, writable: true, configurable: true });
	  define(Thing.prototype, 'walk', function (a, b) { return a + b; });
	  define(Thing.prototype, 'boom', function () { null.x; });
	  define(Thing.prototype, 'callback', function (f) { return f(); });
	  Object.defineProperty(Thing.prototype, 'size', { get() { return 1; }, set(v) {}, configurable: true });
	  define(globalThis, 'helper', function named() { return 2; });
	  globalThis.ns = { run: function () {} };
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := re.Run(s); err != nil {
		t.Fatal(err)
	}
	re.NameBuiltins()
	for _, c := range []struct{ expr, want string }{
		{`String(Thing)`, "function Thing() { [native code] }"},
		{`String(Thing.prototype.walk)`, "function walk() { [native code] }"},
		{`Thing.prototype.walk.name`, "walk"},
		{`Object.getOwnPropertyDescriptor(Thing.prototype, 'size').get.name`, "get size"},
		{`String(Object.getOwnPropertyDescriptor(Thing.prototype, 'size').set)`, "function set size() { [native code] }"},
		{`helper.name`, "named"}, // a method that has a name keeps it
		{`ns.run.name`, "run"},
		{`String(Object.hasOwn(Thing.prototype.walk, 'prototype'))`, "false"},
		{`(() => { try { new (Thing.prototype.walk)(); return 'constructed'; } catch (e) { return e.name; } })()`, "TypeError"},
		{`new Thing().v + ''`, "1"},
		{`String(Thing.prototype.m)`, "function m() { [native code] }"},
		{`String(Math.max)`, "function max() { [native code] }"},
		{`String(Object.getOwnPropertyDescriptor(RegExp, "$&").get)`, `function get ["$&"]() { [native code] }`},
		{`Object.getOwnPropertyDescriptor(RegExp, "$&").get.name`, "get $&"},
		{`String(Object.getOwnPropertyDescriptor(Map, Symbol.species).get)`, "function get [Symbol.species]() { [native code] }"},
		{`String(function f() { return 1 })`, "function f() { return 1 }"},
		// the builtin frame is left out: the stack shows the page's frames only
		{`(() => { try { new Thing().boom(); } catch (e) { return e.stack.split('\n').slice(1).join('|'); } })()`, "    at t:1:28|    at t:1:101"}, // V8 places calls at the method name, or at the ( of a parenthesized callee
		{`new Thing().callback(() => new Error('x').stack.split('\n').length) + ''`, "3"},
	} {
		v, err := re.RunScript("t", c.expr)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got := v.String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
}

// Constructor detection and actually calling [[Construct]] need not agree.
func TestPrimitiveConstructorTargets(t *testing.T) {
	for _, name := range []string{"BigInt", "Symbol"} {
		got := runJS(t, `
			const F = `+name+`;
			class Sub extends F {}
			const result = [Object.getPrototypeOf(Reflect.construct(Object, [], F)) === F.prototype];
			for (const C of [F, Sub]) {
				try { new C(1); result.push("constructed"); }
				catch (e) { result.push(e.name); }
			}
			String(result)`)
		if got != "true,TypeError,TypeError" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestBuiltinArgumentConversions(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`const m = new Map; const v = m.getOrInsertComputed(-0, x => 1 / x); String([v, m.get(0)])`, "Infinity,Infinity"},
		{`let e = new SuppressedError(1,2,"msg",{get cause(){ throw Error() }}); Object.getOwnPropertyNames(e).filter(k=>k!=="stack").join()`, "message,error,suppressed"},
		{`let d = new Date("-000001-07-01T00:00Z"); [d.toDateString().split(" ")[3], d.toString().split(" ")[3], d.toUTCString().split(" ")[3], d.toISOString().slice(0,7)].join()`, "-0001,-0001,-0001,-000001"},
	} {
		if got := runJS(t, tc.src); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.src, got, tc.want)
		}
	}
}
