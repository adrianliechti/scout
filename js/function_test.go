package js

import "testing"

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
