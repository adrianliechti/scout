package js

import "testing"

// The cache of instanceof takes builtin constructors, not what only looks
// like them.
func TestInstanceofBuiltin(t *testing.T) {
	compileAtOnce(t)
	r := New()
	v, err := r.RunScript("instanceof.js", `
		const is = new Function("v", "C", "return v instanceof C");
		const log = [];
		const all = (v, ...cs) => { for (let i = 0; i < 50; i++) for (const [C, want] of cs) if (is(v, C) !== want) log.push(String(C.name) + " at " + i) };
		const date = new Date, list = [], Bound = Date.bind(null), BoundF = (function F() {}).bind(null);
		all(date, [Date, true], [Number, false], [Object, true], [Array, false], [Bound, true], [BoundF, false]);
		all(list, [Array, true], [Object, true], [Map, false], [Bound, false]);
		all(1, [Number, false], [Bound, false]); all(null, [Object, false]);
		const site = (v) => v instanceof Date;
		for (let i = 0; i < 50; i++) if (!site(date) || site(list)) log.push("site");
		// a bound function with the properties of a constructor
		const fake = Date.bind(null); Object.defineProperty(fake, "prototype", {value: Array.prototype});
		for (let i = 0; i < 50; i++) if (is(list, fake) || !is(date, fake)) log.push("fake");
		// changes that the cache has to hear of
		Object.defineProperty(Number, Symbol.hasInstance, {value: () => true, configurable: true});
		all(1, [Number, true]); delete Number[Symbol.hasInstance]; all(1, [Number, false]);
		const proto = Object.getPrototypeOf(Map); Object.setPrototypeOf(Map, {__proto__: proto, [Symbol.hasInstance]: () => true});
		all(list, [Map, true]); Object.setPrototypeOf(Map, proto); all(list, [Map, false]);
		Object.setPrototypeOf(date, Array.prototype); all(date, [Date, false], [Array, true]);
		for (let i = 0; i < 50; i++) try { is({}, Math); log.push("Math") } catch (e) { if (!(e instanceof TypeError)) log.push(e) }
		for (let i = 0; i < 50; i++) if (is(list, new Proxy(Array, {})) !== true) log.push("proxy");
		log.join() || "ok"`)
	if err != nil || v.String() != "ok" {
		t.Errorf("got %v, error %v", v, err)
	}
}
