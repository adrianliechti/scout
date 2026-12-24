package js

import (
	"os"
	"strings"
	"testing"
)

// Promises that nothing was changed about take shorter ways, which must not
// be told from the long ones by the order of the jobs.
func TestPromiseOrder(t *testing.T) {
	const src = `
var log = [];
var tick = (name, n) => { let p = Promise.resolve(); for (let i = 0; i < n; i++) p = p.then(() => { log.push(name + i); }); };
tick('t', 8);
class Sub extends Promise {}
(async () => { await 1; log.push('await value'); })();
(async () => { await {}; log.push('await object'); })();
(async () => { await Promise.resolve(); log.push('await promise'); })();
(async () => { await new Sub(r => r()); log.push('await subclass'); })();
(async () => { await { then(r) { r(); } }; log.push('await thenable'); })();
(async () => { try { await { get then() { throw 1; } }; } catch { log.push('await thrower'); } })();
(async () => { try { await Promise.reject(1); } catch { log.push('await rejected'); } })();
(async () => Promise.resolve())().then(() => log.push('returned promise'));
(async () => ({ then(r) { r(); } }))().then(() => log.push('returned thenable'));
new Promise(r => r(Promise.reject(1))).catch(() => log.push('followed rejection'));
new Promise(r => r(new Sub(r => r()))).then(() => log.push('followed subclass'));
Promise.all([1, Promise.resolve(2), { then(r) { r(3); } }]).then(v => log.push('all ' + v));
Promise.race([new Promise(() => {}), 2]).then(v => log.push('race ' + v));
Promise.any([Promise.reject(1), 2]).then(v => log.push('any ' + v));
Promise.allSettled([Promise.reject(1), 2]).then(v => log.push('allSettled ' + v.map(x => x.status)));
Promise.resolve(1).finally(() => {}).then(() => log.push('finally'));
(async () => { for await (const x of (async function* () { yield 1; yield Promise.resolve(2); })()) log.push('gen ' + x); })();
`
	run := func(change string) string {
		rt := New()
		fast := 0
		if rt.plainPromise(rt.newPromiseObject(nil)) {
			fast++
		}
		if _, err := rt.RunScript("change", change); err != nil {
			t.Fatal(err)
		}
		if rt.plainPromise(rt.newPromiseObject(nil)) {
			fast++
		}
		if want := map[bool]int{true: 2, false: 1}[change == ""]; fast != want {
			t.Errorf("after %q the short ways are taken %d times, want %d", change, fast, want)
		}
		if _, err := rt.RunScript("test", src); err != nil {
			t.Fatal(err)
		}
		v, err := rt.RunScript("log", "log.join()")
		if err != nil {
			t.Fatal(err)
		}
		return v.String()
	}
	want := run("Promise.prototype.then = (old => function then(f, g) { return old.call(this, f, g); })(Promise.prototype.then)")
	if got := run(""); got != want {
		t.Errorf("order\n%s, want\n%s", got, want)
	}
	// (that of V8)
	const v8 = `t0,await value,await object,await promise,await thrower,await rejected,t1,await thenable,returned thenable,race 2,any 2,allSettled rejected,fulfilled,gen 1,t2,await subclass,returned promise,followed rejection,followed subclass,all 1,2,3,t3,finally,gen 2,t4,t5,t6,t7`
	if want != v8 {
		t.Errorf("order\n%s, want V8's\n%s", want, v8)
	}
}

// TestPromisesLikeV8 compares promises, most of which nobody could tell from
// those of the long ways, with V8's.
func TestPromisesLikeV8(t *testing.T) {
	src, err := os.ReadFile("testdata/promises.js")
	if err != nil {
		t.Fatal(err)
	}
	txt, err := os.ReadFile("testdata/promises.txt")
	if err != nil {
		t.Fatal(err)
	}
	rt := New()
	if _, err := rt.RunScript("promises", string(src)); err != nil {
		t.Fatal(err)
	}
	v, err := rt.RunScript("log", `log.join("\n")`)
	if err != nil {
		t.Fatal(err)
	}
	got, want := strings.Split(v.String(), "\n"), strings.Split(strings.TrimSuffix(string(txt), "\n"), "\n")
	for i := range max(len(got), len(want)) {
		if g, w := append(got, make([]string, len(want))...)[i], append(want, make([]string, len(got))...)[i]; g != w {
			t.Fatalf("line %d: %s\nV8: %s", i+1, g, w)
		}
	}
}
