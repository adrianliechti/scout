package js

import "testing"

func TestForwardArguments(t *testing.T) {
	got := mustRun(t, New().Realm(), `
		function join() { return Array.prototype.join.call(arguments, ",") }
		function forward() {
			if (arguments.callee !== forward) throw Error("callee");
			arguments.extra = 7;
			return join.apply(null, arguments);
		}
		function mapped(x, y, z) {
			x = 4;
			arguments[1] = 5;
			if (y !== 5) throw Error("parameter alias");
			Object.defineProperty(arguments, "2", {value: 6, writable: false});
			z = 8;
			return Reflect.apply(join, null, arguments);
		}
		function dup(x, x) { x = 20; return join.apply(null, arguments) }
		function hole(x, y) {
			const a = arguments;
			delete a[0];
			Object.setPrototypeOf(a, {get 0() { y = 12; return 11 }});
			return join.apply(null, a);
		}
		function changed() {
			let reads = 0;
			Object.defineProperty(arguments, "length", {get() { return ++reads }});
			return join.apply(null, arguments) + ":" + reads;
		}
		for (let i = 0; i < 1000; i++) {
			if (forward(1, 2, 3) !== "1,2,3" || forward() !== "") throw Error("forward");
			if (mapped(1, 2, 3, 7) !== "4,5,6,7") throw Error("mapped");
			if (dup(1) !== "1" || dup(1,2) !== "1,20") throw Error("duplicate");
			if (hole(1,2) !== "11,12") throw Error("prototype");
			if (changed(8,9) !== "8:1") throw Error("length");
		}
		"ok"
	`)
	if got.String() != "ok" {
		t.Fatal(got)
	}
}

func TestRestrictedFunctionAccessors(t *testing.T) {
	re := New().Realm()
	got := mustRun(t, re, `
		function ordinary(n) {
			return ordinary.caller === outer && ordinary.arguments[0] === n;
		}
		function outer(n) { return ordinary(n); }
		const restricted = [
			function strict(){ "use strict"; }, () => {}, function*(){},
			async function(){}, class C {}, ordinary.bind(null), Object, {}
		];
		for (const k of ["caller", "arguments"]) {
			const d = Object.getOwnPropertyDescriptor(Function.prototype, k);
			for (const f of restricted) {
				for (const op of [() => d.get.call(f), () => d.set.call(f, 2)]) {
					try { op(); throw Error("allowed " + k); }
					catch (e) { if (!(e instanceof TypeError)) throw e; }
				}
			}
			ordinary[k] = 1;
			if (ordinary[k] !== null || Object.hasOwn(ordinary, k)) throw Error(k);
		}
		function setCaller(f) { f.caller = 1; }
		function strictCaller() { "use strict"; return leaf(); }
		function leaf() { return leaf.caller; }
		function viaEval() { return eval("leaf()"); }
		for (let i = 0; i < 100; i++) {
			setCaller(ordinary);
			if (!outer(i) || strictCaller() !== null || viaEval() !== viaEval) throw Error("reflection");
			try { setCaller(strictCaller); throw Error("write did not throw"); }
			catch (e) { if (!(e instanceof TypeError)) throw e; }
		}
		"ok"
	`)
	if got.String() != "ok" {
		t.Fatal(got)
	}
}
