# The browser on scout/js

The browser runs JavaScript on scout's own engine, `scout/js`. Before that it
ran on goja, with esbuild lowering modern syntax and converting ES modules to
CommonJS. This file describes how the bindings sit on the engine.

## Event loop

A page has one event loop (`Page.run`, loop.go). Its documents and their
frames all run on it. Each of its workers has one of its own
([Workers](#workers)).

- Timers and queued tasks run one at a time, in the order they became due:
  a timer when it is due, a task when it was queued. `Context.post` queues a
  task of a document's, `Page.post` one of the page's. `Page.DoFirst` goes
  ahead of both, for a window's frames and input. After a frame the page's
  own tasks have a turn of up to 100 ms (`firstTurn`): a busy page still
  shows how far it is, and isn't slowed down by more frames than that takes.
- Chrome runs other sites' frames in processes of their own. Here they are
  in a second lane, which gets a quarter of the time while the page has work
  waiting (`asideShare`) and all of it otherwise.
- Idle callbacks run when nothing is due (idle.go).
- The browser's own timers (`addTimer`, `addTask`) have negative ids: pages
  clear ranges of ids.

## Workers

- A dedicated or shared worker has a `Page` of its own (worker_page.go), so
  an event loop and a runtime, on another goroutine. `Page.tab` is the page
  it belongs to. Nothing but messages and the state behind a lock crosses
  between them; post to the other's loop for the rest.
- The workers and ports of all tabs are in one `workerGroup`. Tabs have a
  shared worker together if its URL, name and storage key are the same. Its
  tab is the first one, and another as soon as that one has no object of it
  left (`settle`), so ask `Page.tab` anew each time. A tab that a program has
  set up in its own way (`Page.plain`) keeps its shared workers to itself.
- A worker ends with its last object. A shared worker that was made with
  `extendedLifetime` rests for 30 seconds (`extendedLife`) first, in which a
  page that asks for it gets it back. Its tab may be closed meanwhile.
- Plain data crosses as a `js.Packed` (`Realm.Pack`), which takes over the
  buffers of transferred ArrayBuffers. worker.js makes records of everything
  else, which `exportNeutral` and `importNeutral` carry. MessagePorts are
  connected by a `portBridge`, and a BroadcastChannel reaches the other loops
  of its storage key, those of all tabs and of service workers, through
  `Context.broadcast` (ports.go).
- `serializeWithTransfer` (polyfill.js) clones everything else within a loop,
  a window's message in the realm that gets it. What moves leaves a hole in
  the copy until all of the value is read. A platform object that crosses has
  the hidden methods `cloneSym` and `transferSym`, and for other loops and
  realms `realmCloneSym` with a decoder in `N.realmDecoders`.
- A worker's script, and what its first module imports, are requests of the
  realm that started it (`workerState.outside`): that one's origin, policy
  and referrer count. What it loads later are its own.
- Three things are as in Chrome, for which pages are made, and not as in the
  standard. A classic worker runs a script that the server sends as text/plain
  or another type that a script element takes (`scriptRefused`); modules and
  `importScripts` want JavaScript. A URL of another origin throws in the
  constructor, which pages catch. And the error event of a classic dedicated
  worker that does not compile has the message.
- SharedArrayBuffers cross within an agent cluster whose realms are
  cross-origin isolated (shared_memory.go): the documents of an origin in a
  group of windows, and their dedicated workers. Elsewhere the receiver gets
  a `messageerror` event. `Atomics.wait` and `memory.atomic.wait32` block a
  worker, and throw on a page.
- Web Locks are those of the browser (web_locks.go): the tabs, frames and
  workers of a storage key have one `lockManager`, and hear on their own loop
  what becomes of their requests. A realm that ends gives its locks back.

## Service workers

- All tabs share the registrations of the browser (`swRegistry`, under
  `sw.mu`). A version runs in a page of its own, which is not a tab
  (`newHostPage`). What a document sees of them, `swNotify` and `swPost` tell
  it on its loop, in the order of the changes.
- `register`, `update` and `unregister` are jobs (`swJob`). Those of a scope
  run one after another, and one that installs a version ends with the
  install: `installing` is still there when the promise settles, and nothing
  takes its place. So `unregister` waits for an install, as in Chrome: five
  minutes if that never ends (`swInstall`). Callers that ask for the same as
  the last job share its answer. Activation is not part of a job.
- A document that a worker controls is a client from its start (`swJoin`), with
  scripts or without: a new version waits until it is gone.
- Messages between documents and service workers are those of other workers
  (`exportNeutral`, ports.go), with ports and transferred buffers. Shared
  memory does not reach a service worker, which has an agent cluster of its
  own.
- `swPurge` removes the registrations of a storage key at once, which
  `unregister` never does. It aborts the jobs, interrupts the scripts
  (`halt`), and takes the worker from its documents, whose pending requests
  fail. Only a navigation goes on, from the network.

## Clearing site data

- `siteDataTransport` does what a `Clear-Site-Data` header asks for
  (clear_site_data.go). It is the only place that sees all responses of the
  network, redirects too, and no others: below the HTTP cache and the service
  workers, above the cookies. The response waits for it there.
- It works on a goroutine of the request, not on a loop. What belongs to a
  page's loop, such as `sessionStorage` and open databases, is posted to it.
  That comes before the response, and before what the page does then.
- A request knows its place from its `cookieSite`: `storageKey` is the
  partition that it may clear. A request without credentials clears nothing.
- The HTTP cache has no index by origin. `forget` reads the heads of the files
  of earlier runs once, and notes when it was called: a response to an
  earlier request, such as the one with the header, is not stored after that.

## Styles

- The style sheets of each tree (the document, each shadow root) compile to
  a `cssScope`. It is kept while they stay the same (`cssScopeKey`), and
  extended when others come after them (`cssExtendScope`); what follows from
  a selector alone stays with the selector (`cssSelInfo`). A sheet
  that comes, goes or changes marks its tree only (`cssTreeChanged`):
  a shadow tree's drops the styles of its host's subtree, the document's
  drops all. `cssChanged` is for changes that no rule or computed value
  outlives, such as a declaration edited in place.
- A dropped style is matched again when it is next read. If the same
  declarations match and it inherits the same, the element keeps its
  computed values and its layout style (`keepStyles`, `reuseStyle`), so a
  sheet costs a layout only where it changes something.
- Elements in a slot inherit from it: dropping the styles of a slot drops
  those of its host's children (`dropSlotted`).

- The steps that start animations and transitions (`cssAnimUpdate`,
  `cssTransFlush`) look at the elements `cssState.changed` noted since they
  last ran (`cssDirty`), not at the document. Whatever may style an element
  anew, or have it rendered, must note it: dropping its style does, also when
  it had none. `TestEffectsRandom` compares with looking at every element. A
  DOM change queues the steps; a hovered or focused element, form state and
  the viewport do through `checkLayouts`.

## Runtime and realms

- **One `js.Runtime` per Page** (`Page.jsRuntime`, jsruntime.go). The page's
  top-level document, its frames and its popups all share it, because they
  all run on the page's event loop. **Each Context has its own
  Realm** (`Context.realm()`). `Realm.SetData(c)` links a realm back to its
  Context. Runtime-wide hooks find the Context through `ctxOf(realm)` and
  `Page.currentContext()`. Those hooks are the rejection tracker, the error
  reporter, the module fetcher and import.meta.
- **A child frame's realm is made when something needs it** (`realm.go`):
  its document's first script, a script that reaches in, a listener or an
  event handler attribute, an automation client. Read it through `realm()`,
  `window()`, `native()` and `classes()`, which make it. Code that only acts
  when there is one checks `realmIfMade`; `hasRealm` also counts one still
  to be made. Fire events that may have no listener with `fire` and
  `fireWindow`, or check `unheard` before creating one, and queue Go work
  with `queueTask`, which needs no function object. What a document records
  for its later realm lies in Go: `timingMarks`, `resources`.
- **Objects cross realms directly.** The goja-era membrane, which used
  proxies, is gone. What membrane.go keeps:
  - `incumbent`: the realm of the innermost script on the stack
    (`Runtime.ScriptRealm`), else the Go-side realm stack (`pushRealm`,
    `callIn`);
  - `importValue`: a realm's global object, or another realm's WindowProxy,
    maps to the WindowProxy the receiving realm uses;
  - `Page.ownerOf(o)`: the realm owning an object. It checks, in order,
    `Page.globals`, `Page.proxyFrames`, `Page.classOwner` (host classes),
    then the end of the prototype chain, whose `constructor` is that
    realm's `Object`; this also works for a realm that is gone.
    `foreignTarget`, `foreignNode`, `foreignBrand`, `foreignBytes`, the
    `N.forwardMethod`/`N.foreignNative` helpers and `nodeHome` (main's
    cross-realm helpers) are built on it.
- **Windows seen by the caller.** Every native returns a Window as the
  caller's realm sees it: class members through `boundary`/`callerWindow`,
  `newFn` and `defineAccessor` natives through `mapWindow`. Both use
  `Call.CallerRealm`. A member invoked on a WindowProxy runs on its Window
  (`unwrapProxyThis`, `Call.SetThis`).
- **WindowProxy** (frames.go, `windowFor` / `newWindowProxy`) is a JavaScript
  `Proxy`. Its traps call `windowProxy`'s Go methods, which forward to the
  frame's current Window and enforce cross-origin rules.
- **Node wrappers.** A node has one wrapper per page, kept with the node
  (`Context.wrappers`, shared by the page's realms; `setWrapper`, `wrapper`).
  A wrapper holds its `*html.Node` in the host slot. `nodeOfObj` is therefore
  a brand check that works for wrappers from any realm. Once a realm is
  gone, others make wrappers of their own for its nodes.
- **Gone realms.** `dispose` calls `Realm.SetCallbacksEnabled(false)`: the
  realm's own functions are no longer called back by promise jobs, while its
  builtins and awaits, still used by other realms, run on (as in Chrome).
- **Timeouts.** `Context.guard` sets `Runtime.SetDeadline` when page-level
  JavaScript nesting (`Page.jsDepth`) starts at 0. The deadline is cleared,
  and any interrupt reset, when the nesting is back to 0.
- **Microtasks.** The engine performs a checkpoint when the outermost call
  from Go returns. `microtaskCheckpoint` calls `RunJobs` for jobs that Go
  code queued. Those (`Context.queueMicrotask`: mutation observers, custom
  element reactions) wait for a checkpoint: the end of the running script,
  a script end tag the parser reaches, or the end of the task
  (`Page.endOfTask`). Job exceptions go to the error reporter, which calls
  `reportException`.

## What is kept, and for how long (sidemaps.go)

Pages make and drop nodes, lists, events and frames all the time, and a tab
shows many documents. Nothing may outlive what it is about:

- **No Go map with nodes or script objects as keys** outside a layout or a
  style pass: it would keep every node a page ever made, with its tree and
  its script object, also when a value is all that refers to the key. Use a
  `nodeMap[V]` or a `js.ObjectMap[V]`. Their entries lie in a list at the
  node or object (`internal/side`), so an entry goes with its key even when
  the value refers to it. That is why the tree has its own node type,
  `scout/html`: `x/net/html`'s with a place for that list.
- `weakList` and `nodeList` list objects without keeping them, for the few
  places that visit all (images waiting for a download, media elements).
  What must go on without a reference, such as a playing audio element,
  is held by what runs it (`htmlState.busyMedia`, timers).
- State a cache depends on counts its changes (`stateMap`).
- A realm's compiled scripts and their inline caches belong to the realm.
  The runtime, which lives as long as the tab, wipes its empty stacks after
  each task.
- `append(s[:i:i], s[i+1:]...)` keeps the array when it drops the only
  element; `without` does not.

`TestDiscarded` and `TestPagesFreed` check this: give new features a line
there.

## Classes (context.go)

- `c.defineClass(name, parent, ctor)` and `c.defineExoticClass(..., *js.Exotic)`
  create one `js.Class` per Context and install it in that Context's realm.
  The Go closures in a class capture `c`.
- Constructors have the type
  `func(call *js.Call, this *js.Object) (*js.Object, error)`. `this` is the
  new instance, with its prototype already taken from new.target. Return nil
  to keep `this`, or return another object.
- `ClassSpec.Call` throws "Please use the 'new' operator...". Calling a
  constructor without `new` therefore throws, and `requireNew` is a no-op.
- Methods are `js.Func` (`func(*js.Call) (js.Value, error)`). Getters are
  `func(this js.Value) (js.Value, error)`. Setters are
  `func(this, v js.Value) error`.
- Every member goes through `c.boundary`, which converts a `*hostThrow`
  panic into the native's error result and maps a returned Window to the
  caller's view.
- A member invoked on another live realm's platform object (or global) runs
  that realm's native of the same class and name (`foreignOwner`,
  `forwardMember`, `class.members`): the object's state lives in its realm.
- Methods and setters are also `[CEReactions]` scopes (custom elements).

### Throwing

- Natives **return errors**: `js.TypeError(...)`, `js.DOMException(name, msg)`,
  `js.Throw(value)`, `*js.Exception`.
- Deep helpers such as `thisNode`, `throwType`, `throwDOM` and the `must(...)`
  wrappers around engine calls instead panic with `*hostThrow`. A binding
  boundary (`catchThrow`) turns that panic into the error result. Never let
  a `*hostThrow` reach the engine.
- Exotic hooks have no error result. They recover with `dynRecover`, which
  calls `Runtime.Throw`.
- Any other Go panic inside a native is a crash.

### Dynamic objects (dynobj.go)

The goja-era code used `goja.DynamicObject` types: NodeList,
HTMLCollection, NamedNodeMap, DOMTokenList, CSSStyleDeclaration, the CSS
lists, DOMStringMap, Storage, and the named-property objects of documents,
forms and windows. These types keep their `Get/Set/Has/Delete/Keys`
methods. They back exotic host objects:

- `c.newDynamic(kind, d, proto)` creates the object.
- Indexed types implement `dynLen()`.
- `kind` selects the indexed getter and setter, the named setter and
  deleter, `[LegacyOverrideBuiltIns]`, and whether named properties are
  enumerable.
- A named setter whose `Set` declines a write returns `js.NotHandled`. The
  engine then continues with the ordinary algorithm: a prototype setter
  such as `style.cssText`, or an own expando property.

## Helpers (internal/jsport)

The bindings call short unexported helpers:

- conversions: `toStr`, `toNum`, `toInt`, `toObj`, `exportValue`, `toValue`,
  `exportTo`;
- property access: `jsGet`, `keysOf`, `protoOf`, `defineData`,
  `defineAccessorProp`;
- functions: `newFn`, `assertFunction`, `jsConstruct`;
- errors: `must`, `throwErr`, and the others.

They are implemented in `internal/jsport`, which the other packages use
directly; `browser/jsbind.go` has the short names. `catchThrow` has to call
`recover` itself, so it is a copy of `jsport.CatchThrow`.

Conversions that run user code (`toStr` of an object, `jsGet` of a getter)
throw through `*hostThrow`. Use them only inside bindings, or defer
`catchThrow`, as the reporting functions do.

`toValue` wraps any other Go value in an opaque host object, which
`exportValue` unwraps. This is how webcrypto passes its keys around.

## Scripts and modules

- **Page parsing.** A navigated HTML document starts empty, and `load`
  (scripts.go) runs the incremental parser on its source (liveparse.go,
  internal/htmlparse), mirroring the parser's tree into the DOM. The parser
  stops at each script end tag to run the script; `document.write()` from
  it feeds the input at the insertion point after the script. While a
  parsing-blocking script (or a style sheet blocking scripts) downloads,
  the parser returns to the event loop and a task resumes it; a style
  sheet's load event comes after that task. A long document is parsed
  over several tasks (`parserBudget` tokens each), so timers and observer
  callbacks run in between. Mutation observers, custom elements and
  `<template for>` patches therefore see the parser's own insertions. When
  the parser starts waiting for a script, or first yields to the event
  loop in a long document, a speculative parser (speculate.go;
  `Parser.Speculate` copies the parser's state) parses the input not
  parsed yet on another goroutine, as Chrome's preload scanner reads
  ahead, and the scripts, script preload hints, style sheets and images
  (with `LoadImages`, or when the page is painted; not `loading=lazy`
  ones) it finds are fetched ahead, once per URL; the first element
  asking for one of those URLs takes its download, and painting takes the
  images' (image_loader.go). With `LoadImages` the images of a document
  share their downloads (image_resource.go): elements, `new Image()`,
  hints and painting. Lazy ones download when the viewport comes near
  (html_image_lazy.go), and a source set is chosen from by the display's
  density, again when the viewport or the density changes. The whole
  response body is fetched before parsing starts. XML documents are still parsed whole and
  replayed node by node (`loadTree`).
- **Style sheets that load** (css_link.go) never block the event loop: a
  script that measures sees the page without them. The scripts after a sheet
  the parser inserted wait for it (`cssBlocksScripts`: parsing-blocking and
  deferred ones), the parser waits at one in the body (`cssPauseParser`), and
  the page is not rendered before those of its head are there
  (`cssRenderBlocking`); a sheet blocks as long as those it imports. As the
  last one arrives, `cssArrived` has these go on, each in a task, and then
  fires the load event. A frame that is not to be rendered yet leaves its
  place empty.
- **Classic page scripts** run with `Realm.RunScript`. They are compiled per
  runtime, so page code does not intern names in the process-global atom
  table. The platform's own files (`polyfillFiles`) are compiled once, on
  first use, with `js.CompileBuiltin`; internal snippets run with
  `Realm.RunBuiltin`. Either way their functions print as native code and
  their frames stay out of `Error.stack`, as Chrome's platform code does,
  and the members of their classes are enumerable, as WebIDL has them.
- **Platform files run when a page needs them** (platformfiles.go). A
  window's realm runs the lazy ones (IndexedDB, WebGL, WebRTC, media, SVG's
  interfaces...) when something first uses a property they define. Until
  then the property is a placeholder of a `js.LazyGroup`, in its place and
  with its attributes, so a page can't tell. Workers run every file.
  - `platformfiles.txt` says what each file reads and defines. After a
    change run `UPDATE_PLATFORMFILES=1 go test ./browser -run
    'TestPlatformFiles$'`; the test fails when the table is stale.
    `TestLazyRealm` compares whole realms with and without lazy files.
  - A file gets the globals it uses by name, as they were before the page's
    scripts: a page that replaces `Promise` or `Object.keys` changes nothing
    in the platform. So write `Blob`, not `G.Blob`; `G` is for accessors
    (`G.document`) and definitions. `N.global(name)` gives what a later or a
    lazy file defines, `N.hasRun(file)` says whether that file ran, so that
    a brand check need not run it.
  - A lazy file may only change the window, `N`, `N.realmDecoders` and the
    objects the table names. Anything else belongs in a file that always
    runs.
- **ES modules** are native.
  - `runModule` calls `Realm.LoadModule`.
  - The runtime's `ModuleFetcher` is `Page.fetchModule`. It resolves the
    specifier with the import map, then fetches through the page.
  - `loadModuleGraph` prefetches the static graph before a module script
    becomes ready, so the engine then links it synchronously.
  - `import()` goes through the same fetcher. It always runs from a task of
    its own (`Runtime.SetImportScheduler`, `Page.importScheduler`), so even
    a module map hit settles after already queued tasks.
  - `import.meta.url` is preset by the engine. `Page.importMetaHook` adds
    `resolve()` and strips the fragment that makes inline module names
    unique.
- Error messages keep Chromium's wording: the class layer, `v8Message`,
  and the engine's own messages.

## Frames and observers

- `rendering.go` makes a document's frames: animation frame callbacks, which
  all get the frame's time, then the observers of its layout. They lie on a
  60 Hz grid from the time origin, and one is made only when callbacks or
  observers wait for it. `Context.addTask` runs Go code from the timer queue.
- `ResizeObserver` and `IntersectionObserver` (`observers.js`) look at the
  layout in a frame. `Page.checkLayouts` compares, after every task, the
  counts of what a layout depends on (`layoutGen`: mutations, sheets, element
  states, scroll positions, fonts, the viewport, and those of the enclosing
  documents), so a document at rest makes no frames, whatever changed it.
  `observe.go` measures boxes and intersections on the layout itself;
  observers of a page whose layout is slow wait in between (`observeRest`).
  While animations run they look every few frames, from timers that
  `Page.WaitIdle` does not wait for (`jsTimer.quiet`).
- Mutation observers (`mutation_observer.go`) are registered at the nodes they
  observe, as in the DOM standard: a change looks at the nodes above it only,
  and an observer goes with its nodes.
- `Page.SetVisible(false)` hides a page, as the desktop app does for the tabs
  behind and a minimized window: `visibilitychange`, no frames, and after
  10 s script timers at whole seconds only, unless it plays sound.
  `testdata/observers` has pages with what Chrome logs for them.
- A cross-origin document in a frame is told the size of its viewport in the
  outer document's frames (`sizeFrames`), so reading its own layout does not
  lay out the page around it. Painting uses the size of the moment.

## WebGPU and WebGL

- `webgpu` owns devices, buffers, texture views, bind groups, pipelines,
  render bundles and command buffers. A pass records each draw or dispatch
  with its bindings. Queue submission validates all referenced resources
  before running the commands. Each dispatch has its own usage scope,
  while draws and bundles in a render pass share one.
- `webgpu/wgsl` resolves WGSL types, bindings and entry points, computes
  buffer layouts and builds checked shader trees. Runtime array lengths
  and the byte limits for WGSL buffer views come from the bound range.
  `gpu/shader` defines those trees and the linker. It also compiles
  WebGL's GLSL ES 1.00 and 3.00. The GLSL checks against Chrome remain
  in `webgl/glsl`.
- `gpu.Driver` provides rendering and resource operations.
  `gpu.ComputeDriver` adds compute. `Options.WebGPU` supplies a driver
  for each adapter and WebGL context. `Options.WebGL` can override the
  choice for WebGL. Both APIs submit checked commands directly to the
  shared drivers. The old `webgl` driver types remain available as aliases.
- `gpu/soft` lowers shaders to a vector machine that processes 64 vertices,
  fragments or compute invocations at once. Independent tiles render in
  parallel. Independent compute waves also run in parallel. Dispatches
  with shared memory or atomics and tiles with fragment storage writes
  run in order. A barrier suspends each wave until the others arrive.
- `gpu/metal` lowers shaders to Metal Shading Language and submits them
  through the system Metal framework on Apple silicon. The `metal` build
  tag selects this driver by default, with software fallback.
- With `timestamp-query` enabled, pass timestamps come from completed
  Metal command buffers or the software driver's monotonic clock.
  Query resolution rounds these to 100 microsecond intervals.
- `gpu.js` installs the Web IDL prototypes. `webgpu*.go` converts
  descriptors, manages error scopes, promises and mapped ranges, and
  presents canvas textures. The current texture expires at the end of
  the frame. An `OffscreenCanvas` transferred to a worker shares the
  placeholder canvas's surface. WebGPU and WebGL share the image source
  checks in `canvas.js` for texture uploads from images, canvases and
  `VideoFrame` objects.
- `webgl` handles WebGL state, validation and errors. `webgl.go`,
  `webgl_calls.go` and `webgl_extensions.go` connect it to JavaScript.
  `endGLFrame` presents the drawing buffer and clears it before the next
  draw unless the page asked to preserve it.

## What pages see

The default User-Agent identifies Scout. The DOM interfaces follow
Chrome's object layout across profiles. A Chromium profile also exposes
client hints and `window.chrome`. Independently, `Browser.SetAutomated`
controls the value of `navigator.webdriver` in all pages and frames,
including those already open.

After the polyfills run, `Context.install` finishes setting up the interfaces.

- `Realm.NameBuiltins` gives anonymous natives V8's names ("x",
  "get x") and takes `prototype` and [[Construct]] from built-in methods.
- `arrangeGlobal` (window_surface.go) gives the window the shape of a
  [Global] interface: members are enumerable own properties in Chrome's
  order, interface objects and ECMAScript globals are not enumerable, and
  `SharedArrayBuffer` exists only in cross-origin isolated groups of
  windows (COOP/COEP).
- `conformSurface` (surface.go) gives every interface object, prototype
  and namespace Chrome's shape from `chromesurface.txt`: its own keys in
  Chrome's order, Chrome's enumerable attributes (operations and
  attributes are, `constructor` is not) and Chrome's method lengths. The
  engine gives its builtins V8's order the same way (`js/v8order.txt`).
  The table also records Chrome's shared functions (`@@iterator` is
  `entries`, `values` or `Array.prototype.values`), which conformSurface
  applies, defining the members scout lacked. `tools/chromesurface`
  regenerates both tables from Chrome.
- The window's attributes follow WebIDL: `[LegacyUnforgeable]` ones
  (window, top, document, location) are not configurable, and assigning a
  `[Replaceable]` one replaces it with a data property
  (`Context.defineReplaceable`).
- Errors read as Chrome's: an "Illegal constructor" TypeError thrown by the
  polyfills is renamed by the engine to "Failed to construct 'X': ..." for
  the built-in class constructed, host classes say the same, and the
  engine's own messages follow V8's ("Method Date.prototype.x called on
  incompatible receiver #<Foo>", rendered without running page code).
  Called without new, an interface object throws Blink's TypeError:
  "Illegal constructor" for an interface without a constructor, else
  "Please use the 'new' operator"; `chromesurface.txt` marks which
  (`!illegal`, `!new`) and conformSurface sets it
  (`Object.SetInterfaceCall`).
- SVG presentation attributes (fill, stroke-width, font-size...) and the
  geometry attributes of shapes (x, width, r...) are in the cascade, at
  author level before every author rule (css_hints.go), so computed
  styles and `isPointInFill`/`isPointInStroke` see them. SVGPoint and
  SVGMatrix are interfaces of their own, as in Chrome, not DOMPoint and
  DOMMatrix.
- The polyfills' internals stay out of sight: their hooks on platform
  prototypes (structured clone, transfer) are keyed by hidden symbols
  (`Realm.NewHiddenSymbol`), which no key list shows and no proxy trap
  sees, and their state lives in private fields and host data, not in
  own properties (TreeWalker, NodeIterator, MutationRecord).
- The device profile (automation_profile.go) derives from the User-Agent
  the navigator, screen, client hints, media features (hover, pointer,
  resolution, color-gamut), plugins and `window.chrome`.
- `Options.MediaCapture` supplies encoded camera and microphone samples,
  and `Page.SetMediaHost` supplies decoding and presentation for HTML media
  elements, including live tracks assigned through `srcObject`. A backend
  implementing `DeviceCapture` also supports named input selection and
  can provide PCM to a connected Web Audio analyser. Capture sessions
  for the same device are shared within a document. `MediaRecorder`
  packages a single Opus or AAC microphone track without transcoding.
- `Options.WebRTC` enables IPv4 and IPv6 ICE, STUN, TURN, and Scout's
  DTLS-SRTP transport. ICE restarts can replace the candidate pair
  while the existing media session stays in place.
  With it disabled, descriptions and signaling remain available without
  an active network transport.
- `Options.MediaSettings` can further restrict these capabilities across
  browsers. Scout's desktop app shares one instance across regular and
  private windows. Enabling takes effect in new documents. Disabling
  cancels the selected feature in open documents, including live streams
  or connections. Neither setting controls ordinary media playback.
- `Page.SetPasskeyProvider` enables modal WebAuthn sign-in
  (credentials.js, passkey.go). The browser checks the top-level origin,
  relying party ID and assertion. The window handles account selection
  and verification. With no provider the page has no authenticator.
- For unavailable hardware or services, Scout models how Chrome behaves
  without them. Examples include push, sync and background fetch with no push service
  or installed app (swservices.js), no gamepad, no report, no paint timing.
- The time zone (timezone.go) is per page: `Options.TimeZone`,
  `Page.SetTimeZone`, CDP `Emulation.setTimezoneOverride`, BiDi
  `emulation.setTimezoneOverride`.
- `Intl` and the `toLocale*String` methods use the profile's first
  language (`navigator.language`) as the default locale
  (`Runtime.SetLocale` in jsruntime.go). `Intl` is the engine's
  (js/internal/intl), with Chrome's locale lists and data, and is
  realized per realm on first use.
- Requests carry what Chrome sends: fetch metadata (fetch_metadata.go),
  per-destination Accept headers, the referrer that the policy allows, and
  the client hints a site asked for with Accept-CH, delegated to others
  with Permissions-Policy, a navigation again if a Critical-CH hint was
  missing (client_hints.go).
- Responses may come in gzip, deflate, Brotli or Zstandard
  (content_coding.go, internal/codec). Bodies of `fetch` and
  `XMLHttpRequest` are read as they arrive (fetch_stream.go); a response
  that is complete within a moment is handed over whole.
- What a document may load and run is up to its policy container
  (security_policy.go): its Content Security Policies (csp.go, from the
  headers, `<meta>` and the document that made it), mixed content and
  `upgrade-insecure-requests`. Every request goes through `Page.admit`
  before a service worker, a preflight or the cache can answer it, and again
  for each redirect: upgrades, mixed content, CSP, `form-action`, HSTS
  (hsts.go, kept in the profile), then the content blocker, the page's
  request filter and `Hooks.Request` (hooks.go), which see the final URL. A
  new kind of request sets `client` (or `owner`) and its `typ`, and
  `cspDirective` knows its directive. What only the element knows (nonces,
  integrity, whether the parser made it) is asked where the element asks:
  scripts.go, css_link.go. Inline code goes through `inlineAllowed`, `eval`
  through the engine's `SetCodeGeneration` hook; an automation client's code
  and isolated worlds are exempt. Not there: Trusted Types, `report-to` and
  an HSTS preload list.
- A document's sandbox (sandbox.go) is fixed when it is made: the flags of
  its iframe, of the documents around it or that opened it, and of its
  policy. A window that a sandboxed document opens is sandboxed for good,
  as in Chrome (`Page.SetSandbox`: the desktop, CDP and agents, which show it
  in a new page). Where it shows in its opener's page (`Page.OpenHere`: the
  web app has a single tab), the sandbox is part of the history entries: it
  goes on with links and reloads and ends with going back or an address that
  the user types. A response that must not be framed (`X-Frame-Options`,
  `frame-ancestors`), or that is refused, leaves an empty document of an
  opaque origin, and the frame's load event fires as in Chrome.
- Scripts' requests to other origins follow CORS (cors.go): a preflight
  goes ahead of one that a form or link could not make, redirects are
  checked, and documents without an address of their own (srcdoc, blank,
  sandboxed) request with the origin they have.
- `Options.Device` is the computer a person uses the browser on (device.go):
  its cores, memory and system version. `Page.SetWindow` tells where the
  window is and what screen it is on. Without them, a page sees the
  profile's.
- `performance.now()` is coarsened to 100 µs.

`fingerprint_test.go` and `fetch_metadata_test.go` check these against
Chrome's values.

Automation clients are not visible either:

- Isolated worlds (world.go): a document's Context holds the document's
  state in an embedded `*docState`, shared by its main world and the
  isolated worlds automation clients create (CDP `Page.createIsolatedWorld`
  and `worldName`, `Runtime.addBinding`'s `executionContextName`, BiDi
  sandboxes). Each world is a Context with its own realm, built-ins, DOM
  interfaces and wrappers. A listener of any world hears events of all,
  with an Event object of its own world, and values handed out by shared
  state (an event's target, a mutation record's nodes) are converted to the
  receiving world (`Context.own`). `Page.AddWorldInitScript` and
  `Page.AddWorldBinding` set up a world in every new document.
- The front-ends' own helper scripts run in a private world
  (`Context.PrivateWorld`): an element's rectangle, an XPath or
  accessibility lookup, the active element, clearing a control. It is an
  isolated world that no client lists or hears of (no
  `ContextCreatedEvent`, not in `IsolatedWorlds`) and that runs none of the
  scripts and bindings clients add. A page that wraps
  `getBoundingClientRect`, `document.evaluate` or the `activeElement`
  getter sees none of these calls, as no page sees Chrome's native code.
  Scripts the client sends (CDP `Runtime.evaluate`, WebDriver Execute
  Script, BiDi `script.evaluate`) and WebDriver's Get Element Property stay
  in the page's world.
- DOM edits are native (automation_edit.go): CDP `DOM.setAttributeValue`,
  `removeAttribute`, `setNodeValue`, `setOuterHTML`, `removeNode`,
  `setAttributesAsText`, `setFileInputFiles` and `Page.setDocumentContent`,
  and WebDriver's and BiDi's file selection call no method, getter or
  constructor of the page. The page sees only what the edit causes:
  mutation records, custom element reactions and the trusted events Chrome
  fires (a file selection's `input` and `change`). The agent's input
  (`CommitValue`, `PickOption`, `ClearEditable`, `Wheel`) fires the trusted
  events of a user's pick, delete or wheel turn.
- Logging and serializing values run no page code: the console text, CDP
  RemoteObjects and BiDi remote values use the js package's inspection API
  (`PeekOwn`, `PeekKeys`, `ProxyTarget`, ...) instead of getters, Proxy
  traps and `toString`. BiDi reads ordinary objects' properties with
  [[Get]], as the spec and Chrome do.
- Dispatched input looks like a user's (input_mouse.go). CDP
  `Input.dispatchMouseEvent`, WebDriver actions and BiDi
  `input.performActions` drive one mouse. It produces Chrome's event
  sequence: `pointerrawupdate`, then the pointer boundary events, then the
  mouse ones (`relatedTarget` set; enter and leave only where someone
  listens for them), then `pointermove` and `mousemove`.
  - Attribute values follow Chrome:
    - `screenX/Y` include the window's place and its frame;
    - `offsetX/Y` are relative to the padding edge;
    - `layerX/Y` are relative to the enclosing layer;
    - `movementX/Y` are the distance from the last position;
    - the "no button" value is -1, which `MouseEvent.button` shows as 0;
    - pointer events have detail 0, `persistentDeviceId` 1 and the
      driver's force as pressure;
    - `click`, `auxclick` and `contextmenu` are non-primary PointerEvents
      in whole pixels;
    - `sourceCapabilities` is the window's `InputDeviceCapabilities` on
      mouse, keyboard and input-caused focus events, and null on pointer
      events.
  - Pointer capture retargets the pointer (`gotpointercapture` and
    `lostpointercapture`). A canceled `pointerdown` suppresses the
    compatibility mouse events and focus.
  - A release without a click count clicks nothing.
  - Wheel events carry Chrome's `wheelDelta`. They are cancelable only
    when a listener is not passive; scroll-blocking listeners on the
    window, document, root and body are passive by default. A wheel that
    is not canceled scrolls.
  - Activations without a pointer have `pointerId` -1 and no position.
    This covers `click()`, Enter (on keypress), Space (on keyup) and
    implicit submission. A label forwards its click's pointer and position.
  - Tab past either end leaves the page and comes back, as in headless
    Chrome.

`world_test.go`, `input_mouse_test.go`, `cdp/serialize_test.go`,
`webdriver/bidi_serialize_test.go`, `TestCDPFlow`, `TestHelpersInvisible`
and `TestAgentInputTrusted` check this.
