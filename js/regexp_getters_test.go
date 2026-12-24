package js

import "testing"

// TestRegExpFastAfterGetters checks that reading RegExp.lastMatch and the like
// often, as lexers do, leaves RegExp as it was for the fast paths: only what
// a script changes may turn them off.
func TestRegExpFastAfterGetters(t *testing.T) {
	const read = `for (var i = 0, s = ''; i < 500; i++) { /b+/.test('abbc'); s = RegExp.lastMatch + RegExp.rightContext + RegExp.$1 + RegExp.prototype.global + RegExp[Symbol.species].name; } s`
	for _, c := range []struct {
		src  string
		fast bool
	}{
		{``, true},
		{read, true},
		{read + `; Object.defineProperty(RegExp, 'x', { get() { return 1 } }); RegExp.x`, false},
		{read + `; RegExp.prototype.exec = function () { return null }`, false},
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
	}
}
