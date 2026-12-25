package js

import (
	"strings"
	"testing"

	"github.com/adrianliechti/scout/js/parser"
)

// Annex B.3.2 considers declarations surrounding the block, including
// blocks deeper than the walker's local storage. Visiting a sibling at
// the same depth must discard all names collected for the first one.
func TestBlockFunctionScopes(t *testing.T) {
	re := New().Realm()
	for _, n := range []int{0, 2, 3, 4, 12, 120} {
		open, close := strings.Repeat("{", n), strings.Repeat("}", n)
		for _, tc := range []struct{ pre, body, ret, want string }{
			{"", "{function x(){return 42}}", "x()", "42"},
			{"", "{let x; {function x(){}}}", "typeof x", "undefined"},
			{"", "{let x; {function x(){}}}{ {function x(){return 7}}}", "x()", "7"},
			{"", "for(let x of [1]) {{function x(){}}}", "typeof x", "undefined"},
			{"", "try {throw {x:0}} catch({x}) {{function x(){}}}", "typeof x", "undefined"},
			{"", "switch(1){case 1:{function x(){}}break;case 2: let x;}", "typeof x", "undefined"},
			{"let x=5;", "{function x(){}}", "x", "5"},
			{"'use strict';", "{function x(){}}", "typeof x", "undefined"},
			{"'use strict';", "var {a:x}={a:6};", "x", "6"},
		} {
			src := "(function(){" + tc.pre + open + tc.body + close + "return " + tc.ret + "})()"
			if got := mustRun(t, re, src).String(); got != tc.want {
				t.Errorf("at depth %d with %s%s: got %q, want %q", n, tc.pre, tc.body, got, tc.want)
			}
		}
	}
}

// Even a short compilation after a large one must start with empty records.
func TestReleaseCompilerScopes(t *testing.T) {
	var vars pool[variable]
	for _, n := range []int{poolBlock*keepScopeBlocks + 1, 1, poolBlock, poolBlock + 1, 0} {
		for i := 0; i < n; i++ {
			v := vars.next()
			*v = variable{name: "retained", sc: &scope{}, idx: i}
		}
		vars.release()
		if vars.n != 0 || len(vars.blocks) > keepScopeBlocks {
			t.Fatalf("after %d bindings, retained %d records in %d blocks", n, vars.n, len(vars.blocks))
		}
		for _, b := range vars.blocks {
			for _, v := range b {
				if v != (variable{}) {
					t.Fatalf("after %d bindings, retained a compiler reference", n)
				}
			}
		}
	}
}

func TestCompilerScopesOnError(t *testing.T) {
	si := &sourceInfo{src: "let x = 1; var x;"}
	prog, err := parser.Parse(si.src, parser.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c := newCompiler(New(), prog, si)
	if _, err = c.compileProgram(progScript, nil); err == nil || !strings.Contains(err.Error(), "already been declared") {
		t.Fatalf("expected redeclaration error, got %v", err)
	}
	if c.pool != nil || c.scopes != nil || c.funcStates != nil {
		t.Fatal("compiler retained scopes after an error")
	}
}

// Dynamic bindings are selected once, even if the value computation
// changes which identifier a subsequent lookup would reach.
func TestAssignmentReference(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"getter deletes property", `
			var x = 20, o = {get x() { delete this.x; return 4; }};
			with (o) { var result = x += 3; }
			return [result, o.x, x];`, "7,7,20"},
		{"right side adds property", `
			var x = 20, o = {};
			with (o) { x = (o.x = 7, 8); }
			return [o.x, x];`, "7,8"},
		{"updates", `
			var x = 20, o = {get x() { delete this.x; return 4; }};
			with (o) { var result = [x++, ++x, x ||= 9, x &&= 11]; }
			return [result, o.x, x];`, "4,6,6,11,11,20"},
		{"proxy", `
			var log = [], p = new Proxy({x: 1}, {
				has(t, k) { if (k === "x") log.push("has"); return k in t; },
				get(t, k) { log.push(k === Symbol.unscopables ? "unscopables" : k); return t[k]; },
				set(t, k, v) { log.push("set"); t[k] = v; return true; }
			});
			with (p) { x++; }
			return log;`, "has,unscopables,has,x,has,set"},
		{"strict closure", `
			var x = 3, o = {get x() { delete this.x; return 4; }};
			with (o) { try { (function () { "use strict"; x++; })() } catch (e) { return [e.name,x]; } }
			return "no error";`, "ReferenceError,3"},
		{"direct eval", `
			var x = 2;
			var inner = (function () { x = eval("var x = 3; 4"); return x; })();
			return [x, inner];`, "4,3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runJS(t, "function test() {"+tc.src+"} var result; for(var i=0;i<500;i++) result=String(test()); result")
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDestructuringOrder(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"computed keys", `
			const log = [], dst = {};
			const key = {toString() { log.push('convert'); return 'v'; }};
			const src = {get x() { log.push('get'); }, y: 2};
			({[(log.push('source'), 'x')]: dst[(log.push('target'), key)] =
				(log.push('default'), 3), ...dst.rest} = src);
			return [log, dst.v, dst.rest.y, 'x' in dst.rest];`, "source,target,get,default,convert,3,2,false"},
		{"dynamic targets", `
			var x = 1, y = 2, obj = {x: 0, y: 0};
			with (obj) {
				var {p:x} = {get p() { delete obj.x; return 3; }};
				[y] = (function* () { delete obj.y; yield 4; })();
			}
			return [x, y, obj.x, obj.y];`, "1,2,3,4"},
		{"return inside a default", `
			const log = [];
			function* seq() { try { yield; yield 2; } finally { log.push('close'); } }
			function* f() { try { const [x = yield 1] = seq(); } finally { log.push('done'); } }
			const g = f(), first = g.next().value;
			return [first, g.return(5).value, log];`, "1,5,close,done"},
		{"return inside a rest target", `
			const log = [], dst = {};
			const it = {[Symbol.iterator]() { return this; }, next() { log.push('next'); return {done:true}; },
				return() { log.push('close'); throw new Error('closed'); }};
			function* f() { [...dst[yield 1]] = it; }
			const g = f();
			g.next();
			try { g.return(2); } catch (e) { log.push(e.message); }
			return log;`, "close,closed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runJS(t, "(function () {"+tc.source+"})()")
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStatementCompletion(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{`1; var x = 2; ; {}`, "1"},
		{`1; if (false) 3;`, "undefined"},
		{`1; if (true) { var x; }`, "undefined"},
		{`1; with ({}) {}`, "undefined"},
		{`1; while (false) 2;`, "undefined"},
		{`1; x: for(;;) break x;`, "undefined"},
		{`1; for (var x of []) 2;`, "undefined"},
		{`1; for (var x in {}) 2;`, "undefined"},
		{`1; switch (2) { case 1: 3; }`, "undefined"},
		{`1; switch (2) { case 2: 5; case 3: break; }`, "5"},
		{`1; x: { break x; }`, "1"},
		{`1; x: { if (true) break x; }`, "undefined"},
		{`1; try { 2; } finally { 3; }`, "2"},
		{`1; try { 2; throw 3; } catch(e) {} finally { 4; }`, "undefined"},
		{`1; x: try { 2; } finally { break x; }`, "undefined"},
		{`1; x: try { 2; } finally { 3; break x; }`, "3"},
		{`1; x: try { 2; break x; } finally { 3; }`, "2"},
		{`1; do { 5; continue; } while (false);`, "5"},
		{`1; try { 2; throw 0; } catch { 3; } finally {try { 4; } finally { 5; }}`, "3"},
	} {
		for _, src := range []string{tc.source, "eval('" + tc.source + "')"} {
			if got := runJS(t, src); got != tc.want {
				t.Errorf("%s gave %s, want %s", src, got, tc.want)
			}
		}
	}
}

func TestLexicalDeclarationErrors(t *testing.T) {
	for _, src := range []string{
		`{async function f() {} function f() {}}`,
		`{function f() {} function* f() {}}`,
		`switch (0) { case 1: async function* f(){} default: function f(){} }`,
		`try {} catch ([x, {x}]) {}`,
		`try {} catch (e) { function e() {} }`,
		`try {} catch ({e}) { let e; }`,
		`try {} catch ({e}) { if(false) { var e; } }`,
		`switch (0) { case 0: using x = null; }`,
		`async function f() { switch (0) { default: await using x = null; } }`,
		`async function f() { \u0061wait using x = null; }`,
		`async function f() { for \u0061wait (var x of []) {} }`,
		`class C { static { await: 0; } }`,
		`var a\u2e2f;`,
		`var ⸯ;`,
	} {
		if _, err := Compile("invalid.js", src); err == nil {
			t.Errorf("expected syntax error in %s", src)
		}
	}
	for _, src := range []string{
		`{function f() {} function f() {}}`,
		`try {} catch (e) { var e; { let e; } }`,
		`try {} catch ({e}) { function f() { var e; } }`,
		`switch (0) {case 0: {using x = null;}}`,
		`async function f() {switch (0) {default: { await using x = null; }}}`,
		`await: break await;`,
	} {
		if _, err := Compile("valid.js", src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
	if got := mustRun(t, New().Realm(), `
		try { try {throw []} catch ([x = x]) {} }
		catch (e) { e.name; }`).String(); got != "ReferenceError" {
		t.Fatalf("catch initializer observed an uninitialized binding: %s", got)
	}
}

func TestSuperReference(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"computed read", `
			let o = {__proto__: { x: 1 }, m() { return super[(Object.setPrototypeOf(this, {x: 2}), key)]; }};
			let key = { toString() { Object.setPrototypeOf(o, {x: 3}); return "x"; }};
			return o.m();`, "2"},
		{"computed update", `
			let count = 0, proto = {get x() {return 1}, set x(v) {this.value = v}};
			let o = {__proto__: proto, m() { return ++super[key]; }};
			let key = { toString() { count++; Object.setPrototypeOf(o, {x: 3}); return "x"; }};
			return [o.m(), count, o.value];`, "2,1,2"},
		{"assignment", `
			let log = [], o = {__proto__: {set x(v) {log.push(v)}},
				m() { super[key] = (log.push("rhs"), Object.setPrototypeOf(this, {}), 5); }};
			let key = { toString() { log.push("key"); return "x"; }};
			o.m(); return log;`, "rhs,key,5"},
		{"named assignment", `
			let o = {__proto__: {set x(v) {this.set = v}},
				m() { super.x = (Object.setPrototypeOf(this, {}), 7); }};
			o.m(); return o.set;`, "7"},
		{"null base", `
			let log = [], o = {__proto__: null, m() { super[key] = log.push("rhs"); }};
			let key = { toString() { log.push("key"); return "x"; }};
			try { o.m(); } catch(e) { log.push(e.name); }
			return log;`, "rhs,TypeError"},
		{"non-strict", `
			let o = Object.freeze({m() { super.x = 1; return super["y"] = 2; }});
			return [o.m(), "x" in o, "y" in o];`, "2,false,false"},
		{"strict", `
			let o = Object.freeze({m() {"use strict"; super.x = 1;}});
			try { o.m(); } catch(e) { return e.name; }`, "TypeError"},
		{"delete", `
			let log = [], o = {m() { delete super[(log.push("expr"), key)]; }};
			let key = {toString() { log.push("key"); return "x"; }};
			try { o.m(); } catch(e) { log.push(e.name); }
			return log;`, "expr,ReferenceError"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runJS(t, "function test() {"+tc.src+"} var result; for(var i=0;i<100;i++) result=String(test()); result")
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOpcodeNames(t *testing.T) {
	if len(opNames) != int(OpLast) || OpSuperBase.String() != "super_base" || OpListNext.String() != "list_next" {
		t.Fatal("bytecode names out of sync")
	}
}

func TestClassFieldsBeforeParameterEvaluation(t *testing.T) {
	got := runJS(t, `
	 let log=[];
	 class A {
	   #x=(log.push("base"),1);
	   constructor(v=this.#x, {w}={get w(){log.push("destructure");return 2}}){log.push(v+w)}
	 }
	 class B extends A {
	   #y=(log.push("derived"),2);
	   constructor(i=log.push("arg")){super();log.push(this.#y)}
	 }
	 class C {
	   x=(()=>{throw 10})();
	   constructor(v=(()=>{throw 20})()){}
	 }
	 new B();
	 try {new C()} catch(e){log.push(e)}
	 log.join()
	`)
	if got != "arg,base,destructure,3,derived,2,10" {
		t.Fatal(got)
	}
}

func TestSuperConstructorEvaluationOrder(t *testing.T) {
	got := runJS(t, `
	  class A {constructor(...args){this.x="A"+args.length; this.target=new.target}}
	  class B {constructor(...args){this.x="B"+args.length; this.target=new.target}}
	  const swap=c=>{Object.setPrototypeOf(c,B);return 1};
	  class C extends A {constructor(){super(swap(C))}}
	  class D extends A {constructor(){super(...[swap(D)])}}
	  class E extends A {constructor(){super(...[swap(E)], ...[2])}}
	  class F extends A {constructor(){super(...{*[Symbol.iterator](){yield swap(F)}})}}
	  for(let i=0;i<180;i++) for(const c of [C,D,E,F]){
	    Object.setPrototypeOf(c,A);
	    const x=new c(), y=new c(), n=c===E?2:1;
	    if(x.target!==c || y.target!==c || x.x!=="A"+n || y.x!=="B"+n)throw Error("wrong super target")
	  }
	  class G extends A {constructor() {super((()=>{throw 42})())}}
	  Object.setPrototypeOf(G,null);
	  let error;
	  try{new G()}catch(e){error=e}
	  class H extends A {}
	  [error,new H(1,2,3).x].join()
	`)
	if got != "42,A3" {
		t.Fatal(got)
	}
}

func TestClassExpressionStrictness(t *testing.T) {
	got := runJS(t, `
	 function check(target,k) {
	   let n=0;
	   try {class C{[target.x=1](){}}}catch(e){n+=e instanceof TypeError}
	   try {class C{[target[k]=1](){}}}catch(e){n+=e instanceof TypeError}
	   try {class D extends (target.y=1,Object){}}catch(e){n+=e instanceof TypeError}
	   try {let C=class { [delete target.z](){} }}catch(e){n+=e instanceof TypeError}
	   try {class D extends (eval("classStrictName=1"),Object){}}catch(e){n+=e instanceof ReferenceError}
	   target.x=2; target[k]=2;
	   return n;
	 }
	 let target=Object.freeze({z:0}),sum=0;
	 for(let i=0;i<250;i++)sum+=check(target,"x");
	 [sum, typeof classStrictName, target.x].join()
	`)
	if got != "1250,undefined," {
		t.Fatal(got)
	}
}

func TestNestedOptionalChainCalls(t *testing.T) {
	got := runJS(t, `
 let count=0;
 let sink={ check(a,b,c,d,e){
   return this===sink && a===42 && b===expected && c===true && d===expected && e===7;
 }};
 function make(){return ()=>({a:{n:3,read(){return this.n}}})}
 function check(f){
   return sink.check(42, f?.()().a[(count++,"n")], delete f?.()().a.n,
     (f?.()()?.a.read)?.(), 7);
 }
 let expected, ok=0;
 for(let i=0;i<200;i++){
   expected=i%2 ? 3 : undefined;
   if(check(i%2 ? make : null)) ok++;
 }
 expected=undefined;
 [ok,count, sink.check(42, null?.()().a["b"], true, undefined, 7)].join()
 `)
	if got != "200,100,true" {
		t.Fatal(got)
	}
}
