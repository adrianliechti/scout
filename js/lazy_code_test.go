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
