# Scout on the web

Scout compiled to WebAssembly, in a web page: a toolbar over one tab, in
which Scout loads, runs and paints pages as it does in the
[desktop app](../desktop). It runs in a web worker of the page, so the
page stays responsive while Scout works.

Use Go 1.27.5+ with [Task](https://taskfile.dev):

```sh
cd app/web
task run                          # build, then serve on http://localhost:8080
task run -- -addr 127.0.0.1:9000  # elsewhere
task build                        # build the page in build/
task test                         # vet, and test the proxy
```

Open `http://localhost:8080/?url=go.dev` to start with a page. The page's
address follows the tab's, so reloading it opens the same page.

The address bar suggests recent pages and matches words in their titles
and addresses. If an address starts with what you type, the rest appears
dimmed after the cursor. Press →, Tab or End to accept it. Enter opens
what you typed unless you accepted a completion or picked a suggestion
with ↑ or ↓. Escape dismisses suggestions. The web app keeps the last
256 visits in memory until you reload or close it. Typing sends no
queries to a search provider until you submit a search.

## How it works

[`main.go`](main.go) is the worker. It opens a tab of
[`engine`](../../internal/engine), the desktop app's, and the page talks to
it with `postMessage` as the desktop app's window talks to its tabs over
their socket: [`web/app.js`](web/app.js) posts the input of the desktop
app's [`page.js`](../../internal/engine/page.js) as JSON (mouse, keys, scrolling,
the viewport), and gets back the compositor's frames as `ArrayBuffer`s,
which `page.js` paints into canvases, and the address, title, cursor and
link under the mouse as JSON. The page compiles `scout.wasm` while it
downloads, and hands the module to [`web/worker.js`](web/worker.js).

`task build` puts the page in `build`: `scout.wasm`, Go's `wasm_exec.js`,
`page.js` and [`web`](web). Any web server can serve it. `scout.wasm` is
about 50 MB, 15 MB with gzip and 12 MB with Brotli: serve it compressed.

## Networking

A web page reads the responses of other sites only when they allow it
(CORS), and its browser sets the cookies, the user agent and other
headers of its requests itself. So Scout makes its requests through a
proxy on the page's own site, [`proxy`](proxy), which [`serve`](serve)
serves at `/proxy` with the page. The proxy makes each request as Scout
asks, with Scout's cookies and headers, and gives back the response as it
came: its status, its headers (cookies included) and its body. Scout
follows redirects itself, as it does natively.

The proxy fetches any URL for whoever can reach it. `serve` listens on
`127.0.0.1` and takes only requests for a loopback host name (against DNS
rebinding), and the proxy only the requests of its own site's pages. Don't
expose it on a network.

Served without the proxy (from any other web server), the page tells it
(No proxy) and Scout fetches with the browser's `fetch` directly. Then it
can load only the sites that allow other sites to read them, without
cookies, and with the browser's own `Accept` and user agent; other sites
show Scout's error page.

[`fetch.go`](fetch.go) is Scout's `http.RoundTripper` for both. WebSockets
open with the browser's `WebSocket`, which needs no CORS, but they carry no
cookies of Scout's.

## Limits

- Speed: WebAssembly runs Scout's JavaScript engine, layout and painting
  several times slower than native code, on one thread. Pages with a lot
  of script take seconds to start.
- Fonts: Scout's embedded fonts cover Latin, Greek, Cyrillic and Hebrew.
  Natively, it sets other scripts (Arabic, CJK, Thai, Indic) and emoji in
  the system's fonts, which a web worker can't read: they show as boxes,
  unless the page brings web fonts for them.
- A script that never yields (an endless loop) stalls the tab: without
  threads, the timer of the script timeout can't fire.
- One tab, with no context menu, web inspector, media, downloads or file
  uploads. The HTTP cache, cookies and storage are in memory and go with
  the page.
