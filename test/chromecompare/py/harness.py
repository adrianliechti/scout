"""Shared by the Selenium suites: TARGET=scout|chrome picks the browser,
RESULTS=<file> receives every check's outcome and timing as JSON."""
import json
import os
import time

from selenium import webdriver

TARGET = os.environ.get("TARGET", "scout")
CHROME = os.environ.get("CHROME_BIN", "/opt/pw-browsers/chromium")
BASE = f"http://127.0.0.1:{os.environ.get('SITE_PORT', 8765)}/"
SCOUT_URL = f"http://127.0.0.1:{os.environ.get('SCOUT_PORT', 4444)}"
DRIVER_URL = f"http://127.0.0.1:{os.environ.get('CHROMEDRIVER_PORT', 9515)}"
results = []


def check(name, fn):
    t = time.perf_counter()
    try:
        r = fn()
        if r is False:
            raise AssertionError("returned False")
        ms = (time.perf_counter() - t) * 1000
        value = None if (r is None or r is True) else repr(r)[:120]
        results.append({"name": name, "ok": True, "value": value, "ms": ms})
        print("ok  ", name, value or "")
    except Exception as e:  # noqa: BLE001
        ms = (time.perf_counter() - t) * 1000
        msg = (type(e).__name__ + " " + (str(e).splitlines()[0] if str(e) else ""))[:300]
        results.append({"name": name, "ok": False, "error": msg, "ms": ms})
        print("FAIL", name, msg)


def options():
    opts = webdriver.ChromeOptions()
    opts.add_argument("--window-size=1280,800")
    if TARGET == "chrome":
        opts.binary_location = CHROME
        opts.add_argument("--headless=new")
        opts.add_argument("--no-sandbox")
        if os.environ.get("NO_BFCACHE"):
            opts.add_argument("--disable-features=BackForwardCache")
    return opts


def remote(opts):
    url = DRIVER_URL if TARGET == "chrome" else SCOUT_URL
    return webdriver.Remote(url, options=opts)


def finish(**extra):
    if os.environ.get("RESULTS"):
        with open(os.environ["RESULTS"], "w") as f:
            json.dump({"target": TARGET, **extra, "results": results}, f, indent=1)
    return sum(1 for r in results if not r["ok"])
