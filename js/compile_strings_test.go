package js

import (
	"strings"
	"testing"

	"github.com/adrianliechti/scout/js/parser"
)

// The runtime and shared compilers must agree on numeric property names,
// code points and isolated UTF-16 surrogates even when a name is repeated.
func TestCompiledPropertyStrings(t *testing.T) {
	const src = `(function () {
		const o = {"":0, 0:1, "01":2, 2147483647:3, "2147483648":4, 4294967294:5, "4294967295":6,
			"é":7, "\uD800":8, "\uD83D\uDE00":9, "\uFFFD":10, "\uDC00":11};
		o.\u00E9++
		const keys = ["", "0", "01", "2147483647", "2147483648", "4294967294", "4294967295",
			"\u00e9", "\ud800", "😀", "�", "\udc00"]
		return [keys.map(k=>o[k]).join(),Object.keys(o).length,
			"😀"==="\uD83D\uDE00","z"===/z/.source,/z/i.test("Z"),/Z/.test("z")].join("|")
	})()`
	const want = "0,1,2,3,4,5,6,8,8,9,10,11|12|true|true|true|false"
	re := New().Realm()
	if got := mustRun(t, re, src).String(); got != want {
		t.Fatalf("runtime got %q", got)
	}
	script, err := Compile("keys.js", src)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		got, err := New().RunCompiled(script)
		if err != nil || got.String() != want {
			t.Fatalf("shared got %v (%v)", got, err)
		}
	}
}

// Compile an already parsed script so that repeated keys and values are
// measured separately from parsing and the script cache.
func BenchmarkCompileRepeatedStrings(b *testing.B) {
	const stmt = `o.title="item"; o.name="item"; o["é"]="🍀"; o[1]=o.title;`
	si := &sourceInfo{src: strings.Repeat(stmt, 128)}
	prog, err := parser.Parse(si.src, parser.Options{})
	if err != nil {
		b.Fatal(err)
	}
	r := New()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := newCompiler(r, prog, si).compileProgram(progScript, nil); err != nil {
			b.Fatal(err)
		}
	}
}
