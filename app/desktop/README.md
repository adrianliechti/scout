# Scout

A tabbed browser for macOS 26+ and Windows 11. Scout loads, runs and
paints the pages. Native surfaces display the page pixels. The platform
web view supplies the controls and Scout's web inspector.

Use Go 1.27.5+ with [Task](https://taskfile.dev). Install the Xcode
command line tools on macOS or the WebView2 runtime on Windows.

To test changes in a sibling `go-shell` checkout, run
`go work init . ../../../go-shell` once from `app/desktop`. This optional
workspace uses the local shell and its `appbundle` tool together. Set
`GOWORK=off` to build or test with the version pinned in `go.mod`.

```sh
cd app/desktop
task run             # start page
task run -- go.dev   # open a page
task build           # package the app
task install         # build and install the app
task test            # run the window and engine tests
```

On Apple silicon Macs, the desktop build and the Homebrew `scout-app`
cask use Metal for WebGPU and WebGL 1 and 2. The build sets the `metal` Go tag
automatically. If Metal cannot open a device, Scout draws in software.

On macOS, `task setup:signing` creates a **Scout** identity in Keychain
once. Local builds and snapshots reuse it. You can also set
`SCOUT_MACOS_IDENTITY` to a signing certificate's 40-character fingerprint.
Without either, the app keeps its ad hoc signature.

Quit Scout before updating it. `task install` builds for this computer and
installs to `/Applications/Scout.app` on macOS or
`%LOCALAPPDATA%\Programs\Scout\Scout.exe` on Windows. To choose another
folder, use `INSTALL_DIR`, e.g. `task install INSTALL_DIR="$HOME/Applications"`
on macOS.

## Default browser

After installation, select Scout in the operating system.

- On macOS, open **System Settings → Desktop & Dock → Default web browser**
  and choose **Scout**.
- On Windows 11, open **Settings → Apps → Default apps → Scout** and
  choose **Set default**. Both `task install` and Scoop register Scout for
  the current user. For a standalone download, put the executable in its
  permanent folder and run `.\Scout.exe --register-browser` there. Run
  `.\Scout.exe --unregister-browser` before moving or deleting it.

Links from other apps open in regular tabs. When launching Scout, the
first link replaces the start page.

Open a local HTML or XHTML page from your file manager or choose
**File → Open File…** in a regular window. For this session, Scout can
reopen the selected page and display images from its folder and
subfolders. By default, page scripts cannot read those files or extract
their pixels from a canvas. Loading local scripts, stylesheets or other
documents still requires the [developer setting](#developer).

## Audio and video

WebRTC and device access are separate, opt-in [Privacy settings](#privacy).
Ordinary audio and video playback works with both turned off.

WebCodecs decodes H.264, AAC, MP3 and Opus with the system's codecs, and
encodes H.264. HEVC decodes on macOS. On Windows, HEVC, VP9 and AV1 need
their extensions from the Microsoft Store; on macOS, VP9 and AV1 need a
Mac that decodes them in hardware. `VideoDecoder.isConfigSupported` says
what there is.

Scout plays supported files and camera or microphone preview streams
through `<audio>` and `<video>`. Capture uses AVFoundation on macOS and
Media Foundation on Windows. Scout asks for camera and microphone access
for each document. After access is granted, the page can list the permitted
inputs by name and select one with a `deviceId` constraint. Microphones and
cameras are sorted by name within each group. With no device preference,
Scout uses the system default. Each site gets its own device identifiers
for the session. The default microphone uses the identifier `default`.

A page can connect a microphone to a Web Audio analyser for a live level
meter or record a single audio track with `MediaRecorder`. Scout packages
the native audio packets as Opus in WebM on macOS and AAC in MP4 on
Windows. Pages can also request MP4 for Opus. The recorder buffers up to
16 MiB between chunks. For longer recordings, pass a timeslice to
`start()` or periodically call `requestData()`.

WebRTC calling is experimental. Scout uses IPv4 and IPv6 ICE, STUN, TURN
and DTLS-SRTP. TURN supports UDP, TCP and TLS connections to the relay.
An ICE restart gathers a new path for the existing call. Scout receives
H.264 video and Opus audio. Both desktop platforms
can send H.264 video. macOS sends Opus audio. Windows needs the peer to
negotiate G.711 PCMU to send microphone audio.

Scout can request and resend missing video packets when the peer negotiates
NACK feedback. PCMU reception and adaptive congestion control remain
unavailable. Data channels, screen sharing,
video recording, simulcast and encoded media transforms for
application-level end-to-end encryption are unavailable. Closing the
tab releases its capture devices.

## Viewing PDFs and Office files

Links to PDF, Word, Excel and PowerPoint files open in the tab. To read a
local one in a regular window, choose **File → Open File…** (⌘O on macOS or Ctrl+O on Windows).
Only the selected document is granted access for this session.
Scroll through the pages, select text or follow links. Add `#page=3`
to the URL to jump to page three. See [PDFs](../../README.md#pdfs) and
[Office files](../../README.md#office-files) for format support and limitations.

## Settings

Open **Scout › Settings…** on macOS (⌘,) or press **Ctrl+,** on Windows.
You can also enter `scout://settings` or `scout://preferences` in the address
bar. On Windows the page background's context menu includes **Settings…**.
Settings opens as a modal dialog over the current page. Press Escape,
click the close button or click outside the dialog to return to the page.
Each change is saved immediately and applies to regular and private windows.
The arrow beside a changed setting restores its default.
**Restore Defaults…** resets all settings, including the history limit.

### General

Enter a web address for the Home button. In a regular window, **Use
Current Page** selects the web page behind the dialog. A bare hostname
uses HTTPS. Leave the field empty
for Scout's Start Page. New windows and tabs can each open the Start
Page, your homepage or an empty page. An explicit address always wins.

Choose DuckDuckGo (the default) or Google for searches from the address
bar, the Start Page and selected text. Open Start Pages switch providers
without losing what you've typed.
Each provider has a file in
[`internal/providers/search`](../../internal/providers/search).

History expires after 90 days by default. Shortening the period removes
older visits at once. Choose **Manually** to keep visits until you
clear them. For downloads, Scout can ask for a destination each time
(the default) or save to your Downloads folder.

### Privacy

Both calling options start off in regular and private windows.

- **Allow WebRTC peer connections** (`webrtc`) lets sites connect to
  peers over the network. It does not give sites access to your devices.
- **Let sites request camera and microphone access** (`media_capture`)
  lets Scout ask for permission before sharing a device. This also works
  for local previews and audio recording with WebRTC off. When disabled,
  sites see an empty device list and cannot start capture.

For a two-way video call, turn on both options and reload the calling
page. Turning either option off stops the corresponding active
connections or capture streams at once.

All [content filters](../../README.md#content-blocking) and automatic
cookie responses start off. Scout downloads only the selected lists.

| Setting | JSON key | Source |
|---|---|---|
| Block ads | `ads` | [EasyList](https://easylist.to/) |
| Block trackers | `trackers` | [EasyPrivacy](https://easylist.to/) |
| Block annoyances | `annoyances` | [Fanboy’s Annoyance List](https://secure.fanboy.co.nz/) with EasyList |
| Hide social widgets | `social` | [Fanboy’s Social List](https://easylist.to/) |
| Hide cookie notices | `cookie_banners` | [EasyList Cookie List](https://easylist.to/) |
| Automatically answer cookie prompts | `cookie_consent` | Built into Scout |

The combined Annoyance List includes the EasyList Cookie List and
Fanboy’s Social List and requires EasyList. Scout remembers your
individual choices when you turn it off.

The lists alone never click a button. **Automatically answer cookie
prompts** is a separate opt-in. Scout looks for recognized buttons in
visible cookie prompts. It prefers rejecting optional cookies, then
choosing necessary cookies only. **It may accept all cookies** if it
cannot find either choice. This can change a site's consent record.

Scout caches lists in `Scout/filters` under the user's cache directory
(or `$SCOUT_CACHE/filters`, unless `SCOUT_CACHE=off`). It checks for
expired lists at startup and hourly while running, using each publisher's
update interval. **Update Now** fetches the saved selection immediately.
A failed refresh keeps the previous rules active. Reload open pages to
apply new styles and automatic responses.

Downloads and parsing run in the background. The first navigation waits
for the initial filters to be ready. Cached rules can take effect before
an update finishes. Requests check an in-memory index before going to
the network. The cookie responder checks the initial page in batches and
then processes changes without polling.

### Passwords

Scout can fill the logins, credit cards and addresses of your password
manager into forms. This starts off. [Proton Pass](https://proton.me/pass) is supported,
through its command-line tool
[pass-cli](https://github.com/protonpass/pass-cli) 2.0.3 or later.
Install the tool, sign in with `pass-cli login` in a terminal and choose
**Proton Pass** under **Fill logins from**. Scout offers the items of all
vaults, or of those you select. **Credit cards** and **Addresses** can be
turned off on their own.

Click a username, password or one-time code field, or press ↓ in it, to
see the logins for the site. Pick one with the mouse or with ↑, ↓ and
Enter. Typing in the username field narrows the list. **Search all
logins…** finds a login saved for another site. If you use pass-cli's
session lock, run `pass-cli session unlock` in a terminal when Scout says
that Proton Pass is locked.

For an Authenticator prompt, choose **One-time code**. Scout offers only
logins with a code set up in Proton Pass. When several match, it shows
their usernames and puts the login you just used first. **Search all
one-time codes…** looks through all the selected vaults. The menu keeps
the digits hidden until you choose an item and Scout fills the field.

Click a card or address field in a form to see your cards or addresses
(Proton Pass calls the latter identities). Picking one fills in the whole
form. In a field that already has text, press ↓ to see them. Scout leaves
alone what you typed into an address form, and finds the fields by their
`autocomplete` attribute, or by their names and labels in English, German,
French and Italian.

- Scout goes by the address it loaded the page from and by the website
  rules of the login (exact, pattern, never and so on). Without a rule, a
  login is for all subdomains of a site. One saved for HTTPS is never
  offered on an HTTP page. A frame gets logins only if it has the same
  origin as the page in the window.
- Shops often have the card fields in frames of a payment service. Scout
  fills in the frame you click and the others from the same origin, and
  the list says whose form it is. It never fills in a card on a page that
  is not encrypted.
- Fields that you cannot see get nothing of a card or an address.
- A page learns nothing before you pick an item. The list is a popup that
  its scripts cannot see.
- pass-cli can list website addresses or card numbers only together with
  the rest of an item. Scout skips passwords, notes and private keys as it
  reads the list. In memory it keeps titles, usernames, email addresses
  and website rules of logins, the site, account name and ID of saved
  passkeys, the brand, last four digits and expiry date of cards, and the
  name, street and city of addresses. It writes none of them to disk.
- Resting on an item in the list fetches the rest of it, so that it is
  there when you pick it. Scout forgets it if you don't. On Proton's
  Business plans, listing and fetching items count as reading them.
- After the first tab sends its first frame, Scout opens the provider and
  builds the lists in the background. A field can ask for a list earlier.
  Scout reads a list again when you visit a field and the list is more than
  five minutes old, or has no login for the site.

Private windows offer the items too. Scout doesn't save new items or
fill custom fields, PINs, or passport and social security
numbers. Items shared with you one by one, outside of a vault, are not
listed.

#### Passkeys

On macOS, choose **Proton Pass** in **Settings → Passwords** and leave
**Use Proton Pass passkeys** on. On a site such as Pocket ID, click
**Sign in with a passkey**. Check the site address in Scout’s prompt,
choose an account from your selected vaults and confirm. When the site
requires user verification, macOS asks for Touch ID or your Mac password.
The vault’s own lock still applies. If it is locked, run
`pass-cli session unlock` in Terminal and try again.

Scout matches the exact WebAuthn relying party ID and any credential IDs
the site requests. This works on the top-level page over verified HTTPS
and on localhost for development. Website matching rules for filling in
passwords do not apply.

The Proton CLI can read saved passkeys but has no command to sign a
challenge. After you confirm, Scout reads the chosen item again and uses
its private key in memory to sign the challenge for that site. The site
receives the WebAuthn response. Scout never sends the private key to the
site or saves it in your profile.

Scout supports signing in with existing P-256 and Ed25519 passkeys from
Proton Pass. To create a passkey, use the
[Proton Pass extension](https://proton.me/support/pass-use-passkeys) in a
supported browser. Scout does not use Apple Passwords.

### Developer

Both switches start off. They affect all desktop windows, including
private ones, and stay enabled across restarts. Use them only with
trusted content. Turn them off when you finish testing.

- **Disable local file restrictions** (`disable_local_file_restrictions`)
  lets you open a `file://` page and lets that page read other local
  files. HTTP and HTTPS pages, including localhost, still cannot read
  files through `file://`.
- **Disable cross-origin restrictions** (`disable_cors`) relaxes CORS
  checks for resource loads such as Fetch and XMLHttpRequest. A page
  can read responses that the other server normally keeps private.
  This switch does not grant local file access.

### Settings file

The app stores `settings.json` in the [profile](#profile-and-private-windows).
You can edit it while Scout is closed. Omitted fields take their defaults.
With `SCOUT_PROFILE=off`, changes last until Scout quits.

```json
{
  "general": {
    "homepage": "https://example.com/",
    "new_windows": "homepage",
    "new_tabs": "start",
    "history_days": 90,
    "downloads": "ask",
    "search": "duckduckgo"
  },
  "privacy": {
    "cookie_banners": true,
    "cookie_consent": false,
    "webrtc": false,
    "media_capture": false
  },
  "passwords": {
    "provider": "proton",
    "vaults": [],
    "passkeys": true,
    "cards": true,
    "addresses": true
  },
  "developer": {
    "disable_local_file_restrictions": false,
    "disable_cors": false
  }
}
```

`general.search` is `duckduckgo` or `google`. `passwords.provider` is
`proton`, or empty for none. `passwords.vaults`
has the share IDs of the vaults to use (`pass-cli vault list`). Leave it
empty for all of them, including new ones. `passwords.passkeys` (macOS),
`passwords.cards` and `passwords.addresses` say what to offer besides logins.

## How it works

[`main.go`](main.go) starts [go-shell](https://github.com/adrianliechti/go-shell)
with an embedded HTML interface. WKWebView on macOS and WebView2 on
Windows display the tabs, toolbar and inspector. The tab strip reserves
space for the native window buttons on either side. Drag a tab to reorder
it or to [move it to another window](#tabs-and-windows), or drag the empty
strip to move the window.

[`engine`](../../internal/engine) drives each tab: its page, its `browser.Compositor`
and its web inspector. Input and the window's scroll position go to the
page ahead of the page's own tasks, and frames go ahead of them while you
scroll. When a script of the page holds the frames back, the tiles you
scroll to are painted off the page's event loop, from the page as the last
frame left it, as Chrome's compositor does.

[`tab.go`](tab.go) gives each tab one WebSocket on go-shell's
authenticated loopback server. Tabs share cookies and storage through
one `browser.Browser`, with separate history, scroll positions and
inspectors. Tabs in private windows use a separate browser. A hidden tab
stops painting. Closing its socket releases the page. Closing the last
web page opens the Start Page. If the only tab shows the Start Page or
a blank page, closing it closes the window.

[`main.go`](main.go) gives the `browser.Browser` an HTTP cache on disk
(`browser.DirCache`) in `Scout/http` under the user's cache directory, so
that pages load their scripts, style sheets and images from it on later
visits and runs. Set `SCOUT_CACHE` to use another directory, or
`SCOUT_CACHE=off` to go without one.

### What pages see of the computer

Scout identifies itself as
`Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Scout/1.0.0 Safari/605.1.15 (like Chrome/159.0.0.0)`
on macOS, and with `(Windows NT 10.0)` on Windows. Like Chrome and Edge, it
has the `AppleWebKit` and `Safari` tokens only for compatibility: without
them Google serves old versions of its home page and sign-in. WebKit has
said `605.1.15` since 2018, whatever its version. The comment at the end is for
Teams. Scout keeps its own engine and omits Chromium client hints. It
doesn't pose as Chrome, which
[Google sign-in rejects](https://developers.googleblog.com/2020/08/guidance-for-our-effort-to-block-less-secure-browser-and-apps.html).
On Windows 11, Scout keeps `Windows NT 10.0` for compatibility,
[as Edge does](https://learn.microsoft.com/en-us/microsoft-edge/web-platform/user-agent-guidance/).
Sites such as Google Accounts use the browser identity to choose a
sign-in form. YouTube sign-in stays in the same Scout tab.

Set `SCOUT_USER_AGENT` before launching Scout to replace the entire
user agent in HTTP requests and `navigator.userAgent` in both regular
and private windows. Unset it or leave it empty to restore the default.
To try a different value with a local macOS build, run

```sh
SCOUT_USER_AGENT='MyBrowser/1.0' ./build/Scout.app/Contents/MacOS/Scout
```

[`device.go`](device.go) reads the operating system, processor cores,
memory and preferred languages. The browser profile determines which of
these a page sees in `navigator` and HTTP client hints. Memory is rounded.
[`page.js`](../../internal/engine/page.js) reports the window's position and screen
so that `screen`, `outerWidth`, `screenX` and `devicePixelRatio` follow
the window when it moves to another display.

### Profile and private windows

The profile keeps what you would expect a browser to remember, in
`Scout/Default` under the user's configuration directory
(`~/Library/Application Support` on macOS, `%AppData%` on Windows):

- `Storage`: what pages store, through `browser.Options.Storage`. It
  holds cookies that have an expiry, and each origin's localStorage,
  IndexedDB databases, Cache API caches and origin private file system.
  Scout stores OPFS files separately on disk so a site can read part of
  a large file without loading the full file into memory.
  Session cookies, sessionStorage and service worker registrations end
  when Scout quits, as in Chrome when it doesn't restore the session.
  Changes are written within a second and when Scout quits.
- `History`: the browsing history ([History](#history)).
- `settings.json` holds the [settings](#settings).

Set `SCOUT_PROFILE` to use another directory, or `SCOUT_PROFILE=off` to
disable the persistent profile. With the disk cache enabled, OPFS then
uses temporary files in the cache directory until Scout quits. Set
`SCOUT_CACHE=off` as well to disable the HTTP cache and keep OPFS in
memory. Only one Scout should use a profile at a time.

File › New Private Window (⇧⌘N, Ctrl+Shift+N) opens a window with dark
bars and a Private badge. As with Chrome's incognito windows, its tabs
share a `browser.Browser` of their own, with an HTTP cache in memory and
no storage on disk. Their visits are left out of History. A private
window's new windows and links opened in a new window are private too.
What its pages stored goes when the last private window closes.

### Certificate warnings

If Scout can’t verify a site’s certificate, open **Certificate details**
to see the error and compare the SHA-256 fingerprint with one you trust.
Choose **Accept until Scout quits** to retry the page. The address bar
shows **Not verified** while you’re on a page loaded with an exception.

The exception covers only that certificate on the displayed host and port.
Tabs in regular windows share it until Scout quits. Private windows keep
their own exceptions until the last private window closes. A different
certificate goes through normal verification again. Scout never offers an
exception for a site that requires strict transport security (HSTS).

### Tabs and windows

Drag a tab out of the window to open a new window where you drop it, or
drop it among the tabs of another window. You can also right-click the
tab to move, reload, duplicate or close it. Moving a tab keeps its
scripts running and preserves form entries, history and playback.
The original window closes if it has no tabs left. Private tabs can
only move to other private windows.

Each tab has a WebSocket between the window and its `engine.Tab`. To move
one, the window lets go of the tab, and [`moving.go`](moving.go) keeps it
until the other window's socket asks for it. If none does, the tab goes back
to where it was. [`windows.go`](windows.go) passes the messages between the
windows and shows the tab menu.

### Full screen

On macOS, press ⌃⌘F or click the green window button to enter full
screen. Move the pointer to the top to reveal the tabs and toolbar.
They also appear when you press ⌘L or open a new tab to type an address.
[`titlebar_darwin.m`](titlebar_darwin.m) adds two web views to the title
bar, and `scout.js` moves the tabs and toolbar into them.

The following tests open Scout on a macOS desktop and briefly cover the
screen.

```sh
go test -count=1 -tags scout_live -run TestLive .
```

### Address bar

Click the address bar or press ⌘L (Ctrl+L on Windows) to see up to six
recent pages. Type to match words in titles and addresses. Address
prefixes rank first, followed by title prefixes, with frequent and recent
visits breaking ties. Suggestions come from local History. Private
windows show only the search or navigation action.

While you type an address, Scout shows the rest of the first matching
address in dimmed text after the cursor. You can omit `https://` and
`www.`. Press →, Tab or End to accept the completion, or keep typing.

Enter opens the address or searches for the text you typed, with the
[search provider](#general) you chose.
Use ↑ and ↓ to preview a suggestion and Enter to open it, or click it.
Middle-click or ⌘-click (Ctrl-click on Windows) opens a background tab.
Escape dismisses suggestions and restores your typing. Press it again
to return to the page.

### History

[`history.go`](history.go) records each top-level navigation to a web
page or a file as a visit, with the title its document sets while it
loads or within five seconds after, as Chrome records it. It doesn't
record the tab's own pages, error pages, frames or private windows.
Visits are kept for 90 days by default in the profile's `History` file,
one JSON record per line. [General](#general) controls how long to keep
them. The file is compacted when it opens and also keeps
each site's favicon, once a page has loaded it.

File › Show All History (⌘Y, Ctrl+H), the clock button in the toolbar, or
Show Full History in the menus of Back and Forward opens the History page
at `scout://history`. Like Chrome, Scout switches to a tab that already
shows it, or uses the start page's tab. The page looks like Safari's
History: one row per day, newest first, with how many pages it holds.
Open a day to list its pages by title, address and favicon. Each page is
listed once per day, at its last visit. A long address is shortened in
the middle. Searching by title and address opens the days with matches.
Drag the line between the column titles to resize the columns.

Click a row to select it, ⌘-click or Shift-click to select more, or use
the arrow keys (Left and Right close and open a day). Double-click a page
or press Return to open it in the tab. ⌘ (Ctrl on Windows) opens it in a
background tab instead, as does a middle-click. Delete removes the
selected pages from that day, or the whole day if its row is selected.
Right-click for Open, Open in New Tab, Open in New Window, Copy Address
and Delete. Clear History… removes everything. History doesn't change
cookies or site data. The History page is part of the window.
[`web/history.html`](web/history.html) runs in the web view over the
tab's own blank page, so Back, Forward and Reload treat it as a page.

Right-click or press and hold Back or Forward to see where they go, as in
Chrome. The menu shows up to 12 entries, nearest first, and Show Full
History.

### Export as PDF or image

File › Export as PDF… (⌘P, Ctrl+P) and Export as Image… (⇧⌘S,
Ctrl+Shift+S), also in the page's context menu, save the whole page as it
is laid out in the window. A full-page screenshot of the scrollable
document is painted at the window's scale, up to 2x and within 64
megapixels. A very long page is cut at the bottom.
[`pdf.go`](pdf.go) writes one long PDF page, like Safari's Export as
PDF, with 1 CSS pixel as 0.75 pt, as Chrome prints. The image is
lossless, links are clickable and in-page links jump within the
document. The PDF is a picture of the page, so its text cannot be
selected or searched. Export as Image saves a PNG, or a JPEG when the
file name ends in `.jpg` or `.jpeg`.

[`window.go`](window.go) opens further windows (File › New Window, or
Open Link in New Window) with the same interface. The tabs of every
window share the one `browser.Browser`, but for private windows (see
[Profile and private windows](#profile-and-private-windows)). Each window
gets a go-shell `Renderer` of its own, which it gives back when it closes.

[`native.go`](native.go) maps Scout's tiles, fixed content and sticky
content to ordered go-shell image layers. Only changed rectangles need
pixels. Scrolling moves retained images. Core Animation presents IOSurfaces
on macOS and DirectComposition presents Direct3D 11 surfaces on Windows.
A canvas that changes in every frame, such as a WebGL scene, or that fades
or moves, gets a layer with its bitmap at its own size, which the system
scales to the canvas's size on the display. A canvas right below such a one
gets a layer too.

[`media.go`](media.go) plays the pages' audio and video. Each tab's view
is its page's `browser.MediaHost`: a player becomes a go-shell `Video`,
which decodes the samples Scout gives it ahead of the element's clock
(VideoToolbox and AudioToolbox on macOS, Media Foundation on Windows) and
plays them on that clock.
`native.go` puts a video's frames where the compositor's video layer is,
in paint order among the page's layers, fitted by its `object-fit`.
Sites can put a player and its controls in fullscreen. Videos with built-in
controls also have a fullscreen button. Press Escape to leave fullscreen
or switch tabs to restore the browser controls.
What plays is what go-shell decodes (`shell.Decodes`): H.264 and HEVC
with AAC, MP3 or Opus in MP4, VP9 and AV1 where the platform decodes them
(on Windows, HEVC, VP9 and AV1 with their Store extensions), and MP3
files. With `SCOUT_RENDERER=canvas`, pages get no media types.

[`page.js`](../../internal/engine/page.js) reports the viewport, device scale, input and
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

### Filling in forms

`browser.Options.Autofill` takes a `browser.AutofillProvider`, which has
the logins for a page, the cards and the addresses, and fetches what they
hold. The engine shows them in a popup
([`autofill.go`](../../browser/autofill.go)), and recognizes and fills in
the fields of each kind ([`login.go`](../../browser/login.go),
[`card.go`](../../browser/card.go), [`address.go`](../../browser/address.go)).
[`internal/passwords`](../../internal/passwords) is the provider the app
uses. It keeps the lists, matches logins with pages and talks to the
password manager through a small `Provider` interface, which Proton Pass
implements.

For WebAuthn sign-in, [`passkey.go`](../../browser/passkey.go) checks the
origin and relying party ID before asking the tab’s `browser.PasskeyProvider`.
The [account chooser](passkey_darwin.m) belongs to the native window.
[`internal/passwords`](../../internal/passwords/proton_passkey.go) reads
the selected credential and signs only after approval.

### Downloads

[`download.go`](download.go) connects `browser.Options.Download` to go-shell's
native Save dialog or your Downloads folder. User-initiated attachments, binary files and supported
archives stream to disk without replacing the page. Links with `download`
also work for same-origin files, blobs and data URLs.

The chosen destination is replaced only after the transfer succeeds.
Automatic downloads keep existing files and add a number to duplicate
names, for example `report (1).pdf`.
Closing a tab leaves downloads running. Quitting Scout cancels them.

### Clipboard

Copy and cut send a single item to the native clipboard through go-shell.
Pages can provide several representations in a `copy` or `cut` handler
using `clipboardData.setData` and `preventDefault()`. Text, HTML, RTF and
PNG use native formats. Custom MIME types can travel between go-shell apps.
The default action copies the selected text. Passwords cannot be copied or cut.

Website copy buttons write to the same clipboard through
`navigator.clipboard.writeText()`, `navigator.clipboard.write()` or
`document.execCommand("copy")`. Scripted copies and cuts require a focused
document and a recent user action. A failed copy leaves the selection intact.

Scout reads the system clipboard on a trusted paste event. A page can
inspect the formats in `event.clipboardData`, including a PNG as a file.
The default edit inserts plain text. Canceling the shortcut, `paste` or
`beforeinput` prevents that edit. With read permission, scripts can read
Scout's internal clipboard. System paste events keep their data separate.

### Context menu

Right-clicking a page (Control-click on macOS) fires `contextmenu`. Unless
the page cancels it, [`contextmenu.go`](contextmenu.go) shows go-shell's
native menu at the pointer: an `NSMenu` on macOS, a themed Win32 popup
menu on Windows. Like Chrome's, it offers what fits the spot that was
clicked:

- a link: open it in a new background tab or a new window, copy its address
- an image: open it in a new background tab, copy its address
- a text field: cut, copy, paste and select all
- selected text: copy it, search for it in a new tab
- anywhere else: back, forward and reload; export as PDF or image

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

### Find in page

File › Find… (⌘F; Ctrl+F on Windows) opens a bar under the toolbar, as in
Safari. The page dims around the matches: the current one is yellow, the
others are outlined. Return and ⇧Return, or ⌘G and ⇧⌘G, go to the next
and the previous match, around the ends of the page. Begins with finds the
text only at the start of a word. Escape or Done closes the bar and leaves
the match selected.

The search covers the text that shows, also in frames and shadow trees, but
not what is typed in form fields. Case makes no difference, and neither do
accents that the search text lacks: "uber" finds "Über". The matches follow
the page as it changes. Each tab has its own search, which ends when the tab
goes to another page. The engine's part is `browser.Context.Find`.

### Shortcuts

The keys are Chrome's on each platform.

| Action | macOS | Windows |
|---|---|---|
| New / close tab | ⌘T / ⌘W | Ctrl+T / Ctrl+W or Ctrl+F4 |
| Reopen closed tab | ⇧⌘T | Ctrl+Shift+T |
| Next / previous tab | ⌃Tab, ⌥⌘→ or ⇧⌘] / ⌃⇧Tab, ⌥⌘← or ⇧⌘[ | Ctrl+Tab or Ctrl+PgDn / Ctrl+Shift+Tab or Ctrl+PgUp |
| First to eighth / last tab | ⌘1 to ⌘8 / ⌘9 | Ctrl+1 to Ctrl+8 / Ctrl+9 |
| New window | ⌘N | Ctrl+N |
| New private window | ⇧⌘N | Ctrl+Shift+N |
| Address bar | ⌘L or ⌥⌘F | Ctrl+L, Ctrl+K, Ctrl+E, Alt+D or F6 |
| Open what the address bar has in a new tab | ⌘Return (behind) | Alt+Enter (in front) |
| Link in a new tab / in front | ⌘-click or middle-click / ⇧⌘-click | Ctrl+click or middle-click / Ctrl+Shift+click |
| Link in a new window | ⇧-click | Shift+click |
| Back / forward | ⌘[ or ⌘← / ⌘] or ⌘→ | Alt+Left / Alt+Right |
| Home page | ⇧⌘H | Alt+Home |
| Reload tab | ⌘R | Ctrl+R or F5 |
| Stop loading | Esc | Esc |
| Find in page | ⌘F | Ctrl+F or F3 |
| Find next / previous | ⌘G / ⇧⌘G | Ctrl+G or F3 / Ctrl+Shift+G or Shift+F3 |
| Select all | ⌘A | Ctrl+A |
| Cut / copy / paste | ⌘X / ⌘C / ⌘V | Ctrl+X / Ctrl+C / Ctrl+V |
| Zoom in / out | ⌘+ / ⌘− | Ctrl++ / Ctrl+− |
| Actual size | ⌘0 | Ctrl+0 |
| Show all history | ⌘Y | Ctrl+H |
| Clear history | ⇧⌘⌫ | Ctrl+Shift+Delete |
| Open file | ⌘O | Ctrl+O |
| Export as PDF / image | ⌘P / ⇧⌘S | Ctrl+P / Ctrl+Shift+S |
| Settings | ⌘, | Ctrl+, |
| Toggle Scout's inspector | ⌥⌘I | Ctrl+Shift+I or F12 |
| Console | ⌥⌘J | Ctrl+Shift+J |

A window reopens up to 25 closed tabs, each at the address it showed. A
private window keeps none.

The start page shows [Scout](../../internal/engine/standing.svg) above a search field
and follows the window's light or dark appearance. Its tab and the app
icon use a [close-up](../../internal/engine/mascot.svg), which [`tools/icon.go`](tools/icon.go)
renders with Scout's SVG renderer on a transparent background.

On macOS, `appbundle` turns the portrait into a layered icon. The Dock and
Finder follow **System Settings → Appearance → Icon & widget style**.
Choose **Dark → Auto** to switch between light and dark backgrounds with
the system appearance, or **Tinted** to use your chosen color.

`task build` packages the app with go-shell's `appbundle` tool. The output is
`build/Scout.app` on macOS or `build/Scout.exe` on Windows.
To cross-compile for Windows x64, run
`task build TARGET_OS=windows TARGET_ARCH=amd64`.
