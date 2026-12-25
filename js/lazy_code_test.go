package js

import (
	"fmt"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/js/parser"
)

// lazyAlways has all functions that can be compiled when they are called.
func lazyAlways(t *testing.T) {
	function, script, drop := lazyMin, lazyScriptMin, parser.ClearDropped
	t.Cleanup(func() { lazyMin, lazyScriptMin, parser.ClearDropped = function, script, drop })
	lazyMin, lazyScriptMin, parser.ClearDropped = 0, 0, true
}

// A parent can compile OpClosure in the background during the child's
// first call, including when another runtime has already compiled the body.
func TestLazyClosureMetadata(t *testing.T) {
	lazyAlways(t)
	r := New()
	v, err := r.RunScript("outer.js", `function outer(x) { return function* inner() { yield x } } outer(17)`)
	if err != nil {
		t.Fatal(err)
	}
	fc := v.obj().closure().code
	if fc.lazy == nil || !fc.isGen || len(fc.captures) != 1 {
		t.Fatal("expected a lazy generator capturing x")
	}
	img := imageOf(fc, r.atoms)
	other := New()
	for _, pair := range []struct {
		rt *Runtime
		f  *funcCode
	}{{r, fc}, {other, other.fromImage(img)}} {
		f := pair.f
		first := &f.captures[0]
		done := make(chan bool)
		go func() { done <- f.isGen && len(f.captures) == 1 && f.captures[0].fromCell }()
		pair.rt.compileLazy(f)
		if !<-done || &f.captures[0] != first {
			t.Error("first call changed the closure's captures")
		}
	}
}

// Capture in a different order from the declaration, and again in a
// child which has one more enclosing scope. Repeat in a new realm to
// cover an image that already contains the compiled code.
func TestLazyCaptureOrder(t *testing.T) {
	lazyAlways(t)
	for _, n := range []int{1, 3, 8, 9, 16, 17, 64, 65} {
		var vars, names, values []string
		for i := 0; i < n; i++ {
			vars = append(vars, fmt.Sprintf("x%d=%d", i, i))
			names = append(names, fmt.Sprintf("x%d", n-i-1))
			values = append(values, fmt.Sprint(n-i-1))
		}
		src := "function outer(){let " + strings.Join(vars, ",") + ";return function middle(){let y=2;return function inner(){const s=[" + strings.Join(names, ",") + "].join(); x0+=y; return s}}}\n" +
			"let f=outer()(); f()+'|'+f()" + strings.Repeat(" ", codeCacheMin)
		first := strings.Join(values, ",")
		values[n-1] = "2"
		want := first + "|" + strings.Join(values, ",")
		r := New()
		for range 2 {
			if got := mustRun(t, r.NewRealm(), src).String(); got != want {
				t.Fatalf("%d captures: got %s, want %s", n, got, want)
			}
		}
	}
}

// The synthetic scopes of a direct eval include shadowed bindings,
// with-objects and variables used only from a nested function.
func TestEvalCaptureOrder(t *testing.T) {
	r := New()
	for _, tc := range []struct{ src, want string }{
		{`(function(a,b){let c=8; const f=eval("()=>[c++,a,b]"); return [f(),f(),c].join()})(4,6)`, "8,4,6,9,4,6,10"},
		{`(function(x){let y=5; {let x=9; eval("y=x+1; x++"); if(x!==10) throw "shadow"} return [x,y].join()})(3)`, "3,10"},
		{`(function(){let a=3, b=4; with({a:9}){return eval("(()=>[b++,a,b].join())()")}})()`, "4,9,5"},
		{`(function(a){const b=7;return eval("let c=2; eval(\"[c,b,a].join()\")")})(9)`, "2,7,9"},
	} {
		if got := mustRun(t, r.Realm(), tc.src).String(); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.src, got, tc.want)
		}
	}
}

// An uncompiled function only needs metadata. It should leave the
// preceding sibling's temporary storage for the next eager function.
func TestLazySiblingBuffers(t *testing.T) {
	lazyAlways(t)
	lazyMin = 128
	si := &sourceInfo{src: "function a(){return 1} function b(){" + strings.Repeat("/* deferred */", 12) + "return 2} function c(){return 3}"}
	prog, err := parser.Parse(si.src, parser.Options{Drop: dropFrom(si)})
	if err != nil {
		t.Fatal(err)
	}
	c := newCompiler(New(), prog, si)
	scratch := make([]instr, 32)
	c.bufs = []codeBufs{{insts: scratch[:0]}, {}}
	fc, err := c.compileProgram(progScript, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(fc.funcs) != 3 || fc.funcs[0].lazy != nil || fc.funcs[1].lazy == nil || fc.funcs[2].lazy != nil {
		t.Fatal("expected a lazy function between two eager siblings")
	}
	if len(c.bufs) != 2 || cap(c.bufs[0].insts) == 0 || &c.bufs[0].insts[:1][0] != &scratch[0] {
		t.Fatal("lost the eager siblings' shared buffer")
	}
}

func TestKeepLazyBuffers(t *testing.T) {
	for _, extra := range []codeBufs{
		{insts: make([]instr, 0, 4096)},
		{consts: make([]Value, 0, 512)},
	} {
		bufs := make([]codeBufs, 4)
		bufs[0] = extra
		bufs[1] = codeBufs{insts: make([]instr, 0, 16), consts: make([]Value, 0, 8)}
		bufs[2] = codeBufs{insts: make([]instr, 0, 32), consts: make([]Value, 0, 4)}
		bufs[3] = extra // An earlier compiler used more buffers.
		kept := keepLazyBuffers(bufs[:3])
		if len(kept) != 2 || cap(kept[0].insts) != 16 || cap(kept[1].insts) != 32 {
			t.Fatal("did not keep the two outer buffers in order")
		}
		for _, b := range bufs[2:] {
			if b.insts != nil || b.consts != nil {
				t.Fatal("retained a discarded buffer")
			}
		}
	}
}

func TestLazyBufferReuse(t *testing.T) {
	lazyAlways(t)
	r := New()
	run := func(src, want string) {
		t.Helper()
		v, err := r.RunScript("lazy.js", src)
		if err != nil || v.String() != want {
			t.Fatalf("got %v, %v, want %s", v, err, want)
		}
	}
	run(`function first() {return "blue"+23.25}
	     function second() {return "red"+42.5}
	     first()+" "+second()+" "+first()`, "blue23.25 red42.5 blue23.25")
	if len(r.lazyBufs) != 1 {
		t.Fatal("expected one reusable buffer")
	}
	buf := r.lazyBufs[0]
	if len(buf.constStr)+len(buf.constNum)+len(buf.consts)+len(buf.insts)+len(buf.pos) != 0 {
		t.Fatal("saved a nonempty buffer")
	}
	for _, v := range buf.consts[:cap(buf.consts)] {
		if v != (Value{}) {
			t.Fatal("retained a constant")
		}
	}
	// Compile directly so a shared image from a previous run cannot
	// supply the large function without exercising the buffer limit.
	si := &sourceInfo{src: "function big(){let i=0;" + strings.Repeat("i+=2;", 3000) + "return i}"}
	prog, err := parser.Parse(si.src, parser.Options{Drop: dropFrom(si)})
	if err != nil {
		t.Fatal(err)
	}
	fc, err := newCompiler(r, prog, si).compileProgram(progScript, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.compileLazy(fc.funcs[0])
	if len(r.lazyBufs) != 0 {
		t.Fatal("kept a large function's temporary storage")
	}
	run("first()", "blue23.25")
}

// TestLikeV8Lazy is TestLikeV8 with functions compiled when they are called.
func TestLikeV8Lazy(t *testing.T) {
	lazyAlways(t)
	TestLikeV8(t)
	t.Run("compiled", func(t *testing.T) { compileAtOnce(t); TestLikeV8(t) })
}

// lazyFunctions returns the names of the functions in fc that are not compiled
// yet.
func lazyFunctions(fc *funcCode) (names []string) {
	for _, f := range fc.funcs {
		if f.lazy != nil {
			names = append(names, f.name)
		}
		names = append(names, lazyFunctions(f)...)
	}
	return names
}

// TestLazyFunctions checks which functions wait for their first call.
func TestLazyFunctions(t *testing.T) {
	lazyAlways(t)
	for _, c := range [][3]string{
		{"calls", `function a() { function b() {} b() } function c() {}`, "a c"},
		{"kinds", `class A { constructor() {} m() {} static s() {} get g() {} f = () => {}; static { (() => {})() } } var x = () => {}, y = () => 1, z = async function* () {}`, "m s get g f x z"},
		{"called at once", `(function a() { function b() {} })(); (() => { var c = () => {} })(); !function d() {}()`, "b c"},
		{"eval", `function a() { eval(""); function b() {} } function c() { "use strict"; eval(""); function d() {} } function e() {} (() => eval(""))()`, "d e"},
		{"eval inside", `function a() { function b() {} function c() { return () => { eval("") } } }`, "b"},
		{"eval after", `function a() { function b() {} eval("") } function c(x = function () {}) { eval?.(""); }`, "c"},
		{"with", `with ({}) { var a = function () {} } var b = function () {}`, "b"},
	} {
		prog, err := parser.Parse(c[1], parser.Options{Drop: newDropper(&sourceInfo{src: c[1]}).drop})
		if err != nil {
			t.Fatal(err)
		}
		fc, err := newCompiler(New(), prog, &sourceInfo{src: c[1]}).compileProgram(progScript, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(lazyFunctions(fc), " "); got != c[2] {
			t.Errorf("%s: %q wait, want %q", c[0], got, c[2])
		}
	}
}

// TestLazyRealms checks a function that is compiled in one realm and called in
// another, which has the same code, and one that is called while it runs.
func TestLazyRealms(t *testing.T) {
	lazyAlways(t)
	r := New()
	src := `var n = 0; function f(x) { n++; return x ? f(x - 1) + n : () => { return Array } }; f(3) + ""` + strings.Repeat(" ", codeCacheMin)
	for i := range 3 {
		re := r.NewRealm()
		v, err := re.RunScript("same.js", src)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(v); got != "() => { return Array }444" {
			t.Errorf("realm %d: %s", i, got)
		}
		if v, err = re.RunScript("", `f(0)() === Array`); err != nil || v != True {
			t.Errorf("realm %d: another realm's Array: %v", i, err)
		}
	}
}
