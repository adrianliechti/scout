# Scout for Mac

A native browser for macOS. AppKit scrolls the page at the display's
rate and Core Animation composites the layers that Scout paints.

```sh
cd app/mac
task build          # build build/Scout.app
task run            # build and open it
task run -- go.dev  # open a page
task test           # test the tab engine and bridge
```

Use Go 1.27.5+ with [Task](https://taskfile.dev) and the Xcode command line tools.
The Swift package needs macOS 14 or newer and Swift 5.9 or newer.
`task` builds `build/Scout.app`. The C archive in `build/engine/` comes
from [`bridge/`](bridge), which connects Swift to the shared Go package.

## How it works

- **The engine** (`../internal/engine/`, Go) runs each tab's page and its
  `browser.Compositor`, which splits the page into layers: the document,
  in tiles of 512 device pixels; the fixed boxes, which stay in the
  viewport; and each sticky box, with its constraint (where it may move
  as the viewport scrolls). A frame sends only what changed: the tiles
  painted, the layers' new contents, the tiles dropped. Tiles that come
  near the viewport are painted ahead, in the direction it scrolls, by
  all cores; those far from it are dropped.
- **The window** (`Sources/Scout/`, Swift) shows the layers as
  `CALayer`s in an `NSScrollView`. Scrolling, momentum and rubber-banding
  are AppKit's and never wait for the page: Core Animation moves the
  tiles on the GPU, puts the fixed layers in the viewport and the sticky
  ones where their constraints put them. Tile pixels go into IOSurfaces
  on the engine's thread, so the main thread only swaps a layer's
  contents.
- **Scroll positions go both ways.** The window tells the page where it
  scrolled (the page runs its scroll events and lays out sticky boxes
  there); a page that scrolls itself (a script, an anchor, a key) moves
  the window, smoothly for keys. Wheel events go to the page too: over an
  element that scrolls, or on a page that cancels them, the page
  scrolls.
- **The C interface** between the two is
  `Sources/ScoutEngine/include/scout.h`: tabs, input, and callbacks with
  the frames. Pixels are not copied on the way: a frame's are valid
  during the callback.

Each window is a tab (native window tabs: ⌘T, the tab bar's +); ⌘L, ⌘R,
⌘[ ⌘], ⌘+ ⌘− ⌘0 do what they do in Safari.

## Video and audio

The engine reads a media element's MP4 file through the page's network
(range requests, with its cookies) and the window decodes it, as WebKit
splits the work: `browser.MediaHost`, through the `media_*` callbacks of
`scout.h`. The engine gives a player the coded samples of its tracks, a
few seconds ahead of the element's clock, flushes them when the page
seeks, and sets the player's clock as the page plays and pauses
(`MediaPlayer.swift`). AVFoundation decodes them in hardware and presents
them on that clock: an `AVSampleBufferAudioRenderer` plays the audio, and
an `AVSampleBufferDisplayLayer` shows the video where the compositor's
video layer puts it, in paint order (what the page paints over the video,
its own controls say, is in the layers above), clipped as the page clips
it and fitted by its `object-fit`. Until a video plays, its poster shows.

Streaming players (hls.js, dash.js, Shaka...) build the resource
themselves with Media Source Extensions: the engine parses the
fragmented MP4 or WebM segments they append into track buffers, and its
player gets their frames as they come, with a new format when the stream
switches quality (`media_reformat`). The element plays while the data
lasts and waits for more, as Chrome's does. A fragmented MP4 file or a
WebM file plays the same way, the engine reading it ahead of the
position and seeking through its index. A video in a frame (an embed)
shows as well: the engine paints the frame's document in parts, below
and above the video's layer.

What plays is what the Mac decodes, which the app tells the engine as it
starts (`scout_set_players`, from `MediaPlayer.players`): H.264 and HEVC
with AAC, MP3 or Opus, in MP4; VP9 (with Apple's supplemental decoder)
and AV1 where the Mac decodes them in hardware, in MP4 and WebM, with
Opus; MP3 files. `canPlayType` and `MediaSource.isTypeSupported` say
so, and players that offer other types fall back to these. No VP8 or
Vorbis, and no encrypted media.

An element with `controls` shows Chrome's bar, which the engine paints
above the video's layer: play and pause, the time, the timeline (with
what is buffered; a click or a drag seeks) and mute. A video's shows
while it is paused or the mouse is over it; a click on the picture plays
or pauses it. No fullscreen yet.

WebCodecs decodes the same way (`browser.CodecHost`, the `decoder_*`
callbacks): a page's `VideoDecoder` and `AudioDecoder` hand the window
their chunks as samples, and `MediaDecoder.swift` decodes them, the video
with a `VTDecompressionSession` to NV12 pictures and the audio with an
`AudioConverter` to float samples, which it gives back with the
`scout_decoder_*` functions. The engine makes `VideoFrame`s and
`AudioData` of them, in presentation order, for players that draw frames
themselves (mediabunny and the like). It decodes what the window plays.

## Web Inspector

The ⓘ button of the toolbar (or ⌥⌘I, the Develop menu) docks scout's web
inspector, [`devtools`](../../devtools/README.md), under the page: its
DOM and styles, its console, its network requests and its storage
(cookies, localStorage, sessionStorage, IndexedDB, the origin private file
system). ⌥⌘C opens the console, ⇧⌘C picks an element on the page (Escape
stops). A tab records its console and network from the start, so they are
there when the inspector opens.

The inspector's frontend is HTML, in a WKWebView (`InspectorView.swift`):
it posts its messages to the engine (`scout_tab_devtools_send`), and the
engine's come back through the `devtools` callback. The element the
inspector highlights is drawn by the window, over the page's layers, from
the boxes the `highlight` callback gives; while the picker is on, the
engine takes the mouse over the page for it.

The start page shows Scout the meerkat (`../internal/engine/standing.svg`)
above a search field and follows the window’s light or dark appearance.
The tab icon and the light and dark app icons
share the portrait in `../internal/engine/mascot.svg`. `Tools/icon.swift`
draws both app icons. The Dock shows the dark one in dark mode. Finder
shows the light one because a dark variant requires an asset catalog
built with Xcode.

## Measuring

`task bench` opens a page, scrolls it down at a fling's speed (3000 points
a second, one step a display frame) and prints how smooth that was: the
display frames' intervals, the main thread's time on the engine's frames,
and the frames that showed a part of the page not painted yet:

```
$ task bench URL=https://www.blick.ch
bench: display frames 601: interval median 8.33 ms (120 Hz), p95 8.33, max 8.33, long 0
bench: engine frames 271 (2440 tiles, 1384 of them repainted): main thread 0.10 ms median, 0.65 p95, 1.92 max, 58.5 ms total
bench: frames showing unpainted tiles: 12 of 601 (2.0%), 5 tiles missing at most
```

`SCOUT_BENCH_SPEED` sets the speed; `build/bench` gets what the window
showed before and after, as PNGs. `SCOUT_CPUPROFILE=<file>` profiles the
engine.

When the engine crashes, Go's account of it (the panic, or the signal and
the goroutines' stacks) goes to `~/Library/Logs/Scout/engine-crash.log`:
macOS's crash report shows only a bare `raise` on the thread that
crashed.
