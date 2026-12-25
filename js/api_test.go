package js

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type testNode struct {
	name     string
	text     string
	children []*testNode
}

var (
	tNodeClass, tElemClass, tListClass *Class
)

func init() {
	tNodeClass = NewClass(ClassSpec{
		Name: "Node",
		Methods: []Method{
			{Name: "appendChild", Length: 1, Fn: func(c *Call) (Value, error) {
				n, err := This[*testNode](c, tNodeClass)
				if err != nil {
					return Undefined, err
				}
				child, ok := HostOf[*testNode](c.Arg(0), tNodeClass)
				if !ok {
					return Undefined, TypeError("parameter 1 is not of type 'Node'")
				}
				n.children = append(n.children, child)
				return c.Arg(0), nil
			}},
			{Name: "fail", Fn: func(c *Call) (Value, error) {
				return Undefined, DOMException("NotFoundError", "nope")
			}},
			{Name: "goerr", Fn: func(c *Call) (Value, error) {
				return Undefined, errTest
			}},
		},
		Accessors: []Accessor{
			{Name: "textContent", Get: func(c *Call) (Value, error) {
				n, err := This[*testNode](c, tNodeClass)
				if err != nil {
					return Undefined, err
				}
				return Str(n.text), nil
			}, Set: func(c *Call) (Value, error) {
				n, err := This[*testNode](c, tNodeClass)
				if err != nil {
					return Undefined, err
				}
				n.text = c.String(0)
				return Undefined, nil
			}},
			{Name: "childCount", Get: func(c *Call) (Value, error) {
				n, err := This[*testNode](c, tNodeClass)
				if err != nil {
					return Undefined, err
				}
				return Int(int64(len(n.children))), nil
			}},
		},
		Constants: []Constant{{Name: "ELEMENT_NODE", Value: Int(1)}},
	})
	tElemClass = NewClass(ClassSpec{
		Name:   "Element",
		Parent: tNodeClass,
		Length: 1,
		Construct: func(c *Call) (Value, error) {
			return objVal(c.NewInstance(&testNode{name: c.OptString(0, "div")})), nil
		},
		Accessors: []Accessor{{Name: "tagName", Get: func(c *Call) (Value, error) {
			n, err := This[*testNode](c, tElemClass)
			if err != nil {
				return Undefined, err
			}
			return Str(strings.ToUpper(n.name)), nil
		}}},
	})
	tListClass = NewClass(ClassSpec{
		Name: "NodeList",
		Exotic: &Exotic{
			Len: func(o *Object) int { return len(o.Host().(*testNode).children) },
			Item: func(o *Object, i int) Value {
				return objVal(o.Runtime().CurrentRealm().NewInstance(tElemClass, o.Host().(*testNode).children[i]))
			},
			Named: func(o *Object, name string) (Value, bool) {
				for _, ch := range o.Host().(*testNode).children {
					if ch.name == name {
						return Str(ch.text), true
					}
				}
				return Undefined, false
			},
			Names: func(o *Object) []string {
				var s []string
				for _, ch := range o.Host().(*testNode).children {
					s = append(s, ch.name)
				}
				return s
			},
		},
		Accessors: []Accessor{{Name: "length", Get: func(c *Call) (Value, error) {
			n, err := This[*testNode](c, tListClass)
			if err != nil {
				return Undefined, err
			}
			return Int(int64(len(n.children))), nil
		}}},
	})
}

var errTest = errors.New("go failure")

func mustRun(t *testing.T, re *Realm, src string) Value {
	t.Helper()
	v, err := re.RunScript("test.js", src)
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return v
}

func TestHostClass(t *testing.T) {
	r := New()
	re := r.Realm()
	re.Install(tNodeClass, tElemClass, tListClass)
	root := &testNode{name: "body", text: "hi"}
	re.Global().Set("body", objVal(re.NewInstance(tElemClass, root)))
	cases := []struct{ src, want string }{
		{`body.textContent`, "hi"},
		{`body.textContent = "x"; body.textContent`, "x"},
		{`body.tagName`, "BODY"},
		{`typeof Node + typeof Element`, "functionfunction"},
		{`body instanceof Element && body instanceof Node`, "true"},
		{`Object.prototype.toString.call(body)`, "[object Element]"},
		{`Node.ELEMENT_NODE + Node.prototype.ELEMENT_NODE`, "2"},
		{`Node.prototype.appendChild.length + ":" + Node.prototype.appendChild.name`, "1:appendChild"},
		{`Object.getOwnPropertyDescriptor(Node.prototype, "textContent").get.name`, "get textContent"},
		{`try { new Node() } catch (e) { e instanceof TypeError && e.message }`, "Failed to construct 'Node': Illegal constructor"},
		{`try { Element() } catch (e) { e instanceof TypeError }`, "true"},
		{`var e = new Element("span"); e.tagName`, "SPAN"},
		{`body.appendChild(new Element("p")); body.childCount`, "1"},
		{`try { body.appendChild({}) } catch (e) { e.message }`, "parameter 1 is not of type 'Node'"},
		{`try { Object.getOwnPropertyDescriptor(Node.prototype, "textContent").get.call({}) } catch (e) { e.message }`, "Illegal invocation"},
		{`try { body.fail() } catch (e) { e.name + ":" + e.message + ":" + (e instanceof DOMException) }`, "NotFoundError:nope:true"},
		{`class My extends Element { constructor() { super("custom"); this.x = 1 } get y() { return this.tagName } }; var m = new My(); m.y + m.x + (m instanceof My)`, "CUSTOM1true"},
		{`var s = 0; for (var i = 0; i < 100; i++) s += body.childCount; s`, "100"},
	}
	for _, c := range cases {
		v := mustRun(t, re, c.src)
		if got := v.String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
	if root.text != "x" || len(root.children) != 1 {
		t.Errorf("host state: %+v", root)
	}
	// Go error round trip
	_, err := re.RunScript("t.js", "body.goerr()")
	if !errors.Is(err, errTest) {
		t.Errorf("errors.Is: %v", err)
	}
}

func TestHostExotic(t *testing.T) {
	r := New()
	re := r.Realm()
	re.Install(tNodeClass, tElemClass, tListClass)
	n := &testNode{children: []*testNode{{name: "a", text: "A"}, {name: "b", text: "B"}}}
	re.Global().Set("list", objVal(re.NewInstance(tListClass, n)))
	cases := []struct{ src, want string }{
		{`list.length`, "2"},
		{`list[0].tagName + list[1].tagName`, "AB"},
		{`list[2]`, "undefined"},
		{`list.a + list.b`, "AB"},
		{`list.length`, "2"},
		{`Object.keys(list).join()`, "0,1"},
		{`Reflect.ownKeys(list).join()`, "0,1,a,b"},
		{`"a" in list && 1 in list && !(5 in list)`, "true"},
		{`list[0] = 5; typeof list[0]`, "object"},
	}
	for _, c := range cases {
		v := mustRun(t, re, c.src)
		if got := v.String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}

// TestProxyUnchecked: a proxy marked with SetProxyUnchecked reports and
// defines properties its target does not have (HTML's WindowProxy), while
// a plain one keeps the invariants (§10.5.5, §10.5.6); TrySet reports a
// failed assignment.
func TestProxyUnchecked(t *testing.T) {
	r := New()
	re := r.Realm()
	src := `var store = {}; var handler = {
		getOwnPropertyDescriptor: (t, k) => Reflect.getOwnPropertyDescriptor(store, k),
		defineProperty: (t, k, d) => Reflect.defineProperty(store, k, d) };
	var plain = new Proxy({}, handler); var host = new Proxy({}, handler); host`
	mustRun(t, re, src).Object().SetProxyUnchecked()
	cases := []struct{ src, want string }{
		{`Object.defineProperty(host, 'a', { value: 1, configurable: false }); Object.getOwnPropertyDescriptor(host, 'a').configurable`, "false"},
		{`try { Object.defineProperty(host, 'a', { value: 2 }) } catch (e) { e.message }`, "Cannot redefine property: a"},
		{`try { Object.defineProperty(plain, 'b', { value: 1, configurable: false }); 'defined' } catch (e) { e.name }`, "TypeError"},
		{`try { Object.getOwnPropertyDescriptor(plain, 'a'); 'reported' } catch (e) { e.name }`, "TypeError"},
		{`Object.defineProperty(host, 'c', { value: 1, configurable: true }); delete store.c; Object.getOwnPropertyDescriptor(host, 'c')`, "undefined"},
	}
	for _, c := range cases {
		if got := mustRun(t, re, c.src).String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
	o := mustRun(t, re, `Object.defineProperty({}, 'x', { value: 1 })`).Object()
	if ok, err := o.TrySet("x", Int(2)); ok || err != nil {
		t.Errorf("TrySet on a read-only property = %v, %v", ok, err)
	}
	if ok, err := o.TrySet("y", Int(2)); !ok || err != nil {
		t.Errorf("TrySet = %v, %v", ok, err)
	}
}

func TestRealms(t *testing.T) {
	r := New()
	top := r.Realm()
	frame := r.NewRealm()
	top.Install(tNodeClass, tElemClass)
	frame.Install(tNodeClass, tElemClass)
	mustRun(t, top, `var x = "top"; function getX() { return x }`)
	mustRun(t, frame, `var x = "frame"; function getX() { return x }`)
	top.Global().Set("frame", objVal(frame.Global()))
	cases := []struct{ src, want string }{
		{`getX() + frame.getX()`, "topframe"},
		{`frame.Array === Array`, "false"},
		{`frame.eval("[]") instanceof Array`, "false"},
		{`Array.isArray(frame.eval("[]"))`, "true"},
		{`Object.getPrototypeOf(frame.eval("({})")) === frame.Object.prototype`, "true"},
		{`frame.Function("return x")()`, "frame"},
		{`var fe = new frame.Element("p"); (fe instanceof frame.Element) + ":" + (fe instanceof Element)`, "true:false"},
		// brand checks work across realms
		{`Object.getOwnPropertyDescriptor(Element.prototype, "tagName").get.call(fe)`, "P"},
		{`try { frame.eval("null.x") } catch (e) { (e instanceof frame.TypeError) + ":" + (e instanceof TypeError) }`, "true:false"},
	}
	for _, c := range cases {
		v := mustRun(t, top, c.src)
		if got := v.String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}

func TestPromisesAndJobs(t *testing.T) {
	r := New()
	re := r.Realm()
	p, resolve, _ := re.NewPromise()
	re.Global().Set("p", objVal(p))
	mustRun(t, re, `var got; p.then(v => { got = v })`)
	resolve(Str("done"))
	// automatic checkpoint ran the reaction
	if v, _ := re.Global().Get("got"); v.String() != "done" {
		t.Fatalf("got = %v", v)
	}
	if st, res := p.PromiseState(); st != PromiseFulfilled || res.String() != "done" {
		t.Fatalf("state %v %v", st, res)
	}
	var order []string
	r.EnqueueJob(func() error { order = append(order, "go"); return nil })
	if err := r.RunJobs(); err != nil {
		t.Fatal(err)
	}
	if len(order) != 1 {
		t.Fatal("job did not run")
	}
	var tracked []RejectionOp
	r.SetPromiseRejectionTracker(func(p *Object, op RejectionOp) { tracked = append(tracked, op) })
	mustRun(t, re, `var q = Promise.reject(1); q.catch(() => {})`)
	if len(tracked) != 2 || tracked[0] != RejectionReject || tracked[1] != RejectionHandle {
		t.Fatalf("tracked %v", tracked)
	}
	var reported []error
	r.SetErrorReporter(func(err error) { reported = append(reported, err) })
	mustRun(t, re, `queueMicrotask(() => { throw new Error("in job") })`)
	if len(reported) != 1 || !strings.Contains(reported[0].Error(), "in job") {
		t.Fatalf("reported %v", reported)
	}
}

func TestCallAndConvert(t *testing.T) {
	r := New()
	re := r.Realm()
	v := mustRun(t, re, `(function (a, b) { return this.k + a + b })`)
	o := re.NewObject()
	o.Set("k", Str("k"))
	res, err := v.Object().Call(objVal(o), Int(1), Str("x"))
	if err != nil || res.String() != "k1x" {
		t.Fatalf("%v %v", res, err)
	}
	f := re.NewFunction("add", 2, func(c *Call) (Value, error) {
		return Number(c.Float(0) + c.Float(1)), nil
	})
	re.Global().Set("add", objVal(f))
	if v := mustRun(t, re, `add(2, "3") + add.length`); v.Float() != 7 {
		t.Fatalf("add = %v", v)
	}
	if s, _ := r.ToString(mustRun(t, re, `({toString() { return "ts" }})`)); s != "ts" {
		t.Fatalf("ToString = %q", s)
	}
	_, err = re.RunScript("x.js", `throw new RangeError("bad")`)
	var exc *Exception
	if !errors.As(err, &exc) || !strings.HasPrefix(err.Error(), "RangeError: bad") {
		t.Fatalf("err = %v", err)
	}
	a, _ := r.Atom("k"), 0
	if v, _ := o.GetAtom(a); v.String() != "k" {
		t.Fatal("GetAtom")
	}
	ab := re.NewUint8Array([]byte{1, 2, 3})
	re.Global().Set("u8", objVal(ab))
	mustRun(t, re, `u8[1] = 9`)
	if b, ok := ab.Bytes(); !ok || b[1] != 9 {
		t.Fatalf("bytes %v", b)
	}
}

func TestScriptCache(t *testing.T) {
	s, err := Compile("lib.js", `var counter = (typeof counter === "number" ? counter : 0) + 1; counter`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r := New()
		re := r.Realm()
		other := r.NewRealm()
		for j := 0; j < 2; j++ {
			v, err := re.Run(s)
			if err != nil || v.Float() != float64(j+1) {
				t.Fatalf("run: %v %v", v, err)
			}
		}
		if v, _ := other.Run(s); v.Float() != 1 {
			t.Fatalf("other realm: %v", v)
		}
	}
}

func TestDeadline(t *testing.T) {
	r := New()
	r.SetDeadline(time.Now().Add(20 * time.Millisecond))
	_, err := r.RunScript("loop.js", `for(;;){}`)
	var ie *InterruptedError
	if !errors.As(err, &ie) || ie.Value() != ErrTimeout {
		t.Fatalf("err = %v", err)
	}
	r.ClearInterrupt()
	r.SetDeadline(time.Time{})
	if v, err := r.RunScript("ok.js", `1+1`); err != nil || v.Float() != 2 {
		t.Fatalf("after deadline: %v %v", v, err)
	}
}

func TestModulesAPI(t *testing.T) {
	r := New()
	re := r.Realm()
	r.SetModuleLoader(func(spec, ref string) (string, string, error) {
		return spec, `export const v = await Promise.resolve(import.meta.url + "!" + import.meta.extra);`, nil
	})
	r.SetImportMeta(func(name string, meta *Object) { meta.Set("extra", Str("x")) })
	ns, err := re.RunModule("main.mjs", `import { v } from "dep.mjs"; export const w = v; export const d = await import("dep.mjs").then(m => m.v)`)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := ns.Get("w"); w.String() != "dep.mjs!x" {
		t.Fatalf("w = %v", w)
	}
	if d, _ := ns.Get("d"); d.String() != "dep.mjs!x" {
		t.Fatalf("d = %v", d)
	}
}

func TestPrototypeCacheInvalidation(t *testing.T) {
	r := New()
	cases := []struct{ src, want string }{
		{`function F() {}; F.prototype.m = function () { return 1 }; var f = new F(); var s = ""; for (var i = 0; i < 3; i++) { s += f.m(); if (i == 1) F.prototype.m = function () { return 2 } } s`, "112"},
		{`var o = Object.create({x: 1}); var s = ""; for (var i = 0; i < 3; i++) { s += o.x; if (i == 0) Object.getPrototypeOf(o).x = 5; if (i == 1) Object.setPrototypeOf(o, {x: 7}) } s`, "157"},
		{`var p = {get g() { return "g" }}; var o = Object.create(p); var s = ""; for (var i = 0; i < 3; i++) { s += o.g; if (i == 1) Object.defineProperty(p, "g", {value: "v"}) } s`, "ggv"},
		{`var base = {}; var o = Object.create(base); var s = ""; for (var i = 0; i < 3; i++) { s += o.q; if (i == 0) base.q = 1 } s`, "undefined11"},
		{`var p = {}; var o1 = Object.create(p), o2 = Object.create(p); function set(o) { o.z = 1 } set(o1); Object.defineProperty(p, "z", {set(v) { this.zz = v }}); set(o2); String(o2.zz) + Object.keys(o2)`, "1zz"},
		{`var p = {}; var a = Object.create(p); function w(o) { o.k = 3; return o.k } w(a); Object.defineProperty(p, "k", {value: 0, writable: false}); var b = Object.create(p); w(b)`, "0"},
		{`var arr = [1,2,3]; var t = 0; for (var i = 0; i < 3; i++) t += arr.length; t`, "9"},
	}
	for _, c := range cases {
		v, err := r.RunScript("c.js", c.src)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		if got := v.String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}

func TestPeekOwnProperties(t *testing.T) {
	r := New()
	re := r.Realm()
	v := mustRun(t, re, `(() => {
		let calls = 0;
		const o = { b: 1, [Symbol("s")]: 2, 0: "zero" };
		Object.defineProperty(o, "hidden", { value: 3, enumerable: false });
		Object.defineProperty(o, "acc", { get() { calls++; return 4 }, enumerable: true });
		globalThis.calls = () => calls;
		return o;
	})()`)
	props := v.Object().PeekOwnProperties()
	var got []string
	for _, p := range props {
		s := p.Name
		if p.Symbol {
			s += "(sym)"
		}
		if p.Accessor {
			s += "(get)"
			if !p.Getter.IsCallable() || !p.Setter.IsUndefined() {
				t.Errorf("accessor %s: getter %v setter %v", p.Name, p.Getter, p.Setter)
			}
		} else {
			s += "=" + p.Value.String()
		}
		if !p.Enumerable {
			s += "(hidden)"
		}
		got = append(got, s)
	}
	want := "0=zero b=1 hidden=3(hidden) acc(get) Symbol(s)(sym)=2"
	if strings.Join(got, " ") != want {
		t.Errorf("properties %q, want %q", strings.Join(got, " "), want)
	}
	if c := mustRun(t, re, `calls()`); c.Float() != 0 {
		t.Errorf("the getter ran %v times", c.Float())
	}
	p := mustRun(t, re, `new Proxy({a: 1}, {})`)
	if props := p.Object().PeekOwnProperties(); props != nil {
		t.Errorf("a Proxy's properties: %v", props)
	}
}

// A snapshot of a dense array owns both the header and its elements.
func TestArraySnapshot(t *testing.T) {
	r := New()
	a := r.Realm().NewArray(Int(3), Int(5))
	b := a.Snapshot()
	if err := a.SetIndex(0, Int(7)); err != nil {
		t.Fatal(err)
	}
	if err := b.SetIndex(1, Int(9)); err != nil {
		t.Fatal(err)
	}
	for o, want := range map[*Object][2]Value{a: {Int(7), Int(5)}, b: {Int(3), Int(9)}} {
		got, err := o.Elements()
		if err != nil || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("got %v (%v), want %v", got, err, want)
		}
	}
}

// TestSnapshotCalls calls copies of functions from compiled code, which finds
// what it needs of a function next to the object unless that is a copy.
func TestSnapshotCalls(t *testing.T) {
	r := New()
	if _, err := r.RunScript("a.js", "function own(v) { return v + 1 }"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"own", "Math.max", "Array.prototype.push"} {
		f, err := r.RunScript("b.js", name)
		if err != nil {
			t.Fatal(err)
		}
		c := f.Object().Snapshot()
		if c.flags&(objClosure|objNative) != 0 {
			t.Errorf("the copy of %s says that its data follows it", name)
		}
		r.Global().Set("copy", c.Value())
		got, err := r.RunScript("c.js", `
			var get = { get v() { return 1 } }, a = [];
			(function () {
				a.copy = copy;
				var n = 0;
				for (var i = 0; i < 3000; i++) n = copy.name == "push" ? a.copy(i) : copy(i, 1);
				return n;
			})()`)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[string]float64{"own": 3000, "Math.max": 2999, "Array.prototype.push": 3000}[name]; got.Float() != want {
			t.Errorf("the copy of %s returned %v, want %v", name, got.Float(), want)
		}
	}
}

func TestConstructorRealms(t *testing.T) {
	r := New()
	top, other := r.Realm(), r.NewRealm()
	top.Global().Set("other", objVal(other.Global()))
	for _, src := range []string{
		// [[Call]] checks for a class inside the callee's execution context.
		`try { (other.eval("(class {})"))() } catch (e) { e.constructor===other.TypeError }`,
		// Errors in the body belong to the callee, failures validating
		// the result after it returns belong to the caller.
		`try { new (other.eval("(class extends Object {constructor(){this.x=0}})"))() } catch(e){ e.constructor===other.ReferenceError }`,
		`try { new (other.eval("(class extends Object {constructor(){}})"))() } catch(e){e.constructor===ReferenceError}`,
		`try { new (other.eval("(class extends Object {constructor(){return null}})"))() } catch(e){e.constructor===TypeError}`,
		`new (other.eval("(class extends Object {constructor(){return {ok:true}}})"))().ok`,
		// When prototype is an object, no GetFunctionRealm follows the trap.
		`(() => { const p={}, h=Proxy.revocable(function(){},{get(){h.revoke();return p}}); return Object.getPrototypeOf(new h.proxy())===p })()`,
		`(() => { const h=Proxy.revocable(function(){},{get(){h.revoke();return 0}}); try{new h.proxy()} catch(e){return e.constructor===TypeError} })()`,
		`(() => {
            const h=Proxy.revocable(function(){},{});
            const bound=h.proxy.bind(null);
            Object.defineProperty(bound,"prototype",{get(){h.revoke()}});
            try{Reflect.construct(Object,[],bound)} catch(e){return e.constructor===TypeError}
        })()`,
		`(() => {
            class Parent extends Object {constructor(n){if(n===1)return null;if(n===2)return;super()}}
            class Child extends Parent {constructor(n){super(n)}}
            for(let i=0;i<300;i++){
                let n=i%3;
                try{if(!(new Child(n) instanceof Child)||n!==0)return false}
                catch(e){if(n===0 || e.constructor!==(n===1?TypeError:ReferenceError))return false}
            }
            return true
        })()`,
	} {
		if v := mustRun(t, top, src); v != True {
			t.Errorf("%s = %v", src, v)
		}
	}
}
