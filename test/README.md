# Conformance and comparison

`go test ./...` tests scout on its own. The commands here run scout against
references from outside: test suites that need a checkout of their own,
and Chrome.

| Directory | Runs |
|---|---|
| [`test262`](test262) | [test262](https://github.com/tc39/test262), the ECMAScript conformance suite, against `scout/js` |
| [`wpttest`](wpttest) | [web-platform-tests](https://web-platform-tests.org) testharness.js tests, with a WPT server |
| [`chromecompare`](chromecompare) | Selenium, WebdriverIO and Puppeteer suites against `scout driver` and Chromium ([README](chromecompare/README.md)) |
| [`pagecompare`](pagecompare) | pages rendered in scout and in Chrome, and where they differ ([README](pagecompare/README.md)) |
| [`pageperf`](pageperf) | recorded pages, and the time, CPU and memory they take ([README](pageperf/README.md)) |
| [`browserbench`](browserbench) | Speedometer 3.1 and JetStream 3, and how two builds compare ([README](browserbench/README.md)) |

```sh
go run ./test/test262 -dir /path/to/test262  # ECMAScript conformance
go run ./test/wpttest -dir /path/to/wpt      # web-platform-tests
```

The [README](../README.md#tests) has the details, with the WebAssembly
specification tests, which `go test ./wasm` runs.
