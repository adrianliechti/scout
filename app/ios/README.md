# Scout for iPhone and iPad

A single tab built with the Scout Go engine and UIKit. The address bar,
keyboard, sharing and gestures are native. Scout draws the page, handles
navigation and interprets JavaScript and WebAssembly. UIKit scrolls cached
page tiles independently of the page's event loop. Scout handles nested
scroll areas and sites that intercept wheel events. The session lives in
memory. There are no saved tabs, downloads or browser extensions.

Tap a website's copy button to copy plain text to the system clipboard.

On a [certificate warning](../desktop/README.md#certificate-warnings),
**Accept until Scout quits** allows the displayed certificate for this
host and port for the session. An orange shield in the address bar marks
pages loaded this way.

Scout fetches inline media and passes compressed samples to AVFoundation
for playback, including in iframes. The engine handles MP4, Media Source
Extensions and clear HLS with H.264 video and AAC audio. It supports
MPEG-TS and fragmented MP4 segments, selects a compatible rendition at
startup and stays on it. Encrypted HLS and DRM are unsupported.
Scout suspends delivery of samples for silent videos far outside the
viewport. Their clocks keep running and audible videos continue to play.

When a video uses Scout's controls, tap the playing picture to show the
bar for 2.5 seconds. Tap the visible pause button to stop playback. A
website with its own player controls how long its buttons stay visible.

Use the site's fullscreen button or the one on Scout's video controls.
Tap the video to show the close button in the top left. You can also
press Escape on a hardware keyboard. Fullscreen fills the app window,
including when you use Scout alongside another app on iPad.

WebCodecs can decode video frames and audio buffers for custom players.
VP9 and AV1 require device hardware support. `AudioDecoder` takes PCM, and
AAC, MP3 and Opus in mono or stereo. Audio from media elements plays through
AVFoundation. Web Audio graphs are still silent.

Run commands from `app/ios` on an Apple silicon Mac with Go, [Task](https://taskfile.dev/)
and Xcode 27 with the iOS platform. You can also open `Scout.xcodeproj` and
run Scout from Xcode.

## Install on a personal device

1. Connect an iPhone or iPad running iOS or iPadOS 17 or later. Unlock it
   and trust this Mac. Enable [Developer Mode](https://developer.apple.com/documentation/xcode/enabling-developer-mode-on-a-device)
   under Settings → Privacy & Security and confirm after the restart.
2. In Xcode, open Settings → Accounts and sign in with an Apple Account
   that belongs to the development team. To use another team, change
   `DEVELOPMENT_TEAM` and `PRODUCT_BUNDLE_IDENTIFIER` in the project and
   `teamID` in `tools/testflight.plist`.
3. Run `task install`. Xcode creates the signing certificate and profile
   when they are missing. With several devices paired, the one connected by
   cable is used. Choose another with `task install UDID=...`.

## TestFlight

Create the app once in [App Store Connect](https://appstoreconnect.apple.com/apps)
with the bundle ID `com.adrianliechti.scout`. For each upload, raise
`CURRENT_PROJECT_VERSION` in the project and run `task testflight`.

## Build and test

- `task build` compiles the app for devices without signing it.
- `task simulator` builds it for the iPhone and iPad simulators.
- `task test` runs the browser and compositor tests on the Mac. No device
  or credentials are needed.

Xcode runs `tools/engine.sh` to compile the Go engine for the selected SDK
and links it into the UIKit app. The app icons are 1024 px renderings of
`internal/engine/mascot.svg`. The one for dark mode has a transparent
background, which iOS fills.
