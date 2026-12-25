//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"runtime"
	"testing"
	"time"
)

// aheadPrograms use closures, their variables and loops over arrays. Each is
// the body of a function of n, which is called often.
var aheadPrograms = map[string]string{
	"own variables":          `const fs = []; for (let i = 0; i < 5; i++) { let k = i * n; fs.push(() => k++, () => k); } fs[0](); fs[0](); return fs.map((f) => f()).join();`,
	"variable of the loop":   `const fs = []; for (let i = 0; i < 5; i++) { fs.push(() => i); if (i === n) i++; } return fs.map((f) => f()).join();`,
	"changed after":          `const fs = []; for (let i = 0; i < 6; i += 2) { fs.push(() => i); i--; } return fs.map((f) => f()).join();`,
	"several together":       `let a = n, b = 'x', c, d = [n], e = 5; const f = () => [a, b, c, d[0], e].join(); const g = () => { a++; b += a; c = b; e--; }; g(); const s = f(); g(); return s + f();`,
	"not initialized":        `const f = () => late; let s = ''; try { s += f(); } catch (e) { s += e.name; } let late = n; return s + f();`,
	"not initialized, loop":  `let s = ''; for (let i = 0; i < 3; i++) { const f = () => late; try { s += f(); } catch (e) { s += e.message; } let late = i + n; s += f(); } return s;`,
	"from outside":           `let a = 1; const f = () => { let b = a++; return () => { a += b; return () => a * 100 + b; }; }; const g = f(), h = f(); g()(); return g()() + h()();`,
	"many captured":          `const a = n, b = 2, c = 3, d = 4, e = 5, f = 6, g = 7, h = 8, i = 9, j = 10; const k = () => a + b * c - d + e * f - g + h * i - j; return k();`,
	"properties of its own":  `const mk = (x) => { const f = function (y) { return x + y; }; f.at = x; return f; }; const f = mk(1), g = mk(2); g.at++; g.length2 = 1; f.prototype.z = 1; return [f.at, g.at, f(1), g(1), f.length, g.name, typeof f.prototype, f.prototype === g.prototype, g.prototype.z, 'length2' in f].join();`,
	"constructors":           `const mk = (x) => function A(y) { this.v = x + y; }; const A = mk(1), B = mk(2); return [new A(n).v, new B(n).v, new A(1) instanceof B, new A(1) instanceof A, A.prototype.constructor === A].join();`,
	"of every size":          `const a = [], o = []; let k = n; a.push([], [k], [k, 1], [k, 1, 2], [k, 1, 2, 3], [k, 1, 2, 3, 4], [k, 1, 2, 3, 4, 5], [k, 1, 2, 3, 4, 5, 6], [k, 1, 2, 3, 4, 5, 6, 7], [k, 1, 2, 3, 4, 5, 6, 7, 8], [k, 1, 2, 3, 4, 5, 6, 7, 8, 9], [k, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10], [k, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11], [k, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]); o.push({ a: k, b: 1, c: 2, d: 3, e: 4, f: 5, g: 6, h: 7, i: 8 }, { a: k, b: 1, c: 2, d: 3, e: 4, f: 5, g: 6, h: 7, i: 8, j: 9, k: 10, l: 11 }, { a: k, b: 1, c: 2, d: 3, e: 4, f: 5, g: 6, h: 7, i: 8, j: 9, k: 10, l: 11, m: 12 }); const rest = (...r) => r; for (let i = 7; i < 14; i++) { a.push(new Array(i), rest(...a[i])); a[13].push(i); } for (const x of o) x.z = k; return JSON.stringify([a, o]);`,
	"names":                  `const o = { a: () => 1, b() { return super.toString; }, ['c' + n]: () => 2 }; const d = () => 3; return Object.keys(o).map((k) => o[k].name).join() + d.name;`,
	"generators and async":   `const mk = (x) => function* () { yield x; yield x + n; }; const g = mk(1), h = mk(2); const a = async () => n; return [...g(), ...h()].join() + (g.prototype === h.prototype) + (Object.getPrototypeOf(a) === Object.getPrototypeOf(async () => 1));`,
	"arrows with this":       `class A { constructor() { this.v = n; } f() { return [1, 2].map((x) => x + this.v).join(); } g(...a) { return (() => a.length + arguments.length)(); } } return new A().f() + new A().g(1, 2);`,
	"eval":                   `let v = n; const f = () => eval('v++'); f(); f(); return v;`,
	"sum":                    `let s = 0; for (const x of [1, 2.5, n]) s += x; for (const x of []) s = 'none'; return s;`,
	"nested, the same array": `const a = [1, 2, 3]; let s = 0; for (const x of a) for (const y of a) { s += x * y; if (y === n) break; } return s;`,
	"it grows":               `const a = [1]; let s = ''; for (const x of a) { s += x; if (a.length < 6) a.push(a.length + n); } return s;`,
	"it shrinks":             `const a = [1, 2, 3, 4, 5, 6]; let s = ''; for (const x of a) { s += x; a.pop(); if (x === 2) a.length = 2; } return s;`,
	"holes":                  `let s = ''; for (const x of [1, , 3, , n]) s += x; Array.prototype[1] = 'p'; try { for (const x of [1, , 3]) s += x; } finally { delete Array.prototype[1]; } return s;`,
	"it gets a getter":       `const a = [1, 2, 3]; let s = ''; for (const x of a) { s += x; if (x === 1) Object.defineProperty(a, 2, { get() { return 'got'; } }); } return s;`,
	"it gets sparse":         `const a = [1, 2, 3]; let s = 0; for (const x of a) { if (x === 1) a[100000] = 7; s += x || 0; if (x === undefined) break; } return s;`,
	"left early":             `const a = [1, 2, 3, 4]; let s = 0; const f = (k) => { for (const x of a) { if (x === k) return x; s += x; } }; f(n); f(2); for (const x of a) { s += x; for (const y of a) if (y > x) break; else s += y; } return s;`,
	"thrown out of":          `let s = ''; for (const x of [1, 2, 3]) { try { for (const y of [4, 5]) { if (y === 5) throw y + x; s += y; } } catch (e) { s += e; } } return s;`,
	"other iterables":        `let s = ''; const it = { *[Symbol.iterator]() { try { yield 1; yield 2; } finally { s += 'closed'; } } }; for (const c of ['ab', new Set([1, n]), new Map([[1, 2]]), it, new Uint8Array(2)]) for (const x of c) { s += x; if (x === 1 && n & 1) break; } return s;`,
	"its own iterator":       `const a = [1, 2, 3], b = [4, 5]; if (n & 1) a[Symbol.iterator] = function* () { yield* [7, 8]; }; let s = ''; for (const c of [a, b, a]) for (const x of c) s += x; return s;`,
	"iterator changed":       `const p = Object.getPrototypeOf([][Symbol.iterator]()), was = p.next; let s = ''; for (const x of [1, 2, 3]) { s += x; if (x === 1 && n === 3) p.next = function () { const r = was.call(this); if (!r.done) r.value += 'p'; return r; }; } for (const x of [1, 2]) s += x; p.next = was; return s;`,
	"pairs":                  `let s = 0; const m = new Map([[1, 2], [3, n]]); for (const [k, v] of [...m]) s += k * v; for (const [k, v] of m) s -= k + v; for (const { a, b = 1 } of [{ a: 1 }, { a: 2, b: 3 }]) s += a * b; return s;`,
	"captured element":       `const fs = []; for (const x of [1, 2, n]) fs.push(() => x); for (const f of fs) fs.length < 9 && fs.push(() => f() + 1); return fs.map((f) => f()).join();`,
	"continue and labels":    `let s = 0; a: for (const x of [1, 2, 3, 4]) { for (const y of [1, 2, 3]) { if (y === n % 4) continue a; if (x * y === 6) break a; s += x * y; } s += 100; } return s;`,
}

func aheadSource(body string) string {
	return `const f = function (n) { ` + body + ` };
const log = []; for (let i = 0; i < 120; i++) { let v; try { v = f(i % 5); } catch (e) { v = e.name + e.message; } if (log[log.length - 5] !== i % 5 + ' ' + v) log.push(i % 5 + ' ' + v); } log.join('\n');`
}

func TestJITAhead(t *testing.T) {
	compileAtOnce(t)
	for name, body := range aheadPrograms {
		likeInterpreted(t, name, aheadSource(body))
	}
}

// TestJITAheadCollected has the collector run all the time.
func TestJITAheadCollected(t *testing.T) {
	compileAtOnce(t)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	for range 3 {
		for name, body := range aheadPrograms {
			likeInterpreted(t, name, aheadSource(body))
		}
	}
	likeInterpreted(t, "many", `let last = null; const keep = []; for (let i = 0; i < 30000; i++) { let a = i, b = { i }, c = 'c' + i % 10; const before = last; last = () => (before && i % 50 ? 0 : 1) + a + b.i + c.length; if (i % 100 === 0) keep.push(last); for (const x of [a, b]) b = x === b ? x : b; }
keep.map((f) => f()).join('\n');`)
}

// TestJITAheadStays checks that Go has little to do with these any more.
func TestJITAheadStays(t *testing.T) {
	if jitOff {
		t.Skip("nothing is compiled here")
	}
	compileAtOnce(t)
	defer func(was bool) { optOff = was }(optOff)
	optOff = true // (which has Go make them for a while)
	defer func(was int32) { optFuel = was }(optFuel)
	optFuel = jitFuel
	r := New()
	r.SetInterpret(false)
	v, err := r.Realm().RunScript("ahead.js", `(function (n) { const a = [1, 2, 3]; let s; for (let i = 0; i < n; i++) { let k = i, j = 0; s = () => k++ + j++; for (const x of a) k += x; } return s(); })`)
	if err != nil {
		t.Fatal(err)
	}
	inst := v.obj().closure().inst
	// (while the collector marks, compiled code leaves for Go to make them)
	for i := range 500 {
		if got, err := r.Call(v, Undefined, Number(200)); err != nil || got.Float() != 205 {
			t.Fatal(got, err)
		}
		if m := inst.children[0].made; i >= 4 && m != nil && len(m.list) == aheadMax && len(r.jit.cells[1].list) == aheadMax {
			break
		}
	}
	if m := inst.children[0].made; m == nil || len(m.list) != aheadMax {
		t.Errorf("closures were not made ahead: %+v", m)
	}
	if m := r.jit.cells[1]; len(m.list) != aheadMax {
		t.Errorf("variables were not made ahead: %+v", r.jit.cells)
	}
}

// TestMaker has another goroutine make the objects of programs that use up
// many.
func TestMaker(t *testing.T) {
	if jitOff || !useMaker {
		t.Skip("nothing is ordered here")
	}
	for name, tc := range map[string]struct{ src, want string }{
		"instances":   {`class P { constructor(a) { this.a = a; this.b = { a }; } } let last = null, s = 0; for (let i = 0; i < N; i++) { const p = new P(i); if (p.b.a !== i || Object.keys(p).join() !== 'a,b') throw i; if (i % 5000 === 0) last = [p, last]; s += p.a; } while (last) { s -= last[0].a; last = last[1]; } s`, "19996000000"},
		"closures":    {`let s = 0; const kept = []; for (let i = 0; i < N; i++) { let k = i; const f = () => k++; f(); if (i % 5000 === 0) kept.push(f); s += k - i; } s + ':' + kept.map((f) => f()).join() + kept.every((f, i) => i === 0 || f !== kept[i - 1] && f.prototype === undefined && f.length === 0)`, ""},
		"arrays":      {`let s = 0, last = []; for (let i = 0; i < N; i++) { const a = [i, 1], b = [i, i, i]; b.push(a); s += b.length + a[1]; if (i % 5000 === 0) last = [...last, b]; } s + ':' + last.map((b) => b[0] + b[3][0] + b.length).join()`, ""},
		"other proto": {`function P() { this.a = 1; } const protos = [P.prototype, { n: 1 }, { n: 2 }]; let s = 0; for (let i = 0; i < N; i++) { if (i % 20000 === 0) P.prototype = protos[i / 20000 % 3]; const p = new P(); if (Object.getPrototypeOf(p) !== P.prototype) throw i; s += p.n || 0; } s`, "180000"},
		"matches":     {`let s = 0, last = []; for (let i = 0; i < N; i++) { const m = /(\d)(\d)?/.exec('a' + i), n = ('b' + i).match(/\d+/), o = /b(x)?/.exec('ab'); s += m.length + n.length + o.index + (o[1] === undefined ? 1 : 0); if (i % 5000 === 0) last.push(m, n, o); } s + ':' + last.map((m) => m.join('-') + m.index + m.input + m.groups + Object.keys(m)).join()`, ""},
		"generators":  {`function* g(a, b = a + 1) { const x = yield a; yield* [x, b]; return [a, b]; } let s = 0, last = []; for (let i = 0; i < N / 4; i++) { const it = g(i), r = it.next(); s += r.value + it.next(1).value; for (const v of g(1)) s += v || 0; if (i % 5000 === 0) last.push(it, r); } s + ':' + last.map((x) => x.next ? [...x].join() + x.next().done : x.value + '' + x.done + Object.keys(x)).join()`, ""},
		"many kinds":  {`const cs = Array.from({ length: 20 }, (_, k) => Function('return class { constructor(x) { this["a" + ' + k + '] = x; this.k = ' + k + '; } }')()); let s = 0; for (let r = 0; r < 3; r++) for (const C of cs) for (let i = 0; i < N / 40; i++) { const o = new C(i); if (o.constructor !== C) throw i; s += o.k; } s`, "2850000"},
		"other rooms": {`class P { constructor(n) { for (let i = 0; i < n; i++) this['p' + i] = i; } } let s = 0; for (let i = 0; i < N / 4; i++) s += Object.keys(new P(i / 5000 % 12 | 0)).length; s`, "225000"},
	} {
		t.Run(name, func(t *testing.T) {
			src := "const N = 200000; " + tc.src
			run := func(on bool) (string, *Runtime) {
				defer func(was bool) { useMaker = was }(useMaker)
				useMaker = on
				r := New()
				r.SetInterpret(false)
				v, err := r.Realm().RunScript("maker.js", src)
				if err != nil {
					t.Fatal(err)
				}
				return v.String(), r
			}
			want, _ := run(false)
			if tc.want != "" && want != tc.want {
				t.Fatalf("got %s, want %s", want, tc.want)
			}
			got, r := run(true)
			if got != want {
				t.Errorf("with the maker %s, without %s", got, want)
			}
			for range 1000 {
				if ended(&r.maker) {
					if n := r.maker.n.Load(); n != 0 {
						t.Errorf("there are %d shelves", n)
					}
					return
				}
				time.Sleep(time.Millisecond)
			}
			t.Error("the maker does not end")
		})
	}
}

// TestMakerPromises is TestMaker for what jobs do.
func TestMakerPromises(t *testing.T) {
	const src = `var out = ''; (async () => {
  async function* g(n) { for (let i = 0; i < n; i++) yield i; return n; }
  const f = async (x) => { const y = await x; return y + 1; };
  let s = 0; const kept = [];
  for (let i = 0; i < 20000; i++) { const p = f(i); s += await p; if (i % 1000 === 0) kept.push(p); }
  for (let i = 0; i < 3000; i++) for await (const v of g(5)) s += v;
  out = s + ':' + (await Promise.all(kept)).join() + kept.every((p) => p instanceof Promise && Object.keys(p).length === 0);
})(); 0`
	run := func(on bool) string {
		defer func(was bool) { useMaker = was }(useMaker)
		useMaker = on
		r := New()
		if _, err := r.Realm().RunScript("promises.js", src); err != nil {
			t.Fatal(err)
		}
		r.RunJobs()
		v, err := r.Realm().RunScript("out.js", "out")
		if err != nil {
			t.Fatal(err)
		}
		return v.String()
	}
	want := run(false)
	if len(want) < 100 {
		t.Fatalf("got %q", want)
	}
	if got := run(true); got != want {
		t.Errorf("with the maker %s, without %s", got, want)
	}
}

func ended(m *maker) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.running
}
