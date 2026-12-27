# Conformance and comparison

The layout and screenshot comparisons use Chrome measurements from Linux.
For consistent line breaks and glyph sizes across machines, run
`sh test/reference-fonts.sh` once before `go test ./...`. It downloads and
verifies four Debian packages and extracts DejaVu Sans, Noto Color Emoji,
Loma and WenQuanYi Zen Hei into `test/reference-fonts`. Only the browser,
layout and paint tests use that directory. Remove it to test with the
machine's own fallback fonts again.

`go test ./...` tests scout on its own. The commands here run scout against
references from outside: test suites that need a checkout of their own,
and Chrome.

| Directory | Runs |
|---|---|
| [`test262`](test262) | [test262](https://github.com/tc39/test262), the ECMAScript conformance suite, against `scout/js` |
| [`wpttest`](wpttest) | [web-platform-tests](https://web-platform-tests.org) testharness.js and visual reference tests, with a WPT server |
| [`chromecompare`](chromecompare) | Selenium, WebdriverIO and Puppeteer suites against `scout driver` and Chromium ([README](chromecompare/README.md)) |
| [`pagecompare`](pagecompare) | pages rendered in scout and in Chrome, and where they differ ([README](pagecompare/README.md)) |
| [`pageperf`](pageperf) | recorded pages, and the time, CPU and memory they take ([README](pageperf/README.md)) |
| [`webgpu`](webgpu) | Three.js WebGPU rendering, compute and readback on software and Metal ([README](webgpu/README.md)) |
| [`browserbench`](browserbench) | Speedometer 3.1, JetStream 3 and MotionMark 1.3.2, and how two builds compare ([README](browserbench/README.md)) |

```sh
go run ./test/test262 -dir /path/to/test262  # ECMAScript conformance
go run ./test/wpttest -dir /path/to/wpt      # web-platform-tests
go run ./test/wpttest -dir /path/to/wpt -reftest -dirs css/css-display -j 2 -v
```

Use `-reftest` with a version 9 WPT manifest and the same running WPT server.
It selects visual tests, compares 800×600 screenshots, supports fuzzy pixel
limits and waits for `reftest-wait` to clear after `TestRendered`. A match
must satisfy at least one positive reference if present and differ from
every negative reference. Tests requesting custom viewport sizes, DPI or
testdriver are reported as unsupported. `-run`, `-n`, `-list` and `-json`
work as for testharness. Include `-reftest` when summarizing these reports.

For the two-width website comparison and loading checks, see
[pagecompare](pagecompare/README.md#compare-layout-and-loading-across-builds).

The [README](../README.md#tests) has the details, with the WebAssembly
specification tests, which `go test ./wasm` runs.
