# Scout for iPhone and iPad

A single tab built with the Scout Go engine and UIKit. The address bar,
keyboard, sharing and gestures are native. Scout draws the page, handles
navigation and interprets JavaScript and WebAssembly. UIKit scrolls cached
page tiles independently of the page's event loop. Scout handles nested
scroll areas and sites that intercept wheel events. The session lives in
memory. There are no saved tabs, downloads or browser extensions.

Inline media, including video in an iframe, uses AVFoundation. Scout
handles MP4 and Media Source Extensions, including H.264 with AAC. It
offers VP9 and AV1 only when the device reports hardware support. Sites
that require HLS, DRM or a separate verification step may fail to play.

Run commands from `app/ios` on an Apple silicon Mac with Go, [Task](https://taskfile.dev/)
and Apple's Command Line Tools.

## Run on this Mac

```sh
task preview
```

This opens the same interface and engine as a Mac Catalyst app. The
preview uses the macOS SDK. It needs no Apple account or iOS simulator.
Use ⌘L to edit the address, ⌘R to reload, ⌘[ or ⌘] to navigate and Escape
to leave the field. Scroll with the trackpad, mouse wheel or a drag.

## Install on a personal device

1. Connect an iPhone or iPad running iOS or iPadOS 17 or later by USB.
   Unlock it and trust this Mac. Enable [Developer Mode](https://developer.apple.com/documentation/xcode/enabling-developer-mode-on-a-device)
   under Settings → Privacy & Security and confirm after the restart.
2. With an active Apple Developer Program membership, open
   [App Store Connect](https://appstoreconnect.apple.com/access/integrations/api).
   In Users and Access → Integrations → App Store Connect API, request access
   if needed. Under Team Keys, generate a key with the App Manager role
   [recommended by xtool](https://github.com/xtool-org/xtool/blob/1.26.0/Documentation/xtool.docc/Installation-macOS.md).
   [Individual keys cannot provision apps](https://developer.apple.com/documentation/appstoreconnectapi/creating-api-keys-for-app-store-connect-api).
   Team keys apply across the team. Keep the downloaded .p8 private and
   outside this checkout. Apple allows one download.
3. Run `task login` once. Enter the Key ID, Issuer ID and absolute path to
   the .p8 file at the prompts. xtool saves the key in its private local
   storage. Use `./tools/xtool auth logout` to clear that login.
4. Run `task devices`, then `task install`. With several devices attached,
   choose one at the prompt or run `task install UDID=...` with its USB ID.
   The first installation registers the device and creates development
   signing assets on the team. xtool prefixes the bundle identifier and
   signs a copy of the package. Tap Scout on the device to launch it.
   `task launch` requires a debug service. If xtool reports a debugserver
   error after installation, open Scout from the Home Screen.

The wrapper downloads a pinned release of xtool under `build/tools` and
checks the archive digest and macOS code signature. Login validates the key
file locally. Installation checks API access with a read-only request
before asking Apple for a development profile.

## Build and test

- `task build` creates `build/Scout.ipa` for arm64 devices. The local ad hoc
  signature is replaced during installation. The IPA alone is unprovisioned.
- `task test` runs the browser and compositor tests on the Mac. No device
  or credentials are needed.

The build prefers the iPhoneOS SDK found by `xcrun`. You can point
`IOS_SDK_PATH` at a local Apple iPhoneOS SDK. Without one, an experimental
fallback compiles iOS objects using the Command Line Tools' UIKit headers
and generates linker stubs from the Catalyst preview's framework imports.
This only checks the symbols used on the Mac. Missing APIs or incompatible
SDK versions can still prevent launching on a device. Use the fallback
only for local development.
