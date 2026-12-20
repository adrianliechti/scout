"""Side-by-side report of the suite results in results/*.json."""
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
RESULTS = os.environ.get("RESULTS_DIR", os.path.join(HERE, "results"))
SUITES = [
    ("sel_smoke", "Selenium (classic)"),
    ("sel_bidi", "Selenium + BiDi"),
    ("wdio_smoke", "WebdriverIO v10 (BiDi)"),
    ("pptr_smoke", "Puppeteer (BiDi)"),
]
CFGS = ["scout", "chrome", "chrome-nobfcache"]


def load(suite, cfg):
    p = os.path.join(RESULTS, f"{suite}-{cfg}.json")
    if not os.path.exists(p):
        return None
    with open(p) as f:
        return json.load(f)


def cell(r):
    if r is None:
        return "—"
    if not r["ok"]:
        return "FAIL: " + r["error"][:70].replace("|", "\\|")
    return (r["value"] or "ok").replace("|", "\\|")


out = []
out.append("| Suite | scout | Chrome | Chrome, no BFCache | session start (scout / Chrome) | suite time (scout / Chrome) |")
out.append("|---|---|---|---|---|---|")
detail = []
for suite, title in SUITES:
    data = {c: load(suite, c) for c in CFGS}
    if not data["scout"]:
        continue
    row = [title]
    for c in CFGS:
        d = data[c]
        if d is None:
            row.append("—")
            continue
        n = len(d["results"])
        ok = sum(r["ok"] for r in d["results"])
        row.append(f"{ok}/{n}")
    p, c = data["scout"], data["chrome-nobfcache"] or data["chrome"]
    row.append(f"{p.get('startMs', 0):.0f} ms / {c.get('startMs', 0):.0f} ms")
    row.append(f"{p.get('totalMs', 0)/1000:.2f} s / {c.get('totalMs', 0)/1000:.2f} s")
    out.append("| " + " | ".join(row) + " |")

    # Checks whose outcome or value differs.
    by = {cfg: {r["name"]: r for r in (data[cfg] or {"results": []})["results"]} for cfg in CFGS}
    names = [r["name"] for r in p["results"]]
    diffs = []
    for name in names:
        a, b, b2 = by["scout"].get(name), by["chrome"].get(name), by["chrome-nobfcache"].get(name)
        if cell(a) != cell(b) or cell(a) != cell(b2):
            diffs.append(f"| {name} | {cell(a)} | {cell(b)} | {cell(b2)} |")
    if diffs:
        detail.append(f"\n**{title}**: checks with different results\n")
        detail.append("| Check | scout | Chrome | Chrome, no BFCache |")
        detail.append("|---|---|---|---|")
        detail.extend(diffs)

    # Slowest relative checks.
    timing = []
    for name in names:
        a, b = by["scout"].get(name), by["chrome-nobfcache"].get(name)
        if a and b and a["ok"] and b["ok"]:
            timing.append((name, a["ms"], b["ms"]))
    if timing:
        tp = sum(t[1] for t in timing)
        tc = sum(t[2] for t in timing)
        detail.append(f"\n{title}: checks passing on both take {tp:.0f} ms on scout vs {tc:.0f} ms on Chrome (no BFCache)."
                      f" Slowest on scout relative to Chrome: "
                      + ", ".join(f"{n} {a:.0f}/{b:.0f} ms" for n, a, b in sorted(timing, key=lambda t: t[1] - t[2], reverse=True)[:3]))

bench = {}
for t in ("scout", "chrome"):
    p = os.path.join(RESULTS, f"bench-{t}.json")
    if os.path.exists(p):
        with open(p) as f:
            bench[t] = json.load(f)
if len(bench) == 2:
    a, b = bench["scout"], bench["chrome"]
    detail.append("\n**Speed** (Puppeteer over BiDi, median per operation)\n")
    detail.append("| Operation | n | scout | Chrome | |")
    detail.append("|---|---|---|---|---|")
    for k, v in a["ops"].items():
        w = b["ops"].get(k)
        if not w:
            continue
        r = w["median"] / v["median"] if v["median"] else 0
        faster = f"scout {r:.1f}x" if r >= 1 else f"Chrome {1 / r:.1f}x" if r else ""
        detail.append(f"| {k} | {v['n']} | {v['median']:.2f} ms | {w['median']:.2f} ms | {faster} |")
    detail.append("\n**Memory** (PSS of the browser's processes)\n")
    detail.append("| | scout | Chrome |")
    detail.append("|---|---|---|")
    for k in a["memMB"]:
        detail.append(f"| {k} | {a['memMB'][k]} MB | {b['memMB'].get(k, '—')} MB |")

versions = {c: (load("sel_smoke", c) or {}).get("version") for c in CFGS}
print(f"scout {versions['scout']} vs Chromium {versions['chrome']} (chromedriver 158, headless)\n")
print("\n".join(out))
print("\n".join(detail))
