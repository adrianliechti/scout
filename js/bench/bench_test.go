// Package bench measures the scout/js engine on binding-heavy and general
// workloads and on browser page startup. Run with:
//
//	CGO_ENABLED=0 go test ./js/bench -bench . -benchmem
//
// js/README.md records the numbers of the last comparison with goja (the
// goja side was removed together with the goja dependency).
//
// Each JS benchmark calls run(n) once with n = b.N, so ns/op is the cost of
// one loop iteration in JavaScript.
package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/js"
)

// node is a stand-in for *html.Node.
type node struct {
	tag   string
	text  string
	attrs map[string]string
	kids  []*node
}

// ---------------------------------------------------------------------------
// scout/js bindings (declared once per process)

var (
	pNodeClass, pElemClass *js.Class
)

func thisNode(c *js.Call) (*node, error) { return js.This[*node](c, pNodeClass) }

func init() {
	pNodeClass = js.NewClass(js.ClassSpec{
		Name: "Node",
		Accessors: []js.Accessor{
			{Name: "nodeType", Get: func(c *js.Call) (js.Value, error) {
				if _, err := thisNode(c); err != nil {
					return js.Undefined, err
				}
				return js.Int(1), nil
			}},
			{Name: "textContent", Get: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				return js.Str(n.text), nil
			}, Set: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				n.text = c.String(0)
				return js.Undefined, nil
			}},
		},
		Methods: []js.Method{
			{Name: "appendChild", Length: 1, Fn: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				k, ok := js.HostOf[*node](c.Arg(0), pNodeClass)
				if !ok {
					return js.Undefined, js.TypeError("not a Node")
				}
				n.kids = append(n.kids, k)
				return c.Arg(0), nil
			}},
		},
	})
	pElemClass = js.NewClass(js.ClassSpec{
		Name:   "Element",
		Parent: pNodeClass,
		Methods: []js.Method{
			{Name: "getAttribute", Length: 1, Fn: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				v, ok := n.attrs[c.String(0)]
				if !ok {
					return js.Null, nil
				}
				return js.Str(v), nil
			}},
			{Name: "setAttribute", Length: 2, Fn: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				n.attrs[c.String(0)] = c.String(1)
				return js.Undefined, nil
			}},
		},
		Accessors: []js.Accessor{{Name: "tagName", Get: func(c *js.Call) (js.Value, error) {
			n, err := thisNode(c)
			if err != nil {
				return js.Undefined, err
			}
			return js.Str(n.tag), nil
		}}},
	})
}

type scoutPage struct {
	rt       *js.Runtime
	realm    *js.Realm
	wrappers map[*node]*js.Object
}

func (p *scoutPage) wrap(n *node) js.Value {
	if o := p.wrappers[n]; o != nil {
		return js.ObjectValue(o)
	}
	o := p.realm.NewInstance(pElemClass, n)
	p.wrappers[n] = o
	return js.ObjectValue(o)
}

func newScout(tb testing.TB) *scoutPage {
	rt := js.New()
	p := &scoutPage{rt: rt, realm: rt.Realm(), wrappers: map[*node]*js.Object{}}
	p.realm.Install(pNodeClass, pElemClass)
	doc := p.realm.NewObject()
	doc.DefineFunc("createElement", 1, func(c *js.Call) (js.Value, error) {
		return p.wrap(&node{tag: strings.ToUpper(c.String(0)), attrs: map[string]string{}}), nil
	}, js.Writable|js.Configurable)
	p.realm.Global().Set("document", js.ObjectValue(doc))
	p.realm.Global().Set("el", p.wrap(&node{tag: "DIV", text: "hello", attrs: map[string]string{"id": "x"}}))
	return p
}

func (p *scoutPage) bench(b *testing.B, src string) {
	if _, err := p.realm.RunScript("bench.js", src); err != nil {
		b.Fatal(err)
	}
	run, _ := p.realm.Global().Get("run")
	b.ReportAllocs()
	b.ResetTimer()
	if _, err := run.Object().Call(js.Undefined, js.Int(int64(b.N))); err != nil {
		b.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// workloads

var workloads = []struct{ name, src string }{
	// accessor on the prototype chain (Node.prototype.nodeType)
	{"GetterLoop", `function run(n) { let s = 0; for (let i = 0; i < n; i++) s += el.nodeType; return s }`},
	// string-returning getter
	{"StringGetter", `function run(n) { let s = 0; for (let i = 0; i < n; i++) s += el.tagName.length; return s }`},
	// expando (own data property) on a host object
	{"ExpandoGet", `el.foo = 1; function run(n) { let s = 0; for (let i = 0; i < n; i++) s += el.foo; return s }`},
	// method call with a string argument
	{"MethodStringArg", `function run(n) { let s = 0; for (let i = 0; i < n; i++) if (el.getAttribute("id") !== null) s++; return s }`},
	{"SetAttribute", `function run(n) { for (let i = 0; i < n; i++) el.setAttribute("data-x", "v"); }`},
	{"SetterLoop", `function run(n) { for (let i = 0; i < n; i++) el.textContent = "abc"; }`},
	// a new wrapper per iteration (Go node + JS object)
	{"CreateWrapper", `function run(n) { let last; for (let i = 0; i < n; i++) last = document.createElement("div"); return last }`},
	{"AppendChild", `const p = document.createElement("ul"), c = document.createElement("li"); function run(n) { for (let i = 0; i < n; i++) p.appendChild(c); }`},
	// plain JavaScript
	{"Fib", `function fib(x) { return x < 2 ? x : fib(x - 1) + fib(x - 2) } function run(n) { for (let i = 0; i < n; i++) fib(15) }`},
	{"SmallObjects", `function run(n) { let arr = [], t = 0; for (let i = 0; i < n; i++) { arr.push({i, s: "x"}); if (arr.length === 100000) { t += arr.length; arr = [] } } return t + arr.length }`},
	{"ObjectAlloc", `function run(n) { let t = 0; for (let i = 0; i < n; i++) { const o = {a: i, b: i + 1, c: [i]}; t += o.a + o.b + o.c[0] } return t }`},
	{"ArrayPushSum", `function run(n) { const a = []; for (let i = 0; i < n; i++) a.push(i); let s = 0; for (const v of a) s += v; return s }`},
	{"StringConcat", `function run(n) { let s = ""; for (let i = 0; i < n; i++) { s += "ab"; if (s.length > 1000) s = "" } return s.length }`},
	{"ClassMethod", `class P { constructor(x) { this.x = x } get dbl() { return this.x * 2 } inc() { this.x++ } } const p = new P(1); function run(n) { let s = 0; for (let i = 0; i < n; i++) { p.inc(); s += p.dbl } return s }`},
	{"Closure", `function mk() { let c = 0; return () => ++c } const f = mk(); function run(n) { let s = 0; for (let i = 0; i < n; i++) s += f(); return s }`},
	{"DurationClock", `const fmt = new Intl.DurationFormat("en", {style:"digital"}), d = Temporal.Duration.from("PT2H1M21.123456789S"); function run(n) { let s = 0; for (let i = 0; i < n; i++) s += fmt.format(d).length; return s }`},
	{"JSONRoundTrip", `const o = {a: [1, 2, 3], b: "str", c: {d: true, e: null}}; function run(n) { let s = 0; for (let i = 0; i < n; i++) s += JSON.parse(JSON.stringify(o)).a.length; return s }`},
	{"RegExp", `const re = /(\w+)@(\w+)\.com/; function run(n) { let s = 0; for (let i = 0; i < n; i++) if (re.test("mail me: someone@example.com now")) s++; return s }`},
	{"RegExpExecLocal", `const re = /([a-z])([0-9])?/y, s = "ab1c"; function run(n) { let m, count = 0; for (let i = 0; i < n; i++) { re.lastIndex = i & 3; if (m = re.exec(s)) count += m[1].length + (m[2] !== undefined); } return count }`},
	{"RegExpExecEscape", `const re = /([a-z])([0-9])?/y, s = "ab1c"; function run(n) { let m, out = []; for (let i = 0; i < n; i++) { re.lastIndex = i & 3; if (m = re.exec(s)) out.push(m); } return out.length }`},
	{"RegExpLiteralLong", `const s = "x".repeat(10000) + "needle" + "y".repeat(100); const re = /needle/; function run(n) { let c = 0; for (let i = 0; i < n; i++) if (re.test(s)) c++; return c }`},
	{"RegExpTrim", `const s = "   hello world, this is a test   "; const re = /^\s+|\s+$/g; function run(n) { let c = 0; for (let i = 0; i < n; i++) c += s.replace(re, "").length; return c }`},
	{"RegExpSplit", `const s = "alpha, beta,gamma,  delta, epsilon,zeta, eta, theta"; function run(n) { let c = 0; for (let i = 0; i < n; i++) c += s.split(/,\s*/).length; return c }`},
	{"RegExpReplaceFn", `const s = "the quick brown fox jumps over the lazy dog"; function run(n) { let c = 0; for (let i = 0; i < n; i++) c += s.replace(/\b(\w)(\w*)/g, (m, a, b) => a.toUpperCase() + b).length; return c }`},
	{"RegExpURL", `const urls = ["https://example.com/path/to/page?x=1&y=2#frag", "http://localhost:8080/", "ftp://files.example.org/pub/file.txt", "not a url at all"]; const re = /^([a-z][a-z0-9+.-]*):\/\/([^\/?#:]+)(?::(\d+))?(\/[^?#]*)?(?:\?([^#]*))?(?:#(.*))?$/i; function run(n) { let c = 0; for (let i = 0; i < n; i++) { const m = re.exec(urls[i & 3]); if (m) c += m[2].length } return c }`},
}

func BenchmarkScout(b *testing.B) {
	for _, w := range workloads {
		b.Run(w.name, func(b *testing.B) { newScout(b).bench(b, w.src) })
	}
}

// ---------------------------------------------------------------------------
// startup: a new runtime with ~600 native members (60 classes x 4 methods,
// 4 getters, 2 accessors), as a browser page does.

const (
	nClasses   = 60
	nMethods   = 4
	nGetters   = 4
	nAccessors = 2
)

var startupClasses = func() []*js.Class {
	noop := func(c *js.Call) (js.Value, error) { return js.Undefined, nil }
	var out []*js.Class
	var parent *js.Class
	for i := 0; i < nClasses; i++ {
		spec := js.ClassSpec{Name: fmt.Sprintf("Iface%d", i)}
		if i%5 != 0 {
			spec.Parent = parent
		}
		for j := 0; j < nMethods; j++ {
			spec.Methods = append(spec.Methods, js.Method{Name: fmt.Sprintf("m%d", j), Length: 1, Fn: noop})
		}
		for j := 0; j < nGetters; j++ {
			spec.Accessors = append(spec.Accessors, js.Accessor{Name: fmt.Sprintf("g%d", j), Get: noop})
		}
		for j := 0; j < nAccessors; j++ {
			spec.Accessors = append(spec.Accessors, js.Accessor{Name: fmt.Sprintf("a%d", j), Get: noop, Set: noop})
		}
		c := js.NewClass(spec)
		out = append(out, c)
		parent = c
	}
	return out
}()

func BenchmarkStartupScout(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rt := js.New()
		rt.Realm().Install(startupClasses...)
	}
}

// ---------------------------------------------------------------------------
// polyfill compile: parse + bytecode for browser/*.js (about 13k lines).

func polyfillSources(b *testing.B) map[string]string {
	files, _ := filepath.Glob("../../browser/*.js")
	if len(files) == 0 {
		b.Skip("browser/*.js not found")
	}
	out := map[string]string{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		out[filepath.Base(f)] = string(src)
	}
	return out
}

func BenchmarkPolyfillCompileScout(b *testing.B) {
	srcs := polyfillSources(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt := js.New()
		for name, src := range srcs {
			s, err := js.Compile(name, src)
			if err != nil {
				b.Fatalf("%s: %v", name, err)
			}
			// a function expression: running it compiles to bytecode and
			// creates the closure
			if _, err := rt.RunCompiled(s); err != nil {
				b.Fatalf("%s: %v", name, err)
			}
		}
	}
}

// Per-page cost when the compiled scripts are cached process-wide (the
// browser's situation): each runtime runs the shared bytecode.
func BenchmarkPolyfillCachedScout(b *testing.B) {
	srcs := polyfillSources(b)
	var scripts []*js.Script
	for name, src := range srcs {
		s, err := js.Compile(name, src)
		if err != nil {
			b.Fatal(err)
		}
		scripts = append(scripts, s)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt := js.New()
		for _, s := range scripts {
			if _, err := rt.RunCompiled(s); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// TestWorkloadsRun checks that every workload runs.
func TestWorkloadsRun(t *testing.T) {
	for _, w := range workloads {
		p := newScout(t)
		if _, err := p.realm.RunScript("w.js", w.src); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		run, _ := p.realm.Global().Get("run")
		if _, err := run.Object().Call(js.Undefined, js.Int(50)); err != nil {
			t.Fatalf("%s run: %v", w.name, err)
		}
	}
}
