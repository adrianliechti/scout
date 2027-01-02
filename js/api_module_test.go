package js

import (
	"errors"
	"fmt"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestThrowFromExotic(t *testing.T) {
	cls := NewClass(ClassSpec{Name: "XO", Exotic: &Exotic{
		Named: func(o *Object, name string) (Value, bool) {
			if name == "secret" {
				o.Runtime().Throw(DOMException("SecurityError", "blocked"))
			}
			if name == "plain" {
				o.Runtime().Throw(errors.New("go error"))
			}
			return Undefined, false
		},
	}})
	r := New()
	re := r.Realm()
	re.Install(cls)
	re.Global().Set("o", objVal(re.NewInstance(cls, nil)))
	cases := []struct{ src, want string }{
		{`try { o.secret; "no" } catch (e) { e.name + ":" + e.message + ":" + (e instanceof DOMException) }`, "SecurityError:blocked:true"},
		{`try { "secret" in o; "no" } catch (e) { e.name }`, "SecurityError"},
		{`try { o.plain; "no" } catch (e) { e.constructor.name }`, "Error"},
		{`o.other`, "undefined"},
	}
	for _, c := range cases {
		if got := mustRun(t, re, c.src).String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
	// from Go
	if _, err := re.Global().Get("o"); err != nil {
		t.Fatal(err)
	}
	o, _ := re.Global().Get("o")
	if _, err := o.Object().Get("secret"); err == nil || !strings.Contains(err.Error(), "SecurityError") {
		t.Errorf("Get from Go: err = %v", err)
	}
}

func TestPromiseRealmAndFunctionRealm(t *testing.T) {
	r := New()
	re := r.NewRealm()
	var inRealm []bool
	r.SetPromiseRejectionTracker(func(p *Object, op RejectionOp) {
		inRealm = append(inRealm, r.CurrentRealm() == re)
	})
	_, _, reject := re.NewPromise()
	reject(Str("x"))
	if len(inRealm) != 1 || !inRealm[0] {
		t.Errorf("tracker realm: %v", inRealm)
	}

	main := r.Realm()
	mustRun(t, main, `function f() {}`)
	mustRun(t, re, `function g() {}; var b = g.bind(null); var p = new Proxy(g, {})`)
	get := func(re *Realm, name string) *Object {
		v, err := re.Global().Get(name)
		if err != nil {
			t.Fatal(err)
		}
		return v.Object()
	}
	if get(main, "f").Realm() != main || get(re, "g").Realm() != re || get(re, "b").Realm() != re || get(re, "p").Realm() != re {
		t.Error("function realms")
	}
	if get(re, "Array").Realm() != re || get(main, "Array").Realm() != main {
		t.Error("builtin realms")
	}
	if re.NewObject().Realm() != nil {
		t.Error("plain object realm")
	}
}

func TestSetGlobalThis(t *testing.T) {
	r := New()
	re := r.Realm()
	proxy := re.NewObject()
	proxy.Set("marker", Str("proxy"))
	re.SetGlobalThis(proxy)
	got := mustRun(t, re, `[this.marker, globalThis.marker, (function () { return this.marker })(), typeof Array].join()`).String()
	if got != "proxy,proxy,proxy,function" {
		t.Errorf("got %q", got)
	}
}

// asyncHost simulates a browser: fetches complete from an event loop.
type asyncHost struct {
	files   map[string]string
	queue   []func()
	fetched []string
}

func (h *asyncHost) fetch(re *Realm, specifier, referrer string, done func(name, src string, err error)) {
	name := specifier
	if strings.HasPrefix(specifier, ".") {
		name = path.Join(path.Dir(referrer), specifier)
	}
	h.queue = append(h.queue, func() {
		h.fetched = append(h.fetched, name)
		src, ok := h.files[name]
		if !ok {
			done("", "", errors.New("404 "+name))
			return
		}
		done(name, src, nil)
	})
}

func (h *asyncHost) run() {
	for len(h.queue) > 0 {
		f := h.queue[0]
		h.queue = h.queue[1:]
		f()
	}
}

func TestLoadModuleAsync(t *testing.T) {
	h := &asyncHost{files: map[string]string{
		"/lib/a.js":   `import { b } from "./b.js"; export const a = "a" + b;`,
		"/lib/b.js":   `import { c } from "../c.js"; export const b = "b" + c;`,
		"/c.js":       `export const c = "c"; export const meta = import.meta.url;`,
		"/lib/tla.js": `export let v = "before"; await null; v = "after";`,
		"/lib/dyn.js": `export const d = "dyn";`,
		"/bad.js":     `export const = 1`,
	}}
	r := New()
	r.SetModuleFetcher(h.fetch)
	re := r.Realm()

	var ns *Object
	var err error
	called := 0
	re.LoadModule("/main.js", `import { a } from "./lib/a.js"; import * as t from "./lib/tla.js"; export const out = a + t.v;`, func(n *Object, e error) {
		ns, err, called = n, e, called+1
	})
	if called != 0 {
		t.Fatal("done called before the fetches completed")
	}
	h.run()
	if called != 1 || err != nil {
		t.Fatalf("called=%d err=%v", called, err)
	}
	if v, _ := ns.Get("out"); v.String() != "abcafter" {
		t.Errorf("out = %q", v.String())
	}

	// dynamic import through the fetcher
	mustRun(t, re, `var res; import("/lib/dyn.js").then(m => res = m.d, e => res = "err " + e)`)
	h.run()
	if v := mustRun(t, re, `res`); v.String() != "dyn" {
		t.Errorf("dynamic import: %q", v.String())
	}
	// fetch failure and syntax error reject import()
	mustRun(t, re, `var e1, e2; import("/missing.js").catch(e => e1 = e.message); import("/bad.js").catch(e => e2 = e.name)`)
	h.run()
	if v := mustRun(t, re, `e1 + "|" + e2`); v.String() != "404 /missing.js|SyntaxError" {
		t.Errorf("errors: %q", v.String())
	}

	// a failing dependency fails LoadModule
	called = 0
	re.LoadModule("/main2.js", `import "./nope.js";`, func(n *Object, e error) { err, called = e, called+1 })
	h.run()
	if called != 1 || err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing dep: called=%d err=%v", called, err)
	}
}

func TestLoadModuleSyncLoader(t *testing.T) {
	r := New()
	r.SetModuleLoader(func(specifier, referrer string) (string, string, error) {
		return specifier, `export default "` + specifier + `"`, nil
	})
	var got string
	r.Realm().LoadModule("main", `import x from "dep"; export const y = x;`, func(ns *Object, err error) {
		if err != nil {
			t.Fatal(err)
		}
		v, _ := ns.Get("y")
		got = v.String()
	})
	if got != "dep" {
		t.Errorf("got %q", got)
	}
}

// A module loaded twice under one name, or loaded after an import of it,
// is evaluated once (HTML's module map): nytimes.com's two <script
// type=module> elements for one URL defined its custom elements twice.
func TestLoadModuleOnce(t *testing.T) {
	r := New()
	r.SetModuleLoader(func(specifier, referrer string) (string, string, error) {
		return specifier, `globalThis.evals++; export const n = globalThis.evals`, nil
	})
	re := r.Realm()
	mustRun(t, re, `globalThis.evals = 0`)
	src := `globalThis.evals++; export const n = globalThis.evals`
	var ns []*Object
	for i := 0; i < 2; i++ {
		re.LoadModule("m", src, func(o *Object, err error) {
			if err != nil {
				t.Fatal(err)
			}
			ns = append(ns, o)
		})
	}
	re.LoadModule("main", `import { n } from "m"; globalThis.seen = n`, func(o *Object, err error) {
		if err != nil {
			t.Fatal(err)
		}
	})
	if got := mustRun(t, re, `evals + ":" + seen`).String(); got != "1:1" || len(ns) != 2 || ns[0] != ns[1] {
		t.Errorf("evaluations:import = %s, namespaces %d (same: %v)", got, len(ns), len(ns) == 2 && ns[0] == ns[1])
	}
}

// A module whose link failed is linked again by the next import instead
// of being used half-linked (it used to crash reading its star exports).
func TestModuleRelinkAfterFailedLink(t *testing.T) {
	r := New()
	re := r.Realm()
	src := map[string]string{
		"a": `import "missing"; export * from "b";`,
		"b": `export const x = 1;`,
		"c": `import { nope } from "b"; export * from "b";`,
	}
	r.SetModuleLoader(func(spec, ref string) (string, string, error) {
		if s, ok := src[spec]; ok {
			return spec, s, nil
		}
		return "", "", errors.New("404 " + spec)
	})
	for i, c := range []struct{ name, src, want string }{
		{"m1", `import * as ns from "a";`, "404 missing"},
		{"m2", `import * as ns from "a";`, "404 missing"},
		{"m3", `import * as ns from "c";`, "does not provide an export named 'nope'"},
		{"m4", `import * as ns from "c";`, "does not provide an export named 'nope'"},
	} {
		if _, err := re.RunModule(c.name, c.src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d: err = %v, want %q", i, err, c.want)
		}
	}
	src["missing"] = ``
	ns, err := re.RunModule("m5", `import * as ns from "a"; export const k = Object.keys(ns).join();`)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := ns.Get("k"); k.String() != "x" {
		t.Errorf("k = %v", k)
	}
}

// Resolving an export through a cycle reaches modules that are not linked
// yet: here F, linked first by E, re-exports E's namespace export of D,
// whose own star export must be known (it used to crash, depending on
// the order the requested modules were linked in).
func TestModuleCycleReexport(t *testing.T) {
	for i := 0; i < 10; i++ {
		r := New()
		src := map[string]string{
			"E": `import "F"; export * as X from "D";`,
			"F": `export { X } from "E";`,
			"D": `export * from "G";`,
			"G": `export const g = 1;`,
		}
		r.SetModuleLoader(func(spec, ref string) (string, string, error) {
			return spec, src[spec], nil
		})
		ns, err := r.Realm().RunModule("main", `import { X } from "E"; export const k = X.g;`)
		if err != nil {
			t.Fatal(err)
		}
		if k, _ := ns.Get("k"); k.String() != "1" {
			t.Fatalf("k = %v", k)
		}
	}
}

// A new import must wait for the entire cycle even when the requested
// module has finished its own evaluation.
func TestModuleCycleEvaluation(t *testing.T) {
	for _, tc := range []struct{ name, root, leaf, main, want string }{
		{"wait", `import "leaf"; log.push("root"); await 0; log.push("done")`,
			`import "root"; log.push("leaf"); await 0; log.push("ready"); export const v = 1`,
			`import "root"; import "outside"; log.push("main")`, "leaf,ready,root,done,outside1,main"},
		{"fulfilled leaf", `import "leaf"; await 0; throw failure`, `import "root"; await 0; export const v = 1`,
			`import "root"; import "outside";`, "failed,failed"},
		{"sync leaf", `import "leaf"; throw failure`, `import "root"; export const v = 1`,
			`import "root";`, "failed,failed"},
		{"async root", `import "leaf"; await 0; throw failure`, `import "root"; export const v = 1`,
			`import "root";`, "failed,failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			files := map[string]string{"root": tc.root, "leaf": tc.leaf, "main": tc.main,
				"outside": `import {v} from "leaf"; log.push("outside"+v)`}
			r.SetModuleLoader(func(spec, ref string) (string, string, error) { return spec, files[spec], nil })
			re := r.Realm()
			mustRun(t, re, `globalThis.log=[]; globalThis.failure=new Error("root failed");`)
			mustRun(t, re, `(async()=>{
                try {await import("main")} catch (e) {log.push(e===failure?"failed":"wrong");}
                try {await import("leaf")} catch (e) {log.push(e===failure?"failed":"wrong");}
            })()`)
			if err := r.RunJobs(); err != nil {
				t.Fatal(err)
			}
			if got := mustRun(t, re, `log.join()`).String(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAsyncModuleParents(t *testing.T) {
	r := New()
	re := r.Realm()
	files := map[string]string{
		"a":      `import "shared"; log.push("a"); Promise.resolve().then(()=>log.push("job"))`,
		"b":      `import "shared"; log.push("b")`,
		"c":      `import "a"; log.push("c")`,
		"shared": `await 1; log.push("shared")`,
		"main":   `import "c"; import "b"; log.push("main")`,
	}
	r.SetModuleLoader(func(spec, ref string) (string, string, error) { return spec, files[spec], nil })
	mustRun(t, re, `globalThis.log=[]; import("main")`)
	if err := r.RunJobs(); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, re, `log.join()`).String(); got != "shared,a,c,b,main,job" {
		t.Errorf("evaluation order %q", got)
	}
}

// Reject as soon as a dependency fails, even if an earlier one is still
// pending. An unrelated importer of that dependency can still complete.
func TestModuleConcurrentEvaluation(t *testing.T) {
	r := New()
	re := r.Realm()
	files := map[string]string{
		"slow":   `await new Promise(resolve=>globalThis.release=resolve); log.push("slow")`,
		"bad":    `await 0; throw failure`,
		"broken": `import "slow"; import "bad"; log.push("broken")`,
		"other":  `import "slow"; log.push("other")`,
	}
	r.SetModuleLoader(func(spec, ref string) (string, string, error) { return spec, files[spec], nil })
	mustRun(t, re, `
     globalThis.failure = Error("bad");
     globalThis.log = [];
     import("broken").catch(e=>log.push(e===failure?"failed":"wrong"));
     import("other").then(()=>log.push("done"));
 `)
	if err := r.RunJobs(); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, re, `log.join()`).String(); got != "failed" {
		t.Errorf("before release: %q", got)
	}
	mustRun(t, re, `release()`)
	if err := r.RunJobs(); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, re, `log.join()`).String(); got != "failed,slow,other,done" {
		t.Errorf("after release: %q", got)
	}
}

func TestModuleRequests(t *testing.T) {
	reqs, err := ModuleRequests(`import a from "a"; import {b} from "b"; export * from "c"; export {d} from "d"; import "a"; export const x = 1;`)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reqs, []string{"a", "b", "c", "d"}) {
		t.Errorf("got %v", reqs)
	}
	if _, err := ModuleRequests(`import {`); err == nil {
		t.Error("expected syntax error")
	}
}

func TestExoticNotHandled(t *testing.T) {
	var log []string
	color := "red"
	items := []string{"a", "b"}
	cls := NewClass(ClassSpec{Name: "S", Exotic: &Exotic{
		Len:  func(o *Object) int { return len(items) },
		Item: func(o *Object, i int) Value { return Str(items[i]) },
		SetItem: func(o *Object, i int, v Value) error {
			if i < len(items) {
				items[i] = v.String()
				return nil
			}
			return NotHandled
		},
		Named: func(o *Object, n string) (Value, bool) {
			if n == "color" {
				return Str(color), true
			}
			return Undefined, false
		},
		SetNamed: func(o *Object, n string, v Value) error {
			if n == "color" {
				log = append(log, "SetNamed color="+v.String())
				color = v.String()
				return nil
			}
			return NotHandled
		},
		NamedEnumerable: true,
		Names:           func(o *Object) []string { return []string{"color"} },
	}, Accessors: []Accessor{{Name: "cssText",
		Get: func(c *Call) (Value, error) { return Str("css"), nil },
		Set: func(c *Call) (Value, error) {
			log = append(log, "cssText setter "+c.String(0))
			return Undefined, nil
		}}}})
	r := New()
	re := r.Realm()
	re.Install(cls)
	re.Global().Set("s", objVal(re.NewInstance(cls, nil)))
	cases := []struct{ src, want string }{
		{`s.cssText = "a"; s.cssText`, "css"},
		{`s.foo = 1; s.foo`, "1"},
		{`s.foo = 2; s.foo`, "2"},
		{`Object.keys(s).join()`, "0,1,color,foo"}, // WebIDL: indices, supported names, own keys,
		{`s.color = "blue"; s.color`, "blue"},
		{`Object.defineProperty(s, "bar", {value: 3, enumerable: true}); s.bar`, "3"},
		{`s[0] = "x"; s[0]`, "x"},
		{`s[5] = "y"; s[5] + (5 in s) + Object.keys(s).length`, "ytrue6"},
		{`"use strict"; s.baz = 4; s.baz`, "4"},
	}
	for _, c := range cases {
		if got := mustRun(t, re, c.src).String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
	if strings.Join(log, ";") != "cssText setter a;SetNamed color=blue" {
		t.Errorf("log = %q", log)
	}
}

func TestJobRealms(t *testing.T) {
	rt := New()
	re := rt.NewRealm()
	re.SetData("frame")
	var fetchData []any
	rt.SetModuleFetcher(func(r *Realm, spec, ref string, done func(string, string, error)) {
		fetchData = append(fetchData, r.Data())
		done("x.js", "export default 1", nil)
	})
	var loadErr error
	loaded := false
	re.LoadModule("main.js", `await null; const m = await import('./x.js'); globalThis.ok = m.default;`, func(ns *Object, err error) {
		loadErr, loaded = err, true
	})
	rt.RunJobs()
	if !loaded || loadErr != nil {
		t.Fatalf("loaded=%v err=%v", loaded, loadErr)
	}
	if len(fetchData) != 1 || fetchData[0] != "frame" {
		t.Errorf("fetch realm data: %v", fetchData)
	}
	if v, _ := re.Global().Get("ok"); v.String() != "1" {
		t.Errorf("ok = %v", v)
	}

	// reaction jobs run in the handler's realm, whoever resolves
	main := rt.Realm()
	var seen []string
	tag := func(name string) Func {
		return func(c *Call) (Value, error) {
			if rt.CurrentRealm() == re {
				seen = append(seen, name+":frame")
			} else if rt.CurrentRealm() == main {
				seen = append(seen, name+":main")
			}
			return Undefined, nil
		}
	}
	main.Global().Set("probeMain", objVal(main.NewFunction("probeMain", 0, tag("m"))))
	re.Global().Set("probeFrame", objVal(re.NewFunction("probeFrame", 0, tag("f"))))
	re.Global().Set("mainProbe", mustRun(t, main, `probeMain`))
	mustRun(t, re, `Promise.resolve().then(probeFrame); Promise.resolve().then(mainProbe); (async () => { await 0; probeFrame() })()`)
	if strings.Join(seen, ",") != "f:frame,m:main,f:frame" {
		t.Errorf("job realms: %v", seen)
	}

	// syntax errors are created in the target realm
	_, err := re.RunScript("bad.js", "var = ;")
	var exc *Exception
	if !errors.As(err, &exc) {
		t.Fatalf("err = %v", err)
	}
	re.Global().Set("err", exc.Value())
	if v := mustRun(t, re, `err instanceof SyntaxError`); v.String() != "true" {
		t.Errorf("SyntaxError realm: %v", v)
	}
}

func TestDOMExceptionPrototype(t *testing.T) {
	rt := New()
	for i, re := range []*Realm{rt.Realm(), rt.NewRealm()} {
		re.Global().Set("thrower", objVal(re.NewFunction("thrower", 0, func(c *Call) (Value, error) {
			return Undefined, DOMException("NotFoundError", "gone")
		})))
		got := mustRun(t, re, `[Object.getPrototypeOf(DOMException.prototype) === Error.prototype, typeof new DOMException('x').toString,
			new DOMException('x') instanceof Error, (() => { try { thrower() } catch (e) { return e instanceof Error && e instanceof DOMException && e.toString() } })()].join()`).String()
		if got != "true,function,true,NotFoundError: gone" {
			t.Errorf("realm %d: %s", i, got)
		}
	}
}

func TestDefineFuncRealm(t *testing.T) {
	rt := New()
	a := rt.NewRealm()
	a.RunScript("", "1")
	b := rt.NewRealm()
	cls := NewClass(ClassSpec{Name: "N"})
	b.Install(cls)
	p := b.Prototype(cls)
	p.DefineFunc("t", 0, func(c *Call) (Value, error) { return Undefined, TypeError("y") }, FlagsDefault)
	p.DefineFunc("d", 0, func(c *Call) (Value, error) { return Undefined, DOMException("NotFoundError", "z") }, FlagsDefault)
	p.DefineGetter("g", func(c *Call) (Value, error) { return Undefined, TypeError("g") }, nil, FlagsDefault)
	b.Global().DefineFunc("gf", 0, func(c *Call) (Value, error) { return Undefined, TypeError("x") }, FlagsDefault)
	b.Global().Set("n", b.NewInstance(cls, nil).Value())
	got := mustRun(t, b, `const r = []; for (const f of [() => n.t(), () => n.d(), () => n.g, () => gf()]) { try { f() } catch (e) { r.push(e instanceof Error && (e instanceof TypeError || e instanceof DOMException)) } }
		r.push(Object.getPrototypeOf(n.t) === Function.prototype, Object.getPrototypeOf(gf) === Function.prototype); r.join()`).String()
	if got != "true,true,true,true,true,true" {
		t.Errorf("got %s", got)
	}
}

func TestCallerRealm(t *testing.T) {
	rt := New()
	a, b := rt.NewRealm(), rt.NewRealm()
	a.SetData("A")
	b.SetData("B")
	var log []string
	name := func(re *Realm) string {
		if re == nil {
			return "nil"
		}
		return fmt.Sprint(re.Data())
	}
	helper := func() string { return name(rt.ScriptRealm()) }
	f := a.NewFunction("f", 0, func(c *Call) (Value, error) {
		if s := helper(); s != name(c.CallerRealm()) {
			log = append(log, "ScriptRealm "+s)
		}
		log = append(log, name(c.CallerRealm())+"/"+name(c.Realm()))
		return Undefined, nil
	})
	b.Global().Set("f", objVal(f))
	// a proxy whose get trap is a native of realm A
	handler := a.NewObject()
	handler.DefineFunc("get", 3, func(c *Call) (Value, error) {
		log = append(log, "trap:"+name(c.CallerRealm()))
		return Int(1), nil
	}, FlagsDefault)
	b.Global().Set("handler", objVal(handler))
	mustRun(t, b, `f(); [0].forEach(f); Reflect.apply(f, null, []); new Proxy({}, handler).x`)
	if _, err := f.Call(Undefined); err != nil {
		t.Fatal(err)
	}
	if rt.ScriptRealm() != nil {
		t.Error("ScriptRealm outside scripts")
	}
	if got := strings.Join(log, ","); got != "B/A,B/A,B/A,trap:B,nil/A" {
		t.Errorf("got %s", got)
	}

	// SetThis changes what the native sees
	g := b.NewFunction("g", 0, func(c *Call) (Value, error) {
		c.SetThis(Int(7))
		return c.This(), nil
	})
	b.Global().Set("g", objVal(g))
	if v := mustRun(t, b, `g.call({})`); v.String() != "7" {
		t.Errorf("SetThis: %v", v)
	}
}

func TestHTMLDDAAndCallableInstances(t *testing.T) {
	rt := New()
	re := rt.Realm()
	coll := NewClass(ClassSpec{Name: "HTMLCollectionX", Exotic: &Exotic{
		Len:  func(o *Object) int { return 2 },
		Item: func(o *Object, i int) Value { return Int(int64(i + 1)) },
	}})
	all := NewClass(ClassSpec{Name: "HTMLAllCollection", Parent: coll, HTMLDDA: true,
		CallInstance: func(c *Call) (Value, error) {
			if c.Len() == 0 {
				return Null, nil
			}
			return Str("item " + c.String(0) + " of " + c.Callee().ClassName()), nil
		}})
	callable := NewClass(ClassSpec{Name: "Caller", CallInstance: func(c *Call) (Value, error) {
		return c.This(), nil
	}})
	re.Install(coll, all, callable)
	a := re.NewInstance(all, nil)
	re.Global().Set("all", a.Value())
	re.Global().Set("callee", re.NewInstance(callable, nil).Value())
	got := mustRun(t, re, `[typeof all, !all, all == null, all == undefined, all === undefined, all ? 1 : 2, all ?? "nullish",
		Object.keys(all).length, all[1], all(0), Reflect.apply(all, null, ["x"]), all(), Object.prototype.toString.call(all),
		typeof callee, Reflect.apply(callee, 7, []), [1].map(callee, "t")[0], all instanceof HTMLCollectionX].join()`).String()
	want := "undefined,true,true,true,false,2,[object HTMLAllCollection],2,2,item 0 of HTMLAllCollection,item x of HTMLAllCollection,,[object HTMLAllCollection],function,7,t,true"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if a.IsFunction() || !a.IsCallable() {
		t.Error("IsFunction/IsCallable")
	}
	q := mustRun(t, re, `[new ArrayBuffer(2), new SharedArrayBuffer(2), new Float32Array(2), new DataView(new ArrayBuffer(3)), function () {}]`).Object()
	for i, want := range []string{"ab", "sab", "ta:Float32Array", "dv", "fn"} {
		v, _ := q.GetIndex(i)
		o := v.Object()
		var got string
		switch {
		case o.IsArrayBuffer():
			got = "ab"
		case o.IsSharedArrayBuffer():
			got = "sab"
		case o.IsTypedArray():
			got = "ta:" + o.TypedArrayName()
		case o.IsDataView():
			got = "dv"
		case o.IsFunction():
			got = "fn"
		}
		if got != want {
			t.Errorf("%d: got %s want %s", i, got, want)
		}
		if b, ok := o.Bytes(); i < 4 && (!ok || len(b) == 0) {
			t.Errorf("%d: Bytes %v %v", i, b, ok)
		}
	}
}

func TestAtomicsWaitNotify(t *testing.T) {
	main := New()
	sab := mustRun(t, main.Realm(), `globalThis.i32 = new Int32Array(new SharedArrayBuffer(8)); i32.buffer`).Object()
	mem, _ := sab.Bytes()

	worker := New()
	worker.SetCanBlock(true)
	wsab := worker.Realm().NewSharedArrayBuffer(mem)
	worker.Realm().Global().Set("sab", objVal(wsab))
	if v := mustRun(t, worker.Realm(), `const a = new Int32Array(sab); [Atomics.wait(a, 0, 1), Atomics.wait(a, 0, 0, 5)].join()`).String(); v != "not-equal,timed-out" {
		t.Fatalf("wait results: %s", v)
	}
	done := make(chan string)
	go func() {
		v, err := worker.Realm().RunScript("w.js", `const b = new Int32Array(sab); Atomics.store(b, 1, 42); Atomics.wait(b, 0, 0, 5000) + ":" + Atomics.load(b, 0)`)
		if err != nil {
			done <- err.Error()
			return
		}
		done <- v.String()
	}()
	// wait until the worker is blocked, then notify from the main runtime
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := mustRun(t, main.Realm(), `Atomics.load(i32, 1) === 42 ? (Atomics.store(i32, 0, 7), Atomics.notify(i32, 0)) : -1`)
		if v.String() == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker never waited")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := <-done; got != "ok:7" {
		t.Errorf("worker: %s", got)
	}

	// Interrupt stops a blocked wait
	go func() {
		time.Sleep(30 * time.Millisecond)
		worker.Interrupt("stop")
	}()
	_, err := worker.Realm().RunScript("w2.js", `Atomics.wait(new Int32Array(sab), 0, 7)`)
	var ie *InterruptedError
	if !errors.As(err, &ie) {
		t.Errorf("interrupt: %v", err)
	}
}

func TestNamedOnlyIndexNames(t *testing.T) {
	rt := New()
	re := rt.Realm()
	data := map[string]string{"0": "zero", "a": "A", "item": "shadowed"}
	order := []string{"a", "0", "item"}
	cls := NewClass(ClassSpec{Name: "DOMStringMapX", Exotic: &Exotic{
		Named: func(o *Object, name string) (Value, bool) {
			v, ok := data[name]
			return Str(v), ok
		},
		Names:           func(o *Object) []string { return order },
		NamedEnumerable: true,
	}, Methods: []Method{{Name: "item", Fn: func(c *Call) (Value, error) { return Undefined, nil }}}})
	re.Install(cls)
	re.Global().Set("ds", re.NewInstance(cls, nil).Value())
	got := mustRun(t, re, `ds.own = 1; [Object.keys(ds).join(), ds[0], 0 in ds, JSON.stringify(Object.getOwnPropertyDescriptor(ds, "0"))].join("|")`).String()
	if want := `a,0,own|zero|true|{"value":"zero","writable":false,"enumerable":true,"configurable":true}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestV8StackAndMessages(t *testing.T) {
	rt := New()
	re := rt.Realm()
	msg := func(src string) string {
		t.Helper()
		_, err := re.RunScript("m.js", src)
		var exc *Exception
		if !errors.As(err, &exc) {
			t.Fatalf("%s: %v", src, err)
		}
		m, _ := exc.Value().Object().Get("message")
		return m.String()
	}
	for src, want := range map[string]string{
		`null.x`:                             "Cannot read properties of null (reading 'x')",
		`var u; u.y = 1`:                     "Cannot set properties of undefined (setting 'y')",
		`var o = {a: {}}; o.a.f()`:           "o.a.f is not a function",
		`var a = [1]; a[0]()`:                "a[0] is not a function",
		`var o = {}; o["k"]()`:               "o.k is not a function",
		`function g() { return {} } g().h()`: "g(...).h is not a function",
		`nope()`:                             "nope is not defined",
		`var v = 1; v()`:                     "v is not a function",
		`var o = {}; new o.C()`:              "o.C is not a constructor",
		`var o = {}; for (const x of o) ;`:   "o is not iterable",
		`new Map(5)`:                         "number 5 is not iterable (cannot read property Symbol(Symbol.iterator))",
	} {
		if got := msg(src); got != want {
			t.Errorf("%s: got %q want %q", src, got, want)
		}
	}
	re = rt.NewRealm()
	sv, err := re.RunScript("stack.js", `
function f() { return new TypeError("boom") }
const o = { m() { return f() } };
o.m().stack`)
	if err != nil {
		t.Fatal(err)
	}
	stack := sv.String()
	want := "TypeError: boom\n    at f (stack.js:2:23)\n    at Object.m (stack.js:3:26)\n    at stack.js:4:3"
	if stack != want {
		t.Errorf("stack:\n%s\nwant:\n%s", stack, want)
	}
	_, err = re.RunScript("e.js", "function z() { null.q }\nz()")
	if got := err.Error(); got != "TypeError: Cannot read properties of null (reading 'q')\n    at z (e.js:1:21)\n    at e.js:2:1" {
		t.Errorf("Exception.Error: %q", got)
	}
}

func TestBatch7ImportMetaJobsScheduler(t *testing.T) {
	// 1. import.meta is the meta of the module containing the code
	rt := New()
	a := rt.NewRealm()
	var hooks []string
	rt.SetImportMeta(func(m string, meta *Object) { hooks = append(hooks, m) })
	load := func(name, src string) {
		a.LoadModule(name, src, func(ns *Object, err error) {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
		rt.RunJobs()
	}
	load("m.js", `globalThis.f = () => import.meta; globalThis.g = async () => { await 0; return import.meta }`)
	load("caller.js", `globalThis.r = [f() === import.meta, f().url, import.meta.url]; g().then(m => globalThis.r.push(m.url))`)
	if v := mustRun(t, a, `r.join()`).String(); v != "false,m.js,caller.js,m.js" {
		t.Errorf("import.meta: %s (hooks %v)", v, hooks)
	}

	// 2. jobs of a disabled realm are dropped
	b := rt.NewRealm()
	var ran []string
	b.Global().Set("h", objVal(b.NewFunction("h", 0, func(c *Call) (Value, error) {
		ran = append(ran, "h")
		return Undefined, nil
	})))
	hb := mustRun(t, b, `h`).Object()
	a.Global().Set("hb", objVal(hb))
	a.Global().Set("disableB", objVal(a.NewFunction("disableB", 0, func(c *Call) (Value, error) {
		b.SetJobsEnabled(false)
		return Undefined, nil
	})))
	// queued before and after disabling, in the same checkpoint
	mustRun(t, a, `Promise.resolve().then(hb); disableB(); Promise.resolve().then(hb); Promise.resolve().then(() => globalThis.aRan = true)`)
	rt.RunJobs()
	if len(ran) != 0 || mustRun(t, a, `globalThis.aRan`).String() != "true" {
		t.Errorf("disabled realm ran %v", ran)
	}
	b.SetJobsEnabled(true)
	mustRun(t, a, `Promise.resolve().then(hb)`)
	rt.RunJobs()
	if len(ran) != 1 {
		t.Errorf("re-enabled realm: %v", ran)
	}

	// 3. import scheduler: import() settles from the host's task
	var tasks []func()
	var schedRealm *Realm
	rt.SetImportScheduler(func(re *Realm, cont func()) {
		schedRealm = re
		tasks = append(tasks, cont)
	})
	mustRun(t, a, `globalThis.st = "pending"; import("m.js").then(ns => { globalThis.st = "done" })`)
	rt.RunJobs()
	if st := mustRun(t, a, `st`).String(); st != "pending" || len(tasks) != 1 || schedRealm != a {
		t.Fatalf("before task: %s %d", st, len(tasks))
	}
	tasks[0]()
	if st := mustRun(t, a, `st`).String(); st != "done" {
		t.Errorf("after task: %s", st)
	}
}

func TestRegExpInterrupt(t *testing.T) {
	rt := New()
	rt.SetDeadline(time.Now().Add(100 * time.Millisecond))
	start := time.Now()
	_, err := rt.Realm().RunScript("re.js", `/(a+)+$/.test("a".repeat(40) + "b")`)
	var ie *InterruptedError
	if !errors.As(err, &ie) || time.Since(start) > 2*time.Second {
		t.Fatalf("deadline: %v after %v", err, time.Since(start))
	}
	rt.SetDeadline(time.Time{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		rt.Interrupt("stop")
	}()
	_, err = rt.Realm().RunScript("re2.js", `"x".repeat(30).replace(/(x+x+)+y/g, "")`)
	if !errors.As(err, &ie) {
		t.Fatalf("interrupt: %v", err)
	}
}

func TestSetCallbacksEnabled(t *testing.T) {
	rt := New()
	a, b := rt.Realm(), rt.NewRealm()
	h := mustRun(t, b, `() => globalThis.ran = true`)
	bound := mustRun(t, b, `(function () { globalThis.ranBound = true }).bind(null)`)
	rejected := mustRun(t, b, `Promise.reject(new Error('x'))`)
	asyncB := mustRun(t, b, `async () => { await null; throw new Error('y') }`)
	b.SetCallbacksEnabled(false)
	a.Global().Set("h", h)
	a.Global().Set("hb", bound)
	a.Global().Set("rejected", rejected)
	a.Global().Set("asyncB", asyncB)
	mustRun(t, a, `
		globalThis.out = [];
		Promise.resolve().then(h);
		Promise.resolve().then(hb);
		(async () => { out.push(await rejected.catch(() => 'caught')) })();
		asyncB().then(() => out.push('resolved'), e => out.push('rejected ' + e.message));`)
	rt.RunJobs()
	if got := mustRun(t, a, `out.sort().join()`).String(); got != "caught,rejected y" {
		t.Errorf("a: %s", got)
	}
	if got := mustRun(t, b, `[globalThis.ran, globalThis.ranBound].join()`).String(); got != "," {
		t.Errorf("dead realm callbacks ran: %s", got)
	}
}

func TestCompileAfterLocalAtom(t *testing.T) {
	rt := New()
	re := rt.Realm()
	// the name becomes a local atom of rt first ...
	mustRun(t, re, `var zzLocalThenGlobal1 = 5; globalThis.obj = {zzLocalThenGlobal2: 7}`)
	// ... and a global atom when shared code is compiled later
	s, err := Compile("shared.js", `zzLocalThenGlobal1 + obj.zzLocalThenGlobal2 + obj["zzLocalThenGlobal2"] + Math.max(1, 2)`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := re.Run(s)
	if err != nil || v.String() != "21" {
		t.Fatalf("got %v, %v", v, err)
	}
	// a fresh runtime shares the bytecode
	re2 := New().Realm()
	mustRun(t, re2, `var zzLocalThenGlobal1 = 1; globalThis.obj = {zzLocalThenGlobal2: 2}`)
	if v, err := re2.Run(s); err != nil || v.String() != "7" {
		t.Fatalf("fresh runtime: %v, %v", v, err)
	}
	if si, _ := re2.in().scriptInst(s); si.fc != s.fc {
		t.Error("fresh runtime did not share the bytecode")
	}
}

// TestAwaitUsingInModule checks that a module whose only await is a
// declaration's goes on after it, and that those that import it wait.
func TestAwaitUsingInModule(t *testing.T) {
	for _, src := range []string{
		`log.push("start"); { await using x = { [Symbol.dispose]() { log.push("disposed"); } }; log.push("used"); } log.push("after"); export const v = 1;`,
		`log.push("start"); for (await using x of [{ [Symbol.dispose]() { log.push("disposed"); } }]) log.push("used"); log.push("after"); export const v = 1;`,
	} {
		r := New()
		if _, err := r.RunScript("log.js", "var log = []"); err != nil {
			t.Fatal(err)
		}
		r.SetModuleLoader(func(spec, referrer string) (string, string, error) { return "/used.js", src, nil })
		if _, err := r.RunModule("/main.js", `import { v } from "./used.js"; log.push("main " + v);`); err != nil {
			t.Fatal(err)
		}
		if err := r.RunJobs(); err != nil {
			t.Fatal(err)
		}
		v, _ := r.RunScript("get.js", "log.join()")
		if got, want := r.toString(v).String(), "start,used,disposed,after,main 1"; got != want {
			t.Errorf("got %s, not %s", got, want)
		}
	}
}

// Fetching a graph may consume a prepared tree and find a JSON import.
// Neither the source nor its dependencies run until evaluation.
func TestPreparedModuleGraph(t *testing.T) {
	rt := New()
	re := rt.Realm()
	var execute func()
	rt.SetImportScheduler(func(_ *Realm, fn func()) { execute = fn })
	var requests []string
	rt.SetModuleSourceFetcher(func(_ *Realm, spec, ref, typ string, done func(ModuleSource, error)) {
		requests = append(requests, ref+" "+spec+" "+typ)
		if spec == "data" && typ == "json" {
			done(ModuleSource{Name: "data", Source: `{"n":42}`}, nil)
			return
		}
		if spec == "next" {
			done(PrepareModule("next", `globalThis.ran++;export const a=9;`), nil)
			return
		}
		done(ModuleSource{}, errors.New("unexpected import "+spec))
	})
	src := PrepareModule("main", `import value from "data" with {type:"json"}; globalThis.ran=value.n;`)
	var graph *ModuleGraph
	re.FetchModuleGraph(src, func(g *ModuleGraph, err error) {
		if err != nil {
			t.Fatal(err)
		}
		graph = g
	})
	if graph == nil || !reflect.DeepEqual(requests, []string{"main data json"}) {
		t.Fatalf("graph %v requests %q", graph, requests)
	}
	if got := mustRun(t, re, "typeof ran").String(); got != "undefined" {
		t.Fatalf("ran before evaluation: %v", got)
	}
	graph.Evaluate(func(_ *Object, err error) {
		if err != nil {
			t.Error(err)
		}
	})
	mustRun(t, re, `import("next").then(x=>globalThis.answer=x.a)`)
	if len(requests) != 2 || execute == nil || mustRun(t, re, "ran").String() != "42" {
		t.Fatalf("before task: %q, task=%t", requests, execute != nil)
	}
	execute()
	if got := mustRun(t, re, `[ran,answer].join()`).String(); got != "43,9" {
		t.Fatalf("after task: %q", got)
	}
}

// A failure deeper in the first branch takes priority over a failure
// which happened to arrive first. A cycle in the graph must terminate.
func TestModuleGraphErrorOrder(t *testing.T) {
	rt := New()
	var slow func(ModuleSource, error)
	early, late := errors.New("early"), errors.New("late")
	rt.SetModuleSourceFetcher(func(_ *Realm, spec, ref, typ string, done func(ModuleSource, error)) {
		switch spec {
		case "b":
			done(ModuleSource{Name: "b", Source: `import "a"; import "slow"`}, nil)
		case "slow":
			slow = done
		default:
			done(ModuleSource{}, early)
		}
	})
	var failure error
	rt.Realm().FetchModuleGraph(ModuleSource{Name: "a", Source: `import "b";import "fast"`}, func(_ *ModuleGraph, err error) { failure = err })
	if slow == nil || failure != nil {
		t.Fatalf("before slow response: %v", failure)
	}
	slow(ModuleSource{}, late)
	if failure != late {
		t.Errorf("got %v, want %v", failure, late)
	}
}

// Link finds that a name is not exported before anything runs.
func TestModuleGraphLink(t *testing.T) {
	rt := New()
	re := rt.Realm()
	rt.SetModuleSourceFetcher(func(_ *Realm, spec, ref, typ string, done func(ModuleSource, error)) {
		done(ModuleSource{Name: spec, Source: `globalThis.ran = 1; export const a = 1;`}, nil)
	})
	for name, want := range map[string]string{"a": "", "b": "SyntaxError"} {
		re.FetchModuleGraph(ModuleSource{Name: "main " + name, Source: `import {` + name + `} from "dep"`}, func(g *ModuleGraph, err error) {
			if err != nil {
				t.Fatal(err)
			}
			if err = g.Link(); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
				t.Errorf("link %s: %v, want %q", name, err, want)
			}
		})
	}
	if got := mustRun(t, re, "typeof ran").String(); got != "undefined" {
		t.Errorf("a module ran: %s", got)
	}
}

// NotRun tells a script that does not compile from one that throws, be it
// the SyntaxError of another.
func TestExceptionNotRun(t *testing.T) {
	rt := New()
	re := rt.Realm()
	_ = re.Global().Set("run", re.NewFunction("run", 1, func(call *Call) (Value, error) {
		return re.RunScript("inner.js", call.String(0))
	}).Value())
	for src, want := range map[string]bool{"}": true, "throw 1": false, `eval("}")`: false, `run("}")`: false, `new Function("}")`: false} {
		_, err := re.RunScript("a.js", src)
		ex, ok := err.(*Exception)
		if !ok || ex.NotRun() != want {
			t.Errorf("%s: %v, NotRun %t, want %t", src, err, ok && ex.NotRun(), want)
		}
	}
}

func TestClassicImportBase(t *testing.T) {
	rt := New()
	re := rt.Realm()
	var bases []string
	rt.SetModuleFetcher(func(_ *Realm, spec, ref string, done func(string, string, error)) {
		bases = append(bases, ref)
		done(ref+"/dep", "", nil)
	})
	const file = "https://cdn.test/x.js"
	text := `void import("./dep.js")` + strings.Repeat(" ", 2*codeCacheMin)
	p := PrepareScript(file, text)
	for _, base := range []string{"about:blank", "", "https://example.test/app/"} {
		if _, err := re.RunScriptWithBase(file, text, base, 0, 0, p); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(bases, []string{"about:blank", file, "https://example.test/app/"}) {
		t.Errorf("import bases %q", bases)
	}
}

func TestModuleQuotedExportNames(t *testing.T) {
	r := New()
	src := map[string]string{
		"source":    `let n=1; export {n as "*", n as "", n as "😀", n as "\ue000"}; export function change(){n++}; export default 4;`,
		"named":     `import {"*" as x} from "source"; export {x as first}; export {"*" as second, "" as third} from "source";`,
		"namespace": `import * as ns from "source"; export {ns}; export * as "" from "source"; export * as "*" from "source";`,
		"stars":     `export * from "source"; export * from "again";`,
		"again":     `export * from "source";`,
	}
	r.SetModuleLoader(func(spec, ref string) (string, string, error) { return spec, src[spec], nil })
	ns, err := r.Realm().RunModule("entry", `
	 import * as source from "source";
	 import * as via from "named";
	 import * as stars from "stars";
	 import * as names from "namespace";
	 import {"*" as first, "" as second} from "source";
	 export const before=first+second;
	 source.change();
	 export const after=[first,second,via.first,via.second,via.third,stars["*"],stars[""]].join();
	 export const ordered=Object.keys(stars).join("/");
	 export const namespaces=names.ns===source && names[""]===source && names["*"]===source && Object.keys(names).length===3;
	`)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"before": "2", "after": "2,2,2,2,2,2,2", "namespaces": "true", "ordered": "/*/change/😀/\ue000"} {
		if v, _ := ns.Get(key); v.String() != want {
			t.Errorf("%s = %q, want %q", key, v.String(), want)
		}
	}
	if _, err := r.Realm().RunModule("missing", `export {"*" as x} from "empty";`); err == nil {
		t.Fatal("named star re-export must resolve")
	}
}

func TestModuleNestedStarResolution(t *testing.T) {
	for _, same := range []bool{false, true} {
		r := New()
		src := map[string]string{
			"a":     `export const value=1;`,
			"b":     `export const value=2;`,
			"via":   `export * from "a"; export * from "b"`,
			"outer": `export * from "via"; export * from "other"`,
			"other": `export {value} from "a"`,
		}
		if same {
			src["b"] = `export {value} from "a"`
		}
		r.SetModuleLoader(func(spec, ref string) (string, string, error) { return spec, src[spec], nil })
		re := r.Realm()
		ns, err := re.RunModule("ns", `import * as outer from "outer"; export const present="value" in outer`)
		if err != nil {
			t.Fatal(err)
		}
		if v, _ := ns.Get("present"); v != Bool(same) {
			t.Errorf("same binding %t, present = %v", same, v)
		}
		_, err = re.RunModule("direct", `import {value} from "outer"`)
		if (err == nil) != same {
			t.Errorf("same binding %t, named import error = %v", same, err)
		}
	}
}

func TestTextAndBytesModuleIdentity(t *testing.T) {
	r := New()
	r.SetModuleLoader(func(spec, ref string) (string, string, error) {
		if spec == "raw" {
			return spec, "\x00\xff\x80\n", nil
		}
		return spec, "42", nil
	})
	ns, err := r.Realm().RunModule("entry", `
 import num from "same" with {type:"json"};
 import text from "same" with {type:"text"};
 import bytes from "same" with {type:"bytes"};
 import * as again from "same" with {type:"bytes"};
 import raw from "raw" with {type:"bytes"};
 let failures=0;
 for(let i=0;i<100;i++){
   try { bytes[0]=i } catch(e) { if (e instanceof TypeError) failures++ }
 }
 export const result=[num===42,text==="42",bytes===again.default,bytes instanceof Uint8Array,
 bytes.buffer.immutable,bytes.join("."),raw.join("."),failures].join()
 `)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ns.Get("result"); got.String() != "true,true,true,true,true,52.50,0.255.128.10,100" {
		t.Fatal(got)
	}
}
