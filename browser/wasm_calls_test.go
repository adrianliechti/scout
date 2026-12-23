package browser

import "testing"

// wasmCallsBytes is
//
//	(module
//	  (import "env" "cb" (func $cb (param i32) (result i32)))
//	  (tag $e (export "e") (param i32))
//	  (memory (export "mem") 1 20)
//	  (global $n (mut i32) (i32.const 0))
//	  (func (export "none"))
//	  (func (export "count") (result i32) (global.set $n (i32.add (global.get $n) (i32.const 1))) (global.get $n))
//	  (func (export "i32") (param i32) (result i32) (local.get 0))
//	  (func (export "f32") (param f32) (result f32) (local.get 0))
//	  (func (export "f64") (param f64) (result f64) (local.get 0))
//	  (func (export "mix") (param i32 f64 f32 i32) (result f64)
//	    (f64.add (f64.add (f64.convert_i32_s (local.get 0)) (local.get 1)) (f64.add (f64.promote_f32 (local.get 2)) (f64.convert_i32_u (local.get 3)))))
//	  (func (export "i64") (param i64) (result i64) (local.get 0))
//	  (func (export "div") (param i32 i32) (result i32) (i32.div_s (local.get 0) (local.get 1)))
//	  (func (export "call") (param i32) (result i32) (i32.add (call $cb (local.get 0)) (i32.const 1)))
//	  (func (export "throw") (param i32) (result i32) (if (i32.eq (local.get 0) (i32.const 50)) (then (throw $e (local.get 0)))) (local.get 0))
//	  (func (export "grow") (param i32) (result i32) (memory.grow (local.get 0)))
//	  (func $rec (export "rec") (param i32) (result i32) (if (result i32) (local.get 0) (then (i32.add (call $rec (i32.sub (local.get 0) (i32.const 1))) (i32.const 1))) (else (i32.const 0))))
//	  (func (export "two") (param i32) (result i32 i32) (local.get 0) (i32.const 2))
//	  (func (export "loop") (param i32) (result i32) (local i32)
//	    (loop $l (local.set 1 (i32.add (local.get 1) (local.get 0))) (br_if $l (local.tee 0 (i32.sub (local.get 0) (i32.const 1))))) (local.get 1))
//	)
const wasmCallsBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,52,10,96,1,127,1,127,96,1,127,0,96,0,0,96,0,1,127,96,1,125,1,125,96,1,124,1,124,96,4,127,124,125,127,1,124,96,1,126,1,126,96,2,127,127,1,127,96,1,127,2,127,127,2,10,1,3,101,110,118,2,99,98,0,0,3,15,14,2,3,0,4,5,6,7,8,0,0,0,0,9,0,5,4,1,1,1,20,13,3,1,0,1,6,6,1,127,1,65,0,11,7,103,16,1,101,4,0,3,109,101,109,2,0,4,110,111,110,101,0,1,5,99,111,117,110,116,0,2,3,105,51,50,0,3,3,102,51,50,0,4,3,102,54,52,0,5,3,109,105,120,0,6,3,105,54,52,0,7,3,100,105,118,0,8,4,99,97,108,108,0,9,5,116,104,114,111,119,0,10,4,103,114,111,119,0,11,3,114,101,99,0,12,3,116,119,111,0,13,4,108,111,111,112,0,14,10,149,1,14,2,0,11,11,0,35,0,65,1,106,36,0,35,0,11,4,0,32,0,11,4,0,32,0,11,4,0,32,0,11,16,0,32,0,183,32,1,160,32,2,187,32,3,184,160,160,11,4,0,32,0,11,7,0,32,0,32,1,109,11,9,0,32,0,16,0,65,1,106,11,16,0,32,0,65,50,70,4,64,32,0,8,0,11,32,0,11,6,0,32,0,64,0,11,20,0,32,0,4,127,32,0,65,1,107,16,12,65,1,106,5,65,0,11,11,6,0,32,0,65,2,11,25,1,1,127,3,64,32,1,32,0,106,33,1,32,0,65,1,107,34,0,13,0,11,32,1,11,0,37,4,110,97,109,101,1,10,2,0,2,99,98,12,3,114,101,99,3,6,1,14,1,0,1,108,7,4,1,0,1,110,11,4,1,0,1,101])`

// TestWebAssemblyCalls calls exported functions in loops that are compiled,
// which call compiled functions of numbers without Go in between: with what
// such a call can do and what it has to leave to Go, before it begins (other
// arguments) or on the way (traps, exceptions, calls back, a memory that
// grows, a loop that takes long). The lines are what V8 says.
func TestWebAssemblyCalls(t *testing.T) {
	expectLines(t, `(bytes) => {
  const out = [];
  const show = v => Object.is(v, -0) ? '-0' : typeof v == 'bigint' ? v + 'n' : Array.isArray(v) ? '[' + v.map(show) + ']' : String(v);
  let depth = 0;
  const x = new WebAssembly.Instance(new WebAssembly.Module(bytes), {env: {cb(n) {
    if (n == 7 && depth < 40) { depth++; const r = x.call(n); depth--; return r }
    if (n == 60) throw new RangeError('sixty');
    if (n == 61) return {valueOf() { return 99.9 }};
    return x.i32(n) + x.count() * 0;
  }}}).exports;
  // each is called often enough to be compiled, then with what is unusual
  const often = (f, ...args) => { let r; for (let i = 0; i < 400; i++) r = f(...args); return r };
  const loops = {
    none: () => { let r = 1; for (let i = 0; i < 400; i++) r = x.none(); return r },
    extra: () => { let r; for (let i = 0; i < 400; i++) r = x.i32(i, 'more', 1); return r },
    count: () => { let r; for (let i = 0; i < 400; i++) r = x.count(); return r },
    mix: () => { let r = 0; for (let i = 0; i < 400; i++) r += x.mix(-i, i + .5, 1.1, -1); return r },
    div: () => { let r = 0; for (let i = 0; i < 400; i++) r += x.div(1000 * i, i + 1); return r },
    call: () => { let r = 0; for (let i = 0; i < 400; i++) r += x.call(i % 50); return r },
    rec: () => { let r = 0; for (let i = 0; i < 400; i++) r += x.rec(i); return r },
    loop: () => { let r = 0; for (let i = 0; i < 40; i++) r = r + x.loop(20000 + i) | 0; return r },
    thrown: () => { let r = 0; for (let i = 0; i < 400; i++) try { r += x.throw(i % 100) } catch (e) { r += e.is(x.e) ? e.getArg(x.e, 0) * 1000 : 1e9 } return r },
    trap: () => { let r = 0; for (let i = 0; i < 400; i++) try { r += x.div(i, i % 50 - 25) } catch (e) { r += e instanceof WebAssembly.RuntimeError ? 1e4 : 1e9 } return r },
  };
  for (const k in loops) out.push(k + ' ' + show(loops[k]()));
  const values = [0, -0, 1.9, -1.9, 2 ** 31, 2 ** 32 + 5, -(2 ** 31) - 1, 2 ** 53, 2 ** 63, -(2 ** 63), 2 ** 64 + 4096, 1e300, NaN, Infinity, -Infinity, 1.1, 16777217,
    '12', '0x10', 'x', true, null, undefined, {valueOf: () => 3.5}, [], 5n, Symbol.iterator];
  for (const [name, f] of [['i32', v => x.i32(v)], ['f32', v => x.f32(v)], ['f64', v => x.f64(v)]]) {
    let s = name;
    for (let i = 0; i < 100; i++) f(i);
    for (const v of values) for (let i = 0; i < 2; i++) { let r; try { r = show(f(v)) } catch (e) { r = e.name } if (i) s += ' ' + r }
    out.push(s);
  }
  for (let i = 0; i < 400; i++) x.i64(5n);
  out.push(show(x.i64(-5n)), show(often(x.two, 1)));
  const attempt = f => { try { return show(f()) } catch (e) { return e.name + ': ' + e.message } };
  const few = () => x.div(), throws = () => x.call(60), objects = () => x.call(61), deep = () => x.call(7), runaway = () => x.rec(1e8);
  for (const f of [few, throws, objects, deep, runaway]) { let r; for (let i = 0; i < 60; i++) r = attempt(f); out.push(r) }
  const grown = () => { const b = x.mem.buffer, r = x.grow(1); return [r, b.byteLength, x.mem.buffer.byteLength] };
  for (let i = 0; i < 25; i++) { const r = grown(); if (i % 8 == 0 || i > 18) out.push('grow ' + r) }
  return out;
}`, wasmCallsBytes, []string{
		"none undefined",
		"extra 399",
		"count 400",
		"mix 1717986918640.0098",
		"div 393245",
		"call 10520",
		"rec 79800",
		"loop -573923932",
		"thrown 219600",
		"trap 80328",
		"i32 0 0 1 -1 -2147483648 5 2147483647 0 0 0 4096 0 0 0 0 1 16777217 12 16 0 1 0 0 3 0 TypeError TypeError",
		"f32 0 -0 1.899999976158142 -1.899999976158142 2147483648 4294967296 -2147483648 9007199254740992 9223372036854776000 -9223372036854776000 18446744073709552000 Infinity NaN Infinity -Infinity 1.100000023841858 16777216 12 16 NaN 1 0 NaN 3.5 0 TypeError TypeError",
		"f64 0 -0 1.9 -1.9 2147483648 4294967301 -2147483649 9007199254740992 9223372036854776000 -9223372036854776000 18446744073709556000 1e+300 NaN Infinity -Infinity 1.1 16777217 12 16 NaN 1 0 NaN 3.5 0 TypeError TypeError",
		"-5n",
		"[1,2]",
		"RuntimeError: divide by zero",
		"RangeError: sixty",
		"100",
		"48",
		"RangeError: Maximum call stack size exceeded",
		"grow 1,0,131072",
		"grow 9,0,655360",
		"grow 17,0,1179648",
		"grow -1,1310720,1310720",
		"grow -1,1310720,1310720",
		"grow -1,1310720,1310720",
		"grow -1,1310720,1310720",
		"grow -1,1310720,1310720",
		"grow -1,1310720,1310720",
	})
}

// TestWebAssemblyNumbers has compiled JavaScript call functions whose results
// are NaNs of all kinds of bits, which must not become another value (nan64,
// nan32: -1 less the argument, reinterpreted), and one that uses all the
// registers there are for floats (many: a loop on sixteen f64 locals).
func TestWebAssemblyNumbers(t *testing.T) {
	expectLines(t, `(bytes) => {
  const x = new WebAssembly.Instance(new WebAssembly.Module(bytes)).exports;
  const bad = [];
  const check = (what, i, v) => { if (typeof v !== 'number' || v === v) bad.push(what + ' ' + i + ' ' + typeof v) };
  for (let i = 0; i < 4000; i++) { check('nan64', i, x.nan64(i % 80)); check('nan32', i, x.nan32(i % 80)) }
  let sum = 0;
  for (let i = 0; i < 400; i++) { const v = i + .25; sum = sum * .5 + x.many(v) - v * 1088 + i }
  return [bad.length, bad.slice(0, 4).join(), sum];
}`, "Uint8Array.from(atob('"+wasmNumbers+"'), c => c.charCodeAt(0))", []string{"0", "", "24691"})
}

const wasmNumbers = "AGFzbQEAAAABCwJgAXwBfGABfAF9AwQDAAEABxgDBW5hbjY0AAAFbmFuMzIAAQRtYW55AAIKrgMDCgBCfyAA/Ad9vwsKAEF/IAD8A2u+C5UDAgF/EHwgAEQAAAAAAADwP6IhAiAARAAAAAAAAABAoiEDIABEAAAAAAAACECiIQQgAEQAAAAAAAAQQKIhBSAARAAAAAAAABRAoiEGIABEAAAAAAAAGECiIQcgAEQAAAAAAAAcQKIhCCAARAAAAAAAACBAoiEJIABEAAAAAAAAIkCiIQogAEQAAAAAAAAkQKIhCyAARAAAAAAAACZAoiEMIABEAAAAAAAAKECiIQ0gAEQAAAAAAAAqQKIhDiAARAAAAAAAACxAoiEPIABEAAAAAAAALkCiIRAgAEQAAAAAAAAwQKIhEUEDIQEDQCACIAOgIQIgAyAEoCEDIAQgBaAhBCAFIAagIQUgBiAHoCEGIAcgCKAhByAIIAmgIQggCSAKoCEJIAogC6AhCiALIAygIQsgDCANoCEMIA0gDqAhDSAOIA+gIQ4gDyAQoCEPIBAgEaAhECARIAKgIREgAUEBayIBDQALIAIgA6AgBKAgBaAgBqAgB6AgCKAgCaAgCqAgC6AgDKAgDaAgDqAgD6AgEKAgEaALAFsEbmFtZQJMAQIRAQFuAgJ2MAMCdjEEAnYyBQJ2MwYCdjQHAnY1CAJ2NgkCdjcKAnY4CwJ2OQwDdjEwDQN2MTEOA3YxMg8DdjEzEAN2MTQRA3YxNQMGAQIBAAFs"
