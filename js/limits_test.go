package js

import "testing"

// Deep event handlers can run on every pointer move. Reuse their empty
// frames without retaining functions, receivers or oversized buffers.
func TestDeepTaskFrameReuse(t *testing.T) {
	r := New()
	if _, err := r.Eval("", "function walk(n) { return n ? 1 + walk(n-1) : 0 }"); err != nil {
		t.Fatal(err)
	}
	var first *frame
	for range 2 {
		if got, err := r.Eval("", "walk(600)"); err != nil || got.String() != "600" {
			t.Fatalf("deep call returned %v, %v", got, err)
		}
		if len(r.framePool) <= 256 {
			t.Fatal("discarded the frame pool")
		}
		if first != nil && first != r.framePool[256] {
			t.Fatal("reallocated pooled frame")
		}
		first = r.framePool[256]
		for _, fr := range r.framePool {
			if fr.fnObj != nil || fr.clo != nil || fr.inst != nil || fr.code != nil || fr.args != nil || fr.this != Undefined {
				t.Fatal("frame retained a call across tasks")
			}
		}
	}
	first.buf = make([]Value, 256<<10)
	r.wipeStacks()
	if first.buf != nil || !first.pooled {
		t.Fatal("expected an empty pooled frame after a large allocation")
	}
}

// Strings longer than V8's String::kMaxLength throw RangeError (as in
// Chrome) instead of running the process out of memory, and typed arrays
// copy bytes, not a Value per element (a 2 GiB set() needed 48 GiB).
func TestMemoryLimits(t *testing.T) {
	cases := []struct{ src, want string }{
		{`try { '\xe9'.repeat(2 ** 30); 'no' } catch (e) { e.name }`, "RangeError"},
		{`try { let s = 'x'; for (let i = 0; i < 40; i++) s += s; 'no' } catch (e) { e.name }`, "RangeError"},
		{`try { 'a'.concat('b'.repeat(2 ** 29 - 24)); 'no' } catch (e) { e.name }`, "RangeError"},
		{`try { ''.padEnd(2 ** 29); 'no' } catch (e) { e.name }`, "RangeError"},
		{`'a'.repeat(2 ** 29 - 24).length`, "536870888"},
		{`try { new Uint8Array({length: 2 ** 32}); 'no' } catch (e) { e.name }`, "RangeError"},
		// set() from a typed array: the same type copies bytes (overlapping
		// views like memmove), another converts each element
		{`const u = new Uint8Array([1, 2, 3, 4, 5, 6]); u.set(u.subarray(0, 4), 2); u.join()`, "1,2,1,2,3,4"},
		{`const u = new Uint8Array([1, 2, 3, 4, 5, 6]); u.subarray(0, 4).set(u.subarray(2)); u.join()`, "3,4,5,6,5,6"},
		{`const f = new Float32Array(4); f.set(new Uint8Array([1, 2, 3]), 1); f.join()`, "0,1,2,3"},
		{`const g = new Uint8Array(4); g.set(new Uint16Array([258, 772])); g.join()`, "2,4,0,0"},
		{`const b = new Uint8Array([1, 2, 3, 4]); const w = new Uint16Array(b.buffer, 0, 2); b.set(w); b.join()`, "1,3,3,4"},
		{`new Uint8Array({length: 3, 0: 7, 2: 300}).join()`, "7,0,44"},
	}
	for _, c := range cases {
		if got := runJS(t, c.src); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}

// A deep chain of proxies without traps forwards natively from proxy to
// target: past the stack limit it throws RangeError, as in Chrome, instead
// of overflowing Go's stack (a fatal error that ended the process).
func TestProxyRecursionLimit(t *testing.T) {
	chain := `let p = {x: 1}; for (let i = 0; i < 100000; i++) p = new Proxy(p, {});`
	for _, op := range []string{"p.x", "p.x = 2", "'x' in p", "delete p.x", "Object.keys(p)",
		"Object.getOwnPropertyDescriptor(p, 'x')", "Object.getPrototypeOf(p)", "Object.isExtensible(p)",
		"Object.defineProperty(p, 'y', {value: 1})", "Object.preventExtensions(p)", "Object.setPrototypeOf(p, null)"} {
		src := chain + ` try { ` + op + `; 'no' } catch (e) { e.name + ': ' + e.message }`
		if got := runJS(t, src); got != "RangeError: Maximum call stack size exceeded" {
			t.Errorf("%s = %q", op, got)
		}
	}
	// a callable chain too, and a short chain still works afterwards
	src := `let f = () => 7; for (let i = 0; i < 100000; i++) f = new Proxy(f, {});
try { f(); 'no' } catch (e) { e.name }`
	if got := runJS(t, src); got != "RangeError" {
		t.Errorf("call through a deep chain = %q", got)
	}
	src = `let q = {x: 5}; for (let i = 0; i < 50; i++) q = new Proxy(q, {}); q.x + Object.keys(q).length`
	if got := runJS(t, src); got != "6" {
		t.Errorf("a short chain = %q", got)
	}
}
