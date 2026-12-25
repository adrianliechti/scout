package js

import "testing"

func TestRandomStatePerRealm(t *testing.T) {
	r := New()
	r.randState = 7
	other := r.NewRealm()
	if _, err := other.RunScript("r.js", "Math.random()"); err != nil {
		t.Fatal(err)
	}
	if r.randState != 7 || other.randState == 0 {
		t.Fatal("Math.random did not use the other realm's own sequence")
	}
}

// TestArraysOfRealms has two realms use the same builtin written in
// JavaScript: each makes arrays of its own.
func TestArraysOfRealms(t *testing.T) {
	r := New()
	v, err := r.NewRealm().RunScript("a.js", `[[1].map(x => x) instanceof Array, Array.prototype.map]`)
	if err != nil {
		t.Fatal(err)
	}
	r.Global().Set("theirs", v)
	v, err = r.RunScript("b.js", `
const f = theirs[1], made = f.call([1, 2], x => x + 1), of = f.call(theirs, x => x), ours = [1].map.call(theirs, x => x);
let mine; try { f.call([1], 5); } catch (e) { mine = e instanceof TypeError; }
[theirs[0], f === Array.prototype.map, made instanceof Array, of instanceof Array, ours instanceof Array, mine].join()`)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.String(); got != "true,false,false,false,true,false" {
		t.Error(got)
	}
}
