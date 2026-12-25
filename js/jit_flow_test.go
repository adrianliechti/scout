//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// likeInterpreted runs src both ways and compares what it returns.
func likeInterpreted(t *testing.T, name, src string) {
	t.Helper()
	run := func(interpret bool) string {
		r := New()
		r.SetInterpret(interpret)
		v, err := r.Realm().RunScript("flow.js", src)
		if err != nil {
			return err.Error() // (such as for a string that gets too long)
		}
		return v.String()
	}
	want, got := run(true), run(false)
	if strings.HasPrefix(want, "SyntaxError") {
		t.Fatalf("%s: %v\n%s", name, want, src)
	}
	if got != want {
		g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range w {
			if i >= len(g) || g[i] != w[i] {
				t.Fatalf("%s:\n%s\ncompiled    %.300s\ninterpreted %.300s", name, src, strings.Join(g[min(i, len(g)):min(i+1, len(g))], ""), w[i])
			}
		}
	}
}

// TestJITFlow has variables that change where code paths meet.
func TestJITFlow(t *testing.T) {
	compileAtOnce(t)
	for name, body := range map[string]string{
		"becomes a string":         `let s = 0; for (let i = 0; i < 9; i++) { if (i === n) s = 'x'; s += i; } return s;`,
		"becomes one at the end":   `let s = 0, k = 0; do { k = s * 2; s = k > 20 ? 'done' : k + 1; } while (typeof s !== 'string'); return s + k;`,
		"limit is no number":       `let c = 0; for (let i = 0; i < (n & 1 ? n : String(n)); i++) c += i; const m = n & 1 ? n : { valueOf() { return n; } }; for (let i = 0; i < m; i++) c += i; return c;`,
		"limit changes its type":   `let m = n, c = 0; for (let i = 0; i < m; i++) { c += i; if (i === 3) m = '5'; if (i > 20) break; } return c + typeof m;`,
		"never initialized":        `let c = 0; for (let i = 0; i < 5; i++) { if (i === n % 7) { try { c += late; } catch (e) { c += 100; } } let late = i; c += late; } return c;`,
		"undefined at first":       `let last; let c = 0; for (let i = 0; i < 5; i++) { c += last === undefined ? 1 : last; last = i * n; } return c;`,
		"swapped":                  `let a = 1, b = 2, c = 3; for (let i = 0; i < n; i++) { const t = a; a = b; b = c; c = t; } return a * 100 + b * 10 + c;`,
		"swapped, two":             `let a = 1.5, b = 2; for (let i = 0; i < n; i++) { const t = a; a = b; b = t; if (i & 1) a += 1; } return a * 100 + b;`,
		"equal for a while":        `let b = 5.5, c = 0, k = 0, s = ''; do { k++; for (let j = 0; j < n % 3; j++) if (b * c < 9) { c = b; break; } s += b + ',' + c + ' '; c += k; } while (k < 4); return s;`,
		"nested":                   `let c = 0; for (let i = 0; i < n; i++) { let d = i / 2; for (let j = i; j > 0; j--) { d += j; if (d > 30) continue; c += d; } c -= d; } return c;`,
		"left from within":         `let c = 0; outer: for (let i = 0; i < 20; i++) { for (let j = 0; j < 20; j++) { if (j === n) continue outer; if (i * j > 60) break outer; c += i * 0.5; } } return c;`,
		"many variables":           `let a = 1, b = 2, c = 3, d = 4, e = 5, f = 6, g = 7, h = 8, k = 9, l = 10, m = 11, o = 12, p = 13, q = 14; for (let i = 0; i < n; i++) { a += b; b += c; c += d; d += e; e += f; f += g; g += h; h += k; k += l; l += m; m += o; o += p; p += q; q += a % 7; } return [a, b, c, d, e, f, g, h, k, l, m, o, p, q].join();`,
		"negative zero":            `let z = 0, s = ''; for (let i = 0; i < 4; i++) { z = i === n % 4 ? -0 : z * 1; s += 1 / z + ','; } return s;`,
		"NaN":                      `let z = 0, c = 0; for (let i = 0; i < 6; i++) { if (i === n % 6) z = NaN; if (z !== z) c++; z = z + 1; } return c + String(z);`,
		"a call between":           `let c = 0; for (let i = 0; i < n; i++) { const was = c; change(i); c = was + i * 0.5; } return c + String(G);`,
		"thrown and caught":        `let c = 0, k = 0; for (let i = 0; i < 8; i++) { try { k = i * 2; if (i % 3 === n % 3) throw i; k = 'none'; } catch (e) { c += e + k; } finally { c += 0.25; } } return c + String(k);`,
		"captured":                 `let c = 0; const fs = []; for (let i = 0; i < 4; i++) { let k = i * n; fs.push(() => k++); c += k; } return c + fs.map((f) => f() + f()).join();`,
		"both ways of if":          `let v; if (n & 1) v = n * 2; else v = n + 0.5; let w = v + 1; if (n & 2) w = v; else if (n & 4) w = String(v); return w + v;`,
		"kept by && and ||":        `let c = 0; for (let i = 0; i < 6; i++) { const v = i < n && i * 2 || n; c += v; const u = (i > 2 || n) + 1; c += u; } return c;`,
		"switch":                   `let c = 0; for (let i = 0; i < 12; i++) { switch (i % 5) { case 0: c += 1; case 1: c *= 2; break; case 2: c = c - n; break; case 3: continue; default: c += 0.5; } c++; } return c;`,
		"parameter changed":        `for (let i = 0; i < 5; i++) { n = i & 1 ? n + 1 : n * 2; if (n > 50) n = String(n); } return n;`,
		"for in":                   `let c = 0, k; for (k in { 1: 1, 2: 2, x: 3 }) { c += k * 1 || n; } return c + k;`,
		"generator":                `return [...(function* () { let c = 0.5; for (let i = 0; i < n; i++) { c += yield c; c = i * 2 + c || 0; } })()].join();`,
		"while with an assignment": `let k = n, c = 0, h; while ((h = k--) > 0) c += h; return c + String(h);`,
	} {
		likeInterpreted(t, name, `var G = 0; const change = (x) => { G = [x]; return G; };
const f = function (n) { `+body+` };
const log = []; for (let i = 0; i < 60; i++) { let v; try { v = f(i < 40 ? i % 9 : i === 40 ? '6' : i % 11); } catch (e) { v = e.name + e.message; } log.push(i + ' ' + v); } log.join('\n');`)
	}
}

// TestJITFlowRandom compares random programs with loops and branches with
// the interpreter.
func TestJITFlowRandom(t *testing.T) {
	compileAtOnce(t)
	for seed := *fuzzFirst; seed < *fuzzFirst+10**fuzzPrograms; seed++ {
		likeInterpreted(t, fmt.Sprint("program ", seed), loopProgram(rand.New(rand.NewPCG(uint64(seed), 3))))
	}
}

// loopProgram returns a program whose function has loops and branches that
// change a few variables, mostly numbers.
func loopProgram(p *rand.Rand) string {
	pick := func(s ...string) string { return s[p.IntN(len(s))] }
	vars := []string{"a", "b", "c", "d", "n", "u"}
	odd := p.IntN(3) == 0
	var expr func(n int) string
	expr = func(n int) string {
		if n <= 0 || p.IntN(5) == 0 {
			if odd && p.IntN(12) == 0 {
				return pick("'s'", "undefined", "null", "true", "G", "'4'", "O")
			}
			if p.IntN(4) > 0 {
				return pick(vars...)
			}
			return pick("0", "1", "2", "-1", "0.5", "-0", "7", "O.x")
		}
		l, r := expr(n-1), expr(n-1-p.IntN(2))
		switch p.IntN(14) {
		case 0:
			return "(" + l + " ? " + r + " : " + expr(n-1) + ")"
		case 1:
			return "(" + l + pick(" && ", " || ", " ?? ") + r + ")"
		case 2:
			return "(" + l + pick(" < ", " > ", " <= ", " === ", " !== ") + r + ")"
		case 3:
			return "(" + l + pick(" & ", " | ", " >> ", " << ", " >>> ", " ^ ") + r + ")"
		case 4:
			return pick("half", "keep", "Math.floor", "Math.abs") + "(" + l + ")"
		case 5:
			return "(" + pick(vars...) + pick("++", "--") + ")"
		}
		return "(" + l + pick(" + ", " - ", " * ", " / ", " % ") + r + ")"
	}
	loops, inner := 0, 0
	var stmt func(n int) string
	block := func(n int) string {
		var b strings.Builder
		b.WriteString("{ ")
		for range 1 + p.IntN(3) {
			b.WriteString(stmt(n))
		}
		b.WriteString("}")
		return b.String()
	}
	stmt = func(n int) string {
		kind := p.IntN(13)
		if n <= 0 && kind > 3 {
			kind = p.IntN(4)
		}
		switch kind {
		case 0, 1, 2:
			return pick(vars...) + pick(" = ", " = ", " += ", " -= ", " *= ") + expr(2) + "; "
		case 3:
			if inner > 0 && p.IntN(2) == 0 {
				return "if (" + expr(1) + ") " + pick("break; ", "continue; ")
			}
			if p.IntN(5) == 0 {
				return "if (" + expr(1) + ") return " + expr(1) + "; "
			}
			return pick(vars...) + pick("++; ", "--; ")
		case 4, 5:
			return "if (" + expr(2) + ") " + block(n-1) + " "
		case 6:
			return "if (" + expr(2) + ") " + block(n-1) + " else " + block(n-1) + " "
		case 7:
			return "try { " + stmt(n-1) + "if (" + expr(1) + ") throw " + expr(1) + "; " + stmt(n-1) + "} catch (e) { " + pick(vars...) + " = e; } " + pick("", "finally { "+stmt(0)+"} ")
		case 8:
			return "{ const t = a; a = b; b = c; c = t; } "
		}
		if loops > 5 {
			return stmt(0)
		}
		loops++
		i := fmt.Sprint("i", loops)
		inner++
		vars = append(vars, i)
		body := block(n - 1)
		vars = vars[:len(vars)-1]
		inner--
		if p.IntN(2) == 0 {
			body = "{ if (++fuel > 400) return 'fuel'; " + body[2:]
		}
		// (a counter of its own ends each loop, whatever happens to i)
		end := fmt.Sprintf("k%d < %d", loops, 1+p.IntN(9))
		k := fmt.Sprintf("let k%d = 0; ", loops)
		up := fmt.Sprintf("k%d++", loops)
		switch p.IntN(4) {
		case 0:
			return fmt.Sprintf("%sfor (let %s = %s; %s && (%s || true); %s, %s++) %s ", k, i, expr(1), end, expr(1), up, i, body)
		case 1:
			return fmt.Sprintf("%slet %s = %s; do { %s; %s } while (%s && %s); ", k, i, expr(1), up, body, end, expr(1))
		case 2:
			return fmt.Sprintf("%slet %s = 0; while (%s && %s < %s) { %s; %s++; %s } ", k, i, end, i, pick("n", "a", "9", "O.x"), up, i, body)
		}
		return fmt.Sprintf("%slet %s = 0.5; for (; %s; %s) %s ", k, i, end, up, body)
	}
	var b strings.Builder
	b.WriteString("var G = 1, fuel = 0; const O = { x: 3 }; const half = (x) => x / 2; const keep = (x) => { G = x; return x; };\n")
	b.WriteString("const show = (v) => Object.is(v, -0) ? '-0' : typeof v + String(v);\n")
	fmt.Fprintf(&b, "function f(n, u) { let a = 1, b = n * 0.5, c = %s, d = %s; ", pick("0", "n", "2.5"), pick("u", "-0", "3", "1"))
	for range 2 + p.IntN(3) {
		b.WriteString(stmt(3))
	}
	b.WriteString("return [a, b, c, d, n, u].map(show).join(); }\n")
	b.WriteString(`const log = []; for (let i = 0; i < 40; i++) { let v; fuel = 0; try { v = f(i < 25 ? i % 6 : i % 7 === 0 ? '3' : i / 4, i < 30 ? i & 1 : i & 2 ? undefined : 'u'); } catch (e) { v = e.name + e.message; } log.push(i + ' ' + v + ' ' + show(G)); } log.join('\n');`)
	return b.String()
}

// TestNegativeZeroElements reads -0 with code that was compiled for arrays of
// integers.
func TestNegativeZeroElements(t *testing.T) {
	const src = `
const ints = [Int8Array, Uint8Array, Uint8ClampedArray, Int16Array, Uint16Array, Int32Array, Uint32Array], out = [];
const values = [-0, 0, 1, NaN, 1.5, -1, 4294967295];
const make = [
	(n) => 'const x = []; for (let i = 0; i < n; i++) x[i] = a[i]; return x; // ' + n,
	(n) => 'for (let i = 0; i < n; i++) b[i] = a[i]; return b; // ' + n,
	(n) => 'const x = []; for (let i = 0; i < n; i++) x.push(1 / a[i]); return x; // ' + n,
	(n) => 'const x = []; for (let i = 0; i < n; i++) x.push([a[i], i]); return x; // ' + n,
];
const show = (v) => Object.is(v, -0) ? '-0' : typeof v === 'object' ? Array.from(v, show).join() : String(v);
for (const first of ints) for (const second of [Float32Array, Float64Array, Array]) for (const [k, body] of make.entries()) {
	const f = new Function('a', 'b', 'n', body(first.name + second.name + k));
	const a = new first(7), b = second.from(values), got = new Set();
	for (let i = 0; i < 60; i++) {
		if (i < 30 || i % 2) f(a, new first(7), 7); else got.add(show(f(b, new second(7), 7)));
	}
	out.push(first.name + ' ' + second.name + ' ' + k + ' ' + [...got].join(' and '));
}
out.join('\n')`
	run := func(interpret bool) string {
		rt := New()
		rt.SetInterpret(interpret)
		v, err := rt.RunScript("zero.js", src)
		if err != nil {
			t.Fatal(err)
		}
		return v.String()
	}
	want, got := run(true), run(false)
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if !strings.Contains(want, "Int8Array Float64Array 0 -0,0,1,NaN,1.5,-1,4294967295\n") {
		t.Errorf("got\n%s", want)
	}
}

// The code behind a function can see different local registers at
// different instructions, even when some of the blocks add more code.
func TestJITLaterLocals(t *testing.T) {
	c := &jitCompiler{a: new(masm.Asm)}
	c.fc = &funcCode{codeBody: codeBody{code: make([]instr, 3)}}
	c.locals = []local{{freg: 1, num: true}}
	save := func(pc int, reg int8) {
		c.pc = pc
		c.locals[0].freg = reg
		c.outOfLine(func() {
			if c.pc != pc || c.locals[0].freg != reg {
				t.Errorf("pc %d, register %d, want %d and %d", c.pc, c.locals[0].freg, pc, reg)
			}
			c.locals[0].freg = noReg
			c.outOfLine(func() {
				if c.pc != pc || c.locals[0].freg != noReg {
					t.Error("nested block lost its registers")
				}
			})
		})
	}
	save(1, 1)
	save(2, 1)
	save(3, 2)
	c.emitLater()
	if c.locals[0].freg != 2 || c.pc != 3 {
		t.Error("block changed the function's registers")
	}
}

// A call with many arguments, some still in registers and some spilled,
// exercises both sides of the short stack copies on exits and resumption.
func TestJITArgumentStack(t *testing.T) {
	compileAtOnce(t)
	jitCalls = 1
	for _, count := range []int{4, 29, 32, 48, 80, 128} {
		var args strings.Builder
		for i := range count {
			fmt.Fprintf(&args, "q + g(x.a, %d),", i)
		}
		likeInterpreted(t, "arguments", fmt.Sprintf(`
			function g(x,y){ return x+y }
			function f(x,g){ let q=x.b*2; return g(%s x.b) + " " + Array.of(%s x.b).join(",") }
			const log=[];
			for(let i=0;i<80;i++){
				const x={a:i, b:i%%7}
				if(i%%13===0) Object.defineProperty(x,'a',{get:()=>String(i)})
				log.push(f(x, i%%11===0 ? (a,b)=>a-b : g))
			}
			log.join("\n")
		`, args.String(), args.String()))
	}
}

// Store through a nested call with earlier arguments in registers. Changing
// the target and the property must preserve all arguments on a failed guard.
func TestJITInlineSpills(t *testing.T) {
	compileAtOnce(t)
	jitCalls = 2
	var args strings.Builder
	for i := range 60 {
		fmt.Fprintf(&args, "x.a, middle(x, %d, write),", i)
	}
	likeInterpreted(t, "inline spills", fmt.Sprintf(`
		function set(x,i){ x.a=i; return x.b }
		function alternate(x,i){ x.a=-i; return x.a }
		function middle(x,i,f){ return f(x,i) }
		function list(x,write){ return Array.of(%s x.a).join() }
		const rows=[]
		for(let j=0;j<36;j++){
			const x={a:j,b:j+1}
			if(j%%9===8) Object.defineProperty(x,'b',{get:()=>String(x.a)})
			rows.push(list(x,j%%6===5 ? alternate : set))
		}
		rows.join("\n")
	`, args.String()))
}

func TestJITSavedOperands(t *testing.T) {
	c := &jitCompiler{a: new(masm.Asm)}
	for pass := range 3 {
		for n := range 2*operandsPerBuffer + 1 {
			st := c.reserveOperands(n)
			if len(st) != n || cap(st) != n {
				t.Fatalf("reserve %d got len %d cap %d", n, len(st), cap(st))
			}
			for i, e := range st {
				if e != (entry{}) {
					t.Fatal("previous block left a value")
				}
				st[i] = entry{how: isConst, val: Int(int64(pass + i + n))}
			}
			saved := c.saveOperands(st)
			c.outOfLine(func() {
				if !slices.Equal(st, saved) {
					t.Errorf("snapshot of %d slots changed", n)
				}
				clear(st)
				c.outOfLine(func() {
					for i, e := range saved {
						if e.val != Int(int64(pass+i+n)) {
							t.Fatalf("slot %d of %d was reused early", i, n)
						}
					}
				})
			})
		}
		c.emitLater()
		if c.saved != nil {
			t.Fatal("finished compiler still holds a buffer")
		}
	}
}

// Write barriers can be scheduled both before and during emission of
// other slow paths. Neither needs a snapshot of the local registers.
func TestJITDeferredBarriers(t *testing.T) {
	if !initJITStubs() {
		t.SkipNow()
	}
	c := &jitCompiler{a: new(masm.Asm)}
	c.fc = &funcCode{codeBody: codeBody{code: make([]instr, 3)}}
	c.locals = []local{{freg: 1, num: true}}
	store := func(reg masm.R, off int32, value bool) {
		n := c.nlater
		c.storePointer(reg, off, value, barrierCheck)
		if c.nlater != n+1 || c.lateBlock(n).emit != nil || c.lateBlock(n).locals != nil {
			t.Fatal("store needs one deferred barrier without a closure or locals")
		}
	}
	store(jState, 0, true)
	c.outOfLine(func() {
		if c.locals[0].freg != 1 {
			t.Fatal("lost locals across a barrier")
		}
		store(jT1, 8, false)
	})
	c.inl = &inlined{}
	n := c.nlater
	c.storePointer(jState, 16, true, barrierCheck)
	if c.nlater != n {
		t.Fatal("store to an inline frame has a barrier")
	}
	c.emitLater()
	if _, err := c.a.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestJITDiscardLater(t *testing.T) {
	for _, keep := range []int{0, 1, blocksPerBatch - 1, blocksPerBatch, blocksPerBatch + 1, 3 * blocksPerBatch} {
		c := &jitCompiler{a: new(masm.Asm)}
		c.fc = &funcCode{codeBody: codeBody{code: make([]instr, 1)}}
		var count int
		for i := range 3 * blocksPerBatch {
			c.outOfLine(func() {
				if i != count || i >= keep {
					t.Fatalf("kept %d, unexpected block %d at %d", keep, i, count)
				}
				count++
			})
		}
		c.trimLater(keep)
		c.outOfLine(func() {
			if count != keep {
				t.Fatalf("ran %d blocks, want %d", count, keep)
			}
			count++
		})
		c.emitLater()
		if count != keep+1 || len(c.later) != 0 || c.nlater != 0 {
			t.Fatal("incomplete queue after emission")
		}
	}
}

func BenchmarkJITPointerStores(b *testing.B) {
	if !initJITStubs() {
		b.SkipNow()
	}
	a := new(masm.Asm)
	fc := &funcCode{codeBody: codeBody{code: make([]instr, 3)}}
	b.ReportAllocs()
	for b.Loop() {
		a.Reset()
		c := &jitCompiler{a: a, jitFunc: jitFunc{fc: fc}}
		for j := range 256 {
			c.storePointer(jState, int32(8*(j%20)), j%3 != 0, barrierCheck)
		}
		c.emitLater()
		if _, err := a.Finish(); err != nil {
			b.Fatal(err)
		}
	}
}

// Abandoning an inline attempt discards both the assembler's branches
// and the corresponding deferred stores. Try boundaries on either side
// of a batch and a mixture of callbacks, slot and pointer barriers.
func TestJITDiscardSlotBarriers(t *testing.T) {
	if !initJITStubs() {
		t.SkipNow()
	}
	fc := &funcCode{codeBody: codeBody{code: make([]instr, 3)}}
	emit := func(keep int, rollback bool) []byte {
		c := &jitCompiler{a: new(masm.Asm), jitFunc: jitFunc{fc: fc}}
		store := func(n int) {
			st := []entry{{how: isConst, val: Int(int64(n))}, {how: inStack}, {how: inLocal, idx: 0}}
			c.flushSlots(n%9, st, false)
			clear(st)
		}
		for i := range keep {
			if i%5 == 0 {
				c.storePointer(jBase, 0, false, barrierCheck)
			} else {
				store(i)
			}
		}
		if rollback {
			mark := c.a.Mark()
			c.outOfLine(func() { t.Fatal("discarded callback ran") })
			for i := range 2 * blocksPerBatch {
				store(i + 1000)
			}
			c.a.BackTo(mark)
			c.trimLater(keep)
			for i, b := range c.later {
				n := 0
				for j := range min(blocksPerBatch, keep-i*blocksPerBatch) {
					if (i*blocksPerBatch+j)%5 != 0 {
						n++
					}
				}
				if len(b.slots) != n {
					t.Fatalf("kept %d blocks, batch %d has %d stores, want %d", keep, i, len(b.slots), n)
				}
				for _, st := range b.slots[n:cap(b.slots)] {
					if st.stack != nil {
						t.Fatal("retained discarded operands")
					}
				}
			}
		}
		store(81)
		c.outOfLine(func() { store(73) })
		c.emitLater()
		code, err := c.a.Finish()
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	for _, keep := range []int{0, 1, 2, blocksPerBatch - 1, blocksPerBatch, blocksPerBatch + 2, 2*blocksPerBatch + 1} {
		if !slices.Equal(emit(keep, false), emit(keep, true)) {
			t.Fatalf("rollback changed generated code after %d blocks", keep)
		}
	}
}
