package js

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/scout/js/parser"
)

// TestAtomOperands compiles scripts with the atoms of two runtimes: the code
// differs where atomOperand says, and nowhere else.
func TestAtomOperands(t *testing.T) {
	compile := func(src string, first int) *funcCode {
		at := newAtomTable()
		for range first {
			at.entries = append(at.entries, atomEntry{str: emptyString})
		}
		prog, err := parser.Parse(src, parser.Options{File: "a.js"})
		if err != nil {
			t.Fatal(err)
		}
		fc, err := newCompiler(&Runtime{atoms: at}, prog, &sourceInfo{file: "a.js", src: src}).compileProgram(progScript, nil)
		if err != nil {
			t.Fatal(err)
		}
		return fc
	}
	seen := map[Op]bool{}
	var compare func(name string, a, b *funcCode)
	compare = func(name string, a, b *funcCode) {
		if len(a.code) != len(b.code) || len(a.funcs) != len(b.funcs) {
			t.Fatalf("%s: %s was compiled in another way", name, a.name)
		}
		for i, x := range a.code {
			y := b.code[i]
			which, ok := atomOperand(x.op)
			switch {
			case ok && which == atomInA && x.a != y.a:
				x.a = y.a
				seen[x.op] = true
			case ok && which != atomInA && x.b != y.b:
				x.b = y.b
				seen[x.op] = true
			}
			if x != y {
				t.Errorf("%s: %s at %d: %v or %v", name, x.op, i, a.code[i], y)
			}
		}
		for i, f := range a.funcs {
			compare(name, f, b.funcs[i])
		}
	}
	all := `
try { lexA; let lexA = 1; lexA = 2; (() => { lexB; lexB = 1 }); let lexB; (() => () => { lexC = lexC }); let lexC } catch {}
try { (() => cellA)(); cellA; cellA = 1; let cellA } catch {}
globalA = typeof globalB; delete globalC;
const constA = 1; try { constA = 2 } catch {}
with ({}) { withA; withB = 1; withC(); delete withD; typeof withE }
var o = { fieldA: 1, methodA() { return super.superA + super.superB() }, get ['x' + 1]() {}, fieldB };
o.fieldC; o.fieldD(); o.fieldE = 1; delete o.fieldF; o.fieldG++;
class A { #privA = 1; #privB() {} static fieldH = 2; methodB() { this.#privA; this.#privB(); for (const x of listA) {} } }
calleeA(1); new calleeB(1); calleeC(...listB); [...listC]; var [p, q] = listD;
function direct() { eval('var evalA'); evalA; evalB = 1 }
function sloppy() { let k = 1; eval('k'); { function inner() {} } }
eval('var evalC; function evalD() {}')`
	compare("all", compile(all, 0), compile(all, 3000))
	files, _ := filepath.Glob("testdata/*.js")
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parser.Parse(string(src), parser.Options{}); err != nil {
			continue // (a module)
		}
		compare(f, compile(string(src), 0), compile(string(src), 3000))
	}
	for op := range OpLast {
		// (only an eval declares variables in an object)
		if _, ok := atomOperand(op); ok && !seen[op] && op != OpDefineVarObj {
			t.Errorf("%s: not in any of the scripts", op)
		}
	}
}

const imageScript = `
var made = 0
function counter(start) {
	let n = start
	return { next() { return ++n }, get value() { return n }, "a name": 1, [Symbol.toStringTag]: "Counter" }
}
class Base { #id = ++made; get id() { return this.#id } static make(...args) { return new this(...args) } }
class Derived extends Base { constructor(a, b = a) { super(); this.sum = a + b } toString() { return ` + "`${this.id}:${this.sum}:${super.id}`" + ` } }
function tag(parts, ...rest) { return parts.raw.join("|") + rest.length }
function site() { return tag` + "`one\\n${1}two${2}`" + ` }
function text(s) { return s.replace(/(?<first>\w)(\w*)/gu, (m, a, b) => b + a) + "ünïcode ✓".length }
function fails() { undefinedFunction() }
function never() { return { a: function () { return () => notCalled } } }
function used() {
	const c = counter(5)
	c.next()
	const { value, ["a name"]: name } = c
	let trace
	try { fails() } catch (e) { trace = e.stack }
	return [value, name, String(c), String(Derived.make(1)), String(new Derived(2, 3)), site(), text("hello wörld"), trace].join("\n")
}
used()`

// TestCodeImage: from the third time on, further runtimes take over the code
// of a script.
func TestCodeImage(t *testing.T) {
	defer func(l, s int) { lazyMin, lazyScriptMin = l, s }(lazyMin, lazyScriptMin)
	lazyMin, lazyScriptMin = 0, 0
	url := fmt.Sprintf("https://image.test/%d.js", made) // (images outlast the test)
	src := imageScript + "//" + strings.Repeat("x", codeCacheMin)
	run := func() (code func(name string) *funcCode, result string) {
		r := New()
		// (the atoms are others each time)
		for i := range made {
			r.atoms.internGo(fmt.Sprint("other", made, i))
		}
		made += 7
		v, err := r.RunScript(url, src)
		if err != nil {
			t.Fatal(err)
		}
		return func(name string) *funcCode {
			f, err := r.Global().Get(name)
			if err != nil {
				t.Fatal(err)
			}
			return f.obj().internal().(*closure).code
		}, v.String()
	}
	first, want := run()
	if !strings.Contains(want, "at fails ("+url+":") {
		t.Errorf("got %s", want)
	}
	second, got := run()
	if got != want {
		t.Errorf("second time: %s\nwant %s", got, want)
	}
	if first("used").img != nil && !imageAlways || second("used").img == nil {
		t.Error("the second time makes the image")
	}
	third, got := run()
	if got != want {
		t.Errorf("from the image: %s\nwant %s", got, want)
	}
	for name, called := range map[string]bool{"used": true, "text": true, "never": false} {
		if f := third(name); f.img != second(name).img {
			t.Errorf("%s was compiled the third time", name)
		} else if in := f.img.full.Load() != nil; in != called {
			t.Errorf("%s: called is %v, is in the image: %v", name, called, in)
		}
	}
}

// made is how many atoms the next runtime of TestCodeImage has of its own.
var made = 1

// TestCodeImageParallel has runtimes make and use an image at the same time.
func TestCodeImageParallel(t *testing.T) {
	defer func(l, s int) { lazyMin, lazyScriptMin = l, s }(lazyMin, lazyScriptMin)
	lazyMin, lazyScriptMin = 0, 0
	for i := range 5 {
		src := fmt.Sprintf("var run = %d;%s//%s", i, imageScript, strings.Repeat("x", codeCacheMin))
		mod := imageScript + fmt.Sprintf(";export const run = %d;export default used//%s", i, strings.Repeat("x", codeCacheMin))
		var wg sync.WaitGroup
		results := make([]string, 8)
		for j := range results {
			wg.Go(func() {
				r := New()
				for k := range j * 10 {
					r.atoms.internGo(fmt.Sprint("own", j, k))
				}
				v, err := r.RunScript("https://image.test/p.js", src)
				if err != nil {
					t.Error(err)
					return
				}
				r.Realm().LoadModule("https://image.test/p.mjs", mod, func(ns *Object, err error) {
					if err != nil {
						t.Error(err)
						return
					}
					r.Global().Set("ns", objVal(ns))
				})
				r.RunJobs()
				w, err := r.RunScript("", "ns.run + ns.default()")
				if err != nil {
					t.Error(err)
					return
				}
				results[j] = v.String() + w.String()
			})
		}
		wg.Wait()
		for j, s := range results {
			if s != results[0] || s == "" {
				t.Errorf("runtime %d: %s\nwant %s", j, s, results[0])
			}
		}
	}
}

// TestCodeImageNames: a name that all runtimes made from now on have in common
// has still another atom in one that met it before.
func TestCodeImageNames(t *testing.T) {
	defer func(l, s int) { lazyMin, lazyScriptMin = l, s }(lazyMin, lazyScriptMin)
	lazyMin, lazyScriptMin = 0, 0
	name := fmt.Sprint("name", rand.Uint64())
	old := New()
	if err := old.Global().Set(name, StringValue("of the page")); err != nil {
		t.Fatal(err)
	}
	ShareNames(name)
	src := fmt.Sprintf("function get() { return typeof %s == 'undefined' ? 'none' : %[1]s } get() //%s", name, strings.Repeat("x", codeCacheMin))
	for i, r := range []*Runtime{New(), New(), New(), old} {
		want := "none"
		if r == old {
			want = "of the page"
		}
		if v, err := r.RunScript("https://image.test/"+name, src); err != nil || v.String() != want {
			t.Errorf("runtime %d: %v, %v, want %s", i, v, err, want)
		}
	}
}

func TestScriptImagesLimit(t *testing.T) {
	var im scriptImages
	texts := make([]string, 6)
	key := func(i int) imageKey { return imageKey{codeKey{file: fmt.Sprint(i)}, 1} }
	for i := range texts {
		texts[i] = strings.Repeat(fmt.Sprint(i), imagesKept/4)
		if x, again := im.find(key(i), texts[i]); x != nil || again {
			t.Fatal("a new script was seen before")
		}
		if _, again := im.find(key(i), texts[i]); !again {
			t.Fatal("a script was not seen before")
		}
		im.add(&scriptImage{key: key(i), src: texts[i]})
		im.find(key(0), texts[0]) // (in use)
	}
	for i := range texts {
		if x, _ := im.find(key(i), texts[i]); (x != nil) != (i == 0 || i >= 3) {
			t.Errorf("script %d: kept is %v", i, x != nil)
		}
	}
	if im.size != imagesKept || len(im.used) != 4 || len(im.m) != 4 {
		t.Errorf("%d bytes, %d and %d scripts", im.size, len(im.used), len(im.m))
	}
	if x, again := im.find(key(0), texts[1]); x != nil || again {
		t.Error("another text has the image")
	}
}
