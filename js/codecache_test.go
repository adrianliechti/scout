package js

import (
	"fmt"
	"runtime"
	"strings"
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
