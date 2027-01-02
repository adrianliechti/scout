<p align="center">
  <img src="internal/engine/standing.svg" alt="Scout, a meerkat with a green neckerchief and a satchel" height="260">
</p>

<h1 align="center">Scout</h1>

<p align="center"><strong>Small browser. Big adventures.</strong></p>

<p align="center">
  A web browser built from scratch in Go.<br>
  Not a Chromium fork. Not a WebKit wrapper. Its own engines, all the way down.
</p>

<p align="center">
  <a href="#get-scout">Get Scout</a> ·
  <a href="#the-engines">Engines</a> ·
  <a href="#how-well-does-it-work">Conformance</a> ·
  <a href="#memory-safe-by-design">Security</a> ·
  <a href="#command-line">Command line</a> ·
  <a href="#mcp-server">AI agents</a> ·
  <a href="#go-library">Go library</a>
</p>

<p align="center">
  <img src="docs/scout-macos.png" alt="Scout on macOS drawing a WebGL globe of the world's population, with its web inspector docked below" width="900">
  <br>
  <sub>Scout on macOS: a <a href="https://globe.gl/example/world-population/">globe.gl</a> scene drawn by its own WebGL, with its own web inspector.</sub>
</p>

Almost every browser today runs on one of three engines: Blink, WebKit or
Gecko. Scout runs on its own. It parses the HTML, resolves the CSS, compiles
the JavaScript to machine code, lays out the page, shapes the text and paints
the pixels with code from this repository.

The same engine comes in several shapes:

- **A desktop browser** for macOS and Windows, with tabs, private windows,
  history, a viewer for PDF and Office files, and content blocking. It has
  [developer tools](#web-inspector) built in and fills in logins, cards and
  one-time codes from your [password manager](#desktop-app).
- **An iPhone and iPad app**, coming up.
- **A single command-line binary** that turns any page into Markdown, text,
  HTML or a screenshot.
- **A browser for AI agents** over the
  [Model Context Protocol](https://modelcontextprotocol.io), and for
  Puppeteer, Playwright and Selenium over CDP and WebDriver.
- **A Go library**, without cgo.
- **A web page**: Scout compiled to WebAssembly, a browser running inside
  your browser.

## The engines

| Engine | What it does |
|---|---|
| **[JavaScript](js/README.md)**<br>[`js`](js) | ES2023+, modules, Temporal, and `Intl` with CLDR locale data. A bytecode interpreter, a compiler and an optimizer for hot functions, with machine code for x86-64 and ARM64. Regular expressions compile to machine code too. |
| **[WebAssembly](wasm/doc.go)**<br>[`wasm`](wasm) | Garbage collection, typed function references, exceptions, tail calls, SIMD and threads, with string builtins and Promise Integration. Compiles to machine code on x86-64 and ARM64, and interprets elsewhere. |
| **[DOM and Web APIs](browser/ENGINE.md)**<br>[`browser`](browser) | Shadow DOM and custom elements, forms, observers, `fetch`, WebSocket, workers and service workers, IndexedDB, the origin private file system, Web Crypto, and the Navigation API. |
| **[CSS](browser/ENGINE.md#styles)**<br>[`browser`](browser) | The cascade and selectors, container queries, `@scope`, animations and transitions. |
| **Layout**<br>[`layout`](layout) | Block, inline, flex, grid, tables, positioning and anchor positioning, containment, ruby, vertical writing modes and transforms. |
| **Text**<br>[`layout/font`](layout/font) | TrueType, OpenType, WOFF and WOFF2 web fonts, variable fonts, color emoji, and shaping for Arabic, Indic and Southeast Asian scripts. |
| **Painting**<br>[`paint`](paint) | Filters, backdrop filters, blend modes, clip paths, masks and SVG. |
| **[WebGPU and WebGL](browser/ENGINE.md#webgpu-and-webgl)**<br>[`webgpu`](webgpu), [`webgl`](webgl), [`gpu`](gpu) | WebGPU, WebGL 1 and 2, and compilers for WGSL and GLSL. Draws and computes in software anywhere, or with Metal on Apple silicon. |
| **[PDF](#pdfs)**<br>[`internal/pdf`](internal/pdf) | Views PDFs, including scans, with selectable text and links. Loads pages as you scroll. |
| **[Office files](#office-files)**<br>[`internal/office`](internal/office) | Views Word, Excel and PowerPoint files as native pages, with charts, shapes and equations. |
| **Codecs**<br>[`internal/codec`](internal/codec) | AVIF images, animated GIF, PNG and WebP, Brotli and Zstandard, and readers for MP4, WebM, MP3 and HLS. |
| **[Web inspector](devtools/README.md)**<br>[`devtools`](devtools) | Elements, console, network and storage, like Chrome's DevTools. |

"From scratch" has a few footnotes. Scout uses Go's standard library, which
brings HTTP and TLS, and the `golang.org/x` packages. The HTML parser started
as the one in `golang.org/x/net`, and the JavaScript engine's design follows
[QuickJS-ng](https://github.com/quickjs-ng/quickjs).

## How well does it work?

Scout is measured against the suites that browser vendors use:

| Suite | Passed | Score |
|---|---:|---:|
| [Test262](https://github.com/tc39/test262), the JavaScript language | 53,688 of 54,111 files | **99.22%** |
| [web-platform-tests](https://web-platform-tests.org), the web platform | 2,096,990 of 2,286,370 subtests | **91.72%** |

- **Test262** includes proposals that are not in the language yet, and
  counts the 35 skipped files as not passed. Of the 388 failures, only four
  are outside proposals. The score is the same with the JIT compilers off.
  [Details](js/README.md#conformance)
- **web-platform-tests** includes `testharness.js` and WebDriver tests.
  We count each passing subtest once if its URL and name match the
  [December 2026 reference run](https://wpt.fyi/results/?run_id=5177600264372224)
  and its harness succeeded. The table shows Scout at `bc1d650`. With the
  JIT compilers off, Scout at `02e12d1` passed 2,081,354 subtests (91.03%).
  The two runs used different commits, so the gap doesn't measure the compilers.

You can [run both suites yourself](#tests). [Limitations](#limitations)
lists what is missing.

## Memory-safe by design

A browser spends its day reading files from strangers. The major engines do
much of that in C++, and the Chromium project
[found](https://www.chromium.org/Home/chromium-security/memory-safety/) that
around 70% of its serious security bugs were memory safety problems.

Scout is written in Go. The code that reads a page's HTML, CSS, scripts,
fonts, images and PDFs is bounds-checked and garbage-collected. A mistake that
could become a buffer overflow or a use-after-free in C++ is usually an error
in Go instead of corrupted memory. The `scout` command contains no C or C++
at all.

That removes a class of bugs, not every bug:

- The JavaScript and WebAssembly compilers emit machine code, which Go cannot
  check, and the engines use Go's `unsafe` package in places. To run without
  the compilers, set `SCOUT_JS_COMPILE=never` and `SCOUT_WASM_INTERPRET=1`.
- All pages share one process. Scout enforces the web's own rules, such as the
  same-origin policy, CORS, Content Security Policy and iframe sandboxing, but
  has no counterpart to Chrome's site isolation and sandboxed renderer
  processes.
- The apps use the operating system to decode video and audio.

## Get Scout

| | Platforms | Install |
|---|---|---|
| **[Desktop app](#desktop-app)** | macOS 26+ on Apple silicon | `brew install --cask adrianliechti/tap/scout-app` |
| | Windows 11 | `scoop install scout-app` |
| **[Command line](#command-line)** | macOS | `brew install --cask adrianliechti/tap/scout-cli` |
| | Windows | `scoop install scout-cli` |
| | Linux | [Download](https://github.com/adrianliechti/scout/releases/latest) |
| **[iPhone and iPad](#iphone-and-ipad)** | iOS and iPadOS 17+ | Upcoming |

For Scoop, add the bucket first:

```sh
scoop bucket add adrianliechti https://github.com/adrianliechti/scoop-bucket
```

All downloads are on the
[releases page](https://github.com/adrianliechti/scout/releases/latest).
Scout is not notarized by Apple, see [Releases](#releases). You can also
[build it from source](#build).

Then ask it for a page, the way an AI agent sees it:

```console
$ scout state example.com
[state] Example Domain | https://example.com
This domain is for use in documentation examples without needing permission. …
*[1] link "Learn more"
[/state]
```

Every interactive element has an `[id]`, and each action reports what
happened: `navigated to …`, `page changed`, or `no change`.

## Desktop app

[Scout](app/desktop) is a full tabbed browser for macOS and Windows 11, and
the best way to see the engine at work. It can be your
[default browser](app/desktop/README.md#default-browser), plays video with
the system's decoders and opens PDFs.

- **Password manager.** Scout fills in logins, one-time codes, credit cards
  and addresses from [Proton Pass](https://proton.me/pass), through its
  command-line tool. On macOS you can also sign in with
  [passkeys saved in Proton Pass](app/desktop/README.md#passkeys).
  Scout keeps the list in memory. The password manager is off until you
  [turn it on](app/desktop/README.md#passwords).
- **Developer tools.** Press ⌥⌘I, or Ctrl+Shift+I on Windows, to inspect the
  DOM and edit styles live, use the console, follow network requests and look
  into storage. The [web inspector](#web-inspector) is Scout's own.
- **Content blocking.** Ads, trackers, cookie notices and social widgets, each
  [optional](app/desktop/README.md#privacy) and off by default.

Scout's engine runs every page. The app displays the layers painted by
`browser.Compositor` through Core Animation or DirectComposition, and docks
the [web inspector](devtools/README.md) under the page. The system's web view
only draws the app's own controls, such as the toolbar. The app keeps an HTTP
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

## iPhone and iPad

[Scout for iPhone and iPad](app/ios) is on its way. The address bar, keyboard
and gestures are native UIKit, and Scout's own engine draws the pages, with
inline and fullscreen video. It isn't released yet. With Xcode you can already
run it in a simulator, or [install it](app/ios/README.md#install-on-a-personal-device)
on your own device with an Apple Developer Program membership:

```sh
task -d app/ios install
```

## Web page

[Scout on the web](app/web) is scout compiled to WebAssembly: a page
with a toolbar over one tab, in which scout runs in a web worker and the
desktop app's renderer paints its frames. A small server serves it with a
proxy, so that scout can load any site despite CORS. Like the desktop app,
it is a separate Go module:

```sh
task -d app/web run   # then open http://localhost:8080/?url=go.dev
```

## Command line

```sh
scout <command> [flags] PAGE
scout eval [flags] PAGE EXPRESSION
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

`PAGE` is a URL (Scout adds `https://` if the scheme is missing), a local
HTML, PDF or Office file, or `-` to read from stdin. Only a local path or an
explicit `file:` URL enables file access for that run. Use trusted files only.

Run `scout` for the command list and `scout help screenshot` or
`scout screenshot --help` for a command's flags. Flags can follow the page.
The global flags `--config`, `--timezone` and `--user-agent` can also go
before the command. Use `--` to end flag parsing, as in
`scout eval example.com -- '-document.links.length'`.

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
as YAML front matter. Use `--meta=false` to leave it out.

```sh
scout md example.com
scout md --selector main --images https://go.dev/doc/
scout state --wait-for '#results' 'https://duckduckgo.com/html/?q=scout'
scout eval https://example.com 'document.querySelectorAll("a").length'
scout screenshot --full --scale 2 -o go.png https://go.dev
curl -s https://example.com | scout text -
```

Reading commands take their snapshot shortly after `DOMContentLoaded` and
then stop the page's scripts. Screenshots wait for `load` by default.
For pages that render late, use `--until load`, `--until idle`, `--wait 2s`
or `--wait-for SELECTOR`. Use `--no-js` to skip JavaScript on server-rendered
pages. To pipe a screenshot to another program, use `--output -`.

For shell completion, run `eval "$(scout completion bash)"` in Bash or
`eval "$(scout completion zsh)"` in Zsh after `compinit`.

The default user agent identifies Scout. Pages driven by the CLI, CDP,
WebDriver or an `agent.Session` see `navigator.webdriver` set to `true`.
In the desktop app it defaults to `false`. You can choose a different
user agent with `--user-agent`. A Chrome user agent also enables Chrome's
client hints and `navigator.userAgentData`. This leaves the automation
flag unchanged.

When a site's bot check rejects scout, `--trace-probes FILE` writes what the
page's scripts looked at: every native call, and every computed property
read or `in` test on a browser object, with the values scout returned.
Compare them with what Chrome returns for the same expressions.

```sh
scout eval --trace-probes probes.txt https://example.com 'document.title'
```

| Server | Protocol |
|---|---|
| `mcp` | Model Context Protocol tools for AI agents |
| `cdp` | Chrome DevTools Protocol, on 127.0.0.1:9222 |
| `driver`, `webdriver` | WebDriver classic and BiDi, on 127.0.0.1:4444 |
| `proxy` | HTTP proxy that [isolates a browser](#isolating-proxy) from the web, on 127.0.0.1:3128 |

### PDFs

Open a PDF link like any page. For a local file in the [desktop
app](app/desktop#viewing-pdfs-and-office-files), choose **File → Open File…**. Scroll,
select text, follow links, or append `#page=2` to a URL or CLI file path
to jump to page two. Each sheet is a `section` with a one-based
`data-page` attribute.

```sh
scout text report.pdf
scout md --selector '[data-page="2"]' report.pdf
scout screenshot --selector '[data-page="1"]' --scale 2 -o cover.png report.pdf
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

### Office files

Word (`.docx`), Excel (`.xlsx`) and PowerPoint (`.pptx`) files, their
templates and their variants with macros open like PDFs, from links, the
desktop app, the CLI and stdin:

```sh
scout md report.docx
scout screenshot --selector '[data-page="3"]' --scale 2 -o slide.png talk.pptx
scout md --selector '[data-page="1"]' prices.xlsx
```

The [reader](internal/office) turns the file into elements that Scout's
own engine lays out, so text can be selected, searched and extracted, and
pages stay sharp at any zoom. A slide or a sheet of a workbook is a
`section` with a `data-page`, loaded as you scroll to it. The pages of a
Word document come from layout: its text flows through columns as high as
a page (`column-height` and `column-wrap`), and headers and footers are
added to each. `#page=2` jumps to a page, slide or sheet.

In Go, use `Page.Navigate`, `Page.SetOffice(ctx, data)` or
`Page.SetOfficeReader(ctx, r)`. Scout never runs macros or fetches linked
content. It shows the values saved in a workbook and doesn't recalculate
them.

Page breaks can differ from Word's, most of all when the document's fonts
aren't installed. Known limits:

- Footnotes are at the end of the document, table headers don't repeat on
  each page, and vertical text sections are laid out horizontally.
- 3-D charts are drawn flat. Newer chart types, such as waterfall, show the
  stand-in the file has for them.
- EMF and WMF pictures show as empty boxes.
- Encrypted files and the binary formats of Office 97 (`.doc`, `.xls`,
  `.ppt`) show a message instead.

### Content blocking

Filtering is off by default. Pass `--config settings.json` to a page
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
scout text --config settings.json https://example.com
scout cdp --config settings.json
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

With `--port` it serves streamable HTTP instead, and each client session
gets its own tabs:

```sh
scout mcp --port 8931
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

To restrict the agent to some sites, use `--allow-domain` and
`--block-domain`. They cover subdomains, and everything the pages request:
links, redirects, forms and popups as well as scripts, style sheets, images,
frames, `fetch` and WebSockets. A page that needs files of other sites, such
as a CDN, works in full only when those are allowed too.
`--no-eval` removes the JavaScript tool.

## CDP server

`scout cdp` serves the Chrome DevTools Protocol, so existing automation
scripts can drive scout:

```sh
scout cdp --addr 127.0.0.1:9222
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
scout driver --addr 127.0.0.1:4444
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

## Isolating proxy

`scout proxy` keeps the web out of an everyday browser. Set it as the HTTP
proxy of Chrome, say, and every page loads and runs in scout, on the proxy's
computer. Chrome gets a page of the proxy's own in its place, which shows the
pixels that scout paints and sends back what the user does:

```sh
scout proxy
# scout proxy on http://127.0.0.1:3128
# CA to trust: ~/.config/Scout/Proxy/ca.pem
# SHA-256: 17 80 88 1A …
```

The proxy answers for every site, so the browser has to trust its root CA.
Scout creates it on the first run and keeps the private key in the proxy's
directory (`--dir`). Use the `ca.pem` path printed by Scout. If you download
the certificate through the proxy at <http://scout.internal/ca.crt>, check
its SHA-256 fingerprint against the one Scout printed before trusting it.

### Chrome Dev on macOS

Leave `scout proxy` running. In another terminal, run this once for the
default proxy directory and approve the macOS prompt. Apps that use your
login keychain will trust Scout's CA for TLS.

```sh
security add-trusted-cert -r trustRoot -p ssl \
  -k "$HOME/Library/Keychains/login.keychain-db" \
  "$HOME/Library/Application Support/Scout/Proxy/ca.pem"
```

Launch [Google Chrome Dev](https://www.google.com/chrome/dev/) with a
separate profile. If you installed it in `/Applications`, drop `$HOME`
from the app path only.

```sh
open -na "$HOME/Applications/Google Chrome Dev.app" --args \
  --no-first-run --no-default-browser-check \
  --user-data-dir="$HOME/.scout-chrome" \
  --proxy-server=http://127.0.0.1:3128 \
  https://scout.internal/
```

The page should say **This browser’s pages run in Scout** without a
certificate warning. Use the same `open` command each time to reuse the
profile and proxy. Your system proxy settings stay unchanged.

### Windows and Linux

```sh
# Windows
certutil -user -addstore Root ca.pem
# Linux (Chrome; libnss3-tools)
certutil -d sql:$HOME/.pki/nssdb -A -t C,, -n "Scout Proxy" -i ca.pem

# A Chrome profile of its own, without service workers of earlier visits
google-chrome --user-data-dir=$HOME/.scout-chrome --proxy-server=http://127.0.0.1:3128
```

### Browsing through Scout

**For the user** it is the browser they know. The address bar, tabs, the Back
and Forward buttons, reloading, bookmarks, links in new tabs, keyboard
shortcuts, input methods, dialogs and finding text work on the page that
scout runs. A browser has a profile on the proxy, tied to it by a cookie with
a signed token for each site, so logins last as long as the sites let them:
across tabs, and restarts of the browser and the proxy. Another Chrome profile
or a private window is another user. Session cookies end 24 hours after the
last tab closed (`--idle`) or when the proxy stops, and a profile nobody used
for 30 days is removed (`--expire`).

**What reaches the browser** is pixels, and the text of titles, addresses,
dialogs and file names. No HTML, script, style sheet, font, picture or video
of a site does, and requests for them are refused. What pages can't do:

| | |
|---|---|
| Camera, microphone, location, USB and the like | pages see none |
| Clipboard | what users copy stays in their profile, to paste in other pages; `--allow-copy` and `--allow-paste` open it to their computer, for text, and only when they copy or paste |
| Downloads, uploads | refused, with a notice |
| The proxy's own computer | pages can't connect to loopback and link-local addresses, such as a cloud's metadata service, without `--allow-local`, nor read files |
| The user's computer | pages can't open `localhost` addresses in the browser, which would load them without the proxy |

What to know before relying on it:

- It moves the risk to the proxy. All users' pages share one scout process,
  which has [no sandbox of its own](#memory-safe-by-design): run it in a
  container or VM with nothing else in it, and without its compilers
  (`SCOUT_JS_COMPILE=never`, `SCOUT_WASM_INTERPRET=1`) where that matters more
  than speed.
- It has no user accounts: who can reach the port can browse from there. Keep
  it on loopback or a private network, and there give browsers the address as
  `https://proxy.example:3128`, which the same port serves. Over plain `http://`,
  someone on the network can read the session token of an `http://` site, and
  take over that user's profile with it.
- Who has the proxy's directory can impersonate any site to the browsers that
  trust its CA. Don't trust one CA on computers that don't share a proxy.
- Pages can still deceive: phishing looks the same in pixels.
- No sound or video yet. Password managers and extensions of the browser don't
  see the page's fields, and screen readers don't see the page.
- The browser's own requests, such as for updates and Safe Browsing, are
  refused, too, if it makes them through the proxy.

[`proxy`](proxy) is the package behind it.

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
	// every address a page connects to, whatever its name is
	Connect: func(addr netip.AddrPort) error {
		if addr.Addr().IsLoopback() {
			return errors.New("not this computer")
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

To trust an internal CA in one browser, supply its parsed certificate
in `Options.TLS`. Scout adds it to the system roots for that browser’s
HTTPS and secure WebSocket connections. Hostname and expiry checks still
apply.

```go
ca, err := x509.ParseCertificate(caDER) // DER bytes of the CA certificate
if err != nil {
	log.Fatal(err)
}
b := browser.New(browser.Options{TLS: browser.TLSConfig{
	AdditionalCAs: []*x509.Certificate{ca},
}})
defer b.Close()
```

For a [temporary certificate exception](app/desktop/README.md#certificate-warnings),
check the navigation error with `cert, ok := errors.AsType[*browser.CertificateError](err)`.
If `ok`, show the user `cert.Host` and the SHA-256 `cert.Fingerprint`. After
approval, call `b.AcceptCertificate(cert.CertificateException)` and retry
the navigation. The approval lasts until `b.Close()`. You can also supply
initial approvals in `TLSConfig.Exceptions`. Both use the same per-browser
list. A custom `HTTPClient` or `Transport` manages its own TLS.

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
worker registrations end with the browser. A server's `Clear-Site-Data`
header clears what its origin has in both. `Storage` is a `CacheFS` too:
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

By default, the browser blocks `file:` navigations and subresources.
`Options.AllowFileDocument` can grant individual files for top-level
user navigation. With `Options.AllowFileDocumentImages` enabled too,
an approved HTML or XHTML page can display images from its directory
and subdirectories. For trusted local content that needs unrestricted
file access, set `browser.Options{AllowFileURLs: true}`. If you
use an agent session, also set `agent.Options{AllowFileURLs: true}` to
allow the agent to navigate to files. File reads bypass `HTTPClient`.

The module path is `github.com/adrianliechti/scout`: the browser is
`github.com/adrianliechti/scout/browser`. To build another module against
a checkout of yours, point a `replace` directive at it, as the apps in
[`app`](app) do.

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
| [`proxy`](proxy) | HTTP proxy that isolates a browser: the pages run in scout, and it shows their pixels |
| [`markdown`](markdown) | page content as Markdown |
| [`app`](app) | the desktop, iOS and web apps ([README](app/README.md)) |
| [`cmd`](cmd) | the `scout` and `sjs` commands |
| [`test`](test) | conformance runners (test262, web-platform-tests) and comparisons with Chrome ([README](test/README.md)) |

## Build

scout needs Go 1.27.5 or newer.

```sh
go build -o bin/ ./cmd/...
```

This builds `bin/scout` (page commands and the `mcp`, `cdp`, `driver` and
`proxy` servers) and `bin/sjs` (a JavaScript shell). Run `sjs` for an
interactive prompt or `sjs FILE` to run a script. Use `-m` or `--module`
for ES modules and `-d` or `--disassemble` to print bytecode.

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
individually. Homebrew and Scoop both use `scout-cli` and `scout-app`.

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

## Tests

Run `sh test/reference-fonts.sh` once per checkout before the first test
run. It downloads the [reference fonts](test/README.md) used for layout
and screenshot comparisons into `test/reference-fonts`. The fonts stay
local to the checkout.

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
  video sampling with `importExternalTexture()` and compressed textures
  are unavailable.
- Layout is approximate, so screenshots will not match Chrome's pixel for
  pixel.
- Temporal and `Intl` approximate Chinese and Dangi dates outside
  1800–2199 and Umm al-Qura dates outside 1300–1600 AH. `Intl` segments
  words without dictionaries, so Chinese, Japanese and Thai text breaks
  differently from Chrome.
- WebAssembly is compiled once, when a function is first called, without the
  optimizations that Chrome does later to what runs often. On other systems,
  or with `SCOUT_WASM_INTERPRET=1`, it is interpreted, five to twenty times
  slower. No memory64, multiple memories or relaxed SIMD.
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
- No audio or video decoding for `<audio>` and `<video>`. A browser plays the media types its
  `Options.Video` and `Options.Audio` list, none by default (`--media`, or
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
  AV1, AAC, MP3, Opus, as the host does; H.264 and HEVC in Annex B, AV1's
  in-band sequence headers and ADTS AAC are converted first), their
  frames in presentation order. What the host doesn't decode, or without
  one, Scout decodes itself if it is PCM audio or H.264 video
  (`internal/codec/h264`: Baseline to High 10 in 4:2:0; not interlaced
  video, 4:2:2, 4:4:4 and slice groups). All of it takes the browser's
  `Options.Video` or `Options.Audio` (`--media`).
  `VideoEncoder` encodes H.264 through a `browser.EncoderHost`. The
  desktop app is both, the iOS app decodes. `VideoFrame` and `AudioData`
  work in full (copyTo, canvas `drawImage`, `createImageBitmap`). No
  `AudioEncoder`, and Web Audio is silent.

## License

[MIT](LICENSE)
