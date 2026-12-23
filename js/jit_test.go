package js

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	fuzzPrograms = flag.Int("programs", 30, "how many random programs TestCompiledLikeInterpreted runs")
	fuzzFirst    = flag.Int("first", 0, "the number of the first of them")
)

// TestCompiledLikeInterpreted runs random programs interpreted and compiled,
// from the first call on and later, with the collector at work.
func TestCompiledLikeInterpreted(t *testing.T) {
	calls, loops := jitCalls, jitLoops
	defer func() { jitCalls, jitLoops = calls, loops }()
	defer debug.SetGCPercent(debug.SetGCPercent(5))
	limit := time.Duration(0)
	run := func(src string, interpret bool) string {
		r := New()
		r.SetInterpret(interpret)
		stop := time.AfterFunc(limit, func() { r.Interrupt("it takes too long") })
		defer stop.Stop()
		v, err := r.RunScript("random.js", src)
		if err != nil {
			return "error: " + err.Error()
		}
		return r.toString(v).String()
	}
	for seed := *fuzzFirst; seed < *fuzzFirst+*fuzzPrograms; seed++ {
		src := randomProgram(uint64(seed))
		limit = 100 * time.Millisecond
		want := run(src, true)
		limit = 20 * time.Second
		if strings.HasPrefix(want, "error: it takes too long") {
			continue // (a string that kept doubling)
		}
		for _, n := range []uint32{1, 3, 10} {
			jitCalls, jitLoops = n, n-1
			if got := run(src, false); got != want {
				t.Fatalf("program %d, compiled after %d calls:\n%s\n%s\nwant\n%s", seed, n, src, got, want)
			}
		}
	}
}

// TestSharedCompiledCode runs a script in several runtimes at once, which
// share its code: some have compiled none of it themselves.
func TestSharedCompiledCode(t *testing.T) {
	script, err := Compile("shared.js", `function add(a, b) { return a + b; }
var o = { n: 0 }, s = '';
for (var i = 0; i < 5000; i++) { o.n = add(o.n, i); if (i % 1000 == 0) s = add(s, 'x'); }
s + o.n;`)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		r := New()
		v, err := r.RunCompiled(script)
		if err != nil {
			t.Error(err)
		} else if got := r.toString(v).String(); got != "xxxxx12497500" {
			t.Errorf("got %s", got)
		}
	}
	run()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(run)
	}
	wg.Wait()
}

// A programmer writes random programs that end.
type programmer struct {
	*rand.Rand
	b     strings.Builder
	depth int
	loops int // nested ones
	names int
	vars  []string // variables that can be assigned to
	funcs []string
	inFn  bool
}

func randomProgram(seed uint64) string {
	p := &programmer{Rand: rand.New(rand.NewPCG(seed, 1))}
	p.b.WriteString(`var log = [], budget = 1500;
function note(v) { if (log.length < 400) log.push(typeof v === 'object' && v ? JSON.stringify(v, function (k, x) { return typeof x === 'function' ? 'f' : x === undefined ? 'u' : typeof x === 'number' && !isFinite(x) ? String(x) : typeof x === 'bigint' ? x + 'n' : x; }) : Object.is(v, -0) ? '-0' : String(v).slice(0, 99)); }
function calm(v) { return typeof v === 'string' && v.length > 50 ? 's' : v; } // (they double)
function calmAll() { g0 = calm(g0); g1 = calm(g1); l0 = calm(l0); for (var i = 0; i < 9; i++) g2[i] = calm(g2[i]); for (var k in g3) g3[k] = calm(g3[k]); }
var list = [], dict = {}; for (var i = 0; i < 45; i++) dict['k' + i] = i;
function who(a, b) { 'use strict'; return typeof this + typeof a + typeof b + arguments.length; }
function loose(a) { return typeof this + (this === globalThis) + arguments.length; }
function Point(x, y) { this.x = x; this.y = y; }
Point.prototype.sum = function () { return this.x + this.y; };
Point.prototype.kind = 'point';
class Counter { constructor(n) { this.n = n; } next(d) { this.n += d; return this.n; } get twice() { return this.n * 2; } set twice(v) { this.n = v / 2; } }
class Loud extends Counter { constructor(n) { super(n); this.loud = true; } next(d) { return super.next(d) + 1; } }
var g0 = 1, g1 = 'g', g2 = [1, 2.5, 'x', null, , 7], g3 = { a: 1, b: { c: 'deep' }, length: 3 };
let l0 = 5; const l1 = -0;
var buf = new ArrayBuffer(40), i8 = new Int8Array(buf, 3, 9), u8 = new Uint8Array(buf), c8 = new Uint8ClampedArray(6), i16 = new Int16Array(buf, 2),
  u16 = new Uint16Array(buf), i32 = new Int32Array(buf, 4, 5), u32 = new Uint32Array(buf), f32 = new Float32Array(9), f64 = new Float64Array(5), f16 = new Float16Array(4);
var rab = new ArrayBuffer(8, { maxByteLength: 16 }), t8 = new Uint8Array(rab), gone = new Int32Array(4); gone.fill(7);
var all = [i8, u8, c8, i16, u16, i32, u32, f32, f64, f16, t8, gone, g2, 'abc'];
function get(a, i) { return a[i]; }
function put(a, i, v) { return a[i] = v; }
function detach() { gone.buffer.transfer(); return gone.length + ' ' + gone[0]; }
`)
	p.vars = []string{"g0", "g1", "l0"}
	for i := range 2 + p.IntN(4) {
		p.function(fmt.Sprintf("f%d", i))
	}
	for range 3 {
		fmt.Fprintf(&p.b, "for (let i = 0; i < %d; i++) { try { note(%s); } catch (e) { note('caught ' + e); } }\n", 5+p.IntN(30), p.call("i"))
	}
	p.b.WriteString("note([].slice.call(u8)); note([].slice.call(c8)); note([].slice.call(f32)); note([].slice.call(f64)); note(t8.length);\n")
	p.b.WriteString("note(g0); note(g1); note(g2); note(g3); note(l0);\nlog.join('\\n');\n")
	return p.b.String()
}

func (p *programmer) pick(s ...string) string { return s[p.IntN(len(s))] }

func (p *programmer) name() string {
	p.names++
	return fmt.Sprintf("v%d", p.names)
}

func (p *programmer) function(name string) {
	vars := p.vars
	a, b, c, o := p.name(), p.name(), p.name(), p.name()
	p.vars = append(append([]string(nil), vars...), a, b, c)
	star := ""
	if p.IntN(8) == 0 {
		star = "*"
	}
	p.inFn = star == ""
	fmt.Fprintf(&p.b, "function%s %s(%s, %s) {\n", star, name, a, b)
	if p.IntN(4) == 0 {
		p.b.WriteString("'use strict';\n")
	}
	p.b.WriteString("if (--budget < 0) return 0;\ncalmAll();\n")
	fmt.Fprintf(&p.b, "%s %s = %s, %s = new %s(%s, 3);\n", p.pick("var", "let"), c, p.expr(2), o, p.pick("Point", "Counter", "Loud"), p.expr(1))
	p.block(3 + p.IntN(4))
	if star != "" {
		fmt.Fprintf(&p.b, "yield %s; %s;\n%s = %s + (yield %s);\nyield %s * 2;\n", a, p.assign(), c, c, p.expr(1), c)
	}
	fmt.Fprintf(&p.b, "note(%s);\nreturn %s;\n}\n", o, p.expr(3))
	p.inFn = false
	p.vars = vars
	if star == "" {
		p.funcs = append(p.funcs, name)
	} else {
		fmt.Fprintf(&p.b, "function s%s(a, b) { var s = ''; for (const v of %s(a, b)) s += v + ';'; return s; }\n", name, name)
		p.funcs = append(p.funcs, "s"+name)
	}
}

func (p *programmer) block(n int) {
	for range n {
		p.statement()
	}
}

func (p *programmer) assign() string {
	v := p.pick(p.vars...)
	switch p.IntN(10) {
	case 9:
		return p.typed() + "[" + p.pick(p.pick(p.vars...), p.expr(1), "3", "0") + "]" + p.pick(" = ", " = ", " += ", " |= ") + p.expr(2)
	case 0:
		return v + p.pick("++", "--")
	case 1:
		return p.pick("++", "--") + v
	case 2, 3:
		return v + p.pick(" += ", " -= ", " *= ", " /= ", " %= ", " |= ", " &= ", " ^= ", " <<= ", " >>= ", " >>>= ") + p.expr(2)
	case 4:
		return fmt.Sprintf("g2[%s %% 9] = %s", p.pick(p.vars...), p.expr(2))
	case 5:
		return fmt.Sprintf("g3.%s = %s", p.pick("a", "b", "zz", "n"), p.expr(2))
	case 6:
		return fmt.Sprintf("g2[%d]%s", p.IntN(6), p.pick("++", " += 1", " += "+p.expr(1)))
	}
	return v + " = " + p.expr(3)
}

func (p *programmer) statement() {
	if p.depth > 3 {
		p.b.WriteString(p.assign() + ";\n")
		return
	}
	p.depth++
	defer func() { p.depth-- }()
	switch p.IntN(12) {
	case 0, 1:
		fmt.Fprintf(&p.b, "if (%s) {\n", p.expr(2))
		p.block(1 + p.IntN(2))
		if p.IntN(2) == 0 {
			p.b.WriteString("} else {\n")
			p.block(1)
		}
		p.b.WriteString("}\n")
	case 2, 3:
		if p.loops > 1 {
			break
		}
		p.loops++
		i := p.name()
		switch p.IntN(4) {
		case 0:
			fmt.Fprintf(&p.b, "for (var %s = 0; %s < g2.length && --budget > 0; %s++) {\n", i, i, i)
		case 1:
			fmt.Fprintf(&p.b, "var %s = %d; while (%s-- > 0 && --budget > 0) {\n", i, p.IntN(20), i)
		default:
			fmt.Fprintf(&p.b, "for (%s %s = %d; %s < %d && --budget > 0; %s += %s) {\n", p.pick("let", "var"), i, p.IntN(3), i, 3+p.IntN(12), i, p.pick("1", "2", "0.5"))
		}
		vars := p.vars
		p.vars = append(append([]string(nil), vars...), i)
		p.vars = p.vars[:len(p.vars)-1] // (the counter is only read)
		p.block(1 + p.IntN(3))
		if p.IntN(3) == 0 {
			fmt.Fprintf(&p.b, "if (%s) %s;\n", p.expr(2), p.pick("break", "continue"))
		}
		fmt.Fprintf(&p.b, "%s = %s;\ncalmAll();\n", p.pick(vars...), p.binary(i, p.expr(1)))
		for _, v := range vars[3:] {
			fmt.Fprintf(&p.b, "%s = calm(%s);\n", v, v)
		}
		p.vars = vars
		p.b.WriteString("}\n")
		p.loops--
	case 4:
		p.b.WriteString("try {\n")
		p.block(1 + p.IntN(2))
		if p.IntN(2) == 0 {
			fmt.Fprintf(&p.b, "if (%s) throw %s;\n", p.expr(1), p.expr(1))
		}
		e := p.name()
		fmt.Fprintf(&p.b, "} catch (%s) {\nnote('' + %s);\n", e, e)
		p.block(1)
		if p.IntN(3) == 0 {
			p.b.WriteString("} finally {\n")
			p.block(1)
		}
		p.b.WriteString("}\n")
	case 5:
		v, w := p.name(), p.pick(p.vars...)
		fmt.Fprintf(&p.b, "let %s = %s; g2.forEach(function (x) { %s = %s; %s += 1; });\n", v, p.expr(1), v, p.binary(v, "x"), w)
		p.vars = append(p.vars, v)
		fmt.Fprintf(&p.b, "note(%s);\n", v)
		p.vars = p.vars[:len(p.vars)-1]
	case 6:
		fmt.Fprintf(&p.b, "switch (%s) { case %s: %s; case 1: %s; break; default: %s; }\n", p.expr(1), p.expr(0), p.assign(), p.assign(), p.assign())
	case 7:
		fmt.Fprintf(&p.b, "note(%s);\n", p.expr(3))
	case 8:
		if p.inFn && p.IntN(3) == 0 {
			fmt.Fprintf(&p.b, "if (%s) return %s;\n", p.expr(2), p.expr(2))
		}
	default:
		p.b.WriteString(p.assign() + ";\n")
	}
}

// typed is a typed array.
func (p *programmer) typed() string {
	return p.pick("i8", "u8", "c8", "i16", "u16", "i32", "u32", "f32", "f64", "f16", "t8", "gone")
}

func (p *programmer) binary(x, y string) string {
	return "(" + x + " " + p.pick("+", "-", "*", "/", "%", "&", "|", "^", "<<", ">>", ">>>", "<", ">", "<=", ">=", "==", "!=", "===", "!==", "&&", "||", "??", ",", "+", "-", "*", "<", "===") + " " + y + ")"
}

func (p *programmer) call(arg string) string {
	if len(p.funcs) == 0 {
		return arg
	}
	return fmt.Sprintf("calm(%s(%s, %s))", p.pick(p.funcs...), arg, p.expr(1))
}

func (p *programmer) expr(n int) string {
	if n <= 0 || p.IntN(5) == 0 {
		if p.IntN(2) == 0 {
			return p.pick(p.vars...)
		}
		return p.pick("0", "1", "-1", "2", "7", "0.5", "-0", "1e10", "4294967296", "2147483647", "NaN", "Infinity", "'s'", "'10'", "''", "true", "false", "null", "undefined", "l1", "g3", "g2", "10n")
	}
	switch p.IntN(28) {
	case 0:
		return p.pick("-", "+", "~", "!", "!!", "typeof ", "void ") + p.expr(n-1)
	case 1:
		return "(" + p.expr(n-1) + " ? " + p.expr(n-1) + " : " + p.expr(n-1) + ")"
	case 2:
		return "g2[" + p.expr(n-1) + "]"
	case 3:
		return p.pick("g3.a", "g3.b.c", "g3.length", "g2.length", "g3.zz", "'abc'.length", "g1.length", "(g3.b && g3.b.c)", "g3?.b?.c")
	case 4:
		return p.call(p.expr(n - 1))
	case 5:
		return "new Point(" + p.expr(n-1) + ", " + p.expr(n-1) + ")." + p.pick("x", "y", "sum()", "kind")
	case 6:
		return "new " + p.pick("Counter", "Loud") + "(" + p.expr(n-1) + ")." + p.pick("next(1)", "twice", "n")
	case 7:
		return "(typeof " + p.expr(n-1) + p.pick(" === ", " !== ", " == ") + p.pick("'number'", "'string'", "'object'", "'function'", "'undefined'", "'boolean'", "'bigint'") + ")"
	case 8:
		return "(" + p.assign() + ")"
	case 9:
		return p.pick("Math.floor", "Math.abs", "Math.max", "String", "Number", "Math.round", "Math.sqrt", "Math.trunc", "Math.ceil", "Math.sin", "isNaN", "Number.isFinite", "Number.isNaN") + "(" + p.expr(n-1) + ")"
	case 14:
		return p.pick("Math.max", "Math.min", "Math.pow", "Math.atan2") + "(" + p.expr(n-1) + ", " + p.expr(n-1) + ")"
	case 15:
		return p.pick("'abcdefghi'", "'\\u20acuro\\ud83d'", "String(g1)", "(g0 + 'xyz')") + ".charCodeAt(" + p.expr(n-1) + ")"
	case 16:
		return "list.push(calm(" + p.expr(n-1) + "))"
	case 17:
		return p.pick("who.call(", "loose.call(") + p.expr(n-1) + ", " + p.expr(n-1) + ")"
	case 18:
		return p.pick("who", "loose", "Math.max", "''.concat") + ".apply(" + p.expr(n-1) + ", [" + p.expr(n-1) + ", " + p.expr(n-1) + "])"
	case 19:
		return p.pick("dict.k7", "dict.k40", "dict.none", "dict.toString", "(delete dict.k7)", "(dict.k7 = 1)", "(dict.none = 2)", "(delete dict.none)", "(dict.k40 = "+p.pick(p.vars...)+")")
	case 20, 21:
		return p.typed() + "[" + p.pick(p.pick(p.vars...), p.expr(1), "1", "2") + p.pick("", "", " & 3", " | 0") + "]"
	case 22:
		if p.IntN(3) == 0 {
			return "put(all[(" + p.expr(1) + ") & 15] || u8, " + p.pick("3", p.expr(1)) + ", calm(" + p.expr(1) + "))"
		}
		return "get(all[(" + p.expr(1) + ") & 15] || u8, " + p.pick("0", "1", p.expr(1)) + ")"
	case 23:
		if p.IntN(9) == 0 {
			return p.pick("detach()", "rab.resize(12)", "rab.resize(3)")
		}
		return p.pick(p.typed(), "all[l0 & 15]?") + ".length"
	case 10:
		if p.IntN(4) == 0 { // (no values in it that are arrays: they would double)
			return "[typeof " + p.expr(n-1) + ", +(" + p.expr(n-1) + " < 1)]"
		}
		return "[" + p.expr(n-1) + ", " + p.expr(n-1) + "]" + p.pick(".length", "[0]", "[1]")
	case 11:
		return "({ a: " + p.expr(n-1) + ", b: 2 })" + p.pick(".a", ".b")
	case 12:
		return "(function () { return " + p.expr(n-1) + "; })()"
	case 13:
		return "(" + p.expr(n-1) + p.pick(" == null", " === null", " != undefined", " === undefined", " === 's'", " === true", " == 0", " === 1") + ")"
	}
	return p.binary(p.expr(n-1), p.expr(n-1))
}

// Loops end when they are interrupted, whatever they do.
func TestInterruptCompiled(t *testing.T) {
	calls, loops := jitCalls, jitLoops
	defer func() { jitCalls, jitLoops = calls, loops }()
	jitCalls, jitLoops = 1, 0
	for _, body := range []string{
		"", "Date.now()", "Math.sin(1)", "Math.floor(1.5)", "f(1)", "f.call(null, 1)", "f.apply(null, [1])", "new F()", "new Date(0)",
		"o.x = o.x + 1", "o.g", "o['x' + 1]", "'abc'.charCodeAt(1)", "a.push(1); a.length = 0", "[1, 2].map(f)", "f(...a)", "String(1)",
		"try { throw 1 } catch (e) {}", "for (const k of a) f(k)", "(() => { while (true) Date.now() })()", "[0].map(() => { for (;;) f(1) })",
	} {
		r := New()
		time.AfterFunc(20*time.Millisecond, func() { r.Interrupt("stop") })
		done := make(chan error, 1)
		go func() {
			_, err := r.RunScript("loop.js", `const a = [], o = { x: 1, get g() { return 1 } }; function f(x) { return x } function F() {} while (true) { `+body+` }`)
			done <- err
		}()
		select {
		case err := <-done:
			if _, ok := errors.AsType[*InterruptedError](err); !ok {
				t.Errorf("%q: %v", body, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("a loop of %q was not interrupted", body)
		}
	}
}

// TestStaysCompiled runs functions and checks that they were compiled, and
// that compiled code goes on after each instruction that Go performed.
func TestStaysCompiled(t *testing.T) {
	if !initJITStubs() {
		t.Skip("nothing is compiled here")
	}
	for _, src := range []string{
		`function f(i) { const a = 'x' + i % 2; if (a === 'x1') return 1; if (a !== 'x0') return 2; return a == 'x0' || a < 'x' ? 3 : 4 }`,
		`function f(i) { let n = 0; for (const s of ['ab', 'b' + i, 'c']) { while (!(s === 'b' + i) && n < 2) n++; n += s === 'c' && 1 } return n }`,
		`function f(i) { try { if (i % 2) throw i; return 1 } catch (e) { return e } finally { i++ } }`,
		`function f(i) { try { try { throw i } catch { i += 2 } finally { i++ } } finally { i++ } return i }`,
		`function f(i) { for (const x of [1, 2]) try { if (x + i & 1) continue; i += x } catch (e) { i = e } finally { if (i > 1e6) break } return i }`,
		`function f(i) { let [a, , b = 'z', ...c] = 'x' + i; switch (a + b) { case 'x1': return 1; case 'x2': return c.length } return typeof b === 'string' ? i : b }`,
	} {
		r := New()
		r.SetInterpret(false)
		v, err := r.RunScript("f.js", src+"; let was = 0; for (let i = 0; i < 100; i++) was += f(i); f")
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		fc := v.obj().internal.(*closure).code
		jc := fc.jit.Load()
		if jc == nil {
			t.Errorf("not compiled: %s", src)
			continue
		}
		for pc := 1; pc < len(fc.code); pc++ {
			// what follows an instruction that has strings here
			switch op := fc.code[pc-1].op; op {
			case OpStrictEq, OpStrictNe, OpEq, OpLt, OpAdd:
				// (these are never left: x === undefined, typeof x === 'string')
				if by := fc.code[pc-2].op; by == OpUndef || by == OpConst && fc.code[pc-3].op == OpTypeof {
					continue
				}
				if jc.entry[pc] < 0 {
					t.Errorf("no way back to %v at %d after %v: %s", fc.code[pc].op, pc, op, src)
				}
			}
		}
	}
}
