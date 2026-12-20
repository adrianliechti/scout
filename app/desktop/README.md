# Scout

A tabbed browser for macOS 14+ and Windows 11. Scout loads, runs and
paints the pages. Native surfaces display the page pixels. The platform
web view supplies the controls and Scout's web inspector.

Use Go 1.27.5+ with [Task](https://taskfile.dev). Install the Xcode
command line tools on macOS or the WebView2 runtime on Windows.

```sh
cd app/desktop
task run             # start page
task run -- go.dev   # open a page
task build           # package the app
task test            # run the window and engine tests
```

## How it works

[`main.go`](main.go) starts [go-shell](https://github.com/adrianliechti/go-shell)
with an embedded HTML interface. WKWebView on macOS and WebView2 on
Windows display the tabs, toolbar and inspector. The tab strip reserves
space for the native window buttons on either side. Drag a tab to reorder
it, or drag the empty strip to move the window.

[`engine`](engine) drives each tab: its page, its `browser.Compositor`
and its web inspector. Input and the window's scroll position go to the
page ahead of the page's own tasks, and frames go ahead of them while you
scroll. When a script of the page holds the frames back, the tiles you
scroll to are painted off the page's event loop, from the page as the last
frame left it, as Chrome's compositor does.

[`tab.go`](tab.go) gives each tab one WebSocket on go-shell's
authenticated loopback server. Tabs share cookies and storage through
one `browser.Browser`, with separate history, scroll positions and
inspectors. A hidden tab stops painting. Closing its socket releases the
page. Closing the last tab opens the start page.

[`main.go`](main.go) gives the `browser.Browser` an HTTP cache on disk
(`browser.DirCache`) in `Scout/http` under the user's cache directory, so
that pages load their scripts, style sheets and images from it on later
visits and runs. Set `SCOUT_CACHE` to use another directory, or
`SCOUT_CACHE=off` to go without one.

[`window.go`](window.go) opens further windows (File › New Window, or
Open Link in New Window) with the same interface. The tabs of every
window share the one `browser.Browser`. Each window gets a go-shell
`Renderer` of its own, which it gives back when it closes.

[`native.go`](native.go) maps Scout's tiles, fixed content and sticky
content to ordered go-shell image layers. Only changed rectangles need
pixels. Scrolling moves retained images. Core Animation presents IOSurfaces
on macOS and DirectComposition presents Direct3D 11 surfaces on Windows.

[`media.go`](media.go) plays the pages' audio and video. Each tab's view
is its page's `browser.MediaHost`: a player becomes a go-shell `Video`,
which decodes the samples Scout gives it ahead of the element's clock
(VideoToolbox and AudioToolbox on macOS, Media Foundation on Windows) and
plays them on that clock.
`native.go` puts a video's frames where the compositor's video layer is,
in paint order among the page's layers, fitted by its `object-fit`.
What plays is what go-shell decodes (`shell.Decodes`): H.264 and HEVC
with AAC, MP3 or Opus in MP4, VP9 and AV1 where the platform decodes them
(on Windows, HEVC, VP9 and AV1 with their Store extensions), and MP3
files. With `SCOUT_RENDERER=canvas`, pages get no media types.

[`web/page.js`](web/page.js) reports the viewport, device scale, input and
scroll position. In native mode the socket carries page metrics without
pixel data. If native rendering is unavailable or fails, the tab uses
HTML canvases and receives RGBA updates over its socket. To force that
path for comparison, run `SCOUT_RENDERER=canvas go run .` in this directory
(on PowerShell set `$env:SCOUT_RENDERER = "canvas"` before `go run .`).

### File and folder uploads

[`picker.go`](picker.go) connects the optional `browser.Options.FilePicker`
callback to go-shell's native dialogs. HTML file inputs support `accept`,
`multiple` and `webkitdirectory`. A user gesture is required. For a folder,
Scout shows the file count and asks for confirmation before reading the
contents. It includes hidden files and subfolders, skips symbolic links and
special files, and gives the page paths relative to the selected folder's
parent. Canceling keeps the previous selection.

Scout loads selected files into memory. Each selection is limited to
10,000 files and 128 MiB in total. This feature does not enable `file:`
navigation or grant the page ongoing access to the filesystem.

### Downloads

[`download.go`](download.go) connects `browser.Options.Download` to go-shell's
native Save dialog. User-initiated attachments, binary files and supported
archives stream to disk without replacing the page. Links with `download`
also work for same-origin files, blobs and data URLs.

The chosen destination is replaced only after the transfer succeeds.
Closing a tab leaves downloads running. Quitting Scout cancels them.

### Clipboard

Copy and cut send a single item to the native clipboard through go-shell.
Pages can provide several representations in a `copy` or `cut` handler
using `clipboardData.setData` and `preventDefault()`. Text, HTML, RTF and
PNG use native formats. Custom MIME types can travel between go-shell apps.
The default action copies the selected text. Passwords cannot be copied or cut.

Scout reads the system clipboard on a trusted paste event. A page can
inspect the formats in `event.clipboardData`, including a PNG as a file.
The default edit inserts plain text. Canceling the shortcut, `paste` or
`beforeinput` prevents that edit. The page's asynchronous
`navigator.clipboard` API uses Scout's separate browser clipboard.

### Context menu

Right-clicking a page (Control-click on macOS) fires `contextmenu`. Unless
the page cancels it, [`contextmenu.go`](contextmenu.go) shows go-shell's
native menu at the pointer: an `NSMenu` on macOS, a themed Win32 popup
menu on Windows. Like Chrome's, it offers what fits the spot that was
clicked:

- a link: open it in a new background tab or a new window, copy its address
- an image: open it in a new background tab, copy its address
- a text field: cut, copy, paste and select all
- selected text: copy it, search DuckDuckGo for it in a new tab
- anywhere else: back, forward and reload

Inspect, at the end of every menu, opens Scout's inspector on the element
that was clicked.

### Zoom

View › Zoom In and Zoom Out (⌘+ and ⌘−; on Windows Ctrl with + or −, or
with the mouse wheel) step through Safari's levels, from 50% to 300%. As
in browsers, the page is laid out anew in a viewport that many times
smaller or larger, at as many more device pixels per CSS px: the page
sees the zoom in `innerWidth` and `devicePixelRatio`. Each site keeps its
level, which all its tabs in the window share. The address field shows a
level other than 100%. Clicking it, or Actual Size (⌘0), restores 100%.

Spreading two fingers on the trackpad magnifies the page without laying it
out again, up to 500%, as in Safari. Pinching them shrinks it back to its
size, and no further. The magnified part scrolls within the viewport and
pushes the viewport along at its edges, as in Chrome. While the fingers
move, the window scales the page's layers. When they lift, Scout renders
the part shown sharp, up to 32 megapixels for a viewport. Another page,
another zoom level and Actual Size end the pinch. The page does not see
the pinch.

The engine renders a magnified page at the window's scale with
`browser.CompositeOptions.Visual`, which paints the tiles of the part
shown first. go-shell's `ZoomCommands` gives the View menu's zoom items to
Scout rather than zooming the window's interface.

### Shortcuts

| Action | macOS | Windows |
|---|---|---|
| New / close tab | ⌘T / ⌘W | Ctrl+T / Ctrl+W |
| New window | ⌘N | Ctrl+N |
| Address bar | ⌘L | Ctrl+L or Alt+D |
| Select all | ⌘A | Ctrl+A |
| Cut / copy / paste | ⌘X / ⌘C / ⌘V | Ctrl+X / Ctrl+C / Ctrl+V |
| Back / forward | ⌘[ / ⌘] | Alt+Left / Alt+Right |
| Reload tab | ⌘R | Ctrl+R or F5 |
| Zoom in / out | ⌘+ / ⌘− | Ctrl++ / Ctrl+− |
| Actual size | ⌘0 | Ctrl+0 |
| Toggle Scout's inspector | ⌥⌘I | Ctrl+Shift+I or F12 |

The start page shows [Scout](engine/standing.svg) above a search field
and follows the window's light or dark appearance. Its tab and the app
icon use a [close-up](engine/mascot.svg), which [`tools/icon.go`](tools/icon.go)
renders with Scout's SVG renderer on a transparent background. On macOS,
`appbundle` puts it in the rounded square of macOS icons.

`task build` packages the app with go-shell's `appbundle` tool. The output is
`build/Scout.app` on macOS or `build/Scout.exe` on Windows.
To cross-compile for Windows x64, run
`task build TARGET_OS=windows TARGET_ARCH=amd64`.
