package js

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLikeV8 compares scripts in testdata with their output from V8.
// The scripts cover property enumeration, array moves, mapped arguments,
// character classes, loops, conditions and updates. They also exercise
// numeric shortcuts, compiled builtins, reads of arguments.length and
// arguments[i], the scopes of parameters and evals, operands of kinds that
// compiled code sees rarely, array functions that call others, and loops
// over collections and array patterns.
// The math fixture compares Math and ** with Node 22 (V8 12.4) down to
// the last digit. Other V8 versions can differ.
func TestLikeV8(t *testing.T) {
	for _, name := range []string{"forin", "arraymove", "arguments", "classes", "statements", "numbers", "intrinsics", "argcount", "math",
		"argreads", "forinshapes", "paramfunctions", "paramscope", "evalvars", "fewerexits", "generators", "literals", "shapes", "loops", "regexps", "arraycallbacks",
		"iteration", "iterationcounts", "patterns", "collections", "collectioncallbacks", "accessors", "spreadcalls", "entries",
		"callapply", "smallbuiltins", "concat", "super", "lazy"} {
		src, err := os.ReadFile("testdata/" + name + ".js")
		if err != nil {
			t.Fatal(err)
		}
		txt, err := os.ReadFile("testdata/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		// The V8 fixtures include local Date strings recorded in UTC.
		r := New()
		r.SetTimeZone(time.UTC)
		got, want := strings.Split(runJSIn(t, r, string(src)), "\n"), strings.Split(strings.TrimSuffix(string(txt), "\n"), "\n")
		if len(got) != len(want) {
			t.Fatalf("%s: %d lines, want %d", name, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: %s\nV8: %s", name, got[i], want[i])
			}
		}
	}
}

// TestStringTooLong checks that results longer than a string can be throw a
// RangeError before they use up the memory.
func TestStringTooLong(t *testing.T) {
	defer func(n int) { maxStringLength = n }(maxStringLength)
	maxStringLength = 3000
	const long = "RangeError: Invalid string length"
	for _, c := range [][2]string{
		{`m.replace(/(.+)/g, '$1'.repeat(4))`, long},
		{`m.replace(/(?<x>.+)/, '$<x>'.repeat(4))`, long},
		{`m.replace(/a/g, 'bcde')`, long},
		{`m.replace(/a/g, () => 'bcde')`, long},
		{`m.replace(m, '$&'.repeat(4))`, long},
		{"(m + 'x' + m).replace('x', \"$`$'\")", long},
		{`m.replaceAll('a', 'bcde')`, long},
		{`JSON.stringify([m, [m, m]])`, long},
		{`m.replace(/(.+)/g, '$1'.repeat(3))`, "3000"},
		{`m.replace(/a/g, 'bcd')`, "3000"},
		{`m.replace(/a/g, () => 'bcd')`, "3000"},
		{`m.replaceAll('a', '$&$&$&')`, "3000"},
		{`(m + m + m).replace(/a/g, 'b')`, "3000"},
		{`(m + m + m).replaceAll('a', 'b')`, "3000"},
	} {
		if got := runJS(t, `var m = 'a'.repeat(1000); try { String((`+c[0]+`).length) } catch (e) { String(e) }`); got != c[1] {
			t.Errorf("%s: %s, want %s", c[0], got, c[1])
		}
	}
}

// TestForInShadow checks what V8 does otherwise: a proxy's prototype is
// enumerated, and an index that is not enumerable hides that of a prototype.
func TestForInShadow(t *testing.T) {
	const show = `const show = (o) => { const r = []; for (const k in o) r.push(k); return r.join() }, hide = (o, k) => Object.defineProperty(o, k, { value: 1, configurable: true }); `
	for _, c := range [][2]string{
		{`show(Object.create(new Proxy(Object.create({ z: 1, a: 1 }), {})))`, "z,a"},
		{`show(hide(Object.create({ 0: 1, a: 1 }), '0'))`, "a"},
		{`show(hide(Object.create(new Proxy({ q: 1, z: 1 }, {})), 'q'))`, "z"},
		{`const log = []; show(new Proxy({ a: 1, b: 2 }, { ownKeys(t) { log.push('keys'); return Reflect.ownKeys(t) }, getOwnPropertyDescriptor(t, k) { log.push(k); return Reflect.getOwnPropertyDescriptor(t, k) }, getPrototypeOf() { log.push('proto'); return null } })); log.join()`, "keys,a,b,proto"},
		{`const o = { a: 1, b: 1, c: 1 }, r = []; for (const k in o) { r.push(k); delete o.b; o.d = 1 } r.join()`, "a,c"},
		{`const o = Object.create({ b: 1 }); o.a = 1; o.b = 1; const r = []; for (const k in o) { r.push(k); if (k == 'a') delete o.b } r.join()`, "a,b"},
		{`const o = {}; for (let i = 0; i < 50000; i++) o['k' + i] = i; let n = 0; for (const k in o) { n++; if (n == 1) for (const j of Object.keys(o)) if (j != k) delete o[j] } n`, "1"},
	} {
		if got := runJS(t, show+c[0]); got != c[1] {
			t.Errorf("%s = %s, want %s", c[0], got, c[1])
		}
	}
}

// TestDictionaryDelete deletes, adds and changes properties of objects large
// enough to leave holes, and compares them with a Map kept alongside.
func TestDictionaryDelete(t *testing.T) {
	got := runJS(t, `
let s = 1; const rnd = (n) => (s = (s * 1103515245 + 12345) & 0x7fffffff) % n, out = [];
for (let round = 0; round < 40; round++) {
  const o = round % 3 == 2 ? class { static q = 1 } : {}, m = new Map(), size = [10, 30, 60, 300][round % 4];
  if (round % 3 == 2) m.set('q', 1);
  const own = () => Reflect.ownKeys(o).filter((k) => !['length', 'name', 'prototype'].includes(k));
  for (let i = 0; i < 1500; i++) {
    const k = (rnd(8) == 0 ? '' : 'k') + rnd(size * 2), grow = m.size < size;
    switch (rnd(grow ? 6 : 12)) {
    case 0: case 7: case 8: case 9: case 10: case 11: delete o[k]; m.delete(k); break;
    case 1: Object.defineProperty(o, k, { get: () => i, enumerable: false, configurable: true }); m.set(k, i); break;
    default: o[k] === undefined || delete o[k], m.delete(k); o[k] = i; m.set(k, i);
    }
    if (i % 50 == 0 || m.size < 3) {
      const isIndex = (k) => String(k >>> 0) === k, keys = [...m.keys()];
      const want = [...keys.filter(isIndex).sort((a, b) => a - b), ...keys.filter((k) => !isIndex(k))];
      if (own().join() !== want.join()) out.push(round + '/' + i + ' keys: ' + own() + ' want ' + want);
      for (const k of want) if (o[k] !== m.get(k)) out.push(round + '/' + i + ' ' + k + ': ' + o[k] + ' want ' + m.get(k));
      if (k in o !== m.has(k)) out.push(round + '/' + i + ' has ' + k);
      const copy = { ...o }; if (Object.keys(copy).join() !== Object.keys(o).join()) out.push('copy');
    }
  }
}
out.slice(0, 5).join('\n')`)
	if got != "" {
		t.Error(got)
	}
}

// TestInterruptLoops: Interrupt ends loops of every form.
func TestInterruptLoops(t *testing.T) {
	for _, src := range []string{
		`while (true);`, `for (;;);`, `do {} while (true)`, `do {} while (1 < 2)`,
		`let i = 0; while (i >= 0) i++`, `for (let i = 0; i != -1; i++);`, `let o = {}; while (o) {}`,
		`let a = 0; while (!a || a > 5) {}`, `l: while (1) { continue l }`,
	} {
		r := New()
		done := make(chan error, 1)
		go func() {
			_, err := r.RunScript("loop.js", src)
			done <- err
		}()
		time.Sleep(5 * time.Millisecond)
		r.Interrupt("stop")
		select {
		case err := <-done:
			if _, ok := errors.AsType[*InterruptedError](err); !ok {
				t.Errorf("%s: %v", src, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s goes on", src)
		}
	}
}
