# scout/js

A pure-Go (no cgo) JavaScript engine for the scout headless browser. Its
design follows [QuickJS-ng](https://github.com/quickjs-ng/quickjs) (MIT):
source → AST → stack-machine bytecode → interpreter, and from there to
machine code for what runs often. ECMA-262 is the normative reference;
functions implementing abstract operations are named after them and cite the
section. Only the standard library is used.

The embedding API is our own, designed for a browser host (DOM classes with
thousands of natives, wrappers mapping back to Go objects, several realms per
page, an HTML event loop, ES modules). It is documented in [doc.go](doc.go)
(`go doc github.com/adrianliechti/scout/js`).

## Layout

| Path | Contents |
|---|---|
| `parser/` | lexer, recursive-descent parser, AST, number literals |
| `regexp/` | regular expressions: parser (`syntax.go`), compiler and backtracking VM (`vm.go`), program → machine code (`native.go`), prefilters and `Machine` (`match.go`), Unicode sets (`charset.go`), generated Unicode property tables (`ucd_tables.go`, generator in `internal/ucdgen`) |
| `../internal/uni/` | Unicode normalization (UAX #15) and full case mapping (SpecialCasing, Final_Sigma) with generated tables |
| `internal/calendar/` | calendar arithmetic and conversion to and from ISO epoch days for Temporal and Intl |
| `internal/intl/` | locale data and formatting behind `Intl`: CLDR blob (`cldr.bin`, generator in `cldrgen/`), locale negotiation, numbers, plurals, date patterns (`dtpg.go`, `interval.go`), time zone names, collation, segmentation |
| `internal/fdlibm/` | `**` and the functions of `Math` whose last digit is up to the implementation, ported from V8 12.4 (Node 22) and the same on every platform |
| `compile*.go`, `scope.go`, `bytecode.go` | AST → bytecode, scope analysis, closure capture, opcode definitions and disassembler |
| `vm.go`, `vm_step.go` | interpreter loop, inline caches, calls; a single instruction by itself, for compiled code |
| `jit*.go` | bytecode → machine code: when and how compiled code runs (`jit.go`, `jit_run.go`), the compiler (`jit_compile.go`, `jit_ops.go`), builtins it knows (`jit_intrinsics.go`), shared pieces of code (`jit_stubs.go`), host functions that are machine code (`jit_machine.go`) |
| `opt*.go` | the optimizer for hot functions: when (`opt.go`), what the interpreter saw (`opt_feedback.go`), bytecode → graph (`opt_build.go`, `opt_ops.go`, `opt_ir.go`), loops, registers, graph → machine code (`opt_loops.go`, `opt_regs.go`, `opt_emit.go`) |
| `internal/masm/`, `internal/codemem/` | the compilers' assembler for x86-64 and ARM64, and the memory for their code |
| `runtime.go` | `Runtime`, realms, frames and frame pooling, jobs, stack traces |
| `value.go`, `string.go`, `atom.go`, `conv.go` | 16-byte `Value`, ASCII/UTF-16 strings with ropes, global and per-runtime atoms, conversions |
| `object.go`, `shape.go` | objects, hidden classes (shapes), dense arrays, property operations |
| `function.go`, `generator.go`, `promise.go`, `module.go`, `eval.go`, `iter.go`, `dispose.go` | functions, generators/async, promises, modules, eval, iteration, `using` |
| `builtins*.go` | the standard library |
| `script_builtins.js`, `script_builtins.go` | the part of it that is written in JavaScript: functions that call others for each element, and small ones |
| `lazy.go`, `lazy_group.go` | lazily realized builtin groups per realm, and the embedder's |
| `api*.go`, `host.go`, `doc.go` | embedding API (values, objects, host classes, exotic objects, realms, modules, errors, console) |
| `bench/` | benchmarks: binding-heavy workloads, startup, browser page startup |
| `../cmd/sjs` | small CLI: `go run ./cmd/sjs [-m] [-d] file.js` (no file: REPL) |

## Language and library

- ES2023+ syntax: classes with private and static members and static blocks,
  destructuring, spread, generators, async functions and generators,
  `for await`, optional chaining, `??=`, BigInt, labelled statements, getters
  and setters, tagged templates, `using` / `await using`, top-level await.
- Modules: static and dynamic `import`, `import.meta`, cyclic graphs, TLA,
  synchronous or asynchronous host fetchers, JSON modules
  (`import data from "./x.json" with { type: "json" }`, also via `import()`).
- Builtins: Object, Function, Array (including change-array-by-copy), String
  (including `isWellFormed`/`toWellFormed`), Number, Math, BigInt, Symbol,
  Boolean, Date, Temporal, RegExp, JSON, Map/Set (with set methods), WeakMap/WeakSet,
  WeakRef, FinalizationRegistry, Promise (`withResolvers`, `try`), Proxy and
  Reflect, ArrayBuffer (resizable, transfer), SharedArrayBuffer and Atomics
  (wait/notify across worker goroutines; `wait` throws unless the runtime
  may block, as on a browser main thread; `waitAsync`), typed arrays,
  DataView, iterator helpers and iterator sequencing (`Iterator.concat`,
  `zip`, `zipKeyed`, `chunks`, `windows`, `includes`), `Array.fromAsync`,
  `String.prototype.normalize` (all four forms), Error types (including
  AggregateError and SuppressedError, `cause`), DisposableStack,
  AsyncDisposableStack, globalThis, URI functions, `structuredClone`-ready
  hooks, `queueMicrotask`, `atob`/`btoa`, DOMException.
- `Temporal` provides `Now`, `Instant`, `Duration`, `ZonedDateTime`,
  `PlainDate`, `PlainTime`, `PlainDateTime`, `PlainYearMonth` and
  `PlainMonthDay`. `Date.prototype.toTemporalInstant()` converts a Date.
  The engine stores epoch days and nanoseconds within the day separately
  for exact arithmetic across the full range. The JS object and its
  immutable fields share one allocation. Run `BenchmarkTemporal` in this
  package with `-benchmem` to measure calls from JavaScript.
- `Temporal.Now`, Date and Intl share the runtime's local time zone
  (`Runtime.SetTimeZone`, default `time.Local`). `Date.prototype.toString`
  names the zone the way V8 does ("GMT+0200 (Central European Summer
  Time)"). `TimeZoneID` and `CanonicalTimeZone` use ICU's spelling
  (`Asia/Calcutta`). Temporal preserves IANA aliases in explicit zone IDs.
- Embedder scripts: `CompileBuiltin` and `Realm.RunBuiltin` run platform
  code written in JS. Its functions print as `function x() { [native code] }`
  and its frames are left out of stack traces. `Realm.NameBuiltins` gives
  anonymous built-in functions on the global object the names V8 shows
  ("x", "get x"), and takes `prototype` and [[Construct]] from built-in
  methods.
- RegExp: all flags including `d`, `s`, `u`, `v` (set notation and string
  properties), `y`; named groups (duplicates in different alternatives),
  lookbehind, modifiers `(?i:...)`, Unicode property escapes (all of
  ECMAScript's General_Category, Script, Script_Extensions, binary and
  emoji properties, and the properties of strings), Annex B syntax and the
  legacy static properties (`RegExp.$1`, `lastMatch`, …).
- Annex B: sloppy-mode `f.caller` / `f.arguments`, block-level function
  hoisting with the B.3.2 conditions, `f() = x` as a runtime ReferenceError,
  HTML comment syntax, `escape`/`unescape`, string HTML methods.
- Errors follow V8:
  - `stack` is formatted as `"TypeError: msg\n    at fn (url:line:col)"`.
    Method frames read `Type.method` (`[as key]` when called under another
    key), constructor frames `new C`, top-level code shows just the
    location, builtins show `(<anonymous>)`, and embedder (Web API) frames
    are omitted, as are `call`, `apply` and `Reflect.apply`/`construct`.
  - Positions are V8's: a call sits at the callee's last name (or its `(`),
    a property access at its name, a setter call at its `=`.
  - Anonymous functions are named as V8 infers them (`a.b = function ()
    {}` prints `a.b`; `parser/infer.go`), following V8's lazy compilation:
    only functions it compiles eagerly, such as `(function () {})()`, see
    the names around them.
  - Eval and `new Function` frames read `eval (eval at caller
    (file:line:col), <anonymous>:line:col)`; `//# sourceURL=` names a
    script, and unnamed scripts print `<anonymous>`.
  - Async frames follow the awaiting functions (`at async f`,
    `at async Promise.all (index n)`).
  - Messages use Chrome's wording: "Cannot read properties of undefined
    (reading 'x')", "o.f is not a function" (the callee as V8's
    CallPrinter renders it), "x is not iterable".
  - Syntax errors carry V8's messages and positions ("Unexpected
    identifier 'b'", "missing ) after argument list", "Unexpected strict
    mode reserved word", at the token V8 blames), and so do RegExp errors
    ("Invalid regular expression: /(/: Unterminated group") and JSON.parse
    errors ("Expected ',' or '}' after property value in JSON at position
    7 (line 1 column 8)", "Unexpected token 'x', "...x..." is not valid
    JSON"). A script that does not compile keeps where the error is
    internally (`Exception.SyntaxLocation`); the error has no `fileName`
    or `lineNumber` property, as in V8. `syntax_v8_test.go` holds Chrome's
    output for these.
  - `Error.captureStackTrace`, `Error.prepareStackTrace` (CallSite objects)
    and `Error.stackTraceLimit` are supported.
  - Error constructors omit their own frames.
- `Intl` (ECMA-402) works from CLDR 48.1 locale data and imitates Chrome's
  output, ICU's quirks included: Collator, DateTimeFormat (with
  `formatRange`, time zone names and the calendars supported by Temporal),
  DisplayNames, DurationFormat, ListFormat, Locale,
  NumberFormat (currencies, units, compact and scientific notation, rounding
  options, `formatRange`), PluralRules, RelativeTimeFormat, Segmenter,
  `getCanonicalLocales` and `supportedValuesOf`. Locales are negotiated
  against the list Chrome has for each service, and locales Chrome builds
  without data fall back the way it does. Number, BigInt, Date, Temporal
  and Array `toLocaleString`, `localeCompare` and the locale-aware case
  conversions go through it. The default locale is per runtime (`Runtime.SetLocale`,
  default en-US). Dictionary-based word segmentation and the identical
  collation level are missing. The 2.1 MB compressed locale data comes
  from `internal/intl/cldrgen`, the CLDR JSON packages and a probe of
  Chrome (`cldrgen/probe.js`). Locales are decoded on first use.
- Temporal and Intl share 16 calendars. The Chinese and Dangi calendars
  use tables for 1800–2199 and approximate dates outside that range by
  repeating the nearest 19-year cycle. Umm al-Qura uses tables for
  1300–1600 AH and the civil Islamic calendar elsewhere. To rebuild
  these tables and the Persian leap-year corrections, run
  `go generate ./internal/calendar` with Node 26.15.1.
- Proper tail calls are unsupported. The browser exposes WebAssembly through
  [the host bindings](../browser/wasm.go) and [the Wasm engine](../wasm/).
- Unicode data (Go's `unicode` tables plus the generated ones) is version
  17.0.0. The generated tables add about 120 KB to a binary and are covered
  by LICENSE-UNICODE next to them; so is the CLDR data.

## Engine design

- **Values** are 16-byte structs, passed by value; numbers, booleans,
  undefined and null never allocate. One word is a pointer, which the
  collector has to find, the other the kind or the bits of a number, moved
  past the kinds (NaN boxing with the pointer beside it). Strings have 8 or
  16 bits per code unit, short ones together with their header;
  concatenation builds ropes, flattened on demand. Flat ASCII strings
  through 128 bytes can share one allocation with their character data.
- **Objects** have a 56-byte header on 64-bit targets. Arrays and arguments
  carry an additional slice for dense elements (`arrayObject`). Only objects
  with `objFastArray` can use it. Small literals store the property slots or
  elements directly after the corresponding header. The compiler takes
  both offsets from the Go types in `jit_ahead.go`.
- **Shapes** (hidden classes) with transition trees, a root of its own for
  the instances of each class; precomputed shapes for functions; slot arrays
  sized from the transition chain. Names that the program spells out leave
  an object with a shape up to 128 of them, computed ones up to 32; beyond
  that it is a dictionary, which is cached like a shape while it does not
  change. The shapes of a chain share one index by name.
- **Inline caches** per instruction for property loads and stores, global
  lookups, private names, defined fields, prototype hits, `super.x`, getters and
  properties that are not there, invalidated by a prototype epoch. Each has
  the last shape only; behind them is one table per runtime, by shape and
  name, for code that gets objects of many shapes (as V8's megamorphic stub
  cache). Getters that an object has itself, which is how bundled modules
  export, are cached once they are read often.
- **Machine code** (x86-64 and ARM64, on Linux, macOS and Windows): a
  function is compiled after 30 calls or 200 iterations of its loops, from
  its bytecode, by a goroutine while the page goes on interpreting. Compiled
  code does what is quick itself: arithmetic, branches, properties that the
  inline caches have, elements of arrays, typed arrays and strings, calls
  among compiled functions, getters, setters, `super.m()` and `f.call`, `new` and `super()`
  of classes and functions, exported WebAssembly functions, and builtins such as
  `Math.floor`, `charCodeAt`, `push` or `Map.prototype.get`. Small functions are
  compiled in place of the calls to them, also if they store something.
  Compiled code uses the interpreter's frames, so it can leave at any
  instruction for the rest: Go code performs that one instruction, or the
  interpreter takes over where an expectation (that a variable is a number,
  say) did not hold. A call of a builtin leaves with nothing but where its
  operands are, and Go calls that at once (`callDirect`). Beside each place
  where it leaves is a record of what Go needs to know, and of where to go on
  (`jitExit`). Exceptions, stack traces, `Interrupt` and the depth of
  recursion are the same either way.
  `Runtime.SetInterpret` turns it off for a runtime, the environment variable
  `SCOUT_JS_COMPILE=never` for a process; for tests, `always` compiles every
  function at its first call, `now` the usual ones without the goroutine, and
  `base` does without the optimizer. With `opt` all functions are optimized at
  once, or with `opt:4` after four calls.
  `SCOUT_JS_PERF=functions` or `ops` tells Linux's perf the names of compiled
  code. Other platforms interpret.
- **Loops**: the compiler goes through the bytecode once, but first looks at
  how a loop uses its variables, and takes for granted which of them are
  numbers in it, which of those are whole (they index without a check), and
  which have no value that matters when it begins. Those that are read the
  most are in registers. If the end of the loop turns out not to keep that,
  the function is compiled again without it (`jit_flow.go`).
- **Optimizer**: compiled code counts down as it runs, and the function where
  the count ends gets warmer. A warm one is interpreted for some thousand
  instructions, which notes the kinds of values, shapes, elements and called
  functions at each, and is then compiled once more, aside, into a graph in
  SSA form. Values are plain integers and floats there, in registers across
  loops and calls in place; what was checked or loaded once is known until
  something may change it; what is the same in each iteration moves in front
  of the loop; functions that are called often enough, getters and setters
  among them, are compiled in place, several deep. Prototypes are checked by their shapes, so a page that goes
  on loading does not invalidate the code. Whatever the graph does not know
  is an instruction as the first compiler makes it, with the variables in
  the frame. Where a value is not what it was, the code gives up: Go puts
  the variables, also of functions in place, where the interpreter has them
  (`Runtime.gaveUp`), and it notes for a moment what is different. Code that
  does so again and again is discarded, sooner if there is little of it, and
  the function compiled for what is known by then, twelve times at most.
  The optimizer can keep the fields of a local object as individual values,
  including properties added to `{}` (`opt_objects.go`). An object can stay
  local across calls that cannot see it, branches with the same shape and
  loops that carry numeric fields. If the interpreter has to resume with
  such an object, Go reconstructs it from those values.
  A regular expression that a function has only for `test`, `exec`, `match`,
  `replace`, `search` or `split` is left out too: the builtin gets one that is
  always the same (`regexp_calls.go`).
- **Objects from another core** (`maker.go`): Go's allocator takes some 30 ns
  for an object and can't be made faster from here, but it runs on all cores.
  For each kind of object that a program makes a lot of (instances of a class,
  literals, arrays, closures, captured variables, but also matches, generators
  and promises) a goroutine keeps a shelf full of new ones, which compiled code
  and that in Go take (`supply.get`). Neither ever waits for the
  other, and the program doesn't wake the maker, as that takes longer than to
  make a hundred objects: it looks by itself, with naps as long as the shelves
  last. Shelves that aren't used are cleared away after 10 ms.
  `SCOUT_JS_MAKER=never` turns it off, to measure what it does.
- **Strings that nobody reads**: joining two strings only notes the two
  (`stringRope`) if the result has 33 characters or more, and puts the
  characters together when they are read. Strings are of all sizes, but such a
  note is not, so it comes from a shelf. From 17 characters on it is only better
  if the string is not read, as with what is in between in `a + b + c`: the
  runtime marks one of 16, counts how many of these are read, and makes the
  strings at once for a while if it is more than half (`ropes`). Optimized code
  takes the notes from the shelf itself (`oJoin`). Where it reads a string that
  is one, Go puts the characters together in place and the code goes on
  (`exitFlat`).
  Generators and async functions are left to the first compiler.
  `SCOUT_JS_OPT=jobs` prints what is compiled, how long that took and where
  code gives up, `graphs` the graphs too, with `:name` those of a function.
- **Builtins in JavaScript**: `forEach`, `map`, `reduce` and the others that
  call a function for each element of an array, map or set, and `sort` with
  one, are written in JavaScript with a few words of their own for what only
  the engine can do (`$species`, `$define`). So are small ones, `charAt`, `at`,
  `indexOf`, `includes` and `parseInt`, for which a call that leaves compiled
  code would take longer than what they do; they leave to Go what is long or
  unusual. So both compilers have them like any function, and the optimizer
  puts them, with the function that they are given, in place of the call. What
  they see is noted for each such call by itself. Scripts cannot tell them from
  the native ones, also in stack traces.
- **Shareable bytecode**: `js.Compile` produces an immutable `*Script` that
  any number of runtimes, also concurrently, can run; per-runtime caches are
  allocated on first execution. Machine code belongs to the script, optimized
  code to a runtime: others that call the function go on to the first kind.
- **Lazy builtins**: Math, collections, Reflect/Proxy, RegExp, Date, typed
  arrays, disposables, Intl and Temporal are created per realm on first
  access, so a new realm costs about 90 µs and 1.6k allocations. An
  embedder adds lazy properties of its own with `Realm.NewLazyGroup`,
  and `ShareNames` keeps a script that it compiles later shareable.
- **Calls** of ordinary functions reuse pooled frames and register buffers;
  native calls reuse pooled `Call` records. Where only the last argument is
  spread, `f(x, ...list)`, no array of the arguments is made: compiled code
  puts up to 8 elements above the operands, and the optimizer gives them to a
  function in place as if they had been written there. A class without a
  constructor passes on its arguments in the same way. The optimizer has the
  function of `f.call(...)` and `f.apply(o, list)` in place of the call just
  the same, and only makes the array of a rest parameter then.
- **Constructors** make their objects with room for as many properties as
  the earlier instances got, in a single allocation. Machine code cannot
  allocate, so Go makes up to 32 at a time in advance for a constructor that
  it calls often, and likewise for literals, small arrays, closures and the
  variables that these share.
- **Object literals** with static keys use a single instruction that caches
  the final shape. On 64-bit targets the header and two slots of `{i, s}`
  occupy 88 bytes before allocator rounding. Functions made from the same code
  share their `length`, `name` and `prototype` slots until one changes.
- **Generators and iteration**: loops over builtin iterators and generators
  take the values without result objects, unless a script changed what they
  go through. A generator that compiled code steps runs on top of the loop's
  frame, as a call does. Compiled loops over arrays, maps and sets stay in
  compiled code, and an entry that only a pattern `[k, v]` gets is never made
  into an array.
- **Maps and sets** have their entries one after the other in an array, in the
  order in which they were added, with the hashes, and a table of where the
  entries of a hash begin (`orderedMap`). A deleted entry stays as an empty
  one until there is no more room. A loop has a cursor, which is an index; when
  a map gets another array, the old one says where its entries went. Lookups,
  additions that there is room for and deletions are done by machine code
  (`genMapFind`), and the optimizer looks a key up once for `has` and `get`.
  Strings keep their hash.
- **Array patterns** of up to eight elements take them from an array directly
  while nobody has changed how arrays are iterated (`Runtime.plainly`), and
  `[a, b] = [b, a]` makes no array at all.
- **Promises** use one object each. Jobs are entries in a queue. A
  reaction records the waiting handler, coroutine or combinator element.
  The runtime allocates it together with the promise returned by `then`.
  With the built-in resolution and chaining behavior intact, combinators
  can queue a result directly for a primitive or a fulfilled promise.
  Each result keeps its own microtask. Async functions with an `await`
  allocate the coroutine, frame and registers together. Resolving functions
  are created only where a script can observe them.
- **JSON**: `JSON.parse` makes an object at once for the shape that its keys
  lead to, and expects the keys of the one before; `JSON.stringify` keeps the
  quoted keys with the shape.
- **Loading scripts**: the lexer scans in place, scopes have a map only when
  they are large, and code that `eval` or `Function` compiled is used again
  for the same text in the same place while one of its functions is alive.
- **Functions compiled when they are called** (`lazy_code.go`,
  `parser/drop.go`): pages call few of the functions in their scripts. Those
  longer than 200 characters are parsed with the script, which finds their
  errors and the variables that they use of the functions around them. Then
  what was parsed of them is dropped again. The first call parses the function
  once more and compiles it; the functions in it that were dropped are skipped,
  so none is parsed more than twice. The nodes of the syntax tree come from
  blocks (`parser/nodes.go`), and those of a dropped function are used again
  for the next one. Compiled with the script are functions that are called at
  once, `(function () {...})()`, constructors, those with a direct `eval` or a
  `with` statement around them, and all of `js.Compile`.
- **Code for further runtimes** (`code_image.go`): tabs with pages of one site
  load the same scripts, each in a runtime of its own. The second time that the
  process compiles a script it makes an image of the code, which has the names
  of properties instead of a runtime's atoms. Making the code of a runtime from
  that takes about a twentieth of the time of loading the script. The image has
  the functions that were called so far; who calls another one compiles it and
  adds it. Images are kept for 16 MB of scripts, those used last.
- **RegExp**: compiled to a flat program for a backtracking VM with an
  explicit stack (no recursion, no closures, no allocation per exec).
  Literal merging, auto-possessive quantifiers, and prefilters: literal
  prefixes, what the first few characters can be, required literals,
  anchors. A pattern that is used often is compiled further, to machine code
  (one for ASCII strings, one for others): failing jumps to what the top of
  the backtrack stack says, the characters that an alternative or iteration
  begins with are tested before anything is pushed for the next one, and a
  repeat gives back characters until what follows may match. What that cannot
  do (unicode mode with strings that are not ASCII, some repeats in
  lookbehinds) stays with the VM, and so does all with `SetInterpret` or
  `SCOUT_JS_COMPILE=base`; with `opt`, `now` and `always` every pattern is
  compiled when it is first used. Compiled patterns are cached process-wide.
  Engine fast paths for `exec`, `test`, `match`, `replace` and `split` apply
  while RegExp.prototype and the instance are unmodified (checked by shape
  snapshots), so spec-observable behaviour is unchanged.
- **Realms**: every function records its realm; jobs run in their handler's
  realm (HostEnqueuePromiseJob); natives can query the caller's realm.

## Conformance

`test/test262` runs a checkout of [test262](https://github.com/tc39/test262)
(not vendored) in worker processes, so a crash or hang loses only its test:

    CGO_ENABLED=0 go run ./test/test262 -dir /path/to/test262 -j 8 -out results.json [path prefixes]

It reads the frontmatter (includes, flags, negative phase and type,
features), runs each test in strict and sloppy mode as required, provides
`$262` (createRealm, evalScript, detachArrayBuffer, gc, global, IsHTMLDDA,
agent), and prints pass rates per area and directory, the largest failure
clusters and failures by feature. Atomics tests run agents concurrently
in separate runtimes with shared memory. The standalone runner can block
unless a test specifies `CanBlockIsFalse`. Stage-3 proposals listed in
`features.txt` are skipped unless `-proposals` is given.

The default run includes Temporal. Set `SCOUT_JS_COMPILE=never` to run
the JavaScript and regular expression interpreters without JIT compilation.

### Results

The Apple silicon runs used the [20 December 2026 checkout](https://github.com/tc39/test262/tree/3bdf15a6e251c469fea90cc613486b84272785a7)
and Unicode 17. The interpreter and the default compiler settings gave
identical results in each configuration.

A file passes only when every required mode passes. The file percentage
counts skipped files in the denominator. The last column counts individual
executions, including both strict and sloppy modes when required, and
omits skipped files.

| Configuration | Passed files | Failed files | Skipped files | File coverage | Passed executions |
|---|---:|---:|---:|---:|---:|
| Default | 51,481 | 4 | 2,626 | 95.140% | 98,919 / 98,927 |
| With proposals | 53,688 | 388 | 35 | 99.218% | 103,290 / 103,935 |

With proposals enabled the passing file counts by area were 23,680 / 23,987
in language, 23,896 / 24,008 in built-ins, 1,074 / 1,074 in Annex B,
1,483 / 1,487 in staging and 3,436 / 3,436 in Intl402. All 10,422 default
Temporal executions passed, as did all 13,562 with proposals enabled.

The four default failures concern the legacy `Function.prototype.caller`
and `arguments` accessors and their relationship to `%ThrowTypeError%`.
Scout supports accessors for sloppy functions in [function.go](function.go).
Both configurations skip 35 proper tail call files. The additional 384
failures with proposals enabled concern deferred imports, source phase
imports, ShadowRealm, the Error stack accessor, decorators and private
elements on non-extensible objects.

Other tests: `go test ./js/...` also runs API tests, the RegExp golden test
(captures compared with the previous matcher over ~90 patterns and all
inputs, start positions and sticky modes), the RegExp fast-path tests, the
parser tests and the browser polyfill page-startup test. `TestLikeV8`
compares scripts in `testdata` with V8's output, and
`TestCompiledLikeInterpreted` runs random programs compiled and
interpreted (`-programs 1000 -first 5000` for more and other ones), like
`TestNative` random regular expressions (`REGEXP_SEED=7` for others). After a
change to a compiler, also run the tests with `SCOUT_JS_COMPILE=always` or
`opt` (with `GOGC=off` too: a collection makes compiled code leave for Go more
often, and random programs find less), and on the other architecture:

    SCOUT_JS_COMPILE=always go test ./js
    SCOUT_JS_LAZY=always go test ./js      # after a change to the parser or scopes; never: the opposite
    SCOUT_JS_IMAGE=always go test ./js     # after a change to instructions: all code comes from an image
    SCOUT_JS_COMPILE=opt GOGC=off go test ./js -run 'Random|Compiled' -programs 200 -first 5000
    SCOUT_JS_COMPILE=opt SCOUT_JS_LOSE=20 go test ./js -run Compiled -programs 200  # optimized code gives up at every 20th place or so, for no reason
    GOARCH=arm64 CGO_ENABLED=0 go test -c -o js.test ./js && cd js && qemu-aarch64-static ../js.test -test.short

## Performance

`CGO_ENABLED=0 go test ./js/bench -bench . -benchmem`. The numbers below
are ns/op on an Apple M-series machine, from the last side-by-side run with
goja (since removed from the module; see the git history of
js/bench/goja_test.go to rerun it). They are from before the compiler.

| Workload | scout | goja |
|---|---|---|
| getter loop (native accessor) | 42 | 88 |
| method with string argument | 78 | 130 |
| create wrapper object | 224 | 399 |
| appendChild | 59 | 106 |
| expando get | 30 | 69 |
| fib(20) | 133k | 139k |
| object allocation | 160 | 321 |
| array push + sum | 59 | 229 |
| JSON round trip | 1284 | 1676 |
| RegExp exec (email-like) | 203 | 377 |
| RegExp literal in a long string | 191 | 2155 |
| RegExp trim `/^\s+\|\s+$/g` | 322 | 881 |
| `split(/,\s*/)` | 759 | 1692 |
| `replace` with a callback | 2694 | 4182 |
| RegExp URL pattern | 374 | 943 |
| new runtime + 600 host members | 177 µs | 172 µs |
| page startup (all browser polyfills) | 2.19 ms | 2.29 ms |
