# devtools

A web inspector for scout pages, modeled on
[Chrome's DevTools](https://developer.chrome.com/docs/devtools):

- **Elements**: the DOM as a live tree (shadow roots, template contents
  and frames' documents included), kept up to date as the page changes.
  Edit attributes, text and outer HTML, delete nodes, search by text or
  selector, pick an element on the page. The selected element's matched
  rules (overridden declarations struck out, inherited ones by ancestor),
  its computed style and its box model. `$0` is the selected element in
  the console.
- **Console**: the page's messages from its start, with format
  specifiers, `%c` styles, groups, tables, repeats and exceptions' stacks;
  objects expand into their properties, nodes show in the tree. A prompt
  evaluates JavaScript in the page, with top-level `await` and the
  command line API (`$0`, `$_`, `$`, `$$`, `inspect`, `copy`, `keys`,
  `values`, `dir`, `clear`).
- **Network**: the page's requests from its start, with their headers,
  payloads, responses (as text, JSON or images) and timing, filters by type
  and a waterfall.
- **Application**: the cookies of the page's site, and its origin's
  localStorage, sessionStorage, IndexedDB databases and private file
  system, edited in place.

An `Inspector` records a page's console and network from `New` on. Its
frontend is an HTML application of this package's own (`frontend/`: plain
JavaScript and CSS, no build step), which `FrontendHTML` returns as one
document. `Handler` serves it and a WebSocket over HTTP, for any browser:

```go
insp := devtools.New(page, devtools.Options{})
defer insp.Close()
http.ListenAndServe("127.0.0.1:9230", devtools.Handler(insp))
```

An application that shows the frontend in a web view of its own (the
[Scout app](../app/desktop)'s) passes the messages itself:
`Inspector.Connect` takes the function that delivers the Inspector's
messages, and `Frontend.Handle` the frontend's. `Options.Highlight` draws
the element highlighted over the page and `Options.InspectMode` tells the
host that the element picker is on, so that it sends the mouse to
`Inspector.InspectAt`.

The inspector reads what it shows without running page script, as
Chrome's does: no getter, Proxy trap or `toString` runs for a preview,
except for a getter the user invokes.

## Protocol

JSON messages: requests `{"id", "method", "params"}`, answered by
`{"id", "result"}` or `{"id", "error"}`, and events `{"method",
"params"}`. The Inspector sends them in arrays. Names follow Chrome's
DevTools protocol where they can, but this is a protocol of its own: it is
smaller, made for this frontend, and covers what CDP does not (the origin
private file system).

| Domain | Methods | Events |
|---|---|---|
| Inspector | `enable` (the page and the console's and network's history) | |
| Page | `reload` | `navigationStarted`, `navigated`, `navigatedWithinDocument`, `lifecycle` |
| Console | `evaluate`, `clear`, `setPreserveLog` | `messageAdded`, `cleared`, `copy` |
| Runtime | `getProperties`, `invokeGetter` | |
| DOM | `getDocument`, `getChildren`, `reveal`, `search`, `setSelected`, `requestNode`, `resolveNode`, `highlight`, `hideHighlight`, `setInspectMode`, `getOuterHTML`, `setOuterHTML`, `setAttribute`, `removeAttribute`, `setAttributesText`, `setValue`, `remove` | `documentUpdated`, `childrenUpdated`, `childCountUpdated`, `attributesUpdated`, `valueUpdated`, `inspect`, `inspectModeChanged` |
| CSS | `getStyles` | |
| Network | `getBody`, `clear`, `setPreserveLog` | `updated` |
| Storage | `getOrigin`, `getCookies`, `setCookie`, `deleteCookie`, `clearCookies`, `getItems`, `setItem`, `removeItem`, `clearItems`, `getIndexedDB`, `getIndexedDBRecords`, `deleteIndexedDB`, `getFileSystem`, `readFile`, `removeFile` | |

The DOM is sent as the frontend expands it: a node's children once it
asks for them, then kept up to date by the documents' mutation hooks
(`browser.Context.SetMutationHook`), a node's new children, attributes or
text at a time.

## Developing the frontend

`go test ./devtools` tests the protocol on real pages. To work on the
frontend, serve a page with `Handler` and open it in a browser: the
frontend's files are embedded when the program is built, so rebuild it to
see a change.
