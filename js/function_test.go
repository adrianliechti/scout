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

func TestForwardOwnArguments(t *testing.T) {
	got := mustRun(t, New().Realm(), `
		const ctx = {id:10};
		function sum(a, b) { return this.id + (a || 0) + (b || 0) + arguments.length }
		let target = sum;
		function forward() { return target.apply(ctx, arguments) }
		function strictForward() { "use strict"; return target.apply(ctx, arguments) }
		function check(x, label) { if (!x) throw Error(label) }
		for (let i = 0; i < 2000; i++) {
			check(forward(i, 1) === i+13 && strictForward() === 10, "warm");
		}
		let order = "";
		function receiver() { order += "r"; return ctx }
		function statement() { target.apply(receiver(), arguments) }
		Object.defineProperty(sum, "apply", {configurable:true, get() {
			order += "g";
			return function(r, list) {
				order += "c";
				check(this === sum && r === ctx, "receiver");
				check(Object.prototype.toString.call(list) === "[object Arguments]", "type");
				return list;
			}
		}});
		statement();
		check(order === "grc", "order");
		const list = forward(4, 5);
		check(list.callee === forward && list[0] === 4 && list.length === 2, "custom apply");
		const strictList = strictForward(3);
		let threw = false;
		try { strictList.callee } catch (e) { threw = e instanceof TypeError }
		check(threw && strictList[0] === 3, "strict callee");
		delete sum.apply;
		check(forward(1, 2) === 15 && list[1] === 5, "restored");
		target = {apply: 1};
		threw = false;
		try { forward() } catch (e) { threw = e instanceof TypeError }
		check(threw, "non-callable");
		target = Math.max;
		check(forward(7, 1, 19, 5) === 19, "builtin");
		target = sum;
		function changed() { arguments[0] = 6; return sum.apply(ctx, arguments) }
		function captured() { const set = () => arguments[0] = 8; set(); return sum.apply(ctx, arguments) }
		function evaluated() { eval("arguments[0] = 9"); return sum.apply(ctx, arguments) }
		function shadowed() { let arguments = [5, 6]; return sum.apply(ctx, arguments) }
		function arrow() { return (() => { return sum.apply(ctx, arguments) })() }
		check(changed(2) === 17 && captured(2) === 19 && evaluated(2) === 20, "other references");
		check(shadowed(7) === 23 && arrow(8) === 19, "binding");
		let n;
		function count() { n = arguments.length }
		function executor() { return count.apply(null, arguments) }
		new Promise(executor);
		check(n === 2, "executor arguments");
		forward
	`)
	for _, in := range got.obj().closure().code.code {
		if in.op == OpApply && in.a == applyForward {
			return
		}
	}
	t.Error("did not emit the forwarding call")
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
