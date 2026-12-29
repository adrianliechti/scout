# pagecompare

Renders pages in scout and in a local Chrome (or Chromium, or Edge) and
shows where they differ:

- `NAME.png`: scout | Chrome | the differing pixels, in red over a faded
  Chrome; `NAME-scout.png` and `NAME-chrome.png` are the two screenshots
- the elements whose boxes differ, printed and written to
  `NAME-boxes.txt`, with the computed styles that differ on them
- the uncaught page errors only scout has, with their stacks

```sh
go run ./test/pagecompare https://example.com
go run ./test/pagecompare -snapshot -font Arial https://www.blick.ch/
go run ./test/pagecompare -full page.html other.html
```

Pages are URLs or local HTML files (served from 127.0.0.1 to both). Results
go to `pagecompare-out/` (`-o`).

## Compare layout and loading across builds

[layout.txt](layout.txt) has 31 public pages, including the Blick article.
The script tests 1280×850 and 390×844 CSS pixels. Both use the desktop
browser profile at scale 1. The narrow width exercises responsive layout.
Use the same machine, installed fonts and Chrome build for both runs.

```sh
work=$(mktemp -d)
sh test/pagecompare/layout.sh record "$work/corpus"
sh test/pagecompare/layout.sh run "$work/corpus" "$work/before"

# After changing Scout, reuse the corpus and choose a fresh output directory.
sh test/pagecompare/layout.sh run "$work/corpus" "$work/after" "$work/before"
open "$work/after/index.html"  # macOS
```

The recording step uses the network. Use public pages in a fresh profile.
Recordings, HTML, screenshots and errors may include cookies or other personal
data. Keep the working directory private and outside version control. Repeating
`record` fills gaps and rebuilds snapshots. Take a fresh baseline afterwards.
For a smaller run, set `PAGES` to a URL list when recording. The corpus keeps
a copy. `JOBS` sets parallelism for static comparisons only. To use prebuilt
tools set `PAGECOMPARE` and `PAGEPERF` to their paths.

The local HTML report works from disk. Keep its directory structure and
the relative path to the baseline for the earlier screenshots. Click a site
to see the pictures, elements and exceptions. Sort by **Most improved** or
**Most regressions** to rank changes in visible box counts. Choose **Before
and after** to see both Scout screenshots side by side for a matched input.
The navigation section shows Scout's first composited frames on the
article and checks scrolling, a warm reload, a visit to the Blick homepage,
Back and Forward. The following files contain the measurements.

| Output | What it measures |
|---|---|
| `corpus/audit.md` | Which CSS rules and declarations were dropped at recording time |
| `static.md` and `static.jsonl` | Same saved HTML and recorded resources in both engines, with animations finished |
| `load.md` and `load.jsonl` | Cold scripted loads and movement samples in both browsers |
| `slow.md` and `slow.jsonl` | The first Blick article under slower font, CSS and image loading in both engines |
| `SIZE/scroll.jsonl` | Scout loading, scrolling and reloading in the same tab |
| `SIZE/navigation.jsonl` and `SIZE/frames/` | The Blick navigation and initial article frames if the list includes an article |
| `SIZE/late-font.jsonl` and `SIZE/late-font/` | First frames in Scout with an extra 900 ms font delay on the Blick article |
| `SIZE/static/`, `SIZE/load/` and `SIZE/slow/` | Screenshots, pixel comparisons and element reports |

The usual scripted runs delay each replayed response by 25 ms, plus 30 ms for
style sheets, 40 ms for fonts and 125 ms for images. They sample for 600 ms
after load. A warm cache can serve resources without those delays. Individual
runs can vary with CPU load and script timing. Repeat a suspect page with
[`pageperf`](../pageperf/README.md) and inspect its saved frames.

The slower Blick case adds 180 ms for fonts, 125 ms for style sheets and
350 ms for images to the 25 ms delay. It samples for 900 ms after load.
Both this case and the navigation test track the headline and its siblings,
including the lead and publication date. This catches changes in line count
that move the date while leaving the top of the headline in place.
The separate first-frame test delays fonts by 900 ms instead of 180 ms
and samples for 1200 ms after load. It spaces saved frames 100 ms apart
so that a busy page still has room in the strip for the font swap.
The navigation test keeps consecutive frames for early changes. Open
either sequence below the table. A web font can change the painted text
before there are two position samples to compare.

Start with the static comparison. Each engine performs a layout and waits
for the document's fonts to settle, bounded by `-timeout`. A failed font
or a late optional font can still leave text in a fallback face. The
recurring groups count distinct URLs
across widths and prioritize boxes intersecting either viewport. A box can
still be clipped, covered or much taller than the viewport. Each ancestor
whose own dimensions differ counts separately. Line counts use range
rectangles on simple text leaves among the differing boxes. Groups describe
symptoms and help find a small regression test for the underlying cause.

In the scripted comparison, check missing inputs and different DOMs before
attributing a movement to layout. Requests missing from a read-only replay
fail. The two browsers can request different resources, especially in
cross-origin frames. The report calls out mismatches and missing requests.
The sampler follows the same elements across consecutive animation frames
and ignores movements of 2 CSS pixels or less. It can miss the first paint,
newly inserted elements, movement fully out of view, and untracked content.
See the frame strip for changes before the first pair of samples.
Compare `move` (largest single step) with `displacement` (largest distance
from the initial position during an uninterrupted stretch in view). A font
swap can move two lines in one frame in one browser and over two frames in
the other. These are distances in CSS pixels, separate from CLS.

### Reproduce one page

```sh
corpus="$work/corpus/1280x850"
go run ./test/pagecompare -systemfonts -viewport 1280x850 -freeze \
    -from "$corpus/snapshots" -replay "$corpus/rec" -o "$work/check" https://www.nzz.ch/
go run ./test/pagecompare -systemfonts -viewport 1280x850 -shifts \
    -replay "$corpus/rec" -watch 'header,main,h1,article p,h1 ~ *' -font-delay 200ms \
    -o "$work/loading" https://www.nzz.ch/
```

`-replay DIR` reads [pageperf](../pageperf/README.md) responses in both
browsers. `-record` with `-snapshot` or `-from` lets Scout fill missing
responses while preparing the corpus. Snapshots are served under the page
URL to retain same-origin font and SVG references. `-systemfonts` enables
the desktop app's installed font selection. `-shifts` requires scripts.

Add `-base before.jsonl` to `-report after.jsonl` to compare only matching
URLs, sizes, rendering profiles, response digests and snapshot hashes. A
scripted page can still build a different DOM from identical inputs. To
rebuild the interactive report, run the following command.

```sh
go run ./test/pagecompare -dashboard "$work/after" -base "$work/before" >"$work/after/index.html"
```

## Reading the element list

Elements are matched by their path from `<body>` (child indexes, so
`0/1/3` is the fourth child of the second child of `<body>`). An element is
listed when its size, or its offset within its parent, differs by more
than `-tol` px (2): so a box that only moved because an ancestor or an
earlier sibling did is not listed, and the first entries in document order
are usually the causes. Under each, the computed styles (`getComputedStyle`)
that differ, as `scout ≠ chrome`. A difference such as
`grid-column-start: auto ≠ hdr` points straight at what scout got wrong.

`DOMs differ` means the two documents have different elements (scripts
ran differently): paths after the first mismatch are not compared.

## Making the comparison fair

- `-snapshot` loads the page in scout once, then gives both browsers that
  DOM as static HTML, scripts removed. Linked style sheets are written
  into it as `<style>` elements with the site's own text, fetched again
  with `url()`s and `@import`s made absolute. Chrome can still request
  resources such as images, fonts and frames.
  Both render the same input, so what differs is scout's CSS, layout and
  painting, not the site's scripts, ads or the news of the minute. When a
  sheet cannot be fetched, scout's serialization of the rules it parsed
  stands in, and a rule scout dropped is then missing for Chrome too.
  The page errors listed are then all those scout's load threw: Chrome
  runs none of the page's scripts, so check an error in Chrome before
  taking it for scout's.
- `-font Arial` forces one font on every element: scout sets text
  without hinting (and Latin-like text without contextual shaping), and
  in its own metric-compatible fonts where a page names system fonts, so
  without it every text width differs a little.
- `-no-js` turns off the page's JavaScript in both.
- Chrome runs headless with the light color scheme (with `-dark`, both
  prefer the dark one) and the viewport of `-viewport` (1440x900), as
  scout does. Headless Chrome has no pointing
  device, so it is given a mouse, as scout's desktop Chrome has: both
  match `(hover: hover)` and `(pointer: fine)`. Both render at a device
  scale factor of 1 (scout's Mac profile would have 2, and match
  `(min-resolution: 2dppx)` and `(color-gamut: p3)`), and Chrome's
  screen is the one scout's profile has for the viewport (headless
  Chrome's own is 800x600, which device-width queries see).
- `-freeze` runs CSS animations and transitions to their end at once in
  both (with `-snapshot` too), so that the screenshots do not catch them
  at different moments.

`-full` compares whole pages (up to `-max-height` px). `-pixel-tol` sets
the per-channel color difference below which pixels count as equal (24):
text anti-aliasing differs between the engines anyway.

## Chrome

`-chrome`, else `$CHROME_BIN`, else the first Chrome, Chrome for Testing,
Chromium, chrome-headless-shell (from `npx @puppeteer/browsers install
chrome-headless-shell@stable`) or Edge in the usual places. scout's surface
follows Chrome's current version, so compare with a current one.

## Many sites: the compatibility harness

```sh
go run ./test/pagecompare -list test/pagecompare/sites.txt -snapshot -css-audit \
    -j 2 -q -resume -o out -json out/results.jsonl
go run ./test/pagecompare -report out/results.jsonl -top 40 > report.md
```

- `-list FILE` adds the pages of a file, one per line; a `# name` line
  starts a category. `sites.txt` has hand-picked pages (news, shopping,
  documentation, products, public sector) and the start of the Tranco
  top sites list.
- `-j N` compares N pages at once, each with its own Chrome (a page can
  take a few GB in both browsers: mind the memory). `-q` prints one line
  per page.
- `-json FILE` appends each page's results (pixel share, the misplaced
  boxes with their differing computed styles, scout's page errors, the
  CSS audit) as JSON Lines. `-resume` skips a matching successful run.
  A new viewport, changed replay files, edited input HTML with `-from`,
  or a failed previous run will trigger another comparison.
- `-css-audit` (with `-snapshot`) parses every style sheet of the page in
  both browsers through `new CSSStyleSheet().replaceSync(text)` and lists,
  rule by rule, the declarations and rules Chrome keeps and scout drops
  (and the other way round, and values both keep but serialize
  differently): it shows CSS scout does not support even where the page
  happens to render the same.
- `-report FILE` summarizes a results file as Markdown: the pages that
  differ most with their first misplaced box, the computed styles that
  differ on the most pages, what the CSS audit found on the most pages,
  and the errors scout's pages threw.
