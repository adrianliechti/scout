package js

import (
	"fmt"
	"strings"
	"testing"
)

// TestFastFunc calls a host function with a FastFunc in all ways there are,
// interpreted and compiled: what that does not do gets to the function.
func TestFastFunc(t *testing.T) {
	for _, interpret := range []bool{true, false} {
		r := New()
		r.SetInterpret(interpret)
		var fast, slow []string
		f := r.Realm().NewFunction("set", 1, func(c *Call) (Value, error) {
			slow = append(slow, fmt.Sprint(c.Len(), c.Arg(0).String()))
			if c.Arg(0).IsString() {
				return Undefined, TypeError("no number")
			}
			return Str("slow"), nil
		})
		f.SetFast(func(this Value, args []Value) bool {
			if len(args) != 1 || !args[0].IsNumber() {
				return false
			}
			fast = append(fast, args[0].String())
			return true
		})
		if err := r.Realm().Global().Set("set", f.Value()); err != nil {
			t.Fatal(err)
		}
		v, err := r.RunScript("fast.js", `
			function one(x) { const a = x + 1; const r = set(x); return a + String(r) }
			let out = [];
			for (let i = 0; i < 100; i++) out.push(one(i));
			out = [out.every((s, i) => s === i + 1 + 'undefined')];
			out.push(set(1, 2), set(), set.call(null, 5), Reflect.apply(set, 1, [6]), set.apply(null, [7]), [8].map(x => set(x))[0]);
			try { one('x') } catch (e) { out.push(e.message, e.stack.split('\n')[1].trim().split(' ')[1]) }
			function deep() { try { return deep() + 0 } catch (e) { let s = ''; try { set(9) } catch (e) { s = e.name } return s } }
			deep(); out.join()`)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := v.String(), "true,slow,slow,,,,,no number,one"; got != want {
			t.Errorf("interpreted %v: got %q, want %q", interpret, got, want)
		}
		if len(fast) < 104 || strings.Join(fast[100:104], " ") != "5 6 7 8" {
			t.Errorf("interpreted %v: %d fast calls, the last %v", interpret, len(fast), fast[max(0, len(fast)-5):])
		}
		if len(slow) != 3 && len(slow) != 4 {
			t.Errorf("interpreted %v: slow calls: %q", interpret, slow)
		}
	}
}

func TestFloat32Bits(t *testing.T) {
	r := New()
	for src, want := range map[string]string{
		"new Float32Array([1, -2])":                  "[3f800000 c0000000] true",
		"new Float32Array([1, 2, 3]).subarray(1, 2)": "[40000000] true",
		"new Float32Array(0)":                        "[] false",
		"new Float64Array(1)":                        "[] false",
		"new Uint32Array(1)":                         "[] false",
		"[1]":                                        "[] false",
		"(() => { const a = new Float32Array(2); a.buffer.transfer(); return a })()":                                              "[] false",
		"(() => { const b = new ArrayBuffer(8, { maxByteLength: 16 }), a = new Float32Array(b, 4, 1); b.resize(4); return a })()": "[] false",
	} {
		v, err := r.RunScript("floats.js", src)
		if err != nil {
			t.Fatal(src, err)
		}
		bits, ok := v.Object().Float32Bits()
		if got := fmt.Sprintf("%x %v", bits, ok); got != want {
			t.Errorf("%s: got %s, want %s", src, got, want)
		}
	}
}
