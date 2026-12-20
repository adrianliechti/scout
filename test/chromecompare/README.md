# chromecompare

Runs the same WebDriver client suites against `scout driver` and against
Chromium (through chromedriver), then reports the two side by side:

- `py/sel_smoke.py`: Selenium, WebDriver classic (64 checks)
- `py/sel_bidi.py`: Selenium with `webSocketUrl` (BiDi modules next to classic)
- `js/wdio_smoke.mjs`: WebdriverIO v10 (BiDi by default)
- `js/pptr_smoke.mjs`: Puppeteer over WebDriver BiDi
- `js/bench.mjs`: one Puppeteer workload timed on both, plus memory (PSS)
- `js/shots.mjs` + `compose.py`: full-page screenshots of `site/*.html`,
  composed as scout | Chromium | differing pixels

Chromium runs twice: as shipped, and with the back/forward cache off,
because its BiDi layer loses a page restored from that cache.

## Run

```sh
python3 -m pip install -r test/chromecompare/py/requirements.txt
CHROME_BIN=/path/to/chrome CHROMEDRIVER=/path/to/chromedriver test/chromecompare/run.sh
```

It needs Go, Node.js (the first run installs `js/node_modules`), Python 3
with Selenium and Pillow, a Chromium and the chromedriver of the same
major version. The Chrome for Testing build of both:

```sh
npx @puppeteer/browsers install chrome-headless-shell@stable chromedriver@stable
```

Results go to `test/chromecompare/results/`: `report.md` (pass counts,
timings and every check whose outcome or value differs), per-suite JSON and
logs, `bench-*.json` and `compare-*.png`.

Ports (`SITE_PORT` 8765, `SCOUT_PORT` 4444, `CHROMEDRIVER_PORT` 9515) and
`PYTHON` can be overridden. A single suite runs on its own once the servers
are up, e.g. `cd js && TARGET=chrome node pptr_smoke.mjs`.
