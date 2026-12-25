package js

import "testing"

// TestRegExpFastAfterGetters checks that reading RegExp.lastMatch and the like
// often, as lexers do, leaves RegExp as it was for the fast paths: only what
// a script changes may turn them off.
func TestRegExpFastAfterGetters(t *testing.T) {
	const read = `for (var i = 0, s = ''; i < 500; i++) { /b+/.test('abbc'); s = RegExp.lastMatch + RegExp.rightContext + RegExp.$1 + RegExp.prototype.global + RegExp[Symbol.species].name; } s`
	for _, c := range []struct {
		src         string
		fast, split bool
	}{
		{``, true, true},
		{read, true, true},
		{read + `; Object.defineProperty(RegExp, 'x', { get() { return 1 } }); RegExp.x`, true, false}, // (which only split looks at)
		{read + `; RegExp.prototype.exec = function () { return null }`, false, true},
		{read + `; RegExp.prototype.x = 1`, false, true},
	} {
		rt := New()
		if _, err := rt.RunScript("test.js", c.src+`; var re = /x/`); err != nil {
			t.Fatal(err)
		}
		v, err := rt.RunScript("test.js", `re`)
		if err != nil {
			t.Fatal(err)
		}
		if got := rt.fastRegExp(v.obj()) != nil; got != c.fast {
			t.Errorf("%q: fast paths %v, want %v", c.src, got, c.fast)
		}
		if got := rt.plainRegExpCtor(); got != c.split {
			t.Errorf("%q: constructor as it was: %v, want %v", c.src, got, c.split)
		}
	}
}

func TestLegacyRegExpReadOnly(t *testing.T) {
	got := mustRun(t, New().Realm(), `
		/(b)/.test("abc");
		for (const k of ["$1", "$9", "$&", "lastMatch", "lastParen", "leftContext", "rightContext"]) {
			if (Object.getOwnPropertyDescriptor(RegExp, k).set !== undefined ||
				Reflect.set(RegExp, k, "changed")) throw Error(k);
		}
		RegExp.input = "input";
		[RegExp.$_, RegExp.$1, RegExp.leftContext, RegExp.rightContext].join(",")
	`)
	if got.String() != "input,b,a,c" {
		t.Fatal(got)
	}
}
