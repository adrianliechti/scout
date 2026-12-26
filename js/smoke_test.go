package js

import "testing"

func runJS(t *testing.T, src string) string {
	t.Helper()
	return runJSIn(t, New(), src)
}

func runJSIn(t *testing.T, r *Runtime, src string) string {
	t.Helper()
	v, err := r.RunScript("test.js", src)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	return r.toString(v).String()
}

func TestSmoke(t *testing.T) {
	cases := []struct{ src, want string }{
		{"1+2", "3"},
		{"var a = 10; a * 2", "20"},
		{"function f(x) { return x + 1 } f(41)", "42"},
		{"let s = 0; for (let i = 0; i < 10; i++) s += i; s", "45"},
		{"[1,2,3].map(x => x * 2).join()", "2,4,6"},
		{"'abc'.toUpperCase()", "ABC"},
		{"JSON.stringify({a:[1,{b:2}]})", `{"a":[1,{"b":2}]}`},
		{"class A { #x = 1; get x() { return this.#x } } new A().x", "1"},
		{"/(b+)c/.exec('abbbc')[1]", "bbb"},
		{"try { null.x } catch (e) { e instanceof TypeError }", "true"},
		{"function* g() { yield 1; yield 2 } [...g()].join()", "1,2"},
		{"new Map([[1,2]]).get(1)", "2"},
		{"typeof Symbol.iterator", "symbol"},
		{"`a${1+1}b`", "a2b"},
		{"let {a, ...b} = {a:1, c:2, d:3}; Object.keys(b).join()", "c,d"},
		{"new Date(0).toISOString()", "1970-01-01T00:00:00.000Z"},
		{"(0.1).toFixed(20)", "0.10000000000000000555"},
		{"[3,1,2].sort().join()", "1,2,3"},
		{"new Uint8Array([1,2,300]).join()", "1,2,44"},
		{"'a-b-c'.split('-').length", "3"},
		{"'x'.padStart(3, 'ab')", "abx"},
		// a lexical declaration named arguments replaces the arguments object
		{"function f() { const arguments = [1, 2]; return arguments.length } f(7)", "2"},
		{"function f(a) { let arguments = a * 2; return arguments } f(4)", "8"},
		{"function f() { { let arguments = 1 } return arguments.length } f(1, 2, 3)", "3"},
	}
	for _, c := range cases {
		got := runJS(t, c.src)
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.src, got, c.want)
		}
	}
}
