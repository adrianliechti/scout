package js

import (
	"strings"
	"testing"
)

func TestLazyGroup(t *testing.T) {
	const all = Writable | Enumerable | Configurable
	// realm returns a runtime whose global object has the group's
	// properties: data, acc (an accessor), over (over a plain value), wrap
	// (over an accessor), and Proto.prototype.m.
	realm := func(t *testing.T) (*Runtime, *LazyGroup, *int) {
		t.Helper()
		r := New()
		if _, err := r.Realm().RunScript("", `
			class Proto {}
			globalThis.Proto = Proto;
			var over = 'old';
			Object.defineProperty(globalThis, 'wrap', { get() { return 1; }, set(v) { globalThis.wrapSet = v; }, configurable: true });
		`); err != nil {
			t.Fatal(err)
		}
		re, builds := r.Realm(), new(int)
		g := re.NewLazyGroup(func() {
			*builds++
			if _, err := re.RunScript("", `
				if ('data' in globalThis || Object.hasOwn(globalThis, 'acc')) throw new Error('found its own property');
				if (typeof Object.getOwnPropertyDescriptor(globalThis, 'data') !== 'undefined' || globalThis.never !== undefined) throw new Error('read its own property');
				if (over !== 'old') throw new Error('over is ' + over);
				globalThis.data = { made: true };
				Object.defineProperty(globalThis, 'acc', { get() { return 'got'; }, set(v) { globalThis.accSet = v; } });
				Object.defineProperty(globalThis, 'over', { value: over + '!' });
				const { get } = Object.getOwnPropertyDescriptor(globalThis, 'wrap');
				Object.defineProperty(globalThis, 'wrap', { get() { return get() + 1; } });
				Object.assign(Proto.prototype, { m() { return 'm'; } });
			`); err != nil {
				t.Error(err)
			}
		})
		w := r.Global()
		proto, _ := w.OwnData("Proto")
		pp, _ := proto.Object().OwnData("prototype")
		g.Add(w, r.Atom("data"), false, Writable|Configurable)
		g.Add(w, r.Atom("acc"), true, Enumerable|Configurable)
		g.Add(w, r.Atom("over"), false, all)
		g.Add(w, r.Atom("wrap"), true, Configurable)
		g.Add(w, r.Atom("never"), false, all)
		g.Add(pp.Object(), r.Atom("m"), false, all)
		return r, g, builds
	}
	for _, tc := range []struct {
		name, src, want string
		builds          int
	}{
		{"list", `'data' in globalThis && Object.hasOwn(globalThis, 'acc') && Object.keys(globalThis).includes('acc') && !Object.keys(globalThis).includes('data')`, "true", 0},
		{"read data", `data.made`, "true", 1},
		{"read through typeof", `typeof data`, "object", 1},
		{"read accessor", `acc`, "got", 1},
		{"set accessor", `acc = 5; accSet`, "5", 1},
		{"inherited", `new Proto().m()`, "m", 1},
		{"over a value", `over`, "old!", 1},
		{"over an accessor", `wrap = 3; [wrap, wrapSet]`, "2,3", 1},
		{"never defined", `[typeof never, 'never' in globalThis]`, "undefined,true", 1},
		{"attributes", `const d = Object.getOwnPropertyDescriptor(globalThis, 'data'), a = Object.getOwnPropertyDescriptor(globalThis, 'acc');
			[d.writable, d.enumerable, d.configurable, typeof a.get, typeof a.set, a.enumerable].join()`, "true,false,true,function,function,true", 1},
		{"replaced first", `data = 1; [data, acc, data]`, "1,got,1", 1},
		{"deleted first", `delete globalThis.data; [acc, 'data' in globalThis]`, "got,false", 1},
		{"redefined first", `Object.defineProperty(globalThis, 'acc', { value: 7 }); [acc, data.made, acc]`, "7,true,7", 1},
		{"in a loop", `let n = 0; for (let i = 0; i < 100; i++) n += acc.length + new Proto().m().length; n`, "400", 1},
		{"frozen first", `Object.freeze(Proto.prototype); new Proto().m()`, "m", 1},
		{"near the stack's end", `let r; (function f() { try { f(); } catch (e) { r ??= typeof data; } })(); r`, "object", 1},
		{"spread", `Object.keys({ ...globalThis }).filter((k) => ['acc', 'data', 'over'].includes(k)).join()`, "over,acc", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, g, builds := realm(t)
			v, err := r.Realm().RunScript("", "String((() => {"+ret(tc.src)+"})())")
			if err != nil {
				t.Fatal(err)
			}
			if got := v.String(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if *builds != tc.builds || g.Built() != (tc.builds > 0) {
				t.Errorf("built %d times, want %d", *builds, tc.builds)
			}
			if o := g.Global("data").Object(); o == nil {
				t.Error("Global lost the group's value")
			} else if made, _ := o.OwnData("made"); !made.Truthy() {
				t.Error("Global gives another object")
			}
		})
	}

	t.Run("interrupt", func(t *testing.T) {
		r, g, _ := realm(t)
		r.Interrupt("stop")
		if v := g.Global("data"); v.Object() == nil {
			t.Fatal("interrupted while building")
		}
		if _, err := r.Realm().RunScript("", `for (;;) {}`); err == nil || !strings.Contains(err.Error(), "stop") {
			t.Fatalf("the interrupt got lost: %v", err)
		}
	})

	t.Run("one group uses another", func(t *testing.T) {
		r, _, _ := realm(t)
		re := r.Realm()
		g2 := re.NewLazyGroup(func() {
			if _, err := re.RunScript("", `globalThis.second = data.made + acc`); err != nil {
				t.Error(err)
			}
		})
		g2.Add(r.Global(), r.Atom("second"), false, all)
		if v, err := r.Realm().RunScript("", `second`); err != nil || v.String() != "truegot" {
			t.Fatal(v, err)
		}
	})
}

// ret makes the last expression of src a return statement.
func ret(src string) string {
	i := strings.LastIndex(src, "; ") + 1
	if j := strings.LastIndex(src, "\n"); j >= i {
		i = j + 1
	}
	return src[:i] + " return " + strings.TrimSpace(src[i:])
}

type testMaker struct{ made *int }

func (m testMaker) MakeAccessor() (get, set Func) {
	*m.made++
	return func(call *Call) (Value, error) { return call.This().Object().Get("_x") },
		func(call *Call) (Value, error) { return Undefined, call.This().Object().Set("_x", call.Arg(0)) }
}

// A lazy getter's functions are made once, when a script first needs one,
// also for an object that shares them.
func TestLazyGetter(t *testing.T) {
	r := New()
	re := r.Realm()
	made := 0
	o, twin := re.NewObject(), re.NewObject()
	o.DefineLazyGetter("x", testMaker{&made}, Enumerable|Configurable)
	if !twin.ShareAccessor(o, r.Atom("x")) || twin.ShareAccessor(o, r.Atom("y")) {
		t.Error("ShareAccessor")
	}
	_ = re.Global().Set("o", o.Value())
	_ = re.Global().Set("twin", twin.Value())
	for _, tc := range []struct {
		src, want string
		made      int
	}{
		{"[Object.keys(o), 'x' in o, Object.hasOwn(o, 'x'), JSON.stringify(Object.keys(twin))].join()", `x,true,true,["x"]`, 0},
		{"o.x = 5; o.x", "5", 1},
		{"twin.x = 6; [o.x, twin.x].join()", "5,6", 1},
		{"const d = Object.getOwnPropertyDescriptor(o, 'x'); [d.get.name, d.get.length, d.set.name, d.set.length, d.get === Object.getOwnPropertyDescriptor(o, 'x').get, d.get === Object.getOwnPropertyDescriptor(twin, 'x').get].join()", "get x,0,set x,1,true,true", 1},
	} {
		v, err := re.RunScript("", tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if got := v.String(); got != tc.want || made != tc.made {
			t.Errorf("%s\n= %s (made %d times), want %s (%d)", tc.src, got, made, tc.want, tc.made)
		}
	}
}
