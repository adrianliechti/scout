# pagecompare

Renders pages in scout and in a local Chrome (or Chromium, or Edge) and
shows where they differ:

- `NAME.png`: scout | Chrome | the differing pixels, in red over a faded
  Chrome; `NAME-scout.png` and `NAME-chrome.png` are the two screenshots
- the elements whose boxes differ, printed and written to
  `NAME-boxes.txt`, with the computed styles that differ on them
- the uncaught page errors only scout has, with their stacks

```sh
go run ./tools/pagecompare https://example.com
go run ./tools/pagecompare -snapshot -font Arial https://www.blick.ch/
go run ./tools/pagecompare -full page.html other.html
```

Pages are URLs or local HTML files (served from 127.0.0.1 to both). Results
go to `pagecompare-out/` (`-o`).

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
  (their `url()`s and `@import`s made absolute), so Chrome fetches
  nothing from the site but images: sites behind bot protection that
  turns headless Chrome away (neowin.net's Cloudflare) still compare.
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
go run ./tools/pagecompare -list tools/pagecompare/sites.txt -snapshot -css-audit \
    -j 2 -q -resume -o out -json out/results.jsonl
go run ./tools/pagecompare -report out/results.jsonl -top 40 > report.md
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
  CSS audit) as JSON Lines; `-resume` skips the pages it already has, so
  an interrupted run continues.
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
