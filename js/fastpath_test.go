package js

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

// The fast paths of property access on primitives, of object spread and of
// Object.assign must not be told from the general ones.
func TestFastPaths(t *testing.T) {
	tests := []struct{ name, src, want string }{
		// one access site (f), run before and after its cache is outdated
		{"string method replaced", `
			const f = s => s.trim(), out = [f(" a "), f(" a ")], trim = String.prototype.trim;
			String.prototype.trim = () => "new"; out.push(f(" a "));
			String.prototype.trim = trim; out.push(f(" a ")); out.join()`, "a,a,new,a"},
		{"string property added, turned into a getter and deleted", `
			const f = s => s.zz, out = [f("a"), f("a")];
			Object.prototype.zz = 1; out.push(f("a"));
			String.prototype.zz = 2; out.push(f("a"));
			Object.defineProperty(String.prototype, "zz", {get() { "use strict"; return typeof this + this }, configurable: true}); out.push(f("a"), f("b"));
			delete String.prototype.zz; out.push(f("a"));
			delete Object.prototype.zz; out.push(f("a")); out.join()`, ",,1,2,stringa,stringb,1,"},
		{"prototype of a prototype changed", `
			const f = s => s.zz, out = [f("a")];
			Object.setPrototypeOf(String.prototype, {zz: 3}); out.push(f("a"));
			Object.setPrototypeOf(String.prototype, Object.prototype); out.push(f("a")); out.join()`, ",3,"},
		{"one site, many receivers", `
			const f = v => v.toString(), a = {toString: () => "obj"}, out = [];
			for (let i = 0; i < 3; i++) out.push(f("s"), f(1.5), f(true), f(a), f([1, 2]), f(new String("so")), f(2n), f(Symbol("y")));
			out.slice(8).join()`, "s,1.5,true,obj,1,2,so,2,Symbol(y),s,1.5,true,obj,1,2,so,2,Symbol(y)"},
		{"string length and indices", `
			const f = s => s.length, g = (s, i) => s[i]; String.prototype[7] = "seven";
			const out = [f("abc"), f(new String("ab")), f([1]), f({length: 9}), f(String.prototype), g("abc", 1), g("abc", 7), g("abc", 3)];
			delete String.prototype[7]; out.join()`, "3,2,1,9,0,b,seven,"},
		{"object that inherits from String.prototype", `
			const o = Object.create(String.prototype), f = o => o.length, g = o => o.trim;
			[f(o), f(o), g(o) === String.prototype.trim, g(o) === g("")].join()`, "0,0,true,true"},
		{"null and undefined", `
			const f = s => s.trim; f("a"); f("a"); let m = [];
			for (const v of [null, undefined]) try { f(v) } catch (e) { m.push(e.message) } m.join()`,
			"Cannot read properties of null (reading 'trim'),Cannot read properties of undefined (reading 'trim')"},

		{"search in arrays", `
			const o = {}, y = Symbol(), list = [1, "ab", NaN, o, , -0, 2n, y, null, undefined, true, 7, false], s = "a", out = [];
			for (const x of [1, s + "b", NaN, o, undefined, 0, -0, 2n, y, Object(y), null, true, false, "1", 2, {}, 3n, "ac", 1n])
				out.push([list.indexOf(x), list.indexOf(x, 5), list.includes(x), list.includes(x, -4), list.lastIndexOf(x), [].indexOf(x), [1, 2, 3].indexOf(x, 1)].map(Number).join(" "));
			out.join()`, "0 -1 1 0 0 -1 -1,1 -1 1 0 1 -1 -1,-1 -1 1 0 -1 -1 -1,3 -1 1 0 3 -1 -1,9 9 1 1 9 -1 -1,5 5 1 0 5 -1 -1,5 5 1 0 5 -1 -1," +
			"6 6 1 0 6 -1 -1,7 7 1 0 7 -1 -1,-1 -1 0 0 -1 -1 -1,8 8 1 0 8 -1 -1,10 10 1 1 10 -1 -1,12 12 1 1 12 -1 -1,-1 -1 0 0 -1 -1 -1," +
			"-1 -1 0 0 -1 -1 1,-1 -1 0 0 -1 -1 -1,-1 -1 0 0 -1 -1 -1,-1 -1 0 0 -1 -1 -1,-1 -1 0 0 -1 -1 -1"},
		{"search in arrays with inherited elements", `
			const list = [1, , 3, , 5]; Array.prototype[1] = "in"; let calls = 0;
			Object.defineProperty(Array.prototype, 3, {get() { calls++; this.length = 3; return "got" }, configurable: true});
			const out = [list.indexOf("in"), list.includes("in"), list.indexOf(undefined), list.length, calls, list.indexOf(3), [, , 1, , 2].includes(2), [1, 2, , , 4].indexOf("got")];
			delete Array.prototype[1]; delete Array.prototype[3]; out.push([, 1].includes(undefined), [, 1].indexOf(undefined)); out.join()`,
			"1,true,-1,3,1,2,false,3,true,-1"},
		{"a spread copy is its own object", `
			const a = {x: 1, y: {z: 2}}, b = {...a}; b.x = 5; b.n = 1; a.m = 2; a.y.z = 3; const c = {...a}; delete c.x;
			JSON.stringify([a, b, c])`, `[{"x":1,"y":{"z":3},"m":2},{"x":5,"y":{"z":3},"n":1},{"y":{"z":3},"m":2}]`},
		{"spread makes plain properties", `
			const s = Symbol("s"), a = Object.defineProperties({}, {r: {value: 1, enumerable: true}, h: {value: 2}, g: {get: () => 3, enumerable: true}, [s]: {value: 4, enumerable: true}});
			const f = Object.freeze({q: 1, w: 2});
			JSON.stringify([Object.getOwnPropertyDescriptors({...a}), ({...a})[s], Object.getOwnPropertyDescriptor({...f}, "q"), Object.isFrozen({...f})])`,
			`[{"r":{"value":1,"writable":true,"enumerable":true,"configurable":true},"g":{"value":3,"writable":true,"enumerable":true,"configurable":true}},4,{"value":1,"writable":true,"enumerable":true,"configurable":true},false]`},
		{"spread of read-only and of hidden data", `
			const a = Object.defineProperty({x: 1}, "r", {value: 2, enumerable: true}), b = Object.defineProperty({x: 1}, "h", {value: 2, writable: true, configurable: true});
			const c = {...a}, d = {...b}; c.r = 3; JSON.stringify([c, Reflect.ownKeys(d), Object.assign({}, b)])`, `[{"x":1,"r":3},["x"],{"x":1}]`},
		{"spread order and indices", `
			const s = Symbol(), a = {b: 1, [s]: 2, 2: 3, a: 4, 1: 5}, b = {[s]: 0, z: 1, ...a, y: 2};
			Reflect.ownKeys(b).map(String).join() + b[s]`, "1,2,z,b,a,y,Symbol()2"},
		{"rest", `
			const s = Symbol(), {a, ["b"]: b, ...r} = {a: 1, b: 2, c: 3, [s]: 4, 5: 6}, {x, ...none} = {x: 1}, {q, ...all} = {w: 1};
			JSON.stringify([a, b, r, r[s], none, all])`, `[1,2,{"5":6,"c":3},4,{},{"w":1}]`},
		{"spread of a dictionary with deleted keys", `
			const d = {}; for (let i = 0; i < 80; i++) d["k" + i] = i; for (let i = 0; i < 80; i++) if (i % 9) delete d["k" + i];
			const c = {...d}, e = Object.assign({}, d), {k9, ...r} = d; c.k9 = -1; JSON.stringify([d, c, e, r])`,
			`[{"k0":0,"k9":9,"k18":18,"k27":27,"k36":36,"k45":45,"k54":54,"k63":63,"k72":72},` +
				`{"k0":0,"k9":-1,"k18":18,"k27":27,"k36":36,"k45":45,"k54":54,"k63":63,"k72":72},` +
				`{"k0":0,"k9":9,"k18":18,"k27":27,"k36":36,"k45":45,"k54":54,"k63":63,"k72":72},` +
				`{"k0":0,"k18":18,"k27":27,"k36":36,"k45":45,"k54":54,"k63":63,"k72":72}]`},
		{"spread of others", `
			JSON.stringify([{...[1, 2]}, {..."ab"}, {...null}, {...1}, {...new Date(0)}, {...class { static a = 1 }}, {...new Proxy({p: 1}, {})}, {...Object.create({i: 1})}])`,
			`[{"0":1,"1":2},{"0":"a","1":"b"},{},{},{},{"a":1},{"p":1},{}]`},

		{"assign to setters that change the source", `
			const log = [], from = {a: 1, b: 2, c: 3, d: 4}, to = {set a(v) { log.push("a" + v); from.b = 20; delete from.c; from.e = 5; }, set b(v) { log.push("b" + v) }};
			Object.assign(to, from); JSON.stringify([log, Object.keys(to), to.d, from])`,
			`[["a1","b20"],["a","b","d"],4,{"a":1,"b":20,"d":4,"e":5}]`},
		{"assign with a symbol among the keys", `
			const s = Symbol("s"), log = [], to = new Proxy({}, {set(t, k, v) { log.push(String(k) + v); return true }});
			Object.assign(to, {a: 1, [s]: 2, b: 3}); log.join()`, "a1,b3,Symbol(s)2"},
		{"assign to a frozen object", `
			let m; try { Object.assign(Object.freeze({a: 1}), {a: 2}) } catch (e) { m = e.message } m`,
			"Cannot assign to read only property 'a' of object '#<Object>'"},
		{"assign to itself and to an array", `
			const o = {a: 1, b: 2}, a = [1]; Object.assign(o, o, {b: 3}); Object.assign(a, {length: 3, x: 1}); JSON.stringify([o, a, a.x])`,
			`[{"a":1,"b":3},[1,null,null],1]`},
		{"assign to a prototype in use", `
			class A {} const a = new A, f = o => o.m, out = [f(a), f(a)]; Object.assign(A.prototype, {m: 1}); out.push(f(a)); out.join()`, ",,1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := runJS(t, tt.src); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestToInt32(t *testing.T) {
	want := func(f float64) int32 { // §7.1.6 by the letter
		if f != f || math.IsInf(f, 0) {
			return 0
		}
		m := math.Mod(math.Trunc(f), 1<<32)
		if m < 0 {
			m += 1 << 32
		}
		return int32(uint32(m))
	}
	check := func(f float64) {
		if got := toInt32f(f); got != want(f) {
			t.Fatalf("toInt32f(%v) = %d, want %d", f, got, want(f))
		}
	}
	for _, f := range []float64{0, math.Copysign(0, -1), .5, -.5, 1 << 31, 1<<31 - 1, -1 << 31, -1<<31 - 1, -1<<31 - .5, 1 << 32, 1<<32 + 1.5,
		1 << 53, 1 << 62, -1 << 62, 1 << 63, -1 << 63, 1 << 64, 1e300, -1e300, math.NaN(), math.Inf(1), math.Inf(-1), math.SmallestNonzeroFloat64} {
		check(f)
		check(math.Nextafter(f, math.Inf(1)))
		check(math.Nextafter(f, math.Inf(-1)))
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 200000 {
		check(math.Ldexp(rnd.Float64()*2-1, rnd.IntN(100)))
	}
}

// TestStrings builds strings of the lengths and kinds that are kept in
// different ways, and has them used as keys, compared and cut.
func TestStrings(t *testing.T) {
	r := New()
	for _, unit := range []string{"a", "é", "漢", "\\ud83d"} {
		for _, n := range []int{0, 1, 2, 15, 16, 17, 31, 32, 33, 64, 255, 256, 257, 1000} {
			v, err := r.RunScript("a.js", fmt.Sprintf(`(function () {
				var unit = '%s', n = %d, s = '', want = [];
				for (var i = 0; i < n; i++) { s += i %% 3 ? 'x' : unit; want.push(i %% 3 ? 120 : unit.charCodeAt(0)) }
				var same = '';
				for (var i = n - 1; i >= 0; i--) same = (i %% 3 ? 'x' : unit) + same;
				var o = {}; o[s] = 1;
				var cut = '';
				for (var i = 0; i < n; i += 7) cut += s.substring(i, i + 7);
				if (s.length != n) return 'length ' + s.length;
				if (s !== same || s !== cut || s < same || s > cut) return 'differs';
				if (n && (s === s.slice(1) || s === 'y' + s.slice(1) || s === s.slice(0, -1) + 'y')) return 'the same';
				if (o[same] !== 1 || o[cut] !== 1 || o[s + 'z'] !== undefined) return 'key';
				for (var i = 0; i < n; i++) if (s.charCodeAt(i) !== want[i] || same.at(i) !== cut[i]) return 'unit ' + i;
				if (n && (s + s).indexOf(s + unit) !== 0 || (s + s).indexOf(s + 'y') !== -1) return 'indexOf';
				if (s.toUpperCase().toLowerCase() !== s) return 'case';
				return 'ok';
			})()`, unit, n))
			if err != nil {
				t.Fatal(err)
			}
			if got := v.String(); got != "ok" {
				t.Errorf("%d of %s: %s", n, unit, got)
			}
		}
	}
}

// No bits that a script or a host may have for a NaN are another value.
func TestNumbersOfAnyBits(t *testing.T) {
	r := New()
	v, err := r.RunScript("a.js", `(function () {
		var ints = new BigUint64Array(64), floats = new Float64Array(ints.buffer), view = new DataView(ints.buffer), singles = new Float32Array(ints.buffer);
		for (var i = 0; i < 40; i++) ints[i] = 0xffffffffffffffffn - BigInt(i);
		for (; i < 48; i++) ints[i] = 0x7fffffffffffffffn - BigInt(i);
		for (; i < 56; i++) ints[i] = 0xfff0000000000001n + BigInt(i);
		for (; i < 64; i++) ints[i] = BigInt(i); // (the smallest numbers)
		var bad = [];
		function check(how, i, v) {
			if (typeof v !== 'number' || v === v === i < 56 || i >= 56 && v !== i * 5e-324) bad.push(how + ' ' + i + ' ' + typeof v);
		}
		function direct(a, i) { return a[i] }
		function either(a, i) { var v = a[i]; return v }
		for (var n = 0; n < 300; n++) {
			for (i = 0; i < 64; i++) {
				check('direct', i, direct(floats, i));
				if (n % 2) check('either', i, either(floats, i)); else either([1, 2, 3], 1);
				if (n < 3) check('view', i, view.getFloat64(i * 8, true));
			}
			for (i = 0; i < 112; i++) if (typeof singles[i] !== 'number') bad.push('single ' + i);
		}
		floats.forEach(function (v, i) { check('forEach', i, v) });
		Array.from(floats).forEach(function (v, i) { check('from', i, v) });
		floats.slice().sort().forEach(function (v, i) { if (typeof v !== 'number') bad.push('sort') });
		return bad.slice(0, 5).join();
	})()`)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.String(); got != "" {
		t.Error(got)
	}
	for i := range uint64(64) {
		if v := Number(math.Float64frombits(^i)); !v.IsNumber() || v.Float() == v.Float() {
			t.Errorf("NaN %d: %v", i, v.Kind())
		}
	}
}

// TestTypedArrayCopies makes typed arrays of each kind from those of each
// other, some of which copy their bytes. The hash of the elements is
// node's.
func TestTypedArrayCopies(t *testing.T) {
	got := runJS(t, `
const kinds = [Int8Array, Uint8Array, Uint8ClampedArray, Int16Array, Uint16Array, Int32Array, Uint32Array, Float32Array, Float64Array];
const out = [];
for (const A of kinds) {
	const a = new A([1, 200, -1, 70000, 3000000000, 1.5, 255]);
	for (const B of kinds) {
		const b = new B(a), c = new B(9);
		c.set(a, 1);
		out.push(b.join() + "|" + c.join() + "|" + b.slice(1, 3).join());
	}
}
let h = 0;
const s = out.join("\n");
for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0;
s.length + " " + h`)
	if want := "5233 1552567689"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestVariableLengthTypedArrays(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`const a = new Int32Array(1); String([a.with(-0.5, 42)[0], Reflect.has(a, "-0")])`, "42,false"},
		{`const b = new ArrayBuffer(4, {maxByteLength:8});
			const a = new Int8Array(b,0,4);
			const result = [Reflect.preventExtensions(a),Reflect.preventExtensions(new Int8Array(b,0,0))];
			b.resize(0); result.push(Reflect.preventExtensions(a)); b.resize(4);
			String([...result, a.length, Reflect.isExtensible(a)])`, "false,false,false,4,true"},
		{`const b = new SharedArrayBuffer(4,{maxByteLength:8});
			String([Reflect.preventExtensions(new Int8Array(b,0,4)), Reflect.preventExtensions(new Int8Array(b))])`, "true,false"},
		{`const log = [], target = new Proxy(function Target(){}, {get() {log.push('get'); return null;}});
			for (const C of [ArrayBuffer,SharedArrayBuffer]) {
				try { Reflect.construct(C,[2,{maxByteLength:1}],target); }
				catch(e) { log.push(e.name); }
				Reflect.construct(C,[1,{maxByteLength:1}],target);
			}
			String(log)`, "RangeError,get,RangeError,get"},
	} {
		if got := runJS(t, tc.src); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.src, got, tc.want)
		}
	}
}

// Warm the specialized push paths before adding a setter to the prototype.
func TestArrayInheritedIndex(t *testing.T) {
	got := runJS(t, `
		function push(a, v) { return a.push(v); }
		const a = [], b = [];
		for (let i=0; i<1000; i++) {
			push(a,i); a.pop();
			push(b,i); b.pop();
		}
		let calls = 0, receiver;
		Object.defineProperty(Array.prototype, "0", {
			set(v) { calls += v; receiver = this; }, configurable:true
		});
		try {
			for (let i=0; i<1000; i++) { push(a,1); a.length = 0; }
			push(a, 2);
		} finally { delete Array.prototype[0]; }
		[calls, receiver === a, a.length, 0 in a].join()`)
	if got != "1002,true,1,false" {
		t.Fatal(got)
	}
}

func TestArrayObservableOrder(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"own length", `
			const a = [1, 2, 3], receiver = {};
			let calls = 0;
			Object.setPrototypeOf(a, { set length(v) { calls++ } });
			a.length = 0;
			Reflect.set(a, "length", 2, receiver);
			Object.defineProperty(a, "length", { writable: false });
			const ok = Reflect.set(a, "length", { valueOf() { calls++; return 0 } });
			[a.length, 0 in a, calls, receiver.length, ok].join()`, "0,false,0,2,false"},
		{"sort holes", `
			const log=[];
			const a=new Proxy({1:3,length:3},{
				has(t,k){ log.push("has"+k); return k in t; },
				deleteProperty(t,k){ log.push("del"+k); return delete t[k]; }
			});
			Array.prototype.sort.call(a);
			log.join()`, "has0,has1,has2,del1,del2"},
		{"single item", `
			const a = {length:1, get 0(){throw Error("read index")}};
			Array.prototype.sort.call(a) === a`, "true"},
		{"sort snapshot", `
			const a=[3,,undefined,2,1];
			const b=a.toSorted((x,y)=>{ a.length=0; return x-y });
			[b.join(":"), 3 in b, 4 in b, a.length].join()`, "1:2:3::,true,true,0"},
		{"inherited", `
			let a = [1,,3], b, c;
			Object.prototype[1] = 2;
			try { b = a.concat(); c = a.slice(); }
			finally { delete Object.prototype[1]; }
			b.join("") + ":" + c.join("")`, "123:123"},
		{"reverse", `
			let a = {get 0(){delete this[1]; return 3}, 1:4, length:2};
			Array.prototype.reverse.call(a);
			[0 in a, a[1]].join()`, "false,3"},
		{"reentrant length", `
			const a = [1,2];
			const n = {valueOf() { Object.defineProperty(a,"length",{writable:false}); return 1; }};
			[Reflect.defineProperty(a,"length",{value:n}), a.length].join()`, "false,2"},
		{"reentrant next", `
			let seen, iter = Array.prototype.keys.call({get length() {
				if (seen === undefined) { seen = -1; seen = iter.next().value; }
				return 2;
			}});
			[iter.next().value, seen, iter.next().value].join()`, "0,0,1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runJS(t, tc.src); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestURIProcessing(t *testing.T) {
	r := New()
	plain := NewString("https://example.test/#ok?abc=123")
	if r.uriEncode(plain, &uriSafe) != plain || r.uriDecode(plain, "") != plain {
		t.Fatal("unmodified URI was copied")
	}
	for _, tt := range []struct{ src, want string }{
		{`decodeURI("x%20%2f%EF%BF%BD%3F%23%40z")`, "x %2f\uFFFD%3F%23%40z"},
		{`decodeURIComponent("%ef%bf%bd%2F%3f%23%40")`, "\uFFFD/?#@"},
		{`encodeURIComponent("Café 中 \u{1F49A} /")`, "Caf%C3%A9%20%E4%B8%AD%20%F0%9F%92%9A%20%2F"},
		{`decodeURI("a\uD800%20%F0%9F%92%9A\uDC00").length`, "6"},
		{`["%", "%0", "%0g", "%80", "%C0%AF", "%E0%80%80", "%ED%A0%80", "%F4%90%80%80", "%EF%BF", "%EF%BF%00"].every(s =>
            [decodeURI, decodeURIComponent].every(fn => {try {fn(s)} catch(e){return e instanceof URIError}}))`, "true"},
		{`["\ud800","\ud800a","\udc00"].every(s =>
            [encodeURI, encodeURIComponent].every(fn => {try {fn(s)} catch(e){return e instanceof URIError}}))`, "true"},
	} {
		if got := runJS(t, tt.src); got != tt.want {
			t.Errorf("%s = %q, want %q", tt.src, got, tt.want)
		}
	}
}

func TestDecimalRounding(t *testing.T) {
	// Include ties that round down with round-to-even, a negative scale,
	// carries that change notation, and the representable value just below
	// the mathematical 10^-21.
	for _, tt := range []struct{ src, want string }{
		{"(1.25).toFixed(1)", "1.3"},
		{"(-1.75).toFixed(1)", "-1.8"},
		{"(1.005).toFixed(2)", "1.00"},
		{"(-0).toFixed(2)", "0.00"},
		{"(-0.004).toFixed(2)", "-0.00"},
		{"(125).toExponential(1)", "1.3e+2"},
		{"(1251).toExponential(1)", "1.3e+3"},
		{"(1249).toExponential(1)", "1.2e+3"},
		{"(-0).toExponential()", "0e+0"},
		{"(9.99).toExponential(1)", "1.0e+1"},
		{"(1050).toPrecision(2)", "1.1e+3"},
		{"(1e-21).toPrecision(16)", "9.999999999999999e-22"},
		{"(0.00000099999).toPrecision(2)", "0.0000010"},
		{"(-0).toPrecision(3)", "0.00"},
		{"Number.MIN_VALUE.toPrecision(2)", "4.9e-324"},
		{"Number.MAX_VALUE.toPrecision(2)", "1.8e+308"},
		{"(1e23).toPrecision(100).length", "101"},
		{"(-1e20).toFixed(100).length", "123"},
	} {
		if got := runJS(t, tt.src); got != tt.want {
			t.Errorf("%s = %q, want %q", tt.src, got, tt.want)
		}
	}
}
