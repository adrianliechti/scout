# scout

A headless browser for AI agents, written in Go. The default build and
the Metal backend run without cgo.

scout loads web pages, runs their JavaScript and gives you the result as
Markdown, plain text, HTML, a compact agent view with numbered interactive
elements, or a screenshot. It runs as a command-line tool, as a
[Model Context Protocol](https://modelcontextprotocol.io) server, as a
Chrome DevTools Protocol server for Puppeteer, Playwright and chromedp, as a
WebDriver server (classic and BiDi) for Selenium, WebdriverIO and Puppeteer,
or as a Go library.

- **Its own JavaScript engine.** [`scout/js`](js/README.md) compiles source
  to bytecode, and what runs often to machine code on x86-64 and ARM64
  (Linux, macOS and Windows). It supports ES2023+, modules and Temporal,
  and passes over 99% of test262 outside `intl402`. `Intl` formats with
  CLDR locale data the way Chrome does.
- **Its own WebAssembly runtime.** [`scout/wasm`](wasm) validates modules
  and compiles them to machine code on x86-64 and ARM64 (Linux, macOS and
  Windows), and to bytecode for an interpreter elsewhere. It has
  WebAssembly 3.0's garbage collection, typed function references,
  exceptions (the legacy ones too), tail calls and SIMD, threads, and the
  JavaScript side of it: string builtins and Promise Integration. Structs
  and arrays have a heap of their own, and compiled JavaScript calls
  compiled functions without going through Go.
- **DOM and Web APIs.** HTML parsing, the CSS cascade and selectors, events,
  forms, shadow DOM and custom elements, mutation, resize and intersection observers,
  `fetch`, XHR, WebSocket, workers and service workers, WebAssembly,
  IndexedDB, the origin private file system, Web Crypto, XPath, the
  Navigation API, cookies and storage.
- **Layout and painting.** An approximate CSS layout engine (block, inline,
  flex, grid, tables, positioning, anchor positioning, containment and
  content-visibility, ruby and emphasis marks, vertical writing modes and
  logical properties, transforms) gives elements real geometry
  for hit testing and renders screenshots, with filters, backdrop-filters,
  blend modes and clip-path shapes painted as Chrome paints them. Text is
  set in the page's web fonts (`@font-face` with TrueType, OpenType, WOFF
  and WOFF2, variable fonts and `unicode-range` subsets, as Google Fonts
  serves them) and in embedded fonts metric-compatible with Arial, Times
  New Roman and Courier New; emoji in the system's color emoji font
  (Noto Color Emoji, Apple Color Emoji, Segoe UI Emoji), in the page and
  in canvas text, as Chrome sets and draws them.
- **WebGPU and WebGL.** Pages and workers can run WGSL compute shaders,
  render 3D scenes and read results back. The same software and Metal
  drivers also draw WebGL 1 and 2.
- **[PDF viewing](#pdfs).** Scout paints PDF pages, including scans, and
  exposes their text and links to users and agents.
- **Built for agents.** The page is a short text view in which every
  interactive element has an `[id]`. Each action reports what happened:
  `navigated to …`, `page changed`, or `no change`.

## Build

scout needs Go 1.27.5 or newer.

```sh
go build -o bin/ ./cmd/...
```

This builds `bin/scout` (the command line and the `mcp`, `cdp` and `driver`
servers) and `bin/sjs` (a JavaScript shell).

WebGPU and WebGL use the built-in [software driver](gpu/soft) by default.
On Apple silicon Macs, `go build -tags metal -o bin/scout ./cmd/scout`
selects [Metal](gpu/metal) for rendering and compute, falling back to
software if Metal cannot open. Both builds work with `CGO_ENABLED=0`.
See the [Three.js test and benchmark](test/webgpu/README.md) to compare
the drivers on the same page.

### Releases

From the repository root on macOS, use Task, GoReleaser v2.19+ and the Xcode
command line tools. Run `task release -- --snapshot` to build the CLI and
[Scout](app/desktop) in `dist/cli` and `dist/app` without publishing.

To publish, check out a clean `vX.Y.Z` tag and set `GITHUB_TOKEN` with
write access to `adrianliechti/scout`, `adrianliechti/homebrew-tap` and
`adrianliechti/scoop-bucket`. Run `task release` for both packages on the
same GitHub release, or use `task release:cli` and `task release:app`
individually. Homebrew gets `scout-cli` and `scout-app`. Scoop gets
`scout` and `scout-app`.

The macOS app and CLI use the **Scout** certificate pinned in
`scripts/macos-release-identity`. The release Mac needs that certificate and
its private key in Keychain. Local builds and snapshots can use an identity
created by `task setup:signing`. This command never changes the pin.
To test release signing on a clean tag without uploading anything, run
`task release -- --skip=publish,announce`.

Scout releases are not notarized by Apple. On macOS, the Homebrew casks
verify the identifier and pinned certificate before clearing quarantine
on `Scout.app` or the `scout` executable. This skips Gatekeeper's first-launch
check for those files. Only install from a tap you trust. Direct downloads may still trigger a
[macOS verification warning](https://support.apple.com/en-us/102445).

## Command line

```sh
scout <command> [flags] <url|file|-> [args]
scout <server> [flags]
```

| Command | Output |
|---|---|
| `markdown`, `md` | page content as Markdown |
| `text` | page content as plain text |
| `html` | the DOM serialized as HTML, after scripts ran |
| `state` | what an agent sees: content plus interactive `[id]`s |
| `eval` | the value of a JavaScript expression evaluated in the page |
| `screenshot` | a PNG or JPEG of the page |

The page is a URL (`https://` is added when the scheme is missing), a
local HTML or PDF file, or `-` for HTML or PDF on stdin. Only a local path
or an explicit `file:` URL enables file access for that run. Use trusted
files only.

Markdown and text follow the layout, not just the tags: what is displayed
as a block gets a line of its own, pieces of text rendered apart are kept
apart, and blocks rendered side by side (a navigation bar, table cells)
share a line. Text a reader can't see is left out: `visibility: hidden`,
closed menus and accordions, off-canvas panels and skip links. Text written
for screen readers stays, and so does content scrolled out of view in a
scroller or carousel, or that `content-visibility: auto` skips while it is
off screen. Tables that lay out the page become rows of text;
tables of data become Markdown tables. The page's Markdown starts with its
metadata (title, site, author, publication date, language, description)
as YAML front matter; `-meta=false` leaves it out.

```sh
scout md example.com
scout md -selector main -images https://go.dev/doc/
scout state -wait-for '#results' 'https://duckduckgo.com/html/?q=scout'
scout eval https://example.com 'document.querySelectorAll("a").length'
scout screenshot -full -scale 2 -o go.png https://go.dev
curl -s https://example.com | scout text -
```

Reading commands take their snapshot shortly after `DOMContentLoaded` and
then stop the page's scripts. For pages that render late, use `-until load`,
`-until idle`, `-wait 2s` or `-wait-for SELECTOR`. `-no-js` skips
JavaScript entirely, which is fastest for server-rendered pages. Run
`scout help` for the commands, and `scout help <command>` for the flags of
a command or server.

When a site's bot check rejects scout, `-trace-probes FILE` writes what the
page's scripts looked at: every native call, and every computed property
read or `in` test on a browser object, with the values scout returned.
Compare them with what Chrome returns for the same expressions.

```sh
scout eval -trace-probes probes.txt https://example.com 'document.title'
```

| Server | Protocol |
|---|---|
| `mcp` | Model Context Protocol tools for AI agents |
| `cdp` | Chrome DevTools Protocol, on 127.0.0.1:9222 |
| `driver` | WebDriver classic and BiDi, on 127.0.0.1:4444 |

### PDFs

Open a PDF link like any page. For a local file in the [desktop
app](app/desktop#viewing-pdfs), choose **File → Open PDF…**. Scroll,
select text, follow links, or append `#page=2` to a URL or CLI file path
to jump to page two. Each sheet is a `section` with a one-based
`data-page` attribute.

```sh
scout text report.pdf
scout md -selector '[data-page="2"]' report.pdf
scout screenshot -selector '[data-page="1"]' -scale 2 -o cover.png report.pdf
scout text - < report.pdf
```

The [reader](internal/pdf) and [painter](paint/pdf.go) run in Go. Scout
indexes page sizes and links, then loads the requested page and nearby
pages as you scroll. Large local PDFs are read directly from disk.
Large streamed inputs use a private temporary file. Network PDFs finish
downloading before the viewer opens and have a 1 GiB temporary storage
budget per response. Local files and stdin have no file-size cap.
Searching or extracting the whole document loads the remaining pages.

The same viewer handles PDF frames and PDF sources in `object` and
`embed`. In Go, use `Page.Navigate` for a URL, `Page.SetPDF(ctx, data)`
for bytes or `Page.SetPDFReader(ctx, r)` for a stream. Attachments keep
the usual download behavior.

Scout reads the document's existing text layer. Scans without one can
be viewed, but Scout doesn't perform OCR. The reader supports up to
4,096 pages and limits decompression, image size and drawing complexity.
It doesn't run PDF JavaScript or open encrypted files.
JPEG 2000 and JBIG2 images are unsupported. Some fonts and advanced
graphics may render differently or be missing.

### Content blocking

Filtering is off by default. Pass `-config settings.json` to a page
command or a server to opt in. You can use the [desktop settings
file](app/desktop/README.md#settings) or a JSON file containing just the
filters you want.

```json
{
  "privacy": {
    "cookie_banners": true,
    "trackers": true
  }
}
```

```sh
scout text -config settings.json https://example.com
scout cdp -config settings.json
```

Other list switches are `ads`, `social` and `annoyances`.
Each command loads the selected [EasyList](https://easylist.to/) and
[Fanboy](https://secure.fanboy.co.nz/) lists at startup. It refreshes
expired copies and keeps cached lists available offline. The CLI uses
only the privacy settings from the specified file.
The desktop's Developer switches and [password manager](app/desktop/README.md#passwords)
have no effect on CLI commands or servers.

Scout blocks matching subresource requests and hides matching elements
from rendering, text and Markdown. The elements remain in the DOM and
HTML. The filter lists never click consent buttons. The separate
`cookie_consent` option enables Scout's built-in responder. It prefers
rejecting optional cookies or accepting only necessary ones. **It may
accept all cookies** if neither option is recognized. Scout supports
common Adblock Plus network, CSS and exception rules. It skips unsupported
modifiers, scriptlets, redirects and extended selectors. Some sites may
still show notices or require a choice before you can use them.

## MCP server

`scout mcp` gives an AI agent a browser through MCP tools. By default it
speaks MCP over stdin and stdout:

```json
{
  "mcpServers": {
    "scout": { "command": "/path/to/bin/scout", "args": ["mcp"] }
  }
}
```

With `-port` it serves streamable HTTP instead, and each client session
gets its own tabs:

```sh
scout mcp -port 8931
```

```json
{
  "mcpServers": {
    "scout": { "type": "http", "url": "http://127.0.0.1:8931/mcp" }
  }
}
```

Tools: `browser_navigate`, `browser_state`, `browser_click`, `browser_type`,
`browser_select`, `browser_press`, `browser_scroll`, `browser_back`,
`browser_wait`, `browser_markdown`, `browser_search`, `browser_find`,
`browser_eval`, `browser_screenshot`, `browser_tabs`, `browser_switch_tab`
and `browser_close_tab`.

To restrict the agent to some sites, use `-allow-domain` and
`-block-domain`. They cover subdomains, and everything the pages request:
links, redirects, forms and popups as well as scripts, style sheets, images,
frames, `fetch` and WebSockets. A page that needs files of other sites, such
as a CDN, works in full only when those are allowed too.
`-no-eval` removes the JavaScript tool.

## CDP server

`scout cdp` serves the Chrome DevTools Protocol, so existing automation
scripts can drive scout:

```sh
scout cdp -addr 127.0.0.1:9222
```

```js
// Puppeteer
const browser = await puppeteer.connect({ browserURL: "http://127.0.0.1:9222" });

// Playwright
const browser = await chromium.connectOverCDP("http://127.0.0.1:9222");
```

## WebDriver server

`scout driver` is a [W3C WebDriver](https://www.w3.org/TR/webdriver2/)
server, like chromedriver, and every session gets its own browser.
[WebDriver BiDi](https://www.w3.org/TR/webdriver-bidi/) runs on the same
port with no extra flag: a classic session that asks for
`webSocketUrl: true` gets a WebSocket, and BiDi-only clients connect to
`/session`. Window handles are the BiDi context ids and element ids are the
BiDi `sharedId`s, so one session can mix both protocols.

```sh
scout driver -addr 127.0.0.1:4444
```

```python
# Selenium
driver = webdriver.Remote("http://127.0.0.1:4444", options=webdriver.ChromeOptions())
```

```js
// WebdriverIO
const browser = await remote({ hostname: "127.0.0.1", port: 4444, capabilities: { browserName: "chrome" } });

// Puppeteer over WebDriver BiDi
const browser = await puppeteer.connect({ browserWSEndpoint: "ws://127.0.0.1:4444/session", protocol: "webDriverBiDi" });
```

BiDi covers sessions, user contexts, browsing contexts (navigation,
history, the context tree, `locateNodes`, screenshots, viewports, prompts),
scripts (evaluation, preload scripts, channels, realms), logs, network
events and data collectors, cookies, and input. Network interception and
printing are not supported.

## Go library

```go
b := browser.New(browser.Options{})
defer b.Close()

s := agent.New(b, agent.Options{})
defer s.Close()

if _, err := s.Navigate(ctx, "https://example.com", false); err != nil {
	log.Fatal(err)
}

state, err := s.State(ctx, agent.StateOptions{})
if err != nil {
	log.Fatal(err)
}
fmt.Println(state) // page content, interactive elements marked [1], [2], …

res, err := s.Click(ctx, 1)
if err != nil {
	log.Fatal(err)
}
fmt.Println(res) // e.g. clicked [1] link "Learn more" -> navigated to …
```

`browser.Options.Hooks` are an application's own rules. Each function is
asked before the browser acts, with the document that wants to, and an error
keeps it from happening. `Copy`, `Paste` and `Upload` may also change what
goes through:

```go
b := browser.New(browser.Options{Hooks: browser.Hooks{
	// every request of every page: navigations, redirects, scripts, fetch…
	Request: func(r browser.RequestInfo) error {
		if !strings.HasSuffix(r.URL.Hostname(), ".example.com") {
			return errors.New("not a company site")
		}
		return nil
	},
	Copy: func(from browser.ActionSource, item browser.ClipboardItem) (browser.ClipboardItem, error) {
		delete(item, "text/html") // plain text only
		return item, nil
	},
	Download:   func(d browser.DownloadInfo) error { return errors.New("no downloads") },
	Screenshot: func(browser.ActionSource) error { return errors.New("no screenshots") },
	// also: Paste, Print, Upload
}})
```

`Page.SetRequestFilter` is `Request` for a single page.

Pages fetch web fonts when something paints them (screenshots, the
desktop apps), as they fetch images; until then layout measures text in
the embedded fonts. With `browser.Options{LoadFonts: true}` a page fetches
the fonts its text needs as Chrome does, and its load event waits for
them. With `SystemFonts: true` pages also find the fonts installed on the
computer, and get the generic families Chrome takes there, as in the
desktop app and with `scout -system-fonts`; otherwise they look the same on
every computer.

A painted page fetches its images nearest the viewport first and shows
each as it arrives. An image whose source changes keeps showing until the
new one has loaded, as in Chrome.

To select a driver in Go, set `browser.Options.WebGPU`. WebGL uses the
same factory unless you set `Options.WebGL` separately. For example,
import `github.com/adrianliechti/scout/gpu/metal` and pass
`browser.Options{WebGPU: metal.New}` to request Metal without a build tag.
If the factory returns an error, `requestAdapter()` resolves to `null` and
WebGL context creation fails. A page can request the software driver with
`requestAdapter({forceFallbackAdapter: true})`. Check
`adapter.info.isFallbackAdapter` to see which driver it received.

On Linux, an experimental [CUDA driver](gpu/cuda) runs WebGPU compute
shaders that operate on buffers. Build with `CGO_ENABLED=1` and
`-tags cuda`, import `github.com/adrianliechti/scout/gpu/cuda`, and pass
`browser.Options{WebGPU: cuda.New}`. This opt-in driver uses the system
NVIDIA driver and CUDA headers. Scout generates PTX directly. Graphics
and texture operations still run in software. See the
[wllama test](test/webgpu/README.md#wllama) for a live example.

To enable [content blocking](#content-blocking) in Go, supply the text of
one or more lists. The library leaves downloads and updates to the caller.
Calling `SetLists` again replaces the rules for subsequent requests and
new documents. Calling it with no arguments clears the lists. Automatic
cookie responses are controlled separately by `SetCookieConsent`.

```go
var blocker browser.ContentBlocker
blocker.SetLists("||ads.example^\n##.cookie-banner")
b := browser.New(browser.Options{ContentBlocker: &blocker})
defer b.Close()
```

With `browser.Options{Cache: ...}` the browser keeps an HTTP cache, as a
browser's disk cache: responses that may be reused answer later requests
while they are fresh, after a 304 to a conditional request, or within
their `stale-while-revalidate` window at once, while the cache checks
them with the server in the background. Entries
are partitioned by the requesting document's site. `Cache` is a
`browser.CacheFS`: an `fs.FS` that can also write and remove files.
`browser.DirCache(dir)` and `browser.RootCache(root)` keep the entries in
a directory (an `os.Root`), across runs; `browser.MemoryCache()` keeps
them in memory. `CacheSize` bounds it (256 MiB by default).

```go
cache, err := browser.DirCache(filepath.Join(os.TempDir(), "scout-cache"))
if err != nil {
	log.Fatal(err)
}
b := browser.New(browser.Options{Cache: cache})
```

With `browser.Options{Storage: ...}` the browser keeps what pages store
across runs, as a browser's profile does: the cookies that have an expiry,
and each origin's localStorage, IndexedDB databases, Cache API caches and
origin private file system. Session cookies, sessionStorage and service
worker registrations end with the browser. `Storage` is a `CacheFS` too:
use a directory of its own, apart from the HTTP cache's. An origin's
storage is read when a page first uses it; what changed is written within
a second and when `Browser.Close` returns.

```go
storage, err := browser.DirCache(filepath.Join(home, ".scout", "storage"))
if err != nil {
	log.Fatal(err)
}
b := browser.New(browser.Options{Storage: storage})
defer b.Close() // (writes what the pages stored last)
```

With a directory-backed `Storage`, Scout keeps each origin private file
system (OPFS) file on disk, separate from its directory index. Existing
inline files migrate when the origin opens. A page can use
`navigator.storage.getDirectory()` and read slices or stream a file
without loading it all into memory.

If only `Cache` points to a directory and `Storage` is nil, OPFS uses
temporary files there and removes them on `Browser.Close`. HTTP cache
eviction leaves those files alone. OPFS allows 1 GiB per storage key,
including pending writes. Memory-only sessions also limit each file to
64 MiB.

By default, the browser blocks `file:` navigations and subresources. For
trusted local content, set `browser.Options{AllowFileURLs: true}`. If you
use an agent session, also set `agent.Options{AllowFileURLs: true}` to
allow the agent to navigate to files. File reads bypass `HTTPClient`.

The module path is `github.com/adrianliechti/scout`: the browser is
`github.com/adrianliechti/scout/browser`. To build another module against
a checkout of yours, point a `replace` directive at it, as the apps in
[`app`](app) do.

## Desktop app

[Scout](app/desktop), for macOS and Windows 11, runs pages in scout,
displays the layers painted by `browser.Compositor` and docks the
[web inspector](devtools/README.md) under the page. It keeps an HTTP
cache in `Scout/http` in the user's cache directory; set `SCOUT_CACHE` to
another directory, or to `off`. Its profile, in `Scout/Default` in the
user's configuration directory, keeps cookies, site storage and the
browsing history across runs. Set `SCOUT_PROFILE` to another directory,
or to `off`. [Settings](app/desktop/README.md#settings) controls the
homepage, history, downloads, optional content filters, filling in
forms from Proton Pass and developer overrides across all windows.
Private windows discard their browsing data when closed. The app is a
separate Go module that points at the local checkout. Run it from the
repository root with [Task](https://taskfile.dev):

```sh
task -d app/desktop run -- go.dev
```

Run `task build` or `task test` in `app/desktop`.

## Web page

[Scout on the web](app/web) is scout compiled to WebAssembly: a page
with a toolbar over one tab, in which scout runs in a web worker and the
desktop app's renderer paints its frames. A small server serves it with a
proxy, so that scout can load any site despite CORS. Like the desktop app,
it is a separate Go module:

```sh
task -d app/web run   # then open http://localhost:8080/?url=go.dev
```

## Web inspector

[`devtools`](devtools/README.md) is a web inspector for scout pages, like
Chrome's DevTools: the DOM and its styles (live, editable, with an element
picker), the console (from the page's start, with a prompt), the network
requests, and storage (cookies, localStorage, sessionStorage, IndexedDB
and the origin private file system). Its frontend is HTML: `Handler`
serves it to any browser, and an app can show it in a web view of its own.

```go
insp := devtools.New(page, devtools.Options{})
defer insp.Close()
http.ListenAndServe("127.0.0.1:9230", devtools.Handler(insp))
```

## Packages

| Package | Contents |
|---|---|
| [`browser`](browser) | pages, DOM, CSS, JavaScript bindings, networking, event loop ([ENGINE.md](browser/ENGINE.md)) |
| [`browser/ax`](browser/ax) | the accessibility tree of a page, for `agent`, `cdp` and `webdriver` |
| [`html`](html) | the document tree: `golang.org/x/net/html`'s nodes, with a place for what the browser keeps with them |
| [`js`](js) | the JavaScript engine ([README](js/README.md)) |
| [`wasm`](wasm) | the WebAssembly runtime: decoder, validator, compilers to bytecode and to machine code, interpreter |
| [`layout`](layout) | approximate CSS layout: box tree, line boxes, hit testing |
| [`paint`](paint) | renders a laid-out document to an image |
| [`webgpu`](webgpu) | WebGPU devices, command encoding and the [WGSL compiler](webgpu/wgsl) |
| [`gpu`](gpu) | shared shader trees, draw and compute commands, software and Metal drivers |
| [`webgl`](webgl) | WebGL 1 and 2 contexts and validation |
| [`agent`](agent) | the agent API: page state with `[id]`s, actions with outcomes, tabs |
| [`mcp`](mcp) | MCP tools on top of `agent` |
| [`cdp`](cdp) | Chrome DevTools Protocol server |
| [`devtools`](devtools) | web inspector: console, network, DOM and styles, storage ([README](devtools/README.md)) |
| [`webdriver`](webdriver) | WebDriver server, classic and BiDi |
| [`markdown`](markdown) | page content as Markdown |
| [`cmd`](cmd) | the `scout` and `sjs` commands |
| [`test`](test) | conformance runners (test262, web-platform-tests) and comparisons with Chrome ([README](test/README.md)) |

## Tests

```sh
go test ./...
```

To benchmark filter parsing and request matching without network access,
pass the full paths of the lists to measure. For example, after enabling
trackers and annoyances in the macOS desktop app, run

```sh
filters="$HOME/Library/Caches/Scout/filters"
go test ./internal/adblock -bench=BenchmarkLists -benchmem -args \
  "$filters/easylist.txt" "$filters/easyprivacy.txt" "$filters/fanboy-annoyance.txt"
```

Use the same lists to measure filter installation, request and style
lookups, article loads and cookie prompt scans.

```sh
go test ./browser -run '^$' -bench 'Benchmark(ContentBlocker|CookiePrompt)$' -benchmem -args \
  "$filters/easylist.txt" "$filters/easyprivacy.txt" "$filters/fanboy-annoyance.txt"
```

Two conformance runners need external checkouts:

```sh
go run ./test/test262 -dir /path/to/test262  # ECMAScript conformance
go run ./test/wpttest -dir /path/to/wpt      # web-platform-tests
```

The WebAssembly specification tests run from directories of
[`wast2json`](https://github.com/WebAssembly/wabt) output, listed in
`WASM_SPECTEST`. wazero's module has them converted:

```sh
dir=$(go mod download -json github.com/tetratelabs/wazero@v1.12.0 | jq -r .Dir)/internal/integration_test/spectest
WASM_SPECTEST=$dir/v2/testdata:$dir/threads/testdata:$dir/tail-call/testdata:$dir/extended-const/testdata:$dir/exception-handling/testdata \
  go test ./wasm -run TestSpec
```

Those of WebAssembly 3.0 are to be converted first (`wasm-tools
json-from-wast`): [`wasm/spectest_test.go`](wasm/spectest_test.go) says how.

These pass but for 10 commands of the exception tests that need typed
references (the GC proposal). The legacy exception tests of the
specification's `test/legacy/exceptions` pass too.

[`test/wpttest`](test/wpttest) runs the
[web-platform-tests](https://web-platform-tests.org) testharness.js tests
of a basic set of directories (DOM, HTML, networking, storage, workers,
events, CSSOM, selectors), without the internationalization and
right-to-left tests (`-intl` adds them). It needs a `MANIFEST.json` and a
running WPT server, but no hosts file entries:

```sh
cd /path/to/wpt
./wpt manifest
./wpt serve --config /path/to/scout/test/wpttest/serve-config.json --no-websocket-h3
```

Use `-all` to run all browser `testharness.js` directories, including
internationalization, groups outside the basic set and the Test262
pages served by WPT. The runner skips JS shell, ShadowRealm and
WebSocket-over-HTTP/3 variants. Other WPT formats such as reference
comparisons and manual tests use separate runners.

`-list` prints the selected URLs in order. Split a large run into
batches with `-offset` and `-n`. For example, `-all -offset 1000 -n 500`
runs URLs 1001 through 1500 from `-all -list`.

`-json` writes a `wptreport.json`, and `-summary` merges several of them
into one table.

[`test/chromecompare`](test/chromecompare) runs the same Selenium,
WebdriverIO and Puppeteer suites against `scout driver` and against
Chromium, and reports the results, timings, memory and screenshot
differences side by side. It needs Node.js, Python with Selenium, a
Chromium and its chromedriver ([README](test/chromecompare/README.md)).

[`test/pagecompare`](test/pagecompare) renders a page in scout and in a
local Chrome and shows where they differ: a side-by-side image of the
differing pixels, the elements whose boxes differ with the computed styles
that differ on them, and the page errors only scout has. With `-snapshot`
both render the same static copy of the page, so only scout's CSS, layout
and painting differ ([README](test/pagecompare/README.md)).

```sh
go run ./test/pagecompare -snapshot -font Arial https://www.blick.ch/
```

[`test/pageperf`](test/pageperf) replays recorded pages and measures the time,
CPU and memory that loading and scrolling them take, compared to a run before
([README](test/pageperf/README.md)).

[`test/webgpu`](test/webgpu/README.md) runs an external Three.js build in
Scout. It checks GPU buffer readback and rendered pixels, and times
rendering, compute and a compute pass feeding a draw.

## Limitations

- WebGPU and WGSL support is partial. Check `adapter.features` and
  `adapter.limits` before requesting a device. A device budgets 512 MiB
  for buffers and textures. A dispatch can run up to 2²⁶ invocations.
  `queue.copyExternalImageToTexture()` accepts a `VideoFrame`. Direct
  video sampling with `importExternalTexture()`, compressed textures and
  `shader-f16` are unavailable.
- Layout is approximate, so screenshots will not match Chrome's pixel for
  pixel.
- Temporal and `Intl` approximate Chinese and Dangi dates outside
  1800–2199 and Umm al-Qura dates outside 1300–1600 AH. `Intl` segments
  words without dictionaries, so Chinese, Japanese and Thai text breaks
  differently from Chrome.
- WebAssembly is compiled once, when a function is first called, without the
  optimizations that Chrome does later to what runs often. On other systems,
  or with `SCOUT_WASM_INTERPRET=1`, it is interpreted, five to twenty times
  slower. No memory64, multiple memories or relaxed SIMD. Workers share the
  page's event loop, so `memory.atomic.wait` cannot block.
- Latin, Greek, Cyrillic, CJK and Hebrew text is set with kerning and
  standard ligatures (`liga`, `clig`, `rlig`; `ccmp` joins emoji
  sequences), Arabic joined through presentation forms; no contextual
  alternates or mark positioning for them. The Indic scripts, Sinhala,
  Thai, Lao, Khmer, Myanmar, Tibetan and the other Brahmic scripts are
  shaped as HarfBuzz shapes them (reordering, conjuncts, GSUB and GPOS, in
  the language system of their `lang`); Thai, Lao, Khmer and Myanmar lines
  break only at spaces (Chrome breaks their words by dictionary). Color
  glyphs are read from CBDT, sbix and COLR (v0, and v1 at a variable
  font's default instance), not from the SVG table; emoji need an
  installed emoji font (none is embedded), else they take wide characters'
  widths and show as boxes. Without `SystemFonts`, `local()` font sources
  match only Arial, Times New Roman and Courier New (the embedded fonts
  stand in for them). Characters no font has get approximate widths.
- No audio or video decoding. A browser plays the media types its
  `Options.Video` and `Options.Audio` list, none by default (`-media`, or
  `browser.ChromeVideo` and `ChromeAudio`, take Chrome's); they are what
  `canPlayType` and `MediaSource.isTypeSupported` say. `<audio>` and
  `<video>` read MP4, WebM and MP3 files. They can also play clear
  HLS playlists with MPEG-TS or fragmented MP4 segments (H.264 and
  AAC), selecting one rendition at startup. Media Source Extensions
  take fragmented MP4 and WebM. Scout tracks duration, video size,
  playback time and events. A `browser.MediaHost` such as the
  [desktop](app/desktop) or [iOS](app/ios) app decodes and presents
  the samples. `controls` show Chrome's bar (play, time, timeline,
  mute), in screenshots too. WebCodecs' `VideoDecoder` and
  `AudioDecoder` decode through a `browser.CodecHost` (H.264, HEVC, VP9,
  AV1, AAC, MP3, Opus, as the host does; H.264 Annex B and ADTS AAC are
  converted first), their frames in presentation order; without one,
  only PCM audio decodes. `VideoFrame` and `AudioData` work in full
  (copyTo, canvas `drawImage`, `createImageBitmap`). No encoders, and
  Web Audio is silent.

## License

[MIT](LICENSE)
