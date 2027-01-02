// Package js is a pure-Go JavaScript engine (ES2023+) modelled on
// QuickJS-ng: a lexer and recursive-descent parser (package js/parser)
// produce an AST, a compiler turns it into stack-machine bytecode, and an
// interpreter executes it. Functions that run often are compiled further, to
// machine code (x86-64 and ARM64). Regular expressions use the engine's own
// backtracking matcher (package js/regexp). ECMA-262 is the normative
// reference; functions that implement abstract operations are named after
// them and cite the section.
//
// The embedding API is designed for a browser host: many native classes
// (DOM interfaces) with thousands of methods and accessors, wrappers that map
// back to Go objects, several realms per agent (iframes), an HTML-style
// event loop and ES modules.
//
// # Runtime and realms
//
// A Runtime is an agent (ECMA-262 §9.7): it owns the atom table, the job
// (microtask) queue, the call stack and the interrupt state. It is not safe
// for concurrent use, except Interrupt. Every Runtime has a main Realm, and
// NewRealm adds more. Each realm has its own global object and intrinsics
// (Object.prototype, Array, ...). Objects can be passed freely between
// realms of the same runtime, with no membrane. A function always runs in the
// realm that created it, so a window's methods see that window's globals
// even when another frame calls them.
//
//	rt := js.New()
//	top := rt.Realm()       // main realm
//	frame := rt.NewRealm()  // an iframe
//	_, err := top.RunScript("a.js", "var x = 1")
//
// Runtime.RunScript, Eval, RunModule and Global are shortcuts for the
// main realm. fn.Realm() returns the realm of a function object
// (GetFunctionRealm), for incumbent-realm logic such as window.event.
//
// Realm.SetGlobalThis sets [[GlobalThisValue]] (a WindowProxy): the this of
// top-level scripts and of sloppy functions called without a receiver, and
// the globalThis property.
//
// Inside a native, c.Realm() (and CurrentRealm) is the native's own realm;
// c.CallerRealm() is the realm of the nearest script frame below it (the
// accessing code, also for natives used as proxy traps), nil when called
// from Go. Natives made by Object.DefineFunc and DefineGetter belong to the
// realm of the object they are defined on. Promise jobs run in their
// handler's realm; Realm.EnqueueJob queues a Go job in a given realm.
//
// # Values
//
// Value is a small tagged struct (24 bytes), passed by value. Its zero value
// is undefined. Numbers, booleans, undefined and null never allocate:
//
//	js.Undefined, js.Null, js.True, js.False
//	js.Number(1.5), js.Int(42), js.Bool(true), js.Str("text")
//	js.ObjectValue(o)  // nil -> null
//
// Read values with v.Kind(), v.IsString() and similar, v.Object(),
// v.Float(), v.BoolValue(), and v.AsString(), which gives the Go string when
// v is a string. Full ECMAScript conversions that may run user code are
// Runtime methods: ToString, ToNumber, ToObject and so on.
//
// Strings: ASCII strings are stored as Go strings, so converting an ASCII
// string between Go and JavaScript never copies. Other strings are UTF-16
// and convert to UTF-8 once; the result is cached on the string.
//
// # Atoms
//
// Property keys are interned atoms. Look them up once at setup time and
// reuse them, so hot paths never hash strings:
//
//	aType := rt.Atom("type")
//	v, err := obj.GetAtom(aType)
//
// Atoms belong to a Runtime and are shared by all of its realms. The
// SymbolIterator, SymbolToStringTag and similar constants are atoms for the
// well-known symbols and are valid in every runtime.
//
// # Native functions
//
// A native function has the type
//
//	type Func func(c *js.Call) (js.Value, error)
//
// Call gives access to This, Arg(i), Len, NewTarget and the current Realm.
// It also has typed argument helpers that follow WebIDL/ECMAScript
// conversions:
//
//	c.String(i), c.Float(i), c.Int32(i), c.Uint32(i), c.Int(i), c.Bool(i)
//	c.Object(i), c.Func(i), c.Has(i), c.OptString(i, def)
//
// A conversion may run user code (valueOf, toString). If that code throws,
// the exception propagates out of the native function on its own; the
// engine uses Go panics internally for this, so do not recover() them.
// A *Call is only valid during the call; do not retain it or Args().
//
// To throw, return an error:
//
//	return js.Undefined, js.TypeError("Illegal invocation")
//	return js.Undefined, js.DOMException("NotFoundError", "no such child")
//	return js.Undefined, js.Throw(someValue)
//
// Hooks that have no error result (the Exotic callbacks) throw with
// c.Runtime().Throw(err) or obj.Runtime().Throw(err), which converts err
// the same way and does not return. It is also legal in natives.
//
// Errors are thrown as follows:
//
//   - An *Exception returned from another API call is rethrown unchanged.
//   - js.TypeError, RangeError, SyntaxError, ReferenceError and Errorf
//     create the error in the current realm.
//   - An error that implements Throwable throws the value it returns.
//   - Any other Go error becomes an Error object whose message is
//     err.Error(). The original error is kept: if JavaScript does not catch
//     it, the *Exception that reaches the embedder unwraps to it
//     (errors.Is/As).
//
// # Host classes
//
// ClassSpec.CallInstance makes instances callable (a WebIDL legacy caller)
// and ClassSpec.HTMLDDA gives them the [[IsHTMLDDA]] slot (document.all:
// typeof "undefined", falsy, == null). Exotic hooks implement WebIDL
// legacy platform objects: indexed and named getters and setters
// (NotHandled declines), named property visibility with or without
// OverrideBuiltins, unenumerable named properties unless NamedEnumerable,
// and [[OwnPropertyKeys]] in WebIDL order.
//
// Host classes are declared once per process as a ClassSpec and compiled
// into a *Class by NewClass. A realm turns them into constructors and
// prototypes lazily, on first use. Instances carry a host slot (any) that
// natives read straight from the object, with a brand check and no map
// lookup:
//
//	var nodeClass, elementClass *js.Class
//
//	func init() {
//		nodeClass = js.NewClass(js.ClassSpec{
//			Name: "Node",
//			Methods: []js.Method{
//				{Name: "appendChild", Length: 1, Fn: nodeAppendChild},
//			},
//			Accessors: []js.Accessor{
//				{Name: "textContent", Get: nodeGetTextContent, Set: nodeSetTextContent},
//			},
//			Constants: []js.Constant{{Name: "ELEMENT_NODE", Value: js.Int(1)}},
//		})
//		elementClass = js.NewClass(js.ClassSpec{Name: "Element", Parent: nodeClass})
//	}
//
//	func nodeGetTextContent(c *js.Call) (js.Value, error) {
//		n, err := js.This[*html.Node](c, nodeClass) // brand check + type assertion
//		if err != nil {
//			return js.Undefined, err // TypeError: Illegal invocation
//		}
//		return js.Str(textOf(n)), nil
//	}
//
//	func nodeSetTextContent(c *js.Call) (js.Value, error) {
//		n, err := js.This[*html.Node](c, nodeClass)
//		if err != nil {
//			return js.Undefined, err
//		}
//		setText(n, c.String(0))
//		return js.Undefined, nil
//	}
//
//	// per realm (window):
//	realm.Install(nodeClass, elementClass)     // define globalThis.Node, .Element
//	obj := realm.NewInstance(elementClass, n)  // wrapper for a Go node
//	obj.SetHost(n)                             // or change the slot later
//	n2, ok := js.HostOf[*html.Node](obj, nodeClass)
//
// ClassSpec covers WebIDL needs:
//
//   - A Construct function. With none, `new X()` throws "Illegal
//     constructor". JavaScript subclasses (custom elements) work: use
//     c.NewTarget() and c.NewInstance(host), which takes the prototype
//     from new.target.
//   - Static methods, accessors and constants.
//   - Symbol-keyed members (Method.Symbol).
//   - Optional Exotic hooks for legacy platform objects: indexed getters
//     and setters, named properties and [LegacyOverrideBuiltIns], plus
//     Forward for WindowProxy-style objects that forward every internal
//     method to a target object. SetNamed/SetItem may return js.NotHandled
//     to decline a name; the ordinary algorithm then runs (prototype
//     setters, ordinary own properties), as for CSSStyleDeclaration.
//
// Instances are ordinary objects with shapes, so inline caches work for
// them, and accessor and method lookups through the prototype chain are
// cached too. Brand checks also work across realms: an element created in
// one frame passes the Node check in another.
//
// Realm.SetGlobalClass(cls, host) makes the realm's global object an
// instance of a host class (Window).
//
// # Calling JavaScript
//
//	fn := c.Func(0)                          // or obj.Get / GetAtom
//	res, err := fn.Call(js.Undefined, js.Str("x"))
//	obj2, err := ctor.Construct(args...)
//
// When the outermost call from Go into JavaScript returns, the runtime
// performs a microtask checkpoint and runs the queued jobs. This matches
// the HTML "clean up after running script" step. SetAutoRunJobs(false)
// turns this off; then call RunJobs yourself. Exceptions thrown by jobs
// during an automatic checkpoint go to the SetErrorReporter callback.
//
// # Promises and jobs
//
//	p, resolve, reject := realm.NewPromise() // resolve/reject enter realm
//	state, result := p.PromiseState() // Pending/Fulfilled/Rejected
//	rt.EnqueueJob(func() error { ... }) // microtask from Go
//	rt.SetPromiseRejectionTracker(func(p *js.Object, op js.RejectionOp) { ... })
//
// Every job runs in a realm: a promise reaction in its handler's realm, an
// await continuation or module evaluation in its function's realm,
// re.EnqueueJob(fn) in re. re.SetJobsEnabled(false) drops the realm's jobs,
// queued ones included, when its document is discarded. rt.ScriptRealm()
// is the realm of the innermost running script (HTML's incumbent realm);
// inside a native, c.CallerRealm() is the same for the native's caller.
//
// rt.SetImportScheduler(func(re *js.Realm, cont func())) makes import()
// continue from a host task (cont) instead of a microtask.
//
// # Workers and shared memory
//
// re.NewSharedArrayBuffer(b) wraps shared memory, for example the Bytes of
// a SharedArrayBuffer of another runtime (postMessage to a worker); Atomics
// operations on it are atomic across goroutines. Atomics.wait blocks only
// in runtimes with rt.SetCanBlock(true) (workers); elsewhere it throws, as
// on a browser main thread. A blocked wait can be interrupted. WebAssembly
// waits and notifies with them through rt.SharedWaiter().
//
// # Type queries
//
// Objects answer cheaply, without exporting: IsFunction, IsCallable,
// IsConstructor, IsArray, IsPromise (PromiseState), IsArrayBuffer,
// IsSharedArrayBuffer, IsTypedArray (TypedArrayName), IsDataView,
// IsArrayBufferView, IsDetached, Buffer and Bytes (the viewed bytes,
// aliased).
//
// # Errors
//
// Error stacks and messages follow V8, which pages and error reporters
// expect: e.stack is "TypeError: msg\n    at f (url:line:col)\n    at
// url:line:col"; messages read "Cannot read properties of null (reading
// 'x')", "o.f is not a function", "obj is not iterable". Host natives do not
// appear in stacks (as Web API frames do not in Chrome).
//
// # Interrupts and limits
//
// Interrupt(v) may be called from any goroutine. The running script stops
// at the next backward jump or call, and the API call returns an
// *InterruptedError. ClearInterrupt resets the flag, and SetDeadline arms a
// timer that interrupts with ErrTimeout. SetMaxCallStackSize limits
// recursion; going past it throws a RangeError.
//
// # Scripts and modules
//
// Compile parses and compiles a classic script to bytecode once per
// process. The *Script is immutable and can run in any number of runtimes
// (on any goroutines) and realms; each runtime only adds its inline caches:
//
//	s, err := js.Compile("polyfill.js", src)
//	v, err := realm.Run(s)
//
// ES modules support top-level await, dynamic import() and import.meta.
// Browsers load module graphs asynchronously:
//
//	rt.SetModuleFetcher(func(re *js.Realm, spec, referrer string, done func(name, src string, err error)) {
//		url := resolve(spec, referrer)
//		go fetch(url, func(src string, err error) { loop.Post(func() { done(url, src, err) }) })
//	})
//	realm.LoadModule("https://x/app.mjs", src, func(ns *js.Object, err error) { ... })
//
// LoadModule fetches the static graph through the fetcher, links and
// evaluates it, and calls done with the namespace (for top-level await,
// once evaluation settles). import() uses the same fetcher. The fetcher's
// done must be called on the runtime's goroutine, possibly much later.
// Fetches are keyed by (referrer, specifier), and modules by the resolved
// name done reports, so the host should cache fetches by URL. Without a
// fetcher, the synchronous SetModuleLoader hook is used the same way, and
// RunModule loads, links and evaluates in one call, draining jobs for
// top-level await. js.ModuleRequests(src) lists a module's static import
// specifiers, for prefetching.
//
// JSON modules (import x from "./d.json" with { type: "json" }, or
// import("./d.json", { with: { type: "json" } })) go through the same hooks
// with the plain specifier; the engine parses the source as JSON and keys
// the module apart from a JavaScript module of the same name. Other type
// values fail the import with a TypeError; other attribute keys are
// ignored.
//
// Atomics.waitAsync settles its promise from Atomics.notify, from a timer,
// or from another runtime's goroutine by posting to the waiting runtime's
// job queue: the settlement runs at the next job checkpoint
// (HasPendingJobs reports it, and rt.SetWake's function hears of it).
//
//	rt.SetImportMeta(func(name string, meta *js.Object) { ... }) // url is preset
//
// Each realm has its own module map.
//
// # Weak references
//
// WeakRef and FinalizationRegistry use Go's weak package and
// runtime.AddCleanup. A target is collected once the Go GC finds it
// unreachable. Finalization callbacks run as jobs at the next checkpoint.
// WeakMap and WeakSet store their entries on the key object (an inverted
// ephemeron table), so an entry dies with its key.
package js
