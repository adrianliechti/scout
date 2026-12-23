package browser

import (
	"runtime"
	"strings"
	"testing"
)

// wasmGCBytes is
//
//	(module
//	  (type $p (sub (struct (field (mut i32)) (field (mut externref)))))
//	  (type $q (sub $p (struct (field (mut i32)) (field (mut externref)) (field f64))))
//	  (type $a (array (mut i16)))
//	  (type $f (func (param i32) (result i32)))
//	  (import "env" "cb" (func $cb (param anyref eqref i31ref (ref null $p) externref) (result anyref)))
//	  (import "env" "g" (global $g anyref))
//	  (func $twice (export "twice") (type $f) (i32.mul (local.get 0) (i32.const 2)))
//	  (table (export "t") 3 10 anyref)
//	  (global (export "gp") (mut (ref null $p)) (struct.new $p (i32.const 7) (ref.null extern)))
//	  (global (export "gf") (mut (ref null $f)) (ref.func $twice))
//	  (func (export "newP") (param i32 externref) (result (ref $p)) (struct.new $p (local.get 0) (local.get 1)))
//	  (func (export "newQ") (param i32) (result (ref $p)) (struct.new $q (local.get 0) (ref.null extern) (f64.const 1.5)))
//	  (func (export "newA") (param i32) (result (ref $a)) (array.new_default $a (local.get 0)))
//	  (func (export "n") (param (ref null $p)) (result i32) (struct.get $p 0 (local.get 0)))
//	  (func (export "x") (param (ref $p)) (result externref) (struct.get $p 1 (local.get 0)))
//	  (func (export "setX") (param (ref $p) externref) (struct.set $p 1 (local.get 0) (local.get 1)))
//	  (func (export "asQ") (param (ref $p)) (result f64) (struct.get $q 2 (ref.cast (ref $q) (local.get 0))))
//	  (func (export "len") (param arrayref) (result i32) (array.len (local.get 0)))
//	  (func (export "any") (param anyref) (result anyref) (local.get 0))
//	  (func (export "eq") (param eqref) (result eqref) (local.get 0))
//	  (func (export "i31") (param i31ref) (result i32) (i31.get_s (local.get 0)))
//	  (func (export "mk31") (param i32) (result i31ref) (ref.i31 (local.get 0)))
//	  (func (export "struct") (param structref) (result structref) (local.get 0))
//	  (func (export "none") (param nullref) (result nullref) (local.get 0))
//	  (func (export "ext") (param (ref extern)) (result (ref extern)) (local.get 0))
//	  (func (export "fn") (param (ref null $f)) (result i32) (call_ref $f (i32.const 21) (local.get 0)))
//	  (func (export "exn") (param exnref))
//	  (func (export "is31") (param externref) (result i32) (ref.test (ref i31) (any.convert_extern (local.get 0))))
//	  (func (export "isP") (param externref) (result i32) (ref.test (ref $p) (any.convert_extern (local.get 0))))
//	  (func (export "cbs") (param (ref $p)) (result anyref)
//	    (call $cb (local.get 0) (local.get 0) (ref.i31 (i32.const -3)) (local.get 0) (extern.convert_any (local.get 0))))
//	  (func (export "getG") (result anyref) (global.get $g)))
const wasmGCBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,148,1,25,80,0,95,2,127,1,111,1,80,1,0,95,3,127,1,111,1,124,0,94,119,1,96,1,127,1,127,96,5,110,109,108,99,0,111,1,110,96,2,127,111,1,100,0,96,1,127,1,100,0,96,1,127,1,100,2,96,1,99,0,1,127,96,1,100,0,1,111,96,2,100,0,111,0,96,1,100,0,1,124,96,1,106,1,127,96,1,110,1,110,96,1,109,1,109,96,1,108,1,127,96,1,127,1,108,96,1,107,1,107,96,1,113,1,113,96,1,100,111,1,100,111,96,1,99,3,1,127,96,1,105,0,96,1,111,1,127,96,1,100,0,1,110,96,0,1,110,2,19,2,3,101,110,118,2,99,98,0,4,3,101,110,118,1,103,3,110,0,3,23,22,3,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,22,23,24,4,5,1,110,1,3,10,6,18,2,99,0,1,65,7,208,111,251,0,0,11,99,3,1,210,1,11,7,154,1,25,5,116,119,105,99,101,0,1,1,116,1,0,2,103,112,3,1,2,103,102,3,2,4,110,101,119,80,0,2,4,110,101,119,81,0,3,4,110,101,119,65,0,4,1,110,0,5,1,120,0,6,4,115,101,116,88,0,7,3,97,115,81,0,8,3,108,101,110,0,9,3,97,110,121,0,10,2,101,113,0,11,3,105,51,49,0,12,4,109,107,51,49,0,13,6,115,116,114,117,99,116,0,14,4,110,111,110,101,0,15,3,101,120,116,0,16,2,102,110,0,17,3,101,120,110,0,18,4,105,115,51,49,0,19,3,105,115,80,0,20,3,99,98,115,0,21,4,103,101,116,71,0,22,10,189,1,22,7,0,32,0,65,2,108,11,9,0,32,0,32,1,251,0,0,11,18,0,32,0,208,111,68,0,0,0,0,0,0,248,63,251,0,1,11,7,0,32,0,251,7,2,11,8,0,32,0,251,2,0,0,11,8,0,32,0,251,2,0,1,11,10,0,32,0,32,1,251,5,0,1,11,11,0,32,0,251,22,1,251,2,1,2,11,6,0,32,0,251,15,11,4,0,32,0,11,4,0,32,0,11,6,0,32,0,251,29,11,6,0,32,0,251,28,11,4,0,32,0,11,4,0,32,0,11,4,0,32,0,11,8,0,65,21,32,0,20,3,11,2,0,11,9,0,32,0,251,26,251,20,108,11,9,0,32,0,251,26,251,20,0,11,18,0,32,0,32,0,65,125,251,28,32,0,32,0,251,27,16,0,11,4,0,35,0,11,0,40,4,110,97,109,101,1,12,2,0,2,99,98,1,5,116,119,105,99,101,4,13,4,0,1,112,1,1,113,2,1,97,3,1,102,7,4,1,0,1,103])`

// wasmStringsBytes is
//
//	(module
//	  (type $a (array (mut i16)))
//	  (import "wasm:js-string" "cast" (func $cast (param externref) (result (ref extern))))
//	  (import "wasm:js-string" "test" (func $test (param externref) (result i32)))
//	  (import "wasm:js-string" "fromCharCodeArray" (func $fromArray (param (ref null $a) i32 i32) (result (ref extern))))
//	  (import "wasm:js-string" "intoCharCodeArray" (func $intoArray (param externref (ref null $a) i32) (result i32)))
//	  (import "wasm:js-string" "fromCharCode" (func $fromCharCode (param i32) (result (ref extern))))
//	  (import "wasm:js-string" "fromCodePoint" (func $fromCodePoint (param i32) (result (ref extern))))
//	  (import "wasm:js-string" "charCodeAt" (func $charCodeAt (param externref i32) (result i32)))
//	  (import "wasm:js-string" "codePointAt" (func $codePointAt (param externref i32) (result i32)))
//	  (import "wasm:js-string" "length" (func $length (param externref) (result i32)))
//	  (import "wasm:js-string" "concat" (func $concat (param externref externref) (result (ref extern))))
//	  (import "wasm:js-string" "substring" (func $substring (param externref i32 i32) (result (ref extern))))
//	  (import "wasm:js-string" "equals" (func $equals (param externref externref) (result i32)))
//	  (import "wasm:js-string" "compare" (func $compare (param externref externref) (result i32)))
//	  (import "const" "h\c3\a9llo" (global $hello (ref extern)))
//	  (import "const" "" (global $empty externref))
//	  (import "env" "f" (func $f))
//	  (func (export "null") (param i32) (result (ref null $a)) (ref.null $a))
//	  (func (export "newA") (param i32) (result (ref $a)) (array.new_default $a (local.get 0)))
//	  (func (export "get") (param (ref $a) i32) (result i32) (array.get_u $a (local.get 0) (local.get 1)))
//	  (func (export "hello") (result externref) (global.get $hello))
//	  (func (export "empty") (result externref) (global.get $empty))
//	  (func (export "helloLen") (result i32) (call $length (global.get $hello)))
//	  (func (export "viaTable") (param externref) (result i32) (call_indirect (param externref) (result i32) (local.get 0) (i32.const 0)))
//	  (table 1 funcref) (elem (i32.const 0) $length)
//	  (func (export "cast") (param externref) (result externref) (call $cast (local.get 0)))
//	  (func (export "test") (param externref) (result i32) (call $test (local.get 0)))
//	  (func (export "fromArray") (param (ref null $a) i32 i32) (result externref) (call $fromArray (local.get 0) (local.get 1) (local.get 2)))
//	  (func (export "intoArray") (param externref (ref null $a) i32) (result i32) (call $intoArray (local.get 0) (local.get 1) (local.get 2)))
//	  (func (export "fromCharCode") (param i32) (result externref) (call $fromCharCode (local.get 0)))
//	  (func (export "fromCodePoint") (param i32) (result externref) (call $fromCodePoint (local.get 0)))
//	  (func (export "charCodeAt") (param externref i32) (result i32) (call $charCodeAt (local.get 0) (local.get 1)))
//	  (func (export "codePointAt") (param externref i32) (result i32) (call $codePointAt (local.get 0) (local.get 1)))
//	  (func (export "length") (param externref) (result i32) (call $length (local.get 0)))
//	  (func (export "concat") (param externref externref) (result externref) (call $concat (local.get 0) (local.get 1)))
//	  (func (export "substring") (param externref i32 i32) (result externref) (call $substring (local.get 0) (local.get 1) (local.get 2)))
//	  (func (export "equals") (param externref externref) (result i32) (call $equals (local.get 0) (local.get 1)))
//	  (func (export "compare") (param externref externref) (result i32) (call $compare (local.get 0) (local.get 1))))
const wasmStringsBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,126,21,94,119,1,96,1,111,1,100,111,96,1,111,1,127,96,3,99,0,127,127,1,100,111,96,3,111,99,0,127,1,127,96,1,127,1,100,111,96,2,111,127,1,127,96,2,111,111,1,100,111,96,3,111,127,127,1,100,111,96,2,111,111,1,127,96,0,0,96,1,127,1,99,0,96,1,127,1,100,0,96,2,100,0,127,1,127,96,0,1,111,96,0,1,127,96,1,111,1,111,96,3,99,0,127,127,1,111,96,1,127,1,111,96,2,111,111,1,111,96,3,111,127,127,1,111,2,136,3,16,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,4,99,97,115,116,0,1,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,4,116,101,115,116,0,2,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,17,102,114,111,109,67,104,97,114,67,111,100,101,65,114,114,97,121,0,3,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,17,105,110,116,111,67,104,97,114,67,111,100,101,65,114,114,97,121,0,4,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,12,102,114,111,109,67,104,97,114,67,111,100,101,0,5,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,13,102,114,111,109,67,111,100,101,80,111,105,110,116,0,5,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,10,99,104,97,114,67,111,100,101,65,116,0,6,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,11,99,111,100,101,80,111,105,110,116,65,116,0,6,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,6,108,101,110,103,116,104,0,2,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,6,99,111,110,99,97,116,0,7,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,9,115,117,98,115,116,114,105,110,103,0,8,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,6,101,113,117,97,108,115,0,9,14,119,97,115,109,58,106,115,45,115,116,114,105,110,103,7,99,111,109,112,97,114,101,0,9,5,99,111,110,115,116,6,104,195,169,108,108,111,3,100,111,0,5,99,111,110,115,116,0,3,111,0,3,101,110,118,1,102,0,10,3,21,20,11,12,13,14,14,15,2,16,2,17,4,18,18,6,6,2,19,20,9,9,4,4,1,112,0,1,7,204,1,20,4,110,117,108,108,0,14,4,110,101,119,65,0,15,3,103,101,116,0,16,5,104,101,108,108,111,0,17,5,101,109,112,116,121,0,18,8,104,101,108,108,111,76,101,110,0,19,8,118,105,97,84,97,98,108,101,0,20,4,99,97,115,116,0,21,4,116,101,115,116,0,22,9,102,114,111,109,65,114,114,97,121,0,23,9,105,110,116,111,65,114,114,97,121,0,24,12,102,114,111,109,67,104,97,114,67,111,100,101,0,25,13,102,114,111,109,67,111,100,101,80,111,105,110,116,0,26,10,99,104,97,114,67,111,100,101,65,116,0,27,11,99,111,100,101,80,111,105,110,116,65,116,0,28,6,108,101,110,103,116,104,0,29,6,99,111,110,99,97,116,0,30,9,115,117,98,115,116,114,105,110,103,0,31,6,101,113,117,97,108,115,0,32,7,99,111,109,112,97,114,101,0,33,9,7,1,0,65,0,11,1,8,10,164,1,20,4,0,208,0,11,7,0,32,0,251,7,0,11,9,0,32,0,32,1,251,13,0,11,4,0,35,0,11,4,0,35,1,11,6,0,35,0,16,8,11,9,0,32,0,65,0,17,2,0,11,6,0,32,0,16,0,11,6,0,32,0,16,1,11,10,0,32,0,32,1,32,2,16,2,11,10,0,32,0,32,1,32,2,16,3,11,6,0,32,0,16,4,11,6,0,32,0,16,5,11,8,0,32,0,32,1,16,6,11,8,0,32,0,32,1,16,7,11,6,0,32,0,16,8,11,8,0,32,0,32,1,16,9,11,10,0,32,0,32,1,32,2,16,10,11,8,0,32,0,32,1,16,11,11,8,0,32,0,32,1,16,12,11,0,167,1,4,110,97,109,101,1,136,1,14,0,4,99,97,115,116,1,4,116,101,115,116,2,9,102,114,111,109,65,114,114,97,121,3,9,105,110,116,111,65,114,114,97,121,4,12,102,114,111,109,67,104,97,114,67,111,100,101,5,13,102,114,111,109,67,111,100,101,80,111,105,110,116,6,10,99,104,97,114,67,111,100,101,65,116,7,11,99,111,100,101,80,111,105,110,116,65,116,8,6,108,101,110,103,116,104,9,6,99,111,110,99,97,116,10,9,115,117,98,115,116,114,105,110,103,11,6,101,113,117,97,108,115,12,7,99,111,109,112,97,114,101,13,1,102,4,4,1,0,1,97,7,15,2,0,5,104,101,108,108,111,1,5,101,109,112,116,121])`

// expectLines runs f(bytes), which returns lines.
func expectLines(t *testing.T, f, bytes string, want []string) {
	t.Helper()
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	got := strings.Split(eval(t, p, "("+f+")("+bytes+").join('\\n')"), "\n")
	for i := range max(len(got), len(want)) {
		if g, w := append(got, make([]string, len(want))...)[i], append(want, make([]string, len(got))...)[i]; g != w {
			t.Errorf("line %d: %s, want %s", i, g, w)
		}
	}
}

// TestWebAssemblyGC passes references between JavaScript and code: structs
// and arrays, which are opaque objects there, i31s, functions and other
// values as anyref. The lines are what V8 says.
func TestWebAssemblyGC(t *testing.T) {
	expectLines(t, `(bytes) => {
  const out = [];
  const t = (f) => { let r; try { r = f(); r = typeof r === 'bigint' ? r + 'n' : Object.is(r, -0) ? '-0' : typeof r === 'string' ? r : String(r); } catch (e) { r = e.name + ': ' + e.message; } out.push(r); };
  const m = new WebAssembly.Module(bytes);
  const o = { o: 1 };
  let ret = (...a) => a[0];
  const g = { a: 1 };
  const e = new WebAssembly.Instance(m, { env: { cb: (...a) => ret(...a), g } }).exports;
  const p = e.newP(5, o), q = e.newQ(6), a = e.newA(3);
  t(() => [typeof p, Object.getPrototypeOf(p), Object.isFrozen(p), Reflect.ownKeys(p).length, Object.isExtensible(p), p.foo].join());
  t(() => Object.prototype.toString.call(p));
  t(() => { 'use strict'; p.foo = 1; });
  t(() => { 'use strict'; Object.setPrototypeOf(p, {}); });
  t(() => { 'use strict'; Object.defineProperty(p, 'a', { value: 1 }); });
  t(() => { 'use strict'; Object.setPrototypeOf(p, null); return 'same'; });
  t(() => { 'use strict'; delete p.foo; return 'deleted'; });
  t(() => String(p));
  t(() => [e.n(p), e.n(q), e.x(p) === o, e.asQ(q), e.len(a)].join());
  t(() => e.asQ(p));
  t(() => e.n(null));
  t(() => e.x(null));
  t(() => e.n({}));
  t(() => e.n(a));
  t(() => e.len(p));
  t(() => [e.any(p) === p, e.any(o) === o, e.any('s'), e.any(null), e.any(undefined), e.any(1.5), e.any(-0) === 0 && 1 / e.any(-0), e.any(5), e.any(2 ** 30), e.any(-(2 ** 30)), e.any(2 ** 31), e.any(NaN)].join());
  t(() => e.any(3n));
  t(() => [e.eq(p) === p, e.eq(3), e.eq(null)].join());
  t(() => e.eq(1.5));
  t(() => e.eq(o));
  t(() => [e.i31(-5), e.i31(2 ** 30 - 1), e.mk31(7), e.mk31(2 ** 30)].join());
  t(() => e.i31(2 ** 30));
  t(() => e.i31(null));
  t(() => e.struct(a));
  t(() => e.struct(p) === p);
  t(() => e.none(null));
  t(() => e.none(p));
  t(() => [e.ext(o) === o, e.ext(1), e.ext(undefined), e.ext(p) === p].join());
  t(() => e.ext(null));
  t(() => e.fn(e.twice));
  t(() => e.fn(null));
  t(() => e.fn(e.newA));
  t(() => e.fn(() => 1));
  t(() => e.exn(null));
  t(() => [e.is31(1), e.is31(1.5), e.is31(null), e.is31('1'), e.isP(p), e.isP(q), e.isP(a), e.isP(o)].join());
  ret = (x, y, z, w, v) => { out.push([x === p, y === p, z, w === p, v === p].join()); return 'back'; };
  t(() => e.cbs(p));
  t(() => e.getG() === g);
  t(() => { e.t.set(0, p); e.t.set(1, 9); return [e.t.get(0) === p, e.t.get(1), e.t.get(2), e.t.length, e.t.grow(1, o), e.t.get(3) === o].join(); });
  t(() => { const old = e.gp.value; e.gp.value = p; return [e.n(old), e.gp.value === p, e.gf.value === e.twice].join(); });
  t(() => { e.gp.value = o; });
  t(() => { e.gf.value = e.newA; });
  t(() => { const G = new WebAssembly.Global({ value: 'anyref', mutable: true }, p); const r = [G.value === p]; G.value = 4; r.push(G.value); return r.join(); });
  t(() => new WebAssembly.Global({ value: 'eqref' }, o));
  t(() => new WebAssembly.Global({ value: 'i31ref' }, 5).value);
  t(() => new WebAssembly.Global({ value: 'structref' }).value);
  t(() => new WebAssembly.Global({ value: 'externref' }, p).value === p);
  t(() => { const T = new WebAssembly.Table({ element: 'structref', initial: 2 }); T.set(0, p); return [T.get(0) === p, T.get(1)].join(); });
  t(() => { const T = new WebAssembly.Table({ element: 'arrayref', initial: 2 }, a); return T.get(1) === a; });
  t(() => { const w = new WeakMap([[p, 1]]); return [w.get(p), w.get(q), new Set([p, e.any(p)]).size].join(); });
  t(() => { const T = new WebAssembly.Tag({ parameters: ['anyref'] }); return new WebAssembly.Exception(T, [p]).getArg(T, 0) === p; });
  t(() => new WebAssembly.Instance(m, { env: { cb: 1, g } }));
  t(() => new WebAssembly.Instance(m, { env: { cb() {}, g: 1n } }).exports.getG());
  t(() => new WebAssembly.Instance(m, { env: { cb() {}, g: undefined } }).exports.getG());
  return out;
}`, wasmGCBytes, []string{
		`object,,true,0,false,`,
		`[object Object]`,
		`TypeError: WebAssembly objects are opaque`,
		`TypeError: WebAssembly objects are opaque`,
		`TypeError: WebAssembly objects are opaque`,
		`TypeError: WebAssembly objects are opaque`,
		`TypeError: WebAssembly objects are opaque`,
		`TypeError: cannot convert object to primitive value`,
		`5,6,true,1.5,3`,
		`RuntimeError: illegal cast`,
		`RuntimeError: dereferencing a null pointer`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`true,true,s,,,1.5,-Infinity,5,1073741824,-1073741824,2147483648,NaN`,
		`3n`,
		`true,3,`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`-5,1073741823,7,-1073741824`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`RuntimeError: dereferencing a null pointer`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`true`,
		`null`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`true,1,,true`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`42`,
		`RuntimeError: dereferencing a null pointer`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`TypeError: type incompatibility when transforming from/to JS`,
		`1,0,0,0,1,1,0,0`,
		`true,true,-3,true,true`,
		`back`,
		`true`,
		`true,9,,3,3,true`,
		`7,true,true`,
		`TypeError: set WebAssembly.Global.value: JS object does not match expected wasm type`,
		`TypeError: set WebAssembly.Global.value: assigned exported function has to be a subtype of the expected type`,
		`true,4`,
		`TypeError: WebAssembly.Global(): eqref object must be null (if nullable), or a wasm struct/array, or a Number that fits in i31ref range`,
		`5`,
		`null`,
		`true`,
		`true,`,
		`true`,
		`1,,1`,
		`true`,
		`LinkError: WebAssembly.Instance(): Import #0 "env" "cb": function import requires a callable`,
		`1n`,
		`undefined`,
	})
}

// TestWebAssemblyStrings calls the builtin functions on strings, and has
// string constants, as the options of the compilation ask for.
func TestWebAssemblyStrings(t *testing.T) {
	expectLines(t, `(bytes) => {
  const out = [];
  const t = (f) => { let r; try { r = f(); r = typeof r === 'string' ? JSON.stringify(r) : Object.is(r, -0) ? '-0' : String(r); } catch (e) { r = e.name + ': ' + e.message; } out.push(r); };
  const o = { builtins: ['js-string'], importedStringConstants: 'const' };
  const m = new WebAssembly.Module(bytes, o);
  const e = new WebAssembly.Instance(m, { env: { f() {} } }).exports;
  t(() => WebAssembly.Module.imports(m).map((i) => i.module + '.' + i.name).join());
  t(() => WebAssembly.Module.imports(new WebAssembly.Module(bytes)).length);
  t(() => WebAssembly.Module.imports(new WebAssembly.Module(bytes, { builtins: ['js-string'] })).map((i) => i.name).join());
  t(() => new WebAssembly.Instance(new WebAssembly.Module(bytes), { env: { f() {} } }));
  t(() => WebAssembly.validate(bytes, o) + ',' + WebAssembly.validate(bytes));
  t(() => [e.hello(), e.empty(), e.helloLen(), e.viaTable('four')].join('|'));
  t(() => e.cast('x'));
  t(() => e.cast(1));
  t(() => e.cast(null));
  t(() => [e.test('x'), e.test(1), e.test(null), e.test({}), e.test(new String('a'))].join());
  const a = e.newA(8);
  t(() => [e.intoArray('a\u00e9\ud83d\ude00', a, 2), Array.from({ length: 8 }, (_, i) => e.get(a, i)).join('/')].join());
  t(() => e.fromArray(a, 2, 6));
  t(() => e.fromArray(a, 2, 5));
  t(() => e.fromArray(a, 8, 8));
  t(() => e.fromArray(a, 2, 9));
  t(() => e.fromArray(a, 3, 2));
  t(() => e.fromArray(a, -1, 2));
  t(() => e.fromArray(null, 0, 0));
  t(() => e.intoArray('abc', a, 6));
  t(() => e.intoArray('abc', a, -1));
  t(() => e.intoArray('', a, 8));
  t(() => e.intoArray('', null, 0));
  t(() => e.intoArray(1, a, 0));
  t(() => [e.fromCharCode(0x61), e.fromCharCode(0x10062), e.fromCharCode(0xd800).charCodeAt(0)].join());
  t(() => [e.fromCodePoint(0x61), e.fromCodePoint(0x1f600), e.fromCodePoint(0xffff).length].join());
  t(() => e.fromCodePoint(0x110000));
  t(() => [e.charCodeAt('ab', 1), e.charCodeAt('\ud83d\ude00', 1)].join());
  t(() => e.charCodeAt('ab', 2));
  t(() => e.charCodeAt('ab', -1));
  t(() => e.charCodeAt(1, 0));
  t(() => [e.codePointAt('ab', 1), e.codePointAt('\ud83d\ude00', 0), e.codePointAt('\ud83d\ude00', 1), e.codePointAt('\ud83d', 0), e.codePointAt('\ud83dx', 0)].join());
  t(() => e.codePointAt('', 0));
  t(() => [e.length('abc'), e.length('')].join());
  t(() => e.length(null));
  t(() => e.concat('ab', 'cd'));
  t(() => e.concat('ab', 1));
  t(() => { const s = 'x'.repeat(2 ** 29 - 30); return e.concat(s, s); });
  t(() => [e.substring('abcdef', 1, 3), e.substring('abc', 2, 1), e.substring('abc', 1, -1), e.substring('abc', 5, 9), e.substring('abc', 0, 3)].join('|'));
  t(() => [e.equals('a', 'a'), e.equals('a', 'b'), e.equals(null, null), e.equals('a', null), e.equals(null, 'a')].join());
  t(() => e.equals('a', 1));
  t(() => [e.compare('a', 'b'), e.compare('b', 'a'), e.compare('ab', 'ab'), e.compare('a', 'ab')].join());
  t(() => e.compare('a', null));
  return out;
}`, wasmStringsBytes, []string{
		`"env.f"`,
		`16`,
		`"héllo,,f"`,
		`TypeError: WebAssembly.Instance(): Import #0 "wasm:js-string": module is not an object or function`,
		`"true,true"`,
		`"héllo||5|4"`,
		`"x"`,
		`RuntimeError: illegal cast`,
		`RuntimeError: illegal cast`,
		`"1,0,0,0,0"`,
		`"4,0/0/97/233/55357/56832/0/0"`,
		`"aé😀"`,
		`"aé\ud83d"`,
		`""`,
		`RuntimeError: array element access out of bounds`,
		`RuntimeError: array element access out of bounds`,
		`RuntimeError: array element access out of bounds`,
		`RuntimeError: dereferencing a null pointer`,
		`RuntimeError: array element access out of bounds`,
		`RuntimeError: array element access out of bounds`,
		`0`,
		`RuntimeError: dereferencing a null pointer`,
		`RuntimeError: illegal cast`,
		`"a,b,55296"`,
		`"a,😀,1"`,
		`RuntimeError: Invalid code point`,
		`"98,56832"`,
		`RuntimeError: string offset out of bounds`,
		`RuntimeError: string offset out of bounds`,
		`RuntimeError: illegal cast`,
		`"98,128512,56832,55357,55357"`,
		`RuntimeError: string offset out of bounds`,
		`"3,0"`,
		`RuntimeError: illegal cast`,
		`"abcd"`,
		`RuntimeError: illegal cast`,
		`RangeError: Invalid string length`,
		`"bc||bc||abc"`,
		`"1,0,1,0,0"`,
		`RuntimeError: illegal cast`,
		`"-1,1,0,-1"`,
		`RuntimeError: illegal cast`,
	})
}

// TestWebAssemblyWeakly holds structs weakly in JavaScript: what is kept
// with one, and that its finalizer has not run, is to be as if the struct
// was the JavaScript object, whether JavaScript or code has it.
func TestWebAssemblyWeakly(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	collect := func() {
		for range 4 {
			// (enough for a collection of the structs)
			await(t, p, `(async () => { for (let i = 0; i < 2100; i++) e.newA(8000); await 0; return 1; })()`)
			runtime.GC()
		}
	}
	eval(t, p, `(() => {
		window.e = new WebAssembly.Instance(new WebAssembly.Module(`+wasmGCBytes+`), { env: { cb() {}, g: 1 } }).exports;
		window.finished = [];
		window.registry = new FinalizationRegistry((x) => finished.push(x));
		window.kept = new WeakMap();
		const a = e.newP(1, null), b = e.newP(2, null);
		e.gp.value = a;
		registry.register(a, 'a');
		registry.register(b, 'b');
		kept.set(a, 'with a');
		// c is an object that only d refers to, which JavaScript has
		const c = e.newP(3, null);
		window.d = e.newP(4, c);
		registry.register(c, 'c');
		return 1;
	})()`)
	collect()
	if g := eval(t, p, `[finished.join(), kept.get(e.gp.value), e.n(e.x(d))].join(' ')`); g != "b with a 3" {
		t.Errorf("with a and d: %s", g)
	}
	eval(t, p, `e.gp.value = null; d = null; 1`)
	collect()
	if g := eval(t, p, `finished.sort().join()`); g != "a,b,c" {
		t.Errorf("without: %s", g)
	}
}
