package js

import (
	"fmt"
	"math"
	"testing"
)

// The engine makes some objects together, or uses them again, where scripts
// can't tell. Each script here runs often enough to be compiled.
func TestFewerObjects(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"variables of a scope", `(function (a, b, c) {
			let x = a, y = b; var z = c, w; const k = 7;
			const fs = [() => x++, () => y, () => [z, w, k].join(), () => { w = a; a++; return b; }];
			fs[0](); fs[3]();
			return [x, fs[1](), fs[2](), fs[3](), a].join();
		})(1, 2, 3)`, "2,2,3,1,7,2,3"},
		{"before they have a value", `(() => {
			const out = [], f = () => p + q;
			for (const g of [f, () => typeof r]) try { out.push(g()); } catch (e) { out.push(e.name + ':' + e.message); }
			let p = 1; const q = 2; var r = 3;
			return out.concat(f()).join();
		})()`, "ReferenceError:Cannot access 'p' before initialization,undefined,3"},
		{"each iteration has its own", `(() => {
			const fs = [];
			for (let i = 0, j = 10; i < 3; i++, j--) { let k = i * j, l = i; fs.push(() => [i, j, k, l].join('-'), () => { i += 5; k++; l--; }); }
			for (const [a, b] of [[1, 2], [3, 4]]) fs.push(() => a + '/' + b);
			for (const m in { u: 1, v: 2 }) { const n = m + m; fs.push(() => m + n); }
			fs[1](); fs[3]();
			return fs.filter((_, i) => i > 5 || i % 2 === 0).map((f) => f()).join(' ');
		})()`, "5-10-1--1 6-9-10-0 2-8-16-2 1/2 3/4 uuu vvv"},
		{"parameters", `(() => {
			function dup(a, b, a2, c) { arguments[1] = 9; const f = () => [a, b, a2, c].join(); a = 5; return f() + '|' + arguments[0]; }
			function def(a, b = () => a, { c, d } = { c: 3, d: 4 }, ...e) { a++; const f = () => [a, c, d, e.length].join(); return b() + '|' + f(); }
			return dup(1, 2, 3) + ' ' + def(1) + ' ' + def(1, undefined, { c: 5, d: 6 }, 7, 8);
		})()`, "5,9,3,|5 2|2,3,4,0 2|2,5,6,2"},
		{"many captured", `(() => {
			let a = 1, b = 2, c = 3, d = 4, e = 5, f = 6, g = 7, h = 8, i = 9;
			const s = [() => a, () => a + b, () => a + b + c, () => a + b + c + d, () => a + b + c + d + e, () => a + b + c + d + e + f,
				() => a + b + c + d + e + f + g, () => a + b + c + d + e + f + g + h, () => a + b + c + d + e + f + g + h + i];
			a = 2;
			return s.map((x) => x()).join();
		})()`, "2,4,7,11,16,22,29,37,46"},
		{"classes and finally", `(() => {
			const log = [];
			class A { #p = 1; static s = 2; get p() { return () => this.#p + A.s; } }
			class B extends A { constructor() { const early = () => this; super(); this.f = early; } }
			const b = new B();
			for (let n = 0; n < 2; n++) { try { if (n) continue; let q = n; log.push(() => q); } finally { let q = n + 10, r = n; log.push(() => q + r); } }
			return [b.f() === b, b.p(), ...log.map((f) => f())].join();
		})()`, "true,3,0,10,12"},
		{"generators", `(() => {
			function* g(a) { let x = a, y = 0; const f = () => ++y + x; for (const v of [1, 2, 3]) { yield v + f(); } return y; }
			const p = g(10), q = g(20), out = [];
			for (const v of g(0)) out.push(v);
			out.push(p.next().value, q.next().value, p.next().value, p.return(4).value, q.next().value, q.next().value, JSON.stringify(q.next()), JSON.stringify(q.next()));
			return out.join();
		})()`, `2,4,6,12,22,14,4,24,26,{"value":3,"done":true},{"done":true}`},
		{"loops over arrays", `(() => {
			const a = [1, 2, 3], out = [];
			for (const x of a) for (const y of a) { if (y === 3) break; for (const z of [x * y]) out.push(z); if (x === 2) continue; }
			for (const x of a) { if (x === 1) a.push(9); out.push(x); }
			const it = a[Symbol.iterator](); it.next();
			for (const x of it) { out.push('i' + x); }
			for (const [k, v] of a.entries()) { const [p, ...q] = [k, v, k]; out.push(p + '' + q); }
			try { for (const x of a) { for (const y of [1]) throw x; } } catch (e) { out.push('e' + e); }
			for (const x of []) out.push('never');
			return out.join();
		})()`, "1,2,2,4,3,6,1,2,3,9,i2,i3,i9,01,0,12,1,23,2,39,3,e1"},
		{"instanceof", `(() => {
			class A {} class B extends A {}
			const F = B.bind(null), T = (f) => { try { return f(); } catch (e) { return e.name; } };
			const odd = { [Symbol.hasInstance]: (v) => v === 1 }, P = new Proxy(new B(), { getPrototypeOf: () => Array.prototype });
			function N() {} N.prototype = 3; function M() {} const m = new M(); M.prototype = {};
			class S { static [Symbol.hasInstance](v) { return v === 's'; } }
			return [new B() instanceof A, new A() instanceof B, new B() instanceof F, 1 instanceof odd, P instanceof Array, P instanceof B, m instanceof M,
				1 instanceof A, 1 instanceof N, T(() => ({}) instanceof N), T(() => ({}) instanceof (() => {})), T(() => 1 instanceof {}), 's' instanceof S,
				[] instanceof Array, Object.create(null) instanceof Object, (() => {}) instanceof Function, Object instanceof Object].join();
		})()`, "true,false,true,true,true,false,false,false,false,TypeError,TypeError,TypeError,true,true,false,true,true"},
		{"object slots and array elements", `(() => {
			function make(x, ...args) {
				const pair = { x, y: args[0] }, a = [x, pair, ...args];
				const b = new Array(args.length), c = new Array(pair, x);
				b[1] = a[3];
				return [pair.x, pair.y, a.length, b.length, 0 in b, b[1], c[0] === a[1], c[1]].join();
			}
			return make(3, 4, 5);
		})()`, "3,4,4,2,false,5,true,3"},
		{"dense elements to indexed properties", `(() => {
			const a = [1, 2, 3], it = a.values();
			const first = it.next().value;
			Object.defineProperty(a, '1', { get() { return 7; } });
			a[100000] = 8;
			return [first, it.next().value, it.next().value, a.length, a[100000]].join();
		})()`, "1,7,3,100001,8"},
		{"Array subclass", `(() => {
			class A extends Array {}
			const a = new A('x'), b = new A(2), c = new A(1, 2, 3);
			return [a instanceof A, a[0], 0 in b, b.length, c instanceof A, c.pop(), c.length].join();
		})()`, "true,x,false,2,true,3,2"},
		{"arrays that grow", `(() => {
			const a = [], b = [], c = [];
			for (let i = 0; i < 9; i++) { a.push(i); if (i < 2) b.push(i, i); }
			c.push(1, 2, 3, 4, 5); c.push(); [].push();
			return [a.join(''), b.join(''), c.length, a.length, a.pop()].join();
		})()`, "012345678,0011,5,9,8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			v, err := r.Realm().RunScript("", fmt.Sprintf(`(() => { let last; const f = () => (%s);
				for (let i = 0; i < 1500; i++) { const v = f(); if (i && v !== last) throw new Error('run ' + i + ': ' + v + ' after ' + last); last = v; }
				return last; })()`, tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if got := v.String(); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

// A scope's variables are made by one instruction.
func TestCellsTogether(t *testing.T) {
	script, err := Compile("", `(function f(a, b) { let c, d; const e = 1; var g, h; function i() {} return () => [a, b, c, d, e, g, h, i]; })`)
	if err != nil {
		t.Fatal(err)
	}
	n, cells := 0, 0
	for _, in := range script.fc.funcs[0].code {
		if in.op == OpNewCell {
			n++
			cells += int(in.c) + 1
		}
	}
	if cells != 8 || n > 3 {
		t.Errorf("%d instructions make %d cells, want 8 cells from 3 at most", n, cells)
	}
}

// Map and Set find the same as before and after they have a table, whatever
// is deleted meanwhile.
func TestOrderedMap(t *testing.T) {
	wide, rope := NewString("schl\u00fcssel"), concatStrings(NewString("a long enough start of a string "), NewString("and its end, which make a rope"))
	keys := []Value{Undefined, Null, Bool(true), Bool(false), Number(0), Number(math.NaN()), Number(1), Number(-1), Number(0.5), Number(math.Inf(1)),
		strVal(NewString("")), strVal(NewString("1")), strVal(wide), strVal(rope), objVal(&Object{}), objVal(&Object{})}
	same := map[int]Value{4: Number(math.Copysign(0, -1)), 5: Number(-math.NaN()), 12: strVal(NewString("schl\u00fcssel")),
		13: strVal(NewString("a long enough start of a string and its end, which make a rope"))}
	for i := range 3000 {
		keys = append(keys, Number(float64(i+2)), strVal(NewString(fmt.Sprint("k", i))))
	}
	for _, n := range []int{3, mapSmall, mapSmall + 1, 16, 100, len(keys)} {
		m := newOrderedMap()
		want := map[int]int{}
		order := []int{}
		checkTable := func(m *orderedMap, when string) {
			t.Helper()
			if int(m.size) != len(want) {
				t.Fatalf("%d keys, %s: size %d, want %d", n, when, m.size, len(want))
			}
			for i, k := range keys[:n] {
				if o, ok := same[i]; ok {
					k = o
				}
				e, ok := m.get(k)
				if v, in := want[i]; ok != in || ok && e.value.Float() != float64(v) {
					t.Fatalf("%d keys, %s: key %d is there: %v, want %v", n, when, i, ok, in)
				}
			}
			c, at := m.cursor(), 0
			for e := c.next(); e != nil; e = c.next() {
				for ; at < len(order); at++ {
					if _, in := want[order[at]]; in {
						break
					}
				}
				if at == len(order) || !sameValueZero(e.key, keys[order[at]]) {
					t.Fatalf("%d keys, %s: wrong order", n, when)
				}
				at++
			}
		}
		check := func(when string) {
			t.Helper()
			checkTable(m, when)
			copy := m.clone()
			checkTable(copy, when+" (copy)")
			copy.clear()
			checkTable(m, when+" (after clearing copy)")
		}
		set := func(i, v int) {
			if _, in := want[i]; !in {
				order = append(order, i)
			}
			want[i] = v
			m.set(keys[i], Int(int64(v)))
		}
		for i := range n {
			set(i, i)
		}
		check("filled")
		for i := range n {
			set(i, i+1)
		}
		check("set again")
		for i := 0; i < n; i += 2 {
			if !m.remove(keys[i]) || m.remove(keys[i]) {
				t.Fatalf("remove %d", i)
			}
			delete(want, i)
		}
		order2 := order[:0:0]
		for _, i := range order {
			if _, in := want[i]; in {
				order2 = append(order2, i)
			}
		}
		order = order2
		check("half removed")
		for range 40 { // deleted and added over and over: the table stays in bounds
			for i := 0; i < min(n, 64); i += 2 {
				set(i, 7)
				m.remove(keys[i])
				delete(want, i)
				order = order[:len(order)-1]
			}
		}
		check("churned")
		if cap(m.entries) > 4*max(n, mapSmall) || len(m.buckets) != cap(m.entries) {
			t.Errorf("%d keys: room for %d, %d buckets", n, cap(m.entries), len(m.buckets))
		}
		for i := 0; i < n; i += 2 {
			set(i, i)
		}
		check("added again")
		c := m.cursor()
		c.next()
		m.clear()
		want, order = map[int]int{}, nil
		check("cleared")
		set(0, 1)
		if e := c.next(); e == nil || e.value.Float() != 1 {
			t.Error("an iterator goes on after clear")
		}
	}
}

func TestSetDifferenceSnapshot(t *testing.T) {
	got := runJS(t, `
 const s=new Set(Array.from({length:128},(_,i)=>i)), seen=[];
 const diff=s.difference({
   size:128,
   keys(){throw Error("wrong branch")},
   has(k){
     if(!seen.length){s.clear();s.add(999)}
     seen.push(k);
     return k<125;
   }
 });
 [seen.length,seen.every((v,i)=>i===v),...diff,...s].join()
 `)
	if got != "128,true,125,126,127,999" {
		t.Fatal(got)
	}
}

func TestSetMembershipMethods(t *testing.T) {
	got := runJS(t, `
 const key={}, s=new Set([0,NaN,"x",4n,key]), a=new Set(s);
 const map=new Map([...s].map(x=>[x,false]));
 let log=[];
 const ok=s.isSubsetOf(map) && !s.isDisjointFrom(map) && s.difference(a).size===0 && s.intersection(map).size===5;
 Object.defineProperties(a,{
   has:{configurable:true,get(){log.push("has");return Set.prototype.has}},
   keys:{get(){log.push("keys");Object.defineProperty(this,"has",{value(){return false}});return Set.prototype.keys}}
 });
 const captured=s.isSubsetOf(a);
 const changed=s.intersection(a).size;
 map.has=new Proxy(Map.prototype.has,{apply(fn,recv,args){
   log.push(recv===map && args.length===1);return args[0]===key
 }});
 const custom=s.difference(map);
 let wrong=false;
 map.has=Set.prototype.has;
 try{s.isSubsetOf(map)}catch(e){wrong=e instanceof TypeError}
 [ok,captured,changed,custom.size,!custom.has(key),wrong,log.join(":")].join()
 `)
	if got != "true,true,0,4,true,true,has:keys:keys:true:true:true:true:true" {
		t.Fatal(got)
	}
}
