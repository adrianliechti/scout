package js

import "testing"

// Error messages read as V8's: scripts compare them against Chrome's (bot
// detection collects the messages of a few provoked errors, for one), so
// the expectations are Chrome 158's output for the same code.
func TestV8ErrorMessages(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`new Array(-1)`, "RangeError: Invalid array length"},
		{`[].length = -1`, "RangeError: Failed to set the 'length' property on 'Array': Invalid array length"},
		{`Object.defineProperty([], 'length', { value: -1 })`, "RangeError: Invalid array length"},
		{`(1).toString(1)`, "RangeError: toString() radix argument must be between 2 and 36"},
		{`1n.toString(37)`, "RangeError: toString() radix argument must be between 2 and 36"},
		{`'a'.repeat(-1)`, "RangeError: Invalid count value: -1"},
		{`'a'.repeat(Infinity)`, "RangeError: Invalid count value: Infinity"},
		{`'a'.normalize('x')`, "RangeError: The normalization form should be one of NFC, NFD, NFKC, NFKD."},
		{`String.fromCodePoint(-1)`, "RangeError: Invalid code point -1"},
		{`new ArrayBuffer(-1)`, "RangeError: Invalid array buffer length"},
		{`new Uint8Array(-1)`, "RangeError: Invalid typed array length: -1"},
		{`new Uint8Array(new ArrayBuffer(4), 5)`, "RangeError: Start offset 5 is outside the bounds of the buffer"},
		{`new DataView(new ArrayBuffer(4), 5)`, "RangeError: Start offset 5 is outside the bounds of the buffer"},
		{`BigInt.asIntN(-1, 1n)`, "RangeError: Invalid value: not (convertible to) a safe integer"},
		{`Symbol() + ''`, "TypeError: Cannot convert a Symbol value to a string"},
		{`Symbol() * 1`, "TypeError: Cannot convert a Symbol value to a number"},
		{`+1n`, "TypeError: Cannot convert a BigInt value to a number"},
		{`1n + 1`, "TypeError: Cannot mix BigInt and other types, use explicit conversions"},
		{`1n / 0n`, "RangeError: Division by zero"},
		{`JSON.stringify(1n)`, "TypeError: Do not know how to serialize a BigInt"},
		{`'a' in 'abc'`, "TypeError: Cannot use 'in' operator to search for 'a' in abc"},
		{`Symbol.iterator in 1`, "TypeError: Cannot use 'in' operator to search for 'Symbol(Symbol.iterator)' in 1"},
		{`(() => { const c = 1; c = 2; })()`, "TypeError: Assignment to constant variable."},
		{`(() => { q; let q = 1; })()`, "ReferenceError: Cannot access 'q' before initialization"},
		{`(() => { class A extends Object { constructor() { this.x = 1; } } new A(); })()`, "ReferenceError: Must call super constructor in derived class before accessing 'this' or returning from derived constructor"},
		{`new Date(NaN).toISOString()`, "RangeError: Invalid time value"},
		{`(() => { 'use strict'; Object.freeze({}).a = 1; })()`, "TypeError: Cannot add property a, object is not extensible"},
		{`(() => { 'use strict'; Object.freeze({ a: 1 }).a = 2; })()`, "TypeError: Cannot assign to read only property 'a' of object '#<Object>'"},
		{`(() => { 'use strict'; Object.freeze([1])[0] = 2; })()`, "TypeError: Cannot assign to read only property '0' of object '[object Array]'"},
		{`(() => { 'use strict'; const o = {}; Object.defineProperty(o, 'a', { get() {} }); o.a = 2; })()`, "TypeError: Cannot set property a of #<Object> which has only a getter"},
		{`(() => { 'use strict'; delete Object.freeze({ a: 1 }).a; })()`, "TypeError: Cannot delete property 'a' of #<Object>"},
		{`Object.freeze([]).push(1)`, "TypeError: Cannot add property 0, object is not extensible"},
		{`Object.defineProperty(Object.freeze({}), 'a', { value: 1 })`, "TypeError: Cannot define property a, object is not extensible"},
		{`Object.defineProperty(Object.freeze({ a: 1 }), 'a', { value: 2 })`, "TypeError: Cannot redefine property: a"},
		{`Object.create(1)`, "TypeError: Object prototype may only be an Object or null: 1"},
		{`Object.fromEntries([1])`, "TypeError: Iterator value 1 is not an entry object"},
		{`new Map([1])`, "TypeError: Iterator value 1 is not an entry object"},
		{`new Map(5)`, "TypeError: number 5 is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{`new Set(Symbol())`, "TypeError: symbol is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{`Array.from(undefined)`, "TypeError: undefined is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{`Array.from(null)`, "TypeError: object null is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{`Object.fromEntries(undefined)`, "TypeError: undefined is not iterable"},
		{`Object.fromEntries(null)`, "TypeError: null is not iterable"},
		{`(() => { let a; return [...a]; })()`, "TypeError: a is not iterable"},
		{`[...null]`, "TypeError: null is not iterable"},
		{`(() => { const o = {}; return [...o.p]; })()`, "TypeError: o.p is not iterable"},
		{`(() => { let a; Math.max(...a); })()`, "TypeError: a is not iterable (cannot read property undefined)"},
		{`(() => { const [x] = undefined; })()`, "TypeError: undefined is not iterable"},
		{`(() => { let a = 5; const [x] = a; })()`, "TypeError: a is not iterable"},
		{`(() => { let a, x; [x] = a; })()`, "TypeError: undefined is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{`[].reduce((a, b) => a)`, "TypeError: Reduce of empty array with no initial value"},
		{`[].sort(1)`, "TypeError: The comparison function must be either a function or undefined: 1"},
		{`[1].forEach(1)`, "TypeError: number 1 is not a function"},
		{`[1].map('abc')`, `TypeError: string "abc" is not a function`},
		{`[1].filter(null)`, "TypeError: object null is not a function"},
		{`new Promise({})`, "TypeError: Promise resolver #<Object> is not a function"},
		{`new WeakMap().set(1, 1)`, "TypeError: Invalid value used as weak map key"},
		{`new WeakSet().add(1)`, "TypeError: Invalid value used in weak set"},
		{`Map.prototype.get.call([])`, "TypeError: Method Map.prototype.get called on incompatible receiver [object Array]"},
		{`Set.prototype.add.call(new Date(0), 1)`, "TypeError: Method Set.prototype.add called on incompatible receiver [object Date]"},
		{`/a/.test.call(1)`, "TypeError: Method RegExp.prototype.test called on incompatible receiver 1"},
		{`Promise.prototype.then.call(1)`, "TypeError: Method Promise.prototype.then called on incompatible receiver 1"},
		{`Promise.resolve.call(1)`, "TypeError: PromiseResolve called on non-object"},
		{`Symbol.prototype.toString.call(1)`, "TypeError: Symbol.prototype.toString requires that 'this' be a Symbol"},
		{`Boolean.prototype.valueOf.call(1)`, "TypeError: Boolean.prototype.valueOf requires that 'this' be a Boolean"},
		{`String.prototype.trim.call(null)`, "TypeError: String.prototype.trim called on null or undefined"},
		{`Array.prototype.join.call(undefined)`, "TypeError: Cannot convert undefined or null to object"},
		{`Reflect.construct(() => 1, [])`, "TypeError: () => 1 is not a constructor"},
		{`Reflect.apply({}, null, [])`, "TypeError: Function.prototype.apply was called on #<Object>, which is an object and not a function"},
		{`Atomics.add(new Float64Array(1), 0, 1)`, "TypeError: [object Float64Array] is not an integer typed array."},
		{`(() => { class A { #x; static f(o) { return o.#x } } return A.f({}); })()`, "TypeError: Cannot read private member #x from an object whose class did not declare it"},
		{`(() => { class B { #x; static f(o) { o.#x = 1 } } B.f({}); })()`, "TypeError: Cannot write private member #x to an object whose class did not declare it"},
		{`(() => { const a = {}; a.a = a; JSON.stringify(a); })()`, "TypeError: Converting circular structure to JSON\n    --> starting at object with constructor 'Object'\n    --- property 'a' closes the circle"},
		{`(() => { const a = { b: {} }; a.b.c = a; JSON.stringify(a); })()`, "TypeError: Converting circular structure to JSON\n    --> starting at object with constructor 'Object'\n    |     property 'b' -> object with constructor 'Object'\n    --- property 'c' closes the circle"},
		{`(() => { const a = []; a.push(a); JSON.stringify(a); })()`, "TypeError: Converting circular structure to JSON\n    --> starting at object with constructor 'Array'\n    --- index 0 closes the circle"},
		// SearchGuard's probe: these six, joined.
		{`(() => { const m = []; for (const f of [() => eval('\u0001'), () => undefined.y, () => null.x, () => new Array(-1), () => z8p1, () => (1).toString(1)]) { try { f(); } catch (e) { m.push(e.message); } } return m.join('|'); })()`,
			"Invalid or unexpected token|Cannot read properties of undefined (reading 'y')|Cannot read properties of null (reading 'x')|Invalid array length|z8p1 is not defined|toString() radix argument must be between 2 and 36"},
	} {
		src := `(() => { try { const v = ` + c.src + `; return typeof v === 'string' ? v : 'no throw'; } catch (e) { return e.name + ': ' + e.message; } })()`
		if got := runJS(t, src); got != c.want {
			t.Errorf("%s\n got: %q\nwant: %q", c.src, got, c.want)
		}
	}
}

// eval of a code-like object (V8's ObjectTemplate::SetCodeLike, which
// Blink sets for TrustedScript) compiles its string value; other objects
// are returned as they are.
func TestEvalCodeLike(t *testing.T) {
	r := New()
	re := r.Realm()
	o := re.NewObject()
	if err := o.Set("toString", ObjectValue(re.NewFunction("toString", 0, func(*Call) (Value, error) { return Str("6 * 7"), nil }))); err != nil {
		t.Fatal(err)
	}
	o.SetCodeLike()
	if err := re.Global().Set("code", ObjectValue(o)); err != nil {
		t.Fatal(err)
	}
	if err := re.Global().Set("plain", ObjectValue(re.NewObject())); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ src, want string }{
		{`eval(code)`, "42"},
		{`(0, eval)(code)`, "42"},
		{`eval(plain) === plain`, "true"},
		{`new Function('return ' + code)()`, "42"},
	} {
		v, err := r.RunScript("t.js", c.src)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		if got := r.toString(v).String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}
