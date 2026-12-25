package js

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// TestCodeCache: realms that load the same source share its code, and
// nothing else.
func TestCodeCache(t *testing.T) {
	r := New()
	pad := "/*" + strings.Repeat("x", codeCacheMin) + "*/"
	src := pad + `
var n = 0
function f() { return ++n }
function tag(s) { return s }
function site() { return tag` + "`a${1}b`" + ` }
var o = { x: 1, get y() { return this.x } }
class A { #p = 1; p() { return this.#p++ } }
var a = new A`
	mod := pad + `
export let n = 0
export function f() { return ++n }
export default class { m() { return import.meta.url } }
export const o = {}`
	type realmCode struct {
		re *Realm
		m  *moduleRecord
	}
	load := func() realmCode {
		re := r.NewRealm()
		if _, err := re.RunScript("https://a.test/s.js", src); err != nil {
			t.Fatal(err)
		}
		re.LoadModule("https://a.test/m.js", mod, func(ns *Object, err error) {
			if err != nil {
				t.Fatal(err)
			}
			re.Global().Set("ns", objVal(ns))
		})
		return realmCode{re, re.modules["https://a.test/m.js"]}
	}
	eval := func(re *Realm, code, want string) {
		t.Helper()
		v, err := re.RunScript("", code)
		if got := fmt.Sprint(v.String()); err != nil || got != want {
			t.Errorf("%s = %s, %v; want %s", code, got, err, want)
		}
	}
	a, b := load(), load()
	if a.m.code != b.m.code || a.m.from != b.m.from {
		t.Error("two realms compiled the module twice")
	}
	eval(a.re, "f(), f(), f()", "3")
	eval(b.re, "f()", "1")
	eval(a.re, "ns.f(), ns.f(), ns.n", "2")
	eval(b.re, "ns.f(), ns.n", "1")
	eval(b.re, "new ns.default().m() + (ns.default.prototype.constructor === ns.default)", "https://a.test/m.jstrue")
	eval(a.re, "a.p(), a.p()", "2")
	eval(b.re, "a.p()", "1")
	eval(b.re, "o.x = 5, o.y", "5")
	eval(a.re, "o.y", "1")
	eval(a.re, "site() === site()", "true")
	if v, _ := a.re.RunScript("", "site()"); v.Object() != nil {
		b.re.Global().Set("other", v)
	}
	eval(b.re, "site() !== other && Object.getPrototypeOf(site()) === Array.prototype && Object.getPrototypeOf(other) !== Array.prototype", "true")

	// a script seen twice is there for a third realm after a collection; a
	// changed one of the same length is not mistaken for it
	k := codeKey{file: "https://a.test/s.js", size: len(src), colLine: 0}
	runtime.GC()
	runtime.GC()
	if sc, seen := r.code.find(k, src); sc == nil || !seen {
		t.Error("a script seen twice was not kept")
	}
	other := strings.Replace(src, "var n = 0", "var n = 7", 1)
	c := r.NewRealm()
	if _, err := c.RunScript("https://a.test/s.js", other); err != nil {
		t.Fatal(err)
	}
	eval(c, "f()", "8")
	eval(load().re, "f()", "1")

	// the reserve is limited, and modules go with their realms
	for i := range 12 {
		big := fmt.Sprintf("/*%d %s*/", i, strings.Repeat("y", codeCacheKept/8))
		for range 2 {
			if _, err := r.RunScript(fmt.Sprint("big", i), big); err != nil {
				t.Fatal(err)
			}
		}
	}
	size := 0
	for _, sc := range r.code.kept {
		size += sc.key.size
	}
	if size != r.code.size || size > codeCacheKept || len(r.code.kept) < 5 {
		t.Errorf("%d scripts kept, %d bytes (counted %d)", len(r.code.kept), size, r.code.size)
	}
}

// TestEvalCache: the code of a text that is evaluated again in the same
// place is there, what evaluating it makes is new.
func TestEvalCache(t *testing.T) {
	r := New()
	v, err := r.RunScript("https://a.test/e.js", `
var out = [], made = []
function same(name, make) {
	var a = make(), b = make()
	out.push(name + ":" + (a !== b) + "," + a(1) + "," + a(1) + "," + b(1))
	made.push(a, b)
}
same("indirect", () => (0, eval)("(function () { var n = 0; return x => n += x })()"))
same("function", () => new Function("a, b", "return this.k = (this.k | 0) + a"))
for (var k = 0; k < 2; k++) {
	var f = (function (n) { return eval("(function (x) { return n += x })") })(k * 10)
	out.push(f(1) + "," + f(1))
	made.push(f)
	;(function () { eval("var hidden = " + "k"); out.push(hidden, typeof k) })()
}
var tag = s => s
var site = () => eval("tag`+"`a`"+`")
out.push(site() !== site(), Object.isFrozen(site()))
function strict(s) { "use strict"; return s() }
out.push((function () { return eval("typeof this") }).call(1), (function () { "use strict"; return eval("typeof this") }).call(1))
// where it comes from is part of it
var stacks = ["", ""].map((_, i) => i ? eval("new Error('e').stack") : eval("new Error('e').stack"))
out.push(stacks[0] === stacks[1], stacks[0].split("\n")[1])
// so are the parameters, which must be some on their own
try { new Function("/*", "*/){"); out.push("no error") } catch (e) { out.push(e.name) }
new Function("/*\n) {\n*/", "return 1")
var bad = 0
for (var i = 0; i < 2; i++) try { eval("1 +") } catch (e) { bad++ }
out.push(bad)
out.join(" ")`)
	if err != nil {
		t.Fatal(err)
	}
	want := `indirect:true,1,2,1 function:true,1,2,3 1,2 0 number 11,12 1 number true true object number false     at eval (eval at <anonymous> (https://a.test/e.js:22:72), <anonymous>:1:1) SyntaxError 2`
	if got := v.String(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	n := len(r.evals.m)
	if _, err := r.RunScript("", `for (var i = 0; i < 100; i++) (0, eval)("function again() { return 1 }")`); err != nil {
		t.Fatal(err)
	}
	if len(r.evals.m) != n+1 {
		t.Errorf("%d texts for one", len(r.evals.m)-n)
	}
}

func TestPrepareScriptWithBase(t *testing.T) {
	const name = "https://example.test/repeated.js"
	const base = name + "\x00classic"
	src := strings.Repeat(" ", codeCacheMin) + "21*2"
	// Two fresh runtimes cause an image to be retained.
	for range 2 {
		got, err := New().Realm().RunScriptWithBase(name, src, base, 0, 0, nil)
		if err != nil || got.String() != "42" {
			t.Fatalf("got %v, %v", got, err)
		}
	}
	if PrepareScriptWithBase(name, src, base) != nil {
		t.Error("parsed a cached classic script")
	}
	if PrepareScriptWithBase(name, src, "about:blank") == nil {
		t.Error("another import base should have a separate cache entry")
	}
	if PrepareScriptWithBase(name, strings.Replace(src, "21", "20", 1), base) == nil {
		t.Error("another source text should have a separate cache entry")
	}
}

func TestPreparedScript(t *testing.T) {
	if PrepareScript("bad.js", "const = ;") != nil {
		t.Fatal("invalid script")
	}
	const text = `
		var calls=(globalThis.calls||0)+1
		function outer(x){return ()=>x+calls}
		outer(40)()`
	prg := PrepareScript("test.js", text)
	if prg == nil {
		t.Fatal("script not prepared")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			r := New()
			for _, want := range []string{"41", "42"} {
				v, err := r.Realm().RunPreparedScript(prg)
				if err != nil || v.String() != want {
					t.Errorf("got %v %v, want %s", v, err, want)
				}
			}
		})
	}
	wg.Wait()
	if prg.program.Load() != nil {
		t.Fatal("did not release syntax tree")
	}
}

func TestGlobalDeclarationChecks(t *testing.T) {
	r := New()
	top := r.Realm()
	mustRun(t, top, `var touched=false, existing=7;
        Object.preventExtensions(globalThis)`)
	for _, src := range []string{
		"touched=true; var missing;",
		"function existing(){} var missing;",
		"var toString;",
		"eval('touched=true;var missing')",
		"(0,eval)('touched=true;var missing')",
	} {
		if _, err := top.RunScript("", src); err == nil || !strings.Contains(err.Error(), "TypeError") {
			t.Errorf("%s: %v", src, err)
		}
	}
	if v := mustRun(t, top, `var existing; existing===7 && !touched`); v != True {
		t.Fatal("declaration failure caused side effects")
	}

	// A script can use a different global environment on each run. Keep
	// the decision about conditional block functions local to that run.
	script, err := Compile("", `
        { function f() { return 42 } seen=f() }
        { function g() { return 77 } seen+=g() }
        [seen, typeof f, typeof g].join()
    `)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ setup, want string }{
		{"", "119,function,function"},
		{"let f=1", "119,number,function"},
		{"let g='old'", "119,function,string"},
		{"Object.preventExtensions(globalThis)", "119,undefined,undefined"},
		{"var f;Object.preventExtensions(globalThis)", "119,function,undefined"},
		{"", "119,function,function"},
	} {
		re := r.NewRealm()
		mustRun(t, re, "var seen;"+tt.setup)
		v, err := re.Run(script)
		if err != nil || v.String() != tt.want {
			t.Errorf("setup %q: %s, %v, want %s", tt.setup, v.String(), err, tt.want)
		}
	}
}

func TestEvalFunctionBindings(t *testing.T) {
	for _, tt := range []struct{ src, want string }{
		{`(function(){ return eval("g(); a: b: function g() {return 12}") })()`, "12"},
		{`(function(){ return eval("{ g(); a: b: function g() {return 13} }") })()`, "13"},
		{`(function(){ var o={f:()=>1};function f(){return 2}
            with(o) {eval("{function f(){return 3}}")}
            return [f(),o.f()].join()
        })()`, "3,1"},
		{`(function(){ var o={f:()=>1};
            with(o) {eval("function f(){return 4}")}
            return [f(),o.f(),typeof globalThis.f].join()
        })()`, "4,1,undefined"},
		{`(function(){ eval("delete f; {function f(){return 5}}")
            return [f(),typeof globalThis.f].join()
        })()`, "5,undefined"},
		{`(function(){ var o={f:()=>1}; with(o){eval("var f=7")}
            return [typeof f,o.f].join()
        })()`, "undefined,7"},
	} {
		if got := runJS(t, tt.src); got != tt.want {
			t.Errorf("%s = %s, want %s", tt.src, got, tt.want)
		}
	}
}

func TestStrictAssignmentReference(t *testing.T) {
	for _, tt := range []struct{ src, want string }{
		{`"use strict"; let result;
            try{missing=(globalThis.missing=3,4)}catch(e){result=e.name}
            result+":"+missing`, "ReferenceError:3"},
		{`"use strict"; let result;
            try{missing=(()=>{throw 7})()}catch(e){result=e}
            result`, "7"},
		{`"use strict"; let result;
            try{[missing=(globalThis.missing=4,5)]=[]}catch(e){result=e.name}
            result+":"+missing`, "ReferenceError:4"},
		{`"use strict"; let calls=0;
            Object.defineProperty(globalThis,"a",{get(){throw 10}, set(x){calls+=x}})
            for(let i=0;i<300;i++){a=2} calls`, "600"},
		{`"use strict"; let side=0;
            try { x=(side++, 5) } catch(e){side+=e instanceof ReferenceError ? 10:100}
            let x; side`, "11"},
		{`"use strict"; function set(x){return target=(globalThis.target=1,x)}
            let result=0;globalThis.target=0;
            for(let i=0;i<1000;i++){
                if(i%7===6)delete globalThis.target
                try{if(set(i)!==i || target!==i)throw 1}
                catch(e){if(!(e instanceof ReferenceError)||target!==1)throw e; result++}
            }
            result`, "142"},
		{`let r; with({}) {try {eval('"use strict"; miss=(globalThis.miss=2,3)')} catch(e){r=e.name}}
            r+":"+miss`, "ReferenceError:2"},
		{`unresolvable=(globalThis.unresolvable=3,4); unresolvable`, "4"},
	} {
		if got := runJS(t, tt.src); got != tt.want {
			t.Errorf("%s = %s, want %s", tt.src, got, tt.want)
		}
	}
}

func TestFunctionNamesAndConstructorScope(t *testing.T) {
	for _, tt := range []struct{ src, want string }{
		{`let x; (x)=function(){};x.name`, ""},
		{`let x; (x)??=()=>1;x.name`, ""},
		{`let x; x||=(function(){});x.name`, "x"},
		{`let x=true ? (()=>0) : class {}; x.name`, ""},
		{`for(var x=function(){} in {}){} x.name`, "x"},
		{`const f=Function("return ()=>typeof anonymous"); [f.name,f()()].join()`, "anonymous,undefined"},
		{`var anonymous=42;Function("return anonymous")()`, "42"},
		{`let C=Function("return new.target"); [C()===undefined,new C()===C].join()`, "true,true"},
		{`Function("return (function anonymous(){return typeof anonymous})()")()`, "function"},
		{`Function("a=(()=>1)()// end","return a// end")()`, "1"},
		{`let C=Function("a=(function(){return 7})()","return a"); C()`, "7"},
		{`[Function,(async()=>{}).constructor,(function*(){}).constructor,(async function*(){}).constructor]
            .every(C=>[["a/*","*/){return 1"],["a){/*","*/return 2"],["a","return 3} ); (function extra(){"],["/*","*/"]]
            .every(([args,body])=>{try{new C(args,body)}catch(e){return e instanceof SyntaxError}}))`, "true"},
	} {
		if got := runJS(t, tt.src); got != tt.want {
			t.Errorf("%s = %s, want %s", tt.src, got, tt.want)
		}
	}
}
